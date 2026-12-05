package main

import (
	"context"
	"encoding/json"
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

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// upstream is one fake of the six sibling services: it answers GET /carts/c1 with a
// ready cart, GET /products with one hit and records every request.
type upstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []string
}

const (
	readyCart = `{"cartId":"c1","shopperId":"s-secret","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1}],"destinationPostalPrefix":"787","selections":[{"groupNo":1,"offerId":"o1"}],` +
		`"deliveryQuote":{"quotedAt":"t","groups":[{"groupNo":1,"lineNos":[1],"offers":[{"offerId":"o1","tier":"NEXT_DAY","deliverByEarliest":"2099-01-02","deliverByLatest":"2099-01-03","expiresAt":"2099-01-01T00:00:00Z"}]}]},` +
		`"checkoutReadiness":{"ready":true,"allGroupsSelected":true,"noOfferExpired":true},"version":2}`
	searchBody   = `{"items":[{"catalogItemId":"p1","title":"Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true}],"facets":[]}`
	productBody  = `{"catalogItemId":"p1","title":"Kettle","inStock":true,"purchasable":true,"effectivePrice":{"amountMinor":1999,"currency":"USD"}}`
	estimateBody = `{"computedAt":"2026-12-02T10:00:00Z","destinationPostalPrefix":"787","estimates":[{"catalogItemId":"p1","quantity":1,"options":[{"tier":"NEXT_DAY","window":{"start":"2026-12-03T14:00:00Z","end":"2026-12-04T02:00:00Z","timeZone":"America/Chicago"}}],"constraints":[]}]}`
)

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.seen = append(u.seen, r.Method+" "+r.URL.Path)
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /carts/c1":
			_, _ = io.WriteString(w, readyCart)
		case "GET /products":
			_, _ = io.WriteString(w, searchBody)
		case "GET /products/p1":
			_, _ = io.WriteString(w, productBody)
		case "POST /delivery-estimates":
			_, _ = io.WriteString(w, estimateBody)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"type":"/problems/not-found","title":"Not found","status":404}`)
		}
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
		case k == "A2A_ADDR":
			return "127.0.0.1:0"
		case k == "A2A_AGENT_URL":
			return "http://storefront-bff-a2a.warehouse-systems.svc.cluster.local:8093/"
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
	for _, want := range []string{"A2A_AGENT_URL is required", "STOREFRONT_WEB_URL is required", "PRODUCT_DISCOVERY_URL is required"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want it to name %q", err, want)
		}
	}
}

func TestRunRefusesARelativeAgentURLOrWebURL(t *testing.T) {
	for _, name := range []string{"A2A_AGENT_URL", "STOREFRONT_WEB_URL"} {
		err := run(context.Background(), env(newUpstream(t), map[string]string{name: "/relative"}), quietLog(), nil)
		if err == nil || !strings.Contains(err.Error(), name+" must be an absolute") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

// TestRunServesTheCardAndTheSkillsAndStopsCleanly wires the real binary against a fake
// upstream and drives it with the A2A SDK's own client, through BOTH mount points.
func TestRunServesTheCardAndTheSkillsAndStopsCleanly(t *testing.T) {
	up := newUpstream(t)
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, env(up, nil), quietLog(), ready) }()
	addr := <-ready

	for _, path := range []string{"/healthz", "/readyz"} {
		assertHealthy(ctx, t, "http://"+addr+path)
	}
	card := fetchCard(ctx, t, "http://"+addr+"/.well-known/agent-card.json")
	if card.Name != "storefront-bff" || len(card.Skills) != 2 || card.SupportedInterfaces[0].URL != "http://storefront-bff-a2a.warehouse-systems.svc.cluster.local:8093/" {
		t.Fatalf("card = %+v", card)
	}
	for _, endpoint := range []string{"/", "/a2a"} {
		assertSkills(ctx, t, endpoint, addr)
	}
	assertOnlyReadsAndEstimates(t, up)

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not stop")
	}
}

// assertSkills drives both skills over one endpoint.
func assertSkills(ctx context.Context, t *testing.T, endpoint, addr string) {
	t.Helper()
	client := newClient(ctx, t, "http://"+addr+endpoint)
	found := skill(ctx, t, client, map[string]any{"skill": "find_products_with_delivery", "arguments": map[string]any{"query": "kettle", "postalCode": "78701"}})
	if !strings.Contains(found, `"tier":"NEXT_DAY"`) || !strings.Contains(found, `"catalogItemId":"p1"`) {
		t.Fatalf("%s: find answer = %s", endpoint, found)
	}
	prepared := skill(ctx, t, client, map[string]any{"skill": "prepare_checkout", "arguments": map[string]any{"cartId": "c1", "idempotencyKey": "k-1"}})
	if !strings.Contains(prepared, `"status":"requires_escalation"`) || !strings.Contains(prepared, `"continueUrl":"https://shop.example/checkout?cartId=c1"`) {
		t.Fatalf("%s: prepare answer = %s", endpoint, prepared)
	}
	if strings.Contains(strings.ToLower(found+prepared), "s-secret") {
		t.Fatalf("%s: the upstream's shopper id reached the agent", endpoint)
	}
}

// assertOnlyReadsAndEstimates: a ready cart is read and never quoted, and nothing
// reaches checkout or customer-ordering.
func assertOnlyReadsAndEstimates(t *testing.T, up *upstream) {
	t.Helper()
	up.mu.Lock()
	defer up.mu.Unlock()
	for _, s := range up.seen {
		if strings.HasPrefix(s, "POST") && s != "POST /delivery-estimates" {
			t.Errorf("the agent made the write %q", s)
		}
		if strings.Contains(s, "checkout") || strings.Contains(s, "orders") || strings.Contains(s, "shopper") {
			t.Errorf("the agent reached %q", s)
		}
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

func fetchCard(ctx context.Context, t *testing.T, url string) a2a.AgentCard {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var card a2a.AgentCard
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil || resp.StatusCode != 200 {
		t.Fatalf("card %s: status %d err %v", url, resp.StatusCode, err)
	}
	return card
}

func newClient(ctx context.Context, t *testing.T, endpoint string) *a2aclient.Client {
	t.Helper()
	card := &a2a.AgentCard{SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(endpoint, a2a.TransportProtocolJSONRPC)}}
	client, err := a2aclient.NewFromCard(ctx, card)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// skill sends one skill request and returns the JSON of the reply's data part.
func skill(ctx context.Context, t *testing.T, client *a2aclient.Client, req map[string]any) string {
	t.Helper()
	resp, err := client.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(req))})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	msg, ok := resp.(*a2a.Message)
	if !ok || len(msg.Parts) == 0 {
		t.Fatalf("reply = %T", resp)
	}
	data, ok := msg.Parts[0].Content.(a2a.Data)
	if !ok {
		t.Fatalf("first reply part is %T", msg.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	return string(raw)
}

func TestRunFailsWhenTheAddressIsTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	err = run(context.Background(), env(newUpstream(t), map[string]string{"A2A_ADDR": "127.0.0.1:" + port}), quietLog(), nil)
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
	if d.serviceName != "storefront-bff-a2a" || d.serviceVersion == "" || d.otlpEndpoint == "" {
		t.Fatalf("defaults = %+v", d)
	}
	o := loadTelemetryEnv(func(k string) string {
		return map[string]string{"OTEL_SERVICE_NAME": "x", "SERVICE_VERSION": "v1", "OTEL_EXPORTER_OTLP_ENDPOINT": "c:4317"}[k]
	})
	if o.serviceName != "x" || o.serviceVersion != "v1" || o.otlpEndpoint != "c:4317" {
		t.Fatalf("overrides = %+v", o)
	}
}
