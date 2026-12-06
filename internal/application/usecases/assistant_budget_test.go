package usecases

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/IQVO/storefront-bff/internal/application/ports"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

// meterReader installs a global MeterProvider over a manual reader for the
// test; build the assistant after it (the meter binds at construction).
func meterReader(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(prev) })
	return reader
}

func metricsOf(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]metricdata.Metrics{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

// turnLabels renders each turns data point as source/outcome/reason=count.
func turnLabels(t *testing.T, reader *sdkmetric.ManualReader) []string {
	t.Helper()
	var out []string
	for _, p := range metricsOf(t, reader)["storefront_bff.assistant.turns"].Data.(metricdata.Sum[int64]).DataPoints {
		src, _ := p.Attributes.Value("source")
		outcome, _ := p.Attributes.Value("outcome")
		reason, _ := p.Attributes.Value("reason")
		out = append(out, fmt.Sprintf("%s/%s/%s=%d", src.AsString(), outcome.AsString(), reason.AsString(), p.Value))
	}
	return out
}

func gaugeOf(t *testing.T, reader *sdkmetric.ManualReader, name string) (int64, string) {
	t.Helper()
	m, ok := metricsOf(t, reader)[name]
	if !ok {
		t.Fatalf("no metric %s", name)
	}
	return m.Data.(metricdata.Gauge[int64]).DataPoints[0].Value, m.Unit
}

// Every value of the bounded reason label (D2), from the way the turn ended.
func TestTurnsCarryTheFallbackReason(t *testing.T) {
	breaker := fmt.Errorf("anthropic: messages: %w: upstream llm: circuit open", reasoning.ErrBreakerOpen)
	for want, r := range map[string]ports.Reasoner{
		"model/ok/none":                             &scriptedReasoner{reply: "Here."},
		"deterministic/fallback/model_failed":       &scriptedReasoner{err: errors.New("anthropic: status 529 (overloaded_error)")},
		"deterministic/fallback/breaker_open":       &scriptedReasoner{err: breaker},
		"deterministic/ok/deterministic_configured": nil,
	} {
		reader := meterReader(t)
		a := newTestAssistant(newFakeShop(), r, 0)
		if _, err := a.TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")}); err != nil {
			t.Fatalf("%s: %v", want, err)
		}
		if got := turnLabels(t, reader); len(got) != 1 || got[0] != want+"=1" {
			t.Errorf("turns = %v, want %s=1", got, want)
		}
	}
}

func TestAnEmptyReplyIsAModelFailure(t *testing.T) {
	reader := meterReader(t)
	a := newTestAssistant(newFakeShop(), &scriptedReasoner{reply: " "}, 0)
	if _, err := a.TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")}); err != nil {
		t.Fatal(err)
	}
	if got := turnLabels(t, reader); len(got) != 1 || got[0] != "deterministic/fallback/model_failed=1" {
		t.Fatalf("turns = %v", got)
	}
}

func TestAModelThatRunsOutOfTimeIsATimeout(t *testing.T) {
	reader := meterReader(t)
	a := NewAssistant(newFakeShop(), AssistantConfig{Reasoner: &scriptedReasoner{hang: true}, TurnBudget: 200 * time.Millisecond, FallbackReserve: 100 * time.Millisecond})
	if _, err := a.TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")}); err != nil {
		t.Fatal(err)
	}
	if got := turnLabels(t, reader); len(got) != 1 || got[0] != "deterministic/fallback/timeout=1" {
		t.Fatalf("turns = %v", got)
	}
}

func TestAFailingFallbackKeepsItsReason(t *testing.T) {
	reader := meterReader(t)
	shop := newFakeShop()
	shop.searchErr = errors.New("down")
	a := newTestAssistant(shop, &scriptedReasoner{err: errors.New("x")}, 0)
	if _, err := a.TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")}); err == nil {
		t.Fatal("the fallback's own search failing is an error")
	}
	if got := turnLabels(t, reader); len(got) != 1 || got[0] != "deterministic/error/model_failed=1" {
		t.Fatalf("turns = %v", got)
	}
}

