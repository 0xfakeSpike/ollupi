package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/respjson"
	"github.com/openai/openai-go/packages/ssestream"
	"github.com/openai/openai-go/shared"
)

type OpenAI struct {
	connection
	client openai.Client
}

func NewOpenAI(baseURL, apiKey string, calls int, limits map[string]Limits) *OpenAI {
	opts := []option.RequestOption{option.WithEnvironmentProduction(), option.WithAPIKey(apiKey), option.WithMaxRetries(retries),
		option.WithHTTPClient(openAIHTTP), option.WithHeaderDel("OpenAI-Organization"), option.WithHeaderDel("OpenAI-Project")}
	if apiKey == "" {
		opts = append(opts, option.WithHeaderDel("Authorization"))
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	conn := newConnection(calls, limits)
	conn.discovery = &discovery{base: baseURL, key: apiKey, models: map[string]modelInfo{}}
	return &OpenAI{connection: conn, client: openai.NewClient(opts...)}
}

func (c *OpenAI) TokenCounter(model string) TokenCounter {
	if !strings.EqualFold(c.discovery.info(model).Owner, "splash") {
		return nil
	}
	return func(ctx context.Context, req ChatRequest) (int, error) {
		if req.Model.Name != model {
			return 0, fmt.Errorf("llm: unexpected model for token count")
		}
		limits, err := c.Limits(model)
		if err != nil {
			return 0, err
		}
		// Counting runs during prompt preparation. The scheduler's reservation
		// must remain available to the subsequent streaming call.
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		params, opts, err := chatParams(ctx, req, limits.outputFor(req))
		if err != nil {
			return 0, err
		}
		var result struct {
			Input int `json:"input_tokens"`
		}
		opts = append(opts, option.WithMaxRetries(0))
		client := c.client
		client.Options = append([]option.RequestOption(nil), client.Options...)
		if err := client.Post(ctx, "chat/completions/count_tokens", params, &result, opts...); err != nil {
			return 0, err
		}
		if result.Input <= 0 {
			return 0, fmt.Errorf("llm: invalid count_tokens response")
		}
		return result.Input, nil
	}
}

func chatParams(ctx context.Context, req ChatRequest, maxTokens int) (openai.ChatCompletionNewParams, []option.RequestOption, error) {
	// Answer() reaches zero when the input already fills a window too small to
	// reserve a quarter of it (Context under 4 tokens). Servers disagree about
	// max_tokens 0 — some answer nothing, some ignore it as "no limit" — so the
	// smallest budget is one token rather than none.
	maxTokens = max(maxTokens, 1)

	params := openai.ChatCompletionNewParams{
		Model:     shared.ChatModel(req.Model.Name),
		MaxTokens: openai.Int(int64(maxTokens)),
		Messages:  make([]openai.ChatCompletionMessageParamUnion, 0, len(req.Messages)),

		StreamOptions: openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)},
	}
	for i, message := range req.Messages {
		converted, err := toMessageParam(message)
		if err != nil {
			return params, nil, fmt.Errorf("llm.OpenAI: message %d: %w", i, err)
		}
		params.Messages = append(params.Messages, converted)
	}
	if len(req.Tools) > 0 {
		params.Tools = openAITools(req.Tools)
		params.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: openai.String(string(req.ToolChoice))}
		params.ParallelToolCalls = openai.Bool(true)
	}

	requestOptions := []option.RequestOption{option.WithJSONSet("stream", true)}
	// Send only the explicit override or catalog switch. The endpoint owns
	// the reasoning budget within max_tokens, including on retries.
	if effort := ReasoningEffortOverride(ctx); effort != "" {
		requestOptions = append(requestOptions, option.WithJSONSet("reasoning_effort", effort))
	} else if req.Model.Thinking != nil {
		requestOptions = append(requestOptions, option.WithJSONSet("enable_thinking", *req.Model.Thinking))
	}

	return params, requestOptions, nil
}

