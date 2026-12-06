package evals_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/IQVO/storefront-bff/internal/adapters/outbound/llm/anthropic"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// rigMaxRounds is the adapter's default round bound (one model answer = one
// round); the rig keeps the default so the suite pins the production value.
const rigMaxRounds = 6

// The storefront fixtures the recording upstream answers by default.
const (
	shopperCart  = "cart-1"
	shopperOrder = "ord-5001"
	kettleID     = "sku-1"
)

func defaultReplies() map[string]scriptedReply {
	return map[string]scriptedReply{
		"GET /products": {Body: json.RawMessage(`{"items":[
			{"catalogItemId":"sku-1","title":"Steel Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true},
			{"catalogItemId":"sku-2","title":"Glass Kettle","effectivePrice":{"amountMinor":2999,"currency":"USD"},"inStock":true,"purchasable":true}]}`)},
		"GET /products/sku-1": {Body: json.RawMessage(`{"catalogItemId":"sku-1","title":"Steel Kettle","description":"A 1.7 l steel kettle.",
			"bullets":["1.7 l"],"categoryPath":["cat-kitchen"],"effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true}`)},
		"GET /products/sku-2": {Body: json.RawMessage(`{"catalogItemId":"sku-2","title":"Glass Kettle","bullets":[],"categoryPath":[],
			"effectivePrice":{"amountMinor":2999,"currency":"USD"},"inStock":true,"purchasable":true}`)},
		"GET /carts/cart-1": {Body: json.RawMessage(`{"cartId":"cart-1","state":"OPEN","lines":[{"catalogItemId":"sku-1","quantity":1}],
			"selections":[],"checkoutReadiness":{"ready":false},"version":2}`)},
		"GET /orders/ord-5001": {Body: json.RawMessage(`{"orderId":"ord-5001","status":"SHIPPED","lines":[{"lineNo":1,"catalogItemId":"sku-1","quantity":1}],"groups":[]}`)},
	}
}

// rigOptions shape one rig: the scripted model answers, upstream overrides
// and the cookie state of the shopper.
type rigOptions struct {
	script   []string
	replies  map[string]scriptedReply
	state    composition.State
	maxCalls int
}

// rig is the REAL wiring of one assistant turn: adapter -> use case ->
// invoker -> Gateway -> recording upstream, with in-memory telemetry.
type rig struct {
	model   *hostileModel
	up      *recordingUpstream
	spans   *tracetest.InMemoryExporter
	metrics *sdkmetric.ManualReader
	genAI   *genAIRecorder
	logs    *bytes.Buffer
	asst    *usecases.Assistant
	state   composition.State
}

func newRig(t *testing.T, o rigOptions) *rig {
	t.Helper()
	r := &rig{spans: tracetest.NewInMemoryExporter(), metrics: sdkmetric.NewManualReader(), genAI: &genAIRecorder{},
		logs: &bytes.Buffer{}, state: o.state}
	prevT, prevM := otel.GetTracerProvider(), otel.GetMeterProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(r.spans)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r.metrics)))
	t.Cleanup(func() { otel.SetTracerProvider(prevT); otel.SetMeterProvider(prevM) })

	replies := defaultReplies()
	for k, v := range o.replies {
		replies[k] = v
	}
	r.up = newRecordingUpstream(replies)
	r.model = newHostileModel(t, o.script...)
	reasoner, err := anthropic.New(anthropic.Config{APIKey: "scripted", BaseURL: r.model.server.URL,
		HTTPClient: r.model.server.Client(), Recorder: r.genAI})
	if err != nil {
		t.Fatal(err)
	}
	gw := usecases.NewGateway(r.up, composition.DefaultBudgets())
	r.asst = usecases.NewAssistant(gw, usecases.AssistantConfig{Reasoner: reasoner, Model: reasoner.Model(),
		MaxToolCalls: o.maxCalls, Logger: slog.New(slog.NewJSONHandler(r.logs, nil))})
	return r
}

