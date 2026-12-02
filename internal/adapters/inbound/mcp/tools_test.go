package mcp_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

func sampleCart() views.Cart {
	return views.Cart{
		CartID: "cart-1", State: "OPEN", Lines: []views.Line{{CatalogItemID: "p1", Quantity: 2}}, DestinationPostalPrefix: "787",
		Selections: []views.Selection{}, DeliveryGroups: []views.QuoteGroup{}, Version: 4,
	}
}

func TestSearchCatalogPassesTheFiltersAndReturnsTheView(t *testing.T) {
	shop := &fakeShop{searchOut: views.SearchResult{Items: []views.ProductHit{{CatalogItemID: "p1", Title: "Kettle", InStock: true, Purchasable: true,
		EffectivePrice: &views.Money{AmountMinor: 1999, Currency: "USD"}}}, NextCursor: "c-2"}}
	got := ok(t, connect(t, shop), "search_catalog", map[string]any{
		"query": "kettle", "categoryId": "cat-1", "inStock": true, "priceMin": 100, "priceMax": 5000, "sort": "price", "limit": 10, "cursor": "c-1",
	})
	inStock, pmin, pmax := true, int64(100), int64(5000)
	want := usecases.SearchParams{Query: "kettle", CategoryID: "cat-1", InStock: &inStock, PriceMin: &pmin, PriceMax: &pmax, Sort: "price", Limit: 10, Cursor: "c-1"}
	if !reflect.DeepEqual(shop.search, want) {
		t.Fatalf("params = %+v, want %+v", shop.search, want)
	}
	items, _ := got["items"].([]any)
	if len(items) != 1 || got["nextCursor"] != "c-2" || items[0].(map[string]any)["catalogItemId"] != "p1" {
		t.Fatalf("result = %v", got)
	}
}

func TestSearchCatalogWithNoArgumentsIsValid(t *testing.T) {
	shop := &fakeShop{searchOut: views.SearchResult{Items: []views.ProductHit{}}}
	ok(t, connect(t, shop), "search_catalog", map[string]any{})
	if !reflect.DeepEqual(shop.search, usecases.SearchParams{}) {
		t.Fatalf("params = %+v", shop.search)
	}
}

func TestGetProductPassesThePostalCode(t *testing.T) {
	shop := &fakeShop{productOut: views.ProductDetail{Product: views.Product{CatalogItemID: "p1", Title: "Kettle", Bullets: []string{}, CategoryPath: []string{}}, Messages: []views.Message{}}}
	got := ok(t, connect(t, shop), "get_product", map[string]any{"productId": "p1", "postalCode": "78701"})
	if shop.productID != "p1" || shop.postal != "78701" {
		t.Fatalf("args = %q %q", shop.productID, shop.postal)
	}
	if got["product"].(map[string]any)["title"] != "Kettle" {
		t.Fatalf("result = %v", got)
	}
	ok(t, connect(t, shop), "get_product", map[string]any{"productId": "p1"})
	if shop.postal != "" {
		t.Fatalf("postal = %q", shop.postal)
	}
}

func TestReadTools(t *testing.T) {
	shop := &fakeShop{cartOut: sampleCart(), orderOut: views.Order{OrderID: "ord-1", Status: "SHIPPED", Lines: []views.OrderLine{}, Groups: []views.OrderGroup{}},
		rankOut: views.DeliveryRanking{CartID: "cart-1", Basis: composition.RankingBasis, Groups: []views.GroupRanking{}, Messages: []views.Message{}}}
	s := connect(t, shop)
	if got := ok(t, s, "get_cart", map[string]any{"cartId": "cart-1"}); got["cartId"] != "cart-1" || shop.cartID != "cart-1" {
		t.Fatalf("get_cart = %v", got)
	}
	if got := ok(t, s, "get_order_status", map[string]any{"orderId": "ord-1", "checkoutId": "s-1"}); got["status"] != "SHIPPED" || shop.orderID != "ord-1" || shop.checkoutID != "s-1" {
		t.Fatalf("get_order_status = %v", got)
	}
	ok(t, s, "get_order_status", map[string]any{"orderId": "ord-1"})
	if shop.checkoutID != "" {
		t.Fatalf("checkout id = %q", shop.checkoutID)
	}
	shop.cartID = ""
	if got := ok(t, s, "rank_delivery_options", map[string]any{"cartId": "cart-2"}); got["basis"] != composition.RankingBasis || shop.cartID != "cart-2" {
		t.Fatalf("rank = %v cart %q", got, shop.cartID)
	}
}

