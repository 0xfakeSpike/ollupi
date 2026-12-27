package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

// Each model response owns one step, even when a cut produced no visible
// message. Tool results belong to the step that requested them.
type trajectory struct {
	Schema   string         `json:"schema_version"`
	Session  string         `json:"session_id"`
	ID       string         `json:"trajectory_id"`
	Agent    atifAgent      `json:"agent"`
	Steps    []atifStep     `json:"steps"`
	Final    atifTotals     `json:"final_metrics"`
	Children []*trajectory  `json:"subagent_trajectories,omitempty"`
	Extra    map[string]any `json:"extra"`
}

type atifAgent struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Model   string `json:"model_name"`
}

type atifTotals struct {
	Steps  int   `json:"total_steps"`
	Input  int64 `json:"total_prompt_tokens"`
	Cached int64 `json:"total_cached_tokens"`
	Output int64 `json:"total_completion_tokens"`
}

type atifStep struct {
	ID          int              `json:"step_id"`
	Source      string           `json:"source"`
	Time        string           `json:"timestamp,omitempty"`
	Message     string           `json:"message"`
	Effort      string           `json:"reasoning_effort,omitempty"`
	Calls       []atifCall       `json:"tool_calls,omitempty"`
	Observation *atifObservation `json:"observation,omitempty"`
	Metrics     map[string]int64 `json:"metrics,omitempty"`
	Extra       map[string]any   `json:"extra,omitempty"`
}

type atifCall struct {
	ID   string          `json:"tool_call_id"`
	Name string          `json:"function_name"`
	Args json.RawMessage `json:"arguments"`
}

type atifObservation struct {
	Results []atifResult `json:"results"`
}

type atifResult struct {
	ID       string              `json:"source_call_id"`
	Content  string              `json:"content"`
	Children []map[string]string `json:"subagent_trajectory_ref,omitempty"`
	Extra    map[string]any      `json:"extra"`
}

func (t *trajectory) add(source, message string, at time.Time) int {
	step := atifStep{ID: len(t.Steps) + 1, Source: source, Message: message}
	if !at.IsZero() {
		step.Time = at.UTC().Format(time.RFC3339Nano)
	}
	t.Steps = append(t.Steps, step)
	return len(t.Steps) - 1
}

func (s *atifStep) tool(it conversation.Item, child *trajectory) {
	id := cmp.Or(it.Call.Call, it.ID)
	args := strings.TrimSpace(it.Call.Arguments)
	if args == "" {
		args = "{}"
	}
	if !strings.HasPrefix(args, "{") || !json.Valid([]byte(args)) {
		// ATIF requires an object. Preserve invalid arguments for diagnosis.
		raw, _ := json.Marshal(map[string]string{"_raw": args})
		args = string(raw)
	}
	s.Calls = append(s.Calls, atifCall{id, it.Call.Tool, json.RawMessage(args)})
	if s.Observation == nil {
		s.Observation = &atifObservation{}
	}
	out := atifResult{ID: id, Content: it.Error, Extra: map[string]any{"status": it.Status}}
	if it.Result != nil {
		out.Content = string(it.Result.Output)
	}
	if it.CompletedAt != nil {
		out.Extra["completed_at"] = it.CompletedAt.UTC().Format(time.RFC3339Nano)
	}
	if child != nil {
		out.Children = []map[string]string{{"trajectory_id": child.ID}}
	}
	s.Observation.Results = append(s.Observation.Results, out)
}

type traceBuilder struct {
	root, effort string
	seen         map[string]bool
	view         func(string) (conversation.View, error)
	prompt       func(string, string) (store.Prompt, error)
}

func buildTrajectory(root string, v conversation.View, effort string,
	view func(string) (conversation.View, error), prompt func(string, string) (store.Prompt, error)) (*trajectory, error) {
	b := traceBuilder{root, effort, map[string]bool{}, view, prompt}
	return b.thread(root, v)
}

