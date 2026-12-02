package a2a_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

func TestFindProductsPassesTheArgumentsAndAnswersTheProducts(t *testing.T) {
	shop := &fakeShop{findOut: sampleProducts()}
	w := newWire(t, shop)
	env, text := w.skill(t, skillFind, map[string]any{"query": "kettle", "postalCode": "78701", "limit": 3})
	if env.Skill != skillFind || env.Problem != nil || env.Data == nil || env.Data.Products == nil {
		t.Fatalf("envelope = %+v", env)
	}
	if want := (usecases.FindParams{Query: "kettle", PostalCode: "78701", Limit: 3}); shop.find != want {
		t.Fatalf("params = %+v, want %+v", shop.find, want)
	}
	assertSampleProducts(t, env)
	if !strings.Contains(text, "2 products") || !strings.Contains(text, "787") || !strings.Contains(text, "1 with a delivery estimate") {
		t.Fatalf("summary = %q", text)
	}
}

func assertSampleProducts(t *testing.T, env wireEnvelope) {
	t.Helper()
	p := env.Data.Products
	if p.DestinationPostalPrefix != "787" || len(p.Products) != 2 || p.Products[0].CatalogItemID != "p1" {
		t.Fatalf("products = %+v", p)
	}
	first, second := p.Products[0], p.Products[1]
	if first.Delivery == nil || first.Delivery.Options[0].Tier != "NEXT_DAY" {
		t.Fatalf("first product = %+v", first)
	}
	if second.Delivery != nil || second.Messages[0].Code != "delivery-estimate-unavailable" {
		t.Fatalf("second product = %+v", second)
	}
}

func TestFindProductsAcceptsATextPartHoldingTheSkillJSON(t *testing.T) {
	shop := &fakeShop{findOut: sampleProducts()}
	env, _ := newWire(t, shop).call(t, a2a.NewTextPart(`{"skill":"find_products_with_delivery","arguments":{"query":"kettle","postalCode":"787"}}`))
	if env.Problem != nil || shop.find.Query != "kettle" {
		t.Fatalf("envelope = %+v params = %+v", env, shop.find)
	}
}

func TestFindProductsRequiresQueryAndPostalCode(t *testing.T) {
	shop := &fakeShop{}
	w := newWire(t, shop)
	for name, args := range map[string]map[string]any{
		"no arguments":   {},
		"no query":       {"postalCode": "787"},
		"blank query":    {"query": "  ", "postalCode": "787"},
		"no postal code": {"query": "kettle"},
		"blank postal":   {"query": "kettle", "postalCode": " "},
	} {
		env, _ := w.skill(t, skillFind, args)
		wantProblem(t, env, 400, "invalid-argument")
		if len(shop.calls) != 0 {
			t.Fatalf("%s: a use case ran for an invalid call: %v", name, shop.calls)
		}
	}
}

// A use case that refuses what the adapter let through answers the REST classification.
func TestFindProductsAnswersTheUseCaseErrorsInBand(t *testing.T) {
	cases := []struct {
		err    error
		status int
		slug   string
	}{
		{composition.Invalid("postalCode is required and needs at least three letters or digits"), 422, "validation-failed"},
		{&usecases.RefusalError{Status: 404, Slug: "not-found", Title: "No such thing", Detail: "d"}, 404, "not-found"},
		{composition.UpstreamError(composition.ErrUpstreamTimeout, composition.ProductDiscovery), 504, "gateway-timeout"},
		{composition.UpstreamError(composition.ErrUpstreamUnavailable, composition.ProductDiscovery), 503, "upstream-unavailable"},
		{composition.UpstreamError(composition.ErrRouteNotAllowed, composition.ProductDiscovery), 500, "route-not-allowed"},
		{context.Canceled, 499, "client-closed-request"},
		{errors.New("dial tcp 10.0.0.3:5432: password authentication failed for user admin"), 500, "internal-error"},
	}
	for _, c := range cases {
		w := newWire(t, &fakeShop{err: c.err})
		env, text := w.skill(t, skillFind, map[string]any{"query": "k", "postalCode": "787"})
		wantProblem(t, env, c.status, c.slug)
		if strings.Contains(text, "password") || strings.Contains(strings.Join(w.seen, " "), "10.0.0.3") {
			t.Errorf("%v: infrastructure detail reached the agent: %q", c.err, text)
		}
	}
}

