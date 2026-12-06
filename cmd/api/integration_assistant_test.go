//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const pricedKettles = `{"items":[{"catalogItemId":"p1","title":"Steel Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true},` +
	`{"catalogItemId":"p2","title":"Glass Kettle","effectivePrice":{"amountMinor":2999,"currency":"USD"},"inStock":true,"purchasable":true}]}`

// assistantTurn is the part of the answer the tests read.
type assistantTurn struct {
	Reply    string `json:"reply"`
	Source   string `json:"source"`
	Products []struct {
		ID         string `json:"id"`
		PriceMinor int64  `json:"priceMinor"`
	} `json:"products"`
	Proposals []struct {
		ProductID string `json:"productId"`
	} `json:"proposals"`
}

func takeTurn(t *testing.T, s *session, body string) (int, assistantTurn) {
	t.Helper()
	code, raw := s.doWithKey("POST", "/assistant/turns", body, "")
	var turn assistantTurn
	if code == 200 {
		if err := json.Unmarshal([]byte(raw), &turn); err != nil {
			t.Fatalf("answer %s: %v", raw, err)
		}
	}
	return code, turn
}

// The real binary, deterministic by default: the shopper's words become one
// catalog search; nothing is written upstream and no cookie is set.
func TestIntegrationAssistantDeterministicTurn(t *testing.T) {
	ups := upstreams(t)
	ups["PRODUCT_DISCOVERY_URL"] = newFake(t, map[string]answer{"GET /products": {200, pricedKettles}})
	s := &session{t: t, base: bff(t, ups, nil)}
	code, turn := takeTurn(t, s, `{"messages":[{"role":"shopper","text":"Hi, I need a kettle please"}],"postalPrefix":"787"}`)
	if code != 200 || turn.Source != "deterministic" || len(turn.Products) != 2 || turn.Products[0].PriceMinor != 1999 || len(turn.Proposals) != 0 {
		t.Fatalf("turn %d %+v", code, turn)
	}
	reqs := ups["PRODUCT_DISCOVERY_URL"].requests()
	if len(reqs) != 1 || reqs[0].Method != "GET" || !strings.Contains(reqs[0].Query, "q=kettle") {
		t.Fatalf("upstream requests = %+v", reqs)
	}
	for name, f := range ups {
		for _, r := range f.requests() {
			if r.Method != "GET" {
				t.Errorf("%s received a write %s %s", name, r.Method, r.Path)
			}
		}
	}
	if len(s.cookies) != 0 {
		t.Errorf("the assistant set a cookie: %v", s.cookies)
	}
	if code, _ := takeTurn(t, s, `{"messages":[{"role":"shopper","text":"x"}],"sessionId":"1"}`); code != 400 {
		t.Errorf("an unknown field = %d, want 400", code)
	}
}

// messagesAPI fakes the model's Messages API: the first answer asks for a
// catalog search, the next ones answer with text; fail answers 529.
func messagesAPI(t *testing.T, fail bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "k-integration" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if fail {
			w.WriteHeader(529)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error"}}`))
			return
		}
		if n == 1 {
			_, _ = w.Write([]byte(`{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"t1","name":"search_catalog","input":{"query":"kettle"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":"The Steel Kettle is $19.99."}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func llmEnv(url string) map[string]string {
	return map[string]string{"ASSISTANT_REASONER": "llm", "ANTHROPIC_API_KEY": "k-integration", "LLM_BASE_URL": url}
}

// With ASSISTANT_REASONER=llm the real wiring asks the model, runs its tool
// call through the gateway, and answers with the model's text.
func TestIntegrationAssistantModelTurn(t *testing.T) {
	ups := upstreams(t)
	ups["PRODUCT_DISCOVERY_URL"] = newFake(t, map[string]answer{"GET /products": {200, pricedKettles}})
	api, calls := messagesAPI(t, false)
	s := &session{t: t, base: bff(t, ups, llmEnv(api.URL))}
	code, turn := takeTurn(t, s, `{"messages":[{"role":"shopper","text":"a kettle?"}]}`)
	if code != 200 || turn.Source != "model" || turn.Reply != "The Steel Kettle is $19.99." || len(turn.Products) != 2 || calls.Load() != 2 {
		t.Fatalf("turn %d %+v after %d model calls", code, turn, calls.Load())
	}
}

// A failing model is not an error: the deterministic responder answers.
func TestIntegrationAssistantFallsBackWhenTheModelFails(t *testing.T) {
	ups := upstreams(t)
	ups["PRODUCT_DISCOVERY_URL"] = newFake(t, map[string]answer{"GET /products": {200, pricedKettles}})
	api, _ := messagesAPI(t, true)
	s := &session{t: t, base: bff(t, ups, llmEnv(api.URL))}
	code, turn := takeTurn(t, s, `{"messages":[{"role":"shopper","text":"a kettle?"}]}`)
	if code != 200 || turn.Source != "deterministic" || len(turn.Products) != 2 {
		t.Fatalf("turn %d %+v", code, turn)
	}
}
