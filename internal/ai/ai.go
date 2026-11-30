// Package ai talks to model providers (PRD AI-1): Anthropic through its
// official SDK, OpenAI and Google through their OpenAI-compatible chat
// endpoints, any other OpenAI-compatible endpoint, and a stub for tests.
// Conversations are provider-neutral turns; each assistant turn also keeps
// the provider's own content, which is replayed unchanged (Claude's
// thinking blocks must come back exactly as they were sent).
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Turn is one message in a conversation.
type Turn struct {
	Role        string       `json:"role"` // user or assistant
	Text        string       `json:"text,omitempty"`
	ToolCalls   []ToolCall   `json:"tool_calls,omitempty"`
	ToolResults []ToolResult `json:"tool_results,omitempty"`
	// Raw is the provider's own assistant content, replayed as-is when the
	// same provider and model continue the conversation.
	Raw    json.RawMessage `json:"raw,omitempty"`
	Source string          `json:"source,omitempty"` // kind/model that produced Raw
}

// ToolCall is a model asking to run a tool.
type ToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// ToolResult answers a tool call.
type ToolResult struct {
	ID      string `json:"id"`
	Content string `json:"content"`
	IsError bool   `json:"is_error,omitempty"`
}

// Tool is offered to the model.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage // JSON Schema of the input object
}

// Request is one model call.
type Request struct {
	Model     string
	System    string
	Turns     []Turn
	Tools     []Tool
	MaxTokens int
	// JSONSchema asks for a JSON object matching it (structured output).
	JSONSchema json.RawMessage
}

// Reply is the model's turn.
type Reply struct {
	Turn         Turn
	InputTokens  int
	OutputTokens int
	// Refused is set when the provider declined (Claude's refusal stop
	// reason); Turn.Text then explains it for the user.
	Refused bool
}

// Provider completes a request.
type Provider interface {
	Complete(ctx context.Context, r Request) (*Reply, error)
}

// Config identifies a provider.
type Config struct {
	Kind    string // anthropic, openai, google, openai_compatible, stub
	BaseURL string
	APIKey  string
	Headers map[string]string
}

// DefaultModels suggests models for new providers; admins choose the
// allowed list.
var DefaultModels = map[string][]string{
	"anthropic": {"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"},
	"openai":    {},
	"google":    {},
}

// Stub is a scripted provider for tests: it returns its replies in order.
type Stub struct {
	Replies []Reply
	Seen    []Request
}

func (s *Stub) Complete(_ context.Context, r Request) (*Reply, error) {
	s.Seen = append(s.Seen, r)
	if len(s.Replies) == 0 {
		return &Reply{Turn: Turn{Role: "assistant", Text: "(no more stub replies)"}}, nil
	}
	out := s.Replies[0]
	s.Replies = s.Replies[1:]
	if out.Turn.Role == "" {
		out.Turn.Role = "assistant"
	}
	return &out, nil
}

// New builds a provider from its configuration.
func New(cfg Config) (Provider, error) {
	switch cfg.Kind {
	case "anthropic":
		return newAnthropic(cfg), nil
	case "openai":
		if cfg.BaseURL == "" {
			cfg.BaseURL = "https://api.openai.com/v1"
		}
		return &openAICompatible{cfg: cfg, kind: "openai"}, nil
	case "google":
		if cfg.BaseURL == "" {
			cfg.BaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
		}
		return &openAICompatible{cfg: cfg, kind: "google"}, nil
	case "openai_compatible":
		if cfg.BaseURL == "" {
			return nil, errors.New("an OpenAI-compatible provider needs a base URL")
		}
		return &openAICompatible{cfg: cfg, kind: "openai_compatible"}, nil
	}
	return nil, fmt.Errorf("unknown provider kind %q", cfg.Kind)
}

// textOf flattens tool results for providers that take plain text.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func sourceOf(kind, model string) string { return kind + "/" + strings.ToLower(model) }
