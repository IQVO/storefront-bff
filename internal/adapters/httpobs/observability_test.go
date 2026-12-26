package httpobs_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/IQVO/storefront-bff/internal/adapters/httpobs"
)

func TestChain_ProbesAreInvisibleAndNoQueryReachesSpans(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	reader := sdkmetric.NewManualReader()
	prevT, prevM := otel.GetTracerProvider(), otel.GetMeterProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetTracerProvider(prevT); otel.SetMeterProvider(prevM) })

	var logs bytes.Buffer
	r := chi.NewRouter()
	httpobs.UseObservability(r, r, "svc", slog.New(slog.NewJSONHandler(&logs, nil)), middleware.Recoverer)
	ok := func(http.ResponseWriter, *http.Request) {}
	r.Get("/healthz", ok)
	r.Get("/readyz", ok)
	r.Get("/products", ok)
	serve := func(target string) {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.AddCookie(&http.Cookie{Name: "sf_state", Value: "cookie-secret"})
		r.ServeHTTP(httptest.NewRecorder(), req)
	}
	serve("/healthz")
	serve("/readyz")
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	if len(spans.Ended()) != 0 || len(rm.ScopeMetrics) != 0 || logs.Len() != 0 {
		t.Fatalf("probes left telemetry: spans=%d metrics=%d log=%q", len(spans.Ended()), len(rm.ScopeMetrics), logs.String())
	}

	serve("/products?q=query-secret")
	if len(spans.Ended()) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans.Ended()))
	}
	got := spans.Ended()[0]
	dump := fmt.Sprintf("%s %v %s", got.Name(), got.Attributes(), logs.String())
	if strings.Contains(dump, "query-secret") || strings.Contains(dump, "cookie-secret") {
		t.Fatalf("a query or cookie value reached telemetry: %s", dump)
	}
}
