package bdd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"github.com/cucumber/godog"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	inboundmcp "github.com/IQVO/storefront-bff/internal/adapters/inbound/mcp"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// agentState is the MCP side of a scenario: the web storefront the hand-off
// points into, the connected client session over the REAL MCP server wired to
// the REAL gateway (the same one the REST edge uses) and the last tool result.
type agentState struct {
	webURL  string
	session *sdk.ClientSession
	res     *sdk.CallToolResult
	out     map[string]any
}

func registerAgent(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the web storefront is at "([^"]+)"$`, func(u string) { w.agent.webURL = u })
	sc.Step(`^the shopping-cart service keeps carts and their idempotency keys$`, func() { w.up.cart = newCartSim() })
	sc.Step(`^the agent calls "([a-z_]+)" with (\{.*\})$`, w.agentCalls)
	registerAgentOutcome(sc, w)
	registerAgentHandOff(sc, w)
	registerAgentUpstream(sc, w)
	registerAgentLeaks(sc, w)
}

func registerAgentOutcome(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the tool succeeds$`, func() error {
		return expect(w.agent.res != nil && !w.agent.res.IsError, "tool error: %s", w.agent.text())
	})
	sc.Step(`^the tool fails with "([^"]+)"$`, func(slug string) error {
		return expect(w.agent.res != nil && w.agent.res.IsError && strings.HasPrefix(w.agent.text(), slug+": "), "result error=%v text=%q", w.agent.res != nil && w.agent.res.IsError, w.agent.text())
	})
	sc.Step(`^the result has "([^"]+)" equal to "([^"]*)"$`, func(path, want string) error {
		got, ok := w.agent.at(path)
		return expect(ok && fmt.Sprint(got) == want, "result %s = %v (found %v), want %q; result %v", path, got, ok, want, w.agent.out)
	})
	sc.Step(`^the result has no "([^"]+)"$`, func(path string) error {
		_, ok := w.agent.at(path)
		return expect(!ok, "result unexpectedly has %s", path)
	})
}

func registerAgentHandOff(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the continue URL opens the checkout page of cart "([^"]+)" on the web storefront$`, w.continueURLIs)
	sc.Step(`^the continue URL opens the cart page of cart "([^"]+)" on the web storefront$`, func(cart string) error {
		return w.continueURLOpens("/cart", cart)
	})
	sc.Step(`^the server offers no tool named "([a-z_]+)"$`, w.noToolNamed)
}

func registerAgentUpstream(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^no upstream call reached the (checkout|customer-ordering|shopping-cart) service$`, func(svc string) error {
		for _, c := range w.up.calls {
			if string(c.Service) == svc {
				return fmt.Errorf("an agent call reached %s: %s %s", svc, c.Method, c.Path)
			}
		}
		return nil
	})
	sc.Step(`^every upstream write carried a minted Idempotency-Key$`, func() error {
		writes := 0
		for _, c := range w.up.calls {
			if c.Method == "GET" || c.Path == "/delivery-estimates" {
				continue
			}
			writes++
			if !strings.HasPrefix(c.IdempotencyKey, "sf-") || len(c.IdempotencyKey) != 43 {
				return fmt.Errorf("%s %s carried the key %q", c.Method, c.Path, c.IdempotencyKey)
			}
		}
		return expect(writes > 0, "the scenario made no upstream write")
	})
}

func registerAgentLeaks(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^no result ever carried a shopper or an address field$`, func() error {
		// The scripted upstream puts a shopper id and a ship-to address in what
		// it answers; none of it may come back, under any key or as any value.
		if bad := forbiddenKeys(w.agent.out); len(bad) > 0 {
			return fmt.Errorf("the result carries the keys %v: %s", bad, w.agent.raw())
		}
		for _, leak := range []string{"shopper-hidden", "shopper-9", "1 Main St", "shipTo"} {
			if strings.Contains(w.agent.raw(), leak) {
				return fmt.Errorf("the result carries %q: %s", leak, w.agent.raw())
			}
		}
		return nil
	})
}

