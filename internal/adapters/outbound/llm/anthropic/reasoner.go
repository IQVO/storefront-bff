// Package anthropic is the outbound Reasoner adapter of the shopping assistant
// (docs/adr/0010): it drives the Anthropic Messages API with tool use over
// net/http, modelled on warehouse-ops-agent's reasoner. The tools offered to
// the model are exactly the brief's (the L1/L2 tools of the storefront), every
// call goes through the turn's ToolInvoker, and the loop is bounded. A
// failure of any kind is returned as an error: the use case then answers with
// its deterministic responder. Nothing here logs a message text.
package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"

	"github.com/IQVO/storefront-bff/internal/adapters/outbound/rest"
	"github.com/IQVO/storefront-bff/internal/application/ports"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

const (
	defaultModel     = "claude-sonnet-4-5"
	apiVersion       = "2023-06-01"
	defaultMaxRounds = 6
	defaultMaxTokens = 1024
	// defaultCallTimeout bounds ONE Messages API request; the turn's own
	// deadline (the context) is the tighter bound in practice.
	defaultCallTimeout = 20 * time.Second
	// maxResponseBytes bounds a Messages API answer read into memory.
	maxResponseBytes = 1 << 20
)

// Config is the adapter's composition-root input.
type Config struct {
	APIKey string
	// Model defaults to claude-sonnet-4-5.
	Model string
	// BaseURL is the Messages API's base URL (LLM_BASE_URL). Required: the BFF
	// hard-codes no host (TestNoInOrgNetworkRoute); tests point it at httptest.
	BaseURL string
	// MaxRounds bounds the tool-use loop (one model answer = one round); the
	// last round forbids tools so the model has to answer.
	MaxRounds int
	// CallTimeout bounds one request (default 20 s).
	CallTimeout time.Duration
	// HTTPClient defaults to an otelhttp transport over the BFF's per-host
	// circuit breaker (internal/adapters/outbound/rest).
	HTTPClient *http.Client
	// Recorder receives the GenAI client metrics of every request; it
	// defaults to the OTel recorder over the global MeterProvider.
	Recorder Recorder
}

// Reasoner implements ports.Reasoner over the Anthropic Messages API.
type Reasoner struct {
	cfg Config
}

var _ ports.Reasoner = (*Reasoner)(nil)

// ErrNoAnswer is returned when the model gave no text within the rounds.
var ErrNoAnswer = errors.New("anthropic: no answer within the round limit")

