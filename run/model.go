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
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/ollupi/ollupi/agent"
	"github.com/ollupi/ollupi/conversation"
	"github.com/ollupi/ollupi/memory"
	"github.com/ollupi/ollupi/pkg/llm"
	"github.com/ollupi/ollupi/pkg/redact"
	"github.com/ollupi/ollupi/prompt"
	"github.com/ollupi/ollupi/skill"
	"github.com/ollupi/ollupi/store"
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
		// A steer during retrieval invalidates this snapshot. Leave the new
		// message last so the next step ranks notes for it.
		_, err := r.commitGeneration(ctx, s, nil, []conversation.Entry{
			{Turn: s.turn.ID, Item: uuid.NewString(), Body: *recalled},
		}, false)
		return err
	}
	in, err := r.input(ctx, s)
	if err != nil {
		return err
	}
	b := recoveryOf(s)
	recovering := b.kind != ""
	limit := 0
	if recovering {
		if err := b.check(ctx, s.role.MaxModelCalls); err != nil {
			return r.modelFailure(ctx, s, b, err, nil)
		}
		limit = int(min(int64(s.window.OutputLimit()), b.remaining))
		in.Tail = b.tail(a.NoTools || len(in.Tools) == 0)
	} else if !a.NoTools && len(in.Tools) > 0 {
		in.Tail = append(in.Tail, s.delegation...)
	}
	choice := llm.ToolChoiceAuto
	if a.NoTools {
		choice = llm.ToolChoiceNone
	}
	in.CountTokens = r.promptCounter(ctx, s, in.Tools, choice, limit)
	req, err := s.window.Next(in)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if recovering {
			return r.modelFailure(ctx, s, b, err, nil)
		}
		return fmt.Errorf("run: %w", err)
	}
	if req.NeedsCompaction {
		return r.compact(ctx, s, req)
	}

	ans := modelAnswer{response: uuid.NewString(), message: cmp.Or(b.item, uuid.NewString()), reasoning: uuid.NewString(), sent: time.Now().UTC(), said: utf16Len(b.text)}
	publish := func(d llm.Delta) {
		if ctx.Err() != nil {
			return
		}
		var events []store.Event
		for _, delta := range ans.hear(s.turn.ID, d) {
			events = append(events, store.Event{User: s.th.User, Thread: s.th.ID, Delta: &delta})
		}
		r.st.Feed().Publish(events, nil)
	}
	// With a prefix, wait for the complete continuation before publishing it.
	// It may echo an arbitrary part of the text already sent to the client.
	stream := publish
	if b.text != "" {
		stream = nil
	}
	resp, err := r.send(ctx, s, ans.response, req, in.Tools, choice, limit, stream)
	record := conversation.ModelResponded{Response: ans.response, Usage: usage(resp), Stats: req.Stats, Recovery: recovering}
	if recovering {
		b.total++
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil {
		if empty := resp.StoppedEmpty(); empty || resp.OutputLimited() {
			// Reject the whole batch before prepare, approval or native replay. A
			// syntactically valid prefix does not prove a streamed batch is complete.
			record.Truncated = &conversation.Truncation{StoppedEmpty: empty, Kind: resp.CutKind(), Item: ans.message,
				RequestedOutput: resp.RequestedOutput,
				ReasoningTokens: resp.Usage.ReasoningTokens, ReasoningRunes: utf8.RuneCountInString(resp.Message.ReasoningContent)}
		} else {
			err = checkResponse(resp, choice)
		}
	}
	if err != nil {
		return r.modelFailure(ctx, s, b, err, &record)
	}
	m := &resp.Message
	if b.text != "" {
		visible := strings.TrimSpace(m.Content) != ""
		m.Content = novelText(b.text, m.Content)
		if visible && len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) == "" {
			return r.modelFailure(ctx, s, b, errors.New("repeated output without progress"), &record)
		}
		if b.kind == "tools" && m.Content != "" && !strings.HasSuffix(b.text, "\n") {
			m.Content = "\n" + m.Content
		}
		publish(llm.Delta{Content: m.Content})
	}
	var entries []conversation.Entry
	if cut := record.Truncated; cut != nil {
		if strings.TrimSpace(m.Content) != "" {
			cut.Text = m.Content
		}
		entries = []conversation.Entry{{Turn: s.turn.ID, Body: record}}
	} else {
		record.Native = m.Native
		if b.text != "" {
			m.Content = b.text + m.Content
			// A native text message would replay only the last fragment. Preserve
			// signed tool blocks when the model resumed work with a tool instead.
			if len(m.ToolCalls) == 0 {
				record.Native = nil
			}
		}
		entries = ans.entries(s.turn.ID, *m, record)
		var seen map[string]bool
		if b.toolCutSeq != 0 && len(m.ToolCalls) > 0 {
			seen = priorCalls(s, m.ToolCalls, b.toolCutSeq)
		}
		for _, call := range m.ToolCalls {
			entries = append(entries, r.decide(ctx, s, ans.response, call, seen)...)
		}
	}
	return r.commitAnswer(ctx, s, b, record, entries)
}

