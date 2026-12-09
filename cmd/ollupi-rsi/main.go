// Command ollupi-rsi reads the runtime's traces and records what happened to
// each turn. It is a separate process with its own
// database: the runtime never imports it, and an RSI failure cannot fail a
// turn.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	homepkg "github.com/0xfakeSpike/ollupi/internal/home"
	"github.com/0xfakeSpike/ollupi/internal/rsi"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/0xfakeSpike/ollupi/store/sqlite"
)

// source is the runtime store as the RSI's small Reader: one read
// transaction, and nothing else.
type source struct{ store.Store }

func (s source) Read(ctx context.Context, fn func(rsi.Reader) error) error {
	return s.Store.Read(ctx, func(r store.Reader) error { return fn(r) })
}

// paths are the two folders every command resolves the same way.
type paths struct {
	home string
	db   string
}

func resolve(home, db string) (paths, error) {
	homeDir, err := filepath.Abs(home)
	if err != nil {
		return paths{}, err
	}
	p := paths{home: homeDir, db: db}
	if p.db == "" {
		p.db = filepath.Join(homeDir, "data", "bench.sqlite")
	}
	if !filepath.IsAbs(p.db) {
		if p.db, err = filepath.Abs(p.db); err != nil {
			return paths{}, err
		}
	}
	return p, nil
}

// bench opens the RSI database.
func (p paths) bench() (*rsi.Store, error) { return rsi.Open(p.db) }

// runtime opens the runtime's store read-only, so a labeling or replay run can
// never change what the agent recorded.
func (p paths) runtime() (*sqlite.Store, error) {
	if _, err := os.Stat(filepath.Join(p.home, "data", "store.sqlite")); err != nil {
		return nil, fmt.Errorf("no runtime store under %s: %w", p.home, err)
	}
	return sqlite.OpenReadOnly(p.home)
}

// runtimeWrite opens the runtime's store for the one write the RSI makes: a
// lesson a person applied into their memory.
func (p paths) runtimeWrite() (*sqlite.Store, error) {
	if _, err := os.Stat(filepath.Join(p.home, "data", "store.sqlite")); err != nil {
		return nil, fmt.Errorf("no runtime store under %s: %w", p.home, err)
	}
	return sqlite.Open(p.home)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "label":
		os.Exit(label(os.Args[2:]))
	case "report":
		os.Exit(report(os.Args[2:]))
	case "task":
		os.Exit(task(os.Args[2:]))
	case "replay":
		os.Exit(replay(os.Args[2:]))
	case "lesson":
		os.Exit(lesson(os.Args[2:]))
	case "checks":
		os.Exit(checks(os.Args[2:]))
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: ollupi-rsi <label|report|task|replay|lesson|checks> [flags]")
	fmt.Fprintln(os.Stderr, "run `ollupi-rsi <command> -h` for the flags")
}

func fail(err error) int {
	fmt.Fprintf(os.Stderr, "ollupi-rsi: %v\n", err)
	return 1
}

func label(args []string) int {
	fs := flag.NewFlagSet("ollupi-rsi label", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		home = fs.String("home", homepkg.Default(), "the runtime's folder, holding data/store.sqlite")
		user = fs.String("user", "", "the user to label; empty labels every user")
		db   = fs.String("db", "", "the RSI database (default <home>/data/bench.sqlite)")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	p, err := resolve(*home, *db)
	if err != nil {
		return fail(err)
	}
	st, err := p.runtime()
	if err != nil {
		return fail(err)
	}
	defer st.Close()
	bs, err := p.bench()
	if err != nil {
		return fail(err)
	}
	defer bs.Close()

	users := []string{*user}
	if *user == "" {
		err := st.Read(context.Background(), func(rd store.Reader) (err error) {
			users, err = rd.Users()
			return err
		})
		if err != nil {
			return fail(err)
		}
	}
	labeler := rsi.Labeler{Out: bs, Now: func() time.Time { return time.Now().UTC() }}
	for _, u := range users {
		sum, err := labeler.Run(context.Background(), source{st}, u)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ollupi-rsi: %s: %v\n", u, err)
			return 1
		}
		fmt.Printf("%s: %d turns, %d accepted, %d corrected, %d failed, %d unknown\n",
			u, sum.Turns, sum.Accepted, sum.Corrected, sum.Failed, sum.Unknown)
	}
	return 0
}