// New validates the config and applies the defaults.
func New(cfg Config) (*Reasoner, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("anthropic: an API key is required")
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, errors.New("anthropic: a base URL is required")
	}
	cfg.Model = valueOr(cfg.Model, defaultModel)
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.MaxRounds < 1 {
		cfg.MaxRounds = defaultMaxRounds
	}
	if cfg.CallTimeout <= 0 {
		cfg.CallTimeout = defaultCallTimeout
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{
			Transport:     otelhttp.NewTransport(rest.NewBreakerTransport(http.DefaultTransport)),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if cfg.Recorder == nil {
		rec, err := NewMeterRecorder(otel.Meter(meterScope))
		if err != nil {
			return nil, err
		}
		cfg.Recorder = rec
	}
	return &Reasoner{cfg: cfg}, nil
}

// Model is the resolved model name: the configured one or the default, never
// empty (cmd/api logs it at boot).
func (r *Reasoner) Model() string { return r.cfg.Model }

// Converse runs the tool-use loop for one turn and returns the model's reply.
func (r *Reasoner) Converse(ctx context.Context, brief reasoning.Brief, tools ports.ToolInvoker) (reasoning.Reply, error) {
	req := apiRequest{Model: r.cfg.Model, MaxTokens: defaultMaxTokens, System: systemPrompt(brief.Facts),
		Tools: apiTools(brief.Tools), Messages: apiMessages(brief.Messages)}
	reply := reasoning.Reply{Model: r.cfg.Model}
	for round := 1; round <= r.cfg.MaxRounds; round++ {
		req.ToolChoice = nil
		if round == r.cfg.MaxRounds {
			req.ToolChoice = map[string]any{"type": "none"}
		}
		resp, err := r.timedCall(ctx, req)
		if err != nil {
			return reply, err
		}
		in, out := resp.tokens()
		reply.InputTokens += in
		reply.OutputTokens += out
		if resp.Model != "" {
			reply.Model = resp.Model
		}
		uses := toolUses(resp.Content)
		if len(uses) == 0 {
			if err := screenReply(textOf(resp.Content)); err != nil {
				return reply, err // the refused text is dropped; the tokens still count
			}
			reply.Text = textOf(resp.Content)
			return reply, nil
		}
		req.Messages = append(req.Messages, apiMessage{Role: roleAssistant, Content: resp.Content})
		req.Messages = append(req.Messages, apiMessage{Role: roleUser, Content: runTools(ctx, uses, tools, &reply)})
	}
	return reply, ErrNoAnswer
}

// runTools runs every tool_use of one model answer through the turn's
// invoker and returns the tool_result blocks, in order.
func runTools(ctx context.Context, uses []apiContent, tools ports.ToolInvoker, reply *reasoning.Reply) []apiContent {
	results := make([]apiContent, 0, len(uses))
	for _, use := range uses {
		out, err := invokeUse(ctx, use, tools)
		result := apiContent{Type: contentToolResult, ToolUseID: use.ID, Content: out}
		call := reasoning.ToolCall{Tool: use.Name, Outcome: "ok"}
		if err != nil {
			result.Content, result.IsError = err.Error(), true
			call.Outcome = slugOf(err.Error())
		}
		results = append(results, result)
		reply.ToolCalls = append(reply.ToolCalls, call)
	}
	return results
}

// invokeUse runs one tool_use; arguments that are not a JSON object are
// refused without a call.
func invokeUse(ctx context.Context, use apiContent, tools ports.ToolInvoker) (string, error) {
	var args map[string]any
	if len(use.Input) > 0 && json.Unmarshal(use.Input, &args) != nil {
		return "", errors.New("invalid-arguments: the arguments must be a JSON object")
	}
	return tools.Invoke(ctx, use.Name, args)
}

// slugOf is the stable part of a tool error ("slug: detail").
func slugOf(text string) string {
	slug, _, _ := strings.Cut(text, ":")
	return slug
}

// apiMessages maps the transcript to Messages API turns: the shopper is the
// user, consecutive messages of one role are joined, and a conversation the
// assistant opened starts with a short user turn (the API wants a user first).
func apiMessages(msgs []assistant.Message) []apiMessage {
	var out []apiMessage
	for _, m := range msgs {
		role := roleUser
		if m.Role == assistant.RoleAssistant {
			role = roleAssistant
		}
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content[0].Text += "\n\n" + m.Text
			continue
		}
		out = append(out, apiMessage{Role: role, Content: []apiContent{{Type: contentText, Text: m.Text}}})
	}
	if len(out) > 0 && out[0].Role == roleAssistant {
		out = append([]apiMessage{{Role: roleUser, Content: []apiContent{{Type: contentText, Text: "(The shopper opened the chat.)"}}}}, out...)
	}
	return out
}

func apiTools(specs []reasoning.ToolSpec) []apiTool {
	out := make([]apiTool, 0, len(specs))
	for _, s := range specs {
		out = append(out, apiTool{Name: s.Name, Description: s.Description, InputSchema: s.InputSchema})
	}
	return out
}

func toolUses(content []apiContent) []apiContent {
	var uses []apiContent
	for _, c := range content {
		if c.Type == contentToolUse {
			uses = append(uses, c)
		}
	}
	return uses
}

func textOf(content []apiContent) string {
	var parts []string
	for _, c := range content {
		if c.Type == contentText && strings.TrimSpace(c.Text) != "" {
			parts = append(parts, strings.TrimSpace(c.Text))
		}
	}
	return strings.Join(parts, "\n\n")
}

func valueOr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}