// budgetAssistant is a test assistant with a daily budget and a settable clock.
func budgetAssistant(r *scriptedReasoner, limit int64, now *time.Time) *Assistant {
	a := NewAssistant(newFakeShop(), AssistantConfig{Reasoner: r, Model: "test-model", DailyTokenBudget: limit})
	a.newID = func() string { return "turn-1" }
	a.tokens.now = func() time.Time { return *now }
	return a
}

func TestAnExhaustedBudgetAnswersDeterministicallyUntilMidnightUTC(t *testing.T) {
	reader := meterReader(t)
	now := time.Date(2026, 12, 6, 23, 0, 0, 0, time.UTC)
	r := &scriptedReasoner{reply: "Here.", in: 90, out: 15}
	a := budgetAssistant(r, 100, &now)
	in := AssistantTurnInput{Messages: say("kettle")}
	turn, err := a.TakeAssistantTurn(context.Background(), in)
	if err != nil || turn.Source != views.SourceModel {
		t.Fatalf("first turn %+v err %v", turn, err)
	}
	turn, err = a.TakeAssistantTurn(context.Background(), in)
	if err != nil || turn.Source != views.SourceDeterministic || r.calls != 1 || len(turn.Products) != 2 {
		t.Fatalf("an exhausted budget must skip the model: turn %+v err %v, model calls %d", turn, err, r.calls)
	}
	if spent, unit := gaugeOf(t, reader, "storefront_bff.assistant.tokens_spent_today"); spent != 105 || unit != "{token}" {
		t.Fatalf("tokens spent today = %d %s", spent, unit)
	}
	if limit, unit := gaugeOf(t, reader, "storefront_bff.assistant.token_budget"); limit != 100 || unit != "{token}" {
		t.Fatalf("token budget = %d %s", limit, unit)
	}
	now = now.Add(time.Hour)
	if turn, _ = a.TakeAssistantTurn(context.Background(), in); turn.Source != views.SourceModel || r.calls != 2 {
		t.Fatalf("a new UTC day must ask the model again: %+v", turn)
	}
	got := fmt.Sprint(turnLabels(t, reader))
	for _, want := range []string{"model/ok/none=2", "deterministic/fallback/budget_exhausted=1"} {
		if !strings.Contains(got, want) {
			t.Errorf("turns %s lack %s", got, want)
		}
	}
}

func TestAFailedModelCallStillSpendsItsTokens(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := budgetAssistant(&scriptedReasoner{err: errors.New("x"), in: 40, out: 2}, 1000, &now)
	if _, err := a.TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")}); err != nil {
		t.Fatal(err)
	}
	if got := a.tokens.spentToday(); got != 42 {
		t.Fatalf("spent = %d", got)
	}
}

func TestTheDeterministicReasonerSpendsNoBudget(t *testing.T) {
	reader := meterReader(t)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := budgetAssistant(nil, 0, &now)
	a.cfg.Reasoner = nil
	if _, err := a.TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")}); err != nil {
		t.Fatal(err)
	}
	spent, _ := gaugeOf(t, reader, "storefront_bff.assistant.tokens_spent_today")
	limit, _ := gaugeOf(t, reader, "storefront_bff.assistant.token_budget")
	if spent != 0 || limit != assistant.DefaultDailyTokenBudget {
		t.Fatalf("spent %d limit %d", spent, limit)
	}
}

func TestFallbackReasonOf(t *testing.T) {
	for err, want := range map[error]string{
		context.DeadlineExceeded:                          ReasonTimeout,
		fmt.Errorf("a: %w", context.DeadlineExceeded):     ReasonTimeout,
		fmt.Errorf("a: %w", reasoning.ErrBreakerOpen):     ReasonBreakerOpen,
		context.Canceled:                                  ReasonModelFailed,
		errEmptyReply:                                     ReasonModelFailed,
		errors.New("anthropic: status 400 (bad_request)"): ReasonModelFailed,
	} {
		if got := fallbackReason(err); got != want {
			t.Errorf("fallbackReason(%v) = %q, want %q", err, got, want)
		}
	}
}
