package anthropic

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/IQVO/storefront-bff/internal/adapters/outbound/rest"
)

// meterScope is the instrumentation scope of the adapter's GenAI metrics.
const meterScope = "github.com/IQVO/storefront-bff/internal/adapters/outbound/llm/anthropic"

// The bounded error.type values of gen_ai.client.operation.duration.
const (
	errorTimeout     = "timeout"
	errorHTTP4xx     = "http_4xx"
	errorHTTP5xx     = "http_5xx"
	errorBreakerOpen = "breaker_open"
	errorTransport   = "transport"
)

// CallRecord is what one Messages API request leaves for telemetry: the
// models, the provider's token counts and how long it took. Never a text.
type CallRecord struct {
	// RequestModel is the model asked; ResponseModel the one that answered
	// ("" when the call failed).
	RequestModel  string
	ResponseModel string
	// HasUsage is set when the answer carried a usage object.
	HasUsage     bool
	InputTokens  int64
	OutputTokens int64
	Duration     time.Duration
	// ErrorType is "" on success, else one of timeout, http_4xx, http_5xx,
	// breaker_open, transport.
	ErrorType string
}

// Recorder receives one CallRecord per Messages API request. The adapter
// owns no meter itself, so a test (or another backend) can take the records.
type Recorder interface {
	RecordCall(ctx context.Context, rec CallRecord)
}

// meterRecorder records the OTel GenAI client metrics (semconv):
// gen_ai.client.token.usage and gen_ai.client.operation.duration.
type meterRecorder struct {
	tokens   metric.Int64Histogram
	duration metric.Float64Histogram
}

// NewMeterRecorder builds the Recorder over an OTel meter.
func NewMeterRecorder(m metric.Meter) (Recorder, error) {
	tokens, err := m.Int64Histogram("gen_ai.client.token.usage", metric.WithUnit("{token}"),
		metric.WithDescription("Number of input and output tokens used per Messages API call."),
		metric.WithExplicitBucketBoundaries(1, 4, 16, 64, 256, 1024, 4096, 16384, 65536, 262144, 1048576, 4194304, 16777216, 67108864))
	if err != nil {
		return nil, err
	}
	duration, err := m.Float64Histogram("gen_ai.client.operation.duration", metric.WithUnit("s"),
		metric.WithDescription("Duration of one Messages API call."),
		metric.WithExplicitBucketBoundaries(0.01, 0.02, 0.04, 0.08, 0.16, 0.32, 0.64, 1.28, 2.56, 5.12, 10.24, 20.48, 40.96, 81.92))
	if err != nil {
		return nil, err
	}
	return &meterRecorder{tokens: tokens, duration: duration}, nil
}

// RecordCall records the duration of every call and, for an answer with a
// usage object, its input and output tokens.
func (m *meterRecorder) RecordCall(ctx context.Context, rec CallRecord) {
	attrs := []attribute.KeyValue{
		attribute.String("gen_ai.operation.name", "chat"),
		attribute.String("gen_ai.provider.name", "anthropic"),
		attribute.String("gen_ai.request.model", rec.RequestModel),
	}
	if rec.ResponseModel != "" {
		attrs = append(attrs, attribute.String("gen_ai.response.model", rec.ResponseModel))
	}
	durationAttrs := attrs
	if rec.ErrorType != "" {
		durationAttrs = append(durationAttrs[:len(durationAttrs):len(durationAttrs)], attribute.String("error.type", rec.ErrorType))
	}
	m.duration.Record(ctx, rec.Duration.Seconds(), metric.WithAttributes(durationAttrs...))
	if rec.ErrorType != "" || !rec.HasUsage {
		return
	}
	m.tokens.Record(ctx, rec.InputTokens, metric.WithAttributes(withTokenType(attrs, "input")...))
	m.tokens.Record(ctx, rec.OutputTokens, metric.WithAttributes(withTokenType(attrs, "output")...))
}

func withTokenType(attrs []attribute.KeyValue, kind string) []attribute.KeyValue {
	return append(attrs[:len(attrs):len(attrs)], attribute.String("gen_ai.token.type", kind))
}

// errorTypeOf maps a failed call to its bounded error.type.
func errorTypeOf(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return errorTimeout
	}
	if errors.Is(err, rest.ErrCircuitOpen) {
		return errorBreakerOpen
	}
	var status *StatusError
	if errors.As(err, &status) && status.Status >= 500 {
		return errorHTTP5xx
	}
	if errors.As(err, &status) && status.Status >= 400 {
		return errorHTTP4xx
	}
	return errorTransport
}

// timedCall runs one request and hands its record to the Recorder.
func (r *Reasoner) timedCall(ctx context.Context, req apiRequest) (*apiResponse, error) {
	start := time.Now()
	resp, err := r.call(ctx, req)
	rec := CallRecord{RequestModel: r.cfg.Model, Duration: time.Since(start)}
	if err != nil {
		rec.ErrorType = errorTypeOf(err)
	} else {
		rec.ResponseModel = resp.Model
		rec.HasUsage = resp.Usage != nil
		rec.InputTokens, rec.OutputTokens = resp.tokens()
	}
	r.cfg.Recorder.RecordCall(ctx, rec)
	return resp, err
}
