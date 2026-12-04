//go:build integration

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// itServer is one booted cmd/mcp run().
type itServer struct {
	addr   string
	cancel context.CancelFunc
	done   chan error
}

// itStart boots the REAL run() from its documented environment and waits for
// the ready signal. The caller owns the shutdown (itStop).
func itStart(t *testing.T, f *itFakes, extra map[string]string) *itServer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, f.env(extra), quietLog(), ready) }()
	select {
	case addr := <-ready:
		return &itServer{addr: addr, cancel: cancel, done: done}
	case err := <-done:
		cancel()
		t.Fatalf("run stopped before it was ready: %v", err)
	case <-time.After(30 * time.Second):
		cancel()
		t.Fatal("run was not ready in 30s")
	}
	return nil
}

// itStop cancels the run context and returns run's result.
func itStop(t *testing.T, s *itServer) error {
	t.Helper()
	s.cancel()
	select {
	case err := <-s.done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("run did not stop within the documented drain")
		return nil
	}
}

// itBoot boots run() and stops it (clean shutdown required) on cleanup.
func itBoot(t *testing.T, f *itFakes, extra map[string]string) *itServer {
	t.Helper()
	s := itStart(t, f, extra)
	t.Cleanup(func() {
		if err := itStop(t, s); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})
	return s
}

// itClient connects a real MCP client to one endpoint of the running server.
func itClient(t *testing.T, s *itServer, endpoint string) *sdk.ClientSession {
	t.Helper()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "it", Version: "0"}, nil).
		Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: "http://" + s.addr + endpoint}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", endpoint, err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// itCall calls a tool and returns the raw result (a tool error is a result).
func itCall(t *testing.T, session *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error, want a tool result: %v", name, err)
	}
	return res
}

// itOK calls a tool, requires success and returns the structured content with
// plain float64 numbers (go-sdk 1.9 decodes them as json.Number).
func itOK(t *testing.T, session *sdk.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res := itCall(t, session, name, args)
	if res.IsError {
		t.Fatalf("%s: tool error %s", name, itContent(t, res))
	}
	sc, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("%s: structured content = %#v", name, res.StructuredContent)
	}
	if strings.Contains(itContent(t, res), "s-secret") {
		t.Fatalf("%s: the upstream's shopper id reached the agent: %s", name, itContent(t, res))
	}
	return plainJSON(t, sc)
}

// itContent is the JSON-marshalled res.Content (never %v of the SDK types).
func itContent(t *testing.T, res *sdk.CallToolResult) string {
	t.Helper()
	b, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// itToolError calls a tool, requires an isError result and returns its JSON text.
func itToolError(t *testing.T, session *sdk.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res := itCall(t, session, name, args)
	if !res.IsError {
		t.Fatalf("%s: want a tool error, got %s", name, itContent(t, res))
	}
	return itContent(t, res)
}

func itGet(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// Documented tool set and authority levels: docs/docs/mcp/tools.md (table
// "Tools"), ADR 0008 decision 1 and ADR 0009 decision 2 (suggest_reorder).
var itAuthority = map[string]string{
	"search_catalog": "L1", "get_product": "L1", "get_cart": "L1", "get_order_status": "L1",
	"rank_delivery_options": "L2", "suggest_reorder": "L2",
	"create_cart": "L3", "update_cart": "L3", "prepare_checkout": "L3",
}

// assertToolSet checks one endpoint's tools/list against the documented set
// and authority levels, and that only the L3 tools are not read-only.
func assertToolSet(t *testing.T, endpoint string, tools []*sdk.Tool) {
	t.Helper()
	got := map[string]string{}
	for _, tool := range tools {
		level, _ := tool.Meta["com.warehouse/authority"].(string)
		got[tool.Name] = level
		if write := level == "L3"; tool.Annotations == nil || tool.Annotations.ReadOnlyHint == write {
			t.Errorf("%s %s: annotations = %+v at %s", endpoint, tool.Name, tool.Annotations, level)
		}
	}
	if len(got) != len(itAuthority) {
		t.Fatalf("%s tools = %v, want the nine documented", endpoint, got)
	}
	for name, level := range itAuthority {
		if got[name] != level {
			t.Errorf("%s: %s authority = %q, want %s", endpoint, name, got[name], level)
		}
	}
}

// itGone requires that nothing listens at the url any more.
func itGone(t *testing.T, url string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("the listener still answers after shutdown")
	}
}

// Boot, probes, both mount points, the nine tools with their authority and
// the clean shutdown (docs/docs/mcp/tools.md "Probes", "Endpoint", ADR 0008).
func TestIntegrationBootServesProbesBothMountsAndStopsCleanly(t *testing.T) {
	t.Parallel()
	f := newItFakes(t)
	s := itStart(t, f, nil)
	for _, p := range []string{"/healthz", "/readyz"} {
		if code, body := itGet(t, "http://"+s.addr+p); code != 200 || body != `{"status":"ok"}` {
			t.Fatalf("%s = %d %s", p, code, body)
		}
	}
	for _, endpoint := range []string{"/mcp", "/"} {
		tools, err := itClient(t, s, endpoint).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatalf("%s tools/list: %v", endpoint, err)
		}
		assertToolSet(t, endpoint, tools.Tools)
	}
	if reqs := f.requests(""); len(reqs) != 0 {
		t.Fatalf("booting and listing tools called the upstreams: %v", reqs)
	}
	if err := itStop(t, s); err != nil {
		t.Fatalf("clean shutdown: %v", err)
	}
	itGone(t, "http://"+s.addr+"/healthz")
}

// No tool places an order, opens a checkout session, or touches a shopper,
// an account or an address (ADR 0008 decisions 2 and 3): asking for one is refused.
func TestIntegrationNoPurchaseOrShopperToolExists(t *testing.T) {
	t.Parallel()
	s := itBoot(t, newItFakes(t), nil)
	session := itClient(t, s, "/mcp")
	for _, name := range []string{"complete_checkout", "confirm_checkout", "place_order", "cancel_order", "get_shopper", "get_me", "add_address"} {
		if _, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: map[string]any{}}); err == nil {
			t.Errorf("%s answered: ADR 0008 says the surface has no such tool", name)
		}
	}
}

// Stateless Streamable HTTP: no Mcp-Session-Id is issued (ADR 0008 decision 3).
func TestIntegrationIssuesNoMCPSessionID(t *testing.T) {
	t.Parallel()
	s := itBoot(t, newItFakes(t), nil)
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"it","version":"0"}}}`
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://"+s.addr+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(out), "storefront-bff-mcp") {
		t.Fatalf("initialize = %d %s", resp.StatusCode, out)
	}
	if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
		t.Fatalf("a stateless server issued the session %q", id)
	}
}

// The process refuses to boot without STOREFRONT_WEB_URL and dials nothing
// (docs/docs/mcp/tools.md "Needs", ADR 0008 decision 6).
func TestIntegrationRefusesToBootWithoutStorefrontWebURL(t *testing.T) {
	t.Parallel()
	f := newItFakes(t)
	getenv := f.env(nil)
	err := run(context.Background(), func(k string) string {
		if k == "STOREFRONT_WEB_URL" {
			return ""
		}
		return getenv(k)
	}, quietLog(), nil)
	if err == nil || !strings.Contains(err.Error(), "STOREFRONT_WEB_URL is required") {
		t.Fatalf("err = %v", err)
	}
	if reqs := f.requests(""); len(reqs) != 0 {
		t.Fatalf("a refused boot dialled the upstreams: %v", reqs)
	}
}
