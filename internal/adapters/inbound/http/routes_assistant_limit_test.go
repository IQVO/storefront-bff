package http

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

const goodFeedback = `{"turnId":"turn-0123456789abcdef01234567","rating":"down","reason":"wrong_product"}`

// countingAssistant counts what reached the use case.
type countingAssistant struct {
	turns    int
	feedback []usecases.AssistantFeedbackInput
}

func (c *countingAssistant) TakeAssistantTurn(context.Context, usecases.AssistantTurnInput) (views.AssistantTurn, error) {
	c.turns++
	return views.AssistantTurn{TurnID: "t", Reply: "r", Products: []views.AssistantProduct{}, Proposals: []views.CartProposal{}, Source: "model"}, nil
}

func (c *countingAssistant) RecordAssistantFeedback(_ context.Context, in usecases.AssistantFeedbackInput) error {
	c.feedback = append(c.feedback, in)
	return nil
}

func assistantEdge(a AssistantTurns, opts ...Option) http.Handler {
	opts = append([]Option{WithAssistant(a)}, opts...)
	return NewServer(usecases.NewGateway(&stubUp{}, composition.DefaultBudgets()), slog.New(slog.NewTextHandler(io.Discard, nil)), true, "", opts...).Handler()
}

func post(h http.Handler, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFeedbackIsAccepted(t *testing.T) {
	c := &countingAssistant{}
	rec := post(assistantEdge(c), BasePath+"/assistant/feedback", goodFeedback, map[string]string{idempotencyKeyHeader: "ignored"})
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 || rec.Header().Get(replayedHeader) != "" || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("%d %v %q", rec.Code, rec.Header(), rec.Body)
	}
	want := usecases.AssistantFeedbackInput{TurnID: "turn-0123456789abcdef01234567", Rating: "down", Reason: "wrong_product"}
	if len(c.feedback) != 1 || c.feedback[0] != want {
		t.Fatalf("feedback = %+v", c.feedback)
	}
}

func TestFeedbackRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		body   string
		status int
		slug   string
	}{
		"free text":     {`{"turnId":"turn-0123456789abcdef01234567","rating":"down","comment":"ugly"}`, 400, "malformed-request"},
		"wrong type":    {`{"turnId":"turn-0123456789abcdef01234567","rating":1}`, 400, "malformed-request"},
		"trailing data": {goodFeedback + `{}`, 400, "malformed-request"},
		"empty":         {``, 400, "malformed-request"},
		"bad turn":      {`{"turnId":"turn-1","rating":"up"}`, 422, "validation-failed"},
		"bad rating":    {`{"turnId":"turn-0123456789abcdef01234567","rating":"meh"}`, 422, "validation-failed"},
		"bad reason":    {`{"turnId":"turn-0123456789abcdef01234567","rating":"down","reason":"slow"}`, 422, "validation-failed"},
	} {
		g := newRig()
		rec := g.do(http.MethodPost, "/assistant/feedback", tc.body, "")
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), "/problems/"+tc.slug) || len(g.up.calls) != 0 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestFeedbackWithoutAnAssistantIs503(t *testing.T) {
	srv := NewServer(usecases.NewGateway(&stubUp{}, composition.DefaultBudgets()), slog.New(slog.NewTextHandler(io.Discard, nil)), true, "")
	rec := post(srv.Handler(), "/assistant/feedback", goodFeedback, nil)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "upstream-unavailable") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

const turnBody = `{"messages":[{"role":"shopper","text":"kettle"}]}`

func TestARefusedTurnNeverReachesTheAssistant(t *testing.T) {
	c := &countingAssistant{}
	h := assistantEdge(c, WithAssistantRateLimit(usecases.NewAssistantRateLimiter(1)))
	if rec := post(h, "/assistant/turns", turnBody, nil); rec.Code != 200 {
		t.Fatalf("first turn: %d %s", rec.Code, rec.Body)
	}
	rec := post(h, "/assistant/turns", turnBody, nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Content-Type") != "application/problem+json" ||
		!strings.Contains(rec.Body.String(), `"/problems/rate-limited"`) || rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("second turn: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	if c.turns != 1 {
		t.Fatalf("a refused turn reached the assistant: %d turns", c.turns)
	}
	// Feedback has its own bucket, and is limited the same way.
	if rec := post(h, "/assistant/feedback", goodFeedback, nil); rec.Code != 202 {
		t.Fatalf("first feedback: %d %s", rec.Code, rec.Body)
	}
	if rec := post(h, "/assistant/feedback", goodFeedback, nil); rec.Code != 429 || len(c.feedback) != 1 {
		t.Fatalf("second feedback: %d %s (%d recorded)", rec.Code, rec.Body, len(c.feedback))
	}
}

func TestOtherRoutesAreNotLimited(t *testing.T) {
	g := newRig()
	h := NewServer(g.server.g, slog.New(slog.NewTextHandler(io.Discard, nil)), true, "", WithAssistantRateLimit(usecases.NewAssistantRateLimiter(1))).Handler()
	for range 3 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/products", nil))
		if rec.Code == 429 {
			t.Fatal("GET /products must not be rate limited")
		}
	}
}

// recordingLimiter records the client keys it was asked about.
type recordingLimiter struct{ keys []string }

func (r *recordingLimiter) Allow(_ context.Context, route, client string) (bool, time.Duration) {
	r.keys = append(r.keys, route+"|"+client)
	return true, 0
}

func TestTheClientKeyIsTheFirstForwardedAddressElseThePeer(t *testing.T) {
	l := &recordingLimiter{}
	h := assistantEdge(&countingAssistant{}, WithAssistantRateLimit(l))
	for _, xff := range []string{" 203.0.113.7 , 10.0.0.9", "", ", 10.0.0.9", strings.Repeat("a", 200)} {
		req := httptest.NewRequest(http.MethodPost, "/assistant/turns", strings.NewReader(turnBody))
		req.RemoteAddr = "198.51.100.4:51234"
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	req := httptest.NewRequest(http.MethodPost, "/assistant/feedback", strings.NewReader(goodFeedback))
	req.RemoteAddr = "unix-socket"
	h.ServeHTTP(httptest.NewRecorder(), req)
	want := []string{
		"/assistant/turns|203.0.113.7", "/assistant/turns|198.51.100.4", "/assistant/turns|198.51.100.4",
		"/assistant/turns|" + strings.Repeat("a", maxClientKeyLen), "/assistant/feedback|unix-socket",
	}
	if strings.Join(l.keys, " ") != strings.Join(want, " ") {
		t.Fatalf("keys = %q", l.keys)
	}
}

func TestRetryAfterIsWholeSecondsRoundedUp(t *testing.T) {
	h := assistantEdge(&countingAssistant{}, WithAssistantRateLimit(refusingLimiter(1500*time.Millisecond)))
	if rec := post(h, "/assistant/turns", turnBody, nil); rec.Code != 429 || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
}

type refusingLimiter time.Duration

func (r refusingLimiter) Allow(context.Context, string, string) (bool, time.Duration) {
	return false, time.Duration(r)
}