func (b traceBuilder) thread(id string, v conversation.View) (*trajectory, error) {
	if b.seen[id] || len(v.Turns) == 0 {
		return nil, nil
	}
	b.seen[id] = true
	last := v.Turns[len(v.Turns)-1]
	t := &trajectory{Schema: "ATIF-v1.7", Session: b.root, ID: id, Agent: atifAgent{"ollupi", version, last.Model.Name},
		Extra: map[string]any{"status": "inProgress", "role": last.Role}}
	if last.Ended != nil {
		t.Extra["status"] = last.Ended.Status
		if last.Ended.Reason != "" {
			t.Extra["end_reason"] = last.Ended.Reason
		}
	}
	if len(v.Responses) > 0 {
		p, err := b.prompt(id, v.Responses[0].ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if system := strings.Join(p.System, "\n\n"); system != "" {
			t.add("system", system, v.Turns[0].QueuedAt)
		}
	}
	// Both streams are ordered by the store's per-thread sequence.
	steps := map[string]int{}
	responses := v.Responses
	for i := 0; i < len(v.Items) || len(responses) > 0; {
		if len(responses) > 0 && (i == len(v.Items) || responses[0].Seq < v.Items[i].Seq) {
			r := responses[0]
			responses = responses[1:]
			steps[r.ID] = t.response(r, b.effort)
			continue
		}
		it := v.Items[i]
		i++
		n, ok := steps[it.Response]
		if !ok {
			if it.Kind == conversation.ItemReasoning {
				continue
			}
			if it.Kind == conversation.ItemUserMessage {
				t.add("user", it.Text, it.StartedAt)
				continue
			}
			text := cmp.Or(it.Text, it.Error)
			if it.Result != nil {
				text += "\n" + string(it.Result.Output)
			}
			n = t.add("system", text, it.StartedAt)
			t.Steps[n].Extra = map[string]any{"kind": it.Kind, "status": it.Status}
			continue
		}
		s := &t.Steps[n]
		if s.Time == "" && !it.StartedAt.IsZero() {
			s.Time = it.StartedAt.UTC().Format(time.RFC3339Nano)
		}
		switch it.Kind {
		case conversation.ItemAgentMessage, conversation.ItemCompaction:
			s.Message += it.Text
		case conversation.ItemReasoning:
			// Do not include private reasoning or raw provider payloads.
			s.Extra["has_reasoning"] = true
		case conversation.ItemToolCall:
			var child *trajectory
			if it.Child != "" {
				cv, err := b.view(it.Child)
				if err != nil {
					return nil, err
				}
				child, err = b.thread(it.Child, cv)
				if err != nil {
					return nil, err
				}
				if child != nil {
					t.Children = append(t.Children, child)
				}
			}
			s.tool(it, child)
		}
	}
	if len(t.Steps) == 0 {
		return nil, nil
	}
	t.Final.Steps = len(t.Steps)
	return t, nil
}

func (t *trajectory) response(r conversation.Response, effort string) int {
	n := t.add("agent", "", time.Time{})

	s := &t.Steps[n]
	s.Effort = effort
	s.Extra = map[string]any{"response_id": r.ID}
	if r.Recovery {
		s.Extra["recovery"] = true
	}
	if r.Compaction {
		s.Extra["compaction"] = true
	}
	if cut := r.Truncated; cut != nil {
		s.Extra["truncated"] = cut.Kind
		s.Extra["reasoning_tokens"] = cut.ReasoningTokens
		s.Message = cut.Text
	}
	u := r.Usage
	s.Metrics = map[string]int64{"prompt_tokens": u.InputTokens, "cached_tokens": u.CachedInputTokens, "completion_tokens": u.OutputTokens}
	t.Final.Input += u.InputTokens
	t.Final.Cached += u.CachedInputTokens
	t.Final.Output += u.OutputTokens

	return n
}

// Never leave a partially written document, including on external timeout.
func (t *trajectory) write(path, key string) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if key != "" {
		quoted, _ := json.Marshal(key)
		secret := string(quoted[1 : len(quoted)-1])
		// A credential echoed in a tool result can be JSON-escaped twice.
		double, _ := json.Marshal(secret)
		if bytes.Contains(raw, quoted[1:len(quoted)-1]) || bytes.Contains(raw, double[1:len(double)-1]) {
			var data any
			d := json.NewDecoder(bytes.NewReader(raw))
			d.UseNumber()
			if err := d.Decode(&data); err != nil {
				return err
			}
			raw, err = json.Marshal(redactTrace(data, key, secret))
			if err != nil {
				return err
			}
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".trajectory-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func redactTrace(v any, key, escaped string) any {
	switch x := v.(type) {
	case string:
		// Local dummy tokens can be as short as "a". Do not rewrite
		// structural fields like "agent" when they contain that letter.
		if len(key) < 8 && x != key {
			return strings.ReplaceAll(x, "Bearer "+key, "Bearer [REDACTED]")
		}
		return strings.ReplaceAll(strings.ReplaceAll(x, key, "[REDACTED]"), escaped, "[REDACTED]")
	case map[string]any:
		for k, value := range x {
			dest := k
			if len(key) >= 8 && strings.Contains(k, key) {
				delete(x, k)
				dest = strings.ReplaceAll(k, key, "[REDACTED]")
			}
			x[dest] = redactTrace(value, key, escaped)
		}
	case []any:
		for i, value := range x {
			x[i] = redactTrace(value, key, escaped)
		}
	}
	return v
}