func TestWriteToolsCarryTheCallersIdempotencyKey(t *testing.T) {
	shop := &fakeShop{cartOut: sampleCart(), updateOut: views.CartUpdate{Cart: sampleCart(), Messages: []views.Message{}},
		prepareOut: views.CheckoutPreparation{CartID: "cart-1", Status: composition.StatusRequiresEscalation, Messages: []views.Message{}, ContinueURL: "https://shop.example/checkout?cartId=cart-1", Cart: sampleCart()}}
	s := connect(t, shop)

	ok(t, s, "create_cart", map[string]any{"idempotencyKey": "k-create"})
	if shop.actor.IdempotencyKey != "k-create" || !reflect.DeepEqual(shop.calls, []string{"OpenAnonymousCart"}) {
		t.Fatalf("create_cart: actor %+v calls %v", shop.actor, shop.calls)
	}

	ok(t, s, "update_cart", map[string]any{
		"cartId": "cart-1", "idempotencyKey": "k-update", "postalCode": "78701",
		"lines":              []any{map[string]any{"catalogItemId": "p1", "quantity": 2}, map[string]any{"catalogItemId": "p2", "quantity": 1}},
		"deliverySelections": []any{map[string]any{"groupNo": 1, "offerId": "of-1"}},
	})
	wantSpec := usecases.CartSpec{
		Lines:      []composition.Line{{CatalogItemID: "p1", Quantity: 2}, {CatalogItemID: "p2", Quantity: 1}},
		PostalCode: "78701", Selections: []usecases.Selection{{GroupNo: 1, OfferID: "of-1"}},
	}
	if shop.actor.IdempotencyKey != "k-update" || shop.cartID != "cart-1" || !reflect.DeepEqual(shop.spec, wantSpec) {
		t.Fatalf("update_cart: actor %+v cart %q spec %+v", shop.actor, shop.cartID, shop.spec)
	}

	got := ok(t, s, "prepare_checkout", map[string]any{"cartId": "cart-1", "idempotencyKey": "k-prep"})
	if shop.actor.IdempotencyKey != "k-prep" || shop.webBase != webURL {
		t.Fatalf("prepare_checkout: actor %+v web %q", shop.actor, shop.webBase)
	}
	if got["status"] != composition.StatusRequiresEscalation || got["continueUrl"] != "https://shop.example/checkout?cartId=cart-1" {
		t.Fatalf("prepare_checkout result = %v", got)
	}
}

func TestUpdateCartWithOnlyLinesLeavesTheOptionalPartsUnset(t *testing.T) {
	shop := &fakeShop{updateOut: views.CartUpdate{Cart: sampleCart(), Messages: []views.Message{}}}
	ok(t, connect(t, shop), "update_cart", map[string]any{"cartId": "cart-1", "idempotencyKey": "k", "lines": []any{}})
	if shop.spec.PostalCode != "" || shop.spec.Selections != nil || len(shop.spec.Lines) != 0 {
		t.Fatalf("spec = %+v", shop.spec)
	}
}

func TestSchemaValidationRefusesMissingRequiredArguments(t *testing.T) {
	shop := &fakeShop{}
	s := connect(t, shop)
	for name, args := range map[string]map[string]any{
		"get_cart":         {},
		"get_product":      {},
		"get_order_status": {},
		"suggest_reorder":  {},
		"create_cart":      {},
		"update_cart":      {"cartId": "c1", "idempotencyKey": "k"},
		"prepare_checkout": {"cartId": "c1"},
	} {
		if res, err := s.CallTool(context.Background(), callParams(name, args)); err == nil && !res.IsError {
			t.Errorf("%s accepted missing required arguments", name)
		}
	}
	if len(shop.calls) != 0 {
		t.Fatalf("a use case ran for an invalid call: %v", shop.calls)
	}
}