// commitAnswer records a response unless the conversation moved on while it was
// generated. A new user message supersedes any response. A background report
// supersedes only a final answer, which would otherwise end the turn unheard;
// after tool calls the model is asked again and reads the report then.
func (r *Runner) commitAnswer(ctx context.Context, s *step, b recovery, record conversation.ModelResponded, entries []conversation.Entry) error {
	final := record.Truncated == nil && !slices.ContainsFunc(entries, func(e conversation.Entry) bool {
		_, ok := e.Body.(conversation.ToolCall)
		return ok
	})
	committed, err := r.commitGeneration(ctx, s, &record, entries, final)
	if err == nil && committed {
		if record.Truncated != nil {
			b.logCut(s.turn.ID, record.Truncated, record.Usage)
		} else if record.Recovery {
			b.log(s.turn.ID, "resumed", b.kind, record.Usage)
		}
	}
	return err
}

func heardSince(v conversation.View, turn string, head int64, final bool) bool {
	return slices.ContainsFunc(v.ItemsOf(turn), func(it conversation.Item) bool {
		return it.Seq > head && (it.Kind == conversation.ItemUserMessage || final && it.Kind == conversation.ItemReport)
	})
}

// Superseded rechecks the inference in the final failure transaction.
// A user may have steered after ModelFailed but before TurnEnded.
func (x *Execution) Superseded(rd store.Reader) (bool, error) {
	if x.modelHead == 0 {
		return false, nil
	}
	v, err := rd.WorkingView(x.thread)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	active, ok := v.Active()
	return !ok || active.ID != x.turn || heardSince(v, x.turn, x.modelHead, false), nil
}

