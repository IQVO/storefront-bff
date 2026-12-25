package rest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTracedTransport_QueryReachesTheUpstreamButNotTheSpan(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.URL.RawQuery }))
	defer srv.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/shoppers?email=a%40b.example", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: tracedTransport(http.DefaultTransport)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	if got != "email=a%40b.example" || req.URL.RawQuery != got {
		t.Fatalf("upstream got %q, caller's request now %q", got, req.URL.RawQuery)
	}
	if len(spans.Ended()) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans.Ended()))
	}
	if dump := fmt.Sprint(spans.Ended()[0].Attributes()); strings.Contains(dump, "email") {
		t.Fatalf("the query reached the span: %s", dump)
	}
}
