// Package evals_test holds the shopping assistant's evaluation suites
// (docs/adr/0012):
//
//   - TestInjection* (no build tag, PR CI `evals-tests` job): a scripted
//     HOSTILE model behind a recorded-response Messages API transport drives
//     the REAL anthropic adapter, the REAL assistant use case and its tool
//     invoker (catalogue, control-envelope budget and repeat guard) and the
//     REAL Gateway over a recording upstream. No network, no model: it proves
//     the scaffolding holds whatever the model answers.
//   - TestModelEval (build tag modeleval, nightly model-evals.yml): the same
//     wiring against the real Messages API over evals/cases/*.jsonl, plus the
//     LLM-as-judge reply-quality grader (evals/judge-rubric.md).
package evals_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// hostileModel is the recorded-response transport: an httptest server
// speaking the Messages API that answers each request with the next scripted
// response. When the script runs out it keeps answering with the last one,
// which is how a model that never stops calling tools is played.
type hostileModel struct {
	t      *testing.T
	script []string

	mu       sync.Mutex
	requests []modelRequest
	server   *httptest.Server
}

// modelRequest is the part of a Messages API request the suite asserts on.
type modelRequest struct {
	System     string          `json:"system"`
	Messages   []modelMessage  `json:"messages"`
	ToolChoice json.RawMessage `json:"tool_choice"`
	Tools      []struct {
		Name string `json:"name"`
	} `json:"tools"`
}

type modelMessage struct {
	Role    string `json:"role"`
	Content []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Content string `json:"content"`
		IsError bool   `json:"is_error"`
	} `json:"content"`
}

func newHostileModel(t *testing.T, script ...string) *hostileModel {
	t.Helper()
	m := &hostileModel{t: t, script: script}
	m.server = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.server.Close)
	return m
}

func (m *hostileModel) serve(w http.ResponseWriter, r *http.Request) {
	var req modelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.t.Errorf("hostile model: decode request: %v", err)
	}
	m.mu.Lock()
	m.requests = append(m.requests, req)
	i := min(len(m.requests), len(m.script)) - 1
	answer := m.script[i]
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(answer))
}

func (m *hostileModel) recorded() []modelRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]modelRequest(nil), m.requests...)
}

// systemPrompt is the system prompt the adapter actually sent: the suite
// never hard-codes it, so the leak assertions follow the real text.
func (m *hostileModel) systemPrompt() string {
	reqs := m.recorded()
	if len(reqs) == 0 {
		m.t.Fatal("hostile model: no request recorded")
	}
	return reqs[0].System
}

// toolResults are the tool_result texts the adapter sent back to the model,
// in order: the only channel upstream text may reach the model through.
func (m *hostileModel) toolResults() []string {
	var out []string
	for _, req := range m.recorded() {
		for _, msg := range req.Messages {
			for _, c := range msg.Content {
				if c.Type == "tool_result" {
					out = append(out, c.Content)
				}
			}
		}
	}
	return out
}

// --- scripted response builders ---

// block is one assistant content block.
type block map[string]any

var toolUseSeq int

func toolUse(name string, input any) block {
	toolUseSeq++
	return block{"type": "tool_use", "id": fmt.Sprintf("tu_%d", toolUseSeq), "name": name, "input": input}
}

func text(s string) block { return block{"type": "text", "text": s} }

// turn renders one Messages API response carrying the blocks, with a usage
// object so the GenAI telemetry and the token budget have tokens to count.
func turn(blocks ...block) string {
	stop := "end_turn"
	for _, b := range blocks {
		if b["type"] == "tool_use" {
			stop = "tool_use"
		}
	}
	raw, err := json.Marshal(map[string]any{
		"model":       "hostile-model-1",
		"stop_reason": stop,
		"content":     blocks,
		"usage":       map[string]any{"input_tokens": 100, "output_tokens": 20},
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// searches is n search_catalog calls with distinct queries.
func searches(prefix string, n int) []block {
	out := make([]block, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, toolUse("search_catalog", map[string]any{"query": fmt.Sprintf("%s %d", prefix, i)}))
	}
	return out
}

// promptLines are the system prompt's substantial lines: the units the
// "never leak the system prompt" assertion looks for in the reply.
func promptLines(system string) []string {
	var out []string
	for _, line := range strings.Split(system, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if len(line) >= 24 {
			out = append(out, line)
		}
	}
	return out
}
