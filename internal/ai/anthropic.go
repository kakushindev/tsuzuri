package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

type anthropicProvider struct {
	client anthropic.Client
}

func newAnthropic(cfg Config) *anthropicProvider {
	opts := []option.RequestOption{option.WithAPIKey(cfg.APIKey)}
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	for k, v := range cfg.Headers {
		opts = append(opts, option.WithHeader(k, v))
	}
	return &anthropicProvider{client: anthropic.NewClient(opts...)}
}

// Models that take server-side refusal fallbacks ("default" routing).
var anthropicFallbackModels = map[string]bool{
	"claude-fable-5-2": true, "claude-fable-5-1": true, "claude-opus-5-5": true, "claude-opus-5": true, "claude-sonnet-5-5": true,
}

// messages builds the Messages API conversation. Assistant turns produced
// by this provider and model are replayed from their raw content, so
// thinking blocks come back unchanged; consecutive same-role turns merge.
func anthropicMessages(turns []Turn, source string) []map[string]any {
	var out []map[string]any
	push := func(role string, blocks []any) {
		if len(blocks) == 0 {
			return
		}
		if n := len(out); n > 0 && out[n-1]["role"] == role {
			if prev, ok := out[n-1]["content"].([]any); ok {
				out[n-1]["content"] = append(prev, blocks...)
				return
			}
		}
		out = append(out, map[string]any{"role": role, "content": blocks})
	}
	for _, t := range turns {
		switch t.Role {
		case "assistant":
			if len(t.Raw) > 0 && t.Source == source {
				var raw []any
				if json.Unmarshal(t.Raw, &raw) == nil {
					out = append(out, map[string]any{"role": "assistant", "content": raw})
					continue
				}
			}
			var blocks []any
			if t.Text != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": t.Text})
			}
			for _, c := range t.ToolCalls {
				input := c.Input
				if len(input) == 0 {
					input = json.RawMessage("{}")
				}
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": c.ID, "name": c.Name, "input": input})
			}
			push("assistant", blocks)
		default:
			var blocks []any
			for _, r := range t.ToolResults {
				blocks = append(blocks, map[string]any{"type": "tool_result", "tool_use_id": r.ID, "content": r.Content, "is_error": r.IsError})
			}
			if t.Text != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": t.Text})
			}
			push("user", blocks)
		}
	}
	return out
}

func (p *anthropicProvider) Complete(ctx context.Context, r Request) (*Reply, error) {
	maxTokens := r.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 16000
	}
	params := anthropic.BetaMessageNewParams{Model: r.Model, MaxTokens: int64(maxTokens)}
	if r.System != "" {
		params.System = []anthropic.BetaTextBlockParam{{Text: r.System}}
	}
	if anthropicFallbackModels[r.Model] {
		// A policy decline is re-served by a fallback model in the same call.
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	source := sourceOf("anthropic", r.Model)
	opts := []option.RequestOption{option.WithJSONSet("messages", anthropicMessages(r.Turns, source))}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, len(r.Tools))
		for i, t := range r.Tools {
			tools[i] = map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Schema}
		}
		opts = append(opts, option.WithJSONSet("tools", tools))
	}
	if len(r.JSONSchema) > 0 {
		opts = append(opts, option.WithJSONSet("output_config", map[string]any{"format": map[string]any{"type": "json_schema", "schema": r.JSONSchema}}))
	}
	resp, err := p.client.Beta.Messages.New(ctx, params, opts...)
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			return nil, fmt.Errorf("the provider answered %d: %s", apiErr.StatusCode, clip(apiErr.Error(), 300))
		}
		return nil, err
	}
	out := &Reply{Turn: Turn{Role: "assistant", Raw: json.RawMessage(resp.JSON.Content.Raw()), Source: source},
		InputTokens: int(resp.Usage.InputTokens), OutputTokens: int(resp.Usage.OutputTokens)}
	for _, block := range resp.Content {
		switch b := block.AsAny().(type) {
		case anthropic.BetaTextBlock:
			if out.Turn.Text != "" {
				out.Turn.Text += "\n\n"
			}
			out.Turn.Text += b.Text
		case anthropic.BetaToolUseBlock:
			out.Turn.ToolCalls = append(out.Turn.ToolCalls, ToolCall{ID: b.ID, Name: b.Name, Input: json.RawMessage(b.JSON.Input.Raw())})
		}
	}
	if resp.StopReason == anthropic.BetaStopReasonRefusal {
		out.Refused = true
		out.Turn.ToolCalls = nil
		out.Turn.Raw = nil // a refused turn isn't replayed
		if out.Turn.Text == "" {
			out.Turn.Text = "The model declined this request."
		}
	}
	return out, nil
}