func (c *OpenAI) Chat(ctx context.Context, req ChatRequest, onDelta func(Delta)) (resp ChatResponse, err error) {
	maxTokens, release, err := c.begin(ctx, req)
	if err != nil {
		return ChatResponse{}, err
	}
	defer release()
	params, requestOptions, err := chatParams(ctx, req, maxTokens)
	if err != nil {
		return ChatResponse{}, err
	}
	client := c.client
	client.Options = append([]option.RequestOption(nil), client.Options...)
	sent := &capture{limit: errorBodyLimit}
	ctx = withCapture(ctx, sent)
	started := time.Now()
	var metrics *RequestMetrics
	var providerErr error
	if obs, _ := ctx.Value(metricsKey{}).(*requestObserver); obs != nil {
		metrics = &RequestMetrics{ID: obs.next.Add(1), StartMS: started.Sub(obs.start).Milliseconds(),
			MaxTokens: maxTokens, EstimatedInput: req.InputTokens,
			Recovery: req.Recovery, Outcome: "started"}
		obs.emit(*metrics)
		requestOptions = append(requestOptions, option.WithMiddleware(metrics.attempt))
		defer func() {
			metrics.DurationMS = time.Since(started).Milliseconds()
			if providerErr == nil {
				providerErr = err
			}
			metrics.Outcome = requestOutcome(resp, providerErr)
			metrics.Input, metrics.Cached = resp.Usage.PromptTokens, resp.Usage.CachedPromptTokens
			metrics.Output, metrics.Reasoning = resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens
			metrics.ToolCalls = len(resp.Message.ToolCalls)
			obs.emit(*metrics)
		}()
	}
	var raw *http.Response
	if err := client.Post(ctx, "chat/completions", params, &raw, requestOptions...); err != nil {
		providerErr = err
		return ChatResponse{}, requestError(err, sent.report(time.Since(started)))
	}
	c.discovery.observe(req.Model.Name, raw.Header.Get("Server"))
	stream := ssestream.NewStream[openai.ChatCompletionChunk](dataEvents{ssestream.NewDecoder(raw)}, nil)
	defer stream.Close()
	var acc streamAccumulator
	for stream.Next() {
		if metrics != nil && metrics.FirstChunkMS == nil {
			ms := time.Since(started).Milliseconds()
			metrics.FirstChunkMS = &ms
		}
		delta, err := acc.add(stream.Current())
		if err != nil {
			return ChatResponse{Usage: acc.usage}, err
		}
		Emit(onDelta, delta)
	}
	if err := stream.Err(); err != nil {
		providerErr = err
		return ChatResponse{Usage: acc.usage}, requestError(err, sent.report(time.Since(started)))
	}
	resp, err = acc.response()
	resp.RequestedOutput = maxTokens
	return resp, err
}

// The SDK dispatches an event on every blank line. A comment-only SSE
// heartbeat has no data fields and must not reach the JSON decoder.
type dataEvents struct{ ssestream.Decoder }

func (d dataEvents) Next() bool {
	for d.Decoder.Next() {
		if len(d.Event().Data) != 0 {
			return true
		}
	}
	return false
}

type streamAccumulator struct {
	sawChoice bool
	content   strings.Builder
	reasoning strings.Builder
	finish    string
	calls     []ToolCall
	usage     Usage
}

func (a *streamAccumulator) add(chunk openai.ChatCompletionChunk) (Delta, error) {
	if chunk.JSON.Usage.Valid() {
		a.usage = Usage{
			PromptTokens:       chunk.Usage.PromptTokens,
			CachedPromptTokens: chunk.Usage.PromptTokensDetails.CachedTokens,
			CompletionTokens:   chunk.Usage.CompletionTokens,
			ReasoningTokens:    chunk.Usage.CompletionTokensDetails.ReasoningTokens,
		}
	}
	if len(chunk.Choices) == 0 {
		return Delta{}, nil
	}
	a.sawChoice = true
	choice := chunk.Choices[0]
	if choice.FinishReason != "" {
		a.finish = choice.FinishReason
	}
	reasoning, err := extraString(choice.Delta.JSON.ExtraFields, "reasoning_content")
	if err != nil {
		return Delta{}, err
	}
	a.content.WriteString(choice.Delta.Content)
	a.reasoning.WriteString(reasoning)
	for _, part := range choice.Delta.ToolCalls {
		i := int(part.Index)
		if i < 0 || i > len(a.calls) {
			return Delta{}, fmt.Errorf("llm.OpenAI: tool call index %d out of order", part.Index)
		}
		if i == len(a.calls) {
			a.calls = append(a.calls, ToolCall{})
		}
		call := &a.calls[i]
		if part.ID != "" {
			call.ID = part.ID
		}
		call.Name += part.Function.Name
		call.Arguments += part.Function.Arguments
	}
	return Delta{Content: choice.Delta.Content, Reasoning: reasoning}, nil
}

