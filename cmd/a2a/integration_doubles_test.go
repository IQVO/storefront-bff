//go:build integration

package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// This BFF is stateless: it owns no Postgres and no Kafka, so these tests run
// the REAL cmd/a2a entry point over httptest doubles of its six upstream
// services (docs/docs/operations/configuration.md: the six *_URL variables).
// There is nothing for testcontainers to start.

// The six upstream base-URL variables, as cmd/a2a's header documents them.
const (
	envDiscovery = "PRODUCT_DISCOVERY_URL"
	envDelivery  = "DELIVERY_PROMISE_URL"
	envPricing   = "PRICING_URL"
	envCart      = "SHOPPING_CART_URL"
	envCheckout  = "CHECKOUT_URL"
	envOrdering  = "CUSTOMER_ORDERING_URL"
)

// itReq is one request a double received.
type itReq struct {
	Service, Method, Path, Query, Key, Body string
}

// itAnswer is what a double replies to one "METHOD /path". fn, when set,
// decides from the request body; then runs after the reply was chosen and may
// change the double (a quote refresh makes the cart quoted).
type itAnswer struct {
	status int
	body   string
	delay  time.Duration
	fn     func(reqBody string) (int, string)
	then   func()
}

// itFakes is the set of six upstream doubles; it records every request.
type itFakes struct {
	mu      sync.Mutex
	reqs    []itReq
	answers map[string]map[string]itAnswer // env name -> "METHOD /path" -> answer
	servers map[string]*httptest.Server
}

func newItFakes(t *testing.T) *itFakes {
	t.Helper()
	f := &itFakes{answers: map[string]map[string]itAnswer{}, servers: map[string]*httptest.Server{}}
	for _, name := range []string{envDiscovery, envDelivery, envPricing, envCart, envCheckout, envOrdering} {
		f.answers[name] = map[string]itAnswer{}
		f.servers[name] = httptest.NewServer(http.HandlerFunc(f.handler(name)))
		t.Cleanup(f.servers[name].Close)
	}
	return f
}

// on sets the answer of one route of one double.
func (f *itFakes) on(env, route string, a itAnswer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[env][route] = a
}

func (f *itFakes) handler(env string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path
		f.mu.Lock()
		f.reqs = append(f.reqs, itReq{env, r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Idempotency-Key"), string(b)})
		a, ok := f.answers[env][route]
		f.mu.Unlock()
		if !ok {
			a = itAnswer{status: 404, body: itProblem("not-found", "Not found", 404)}
		}
		if a.delay > 0 {
			select {
			case <-time.After(a.delay):
			case <-r.Context().Done():
				return
			}
		}
		status, body := a.status, a.body
		if a.fn != nil {
			status, body = a.fn(string(b))
		}
		if a.then != nil {
			a.then()
		}
		ct := "application/json"
		if status >= 400 {
			ct = "application/problem+json"
		}
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// requests returns what the given double received (all doubles when env is "").
func (f *itFakes) requests(env string) []itReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []itReq
	for _, r := range f.reqs {
		if env == "" || r.Service == env {
			out = append(out, r)
		}
	}
	return out
}

// env is the documented environment of the binary, pointed at the doubles.
func (f *itFakes) env(extra map[string]string) func(string) string {
	m := map[string]string{
		"A2A_ADDR": "127.0.0.1:0", "STOREFRONT_WEB_URL": "https://shop.example", "SERVICE_VERSION": "it-1",
		"A2A_AGENT_URL": "http://storefront-bff-a2a.warehouse-systems.svc.cluster.local:8093/",
	}
	for name, s := range f.servers {
		m[name] = s.URL
	}
	for k, v := range extra {
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

func itProblem(slug, title string, status int) string {
	return fmt.Sprintf(`{"type":"/problems/%s","title":%q,"status":%d}`, slug, title, status)
}

// itCart builds a shopping-cart answer. quote adds one quoted group with the
// live offer o1; ready sets the cart's own checkoutReadiness.
func itCart(id, state, dest, lines string, quote, ready bool) string {
	destination, deliveryQuote, selections := "", "", "[]"
	if dest != "" {
		destination = fmt.Sprintf(`"destinationPostalPrefix":%q,`, dest)
	}
	if quote {
		deliveryQuote = `"deliveryQuote":{"quotedAt":"2099-01-01T00:00:00Z","groups":[{"groupNo":1,"lineNos":[1],"offers":[` +
			`{"offerId":"o1","tier":"NEXT_DAY","deliverByEarliest":"2099-01-02","deliverByLatest":"2099-01-03","expiresAt":"2099-01-01T00:00:00Z"}]}]},`
		selections = `[{"groupNo":1,"offerId":"o1"}]`
	}
	return fmt.Sprintf(`{"cartId":%q,"shopperId":"s-secret","state":%q,"lines":%s,%s%s"selections":%s,`+
		`"checkoutReadiness":{"ready":%t,"allGroupsSelected":%t,"noOfferExpired":true},"version":2}`,
		id, state, lines, destination, deliveryQuote, selections, ready, quote)
}

const itLineP1 = `[{"catalogItemId":"p1","quantity":1}]`