func TestErrorsBecomeToolErrorsWithTheRESTSlugs(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{composition.Invalid("cart id is malformed"), "validation-failed"},
		{&usecases.RefusalError{Status: 409, Slug: "idempotency-key-reused", Title: "reused"}, "idempotency-key-reused"},
		{composition.UpstreamError(composition.ErrUpstreamTimeout, composition.ShoppingCart), "gateway-timeout"},
		{composition.UpstreamError(composition.ErrUpstreamUnavailable, composition.ShoppingCart), "upstream-unavailable"},
		{composition.UpstreamError(composition.ErrRouteNotAllowed, composition.Checkout), "route-not-allowed"},
		{context.Canceled, "client-closed-request"},
		{errors.New("dial tcp 10.0.0.3:5432: password authentication failed for user admin"), "internal-error"},
	}
	for _, c := range cases {
		shop := &fakeShop{err: c.err}
		s := connect(t, shop)
		res := call(t, s, "get_cart", map[string]any{"cartId": "cart-1"})
		if !res.IsError || !strings.HasPrefix(text(res), c.want+": ") {
			t.Errorf("%v: result = %q (isError %v), want prefix %q", c.err, text(res), res.IsError, c.want)
		}
		if strings.Contains(text(res), "password") || strings.Contains(text(res), "10.0.0.3") {
			t.Errorf("internal detail reached the model: %q", text(res))
		}
	}
}

func TestInvalidDetailSurvivesAndNothingElseDoes(t *testing.T) {
	shop := &fakeShop{err: composition.Invalid("every line quantity must be between 1 and 99")}
	res := call(t, connect(t, shop), "get_cart", map[string]any{"cartId": "c"})
	if text(res) != "validation-failed: every line quantity must be between 1 and 99" {
		t.Fatalf("text = %q", text(res))
	}
}

// suggest_reorder is L2: it reads an order and answers suggested cart lines; it
// has no idempotency key because it writes nothing (the caller then uses update_cart).
func TestSuggestReorderPassesTheOrderIDAndReturnsTheSuggestedLines(t *testing.T) {
	price := &views.Money{AmountMinor: 1999, Currency: "USD"}
	shop := &fakeShop{reorderOut: views.ReorderSuggestion{OrderID: "ord-1", Messages: []views.Message{},
		Lines: []views.ReorderLine{{CatalogItemID: "p1", Quantity: 3, Available: true, EffectivePrice: price, ListPrice: price}}}}
	got := ok(t, connect(t, shop), "suggest_reorder", map[string]any{"orderId": "ord-1"})
	if shop.orderID != "ord-1" || !reflect.DeepEqual(shop.calls, []string{"SuggestReorder"}) {
		t.Fatalf("orderID %q calls %v", shop.orderID, shop.calls)
	}
	lines, _ := got["lines"].([]any)
	if got["orderId"] != "ord-1" || len(lines) != 1 {
		t.Fatalf("result = %v", got)
	}
	line := lines[0].(map[string]any)
	if line["catalogItemId"] != "p1" || line["quantity"] != float64(3) || line["available"] != true || line["currentPriceChanged"] != false {
		t.Fatalf("line = %v", line)
	}
}

func TestSuggestReorderDoesNotTakeAnIdempotencyKeyOrChangeAnything(t *testing.T) {
	shop := &fakeShop{reorderOut: views.ReorderSuggestion{OrderID: "ord-1", Lines: []views.ReorderLine{}, Messages: []views.Message{}}}
	ok(t, connect(t, shop), "suggest_reorder", map[string]any{"orderId": "ord-1"})
	for _, c := range shop.calls {
		if c == "ReplaceCart" || c == "OpenAnonymousCart" || c == "PrepareCheckout" {
			t.Fatalf("suggest_reorder reached a write use case: %v", shop.calls)
		}
	}
	if shop.actor.IdempotencyKey != "" {
		t.Fatalf("actor = %+v", shop.actor)
	}
}

func TestSuggestReorderErrorsUseTheRESTSlugs(t *testing.T) {
	shop := &fakeShop{err: &usecases.RefusalError{Status: 404, Slug: "not-found", Title: "No order"}}
	res := call(t, connect(t, shop), "suggest_reorder", map[string]any{"orderId": "ord-404"})
	if !res.IsError || !strings.HasPrefix(text(res), "not-found: ") {
		t.Fatalf("result = %q", text(res))
	}
}
