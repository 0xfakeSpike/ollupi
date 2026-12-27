package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/app"
	"github.com/0xfakeSpike/ollupi/ask"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/host"
	"github.com/0xfakeSpike/ollupi/internal/starters"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/pkg/sandbox"
	"github.com/0xfakeSpike/ollupi/policy"
	"github.com/0xfakeSpike/ollupi/store"
	_ "golang.org/x/crypto/x509roots/fallback"
)

var version = "dev"

const noOneThere = "No one is available to answer: decide for yourself and carry on with the task."

const user = "eval"

func main() {
	log.SetOutput(os.Stderr)
	log.SetFlags(0)
	out := flag.String("out", "", "keep the turn and its items in this file as JSON, rewritten as each commit changes them")
	atif := flag.String("atif-trajectory", "", "write an ATIF v1.7 trajectory to this path, independent of -out")
	taskFile := flag.String("task-file", "", "read a single instruction from a file or - for stdin instead of OLLUPI_INSTRUCTION")
	effort := flag.String("reasoning-effort", os.Getenv("OLLUPI_REASONING_EFFORT"), "OpenAI reasoning_effort (default omits the field)")
	check := flag.Bool("check-sandbox", false, "check runner startup and command execution without a model")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *check {
		if err := checkSandbox(); err != nil {
			log.Fatalf("eval: sandbox preflight: %v", err)
		}
		return
	}
	if *atif != "" && *out != "" && filepath.Clean(*atif) == filepath.Clean(*out) {
		log.Fatal("eval: -atif-trajectory and -out require distinct files")
	}
	instruction := os.Getenv("OLLUPI_INSTRUCTION")
	if *taskFile != "" {
		var data []byte
		var err error
		if *taskFile == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(*taskFile)
		}
		if err != nil {
			log.Fatalf("eval: task file: %v", err)
		}
		instruction = string(data)
	}
	if strings.TrimSpace(instruction) == "" {
		log.Fatal("eval: provide OLLUPI_INSTRUCTION or -task-file")
	}
	if *effort == "default" {
		*effort = ""
	}
	model := required("OLLUPI_MODEL")
	key := required("OLLUPI_API_KEY")
	baseURL := os.Getenv("OLLUPI_BASE_URL")
	// The deployment serves one model, the one every turn runs on.
	provider := account.ModelProvider{ID: "api", API: account.ModelAPI(cmp.Or(os.Getenv("OLLUPI_API"), "openai")), BaseURL: baseURL, APIKey: key,
		Models: []account.ProviderModel{{Name: model, Calls: 4, Limits: llm.Limits{Context: number("OLLUPI_CONTEXT", 0), Output: number("OLLUPI_OUTPUT", 0)}}}}
	if err := provider.Check(); err != nil {
		log.Fatalf("eval: %v", err)
	}
	if *effort != "" && provider.API != account.OpenAI {
		log.Fatal("eval: -reasoning-effort requires the OpenAI-compatible API")
	}
	base, err := llm.WithReasoningEffort(context.Background(), *effort)
	if err != nil {
		log.Fatalf("eval: %v", err)
	}
	dir, err := os.Getwd()
	if err != nil {
		log.Fatalf("eval: %v", err)
	}
	home, err := os.MkdirTemp("", "ollupi-eval-")
	if err != nil {
		log.Fatalf("eval: %v", err)
	}
	ctx, stop := signal.NotifyContext(base, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *out != "" && os.Getenv("OLLUPI_REQUEST_METRICS") == "1" {
		f, err := os.OpenFile(filepath.Join(filepath.Dir(*out), "ollupi-requests.jsonl"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			log.Fatalf("eval: request metrics: %v", err)
		}
		defer f.Close()
		ctx = llm.WithRequestMetrics(ctx, func(m llm.RequestMetrics) {
			if err := json.NewEncoder(f).Encode(m); err != nil {
				log.Printf("eval: request metrics: %v", err)
			}
		})
	}
	task, shutdown, err := taskSandbox(ctx, home, dir)
	if err != nil {
		log.Fatalf("eval: task sandbox: %v", err)
	}
	defer shutdown()
	h, err := host.New(ctx, host.Config{
		Home: home, Name: "ollupi",
		Permissions: policy.Settings{ApprovalPolicy: string(policy.Never)},
		Sandboxes:   map[string]sandbox.Provider{"task": task},
		Sandbox:     "task",
	})
	if err != nil {
		log.Fatalf("eval: %v", err)
	}
	defer h.Close()
	if err := h.App.SetCatalog(ctx, []account.ModelProvider{provider}); err != nil {
		log.Fatalf("eval: %v", err)
	}
	if err := h.App.EnsureUser(ctx, user); err != nil {
		log.Fatalf("eval: %v", err)
	}
	// Each trial has its own store and bypasses the server's profile setup.
	// Seed it once, before the main agent or any subagent reads its catalog.
	pkgs, err := starters.Packages()
	if err != nil {
		log.Fatalf("eval: read starter skills: %v", err)
	}
	if dir := os.Getenv("OLLUPI_EVAL_SKILLS_DIR"); dir != "" {
		extra, err := taskSkills(dir)
		if err != nil {
			log.Fatalf("eval: read task skills: %v", err)
		}
		pkgs = append(pkgs, extra...)
	}
	if err := h.App.SetStarterSkills(ctx, user, pkgs); err != nil {
		log.Fatalf("eval: install starter skills: %v", err)
	}
	project, err := h.App.AddWorkspace(ctx, user, "", dir, "task", "")
	if err != nil {
		log.Fatalf("eval: %v", err)
	}
	th, err := h.App.StartThread(ctx, user, project.ID, "", "eval")
	if err != nil {
		log.Fatalf("eval: %v", err)
	}

	messages := []string{instruction}
	if *taskFile == "" {
		messages = strings.Split(instruction, "\n"+nextMessage+"\n")
	}
	ended := make(chan endedTurn, len(messages))
	changed := make(chan struct{}, 1)
	sub := h.Store.Feed().Subscribe(user, func(e store.Event) {
		if e.Change == nil {
			return
		}
		for _, it := range e.Change.Items {
			if it.Status != conversation.Pending && it.Status != conversation.InProgress {
				logItem(it)
			}
			if it.WaitsForInput() {
				go answer(h.App, e.Thread, it)
			}
		}
		if e.Thread != th.ID && *atif == "" {
			return
		}
		select {
		case changed <- struct{}{}:
		default:
		}
		if e.Thread != th.ID {
			return
		}
		for _, t := range e.Change.Turns {
			if t.Ended != nil {
				ended <- endedTurn{t.ID, *t.Ended}
			}
		}
	})
	defer sub.Close()
	running := make(chan error, 1)
	go func() { running <- h.Run(ctx) }()

	startedAt := time.Now()
	var turns []string
	var saving sync.Mutex
	// written are the calls whose request already went to the prompts file.
	written := map[string]bool{}
	answered := -1
	save := func() conversation.View {
		saving.Lock()
		defer saving.Unlock()
		var v conversation.View
		var cost taskCost
		var trace *trajectory
		if err := h.Store.Read(context.Background(), func(r store.Reader) error {
			var err error
			v, err = r.View(th.ID)
			if err != nil || len(turns) == 0 {
				return err
			}
			if *atif != "" {
				trace, err = buildTrajectory(th.ID, v, *effort, r.View, r.Prompt)
				if err != nil {
					return err
				}
			}
			if *out == "" {
				return nil
			}
			// Only compute aggregate cost at the end of the trial. Interrupted
			// snapshots explicitly carry an incomplete cost.
			last, _ := v.TurnOf(turns[len(turns)-1])
			if last.Ended != nil && (len(turns) == len(messages) || last.Ended.Status != conversation.Completed) {
				cost = measureTask(v, turns, r.View)
			}
			return nil
		}); err != nil {
			log.Fatalf("eval: %v", err)
		}
		if trace != nil {
			if err := trace.write(*atif, key); err != nil {
				log.Fatalf("eval: ATIF: %v", err)
			}
		}
		if *out != "" && len(turns) > 0 {
			if err := writeRun(*out, v, turns, cost); err != nil {
				log.Printf("eval: %v", err)
			}
			// A request is written once the model has answered it, which is
			// what tells a new call from the last one.
			if len(v.Responses) != answered {
				answered = len(v.Responses)
				if err := savePrompts(*out, h.Store, th.ID, written); err != nil {
					log.Printf("eval: %v", err)
				}
			}
		}
		return v
	}
	stopSnapshots := make(chan struct{})
	snapshotsDone := make(chan struct{})
	go func() {
		defer close(snapshotsDone)
		for {
			select {
			case <-changed:
				save()
			case <-stopSnapshots:
				return
			}
		}
	}()
	var end conversation.Ending
	for _, message := range messages {
		turn, _, err := h.App.Send(ctx, user, th.ID, app.Input{Text: strings.TrimSpace(message)})
		if err != nil {
			log.Fatalf("eval: %v", err)
		}
		saving.Lock()
		turns = append(turns, turn.ID)
		saving.Unlock()
		if *atif != "" {
			save()
		}
		end = waitFor(turn.ID, ended, running, save)
		if end.Status != conversation.Completed {
			break
		}
	}
	close(stopSnapshots)
	<-snapshotsDone
	v := save()
	items := v.ItemsOf(turns[len(turns)-1])
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == conversation.ItemAgentMessage {
			fmt.Println(items[i].Text)
			break
		}
	}
	log.Printf("eval: %d of %d turns, the last %s after %s", len(turns), len(messages), end.Status, time.Since(startedAt).Round(time.Second))
	stop()
	<-running
	if end.Status != conversation.Completed {
		log.Printf("eval: %s", cmp.Or(end.Reason, "the turn did not complete"))
		os.Exit(1)
	}
}

