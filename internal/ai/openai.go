package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// openAICompatible speaks the chat completions API: OpenAI, Google's
// OpenAI-compatible endpoint, and self-hosted or gateway endpoints.
type openAICompatible struct {
	cfg  Config
	kind string
}

var httpClient = &http.Client{Timeout: 5 * time.Minute}

func (p *openAICompatible) Complete(ctx context.Context, r Request) (*Reply, error) {
	var msgs []map[string]any
	if r.System != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": r.System})
	}
	for _, t := range r.Turns {
		switch t.Role {
		case "assistant":
			m := map[string]any{"role": "assistant", "content": t.Text}
			if len(t.ToolCalls) > 0 {
				calls := make([]map[string]any, len(t.ToolCalls))
				for i, c := range t.ToolCalls {
					calls[i] = map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": string(c.Input)}}
				}
				m["tool_calls"] = calls
			}
			msgs = append(msgs, m)
		default:
			for _, res := range t.ToolResults {
				content := res.Content
				if res.IsError {
					content = "Error: " + content
				}
				msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": res.ID, "content": content})
			}
			if t.Text != "" {
				msgs = append(msgs, map[string]any{"role": "user", "content": t.Text})
			}
		}
	}
	body := map[string]any{"model": r.Model, "messages": msgs}
	if r.MaxTokens > 0 {
		body["max_completion_tokens"] = r.MaxTokens
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, len(r.Tools))
		for i, t := range r.Tools {
			tools[i] = map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Schema}}
		}
		body["tools"] = tools
	}
	if len(r.JSONSchema) > 0 {
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "result", "schema": r.JSONSchema}}
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(p.cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if p.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}
	for k, v := range p.cfg.Headers {
		req.Header.Set(k, v)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("the provider answered %d: %s", res.StatusCode, clip(string(b), 300))
	}
	var out struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   *string `json:"content"`
				Refusal   *string `json:"refusal"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Choices) == 0 {
		return nil, fmt.Errorf("the provider's answer couldn't be read")
	}
	msg := out.Choices[0].Message
	reply := &Reply{Turn: Turn{Role: "assistant"}, InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens}
	if msg.Content != nil {
		reply.Turn.Text = *msg.Content
	}
	if msg.Refusal != nil && *msg.Refusal != "" {
		reply.Refused = true
		reply.Turn.Text = *msg.Refusal
	}
	for _, c := range msg.ToolCalls {
		args := c.Function.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		reply.Turn.ToolCalls = append(reply.Turn.ToolCalls, ToolCall{ID: c.ID, Name: c.Function.Name, Input: json.RawMessage(args)})
	}
	return reply, nil
}
