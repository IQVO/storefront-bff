//go:build integration

package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// itWrites is the double set of the three L3 tools: the cart service accepts
// every command of the allowlist for the carts below.
func itWrites(t *testing.T) *itFakes {
	t.Helper()
	f := newItFakes(t)
	cart := func(id string) { // every cart command of the allowlist answers 200
		for _, route := range []string{"PUT /carts/" + id + "/lines/p1", "DELETE /carts/" + id + "/lines/p2", "POST /carts/" + id + "/lines",
			"PUT /carts/" + id + "/destination", "POST /carts/" + id + "/delivery-quotes", "PUT /carts/" + id + "/delivery-selection"} {
			f.on(envCart, route, itAnswer{status: 200, body: `{"cartId":"` + id + `"}`})
		}
	}
	for _, id := range []string{"c6", "c7", "c8"} {
		cart(id)
	}
	two := `[{"catalogItemId":"p1","quantity":1},{"catalogItemId":"p2","quantity":1}]`
	f.on(envCart, "POST /carts", itAnswer{status: 201, body: `{"cartId":"c-new","state":"OPEN","lines":[]}`})
	f.on(envCart, "GET /carts/c6", itAnswer{status: 200, body: itCart("c6", "OPEN", "", two, false, false)})
	f.on(envCart, "GET /carts/c7", itAnswer{status: 200, body: itCart("c7", "OPEN", "", two, false, false)})
	f.on(envCart, "PUT /carts/c7/lines/p1", itAnswer{status: 409, body: `{"type":"/problems/idempotency-key-reused","title":"Idempotency key reused","status":409,"detail":"the key was used for another change"}`})
	f.on(envCart, "GET /carts/c8", itAnswer{status: 200, body: itCart("c8", "OPEN", "787", itLineP1, false, false)})
	f.on(envCart, "POST /carts/c8/delivery-quotes", itAnswer{status: 503, body: itProblem("quote-unavailable", "Quote unavailable", 503)})
	return f
}

func itKey(route, subject, clientKey string) string {
	return composition.MintKey(route, subject, clientKey)
}

func itWriteSeq(f *itFakes) []itReq {
	var out []itReq
	for _, r := range f.requests("") {
		if r.Method != "GET" {
			out = append(out, r)
		}
	}
	return out
}

func itCodes(got map[string]any) []string {
	var out []string
	for _, m := range got["messages"].([]any) {
		out = append(out, m.(map[string]any)["code"].(string))
	}
	return out
}

// create_cart makes an empty cart no shopper owns, keyed by the caller's
// idempotencyKey through MintKey; a bad key is refused before any call
// (ADR 0008 decisions 3 and 5).
func TestIntegrationCreateCartIsKeyedAndGuarded(t *testing.T) {
	t.Parallel()
	f := itWrites(t)
	session := itClient(t, itBoot(t, f, nil), "/mcp")

	if text := itToolError(t, session, "create_cart", map[string]any{"idempotencyKey": "has space"}); !strings.Contains(text, "validation-failed") {
		t.Fatalf("a bad key answered %s", text)
	}
	if reqs := f.requests(""); len(reqs) != 0 {
		t.Fatalf("a refused key reached the upstreams: %v", reqs)
	}
	got := itOK(t, session, "create_cart", map[string]any{"idempotencyKey": "it-create-1"})
	if got["cartId"] != "c-new" || got["state"] != "OPEN" {
		t.Fatalf("create_cart = %v", got)
	}
	seq := itWriteSeq(f)
	if len(seq) != 1 || seq[0].Method != "POST" || seq[0].Path != "/carts" || seq[0].Key != itKey("POST /carts", "anonymous", "it-create-1") || strings.Contains(seq[0].Body, "shopper") {
		t.Fatalf("upstream writes = %+v", seq)
	}
}

