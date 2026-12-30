package llm

import (
	"net/http/httptest"
	"testing"
)

func TestOpenAIReasoningEffort(t *testing.T) {
	on, off := true, false
	cases := []struct {
		effort   string
		thinking *bool
	}{
		{"high", &off}, {"", nil}, {"none", &on}, {"minimal", nil},
		{"low", nil}, {"medium", nil}, {"xhigh", nil}, {"max", nil},
		{"default", nil}, {"default", &off}, {"", &on},
	}
	fake := &fakeOpenAI{}
	for range cases {
		fake.streams = append(fake.streams, openAITurn())
	}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := NewOpenAI(srv.URL, "key", 1, map[string]Limits{"local": {Context: 65536, Output: 8192}})
	parent, err := WithReasoningEffort(t.Context(), "medium")
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range cases {
		ctx, err := WithReasoningEffort(parent, tc.effort)
		if err != nil {
			t.Fatal(err)
		}
		req := ChatRequest{Model: Model{Name: "local", Thinking: tc.thinking}, Messages: []ChatMessage{{Role: RoleUser, Content: "hello"}}}
		if _, err := c.Chat(ctx, req, nil); err != nil {
			t.Fatal(err)
		}
		body := fake.bodies[i]
		if _, ok := body["thinking_token_budget"]; ok {
			t.Errorf("sent thinking budget for %q", tc.effort)
		}
		effort, hasEffort := body["reasoning_effort"]
		enabled, hasSwitch := body["enable_thinking"]
		if tc.effort == "" || tc.effort == "default" {
			if hasEffort || hasSwitch != (tc.thinking != nil) || tc.thinking != nil && enabled != *tc.thinking {
				t.Errorf("wrong catalog settings for %q: %v", tc.effort, body)
			}
		} else if effort != tc.effort || hasSwitch {
			t.Errorf("wrong effort settings for %q: %v", tc.effort, body)
		}
	}
	if _, err := WithReasoningEffort(t.Context(), "invalid"); err == nil {
		t.Fatal("accepted an invalid effort")
	}
}
