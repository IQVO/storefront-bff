package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/application/ports"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

const kettles = `{"items":[{"catalogItemId":"p1","title":"Steel Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true}]}`

func TestAssistantTurnAnswersDeterministically(t *testing.T) {
	g := newRig()
	g.up.replies["GET /products"] = reply(200, kettles)
	req := httptest.NewRequest(http.MethodPost, BasePath+"/assistant/turns",
		strings.NewReader(`{"messages":[{"role":"shopper","text":"a steel kettle"}],"postalPrefix":"787"}`))
	req.AddCookie(&http.Cookie{Name: composition.CookieName, Value: stateCookie})
	rec := httptest.NewRecorder()
	g.h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	var turn views.AssistantTurn
	if err := json.Unmarshal(rec.Body.Bytes(), &turn); err != nil {
		t.Fatal(err)
	}
	if turn.Source != "deterministic" || len(turn.Products) != 1 || turn.Products[0].PriceMinor != 1999 || len(turn.Proposals) != 1 ||
		turn.Handoff == nil || turn.Handoff.Path != "/cart" || !strings.HasPrefix(turn.TurnID, "turn-") {
		t.Fatalf("turn = %s", rec.Body)
	}
	if q := g.up.calls[0].Query; q.Get("q") != "steel kettle" || q.Get("limit") != "6" {
		t.Fatalf("search query = %v", q)
	}
}

func TestAssistantTurnRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		status int
		slug   string
	}{
		"unknown field":    {`{"messages":[{"role":"shopper","text":"x"}],"shopperId":"s1"}`, 400, "malformed-request"},
		"unknown in item":  {`{"messages":[{"role":"shopper","text":"x","at":1}]}`, 400, "malformed-request"},
		"wrong type":       {`{"messages":"hello"}`, 400, "malformed-request"},
		"trailing data":    {`{"messages":[{"role":"shopper","text":"x"}]}}`, 400, "malformed-request"},
		"not json":         {`hello`, 400, "malformed-request"},
		"empty body":       {``, 400, "malformed-request"},
		"no messages":      {`{"messages":[]}`, 422, "validation-failed"},
		"assistant last":   {`{"messages":[{"role":"shopper","text":"x"},{"role":"assistant","text":"y"}]}`, 422, "validation-failed"},
		"bad role":         {`{"messages":[{"role":"system","text":"x"}]}`, 422, "validation-failed"},
		"bad postalPrefix": {`{"messages":[{"role":"shopper","text":"x"}],"postalPrefix":"78701"}`, 422, "validation-failed"},
	} {
		g := newRig()
		rec := g.do(http.MethodPost, "/assistant/turns", c.body, "")
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), "/problems/"+c.slug) || len(g.up.calls) != 0 {
			t.Errorf("%s: %d %s (calls %d)", name, rec.Code, rec.Body, len(g.up.calls))
		}
	}
}

func TestAssistantTurnUpstreamFailures(t *testing.T) {
	for err, want := range map[error]int{context.DeadlineExceeded: 504, errors.New("connection refused"): 503} {
		g := newRig()
		g.up.err = err
		rec := g.do(http.MethodPost, "/assistant/turns", `{"messages":[{"role":"shopper","text":"kettle"}]}`, "")
		if rec.Code != want {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
	}
}

// capturingAssistant records what the edge handed the use case.
type capturingAssistant struct{ in usecases.AssistantTurnInput }

func (c *capturingAssistant) TakeAssistantTurn(_ context.Context, in usecases.AssistantTurnInput) (views.AssistantTurn, error) {
	c.in = in
	return views.AssistantTurn{TurnID: "t", Reply: "r", Products: []views.AssistantProduct{}, Proposals: []views.CartProposal{}, Source: "model"}, nil
}

func (c *capturingAssistant) RecordAssistantFeedback(context.Context, usecases.AssistantFeedbackInput) error {
	return nil
}

func TestAssistantTurnPassesTheCookieStateAndIgnoresAKey(t *testing.T) {
	c := &capturingAssistant{}
	srv := NewServer(usecases.NewGateway(&stubUp{}, composition.DefaultBudgets()), slog.New(slog.NewTextHandler(io.Discard, nil)), true, "", WithAssistant(c))
	req := httptest.NewRequest(http.MethodPost, "/assistant/turns", strings.NewReader(`{"messages":[{"role":"shopper","text":"hi"},{"role":"assistant","text":"yo"},{"role":"shopper","text":"cart?"}]}`))
	req.Header.Set(idempotencyKeyHeader, "ignored")
	req.AddCookie(&http.Cookie{Name: composition.CookieName, Value: stateCookie})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get(replayedHeader) != "" || c.in.State.CartID != "c1" || c.in.State.ShopperID != "s1" {
		t.Fatalf("%d %s, input %+v", rec.Code, rec.Body, c.in)
	}
	if len(c.in.Messages) != 3 || c.in.Messages[1].Role != "assistant" || c.in.Messages[2].Text != "cart?" {
		t.Fatalf("messages = %+v", c.in.Messages)
	}
}

func TestAssistantTurnWithoutAnAssistantIs503(t *testing.T) {
	srv := NewServer(usecases.NewGateway(&stubUp{}, composition.DefaultBudgets()), slog.New(slog.NewTextHandler(io.Discard, nil)), true, "")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assistant/turns", strings.NewReader(`{"messages":[{"role":"shopper","text":"x"}]}`)))
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "upstream-unavailable") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

// failingReasoner calls a tool with the shopper's words, then fails, so the
// turn logs its fallback.
type failingReasoner struct{}

func (failingReasoner) Converse(ctx context.Context, b reasoning.Brief, inv ports.ToolInvoker) (reasoning.Reply, error) {
	_, _ = inv.Invoke(ctx, "search_catalog", map[string]any{"query": b.Messages[0].Text})
	return reasoning.Reply{}, errors.New("model failed on: " + b.Messages[0].Text)
}

// The shopper's message text reaches neither the access log nor the
// assistant's fallback log, even when the model fails with it in its error.
func TestLogHygiene_AssistantNeverLogsMessageText(t *testing.T) {
	const secret = "my-secret-phrase kettle"
	values := lhRecordLogs(t)
	g := newRig()
	g.up.replies["GET /products"] = reply(200, kettles)
	asst := usecases.NewAssistant(g.server.g, usecases.AssistantConfig{Reasoner: failingReasoner{}, Logger: slog.Default()})
	h := NewServer(g.server.g, slog.Default(), true, "", WithAssistant(asst)).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assistant/turns", strings.NewReader(`{"messages":[{"role":"shopper","text":"`+secret+`"}]}`)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"source":"deterministic"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	lhAssertOneLine(t, *values, "an assistant turn")
	for _, v := range *values {
		if strings.Contains(v, "my-secret-phrase") {
			t.Fatalf("a log attribute carries the message text: %q", v)
		}
	}
}
