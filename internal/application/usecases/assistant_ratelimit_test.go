package usecases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

const feedbackTurn = "turn-0123456789abcdef01234567"

// sumLabels renders each data point of the counter name as k=v,...=count,
// the attribute keys in the order given.
func sumLabels(t *testing.T, m metricdata.Metrics, keys ...string) []string {
	t.Helper()
	sum, ok := m.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("%s is not an int64 sum", m.Name)
	}
	var out []string
	for _, p := range sum.DataPoints {
		var parts []string
		for _, k := range keys {
			v, _ := p.Attributes.Value(attribute.Key(k))
			parts = append(parts, k+"="+v.AsString())
		}
		out = append(out, fmt.Sprintf("%s:%d", strings.Join(parts, ","), p.Value))
	}
	return out
}

func TestFeedbackIsCountedAndLoggedOnce(t *testing.T) {
	reader := meterReader(t)
	var buf bytes.Buffer
	a := NewAssistant(newFakeShop(), AssistantConfig{Logger: slog.New(slog.NewJSONHandler(&buf, nil))})
	if err := a.RecordAssistantFeedback(context.Background(), AssistantFeedbackInput{TurnID: feedbackTurn, Rating: "down", Reason: "unsafe"}); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordAssistantFeedback(context.Background(), AssistantFeedbackInput{TurnID: feedbackTurn, Rating: "up"}); err != nil {
		t.Fatal(err)
	}
	got := sumLabels(t, metricsOf(t, reader)["storefront_bff.assistant.feedback"], "rating", "reason")
	if strings.Join(got, " ") != "rating=down,reason=unsafe:1 rating=up,reason=none:1" &&
		strings.Join(got, " ") != "rating=up,reason=none:1 rating=down,reason=unsafe:1" {
		t.Fatalf("feedback counter = %v", got)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want one line per rating, got %q", buf.String())
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["msg"] != "assistant feedback" || rec["level"] != "INFO" || rec["turn_id"] != feedbackTurn ||
		rec["rating"] != "down" || rec["reason"] != "unsafe" || len(rec) != 6 {
		t.Fatalf("log line = %v", rec)
	}
}

func TestInvalidFeedbackIsA422AndRecordsNothing(t *testing.T) {
	reader := meterReader(t)
	var buf bytes.Buffer
	a := NewAssistant(newFakeShop(), AssistantConfig{Logger: slog.New(slog.NewJSONHandler(&buf, nil))})
	for _, in := range []AssistantFeedbackInput{
		{TurnID: "turn-1", Rating: "up"},
		{TurnID: feedbackTurn, Rating: "sideways"},
		{TurnID: feedbackTurn, Rating: "down", Reason: "my words here"},
	} {
		err := a.RecordAssistantFeedback(context.Background(), in)
		if !errors.Is(err, composition.ErrInvalid) || strings.Contains(err.Error(), "my words") {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if _, ok := metricsOf(t, reader)["storefront_bff.assistant.feedback"]; ok || buf.Len() != 0 {
		t.Fatalf("an invalid rating was recorded: %s", buf.String())
	}
}

func TestRateLimiterRefusesOverTheRateAndCounts(t *testing.T) {
	reader := meterReader(t)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	l := NewAssistantRateLimiter(2)
	l.now = func() time.Time { return now }
	ctx := context.Background()
	for i := range 2 {
		if ok, _ := l.Allow(ctx, "/assistant/turns", "10.0.0.1"); !ok {
			t.Fatalf("request %d of the burst refused", i+1)
		}
	}
	ok, wait := l.Allow(ctx, "/assistant/turns", "10.0.0.1")
	if ok || wait != 30*time.Second {
		t.Fatalf("over the rate: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.Allow(ctx, "/assistant/turns", "10.0.0.2"); !ok {
		t.Fatal("another client has its own bucket")
	}
	if ok, _ := l.Allow(ctx, "/assistant/feedback", "10.0.0.1"); !ok {
		t.Fatal("each route has its own bucket")
	}
	got := sumLabels(t, metricsOf(t, reader)["storefront_bff.assistant.rate_limited"], "route")
	if len(got) != 1 || got[0] != "route=/assistant/turns:1" {
		t.Fatalf("rate_limited = %v", got)
	}
	if l.PerMinute() != 2 || NewAssistantRateLimiter(0).PerMinute() != 20 {
		t.Fatal("the rate (default 20) is kept")
	}
}

func TestRateLimiterForgetsFullBucketsAtItsCap(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	l := NewAssistantRateLimiter(2)
	l.maxKeys = 3
	l.now = func() time.Time { return now }
	ctx := context.Background()
	for _, c := range []string{"a", "b", "c"} {
		l.Allow(ctx, "/r", c)
	}
	if l.size() != 3 {
		t.Fatalf("size = %d", l.size())
	}
	now = now.Add(30 * time.Second) // every bucket is full again
	l.Allow(ctx, "/r", "d")
	if l.size() != 1 {
		t.Fatalf("full buckets must be swept when a new client meets the cap, size = %d", l.size())
	}
}

func TestRateLimiterEvictsTheBucketClosestToFullWhenNoneIs(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	l := NewAssistantRateLimiter(2)
	l.maxKeys = 2
	l.now = func() time.Time { return now }
	ctx := context.Background()
	l.Allow(ctx, "/r", "a") // full again at +30s
	l.Allow(ctx, "/r", "b")
	l.Allow(ctx, "/r", "b") // full again at +60s
	l.Allow(ctx, "/r", "c")
	if l.size() != 2 {
		t.Fatalf("the cap holds: size = %d", l.size())
	}
	if ok, _ := l.Allow(ctx, "/r", "b"); ok {
		t.Fatal("b (the emptiest bucket) must have been kept, and it is empty")
	}
}

func TestRateLimiterKeysEveryClientAtMostOnce(t *testing.T) {
	l := NewAssistantRateLimiter(5)
	ctx := context.Background()
	for range 3 {
		l.Allow(ctx, "/r", "a")
	}
	if l.size() != 1 || DefaultAssistantRateLimitKeys != 10000 || NewAssistantRateLimiter(5).maxKeys != DefaultAssistantRateLimitKeys {
		t.Fatalf("size = %d, cap = %d", l.size(), DefaultAssistantRateLimitKeys)
	}
}
