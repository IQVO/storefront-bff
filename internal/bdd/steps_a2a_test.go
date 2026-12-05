package bdd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/cucumber/godog"

	inbounda2a "github.com/IQVO/storefront-bff/internal/adapters/inbound/a2a"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// a2aState is the A2A side of a scenario: the real A2A adapter over the real gateway,
// behind an HTTP test server and driven by the SDK's own client, and the last answer.
type a2aState struct {
	srv     *httptest.Server
	client  *a2aclient.Client
	problem map[string]any
	// out is the payload of the last successful answer: the one member of the envelope's
	// data (productsWithDelivery or checkoutPreparation), so the paths read "products.0..."
	// and "status", and the steps shared with the MCP scenarios (the result has ..., the
	// continue URL ...) work on it.
	raw string
}

func registerA2A(sc *godog.ScenarioContext, w *world) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.a2a.srv != nil {
			w.a2a.srv.Close()
		}
		return ctx, nil
	})
	sc.Step(`^the A2A agent asks for the skill "([a-z_]+)" with (\{.*\})$`, w.a2aAsks)
	sc.Step(`^the skill answers data$`, func() error {
		return expect(w.a2a.problem == nil && w.agent.out != nil, "no data: problem %v answer %s", w.a2a.problem, w.a2a.raw)
	})
	sc.Step(`^the skill answers the problem "([^"]+)" with status (\d+)$`, func(slug string, status int) error {
		p := w.a2a.problem
		return expect(p != nil && p["type"] == "/problems/"+slug && fmt.Sprint(p["status"]) == fmt.Sprint(status), "problem = %v, want %s %d; answer %s", p, slug, status, w.a2a.raw)
	})
	sc.Step(`^the answer has "([^"]+)" equal to "([^"]*)"$`, func(path, want string) error {
		got, ok := w.agent.at(path)
		return expect(ok && fmt.Sprint(got) == want, "answer %s = %v (found %v), want %q; answer %s", path, got, ok, want, w.a2a.raw)
	})
	sc.Step(`^the A2A continue URL opens the checkout page of cart "([^"]+)" on the web storefront$`, w.continueURLIs)
	sc.Step(`^the A2A continue URL opens the cart page of cart "([^"]+)" on the web storefront$`, func(cart string) error {
		return w.continueURLOpens("/cart", cart)
	})
	sc.Step(`^no A2A answer ever carried a shopper or an address field$`, func() error {
		if bad := forbiddenKeys(w.agent.out); len(bad) > 0 {
			return fmt.Errorf("the answer carries the keys %v: %s", bad, w.a2a.raw)
		}
		for _, leak := range []string{"shopper-9", "shopperId", "1 Main St", "shipTo"} {
			if strings.Contains(w.a2a.raw, leak) {
				return fmt.Errorf("the answer carries %q: %s", leak, w.a2a.raw)
			}
		}
		return nil
	})
	sc.Step(`^no upstream write was made$`, func() error {
		for _, c := range w.up.calls {
			if c.Method != "GET" && c.Path != "/delivery-estimates" {
				return fmt.Errorf("the agent made the write %s %s", c.Method, c.Path)
			}
		}
		return nil
	})
	sc.Step(`^no upstream call was made$`, func() error {
		return expect(len(w.up.calls) == 0, "upstream calls = %d", len(w.up.calls))
	})
	sc.Step(`^the delivery quote requests of cart "([^"]+)" carried (\d+) different keys$`, w.quoteKeys)
	sc.Step(`^the A2A agent card offers exactly the skills "([a-z_]+)" and "([a-z_]+)"$`, w.cardOffers)
}

// connectA2A builds the server on first use, so the Given steps that configure the world
// (the web URL, the scripted upstream) run before it.
func (a *a2aState) connect(w *world) error {
	if a.client != nil {
		return nil
	}
	gw := usecases.NewGateway(w.up, composition.DefaultBudgets())
	a.srv = httptest.NewServer(inbounda2a.Handler(inbounda2a.NewExecutor(inbounda2a.Deps{Shop: gw, WebURL: w.agent.webURL})))
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: a.srv.URL + "/", Version: "bdd"})
	client, err := a2aclient.NewFromCard(context.Background(), card)
	if err != nil {
		return err
	}
	a.client = client
	return nil
}

func (w *world) a2aAsks(skill, args string) error {
	if err := w.a2a.connect(w); err != nil {
		return err
	}
	var in map[string]any
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return fmt.Errorf("scenario arguments are not JSON: %w", err)
	}
	resp, err := w.a2a.client.SendMessage(context.Background(), &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": in})),
	})
	if err != nil {
		return fmt.Errorf("protocol error asking %s: %w", skill, err)
	}
	msg, ok := resp.(*a2a.Message)
	if !ok || len(msg.Parts) == 0 {
		return fmt.Errorf("reply = %T, want a message", resp)
	}
	data, ok := msg.Parts[0].Content.(a2a.Data)
	if !ok {
		return fmt.Errorf("first reply part is %T, want data", msg.Parts[0].Content)
	}
	rawJSON, _ := json.Marshal(data.Value)
	w.a2a.raw = string(rawJSON)
	var env struct {
		Data    map[string]any `json:"data"`
		Problem map[string]any `json:"problem"`
	}
	if err := json.Unmarshal(rawJSON, &env); err != nil {
		return err
	}
	w.a2a.problem, w.agent.out = env.Problem, nil
	for _, payload := range env.Data {
		w.agent.out, _ = payload.(map[string]any)
	}
	return nil
}

func (w *world) quoteKeys(cart string, want int) error {
	keys := map[string]bool{}
	for _, c := range w.up.calls {
		if c.Method == "POST" && c.Path == "/carts/"+cart+"/delivery-quotes" {
			keys[c.IdempotencyKey] = true
		}
	}
	return expect(len(keys) == want && !keys[""], "quote request keys = %v, want %d distinct non-empty", slices.Collect(mapKeys(keys)), want)
}

func mapKeys(m map[string]bool) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func (w *world) cardOffers(first, second string) error {
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: "http://agent.invalid/", Version: "bdd"})
	var got []string
	for _, s := range card.Skills {
		got = append(got, s.ID)
	}
	slices.Sort(got)
	want := []string{first, second}
	slices.Sort(want)
	return expect(slices.Equal(got, want), "card skills = %v, want %v", got, want)
}
