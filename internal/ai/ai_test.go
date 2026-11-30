package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnthropicMessages(t *testing.T) {
	raw := json.RawMessage(`[{"type":"thinking","thinking":"","signature":"sig"},{"type":"tool_use","id":"t1","name":"read_items","input":{"collection":"notes"}}]`)
	turns := []Turn{
		{Role: "user", Text: "hi"},
		{Role: "assistant", Raw: raw, Source: "anthropic/claude-opus-5-5", ToolCalls: []ToolCall{{ID: "t1", Name: "read_items", Input: json.RawMessage(`{}`)}}},
		{Role: "user", ToolResults: []ToolResult{{ID: "t1", Content: "[]"}}},
		{Role: "user", Text: "and?"},
	}
	b, _ := json.Marshal(anthropicMessages(turns, "anthropic/claude-opus-5-5"))
	s := string(b)
	if !strings.Contains(s, `"signature":"sig"`) || !strings.Contains(s, `"tool_use_id":"t1"`) || strings.Count(s, `"role":"user"`) != 2 {
		t.Errorf("messages: %s", s)
	}
	// Another model rebuilds the turn instead of replaying raw content.
	b, _ = json.Marshal(anthropicMessages(turns, "anthropic/claude-sonnet-5-5"))
	if strings.Contains(string(b), "signature") || !strings.Contains(string(b), `"type":"tool_use"`) {
		t.Errorf("rebuilt: %s", b)
	}
}

func TestAnthropicProvider(t *testing.T) {
	var body map[string]any
	var beta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		beta = r.Header.Get("anthropic-beta")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","stop_reason":"tool_use",
			"content":[{"type":"thinking","thinking":"","signature":"abc"},{"type":"text","text":"Let me look."},{"type":"tool_use","id":"tu_1","name":"read_items","input":{"collection":"notes"}}],
			"usage":{"input_tokens":12,"output_tokens":7}}`))
	}))
	defer srv.Close()
	p, _ := New(Config{Kind: "anthropic", APIKey: "k", BaseURL: srv.URL})
	reply, err := p.Complete(context.Background(), Request{Model: "claude-opus-5-5", System: "sys", Turns: []Turn{{Role: "user", Text: "hi"}},
		Tools: []Tool{{Name: "read_items", Description: "Read", Schema: json.RawMessage(`{"type":"object"}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Turn.Text != "Let me look." || len(reply.Turn.ToolCalls) != 1 || string(reply.Turn.ToolCalls[0].Input) != `{"collection":"notes"}` ||
		reply.InputTokens != 12 || !strings.Contains(string(reply.Turn.Raw), `"signature":"abc"`) {
		t.Errorf("reply: %+v", reply)
	}
	if body["model"] != "claude-opus-5-5" || body["fallbacks"] != "default" || !strings.Contains(beta, "server-side-fallback") {
		t.Errorf("request: %v (beta %q)", body, beta)
	}
	tools, _ := json.Marshal(body["tools"])
	if !strings.Contains(string(tools), `"input_schema"`) {
		t.Errorf("tools: %s", tools)
	}
}

func TestOpenAICompatible(t *testing.T) {
	var body map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"content":null,"tool_calls":[{"id":"c1","type":"function",
			"function":{"name":"read_items","arguments":"{\"collection\":\"notes\"}"}}]}}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`))
	}))
	defer srv.Close()
	p, _ := New(Config{Kind: "openai_compatible", APIKey: "k", BaseURL: srv.URL})
	reply, err := p.Complete(context.Background(), Request{Model: "m", System: "sys",
		Turns: []Turn{{Role: "user", Text: "hi"}, {Role: "assistant", ToolCalls: []ToolCall{{ID: "c0", Name: "x", Input: json.RawMessage(`{}`)}}},
			{Role: "user", ToolResults: []ToolResult{{ID: "c0", Content: "ok"}}}},
		Tools: []Tool{{Name: "read_items", Schema: json.RawMessage(`{"type":"object"}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer k" || len(reply.Turn.ToolCalls) != 1 || reply.Turn.ToolCalls[0].Name != "read_items" || reply.OutputTokens != 3 {
		t.Errorf("reply: %+v (auth %q)", reply, auth)
	}
	msgs, _ := json.Marshal(body["messages"])
	if !strings.Contains(string(msgs), `"role":"tool"`) || !strings.Contains(string(msgs), `"tool_call_id":"c0"`) {
		t.Errorf("messages: %s", msgs)
	}
	if _, err := New(Config{Kind: "openai_compatible"}); err == nil {
		t.Error("compatible provider without a base URL")
	}
}