func task(args []string) int {
	fs := flag.NewFlagSet("ollupi-rsi task", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		home    = fs.String("home", homepkg.Default(), "the runtime's folder, holding data/store.sqlite")
		user    = fs.String("user", "", "the user; empty reads it from the thread")
		thread  = fs.String("thread", "", "the conversation; empty reads it from the turn's outcome")
		turn    = fs.String("turn", "", "the turn to cut the task from")
		list    = fs.Bool("list", false, "list recent tasks instead of making one")
		filter  = fs.String("status", "", "with -list, only draft, approved or retired")
		approve = fs.String("approve", "", "approve a task card after reviewing it")
		retire  = fs.String("retire", "", "retire a task card")
		split   = fs.String("split", "train", "train, test or holdout")
		track   = fs.String("track", "execution", "execution or capability")
		checks  = fs.String("checks", "", "a JSON file of checks to attach to the new task")
		db      = fs.String("db", "", "the RSI database (default <home>/data/bench.sqlite)")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *turn == "" && !*list && *approve == "" && *retire == "" {
		fmt.Fprintln(os.Stderr, "ollupi-rsi: task needs -turn, -list, -approve or -retire")
		return 2
	}
	modes := 0
	for _, v := range []string{*turn, *approve, *retire} {
		if v != "" {
			modes++
		}
	}
	if *list {
		modes++
	}
	if modes != 1 {
		fmt.Fprintln(os.Stderr, "ollupi-rsi: pick one of -turn, -list, -approve, -retire")
		return 2
	}
	p, err := resolve(*home, *db)
	if err != nil {
		return fail(err)
	}
	bs, err := p.bench()
	if err != nil {
		return fail(err)
	}
	defer bs.Close()
	if *list {
		tasks, err := bs.Tasks(200)
		if err != nil {
			return fail(err)
		}
		for _, t := range tasks {
			if *filter != "" && t.Status != *filter {
				continue
			}
			fmt.Printf("%s  %-10s %-10s %-6s %-9s %s\n", t.ID, t.Kind, t.Track, t.Split, t.Status, oneLine(strings.Join(t.Messages, " ")))
		}
		return 0
	}
	if *approve != "" || *retire != "" {
		id, state := *approve, "approved"
		if *retire != "" {
			id, state = *retire, "retired"
		}
		if err := bs.SetTaskStatus(id, state); err != nil {
			return fail(err)
		}
		fmt.Printf("task %s: %s\n", id, state)
		return 0
	}
	st, err := p.runtime()
	if err != nil {
		return fail(err)
	}
	defer st.Close()
	if *thread == "" {
		o, err := bs.Outcome(*turn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ollupi-rsi: no thread for turn %s; pass -thread or run label first: %v\n", *turn, err)
			return 1
		}
		*thread = o.Thread
	}
	if *user == "" {
		err := st.Read(context.Background(), func(r store.Reader) (err error) {
			th, err := r.Thread(*thread)
			*user = th.User
			return err
		})
		if err != nil {
			return fail(err)
		}
	}
	maker := rsi.TaskMaker{Out: bs, Now: func() time.Time { return time.Now().UTC() }}
	t, err := maker.Make(context.Background(), source{st}, *user, *thread, *turn, *split, *track)
	if err != nil {
		return fail(err)
	}
	if *checks != "" {
		data, err := os.ReadFile(*checks)
		if err != nil {
			return fail(err)
		}
		if err := bs.SetChecks(t.ID, data); err != nil {
			return fail(err)
		}
		t.Checks = data
	}
	fmt.Printf("task %s: %s/%s, %s -> %s (%s)\n", t.ID, t.Kind, t.Track, t.InitialHash, t.ReferenceHash, t.Status)
	return 0
}

func replay(args []string) int {
	fs := flag.NewFlagSet("ollupi-rsi replay", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		home    = fs.String("home", homepkg.Default(), "the runtime's folder, holding data/store.sqlite")
		taskID  = fs.String("task", "", "the task card to replay")
		engine  = fs.String("engine", "", "the headless engine to run, e.g. an eval binary")
		repo    = fs.String("repo", "", "the local checkout to replay in; empty uses the workspace root or the snapshot's")
		timeout = fs.Duration("timeout", 30*time.Minute, "time limit for one replay")
		show    = fs.Bool("show", false, "print the engine's stdout and stderr")
		db      = fs.String("db", "", "the RSI database (default <home>/data/bench.sqlite)")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *taskID == "" || *engine == "" {
		fmt.Fprintln(os.Stderr, "ollupi-rsi: replay needs -task and -engine")
		return 2
	}
	p, err := resolve(*home, *db)
	if err != nil {
		return fail(err)
	}
	st, err := p.runtime()
	if err != nil {
		return fail(err)
	}
	defer st.Close()
	bs, err := p.bench()
	if err != nil {
		return fail(err)
	}
	defer bs.Close()
	t, err := bs.Task(*taskID)
	if err != nil {
		return fail(err)
	}
	dir, err := rsi.RepoFor(context.Background(), st, t, *repo)
	if err != nil {
		return fail(err)
	}
	result, err := rsi.RunReplay(context.Background(), st, dir, rsi.Attempt{
		Task: t, Engine: rsi.Engine{Command: *engine, Args: fs.Args(), Timeout: *timeout},
	})
	if err != nil {
		return fail(err)
	}
	checks, _ := json.Marshal(result.Checks)
	if err := bs.PutRun(rsi.ReplayRun{
		Task: t.ID, Engine: *engine, ExitCode: result.ExitCode, Stdout: result.Stdout, Stderr: result.Stderr,
		DiffStat: result.DiffStat, Checks: checks, Checked: result.Checked, Passed: result.Passed, Score: result.Score,
		Started: result.Started, Finished: result.Finished,
	}); err != nil {
		return fail(err)
	}
	fmt.Printf("task %s: exit %d in %s\n", t.ID, result.ExitCode, result.Finished.Sub(result.Started).Round(time.Millisecond))
	printChecks(result)
	if result.DiffStat != "" {
		fmt.Println(result.DiffStat)
	}
	if *show {
		fmt.Print(result.Stdout)
		fmt.Fprint(os.Stderr, result.Stderr)
	}
	if result.ExitCode != 0 || (result.Checked && !result.Passed) {
		return 1
	}
	return 0
}

func lesson(args []string) int {
	fs := flag.NewFlagSet("ollupi-rsi lesson", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		home     = fs.String("home", homepkg.Default(), "the runtime's folder, holding data/store.sqlite")
		db       = fs.String("db", "", "the RSI database (default <home>/data/bench.sqlite)")
		taskID   = fs.String("task", "", "cut a candidate lesson from this correction task")
		text     = fs.String("text", "", "the lesson's text; empty copies the user's correction")
		kind     = fs.String("kind", "", "preference, decision, procedure or skill; empty guesses")
		scope    = fs.String("scope", "", "global or workspace; empty guesses")
		trigger  = fs.String("trigger", "", "when the lesson applies; empty uses the ask")
		list     = fs.Bool("list", false, "list lessons instead of cutting one")
		status   = fs.String("status", "", "with -list, only candidate, active or retired")
		verify   = fs.String("verify", "", "run the paired replay of this lesson on its task")
		activate = fs.String("activate", "", "activate a reviewed lesson by hand")
		retire   = fs.String("retire", "", "retire a lesson by hand")
		apply    = fs.String("apply", "", "write an active lesson into the user's memory")
		unapply  = fs.String("unapply", "", "forget the memory a lesson was written to")
		topic    = fs.String("topic", "", "with -apply, the memory's title; empty derives one")
		force    = fs.Bool("force", false, "with -apply, skip the active and similar-task gates")
		engine   = fs.String("engine", "", "with -verify, the headless engine to run")
		repo     = fs.String("repo", "", "with -verify, the local checkout to replay in; empty uses each task's")
		runs     = fs.Int("runs", 1, "with -verify, runs per side; 3 before believing a change")
		similar  = fs.Int("similar", 0, "with -verify, how many similar tasks to check too")
		timeout  = fs.Duration("timeout", 30*time.Minute, "with -verify, time limit for one run")
		show     = fs.Bool("show", false, "with -verify, print each run's stdout and stderr")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	modes := 0
	for _, v := range []string{*taskID, *verify, *activate, *retire, *apply, *unapply} {
		if v != "" {
			modes++
		}
	}
	if *list {
		modes++
	}
	if modes != 1 {
		fmt.Fprintln(os.Stderr, "ollupi-rsi: lesson needs one of -task, -list, -verify, -activate, -retire, -apply, -unapply")
		return 2
	}
	if *verify != "" && *engine == "" {
		fmt.Fprintln(os.Stderr, "ollupi-rsi: -verify needs -engine")
		return 2
	}
	p, err := resolve(*home, *db)
	if err != nil {
		return fail(err)
	}
	bs, err := p.bench()
	if err != nil {
		return fail(err)
	}
	defer bs.Close()

	switch {
	case *list:
		lessons, err := bs.Lessons(*status, 20)
		if err != nil {
			return fail(err)
		}
		for _, l := range lessons {
			memoryID := ""
			if l.MemoryID != "" {
				memoryID = "  memory " + l.MemoryID
			}
			fmt.Printf("%s  %-9s %-10s %-9s %.1f  similar %d/%d%s  %s\n",
				l.ID, l.Status, l.Kind, l.Scope, l.Confidence, l.SimilarImproved, l.SimilarTasks, memoryID, oneLine(l.Text))
		}
		return 0
	case *activate != "":
		if err := bs.SetLessonStatus(*activate, "active", time.Now().UTC()); err != nil {
			return fail(err)
		}
		fmt.Printf("lesson %s: active\n", *activate)
		return 0
	case *retire != "":
		if err := bs.SetLessonStatus(*retire, "retired", time.Now().UTC()); err != nil {
			return fail(err)
		}
		fmt.Printf("lesson %s: retired\n", *retire)
		return 0
	case *apply != "":
		return applyLesson(p, bs, *apply, *topic, *force)
	case *unapply != "":
		return unapplyLesson(p, bs, *unapply)
	}

	st, err := p.runtime()
	if err != nil {
		return fail(err)
	}
	defer st.Close()

	if *taskID != "" {
		t, err := bs.Task(*taskID)
		if err != nil {
			return fail(err)
		}
		ext := rsi.Extractor{Out: bs, Now: func() time.Time { return time.Now().UTC() }}
		l, err := ext.Extract(context.Background(), source{st}, t, rsi.Draft{
			Text: *text, Kind: *kind, Scope: *scope, Trigger: *trigger,
		})
		if err != nil {
			return fail(err)
		}
		fmt.Printf("lesson %s: %s/%s, %.1f, from turn %s\n", l.ID, l.Kind, l.Scope, l.Confidence, l.SourceTurn)
		fmt.Printf("  text:    %s\n", oneLine(l.Text))
		fmt.Printf("  trigger: %s\n", oneLine(l.Trigger))
		if len(l.Evidence.Paths) > 0 {
			fmt.Printf("  user changed: %v\n", l.Evidence.Paths)
		}
		return 0
	}

	l, err := bs.Lesson(*verify)
	if err != nil {
		return fail(err)
	}
	srcTask, err := bs.Task(l.Task)
	if err != nil {
		return fail(err)
	}
	eng := rsi.Engine{Command: *engine, Args: fs.Args(), Timeout: *timeout}
	sourceCmp, err := compareTask(st, bs, p, srcTask, l, eng, *runs, *repo)
	if err != nil {
		return fail(err)
	}
	check := rsi.LessonCheck{Source: sourceCmp}
	var compared []rsi.Match
	if *similar > 0 {
		matches, err := (&rsi.Similar{Out: bs}).Find(context.Background(), source{st}, srcTask, *similar)
		if err != nil {
			return fail(err)
		}
		for _, m := range matches {
			if !hasChecks(m.Task.Checks) {
				fmt.Printf("similar %s: skipped, no checks\n", m.Task.ID)
				continue
			}
			cmp, err := compareTask(st, bs, p, m.Task, l, eng, *runs, *repo)
			if err != nil {
				return fail(err)
			}
			check.Similar = append(check.Similar, cmp)
			compared = append(compared, m)
		}
	}
	if err := check.Apply(bs, time.Now().UTC()); err != nil {
		return fail(err)
	}
	verdict := check.Verdict()
	fmt.Printf("lesson %s: %s (source %.2f -> %.2f, %+.2f over %d run(s) each)\n",
		l.ID, verdict, sourceCmp.BaseScore(), sourceCmp.TrialScore(), sourceCmp.Delta, *runs)
	for i, side := range check.Similar {
		why := ""
		if i < len(compared) && len(compared[i].Paths) > 0 {
			why = " shared " + strings.Join(compared[i].Paths, ",")
		}
		fmt.Printf("  similar %s  %.2f -> %.2f  %s%s\n", side.Task.ID, side.BaseScore(), side.TrialScore(), side.Verdict, why)
	}
	if len(check.Similar) > 0 {
		fmt.Printf("similar checks: %d, improved %d\n", len(check.Similar), check.SimilarImproved())
	}
	if *show {
		for _, cmp := range append([]rsi.Comparison{check.Source}, check.Similar...) {
			for _, side := range []struct {
				name string
				runs []rsi.ReplayResult
			}{{"without", cmp.Base}, {"with", cmp.Trial}} {
				for i, r := range side.runs {
					fmt.Printf("--- %s %s run %d: exit %d, %.2f\n", cmp.Task.ID, side.name, i+1, r.ExitCode, r.Score)
					fmt.Print(r.Stdout)
					fmt.Fprint(os.Stderr, r.Stderr)
				}
			}
		}
	}
	if verdict == rsi.Worse {
		return 1
	}
	return 0
}

// applyLesson is the RSI's only write to the runtime: a lesson a person
// decided to turn into a memory. It refuses a lesson that is not active or was
// never checked against a second task, unless -force says the person decided
// anyway.
func applyLesson(p paths, bs *rsi.Store, id, topic string, force bool) int {
	l, err := bs.Lesson(id)
	if err != nil {
		return fail(err)
	}
	if !force {
		if l.Status != "active" {
			fmt.Fprintf(os.Stderr, "ollupi-rsi: lesson %s is %s; verify and activate it first, or pass -force\n", l.ID, l.Status)
			return 1
		}
		if l.SimilarTasks == 0 {
			fmt.Fprintln(os.Stderr, "ollupi-rsi: this lesson was not checked on a similar task; run -verify -similar 3 first, or pass -force")
			return 1
		}
	}
	rw, err := p.runtimeWrite()
	if err != nil {
		return fail(err)
	}
	defer rw.Close()
	memoryID, err := rsi.ApplyMemory(context.Background(), rw, l, topic, time.Now().UTC())
	if err != nil {
		return fail(err)
	}
	if err := bs.SetLessonMemory(l.ID, memoryID); err != nil {
		return fail(err)
	}
	fmt.Printf("lesson %s: applied as memory %s\n", l.ID, memoryID)
	fmt.Println("the app reads a new memory on its next recall; the desktop may need a refresh")
	return 0
}

// unapplyLesson forgets the memory a lesson was written to.
func unapplyLesson(p paths, bs *rsi.Store, id string) int {
	l, err := bs.Lesson(id)
	if err != nil {
		return fail(err)
	}
	rw, err := p.runtimeWrite()
	if err != nil {
		return fail(err)
	}
	defer rw.Close()
	if err := rsi.UnapplyMemory(context.Background(), rw, l, time.Now().UTC()); err != nil {
		return fail(err)
	}
	if err := bs.SetLessonMemory(l.ID, ""); err != nil {
		return fail(err)
	}
	fmt.Printf("lesson %s: memory %s forgotten\n", l.ID, l.MemoryID)
	return 0
}

// compareTask runs both sides of a lesson on one task, in its own workspace.
func compareTask(st store.Store, bs *rsi.Store, p paths, t rsi.Task, l rsi.Lesson, eng rsi.Engine, runs int, repoOverride string) (rsi.Comparison, error) {
	if !hasChecks(t.Checks) {
		return rsi.Comparison{}, fmt.Errorf("task %s has no checks; a lesson cannot be judged by exit code alone", t.ID)
	}
	repo, err := rsi.RepoFor(context.Background(), st, t, repoOverride)
	if err != nil {
		return rsi.Comparison{}, err
	}
	return rsi.Compare(context.Background(), st, bs, repo, t, l, eng, runs)
}

func hasChecks(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "[]" && s != "null"
}

// checks drafts a task's checks from the user's own fix. The user's correction
// is the standard answer, so the lines they removed and added are the first
// assertion; a person still reviews the list before -write.
func checks(args []string) int {
	fs := flag.NewFlagSet("ollupi-rsi checks", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		home   = fs.String("home", homepkg.Default(), "the runtime's folder, holding data/store.sqlite")
		db     = fs.String("db", "", "the RSI database (default <home>/data/bench.sqlite)")
		taskID = fs.String("task", "", "the correction task to draft checks for")
		repo   = fs.String("repo", "", "the local checkout to read; empty uses the workspace root or the snapshot's")
		write  = fs.Bool("write", false, "write the draft to the task; review it first")
		force  = fs.Bool("force", false, "replace the checks the task already has")
		limit  = fs.Int("limit", 12, "the most checks to draft")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *taskID == "" {
		fmt.Fprintln(os.Stderr, "ollupi-rsi: checks needs -task")
		return 2
	}
	p, err := resolve(*home, *db)
	if err != nil {
		return fail(err)
	}
	st, err := p.runtime()
	if err != nil {
		return fail(err)
	}
	defer st.Close()
	bs, err := p.bench()
	if err != nil {
		return fail(err)
	}
	defer bs.Close()
	t, err := bs.Task(*taskID)
	if err != nil {
		return fail(err)
	}
	already := hasChecks(t.Checks)
	if *write && already && !*force {
		fmt.Fprintln(os.Stderr, "ollupi-rsi: the task already has checks; pass -force to replace them")
		return 1
	}
	dir, err := rsi.RepoFor(context.Background(), st, t, *repo)
	if err != nil {
		return fail(err)
	}
	draft, err := rsi.DraftChecks(context.Background(), source{st}, dir, t, *limit)
	if err != nil {
		return fail(err)
	}
	data, err := json.MarshalIndent(draft.Checks, "", "  ")
	if err != nil {
		return fail(err)
	}
	fmt.Println(string(data))
	fmt.Printf("%d checks from %d files", len(draft.Checks), len(draft.Files))
	if len(draft.Skipped) > 0 {
		fmt.Printf("; no file check: %s", strings.Join(draft.Skipped, ", "))
	}
	if draft.Truncated {
		fmt.Printf("; cut at %d", *limit)
	}
	fmt.Println()
	if len(draft.Checks) == 0 {
		fmt.Fprintln(os.Stderr, "ollupi-rsi: the correction left no line a check can assert; write checks by hand or use a command check")
		return 1
	}
	if *write {
		if err := bs.SetChecks(t.ID, data); err != nil {
			return fail(err)
		}
		fmt.Printf("task %s: checks written\n", t.ID)
		return 0
	}
	fmt.Println("review the list, then rerun with -write")
	return 0
}

func report(args []string) int {
	fs := flag.NewFlagSet("ollupi-rsi report", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		home = fs.String("home", homepkg.Default(), "the runtime's folder, holding data/bench.sqlite")
		db   = fs.String("db", "", "the RSI database (default <home>/data/bench.sqlite)")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	p, err := resolve(*home, *db)
	if err != nil {
		return fail(err)
	}
	bs, err := p.bench()
	if err != nil {
		return fail(err)
	}
	defer bs.Close()
	if err := rsi.Report(os.Stdout, bs); err != nil {
		return fail(err)
	}
	return 0
}

func printChecks(r rsi.ReplayResult) {
	if !r.Checked {
		fmt.Println("checks none")
		return
	}
	passed := 0
	for _, c := range r.Checks {
		if c.Passed {
			passed++
		}
	}
	fmt.Printf("checks %d/%d, score %.2f\n", passed, len(r.Checks), r.Score)
}

func oneLine(s string) string {
	s = strings.SplitN(s, "\n", 2)[0]
	r := []rune(s)
	if len(r) > 100 {
		return string(r[:100]) + "…"
	}
	return s
}