// forbiddenKeys lists the keys of a result that name a shopper, an address or
// a card.
func forbiddenKeys(v any) []string {
	var out []string
	switch t := v.(type) {
	case map[string]any:
		for k, sub := range t {
			if lower := strings.ToLower(k); strings.Contains(lower, "shopper") || strings.Contains(lower, "address") || strings.Contains(lower, "shipto") || strings.Contains(lower, "card") && !strings.Contains(lower, "cartid") {
				out = append(out, k)
			}
			out = append(out, forbiddenKeys(sub)...)
		}
	case []any:
		for _, sub := range t {
			out = append(out, forbiddenKeys(sub)...)
		}
	}
	return out
}

// connect builds the client session on first use, so the Given steps that
// configure the world (the web URL, the scripted upstream) run before it.
func (a *agentState) connect(w *world) error {
	if a.session != nil {
		return nil
	}
	gw := usecases.NewGateway(w.up, composition.DefaultBudgets())
	deps := inboundmcp.Deps{Shop: gw, WebURL: a.webURL}
	ct, st := sdk.NewInMemoryTransports()
	if _, err := inboundmcp.NewServer(deps).Connect(context.Background(), st, nil); err != nil {
		return err
	}
	// the MCP adapter is silent by design; keep the default logger quiet
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	session, err := sdk.NewClient(&sdk.Implementation{Name: "bdd-agent", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		return err
	}
	a.session = session
	return nil
}

func (w *world) agentCalls(tool, args string) error {
	if err := w.agent.connect(w); err != nil {
		return err
	}
	var in map[string]any
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return fmt.Errorf("scenario arguments are not JSON: %w", err)
	}
	res, err := w.agent.session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: in})
	if err != nil {
		return fmt.Errorf("protocol error calling %s: %w", tool, err)
	}
	w.agent.res = res
	w.agent.out, _ = res.StructuredContent.(map[string]any)
	return nil
}

func (a *agentState) text() string {
	var b strings.Builder
	if a.res != nil {
		for _, c := range a.res.Content {
			if tc, ok := c.(*sdk.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
	}
	return b.String()
}

func (a *agentState) raw() string {
	b, _ := json.Marshal(a.out)
	return string(b) + a.text()
}

// at reads a dotted path ("cart.lines.0.quantity") of the structured result.
func (a *agentState) at(path string) (any, bool) {
	var cur any = a.out
	for _, part := range strings.Split(path, ".") {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[part]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

func (w *world) continueURLIs(cart string) error { return w.continueURLOpens("/checkout", cart) }

func (w *world) continueURLOpens(page, cart string) error {
	raw, ok := w.agent.at("continueUrl")
	if !ok {
		return fmt.Errorf("the result has no continueUrl: %v", w.agent.out)
	}
	u, err := url.Parse(fmt.Sprint(raw))
	if err != nil {
		return err
	}
	base, _ := url.Parse(w.agent.webURL)
	same := u.Scheme == base.Scheme && u.Host == base.Host && u.Path == strings.TrimRight(base.Path, "/")+page &&
		u.Query().Get("cartId") == cart && len(u.Query()) == 1 && u.Fragment == "" && u.User == nil
	return expect(same, "continueUrl = %q, want %s%s?cartId=%s on %s", raw, base.Path, page, cart, w.agent.webURL)
}

func (w *world) noToolNamed(name string) error {
	if err := w.agent.connect(w); err != nil {
		return err
	}
	tools, err := w.agent.session.ListTools(context.Background(), nil)
	if err != nil {
		return err
	}
	for _, t := range tools.Tools {
		if t.Name == name {
			return fmt.Errorf("the server offers %s", name)
		}
	}
	return expect(len(tools.Tools) == 9, "the server offers %d tools, want the 9 of ADR 0008 and 0009", len(tools.Tools))
}
