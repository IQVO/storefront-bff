package anthropic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/IQVO/storefront-bff/internal/adapters/outbound/rest"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
)

// Answers of the Messages API with their usage object.
const (
	toolUseWithUsage = `{"model":"claude-sonnet-4-5-20250929","stop_reason":"tool_use","usage":{"input_tokens":1200,"output_tokens":80},` +
		`"content":[{"type":"tool_use","id":"tu1","name":"search_catalog","input":{"query":"kettle"}}]}`
	textWithUsage = `{"model":"claude-sonnet-4-5-20250929","stop_reason":"end_turn",` +
		`"usage":{"input_tokens":1500,"output_tokens":60,"cache_creation_input_tokens":10,"cache_read_input_tokens":5},` +
		`"content":[{"type":"text","text":"Here."}]}`
)

// meteredServer is a reasoner over the fake API whose metrics land in reader.
func meteredServer(t *testing.T, api http.Handler, cfg Config) (*Reasoner, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	rec, err := NewMeterRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	cfg.APIKey, cfg.BaseURL, cfg.Recorder = "k-test", srv.URL, rec
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r, reader
}

func collect(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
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

// attrString renders an attribute set as sorted k=v pairs.
func attrString(set attribute.Set) string {
	var parts []string
	for _, kv := range set.ToSlice() {
		parts = append(parts, string(kv.Key)+"="+kv.Value.String())
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

const baseAttrs = "gen_ai.operation.name=chat,gen_ai.provider.name=anthropic,gen_ai.request.model=claude-sonnet-4-5"

func TestTokenUsageAndDurationAreRecordedPerCall(t *testing.T) {
	r, reader := meteredServer(t, &fakeAPI{answers: []string{toolUseWithUsage, textWithUsage}}, Config{})
	reply, err := r.Converse(context.Background(), brief(), &recordingInvoker{})
	if err != nil {
		t.Fatal(err)
	}
	if reply.InputTokens != 1200+1500+10+5 || reply.OutputTokens != 80+60 {
		t.Fatalf("reply tokens in %d out %d", reply.InputTokens, reply.OutputTokens)
	}
	metrics := collect(t, reader)
	tokens := metrics["gen_ai.client.token.usage"]
	if tokens.Unit != "{token}" {
		t.Fatalf("token unit = %q", tokens.Unit)
	}
	got := map[string]string{}
	for _, p := range tokens.Data.(metricdata.Histogram[int64]).DataPoints {
		got[attrString(p.Attributes)] = fmt.Sprintf("count=%d sum=%d", p.Count, p.Sum)
	}
	resp := ",gen_ai.response.model=claude-sonnet-4-5-20250929"
	want := map[string]string{
		baseAttrs + resp + ",gen_ai.token.type=input":  "count=2 sum=2715",
		baseAttrs + resp + ",gen_ai.token.type=output": "count=2 sum=140",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("token points = %v\nwant %v", got, want)
	}
	duration := metrics["gen_ai.client.operation.duration"]
	points := duration.Data.(metricdata.Histogram[float64]).DataPoints
	if duration.Unit != "s" || len(points) != 1 || points[0].Count != 2 || attrString(points[0].Attributes) != baseAttrs+resp {
		t.Fatalf("duration = %+v", duration)
	}
	if points[0].Sum <= 0 || points[0].Sum > 5 {
		t.Fatalf("duration sum = %v s", points[0].Sum)
	}
}

func TestAFailedCallRecordsItsErrorTypeAndNoTokens(t *testing.T) {
	r, reader := meteredServer(t, &fakeAPI{status: 529, answers: []string{`{"type":"error","error":{"type":"overloaded_error"}}`}}, Config{Model: "claude-haiku-4-5"})
	if _, err := r.Converse(context.Background(), brief(), &recordingInvoker{}); err == nil {
		t.Fatal("a 529 must fail")
	}
	metrics := collect(t, reader)
	if _, ok := metrics["gen_ai.client.token.usage"]; ok {
		t.Fatal("a failed call must record no tokens")
	}
	points := metrics["gen_ai.client.operation.duration"].Data.(metricdata.Histogram[float64]).DataPoints
	want := "error.type=http_5xx,gen_ai.operation.name=chat,gen_ai.provider.name=anthropic,gen_ai.request.model=claude-haiku-4-5"
	if len(points) != 1 || points[0].Count != 1 || attrString(points[0].Attributes) != want {
		t.Fatalf("duration points = %+v", points)
	}
}

func TestAnAnswerWithoutUsageRecordsNoTokens(t *testing.T) {
	r, reader := meteredServer(t, &fakeAPI{answers: []string{textAnswer}}, Config{})
	if _, err := r.Converse(context.Background(), brief(), &recordingInvoker{}); err != nil {
		t.Fatal(err)
	}
	metrics := collect(t, reader)
	if _, ok := metrics["gen_ai.client.token.usage"]; ok {
		t.Fatal("no usage object, no token points")
	}
	if _, ok := metrics["gen_ai.client.operation.duration"]; !ok {
		t.Fatal("the call's duration must still be recorded")
	}
}

// callLog is a Recorder that keeps every record.
type callLog struct{ calls []CallRecord }

func (c *callLog) RecordCall(_ context.Context, rec CallRecord) { c.calls = append(c.calls, rec) }

func TestErrorTypesAreBounded(t *testing.T) {
	for name, c := range map[string]struct {
		api  *fakeAPI
		want string
	}{
		"5xx":       {&fakeAPI{status: 502, answers: []string{`<html>`}}, errorHTTP5xx},
		"4xx":       {&fakeAPI{status: 400, answers: []string{`{"type":"error","error":{"type":"invalid_request_error"}}`}}, errorHTTP4xx},
		"429":       {&fakeAPI{status: 429, answers: []string{`{}`}}, errorHTTP4xx},
		"not json":  {&fakeAPI{answers: []string{`nope`}}, errorTransport},
		"redirect":  {&fakeAPI{status: 302, answers: []string{``}}, errorTransport},
		"ok answer": {&fakeAPI{answers: []string{textAnswer}}, ""},
	} {
		log := &callLog{}
		r := newServer(t, c.api, Config{Recorder: log})
		_, _ = r.Converse(context.Background(), brief(), &recordingInvoker{})
		if len(log.calls) != 1 || log.calls[0].ErrorType != c.want || log.calls[0].RequestModel != defaultModel {
			t.Errorf("%s: records = %+v, want error type %q", name, log.calls, c.want)
		}
	}
}

func TestErrorTypeOf(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("x: %w", context.DeadlineExceeded): errorTimeout,
		fmt.Errorf("x: %w", rest.ErrCircuitOpen):      errorBreakerOpen,
		&StatusError{Status: 500}:                     errorHTTP5xx,
		&StatusError{Status: 499}:                     errorHTTP4xx,
		&StatusError{Status: 400}:                     errorHTTP4xx,
		&StatusError{Status: 399}:                     errorTransport,
		context.Canceled:                              errorTransport,
		errors.New("dial tcp: refused"):               errorTransport,
	} {
		if got := errorTypeOf(err); got != want {
			t.Errorf("errorTypeOf(%v) = %q, want %q", err, got, want)
		}
	}
}

func TestATimeoutIsRecordedAsTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	t.Cleanup(func() { close(block); srv.Close() })
	log := &callLog{}
	r, _ := New(Config{APIKey: "k", BaseURL: srv.URL, CallTimeout: 50 * time.Millisecond, Recorder: log})
	_, _ = r.Converse(context.Background(), brief(), &recordingInvoker{})
	if len(log.calls) != 1 || log.calls[0].ErrorType != errorTimeout || log.calls[0].Duration < 40*time.Millisecond {
		t.Fatalf("records = %+v", log.calls)
	}
}

func TestAnOpenBreakerIsRecordedAndNamedToTheUseCase(t *testing.T) {
	log := &callLog{}
	r := newServer(t, &fakeAPI{status: 500, answers: []string{`{}`}}, Config{Recorder: log})
	for range 5 {
		_, _ = r.Converse(context.Background(), brief(), &recordingInvoker{})
	}
	_, err := r.Converse(context.Background(), brief(), &recordingInvoker{})
	if !errors.Is(err, reasoning.ErrBreakerOpen) || !errors.Is(err, rest.ErrCircuitOpen) {
		t.Fatalf("err = %v", err)
	}
	if last := log.calls[len(log.calls)-1]; last.ErrorType != errorBreakerOpen {
		t.Fatalf("last record = %+v", last)
	}
}

func TestNewDefaultsTheRecorder(t *testing.T) {
	r, err := New(Config{APIKey: "k", BaseURL: "http://llm.example.invalid"})
	if err != nil || r.cfg.Recorder == nil {
		t.Fatalf("recorder %v err %v", r.cfg.Recorder, err)
	}
}
