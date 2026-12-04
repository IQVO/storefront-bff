//go:build integration

package main

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

const (
	itSearch = `{"items":[{"catalogItemId":"p1","title":"Kettle","categoryId":"kitchen","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true},` +
		`{"catalogItemId":"p2","title":"Toaster","effectivePrice":{"amountMinor":3000,"currency":"USD"},"inStock":false,"purchasable":true}]}`
	itProduct1 = `{"catalogItemId":"p1","title":"Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true}`
	itProduct2 = `{"catalogItemId":"p2","title":"Toaster","effectivePrice":{"amountMinor":3000,"currency":"USD"},"inStock":false,"purchasable":true}`
	itEstimate = `{"computedAt":"2026-12-02T10:00:00Z","destinationPostalPrefix":"787","estimates":[{"catalogItemId":"p1","quantity":1,` +
		`"options":[{"tier":"NEXT_DAY","window":{"start":"2026-12-03T14:00:00Z","end":"2026-12-04T02:00:00Z","timeZone":"America/Chicago"}}],"constraints":[]}]}`
)

// itReadFakes serves the documented upstream answers of find_products_with_delivery:
// the estimate of p1 is computed, the one of p2 fails (delivery-promise down).
func itReadFakes(t *testing.T) *itFakes {
	t.Helper()
	f := newItFakes(t)
	f.on(envDiscovery, "GET /products", itAnswer{status: 200, body: itSearch})
	f.on(envDiscovery, "GET /products/p1", itAnswer{status: 200, body: itProduct1})
	f.on(envDiscovery, "GET /products/p2", itAnswer{status: 200, body: itProduct2})
	f.on(envDelivery, "POST /delivery-estimates", itAnswer{fn: func(body string) (int, string) {
		if strings.Contains(body, `"p2"`) {
			return 503, itProblem("unavailable", "Unavailable", 503)
		}
		return 200, itEstimate
	}})
	return f
}

func assertFindAnswer(t *testing.T, got itReply) {
	t.Helper()
	found := got.data(t, "productsWithDelivery")
	products := found["products"].([]any)
	p := func(i int) map[string]any { return products[i].(map[string]any) }
	if got.env["skill"] != "find_products_with_delivery" || found["destinationPostalPrefix"] != "787" || len(products) != 2 || p(0)["catalogItemId"] != "p1" || p(1)["catalogItemId"] != "p2" {
		t.Fatalf("answer = %s", got.raw)
	}
	opts := p(0)["delivery"].(map[string]any)["options"].([]any)
	if p(0)["effectivePrice"].(map[string]any)["amountMinor"] != 1999.0 || len(opts) != 1 || opts[0].(map[string]any)["tier"] != "NEXT_DAY" || len(itCodes(p(0)["messages"])) != 0 {
		t.Fatalf("p1 = %v", p(0))
	}
	if p(1)["delivery"] != nil || p(1)["inStock"] != false || !slices.Equal(itCodes(p(1)["messages"]), []string{"delivery-estimate-unavailable"}) {
		t.Fatalf("p2 = %v", p(1))
	}
}

// assertFindReadOnly proves the skill read-only: the only non-GET is the
// advisory estimate (no Idempotency-Key) and only discovery and delivery-promise are called.
func assertFindReadOnly(t *testing.T, f *itFakes) {
	t.Helper()
	for _, r := range f.requests("") {
		if r.Method != "GET" && (r.Method != "POST" || r.Path != "/delivery-estimates" || r.Key != "") {
			t.Errorf("a read-only skill sent %+v", r)
		}
	}
	for _, env := range []string{envCart, envCheckout, envOrdering, envPricing} {
		if reqs := f.requests(env); len(reqs) != 0 {
			t.Errorf("find_products_with_delivery called %s: %v", env, reqs)
		}
	}
}

// find_products_with_delivery answers the catalog's products in the catalog's
// order, each with its advisory estimate; a product whose estimate cannot be
// had is still listed, with a delivery-estimate-unavailable message; the skill
// is READ-ONLY (docs/docs/a2a/agent.md "Skills"; ADR 0009 decision 1).
func TestIntegrationFindProductsAnswersFromTheUpstreamsAndNeverWrites(t *testing.T) {
	t.Parallel()
	f := itReadFakes(t)
	_, client := itDiscover(t, itBoot(t, f, nil), "/")
	assertFindAnswer(t, itSkill(t, client, "find_products_with_delivery", map[string]any{"query": "kettle", "postalCode": "78701"}))
	// limit is optional, 1 to 10, default 5
	itSkill(t, client, "find_products_with_delivery", map[string]any{"query": "kettle", "postalCode": "78701", "limit": 3})
	var limits []string
	for _, r := range f.requests(envDiscovery) {
		if r.Path == "/products" {
			q, _ := url.ParseQuery(r.Query)
			limits = append(limits, q.Get("q")+":"+q.Get("limit"))
		}
	}
	if !slices.Equal(limits, []string{"kettle:5", "kettle:3"}) {
		t.Fatalf("catalog was asked %v", limits)
	}
	assertFindReadOnly(t, f)
}

