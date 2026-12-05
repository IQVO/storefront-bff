package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// upstream is one fake of the six sibling services: it answers GET /carts/c1
// with a ready cart and records every request path.
type upstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []string
}

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.seen = append(u.seen, r.Method+" "+r.URL.Path)
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/carts/c1" {
			_, _ = io.WriteString(w, `{"cartId":"c1","shopperId":"s-secret","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1}],"destinationPostalPrefix":"787","selections":[{"groupNo":1,"offerId":"o1"}],`+
				`"deliveryQuote":{"quotedAt":"t","groups":[{"groupNo":1,"lineNos":[1],"offers":[{"offerId":"o1","tier":"NEXT_DAY","deliverByEarliest":"2099-01-02","deliverByLatest":"2099-01-03","expiresAt":"2099-01-01T00:00:00Z"}]}]},`+
				`"checkoutReadiness":{"ready":true,"allGroupsSelected":true,"noOfferExpired":true},"version":2}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"type":"/problems/not-found","title":"Not found","status":404}`)
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func env(up *upstream, extra map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := extra[k]; ok {
			return v
		}
		switch {
		case k == "MCP_ADDR":
			return "127.0.0.1:0"
		case k == "STOREFRONT_WEB_URL":
			return "https://shop.example"
		case strings.HasSuffix(k, "_URL"):
			return up.srv.URL
		}
		return ""
	}
}

func TestRunRefusesToBootWithoutItsConfiguration(t *testing.T) {
	err := run(context.Background(), func(string) string { return "" }, quietLog(), nil)
	if err == nil || !strings.Contains(err.Error(), "STOREFRONT_WEB_URL is required") || !strings.Contains(err.Error(), "PRODUCT_DISCOVERY_URL is required") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunRefusesARelativeWebURL(t *testing.T) {
	err := run(context.Background(), env(newUpstream(t), map[string]string{"STOREFRONT_WEB_URL": "/store"}), quietLog(), nil)
	if err == nil || !strings.Contains(err.Error(), "STOREFRONT_WEB_URL must be an absolute") {
		t.Fatalf("err = %v", err)
	}
}

// TestRunServesMCPOverStreamableHTTPAndShutsDown wires the real binary against
// a fake upstream and drives it with a real MCP client over HTTP.
func TestRunServesMCPOverStreamableHTTPAndShutsDown(t *testing.T) {
	up := newUpstream(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, env(up, nil), quietLog(), ready) }()
	addr := <-ready

	for _, path := range []string{"/healthz", "/readyz"} {
		assertHealthy(ctx, t, "http://"+addr+path)
	}
	for _, endpoint := range []string{"/mcp", "/"} {
		prepareThroughMCP(ctx, t, "http://"+addr+endpoint)
	}
	up.mu.Lock()
	for _, s := range up.seen {
		if !strings.HasPrefix(s, "GET /carts/c1") {
			t.Errorf("a ready cart made the upstream call %q", s)
		}
	}
	up.mu.Unlock()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not stop")
	}
}

func assertHealthy(ctx context.Context, t *testing.T, url string) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != `{"status":"ok"}` {
		t.Fatalf("%s: %d %s", url, resp.StatusCode, body)
	}
}

// prepareThroughMCP lists the tools and prepares the ready cart over one endpoint.
func prepareThroughMCP(ctx context.Context, t *testing.T, endpoint string) {
	t.Helper()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", endpoint, err)
	}
	defer func() { _ = session.Close() }()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 9 {
		t.Fatalf("%s: tools = %v err = %v", endpoint, tools, err)
	}
	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "prepare_checkout", Arguments: map[string]any{"cartId": "c1", "idempotencyKey": "k-1"}})
	if err != nil || res.IsError {
		t.Fatalf("%s: prepare_checkout = %+v err = %v", endpoint, res, err)
	}
	got := res.StructuredContent.(map[string]any)
	got = plainJSON(t, got) // numbers as float64 (go-sdk 1.9)
	if got["status"] != "requires_escalation" || got["continueUrl"] != "https://shop.example/checkout?cartId=c1" {
		t.Fatalf("%s: result = %v", endpoint, got)
	}
	if strings.Contains(strings.ToLower(text(res)), "s-secret") {
		t.Fatalf("%s: the upstream's shopper id reached the agent: %s", endpoint, text(res))
	}
}

func text(res *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestRunFailsWhenTheAddressIsTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	err = run(context.Background(), env(newUpstream(t), map[string]string{"MCP_ADDR": "127.0.0.1:" + port}), quietLog(), nil)
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewLoggerLevels(t *testing.T) {
	ctx := context.Background()
	for in, want := range map[string]slog.Level{"debug": slog.LevelDebug, "WARN": slog.LevelWarn, "warning": slog.LevelWarn, "error": slog.LevelError, "": slog.LevelInfo, "nonsense": slog.LevelInfo} {
		l := newLogger(in)
		if !l.Enabled(ctx, want) {
			t.Errorf("LOG_LEVEL %q does not log %v", in, want)
		}
		if want > slog.LevelDebug && l.Enabled(ctx, want-1) {
			t.Errorf("LOG_LEVEL %q logs below %v", in, want)
		}
	}
}

func TestTelemetryEnvDefaultsAndOverrides(t *testing.T) {
	d := loadTelemetryEnv(func(string) string { return "" })
	if d.serviceName != "storefront-bff-mcp" || d.serviceVersion == "" || d.otlpEndpoint == "" {
		t.Fatalf("defaults = %+v", d)
	}
	o := loadTelemetryEnv(func(k string) string {
		return map[string]string{"OTEL_SERVICE_NAME": "x", "SERVICE_VERSION": "v1", "OTEL_EXPORTER_OTLP_ENDPOINT": "c:4317"}[k]
	})
	if o.serviceName != "x" || o.serviceVersion != "v1" || o.otlpEndpoint != "c:4317" {
		t.Fatalf("overrides = %+v", o)
	}
}
