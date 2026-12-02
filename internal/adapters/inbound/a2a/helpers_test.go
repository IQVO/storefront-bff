package a2a_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	inbounda2a "github.com/IQVO/storefront-bff/internal/adapters/inbound/a2a"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
)

const webURL = "https://shop.example"

// fakeShop is a scripted Shop: it records the arguments each use case got and
// answers with the configured view or error.
type fakeShop struct {
	find    usecases.FindParams
	actor   usecases.Actor
	cartID  string
	webBase string
	calls   []string

	err error

	findOut    views.ProductsWithDelivery
	prepareOut views.CheckoutPreparation
}

func (f *fakeShop) FindProductsWithDelivery(_ context.Context, p usecases.FindParams) (views.ProductsWithDelivery, error) {
	f.calls, f.find = append(f.calls, "FindProductsWithDelivery"), p
	return f.findOut, f.err
}

func (f *fakeShop) PrepareCheckout(_ context.Context, a usecases.Actor, id, base string) (views.CheckoutPreparation, error) {
	f.calls, f.actor, f.cartID, f.webBase = append(f.calls, "PrepareCheckout"), a, id, base
	return f.prepareOut, f.err
}

func sampleProducts() views.ProductsWithDelivery {
	price := &views.Money{AmountMinor: 1999, Currency: "USD"}
	return views.ProductsWithDelivery{
		DestinationPostalPrefix: "787", Messages: []views.Message{},
		Products: []views.ProductWithDelivery{
			{CatalogItemID: "p1", Title: "Kettle", CategoryID: "cat-1", EffectivePrice: price, InStock: true, Purchasable: true, Messages: []views.Message{},
				Delivery: &views.DeliveryEstimate{DestinationPostalPrefix: "787", Options: []views.EstimateOption{{Tier: "NEXT_DAY", WindowStart: "2026-12-03T14:00:00Z", WindowEnd: "2026-12-04T02:00:00Z"}}, Constraints: []views.EstimateConstraint{}}},
			{CatalogItemID: "p2", Title: "Mug", InStock: false, Purchasable: true, Messages: []views.Message{{Type: "warning", Code: "delivery-estimate-unavailable", Text: "t"}}},
		},
	}
}

func readyPreparation() views.CheckoutPreparation {
	return views.CheckoutPreparation{
		CartID: "cart-1", Status: "requires_escalation", ContinueURL: webURL + "/checkout?cartId=cart-1",
		Messages: []views.Message{{Type: "info", Code: "shopper-confirms-on-web", Text: "The cart is ready."}},
		Cart:     views.Cart{CartID: "cart-1", State: "OPEN"},
	}
}

// wireEnvelope is a TEST-LOCAL copy of the answer contract. If the adapter's
// envelope drifts, this suite fails instead of silently following it.
type wireEnvelope struct {
	Skill string `json:"skill"`
	Data  *struct {
		Products *struct {
			DestinationPostalPrefix string `json:"destinationPostalPrefix"`
			Products                []struct {
				CatalogItemID string `json:"catalogItemId"`
				Title         string `json:"title"`
				InStock       bool   `json:"inStock"`
				Delivery      *struct {
					Options []struct {
						Tier string `json:"tier"`
					} `json:"options"`
				} `json:"delivery"`
				Messages []struct {
					Code string `json:"code"`
				} `json:"messages"`
			} `json:"products"`
			Messages []any `json:"messages"`
		} `json:"productsWithDelivery"`
		Checkout *struct {
			CartID      string `json:"cartId"`
			Status      string `json:"status"`
			ContinueURL string `json:"continueUrl"`
			Messages    []struct {
				Code string `json:"code"`
			} `json:"messages"`
		} `json:"checkoutPreparation"`
	} `json:"data"`
	Problem *wireProblem `json:"problem"`
}

type wireProblem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Status int    `json:"status"`
}

type wire struct {
	client *a2aclient.Client
	// seen collects every text an agent could read (the data part and the text
	// part of each reply), for the leak checks.
	seen []string
}

func newWire(t *testing.T, shop inbounda2a.Shop) *wire {
	t.Helper()
	srv := httptest.NewServer(inbounda2a.Handler(inbounda2a.NewExecutor(inbounda2a.Deps{Shop: shop, WebURL: webURL})))
	t.Cleanup(srv.Close)
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: srv.URL + "/", Version: "test"})
	client, err := a2aclient.NewFromCard(context.Background(), card)
	if err != nil {
		t.Fatalf("NewFromCard: %v", err)
	}
	return &wire{client: client}
}

// call sends one message part and returns the decoded envelope and the one-line
// text summary of the agent's reply.
func (w *wire) call(t *testing.T, part *a2a.Part) (wireEnvelope, string) {
	t.Helper()
	resp, err := w.client.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, part)})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	msg, ok := resp.(*a2a.Message)
	if !ok || len(msg.Parts) < 2 {
		t.Fatalf("reply = %T, want a message with a data and a text part", resp)
	}
	data, ok := msg.Parts[0].Content.(a2a.Data)
	if !ok {
		t.Fatalf("first reply part is %T, want data", msg.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	var env wireEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("reply is not the skill envelope: %v (%s)", err, raw)
	}
	text, _ := msg.Parts[1].Content.(a2a.Text)
	w.seen = append(w.seen, string(text), string(raw))
	return env, string(text)
}

func (w *wire) skill(t *testing.T, skill string, args map[string]any) (wireEnvelope, string) {
	t.Helper()
	return w.call(t, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": args}))
}

func wantProblem(t *testing.T, env wireEnvelope, status int, slug string) {
	t.Helper()
	if env.Problem == nil {
		t.Fatalf("expected a %d %s problem, got data: %+v", status, slug, env.Data)
	}
	if env.Problem.Status != status || env.Problem.Type != "/problems/"+slug {
		t.Fatalf("problem = %+v, want %d %s", env.Problem, status, slug)
	}
	if env.Data != nil {
		t.Fatalf("a problem answer must carry no data: %+v", env.Data)
	}
}

const (
	skillFind    = "find_products_with_delivery"
	skillPrepare = "prepare_checkout"
)