func TestValidationDetailSurvivesAndNothingElseDoes(t *testing.T) {
	w := newWire(t, &fakeShop{err: composition.Invalid("limit must be between 1 and 10")})
	env, _ := w.skill(t, skillFind, map[string]any{"query": "k", "postalCode": "787", "limit": 99})
	if env.Problem == nil || env.Problem.Detail != "limit must be between 1 and 10" || env.Problem.Title != "Validation failed" {
		t.Fatalf("problem = %+v", env.Problem)
	}
}

func TestPrepareCheckoutRunsTheMCPUseCaseAndHandsOffTheContinueURL(t *testing.T) {
	shop := &fakeShop{prepareOut: readyPreparation()}
	env, text := newWire(t, shop).skill(t, skillPrepare, map[string]any{"cartId": "cart-1", "idempotencyKey": "k-prep-1"})
	if env.Skill != skillPrepare || env.Problem != nil || env.Data == nil || env.Data.Checkout == nil {
		t.Fatalf("envelope = %+v", env)
	}
	c := env.Data.Checkout
	if c.CartID != "cart-1" || c.Status != composition.StatusRequiresEscalation || c.ContinueURL != "https://shop.example/checkout?cartId=cart-1" || c.Messages[0].Code != "shopper-confirms-on-web" {
		t.Fatalf("checkout = %+v", c)
	}
	if shop.cartID != "cart-1" || shop.webBase != webURL || !reflect.DeepEqual(shop.calls, []string{"PrepareCheckout"}) {
		t.Fatalf("cart %q web %q calls %v", shop.cartID, shop.webBase, shop.calls)
	}
	if !strings.Contains(text, "requires_escalation") || !strings.Contains(text, "https://shop.example/checkout?cartId=cart-1") {
		t.Fatalf("summary = %q", text)
	}
}

// The A2A key lives in its own namespace: the same key on the MCP surface is another request.
func TestPrepareCheckoutNamespacesTheIdempotencyKey(t *testing.T) {
	shop := &fakeShop{prepareOut: readyPreparation()}
	w := newWire(t, shop)
	w.skill(t, skillPrepare, map[string]any{"cartId": "cart-1", "idempotencyKey": "k-prep-1"})
	if shop.actor.IdempotencyKey != "a2a.k-prep-1" {
		t.Fatalf("key = %q, want a2a.k-prep-1", shop.actor.IdempotencyKey)
	}
	if !composition.ValidClientKey(shop.actor.IdempotencyKey) {
		t.Fatalf("namespaced key %q is not a valid client key", shop.actor.IdempotencyKey)
	}
	// The longest key the skill accepts still fits the shared bound once namespaced.
	longest := strings.Repeat("k", composition.MaxClientKeyLen-len("a2a."))
	env, _ := w.skill(t, skillPrepare, map[string]any{"cartId": "cart-1", "idempotencyKey": longest})
	if env.Problem != nil || len(shop.actor.IdempotencyKey) != composition.MaxClientKeyLen {
		t.Fatalf("longest key: envelope %+v key length %d", env, len(shop.actor.IdempotencyKey))
	}
}