// Successful and failed requests must both yield to newer input.
func (r *Runner) commitGeneration(ctx context.Context, s *step, record *conversation.ModelResponded, entries []conversation.Entry, final bool) (bool, error) {
	committed := false
	err := r.st.Update(ctx, func(tx store.Tx) error {
		v, err := tx.WorkingView(s.th.ID)
		if err != nil {
			return err
		}
		if active, ok := v.Active(); !ok || active.ID != s.turn.ID {
			return nil
		}
		if heardSince(v, s.turn.ID, s.v.Head, final) {
			// Charge a superseded generation without attaching its text or
			// actions to what the conversation has since heard.
			if record == nil || record.Usage == (conversation.Usage{}) {
				return nil
			}
			ledger := *record
			ledger.Truncated, ledger.Native = nil, nil
			entries = []conversation.Entry{{Turn: s.turn.ID, Body: ledger}}
		} else {
			committed = true
		}
		return tx.Advance(s.th.ID, entries...)
	})
	return committed, err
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

func (a *modelAnswer) entries(turn string, m llm.ChatMessage, record conversation.ModelResponded) []conversation.Entry {
	entries := []conversation.Entry{{Turn: turn, Body: record}}
	if text := m.ReasoningContent; text != "" {
		thinking := conversation.Reasoning{Text: text, Response: a.response, Started: cmp.Or(a.began, a.sent), Ended: cmp.Or(a.answered, time.Now().UTC())}
		entries = append(entries, conversation.Entry{Turn: turn, Item: a.reasoning, Body: thinking})
	}
	if text := m.Content; text != "" {
		entries = append(entries, conversation.Entry{Turn: turn, Item: a.message, Body: conversation.AgentMessage{Text: text, Response: a.response}})
	}
	return entries
}

func checkResponse(resp llm.ChatResponse, choice llm.ToolChoice) error {
	if resp.OutputLimited() {
		return errors.New("the answer was cut off by the model's output limit")
	}
	if len(resp.Message.ToolCalls) > 0 {
		if choice == llm.ToolChoiceNone {
			return errors.New("the model called tools after tool use stopped")
		}
		ids := map[string]bool{}
		for _, call := range resp.Message.ToolCalls {
			if call.ID == "" || call.Name == "" || ids[call.ID] {
				return errors.New("missing tool identity or duplicate call ID in response")
			}
			ids[call.ID] = true
		}
		return nil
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
	recalled, err := r.memory.Recall(ctx, memory.RecallRequest{
		User: s.th.User, Workspace: s.th.Workspace,
		Query: latestUserText(s.items), TokenBudget: s.window.MemoryBudget(),
	})
	if err != nil {
		return nil, err
	}
	if previous.Text == recalled.Text && slices.Equal(previous.Memories, recalled.Memories) {
		return nil, nil
	}
	return &recalled, nil
}

func latestUserText(items []conversation.Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == conversation.ItemUserMessage && !conversation.IsContinuation(items[i].Text) {
			return items[i].Text
		}
	}
	return ""
}

func (r *Runner) input(ctx context.Context, s *step) (prompt.Context, error) {
	var skills []skill.Summary
	err := r.st.Read(ctx, func(rd store.Reader) (err error) {
		skills, err = rd.SkillCatalog(s.th.User, string(agent.CurrentName(s.role.Name)))
		return err
	})
	if err != nil {
		return prompt.Context{}, fmt.Errorf("run: the skills of %s: %w", s.role.Name, err)
	}
	system := prompt.System{Role: s.role, Agent: r.name, Prompt: r.prompt, Skills: skills, Instructions: s.workspace.Instructions}
	// A named skill can be activated directly, including when its description
	// did not fit the short catalog. Only promote an already authorized tool.
	for i := len(s.items) - 1; i >= 0 && s.items[i].Turn == s.turn.ID; i-- {
		if s.items[i].Kind != conversation.ItemUserMessage {
			continue
		}
		text := strings.ToLower(s.items[i].Text)
		for _, sk := range skills {
			if strings.Contains(text, strings.ToLower(sk.Name)) {
				s.sent, s.deferred = prompt.Promote(s.sent, s.deferred, "activate_skill")
				break
			}
		}
		break
	}
	system.Tools = s.sent
	inProject := slices.ContainsFunc(slices.Concat(s.sent, s.deferred), func(t prompt.Tool) bool { return t.Provider == agent.WorkspaceProvider })
	if inProject && r.environment != nil && !s.role.LazyWorkspace {
		if system.Environment, err = r.environment(ctx, s.th.User, s.workspace.Environment, s.fullAccess); err != nil {
			return prompt.Context{}, fmt.Errorf("run: the environment of the conversation: %w", err)
		}
	}
	if inProject {
		system.Project = s.workspace.Root
	}
	in := prompt.Context{
		Connection: s.turn.Model.Connection, OmitMemory: !s.role.Recalls || !s.settings.Memory,
		Items: s.items, Responses: s.v.Responses,
	}
	if len(s.visible) > 0 && s.window.Inline(&in, system, s.visible, s.role.Core) {
		return in, nil
	}
	in.Parts = s.window.SystemParts(system, s.deferred)
	in.Tools = prompt.Specs(s.sent)
	return in, nil
}

func (r *Runner) compact(ctx context.Context, s *step, req prompt.Request) error {
	response := uuid.NewString()
	resp, err := r.send(ctx, s, response, req, nil, llm.ToolChoiceNone, 0, nil)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil {
		err = checkResponse(resp, llm.ToolChoiceNone)
	}
	if err != nil {
		cause := fmt.Errorf("compaction: %w (the request carried %d tokens)", err, req.Stats.CalibratedTokens)
		return r.modelFailure(ctx, s, recoveryOf(s), cause, &conversation.ModelResponded{Response: response, Usage: usage(resp), Stats: req.Stats, Compaction: true})
	}
	// The next step rebuilds from the committed view, including any input
	// that arrived while summarizing. Keep rendering out of the write lock.
	return r.append(ctx, s.th.ID,
		conversation.Entry{Turn: s.turn.ID, Body: conversation.ModelResponded{Response: response, Usage: usage(resp), Stats: req.Stats, Compaction: true}},
		conversation.Entry{Turn: s.turn.ID, Item: uuid.NewString(), Body: conversation.Compacted{Summary: strings.TrimSpace(resp.Message.Content), Through: req.Through, ThroughSeq: req.ThroughSeq, Response: response, Stats: req.Stats}})
}

// A failed optional measurement leaves the ordinary estimator in charge.
// Stop probing the same connection for the rest of this step on failure.
func (r *Runner) promptCounter(ctx context.Context, s *step, tools []llm.ToolSpec, choice llm.ToolChoice, limit int) func(prompt.Request) int {
	count := llm.CounterFor(s.client, s.turn.Model.Name)
	if count == nil {
		return nil
	}
	return func(req prompt.Request) int {
		if count == nil || ctx.Err() != nil {
			return 0
		}
		specs, mode, ceiling := tools, choice, limit
		if req.NeedsCompaction {
			specs, mode, ceiling = nil, llm.ToolChoiceNone, 0
		}
		chat, _, err := r.prepareChat(ctx, s, req, specs, mode, ceiling, redact.New(s.settings.RedactionKey))
		if err != nil {
			return 0
		}
		n, err := count(ctx, chat)
		if err != nil || n <= 0 {
			count = nil
			return 0
		}
		return n
	}
}

// Counting and generation use identical masking, attachments and tool declarations.
// Only the request sent for generation goes into the conversation log.
func (r *Runner) prepareChat(ctx context.Context, s *step, req prompt.Request, tools []llm.ToolSpec, choice llm.ToolChoice, limit int, redactor *redact.Redactor) (llm.ChatRequest, []string, error) {
	var err error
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
			return llm.ChatRequest{}, nil, err
		}
		m.ToolCalls = slices.Clone(m.ToolCalls)
		for i := range m.ToolCalls {
			m.ToolCalls[i].Arguments = mask(m.ToolCalls[i].Arguments)
		}
		messages = append(messages, m)
	}
	return llm.ChatRequest{Model: s.turn.Model, Messages: messages, Tools: tools, ToolChoice: choice,
		InputTokens: req.Stats.CalibratedTokens, OutputLimit: limit, Recovery: limit > 0}, parts, nil
}

func (r *Runner) send(ctx context.Context, s *step, call string, req prompt.Request, tools []llm.ToolSpec, choice llm.ToolChoice, limit int, onDelta func(llm.Delta)) (llm.ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return llm.ChatResponse{}, err
	}
	redactor := redact.New(s.settings.RedactionKey)
	chat, parts, err := r.prepareChat(ctx, s, req, tools, choice, limit, redactor)
	if err != nil {
		return llm.ChatResponse{}, err
	}
	if err := r.recordPrompt(ctx, s, call, req, parts, chat.Messages[1:], tools); err != nil {
		return llm.ChatResponse{}, err
	}
	content, reasoning := redactor.Stream(), redactor.Stream()
	resp, err := s.client.Chat(ctx, chat, func(d llm.Delta) {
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
