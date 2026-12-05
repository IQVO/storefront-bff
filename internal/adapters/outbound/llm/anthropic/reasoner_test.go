package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/internal/adapters/outbound/rest"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

// fakeAPI plays the Messages API: each request takes the next scripted answer
// and is recorded, decoded.
type fakeAPI struct {
	mu       sync.Mutex
	answers  []string
	status   int
	requests []apiRequest
	headers  []http.Header
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	var req apiRequest
	_ = json.Unmarshal(raw, &req)
	f.requests = append(f.requests, req)
	f.headers = append(f.headers, r.Header.Clone())
	answer := f.answers[0]
	if len(f.answers) > 1 {
		f.answers = f.answers[1:]
	}
	if f.status != 0 {
		w.WriteHeader(f.status)
	}
	_, _ = io.WriteString(w, answer)
}

// recordingInvoker answers every tool call with "result of <tool>", or an
// error for the tool named fail.
type recordingInvoker struct {
	calls []string
	args  []map[string]any
	fail  string
}

func (r *recordingInvoker) Invoke(_ context.Context, tool string, args map[string]any) (string, error) {
	r.calls = append(r.calls, tool)
	r.args = append(r.args, args)
	if tool == r.fail {
		return "", errors.New("tool-not-offered: no such tool")
	}
	return `{"result":"` + tool + `"}`, nil
}