func TestPrepareCheckoutGuardsTheIdempotencyKeyBeforeAnyUseCase(t *testing.T) {
	shop := &fakeShop{prepareOut: readyPreparation()}
	w := newWire(t, shop)
	tooLong := strings.Repeat("k", composition.MaxClientKeyLen-len("a2a.")+1)
	for name, args := range map[string]map[string]any{
		"no key":         {"cartId": "cart-1"},
		"empty key":      {"cartId": "cart-1", "idempotencyKey": ""},
		"key with space": {"cartId": "cart-1", "idempotencyKey": "a b"},
		"key with a ctl": {"cartId": "cart-1", "idempotencyKey": "a\nb"},
		"key not ascii":  {"cartId": "cart-1", "idempotencyKey": "chaveé"},
		"key too long":   {"cartId": "cart-1", "idempotencyKey": tooLong},
		"no cart":        {"idempotencyKey": "k"},
		"blank cart":     {"cartId": " ", "idempotencyKey": "k"},
		"wrong key type": {"cartId": "cart-1", "idempotencyKey": 7},
		"no arguments":   {},
	} {
		env, _ := w.skill(t, skillPrepare, args)
		wantProblem(t, env, 400, "invalid-argument")
		if key, has := args["idempotencyKey"]; (!has || key == "") && args["cartId"] == "cart-1" && !strings.Contains(env.Problem.Detail, "idempotencyKey is required") {
			t.Fatalf("%s: detail = %q, want it to say the key is required", name, env.Problem.Detail)
		}
		if len(shop.calls) != 0 {
			t.Fatalf("%s: a use case ran: %v", name, shop.calls)
		}
	}
}

func TestPrepareCheckoutAnswersTheUseCaseErrorsInBand(t *testing.T) {
	cases := []struct {
		err    error
		status int
		slug   string
	}{
		{composition.Invalid("cart id is malformed"), 422, "validation-failed"},
		{&usecases.RefusalError{Status: 409, Slug: "idempotency-key-reused", Title: "reused"}, 409, "idempotency-key-reused"},
		{&usecases.RefusalError{Status: 404, Slug: "not-found"}, 404, "not-found"},
		{composition.UpstreamError(composition.ErrUpstreamTimeout, composition.ShoppingCart), 504, "gateway-timeout"},
	}
	for _, c := range cases {
		env, _ := newWire(t, &fakeShop{err: c.err}).skill(t, skillPrepare, map[string]any{"cartId": "cart-1", "idempotencyKey": "k"})
		wantProblem(t, env, c.status, c.slug)
	}
}

func TestAnIncompleteCartIsHandedOverWithWhatIsMissing(t *testing.T) {
	shop := &fakeShop{prepareOut: readyPreparation()}
	shop.prepareOut.Status = composition.StatusIncomplete
	shop.prepareOut.ContinueURL = webURL + "/cart?cartId=cart-1"
	shop.prepareOut.Messages = []views.Message{{Type: "error", Code: "destination-required", Text: "t"}}
	env, _ := newWire(t, shop).skill(t, skillPrepare, map[string]any{"cartId": "cart-1", "idempotencyKey": "k"})
	c := env.Data.Checkout
	if c.Status != "incomplete" || c.ContinueURL != "https://shop.example/cart?cartId=cart-1" || c.Messages[0].Code != "destination-required" {
		t.Fatalf("checkout = %+v", c)
	}
}

func TestANotOpenCartHasNoContinueURL(t *testing.T) {
	shop := &fakeShop{prepareOut: readyPreparation()}
	shop.prepareOut.Status, shop.prepareOut.ContinueURL = composition.StatusNotOpen, ""
	env, text := newWire(t, shop).skill(t, skillPrepare, map[string]any{"cartId": "cart-1", "idempotencyKey": "k"})
	if env.Data.Checkout.ContinueURL != "" || strings.Contains(text, "continues") {
		t.Fatalf("checkout = %+v text %q", env.Data.Checkout, text)
	}
}

func TestEmptyListsAreEmptyNotNull(t *testing.T) {
	shop := &fakeShop{}
	w := newWire(t, shop)
	env, _ := w.skill(t, skillFind, map[string]any{"query": "zzz", "postalCode": "787"})
	if env.Data.Products.Products == nil || env.Data.Products.Messages == nil {
		t.Fatalf("lists must be [] not null: %+v", env.Data.Products)
	}
	env, _ = w.skill(t, skillPrepare, map[string]any{"cartId": "c", "idempotencyKey": "k"})
	if env.Data.Checkout.Messages == nil {
		t.Fatal("checkout messages must be [] not null")
	}
}