func (a *streamAccumulator) response() (ChatResponse, error) {
	out := ChatResponse{Usage: a.usage, FinishReason: a.finish}
	if !a.sawChoice {
		return out, fmt.Errorf("llm.OpenAI: empty completion choices")
	}

	if a.finish == "" {
		return out, fmt.Errorf("llm.OpenAI: the stream ended before the response finished")
	}
	for _, call := range a.calls {
		if !out.OutputLimited() && (call.ID == "" || call.Name == "") {
			return out, fmt.Errorf("llm.OpenAI: tool call without id or function name")
		}
	}
	out.Message = ChatMessage{Role: RoleAssistant, Content: a.content.String(), ReasoningContent: a.reasoning.String(), ToolCalls: a.calls}
	return out, nil
}

// replayArguments keeps the arguments of a call taken from the history JSON, as
// a server reads them before the model runs: llama.cpp refuses a whole request
// whose replayed call carries arguments it cannot parse — a command cut off by
// the output limit ends mid-string — so such a call goes back as no arguments
// and the conversation can be sent again.
func replayArguments(args string) string {
	if !json.Valid([]byte(args)) {
		return "{}"
	}
	return args
}

func extraString(fields map[string]respjson.Field, name string) (string, error) {
	field, ok := fields[name]
	if !ok || field.Raw() == "" || field.Raw() == "null" {
		return "", nil
	}
	var text string
	if err := json.Unmarshal([]byte(field.Raw()), &text); err != nil {
		return "", fmt.Errorf("llm.OpenAI: decode %s: %w", name, err)
	}
	return text, nil
}

func openAITools(specs []ToolSpec) []openai.ChatCompletionToolParam {
	tools := make([]openai.ChatCompletionToolParam, 0, len(specs))
	for _, tool := range specs {
		tools = append(tools, openai.ChatCompletionToolParam{
			Function: shared.FunctionDefinitionParam{
				Name:        tool.Name,
				Description: openai.String(tool.Description),
				Parameters:  shared.FunctionParameters(tool.Parameters),
			},
		})
	}
	return tools
}

func toMessageParam(message ChatMessage) (openai.ChatCompletionMessageParamUnion, error) {
	switch message.Role {
	case RoleSystem:
		system := openai.SystemMessage(message.Content)
		if len(message.Tools) > 0 {
			system.OfSystem.SetExtraFields(map[string]any{"tools": openAITools(message.Tools)})
		}
		return system, nil
	case RoleUser:
		if len(message.Parts) == 0 {
			return openai.UserMessage(message.Content), nil
		}
		parts, err := userParts(message, openai.TextContentPart, func(p ContentPart) openai.ChatCompletionContentPartUnionParam {
			return openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: "data:" + p.MimeType + ";base64," + base64.StdEncoding.EncodeToString(p.Data)})
		})
		if err != nil {
			return openai.ChatCompletionMessageParamUnion{}, err
		}
		return openai.UserMessage(parts), nil
	case RoleAssistant:
		var assistant openai.ChatCompletionAssistantMessageParam
		if message.Content != "" {
			assistant.Content.OfString = openai.String(message.Content)
		}
		for _, call := range message.ToolCalls {
			assistant.ToolCalls = append(assistant.ToolCalls, openai.ChatCompletionMessageToolCallParam{
				ID: call.ID,
				Function: openai.ChatCompletionMessageToolCallFunctionParam{
					Name:      call.Name,
					Arguments: replayArguments(call.Arguments),
				},
			})
		}
		if message.ReasoningContent != "" {
			assistant.SetExtraFields(map[string]any{"reasoning_content": message.ReasoningContent})
		}
		return openai.ChatCompletionMessageParamUnion{OfAssistant: &assistant}, nil
	case RoleTool:
		return openai.ToolMessage(message.Content, message.ToolCallID), nil
	default:
		return openai.ChatCompletionMessageParamUnion{}, fmt.Errorf("unsupported role %q", message.Role)
	}
}
