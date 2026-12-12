package run

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/agent"
	"github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/memory"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
	"github.com/0xfakeSpike/ollupi/pkg/redact"
	"github.com/0xfakeSpike/ollupi/prompt"
	"github.com/0xfakeSpike/ollupi/skill"
	"github.com/0xfakeSpike/ollupi/store"
	"github.com/google/uuid"
)

func (r *Runner) callModel(ctx context.Context, s *step, a agent.CallModel) error {
	if a.Notice != nil {
		return r.append(ctx, s.th.ID, conversation.Entry{Turn: s.turn.ID, Item: uuid.NewString(), Body: *a.Notice})
	}
	recalled, err := r.recall(ctx, s)
	if err != nil {
		return err
	}
	if recalled != nil {
		return r.append(ctx, s.th.ID, conversation.Entry{Turn: s.turn.ID, Item: uuid.NewString(), Body: *recalled})
	}
	in, err := r.input(ctx, s)
	if err != nil {
		return err
	}
	req, err := s.window.Next(in)
	if err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if req.NeedsCompaction {
		return r.compact(ctx, s, req)
	}
	choice := llm.ToolChoiceAuto
	if a.NoTools {
		choice = llm.ToolChoiceNone
	}
	ans := modelAnswer{response: uuid.NewString(), message: uuid.NewString(), reasoning: uuid.NewString(), sent: time.Now().UTC()}
	resp, err := r.send(ctx, s, ans.response, req, in.Tools, choice, func(d llm.Delta) {
		var events []store.Event
		for _, delta := range ans.hear(s.turn.ID, d) {
			events = append(events, store.Event{User: s.th.User, Thread: s.th.ID, Delta: &delta})
		}
		r.st.Feed().Publish(events, nil)
	})
	if err == nil {
		err = checkResponse(resp, choice)
	}
	if err != nil {
		cause := fmt.Errorf("run: model call: %w", err)
		if ctx.Err() != nil {
			return cause
		}
		failed := conversation.Entry{Turn: s.turn.ID, Item: uuid.NewString(), Body: conversation.ModelFailed{Error: cause.Error()}}
		return errors.Join(cause, r.append(ctx, s.th.ID, failed))
	}
	entries := ans.entries(s.turn.ID, resp, req.Stats)
	cutOff := resp.FinishReason == "length"
	for _, call := range resp.Message.ToolCalls {
		entries = append(entries, r.decide(ctx, s, ans.response, call, cutOff)...)
	}
	return r.st.Update(ctx, func(tx store.Tx) error {
		v, err := tx.View(s.th.ID)
		if err != nil {
			return err
		}
		heardSince := slices.ContainsFunc(v.ItemsOf(s.turn.ID), func(it conversation.Item) bool {
			return it.Kind == conversation.ItemUserMessage && it.Seq > s.v.Head
		})
		if heardSince {
			return nil
		}
		_, err = tx.Append(s.th.ID, entries...)
		return err
	})
}

type modelAnswer struct {
	response, message, reasoning string
	sent, began, answered        time.Time
	thought, said                int
}

