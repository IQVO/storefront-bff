//go:build integration

package main

import (
	"net/url"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	itProduct1 = `{"catalogItemId":"p1","title":"Kettle","description":"1.7 l","categoryId":"kitchen","effectivePrice":{"amountMinor":1999,"currency":"USD"},` +
		`"listPrice":{"amountMinor":2499,"currency":"USD"},"inStock":true,"purchasable":true}`
	itProduct2 = `{"catalogItemId":"p2","title":"Toaster","effectivePrice":{"amountMinor":3000,"currency":"USD"},"listPrice":{"amountMinor":3000,"currency":"USD"},"inStock":false,"purchasable":true}`
	itSearch   = `{"items":[{"catalogItemId":"p1","title":"Kettle","categoryId":"kitchen","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true},` +
		`{"catalogItemId":"p2","title":"Toaster","effectivePrice":{"amountMinor":3000,"currency":"USD"},"inStock":false,"purchasable":true}],"nextCursor":"cur-2"}`
	itEstimate = `{"computedAt":"2026-12-02T10:00:00Z","destinationPostalPrefix":"787","estimates":[{"catalogItemId":"p1","quantity":1,` +
		`"options":[{"tier":"NEXT_DAY","window":{"start":"2026-12-03T14:00:00Z","end":"2026-12-04T02:00:00Z","timeZone":"America/Chicago"}}],"constraints":[]}]}`
	itCharges = `{"tiers":[{"tier":"NEXT_DAY","charge":{"amountMinor":599,"currency":"USD"}},{"tier":"TWO_DAY","charge":{"amountMinor":299,"currency":"USD"}},` +
		`{"tier":"STANDARD","charge":{"amountMinor":0,"currency":"USD"}}]}`
	// c5 holds four quoted offers: oC and oB deliver on the same day (oC is
	// cheaper), oA later and free, oX expired.
	itRankCart = `{"cartId":"c5","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1}],"destinationPostalPrefix":"787","selections":[],` +
		`"deliveryQuote":{"quotedAt":"2099-01-01T00:00:00Z","groups":[{"groupNo":1,"lineNos":[1],"offers":[` +
		`{"offerId":"oA","tier":"STANDARD","deliverByEarliest":"2099-01-05","deliverByLatest":"2099-01-06","expiresAt":"2099-01-01T00:00:00Z"},` +
		`{"offerId":"oB","tier":"NEXT_DAY","deliverByEarliest":"2099-01-02","deliverByLatest":"2099-01-03","expiresAt":"2099-01-01T00:00:00Z"},` +
		`{"offerId":"oC","tier":"TWO_DAY","deliverByEarliest":"2099-01-02","deliverByLatest":"2099-01-03","expiresAt":"2099-01-01T00:00:00Z"},` +
		`{"offerId":"oX","tier":"SAME_DAY","deliverByEarliest":"2020-01-02","deliverByLatest":"2020-01-03","expiresAt":"2020-01-01T00:00:00Z"}]}]},` +
		`"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":true},"version":1}`
	itOrder1 = `{"orderId":"o1","shopperId":"s-secret","status":"PROMISED","destinationPostalPrefix":"787","shipTo":{"line1":"1 Sample Street","postalCode":"78701"},` +
		`"lines":[{"lineNo":1,"catalogItemId":"p1","quantity":2}],"groups":[{"groupNo":1,"tier":"NEXT_DAY","status":"PROMISED","lineNos":[1]}]}`
	itTracking1 = `{"orderId":"o1","groups":[{"groupNo":1,"promiseVerdict":"ON_TRACK","packages":[{"trackingNumber":"TRK-1"}]}]}`
	itSession1  = `{"sessionId":"k1","orderId":"o1","currency":"USD","totalMinor":2598,"groups":[{"groupNo":1}]}`
	// o2: p1 on two lines (summed), p2 out of stock, p9 unknown to the catalog.
	itOrder2 = `{"orderId":"o2","shopperId":"s-secret","status":"DELIVERED","lines":[{"lineNo":1,"catalogItemId":"p1","quantity":2},` +
		`{"lineNo":2,"catalogItemId":"p2","quantity":1},{"lineNo":3,"catalogItemId":"p1","quantity":1},{"lineNo":4,"catalogItemId":"p9","quantity":1}],"groups":[]}`
)