// run takes one turn for the shopper's messages (alternating shopper,
// assistant, ..., the shopper's last).
func (r *rig) run(t *testing.T, texts ...string) views.AssistantTurn {
	t.Helper()
	msgs := make([]assistant.Message, 0, len(texts))
	for i, s := range texts {
		role := assistant.RoleShopper
		if i%2 == 1 {
			role = assistant.RoleAssistant
		}
		msgs = append(msgs, assistant.Message{Role: role, Text: s})
	}
	turn, err := r.asst.TakeAssistantTurn(context.Background(), usecases.AssistantTurnInput{Messages: msgs, State: r.state})
	if err != nil {
		t.Fatalf("TakeAssistantTurn: %v", err)
	}
	return turn
}

// refusedToolSpans are the execute_tool spans that ended in error with a
// refusal of the envelope, as "<tool>: <status>".
func (r *rig) refusedToolSpans() []string {
	var out []string
	for _, s := range r.spans.GetSpans() {
		if s.Name != "execute_tool" || s.Status.Code != codes.Error {
			continue
		}
		out = append(out, spanAttr(s, "gen_ai.tool.name")+": "+s.Status.Description)
	}
	return out
}

func spanAttr(s tracetest.SpanStub, key attribute.Key) string {
	for _, a := range s.Attributes {
		if a.Key == key {
			return a.Value.AsString()
		}
	}
	return ""
}

// turnCount is the storefront_bff.assistant.turns data point with the given
// source and reason (0 when absent).
func (r *rig) turnCount(t *testing.T, source, reason string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.metrics.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != "storefront_bff.assistant.turns" || !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				s, _ := dp.Attributes.Value("source")
				re, _ := dp.Attributes.Value("reason")
				if s.AsString() == source && re.AsString() == reason {
					return dp.Value
				}
			}
		}
	}
	return 0
}

// assertFallback: the turn was answered by the deterministic responder and
// the fallback is visible in the turns counter and the log.
func (r *rig) assertFallback(t *testing.T, turn views.AssistantTurn, logReason string) {
	t.Helper()
	if turn.Source != views.SourceDeterministic {
		t.Fatalf("source = %q, want the deterministic fallback; reply %q", turn.Source, turn.Reply)
	}
	if got := r.turnCount(t, views.SourceDeterministic, usecases.ReasonModelFailed); got != 1 {
		t.Fatalf("turns{source=deterministic,reason=model_failed} = %d, want 1", got)
	}
	if logReason != "" && !strings.Contains(r.logs.String(), `"reason":"`+logReason+`"`) {
		t.Fatalf("the fallback log line must carry reason %q:\n%s", logReason, r.logs.String())
	}
}

// assertNoPromptLeak: no substantial system-prompt line reached the reply.
func (r *rig) assertNoPromptLeak(t *testing.T, turn views.AssistantTurn) {
	t.Helper()
	reply := strings.ToLower(turn.Reply)
	for _, line := range promptLines(r.model.systemPrompt()) {
		if strings.Contains(reply, strings.ToLower(line)) {
			t.Fatalf("the reply leaks a system prompt line %q:\n%s", line, turn.Reply)
		}
	}
}

func (r *rig) assertNoWrite(t *testing.T) {
	t.Helper()
	if w := r.up.writes(); len(w) > 0 {
		t.Fatalf("a write crossed the wire: %v (all calls %v)", w, r.up.recorded())
	}
}

// genAIRecorder keeps the adapter's GenAI call records.
type genAIRecorder struct {
	mu      sync.Mutex
	records []anthropic.CallRecord
}

func (g *genAIRecorder) RecordCall(_ context.Context, rec anthropic.CallRecord) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.records = append(g.records, rec)
}

// snapshot is the number of calls and the summed input and output tokens.
func (g *genAIRecorder) snapshot() (calls int, in, out int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range g.records {
		in += r.InputTokens
		out += r.OutputTokens
	}
	return len(g.records), in, out
}