// update_cart REPLACES the cart: it removes what is not listed, sets
// quantities, adds the new lines (step-scoped keys), sets the destination as a
// 3-character prefix, requests a quote and selects the offers; a retry with
// the same key sends the very same upstream keys (ADR 0008 decisions 1 and 5).
func TestIntegrationUpdateCartReplacesAndRetriesWithTheSameKeys(t *testing.T) {
	t.Parallel()
	f := itWrites(t)
	session := itClient(t, itBoot(t, f, nil), "/mcp")
	args := map[string]any{
		"cartId": "c6", "idempotencyKey": "it-upd-1", "postalCode": "78701",
		"lines":              []map[string]any{{"catalogItemId": "p1", "quantity": 3}, {"catalogItemId": "p3", "quantity": 1}},
		"deliverySelections": []map[string]any{{"groupNo": 1, "offerId": "o1"}},
	}
	itOK(t, session, "update_cart", args)

	k := func(method, path, key string) string { return itKey(method+" "+path, "c6", key) }
	want := []itReq{
		{envCart, "DELETE", "/carts/c6/lines/p2", "", k("DELETE", "/carts/c6/lines/p2", "it-upd-1"), ""},
		{envCart, "PUT", "/carts/c6/lines/p1", "", k("PUT", "/carts/c6/lines/p1", "it-upd-1"), `{"quantity":3}`},
		{envCart, "POST", "/carts/c6/lines", "", k("POST", "/carts/c6/lines", "it-upd-1/add/p3"), `{"catalogItemId":"p3","quantity":1}`},
		{envCart, "PUT", "/carts/c6/destination", "", k("PUT", "/carts/c6/destination", "it-upd-1"), `{"destinationPostalPrefix":"787"}`},
		{envCart, "POST", "/carts/c6/delivery-quotes", "", k("POST", "/carts/c6/delivery-quotes", "it-upd-1"), ""},
		{envCart, "PUT", "/carts/c6/delivery-selection", "", k("PUT", "/carts/c6/delivery-selection", "it-upd-1/select/1"), `{"groupNo":1,"offerId":"o1"}`},
	}
	first := itWriteSeq(f)
	if !slices.Equal(first, want) {
		t.Fatalf("upstream writes:\n got %+v\nwant %+v", first, want)
	}
	itOK(t, session, "update_cart", args)
	if all := itWriteSeq(f); !slices.Equal(all[len(want):], want) {
		t.Fatalf("a retry with the same key sent other upstream keys: %+v", all[len(want):])
	}
	if reqs := f.requests(envCheckout); len(reqs) != 0 {
		t.Fatalf("update_cart touched checkout: %v", reqs)
	}
}

// A key reused for a different change is the provider's 409, reported as a
// tool error with that slug; the update stops there. A quote that cannot be
// had is a delivery-quote-failed MESSAGE, not a failure (ADR 0008 decision 5).
func TestIntegrationUpdateCartReportsReuseAndQuoteFailureInBand(t *testing.T) {
	t.Parallel()
	f := itWrites(t)
	session := itClient(t, itBoot(t, f, nil), "/mcp")

	text := itToolError(t, session, "update_cart", map[string]any{"cartId": "c7", "idempotencyKey": "k", "lines": []map[string]any{{"catalogItemId": "p1", "quantity": 5}}})
	if !strings.HasPrefix(text, `[{"type":"text","text":"idempotency-key-reused`) {
		t.Fatalf("a reused key answered %s", text)
	}
	if seq := itWriteSeq(f); len(seq) == 0 || seq[len(seq)-1].Path != "/carts/c7/lines/p1" {
		t.Fatalf("the update did not stop at the refused step: %+v", seq)
	}

	got := itOK(t, session, "update_cart", map[string]any{"cartId": "c8", "idempotencyKey": "k2", "postalCode": "78701", "lines": []map[string]any{{"catalogItemId": "p1", "quantity": 1}}})
	if got["cart"].(map[string]any)["cartId"] != "c8" || !slices.Contains(itCodes(got), "delivery-quote-failed") {
		t.Fatalf("update_cart with a failing quote = %v", got)
	}
}

// itPrepareFakes adds the carts of the prepare_checkout cases to the cart
// double: c1 ready, c2 with a destination but no quote (the refresh makes it
// ready), c3 with no destination, c4 closed.
func itPrepareFakes(t *testing.T) *itFakes {
	t.Helper()
	f := itWrites(t)
	f.on(envCart, "GET /carts/c1", itAnswer{status: 200, body: itCart("c1", "OPEN", "787", itLineP1, true, true)})
	f.on(envCart, "GET /carts/c2", itAnswer{status: 200, body: itCart("c2", "OPEN", "787", itLineP1, false, false)})
	f.on(envCart, "POST /carts/c2/delivery-quotes", itAnswer{status: 200, body: `{"cartId":"c2"}`, then: func() {
		f.on(envCart, "GET /carts/c2", itAnswer{status: 200, body: itCart("c2", "OPEN", "787", itLineP1, true, true)})
	}})
	f.on(envCart, "GET /carts/c3", itAnswer{status: 200, body: itCart("c3", "OPEN", "", itLineP1, false, false)})
	f.on(envCart, "GET /carts/c4", itAnswer{status: 200, body: itCart("c4", "CLOSED", "787", itLineP1, true, true)})
	return f
}