const nextMessage = "=== next message ==="

type endedTurn struct {
	id     string
	ending conversation.Ending
}

func waitFor(turn string, ended <-chan endedTurn, running <-chan error, save func() conversation.View) conversation.Ending {
	for {
		select {
		case e := <-ended:
			if e.id == turn {
				return e.ending
			}
		case err := <-running:
			save()
			log.Printf("eval: stopped before the turn ended: %v", cmp.Or(err, errors.New("interrupted")))
			os.Exit(1)
		}
	}
}

func required(name string) string {
	v := os.Getenv(name)
	if strings.TrimSpace(v) == "" {
		log.Fatalf("eval: set %s", name)
	}
	return v
}

func number(name string, fallback int) int {
	v := os.Getenv(name)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		log.Fatalf("eval: %s must be a positive number of tokens, not %q", name, v)
	}
	return n
}

type runTurn struct {
	Status      string             `json:"status"`
	Error       string             `json:"error,omitempty"`
	Model       llm.Model          `json:"model"`
	Usage       conversation.Usage `json:"usage"`
	StartedAt   time.Time          `json:"startedAt"`
	CompletedAt *time.Time         `json:"completedAt,omitempty"`
}

type runItem struct {
	ID           string                     `json:"id"`
	Turn         int                        `json:"turn"`
	Type         conversation.ItemKind      `json:"type"`
	Status       conversation.ItemStatus    `json:"status"`
	Tool         string                     `json:"tool,omitempty"`
	Arguments    string                     `json:"arguments,omitempty"`
	ResponseID   string                     `json:"responseId,omitempty"`
	Text         string                     `json:"text,omitempty"`
	Error        string                     `json:"error,omitempty"`
	Result       *conversation.Result       `json:"result,omitempty"`
	ContextStats *conversation.ContextStats `json:"contextStats,omitempty"`
	StartedAt    time.Time                  `json:"startedAt"`
	CompletedAt  *time.Time                 `json:"completedAt,omitempty"`
}

