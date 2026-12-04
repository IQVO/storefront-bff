//go:build integration

package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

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

func itRaw(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// itPrepareFakes serves the carts of the prepare_checkout cases: c1 ready, c2 with
// a destination but no quote (the quote refresh makes it ready), c3 with no
// destination, c4 closed, c5 whose quote refresh the provider refuses (409).
func itPrepareFakes(t *testing.T) *itFakes {
	t.Helper()
	f := newItFakes(t)
	cart := func(id, state, dest string, quote bool) {
		f.on(envCart, "GET /carts/"+id, itAnswer{status: 200, body: itCart(id, state, dest, itLineP1, quote, quote)})
	}
	cart("c1", "OPEN", "787", true)
	cart("c2", "OPEN", "787", false)
	f.on(envCart, "POST /carts/c2/delivery-quotes", itAnswer{status: 200, body: `{"cartId":"c2"}`, then: func() { cart("c2", "OPEN", "787", true) }})
	cart("c3", "OPEN", "", false)
	cart("c4", "CLOSED", "787", true)
	cart("c5", "OPEN", "787", false)
	f.on(envCart, "POST /carts/c5/delivery-quotes", itAnswer{status: 409, body: itProblem("idempotency-key-reused", "Idempotency key reused", 409)})
	return f
}

// prepare_checkout is a hand-off, not a purchase: status, messages and a
// continueUrl on STOREFRONT_WEB_URL; a missing quote is refreshed by ONE keyed
// write whose upstream key is namespaced `a2a.` (so the MCP surface's same key
// is another request); a ready cart is not written at all; checkout and
// customer-ordering are never called (docs/docs/a2a/agent.md; ADR 0009 decision 1).
func TestIntegrationPrepareCheckoutHandsOffWithANamespacedKey(t *testing.T) {
	t.Parallel()
	f := itPrepareFakes(t)
	_, client := itDiscover(t, itBoot(t, f, nil), "/")
	prepare := func(id, key string) map[string]any {
		return itSkill(t, client, "prepare_checkout", map[string]any{"cartId": id, "idempotencyKey": key}).data(t, "checkoutPreparation")
	}

	ready := prepare("c1", "it-prep-1")
	if ready["cartId"] != "c1" || ready["status"] != "requires_escalation" || ready["continueUrl"] != "https://shop.example/checkout?cartId=c1" || !slices.Contains(itCodes(ready["messages"]), "shopper-confirms-on-web") {
		t.Fatalf("ready cart = %v", ready)
	}
	if seq := itWriteSeq(f); len(seq) != 0 {
		t.Fatalf("a ready cart caused the writes %+v", seq)
	}

	refreshed := prepare("c2", "it-prep-2")
	if refreshed["status"] != "requires_escalation" || refreshed["continueUrl"] != "https://shop.example/checkout?cartId=c2" {
		t.Fatalf("cart with a refreshed quote = %v", refreshed)
	}
	route := "POST /carts/c2/delivery-quotes"
	seq := itWriteSeq(f)
	if len(seq) != 1 || seq[0].Path != "/carts/c2/delivery-quotes" || seq[0].Key != itKey(route, "c2", "a2a.it-prep-2") || seq[0].Key == itKey(route, "c2", "it-prep-2") {
		t.Fatalf("quote refresh = %+v", seq)
	}

	incomplete := prepare("c3", "it-prep-3")
	if incomplete["status"] != "incomplete" || incomplete["continueUrl"] != "https://shop.example/cart?cartId=c3" || !slices.Contains(itCodes(incomplete["messages"]), "destination-required") {
		t.Fatalf("cart without destination = %v", incomplete)
	}
	closed := prepare("c4", "it-prep-4")
	if _, has := closed["continueUrl"]; closed["status"] != "not_open" || has || !slices.Contains(itCodes(closed["messages"]), "cart-not-open") {
		t.Fatalf("closed cart = %v", closed)
	}
	// a refused quote refresh is a message, the answer still comes
	refused := prepare("c5", "it-prep-5")
	if refused["status"] != "incomplete" || !slices.Contains(itCodes(refused["messages"]), "delivery-quote-failed") || !strings.Contains(itRaw(refused["messages"]), "idempotency-key-reused") {
		t.Fatalf("cart whose quote the provider refused = %v", refused)
	}

	for _, env := range []string{envCheckout, envOrdering, envDelivery, envDiscovery, envPricing} {
		if reqs := f.requests(env); len(reqs) != 0 {
			t.Errorf("prepare_checkout called %s: %v", env, reqs)
		}
	}
}

// The idempotency guard runs BEFORE any use case: a missing, over-long (more
// than 124) or non-visible key, a missing cartId and an unknown argument are
// invalid-argument problems and nothing is called; an unknown cart is the
// upstream's own 404; no skill completes a checkout (ADR 0009 decision 1).
func TestIntegrationPrepareCheckoutGuardsItsArgumentsAndRelaysRefusals(t *testing.T) {
	t.Parallel()
	f := itPrepareFakes(t)
	_, client := itDiscover(t, itBoot(t, f, nil), "/")
	for name, args := range map[string]map[string]any{
		"no key":              {"cartId": "c1"},
		"an empty key":        {"cartId": "c1", "idempotencyKey": ""},
		"a 125-char key":      {"cartId": "c1", "idempotencyKey": strings.Repeat("k", 125)},
		"a key with a space":  {"cartId": "c1", "idempotencyKey": "has space"},
		"no cartId":           {"idempotencyKey": "k"},
		"a shipToAddressId":   {"cartId": "c1", "idempotencyKey": "k", "shipToAddressId": "a1"},
		"a payment method id": {"cartId": "c1", "idempotencyKey": "k", "paymentMethodToken": "tok"},
	} {
		if p := itSkill(t, client, "prepare_checkout", args).problem(t); p["type"] != "/problems/invalid-argument" || p["status"] != 400.0 {
			t.Errorf("%s: %v", name, p)
		}
	}
	if reqs := f.requests(""); len(reqs) != 0 {
		t.Fatalf("a refused request reached the upstreams: %v", reqs)
	}
	if p := itSkill(t, client, "prepare_checkout", map[string]any{"cartId": "ghost", "idempotencyKey": strings.Repeat("k", 124)}).problem(t); p["type"] != "/problems/not-found" || p["status"] != 404.0 {
		t.Errorf("unknown cart: %v", p)
	}
	for _, skill := range []string{"complete_checkout", "open_checkout_session", "update_cart", "get_shopper"} {
		if p := itSkill(t, client, skill, map[string]any{"cartId": "c1"}).problem(t); p["type"] != "/problems/unknown-skill" {
			t.Errorf("%s: %v", skill, p)
		}
	}
}