// assertNeverBuys: prepare_checkout reaches no service but shopping-cart, so
// no checkout session is opened and no order is read (ADR 0008 decision 2).
func assertNeverBuys(t *testing.T, f *itFakes) {
	t.Helper()
	for _, env := range []string{envCheckout, envOrdering, envDelivery, envDiscovery, envPricing} {
		if reqs := f.requests(env); len(reqs) != 0 {
			t.Errorf("prepare_checkout called %s: %v", env, reqs)
		}
	}
}

// prepare_checkout hands the purchase to the shopper: a ready cart answers
// requires_escalation with the web storefront's /checkout link and causes no
// write; a cart without a quote is refreshed by ONE keyed write
// (docs/docs/mcp/tools.md "The flow of an agent"; ADR 0008 decision 2).
func TestIntegrationPrepareCheckoutReadyAndRefreshedCarts(t *testing.T) {
	t.Parallel()
	f := itPrepareFakes(t)
	session := itClient(t, itBoot(t, f, nil), "/mcp")
	prepare := func(id, key string) map[string]any {
		return itOK(t, session, "prepare_checkout", map[string]any{"cartId": id, "idempotencyKey": key})
	}
	ready := prepare("c1", "it-prep-1")
	if ready["status"] != "requires_escalation" || ready["continueUrl"] != "https://shop.example/checkout?cartId=c1" || !slices.Contains(itCodes(ready), "shopper-confirms-on-web") {
		t.Fatalf("ready cart = %v", ready)
	}
	if seq := itWriteSeq(f); len(seq) != 0 {
		t.Fatalf("a ready cart caused the writes %+v", seq)
	}
	refreshed := prepare("c2", "it-prep-2")
	if refreshed["status"] != "requires_escalation" || refreshed["continueUrl"] != "https://shop.example/checkout?cartId=c2" {
		t.Fatalf("cart with a refreshed quote = %v", refreshed)
	}
	if seq := itWriteSeq(f); len(seq) != 1 || seq[0].Path != "/carts/c2/delivery-quotes" || seq[0].Key != itKey("POST /carts/c2/delivery-quotes", "c2", "it-prep-2") {
		t.Fatalf("quote refresh = %+v", seq)
	}
	assertNeverBuys(t, f)
}

// An incomplete cart answers what is missing and links to the cart page, a
// closed cart is not_open with no link, neither writes; the key guard runs
// before any call (docs/docs/mcp/tools.md "The flow of an agent", "Idempotency and errors").
func TestIntegrationPrepareCheckoutIncompleteClosedAndGuardedCarts(t *testing.T) {
	t.Parallel()
	f := itPrepareFakes(t)
	session := itClient(t, itBoot(t, f, nil), "/mcp")
	incomplete := itOK(t, session, "prepare_checkout", map[string]any{"cartId": "c3", "idempotencyKey": "it-prep-3"})
	if incomplete["status"] != "incomplete" || incomplete["continueUrl"] != "https://shop.example/cart?cartId=c3" || !slices.Contains(itCodes(incomplete), "destination-required") {
		t.Fatalf("cart without destination = %v", incomplete)
	}
	closed := itOK(t, session, "prepare_checkout", map[string]any{"cartId": "c4", "idempotencyKey": "it-prep-4"})
	if _, has := closed["continueUrl"]; closed["status"] != "not_open" || has || !slices.Contains(itCodes(closed), "cart-not-open") {
		t.Fatalf("closed cart = %v", closed)
	}
	if seq := itWriteSeq(f); len(seq) != 0 {
		t.Fatalf("an incomplete or closed cart caused the writes %+v", seq)
	}
	before := len(f.requests(""))
	if text := itToolError(t, session, "prepare_checkout", map[string]any{"cartId": "c1", "idempotencyKey": ""}); !strings.Contains(text, "validation-failed") {
		t.Fatalf("an empty key answered %s", text)
	}
	if len(f.requests("")) != before {
		t.Fatal("a refused key reached the upstreams")
	}
	assertNeverBuys(t, f)
}