func writeRun(path string, v conversation.View, turnIDs []string, cost taskCost) error {
	first, _ := v.TurnOf(turnIDs[0])
	run := runTurn{Status: "inProgress", Model: first.Model, StartedAt: first.QueuedAt}
	stats := map[string]conversation.ContextStats{}
	for _, r := range v.Responses {
		stats[r.ID] = r.Stats
	}
	items := []runItem{}
	for n, id := range turnIDs {
		t, _ := v.TurnOf(id)
		run.Usage = run.Usage.Plus(t.Usage)
		run.Status, run.Error, run.CompletedAt = "inProgress", "", nil
		if t.Ended != nil {
			at := t.Ended.At
			run.Status, run.Error, run.CompletedAt = string(t.Ended.Status), t.Ended.Reason, &at
		}
		for _, it := range v.ItemsOf(id) {
			ri := runItem{ID: it.ID, Turn: n, Type: it.Kind, Status: it.Status, ResponseID: it.Response, Text: it.Text, Error: it.Error,
				Result: it.Result, ContextStats: it.Stats, StartedAt: it.StartedAt, CompletedAt: it.CompletedAt}
			if it.Call != nil {
				ri.Tool, ri.Arguments = it.Call.Tool, it.Call.Arguments
			}
			if s, ok := stats[it.Response]; ok && ri.ContextStats == nil {
				ri.ContextStats = &s
				delete(stats, it.Response)
			}
			items = append(items, ri)
		}
	}
	raw, err := json.MarshalIndent(struct {
		Turn  runTurn   `json:"turn"`
		Items []runItem `json:"items"`
		Tree  taskCost  `json:"tree"`
	}{run, items, cost}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// savedPrompt is one model call as the model was sent it: the parts of its
// system prompt, the messages and the tools, as text. It is written beside the
// turn so that a later reading can tell what the model saw, not only what it
// did with it.
type savedPrompt struct {
	Call     string   `json:"call"`
	Turn     string   `json:"turn"`
	Tokens   int      `json:"tokens"`
	System   []string `json:"system"`
	Messages []string `json:"messages"`
	Tools    string   `json:"tools,omitempty"`
}

// savePrompts appends the requests of the calls that are not in the prompts
// file yet, ollupi-prompts.jsonl beside the turn.
func savePrompts(out string, st store.Store, thread string, written map[string]bool) error {
	var calls []store.Prompt
	err := st.Read(context.Background(), func(r store.Reader) (err error) {
		calls, err = r.Prompts(thread)
		return err
	})
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, c := range calls {
		if written[c.Call] {
			continue
		}
		written[c.Call] = true
		raw, err := json.Marshal(savedPrompt{Call: c.Call, Turn: c.Turn, Tokens: c.Tokens,
			System: c.System, Messages: c.Messages, Tools: c.Tools})
		if err != nil {
			return err
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if buf.Len() == 0 {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(out), "ollupi-prompts.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(buf.Bytes())
	return err
}

func logItem(it conversation.Item) {
	switch it.Kind {
	case conversation.ItemToolCall:
		log.Printf("tool %s %s: %s", it.Call.Tool, it.Status, clip(it.Call.Arguments, 200))
	case conversation.ItemAgentMessage:
		log.Printf("message: %s", clip(it.Text, 200))
	case conversation.ItemError:
		log.Printf("error: %s", clip(cmp.Or(it.Error, it.Text), 400))
	}
}

func answer(a *app.App, thread string, it conversation.Item) {
	req, err := ask.Decode(it.Input.Request)
	if err != nil {
		log.Printf("eval: the question could not be read: %v", err)
		return
	}
	answers := ask.Answers{}
	for _, q := range req.Questions {
		answers[q.ID] = ask.Answer{Answers: []string{noOneThere}}
	}
	if err := a.Answer(context.Background(), user, thread, it.ID, answers); err != nil {
		log.Printf("eval: the question could not be answered: %v", err)
	}
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// A separate runner lets the real trial bind its own user and environment.
func checkSandbox() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	home, err := os.MkdirTemp("", "ollupi-check-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	p, shutdown, err := taskSandbox(ctx, home, dir)
	if err != nil {
		return err
	}
	defer shutdown()
	b, err := p.Open(ctx, sandbox.Env{User: user, ID: "preflight"})
	if err != nil {
		return err
	}
	defer b.Close()
	probe := "test -w . && printf ready"
	if os.Getenv("OLLUPI_EVAL_PROFILE") == "container" {
		// A task may reserve its root for immutable inputs and grant the
		// image user write access only to specific output directories.
		probe = `if test -w .; then printf ready; exit 0; fi
for d in ./*; do
    if test -d "$d" && ! test -L "$d" && test -x "$d" && test -w "$d"; then
        printf ready
        exit 0
    fi
done
exit 1`
	}
	res, err := b.Run(ctx, sandbox.Command{Program: "/bin/sh", Args: []string{"-c", probe}, Cwd: dir, Timeout: 5 * time.Second})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 || res.Stdout != "ready" {
		return fmt.Errorf("task directory or command unavailable (exit %d)", res.ExitCode)
	}
	return nil
}
