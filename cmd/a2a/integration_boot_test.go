//go:build integration

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	inbounda2a "github.com/IQVO/storefront-bff/internal/adapters/inbound/a2a"
	"github.com/IQVO/storefront-bff/internal/adapters/outbound/rest"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/config"
)

const itAgentURL = "http://storefront-bff-a2a.warehouse-systems.svc.cluster.local:8093/"

// itServer is one booted cmd/a2a run().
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

// itDiscover resolves the agent card the server SERVES at its well-known path
// and builds a client from it, dialling endpoint (the card advertises the
// in-cluster A2A_AGENT_URL, which a test cannot reach, so the URL is rewritten).
func itDiscover(t *testing.T, s *itServer, endpoint string) (*a2a.AgentCard, *a2aclient.Client) {
	t.Helper()
	card, err := agentcard.NewResolver(nil).Resolve(context.Background(), "http://"+s.addr)
	if err != nil {
		t.Fatalf("resolve the served card: %v", err)
	}
	served := *card
	served.SupportedInterfaces = []*a2a.AgentInterface{a2a.NewAgentInterface("http://"+s.addr+endpoint, a2a.TransportProtocolJSONRPC)}
	client, err := a2aclient.NewFromCard(context.Background(), &served)
	if err != nil {
		t.Fatal(err)
	}
	return card, client
}

// itAnswer is one skill reply: the envelope, the raw JSON and the text part.
type itReply struct {
	env  map[string]any
	raw  string
	text string
	ctx  string
}