// Request-shape failures are ANSWERED in-band as problems with their documented
// slugs and statuses, before any upstream is called; unknown names and trailing
// data are refused, never ignored (docs/docs/a2a/agent.md "Skills"; ADR 0009).
func TestIntegrationSkillRequestFailuresAreProblemsAndCallNoUpstream(t *testing.T) {
	t.Parallel()
	f := itReadFakes(t)
	_, client := itDiscover(t, itBoot(t, f, nil), "/a2a")
	ok := map[string]any{"query": "kettle", "postalCode": "78701"}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for kk, vv := range ok {
			m[kk] = vv
		}
		m[k] = v
		return m
	}
	find := func(args map[string]any) itReply { return itSkill(t, client, "find_products_with_delivery", args) }
	for _, c := range []struct {
		name  string
		reply itReply
		slug  string
		code  float64
	}{
		{"no postalCode", find(map[string]any{"query": "kettle"}), "invalid-argument", 400},
		{"no query", find(map[string]any{"postalCode": "78701"}), "invalid-argument", 400},
		{"a shopperId", find(with("shopperId", "s1")), "invalid-argument", 400},
		{"a misspelled name", find(map[string]any{"query": "k", "postalcodes": "78701"}), "invalid-argument", 400},
		{"a wrong type", find(with("limit", "three")), "invalid-argument", 400},
		{"limit 11", find(with("limit", 11)), "validation-failed", 422},
		{"a 2-character postal code", find(with("postalCode", "78")), "validation-failed", 422},
		{"an unknown skill", itSkill(t, client, "complete_checkout", map[string]any{"cartId": "c1"}), "unknown-skill", 400},
		{"a text part that is not JSON", itSend(t, client, a2a.NewTextPart("find me a kettle")), "malformed-skill-request", 400},
		{"trailing data", itSend(t, client, a2a.NewTextPart(`{"skill":"find_products_with_delivery","arguments":{"query":"k","postalCode":"78701"}}}`)), "malformed-skill-request", 400},
		{"no skill field", itSend(t, client, a2a.NewDataPart(map[string]any{"arguments": ok})), "malformed-skill-request", 400},
	} {
		if p := c.reply.problem(t); p["type"] != "/problems/"+c.slug || p["status"] != c.code || c.reply.text == "" {
			t.Errorf("%s: %s", c.name, c.reply.raw)
		}
	}
	if reqs := f.requests(""); len(reqs) != 0 {
		t.Fatalf("a refused request reached the upstreams: %v", reqs)
	}
	// a text part holding the same JSON is a valid request
	valid := itSend(t, client, a2a.NewTextPart(`{"skill":"find_products_with_delivery","arguments":{"query":"kettle","postalCode":"78701","limit":1}}`))
	if valid.data(t, "productsWithDelivery")["destinationPostalPrefix"] != "787" {
		t.Fatalf("text-part request = %s", valid.raw)
	}
}

// An upstream refusal keeps its own slug and status, a down upstream is a 503
// upstream-unavailable and an exhausted budget a 504 gateway-timeout, all
// answered in-band (docs/docs/a2a/agent.md; ADR 0009 "Problems, not transport errors").
func TestIntegrationUpstreamFailuresAreAnsweredInBand(t *testing.T) {
	t.Parallel()
	args := map[string]any{"query": "kettle", "postalCode": "78701"}
	slow := itReadFakes(t)
	slow.on(envDiscovery, "GET /products", itAnswer{status: 200, body: itSearch, delay: 3 * time.Second})
	_, client := itDiscover(t, itBoot(t, slow, map[string]string{"BUDGET_QUERY_MS": "300"}), "/")
	if p := itSkill(t, client, "find_products_with_delivery", args).problem(t); p["type"] != "/problems/gateway-timeout" || p["status"] != 504.0 {
		t.Errorf("slow catalog: %v", p)
	}

	refusing := itReadFakes(t)
	refusing.on(envDiscovery, "GET /products", itAnswer{status: 404, body: itProblem("not-found", "No such category", 404)})
	_, client = itDiscover(t, itBoot(t, refusing, nil), "/")
	if p := itSkill(t, client, "find_products_with_delivery", args).problem(t); p["type"] != "/problems/not-found" || p["status"] != 404.0 || p["title"] != "No such category" {
		t.Errorf("refusing catalog: %v", p)
	}

	down := itReadFakes(t)
	down.servers[envDiscovery].Close()
	_, client = itDiscover(t, itBoot(t, down, nil), "/")
	if p := itSkill(t, client, "find_products_with_delivery", args).problem(t); p["type"] != "/problems/upstream-unavailable" || p["status"] != 503.0 {
		t.Errorf("down catalog: %v", p)
	}
}