func (a *modelAnswer) hear(turn string, d llm.Delta) []store.Delta {
	var out []store.Delta
	if d.Reasoning != "" {
		if a.thought == 0 {
			a.began = time.Now().UTC()
		}
		out = append(out, store.Delta{Turn: turn, Item: a.reasoning, Kind: conversation.ItemReasoning, Text: d.Reasoning, Offset: a.thought})
		a.thought += utf16Len(d.Reasoning)
	}
	if d.Content != "" {
		if a.said == 0 {
			a.answered = time.Now().UTC()
		}
		out = append(out, store.Delta{Turn: turn, Item: a.message, Kind: conversation.ItemAgentMessage, Text: d.Content, Offset: a.said})
		a.said += utf16Len(d.Content)
	}
	return out
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func (a *modelAnswer) entries(turn string, resp llm.ChatResponse, stats conversation.ContextStats) []conversation.Entry {
	entries := []conversation.Entry{{Turn: turn, Body: conversation.ModelResponded{Response: a.response, Usage: usage(resp), Stats: stats, Native: resp.Message.Native}}}
	if text := resp.Message.ReasoningContent; text != "" {
		thinking := conversation.Reasoning{Text: text, Response: a.response, Started: cmp.Or(a.began, a.sent), Ended: cmp.Or(a.answered, time.Now().UTC())}
		entries = append(entries, conversation.Entry{Turn: turn, Item: a.reasoning, Body: thinking})
	}
	if text := resp.Message.Content; text != "" {
		entries = append(entries, conversation.Entry{Turn: turn, Item: a.message, Body: conversation.AgentMessage{Text: text, Response: a.response}})
	}
	return entries
}

func checkResponse(resp llm.ChatResponse, choice llm.ToolChoice) error {
	if len(resp.Message.ToolCalls) > 0 {
		if choice == llm.ToolChoiceNone {
			return errors.New("the model called tools after tool use stopped")
		}
		return nil
	}
	if resp.FinishReason == "length" {
		return errors.New("the answer was cut off by the model's output limit")
	}
	if strings.TrimSpace(resp.Message.Content) == "" {
		return fmt.Errorf("the model returned neither a tool call nor an answer (finish_reason=%s)", resp.FinishReason)
	}
	return nil
}

func usage(resp llm.ChatResponse) conversation.Usage {
	u := resp.Usage
	return conversation.Usage{InputTokens: u.PromptTokens, CachedInputTokens: u.CachedPromptTokens,
		CacheWriteInputTokens: u.CacheWritePromptTokens, OutputTokens: u.CompletionTokens}
}

func (r *Runner) recall(ctx context.Context, s *step) (*conversation.Recalled, error) {
	if !s.role.Recalls || !s.settings.Memory {
		return nil, nil
	}
	// Re-rank on new input or a checkpoint, not on every tool result.
	// Consecutive partial checkpoints can reuse the same persisted recall.
	var previous conversation.Recalled
	refresh := false
	for _, it := range slices.Backward(s.items) {
		switch it.Kind {
		case conversation.ItemUserMessage, conversation.ItemCompaction:
			refresh = true
		case conversation.ItemAgentMessage, conversation.ItemToolCall, conversation.ItemMemory:
			if !refresh {
				return nil, nil
			}
		}
		if it.Kind == conversation.ItemMemory {
			previous = conversation.Recalled{Text: it.Text, Memories: it.Memories}
			break
		}
	}
	place := memory.Local(s.th.Workspace)
	var memories []memory.Memory
	err := r.st.Read(ctx, func(rd store.Reader) (err error) {
		memories, err = rd.Memories(s.th.User, memory.GlobalPlace, place)
		return err
	})
	if err != nil {
		return nil, err
	}
	recalled := memory.Recall(memories, s.window.MemoryBudget(), latestUserText(s.items))
	if previous.Text == recalled.Text && slices.Equal(previous.Memories, recalled.Memories) {
		return nil, nil
	}
	return &recalled, nil
}

func latestUserText(items []conversation.Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == conversation.ItemUserMessage {
			text := items[i].Text
			switch strings.ToLower(strings.TrimSpace(text)) {
			case "继续", "继续吧", "继续。", "continue", "go on", "keep going":
				continue
			}
			return text
		}
	}
	return ""
}

func (r *Runner) input(ctx context.Context, s *step) (prompt.Context, error) {
	var found []skill.Skill
	err := r.st.Read(ctx, func(rd store.Reader) (err error) {
		found, err = rd.Skills(s.th.User)
		return err
	})
	if err != nil {
		return prompt.Context{}, fmt.Errorf("run: the skills of %s: %w", s.role.Name, err)
	}
	var skills []prompt.Skill
	for _, f := range found {
		if slices.Contains(f.Roles, string(s.role.Name)) {
			skills = append(skills, prompt.Skill{Name: f.Name, Description: f.Description})
		}
	}
	system := prompt.System{Role: s.role, Agent: r.name, Prompt: r.prompt, Skills: skills, Instructions: s.workspace.Instructions}
	system.Tools = s.sent
	inProject := slices.ContainsFunc(slices.Concat(s.sent, s.deferred), func(t prompt.Tool) bool { return t.Provider == agent.WorkspaceProvider })
	if inProject && r.environment != nil && s.workspace.Kind != account.HubWorkspace {
		if system.Environment, err = r.environment(ctx, s.th.User, s.workspace.Environment); err != nil {
			return prompt.Context{}, fmt.Errorf("run: the environment of the conversation: %w", err)
		}
	}
	if inProject {
		system.Project = s.workspace.Root
	}
	return prompt.Context{
		Connection: s.turn.Model.Connection, OmitMemory: !s.role.Recalls || !s.settings.Memory,
		Items: s.items, Responses: s.v.Responses, Parts: s.window.SystemParts(system, s.deferred), Tools: prompt.Specs(s.sent),
	}, nil
}

func (r *Runner) compact(ctx context.Context, s *step, req prompt.Request) error {
	response := uuid.NewString()
	resp, err := r.send(ctx, s, response, req, nil, llm.ToolChoiceNone, nil)
	if err == nil {
		err = checkResponse(resp, llm.ToolChoiceNone)
	}
	if err != nil {
		return fmt.Errorf("run: compaction: %w (the request carried %d tokens)", err, req.Stats.CalibratedTokens)
	}
	// The next step rebuilds from the committed view, including any input
	// that arrived while summarizing. Keep rendering out of the write lock.
	return r.append(ctx, s.th.ID,
		conversation.Entry{Turn: s.turn.ID, Body: conversation.ModelResponded{Response: response, Usage: usage(resp), Stats: req.Stats, Compaction: true}},
		conversation.Entry{Turn: s.turn.ID, Item: uuid.NewString(), Body: conversation.Compacted{Summary: strings.TrimSpace(resp.Message.Content), Through: req.Through, ThroughSeq: req.ThroughSeq, Response: response, Stats: req.Stats}})
}