// itSend sends one skill request as the first (data) part and returns the reply.
func itSend(t *testing.T, client *a2aclient.Client, part *a2a.Part) itReply {
	t.Helper()
	msg := a2a.NewMessage(a2a.MessageRoleUser, part)
	msg.ContextID = "ctx-it-1"
	resp, err := client.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: msg})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	reply, ok := resp.(*a2a.Message)
	if !ok || len(reply.Parts) != 2 {
		t.Fatalf("reply = %T %+v, want ONE message with a data and a text part", resp, resp)
	}
	data, ok := reply.Parts[0].Content.(a2a.Data)
	if !ok {
		t.Fatalf("first reply part is %T", reply.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	text, _ := reply.Parts[1].Content.(a2a.Text)
	if strings.Contains(string(raw), "s-secret") {
		t.Fatalf("the upstream's shopper id reached the agent: %s", raw)
	}
	return itReply{env: env, raw: string(raw), text: string(text), ctx: reply.ContextID}
}

// itSkill sends {"skill","arguments"} as a data part.
func itSkill(t *testing.T, client *a2aclient.Client, skill string, args map[string]any) itReply {
	t.Helper()
	return itSend(t, client, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": args}))
}

// data returns the skill's answer under its envelope key (productsWithDelivery,
// checkoutPreparation), failing the test on a problem.
func (r itReply) data(t *testing.T, key string) map[string]any {
	t.Helper()
	d, _ := r.env["data"].(map[string]any)
	out, _ := d[key].(map[string]any)
	if r.env["problem"] != nil || out == nil {
		t.Fatalf("want data.%s, got %s", key, r.raw)
	}
	return out
}

// problem returns the in-band problem, failing the test on an answer.
func (r itReply) problem(t *testing.T) map[string]any {
	t.Helper()
	p, _ := r.env["problem"].(map[string]any)
	if p == nil || r.env["data"] != nil {
		t.Fatalf("want a problem, got %s", r.raw)
	}
	return p
}

func itCodes(msgs any) []string {
	var out []string
	for _, m := range msgs.([]any) {
		out = append(out, m.(map[string]any)["code"].(string))
	}
	return out
}

// assertCard checks the served card against the documented one: no security
// schemes, no streaming, the advertised A2A_AGENT_URL, and the two skills with
// their authority tags (docs/docs/a2a/agent.md "Skills"; ADR 0009 decision 1).
func assertCard(t *testing.T, card *a2a.AgentCard) {
	t.Helper()
	if card.Name != "storefront-bff" || card.Version != "it-1" || card.Capabilities.Streaming || len(card.SecuritySchemes) != 0 || len(card.SecurityRequirements) != 0 {
		t.Fatalf("card = %+v", card)
	}
	if len(card.SupportedInterfaces) != 1 || card.SupportedInterfaces[0].URL != itAgentURL {
		t.Fatalf("the card does not advertise A2A_AGENT_URL: %+v", card.SupportedInterfaces)
	}
	tags := map[string][]string{}
	for _, sk := range card.Skills {
		tags[sk.ID] = sk.Tags
	}
	if len(tags) != 2 || !slices.Contains(tags["find_products_with_delivery"], "authority:L1") || !slices.Contains(tags["prepare_checkout"], "authority:L3") {
		t.Fatalf("skills = %v", tags)
	}
}

// Boot, probes, the card served at the well-known path, both JSON-RPC mount
// points and the clean shutdown (docs/docs/a2a/agent.md; ADR 0009 decision 1).
func TestIntegrationBootServesProbesCardAndBothEndpointsAndStopsCleanly(t *testing.T) {
	t.Parallel()
	f := itReadFakes(t)
	s := itStart(t, f, nil)
	for _, p := range []string{"/healthz", "/readyz"} {
		if code, body := itGet(t, "http://"+s.addr+p); code != 200 || body != `{"status":"ok"}` {
			t.Fatalf("%s = %d %s", p, code, body)
		}
	}
	for _, endpoint := range []string{"/", "/a2a"} {
		card, client := itDiscover(t, s, endpoint)
		assertCard(t, card)
		reply := itSkill(t, client, "find_products_with_delivery", map[string]any{"query": "kettle", "postalCode": "78701"})
		if reply.data(t, "productsWithDelivery")["destinationPostalPrefix"] != "787" || reply.ctx != "ctx-it-1" || reply.text == "" {
			t.Fatalf("%s: reply = %s ctx %q text %q", endpoint, reply.raw, reply.ctx, reply.text)
		}
	}
	if err := itStop(t, s); err != nil {
		t.Fatalf("clean shutdown: %v", err)
	}
}

// The agent card MUST advertise a URL clients can dial (ADR 0009: card at
// /.well-known/agent-card.json). The composition root's wiring (run(), line
// for line) is served on a listener bound BEFORE the card is built, so the
// client discovers the card and dials the advertised URL with no rewriting.
func TestIntegrationDiscoveredCardAdvertisesADialableURL(t *testing.T) {
	t.Parallel()
	f := itReadFakes(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	agentURL := "http://" + ln.Addr().String() + "/"
	getenv := f.env(map[string]string{"A2A_AGENT_URL": agentURL})
	cfg, err := config.LoadA2A(getenv)
	if err != nil {
		t.Fatal(err)
	}
	up, err := rest.New(cfg.Upstreams)
	if err != nil {
		t.Fatal(err)
	}
	gw := usecases.NewGateway(up, cfg.Budgets)
	srv := httptest.NewUnstartedServer(newAgent(inbounda2a.Deps{Shop: gw, WebURL: cfg.WebURL}, cfg.AgentURL, "it-1", quietLog(), "storefront-bff-a2a"))
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)

	card, err := agentcard.NewResolver(nil).Resolve(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	client, err := a2aclient.NewFromCard(context.Background(), card)
	if err != nil {
		t.Fatal(err)
	}
	if card.SupportedInterfaces[0].URL != srv.URL+"/" {
		t.Fatalf("advertised %s, served at %s", card.SupportedInterfaces[0].URL, srv.URL)
	}
	if got := itSkill(t, client, "find_products_with_delivery", map[string]any{"query": "kettle", "postalCode": "78701", "limit": 1}); got.data(t, "productsWithDelivery")["products"] == nil {
		t.Fatalf("reply = %s", got.raw)
	}
}

// The process refuses to boot without A2A_AGENT_URL (or STOREFRONT_WEB_URL) and
// dials nothing (docs/docs/a2a/agent.md "Needs"; ADR 0009 decision 3).
func TestIntegrationRefusesToBootWithoutItsRequiredURLs(t *testing.T) {
	t.Parallel()
	f := itReadFakes(t)
	getenv := f.env(nil)
	for _, name := range []string{"A2A_AGENT_URL", "STOREFRONT_WEB_URL"} {
		err := run(context.Background(), func(k string) string {
			if k == name {
				return ""
			}
			return getenv(k)
		}, quietLog(), nil)
		if err == nil || !strings.Contains(err.Error(), name+" is required") {
			t.Errorf("without %s: err = %v", name, err)
		}
	}
	if reqs := f.requests(""); len(reqs) != 0 {
		t.Fatalf("a refused boot dialled the upstreams: %v", reqs)
	}
}