// itReadFakes serves the documented upstream answers of the six read tools.
func itReadFakes(t *testing.T) *itFakes {
	t.Helper()
	f := newItFakes(t)
	ok := func(body string) itAnswer { return itAnswer{status: 200, body: body} }
	f.on(envDiscovery, "GET /products", ok(itSearch))
	f.on(envDiscovery, "GET /products/p1", ok(itProduct1))
	f.on(envDiscovery, "GET /products/p2", ok(itProduct2))
	f.on(envDelivery, "POST /delivery-estimates", ok(itEstimate))
	f.on(envPricing, "GET /delivery-charge-schedules/current", ok(itCharges))
	f.on(envCart, "GET /carts/c1", ok(itCart("c1", "OPEN", "787", itLineP1, true, true)))
	f.on(envCart, "GET /carts/c5", ok(itRankCart))
	f.on(envOrdering, "GET /orders/o1", ok(itOrder1))
	f.on(envOrdering, "GET /orders/o1/tracking", ok(itTracking1))
	f.on(envOrdering, "GET /orders/o2", ok(itOrder2))
	f.on(envCheckout, "GET /checkout-sessions/k1", ok(itSession1))
	return f
}

func itSearchCheck(t *testing.T, session *sdk.ClientSession, f *itFakes) {
	got := itOK(t, session, "search_catalog", map[string]any{"query": "kettle", "inStock": true, "priceMax": 5000, "limit": 10})
	items := got["items"].([]any)
	first := items[0].(map[string]any)
	if len(items) != 2 || first["catalogItemId"] != "p1" || first["effectivePrice"].(map[string]any)["amountMinor"] != 1999.0 || got["nextCursor"] != "cur-2" {
		t.Fatalf("search_catalog = %v", got)
	}
	q, _ := url.ParseQuery(f.requests(envDiscovery)[0].Query)
	if q.Get("q") != "kettle" || q.Get("inStock") != "true" || q.Get("priceMax") != "5000" || q.Get("limit") != "10" {
		t.Fatalf("the catalog was asked %v", q)
	}
}

func itProductCheck(t *testing.T, session *sdk.ClientSession, _ *itFakes) {
	got := itOK(t, session, "get_product", map[string]any{"productId": "p1", "postalCode": "78701"})
	product, delivery := got["product"].(map[string]any), got["delivery"].(map[string]any)
	if product["title"] != "Kettle" || product["listPrice"].(map[string]any)["amountMinor"] != 2499.0 || delivery["destinationPostalPrefix"] != "787" {
		t.Fatalf("get_product = %v", got)
	}
	if opts := delivery["options"].([]any); len(opts) != 1 || opts[0].(map[string]any)["tier"] != "NEXT_DAY" {
		t.Fatalf("estimate options = %v", delivery["options"])
	}
}

func itCartCheck(t *testing.T, session *sdk.ClientSession, _ *itFakes) {
	got := itOK(t, session, "get_cart", map[string]any{"cartId": "c1"})
	if got["cartId"] != "c1" || got["state"] != "OPEN" || got["destinationPostalPrefix"] != "787" || got["readiness"].(map[string]any)["ready"] != true {
		t.Fatalf("get_cart = %v", got)
	}
}

func itOrderCheck(t *testing.T, session *sdk.ClientSession, _ *itFakes) {
	got := itOK(t, session, "get_order_status", map[string]any{"orderId": "o1", "checkoutId": "k1"})
	group := got["groups"].([]any)[0].(map[string]any)
	if got["orderId"] != "o1" || got["status"] != "PROMISED" || got["totals"].(map[string]any)["totalMinor"] != 2598.0 || group["trackingNumbers"].([]any)[0] != "TRK-1" {
		t.Fatalf("get_order_status = %v", got)
	}
}

func itRankCheck(t *testing.T, session *sdk.ClientSession, _ *itFakes) {
	got := itOK(t, session, "rank_delivery_options", map[string]any{"cartId": "c5"})
	group := got["groups"].([]any)[0].(map[string]any)
	var order []string
	for _, o := range group["ranked"].([]any) {
		order = append(order, o.(map[string]any)["offerId"].(string))
	}
	if strings.Join(order, ",") != "oC,oB,oA" || group["recommendedOfferId"] != "oC" || group["expiredOfferIds"].([]any)[0] != "oX" {
		t.Fatalf("ranking = %v, group = %v", order, group)
	}
}