func newServer(t *testing.T, api *fakeAPI, cfg Config) *Reasoner {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	cfg.APIKey, cfg.BaseURL = "k-test", srv.URL+"/"
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const toolUseAnswer = `{"model":"claude-sonnet-4-5-20250929","stop_reason":"tool_use","content":[{"type":"text","text":"Let me look."},` +
	`{"type":"tool_use","id":"tu1","name":"search_catalog","input":{"query":"kettle"}},` +
	`{"type":"tool_use","id":"tu2","name":"update_cart","input":{}}]}`
const textAnswer = `{"model":"claude-sonnet-4-5-20250929","stop_reason":"end_turn","content":[{"type":"text","text":" The Steel Kettle costs $19.99. "}]}`

func brief() reasoning.Brief {
	return reasoning.Brief{TurnID: "turn-1", Facts: []string{"The shopper has no cart yet."},
		Messages: []assistant.Message{{Role: assistant.RoleShopper, Text: "kettle?"}},
		Tools:    []reasoning.ToolSpec{{Name: "search_catalog", Description: "Search.", InputSchema: map[string]any{"type": "object"}}}}
}

func TestConverseRunsToolsThroughTheInvokerAndReturnsTheText(t *testing.T) {
	api := &fakeAPI{answers: []string{toolUseAnswer, textAnswer}}
	r := newServer(t, api, Config{})
	inv := &recordingInvoker{fail: "update_cart"}
	reply, err := r.Converse(context.Background(), brief(), inv)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "The Steel Kettle costs $19.99." || reply.Model != "claude-sonnet-4-5-20250929" {
		t.Fatalf("reply = %+v", reply)
	}
	if strings.Join(inv.calls, ",") != "search_catalog,update_cart" || inv.args[0]["query"] != "kettle" {
		t.Fatalf("invoker calls %v %v", inv.calls, inv.args)
	}
	if len(reply.ToolCalls) != 2 || reply.ToolCalls[0].Outcome != "ok" || reply.ToolCalls[1].Outcome != "tool-not-offered" {
		t.Fatalf("audit = %+v", reply.ToolCalls)
	}
	second := api.requests[1]
	results := second.Messages[len(second.Messages)-1]
	if results.Role != "user" || results.Content[0].ToolUseID != "tu1" || results.Content[1].IsError != true ||
		results.Content[0].Content != `{"result":"search_catalog"}` {
		t.Fatalf("tool results sent back = %+v", results)
	}
}

func TestConverseSendsTheModelThePromptAndTheHeaders(t *testing.T) {
	api := &fakeAPI{answers: []string{textAnswer}}
	r := newServer(t, api, Config{Model: "claude-haiku-4-5"})
	if _, err := r.Converse(context.Background(), brief(), &recordingInvoker{}); err != nil {
		t.Fatal(err)
	}
	req, h := api.requests[0], api.headers[0]
	if h.Get("x-api-key") != "k-test" || h.Get("anthropic-version") != apiVersion || req.Model != "claude-haiku-4-5" || r.Model() != "claude-haiku-4-5" {
		t.Fatalf("headers %v model %q", h, req.Model)
	}
	for _, want := range []string{"never claim you added", "propose_cart_line", "minor units", "Never ask for card numbers", "- The shopper has no cart yet."} {
		if !strings.Contains(strings.ToLower(req.System), strings.ToLower(want)) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "search_catalog" || req.MaxTokens != defaultMaxTokens || req.ToolChoice != nil {
		t.Fatalf("request = %+v", req)
	}
}

func TestTheLastRoundForbidsTools(t *testing.T) {
	api := &fakeAPI{answers: []string{toolUseAnswer}}
	r := newServer(t, api, Config{MaxRounds: 2})
	_, err := r.Converse(context.Background(), brief(), &recordingInvoker{})
	if !errors.Is(err, ErrNoAnswer) || len(api.requests) != 2 {
		t.Fatalf("err %v after %d requests", err, len(api.requests))
	}
	if api.requests[0].ToolChoice != nil || api.requests[1].ToolChoice["type"] != "none" {
		t.Fatalf("tool choices %v / %v", api.requests[0].ToolChoice, api.requests[1].ToolChoice)
	}
}

func TestConverseFailures(t *testing.T) {
	for name, c := range map[string]struct {
		api  *fakeAPI
		want string
	}{
		"overloaded":  {&fakeAPI{status: 529, answers: []string{`{"type":"error","error":{"type":"overloaded_error","message":"secret detail"}}`}}, "anthropic: status 529 (overloaded_error)"},
		"bad gateway": {&fakeAPI{status: 502, answers: []string{`<html>`}}, "anthropic: status 502 (unexpected)"},
		"not json":    {&fakeAPI{answers: []string{`nope`}}, "anthropic: decode"},
	} {
		r := newServer(t, c.api, Config{})
		_, err := r.Converse(context.Background(), brief(), &recordingInvoker{})
		if err == nil || !strings.HasPrefix(err.Error(), c.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestConverseHonoursTheDeadline(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	t.Cleanup(func() { close(block); srv.Close() })
	r, _ := New(Config{APIKey: "k", BaseURL: srv.URL, CallTimeout: 50 * time.Millisecond})
	start := time.Now()
	if _, err := r.Converse(context.Background(), brief(), &recordingInvoker{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("the call timeout was not applied")
	}
}

func TestTheBreakerOpensOnARepeatedlyFailingAPI(t *testing.T) {
	api := &fakeAPI{status: 500, answers: []string{`{}`}}
	r := newServer(t, api, Config{})
	for range 5 {
		_, _ = r.Converse(context.Background(), brief(), &recordingInvoker{})
	}
	_, err := r.Converse(context.Background(), brief(), &recordingInvoker{})
	if !errors.Is(err, rest.ErrCircuitOpen) || len(api.requests) != 5 {
		t.Fatalf("err %v after %d requests", err, len(api.requests))
	}
}

func TestNewValidatesAndDefaults(t *testing.T) {
	if _, err := New(Config{APIKey: " ", BaseURL: "http://llm.example.invalid"}); err == nil {
		t.Fatal("an empty key must be refused")
	}
	if _, err := New(Config{APIKey: "k"}); err == nil {
		t.Fatal("an empty base URL must be refused")
	}
	r, err := New(Config{APIKey: "k", BaseURL: " http://llm.example.invalid/ "})
	if err != nil {
		t.Fatal(err)
	}
	if r.cfg.Model != defaultModel || r.cfg.BaseURL != "http://llm.example.invalid" || r.cfg.MaxRounds != defaultMaxRounds ||
		r.cfg.CallTimeout != defaultCallTimeout || r.cfg.HTTPClient == nil {
		t.Fatalf("cfg = %+v", r.cfg)
	}
}