func (r *Runner) send(ctx context.Context, s *step, call string, req prompt.Request, tools []llm.ToolSpec, choice llm.ToolChoice, onDelta func(llm.Delta)) (llm.ChatResponse, error) {
	client, err := r.models.Client(s.th.User, s.turn.Model)
	if err != nil {
		return llm.ChatResponse{}, fmt.Errorf("the model client of the user: %w", err)
	}
	redactor := redact.New(s.settings.RedactionKey)
	mask := func(text string) string { return text }
	if s.settings.Redaction {
		mask = redactor.Mask
	}
	// The model is sent the system prompt as one text; the parts are kept for
	// the record only while masking them one by one gives that same text.
	system, parts := mask(req.System), req.SystemParts
	if parts != nil {
		masked := make([]string, len(parts))
		for i, part := range parts {
			masked[i] = mask(part)
		}
		if system == "" || strings.Join(masked, "\n\n") != system {
			masked = []string{system}
		}
		parts = masked
	}
	messages := make([]llm.ChatMessage, 0, len(req.Messages)+1)
	messages = append(messages, llm.ChatMessage{Role: llm.RoleSystem, Content: system})
	for _, m := range req.Messages {
		m.Content, m.ReasoningContent = mask(m.Content), mask(m.ReasoningContent)
		if m.Parts, err = r.parts(ctx, m.Parts, mask); err != nil {
			return llm.ChatResponse{}, err
		}
		m.ToolCalls = slices.Clone(m.ToolCalls)
		for i := range m.ToolCalls {
			m.ToolCalls[i].Arguments = mask(m.ToolCalls[i].Arguments)
		}
		messages = append(messages, m)
	}
	if err := r.recordPrompt(ctx, s, call, req, parts, messages[1:], tools); err != nil {
		return llm.ChatResponse{}, err
	}
	content, reasoning := redactor.Stream(), redactor.Stream()
	resp, err := client.Chat(ctx, llm.ChatRequest{Model: s.turn.Model, Messages: messages, Tools: tools, ToolChoice: choice,
		InputTokens: req.Stats.CalibratedTokens}, func(d llm.Delta) {
		llm.Emit(onDelta, llm.Delta{Content: content.Write(d.Content), Reasoning: reasoning.Write(d.Reasoning)})
	})
	llm.Emit(onDelta, llm.Delta{Content: content.Flush(), Reasoning: reasoning.Flush()})
	resp.Message.Content = redactor.Restore(resp.Message.Content)
	resp.Message.ReasoningContent = redactor.Restore(resp.Message.ReasoningContent)
	for i := range resp.Message.ToolCalls {
		resp.Message.ToolCalls[i].Arguments = redactor.RestoreJSON(resp.Message.ToolCalls[i].Arguments)
	}
	return resp, err
}

// sentMessage is a message as it was sent, the provider's own bytes for an
// assistant message included: those are what it is given back next time.
type sentMessage struct {
	llm.ChatMessage
	Native []byte `json:"native,omitempty"`
}

// recordPrompt keeps what a call was sent, a segment at a time. The text of a
// segment is stored once for the thread, so the steps of a turn that carry the
// same message again cost only its place.
func (r *Runner) recordPrompt(ctx context.Context, s *step, call string, req prompt.Request, system []string, sent []llm.ChatMessage, tools []llm.ToolSpec) error {
	messages := make([]string, len(sent))
	for i, m := range sent {
		// An image is its attachment's bytes; the record names the attachment
		// rather than keeping it a second time.
		m.Parts = slices.Clone(m.Parts)
		for j := range m.Parts {
			m.Parts[j].Data = nil
		}
		raw, err := json.Marshal(sentMessage{ChatMessage: m, Native: m.Native})
		if err != nil {
			return fmt.Errorf("run: message %d of the call: %w", i, err)
		}
		messages[i] = string(raw)
	}
	p := store.Prompt{Call: call, Turn: s.turn.ID, Model: s.turn.Model.Name, At: time.Now().UTC(),
		Tokens: req.Stats.CalibratedTokens, System: system, Messages: messages}
	if len(tools) > 0 {
		raw, err := json.Marshal(tools)
		if err != nil {
			return fmt.Errorf("run: the tools of the call: %w", err)
		}
		p.Tools = string(raw)
	}
	return r.st.Update(ctx, func(tx store.Tx) error { return tx.PutPrompt(s.th.ID, p) })
}

func (r *Runner) parts(ctx context.Context, parts []llm.ContentPart, mask func(string) string) ([]llm.ContentPart, error) {
	out := slices.Clone(parts)
	for i, p := range out {
		data, err := r.attachments.Get(ctx, p.Path)
		if err != nil {
			return nil, fmt.Errorf("run: attachment %s: %w", p.Name, err)
		}
		if p.Type == llm.PartImage {
			out[i].Data = data
		} else {
			out[i].Text = mask(prompt.AttachmentText(p.Name, string(data), p.TextBudget))
		}
	}
	return out, nil
}
