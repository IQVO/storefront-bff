package mcp_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	inboundmcp "github.com/IQVO/storefront-bff/internal/adapters/inbound/mcp"
)

// Every tools/call leaves one span, a child of the HTTP request's span, with a
// bounded name and no argument or error text.
func TestToolCallsAreTraced(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	prev := otel.GetTracerProvider()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	handler := inboundmcp.Handler(inboundmcp.NewServer(inboundmcp.Deps{Shop: &fakeShop{}, WebURL: "https://shop.example"}))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, span := tp.Tracer("test").Start(r.Context(), "http")
		defer span.End()
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer srv.Close()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "1"}, nil).
		Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()

	for _, p := range []*sdk.CallToolParams{
		{Name: "get_cart", Arguments: map[string]any{"cartId": "cart-1"}},
		{Name: "get_cart", Arguments: map[string]any{"secret-argument": true}},
		{Name: "secret-tool"},
	} {
		_, _ = session.CallTool(context.Background(), p)
	}

	var tools []sdktrace.ReadOnlySpan
	for _, s := range spans.Ended() {
		if strings.HasPrefix(s.Name(), "mcp.tool ") {
			tools = append(tools, s)
		}
	}
	want := []struct {
		name string
		code codes.Code
	}{{"mcp.tool get_cart", codes.Unset}, {"mcp.tool get_cart", codes.Error}, {"mcp.tool unknown", codes.Error}}
	if len(tools) != len(want) {
		t.Fatalf("tool spans = %d, want %d", len(tools), len(want))
	}
	for i, s := range tools {
		if s.Name() != want[i].name || s.Status().Code != want[i].code {
			t.Errorf("span %d = %q %v, want %q %v", i, s.Name(), s.Status().Code, want[i].name, want[i].code)
		}
		if !s.Parent().IsValid() {
			t.Errorf("span %d is not a child of the request span", i)
		}
		if dump := fmt.Sprint(s.Attributes(), s.Events(), s.Status()); strings.Contains(dump, "secret") {
			t.Errorf("client text reached the span: %s", dump)
		}
	}
}