func itReorderCheck(t *testing.T, session *sdk.ClientSession, _ *itFakes) {
	got := itOK(t, session, "suggest_reorder", map[string]any{"orderId": "o2"})
	lines := got["lines"].([]any)
	l := func(i int) map[string]any { return lines[i].(map[string]any) }
	if len(lines) != 3 || l(0)["catalogItemId"] != "p1" || l(0)["quantity"] != 3.0 || l(0)["available"] != true || l(0)["currentPriceChanged"] != true {
		t.Fatalf("suggest_reorder = %v", got)
	}
	if l(1)["unavailableReason"] != "out-of-stock" || l(2)["catalogItemId"] != "p9" || l(2)["unavailableReason"] != "product-not-found" {
		t.Fatalf("suggest_reorder unavailable lines = %v", got)
	}
}

// assertReadOnly proves the surface read-only from what the upstreams received.
func assertReadOnly(t *testing.T, f *itFakes) {
	t.Helper()
	for _, r := range f.requests("") {
		if r.Method != "GET" && (r.Method != "POST" || r.Path != "/delivery-estimates" || r.Key != "" || r.Service != envDelivery) {
			t.Errorf("a read-only surface sent %+v", r)
		}
	}
	for _, env := range []string{envCart, envCheckout, envOrdering, envPricing, envDiscovery} {
		for _, r := range f.requests(env) {
			if r.Method != "GET" || r.Key != "" {
				t.Errorf("%s received the non-GET %+v", env, r)
			}
		}
	}
}

// Every L1/L2 tool answers from the upstream documents (docs/docs/mcp/tools.md
// "Tools"; ADR 0008 decision 1, ADR 0009 decision 2), and the read-only
// surface is PROVEN read-only: the only non-GET the upstreams ever receive is
// the advisory delivery estimate, a query that stores nothing and carries no
// Idempotency-Key.
func TestIntegrationReadToolsAnswerFromTheUpstreamsAndNeverWrite(t *testing.T) {
	t.Parallel()
	f := itReadFakes(t)
	session := itClient(t, itBoot(t, f, nil), "/mcp")
	for _, c := range []struct {
		tool  string
		check func(*testing.T, *sdk.ClientSession, *itFakes)
	}{
		{"search_catalog", itSearchCheck}, {"get_product", itProductCheck}, {"get_cart", itCartCheck},
		{"get_order_status", itOrderCheck}, {"rank_delivery_options", itRankCheck}, {"suggest_reorder", itReorderCheck},
	} {
		t.Run(c.tool, func(t *testing.T) { c.check(t, session, f) })
	}
	assertReadOnly(t, f)
}

// An upstream problem keeps its own slug, an unreachable upstream is
// upstream-unavailable, an exceeded budget is gateway-timeout, a bad argument
// is validation-failed: all as isError tool results, never a protocol failure
// (docs/docs/mcp/tools.md "Idempotency and errors"; ADR 0008 decision 5).
func TestIntegrationReadToolErrorsAreAnsweredInBand(t *testing.T) {
	t.Parallel()
	f := itReadFakes(t)
	f.on(envCart, "GET /carts/slow", itAnswer{status: 200, body: itCart("slow", "OPEN", "", "[]", false, false), delay: 3 * time.Second})
	down := newItFakes(t) // its cart double is closed below: the upstream is down
	down.servers[envCart].Close()

	session := itClient(t, itBoot(t, f, map[string]string{"BUDGET_QUERY_MS": "300"}), "/mcp")
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"get_cart", map[string]any{"cartId": "ghost"}, "not-found"},
		{"get_cart", map[string]any{"cartId": "bad id!"}, "validation-failed"},
		{"get_cart", map[string]any{"cartId": "slow"}, "gateway-timeout"},
		{"search_catalog", map[string]any{"limit": 51}, "validation-failed"},
	} {
		if text := itToolError(t, session, c.name, c.args); !strings.HasPrefix(text, `[{"type":"text","text":"`+c.want) {
			t.Errorf("%s %v: error = %s, want it to start with %s", c.name, c.args, text, c.want)
		}
	}

	downSession := itClient(t, itBoot(t, down, nil), "/mcp")
	if text := itToolError(t, downSession, "get_cart", map[string]any{"cartId": "c1"}); !strings.Contains(text, "upstream-unavailable") {
		t.Errorf("a down shopping-cart service answered %s", text)
	}
}
