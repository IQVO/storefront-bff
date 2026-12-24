package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// rcmCartService is a stateful, in-memory shopping-cart provider for ONE cart: it enforces the contract the BFF
// relies on (one line per item, quantity 1..99, a quote only for a cart with lines and a destination, a quote
// replaced and the selections dropped whenever the lines or the destination change) and the fleet idempotency
// rule (the same key replays the stored answer, the same key with another request is 409 idempotency-key-reused).
type rcmCartService struct {
	state      string
	lines      map[string]int
	dest       string
	selections map[int]string
	quoted     bool
	version    int64

	stored map[string]rcmStored
	writes int // mutations actually executed (a replay is not one)
	// failAfter, when >= 0, makes the transport fail once that many more writes were executed.
	failAfter  int
	quoteDown  bool
	keyReuse   []string // "METHOD path" of every 409 idempotency-key-reused answered
	seenWrites []string
}

type rcmStored struct {
	fingerprint string
	reply       composition.Reply
}

func newRCMCartService() *rcmCartService {
	return &rcmCartService{state: stateOpen, lines: map[string]int{}, selections: map[int]string{}, stored: map[string]rcmStored{}, failAfter: -1}
}

func rcmProblem(status int, slug string) composition.Reply {
	return composition.Reply{Status: status, ContentType: "application/problem+json", Body: []byte(`{"type":"/problems/` + slug + `","title":"` + slug + `"}`)}
}

func (s *rcmCartService) cartJSON() []byte {
	type offer struct {
		OfferID           string `json:"offerId"`
		Tier              string `json:"tier"`
		DeliverByEarliest string `json:"deliverByEarliest"`
		DeliverByLatest   string `json:"deliverByLatest"`
		ExpiresAt         string `json:"expiresAt"`
	}
	type group struct {
		GroupNo int     `json:"groupNo"`
		LineNos []int   `json:"lineNos"`
		Offers  []offer `json:"offers"`
	}
	ids := s.itemIDs()
	lines := make([]views.Line, 0, len(ids))
	for _, id := range ids {
		lines = append(lines, views.Line{CatalogItemID: id, Quantity: s.lines[id]})
	}
	selections := make([]views.Selection, 0, len(s.selections))
	for g := 1; g <= 2; g++ {
		if o, ok := s.selections[g]; ok {
			selections = append(selections, views.Selection{GroupNo: g, OfferID: o})
		}
	}
	doc := map[string]any{"cartId": "cart-1", "state": s.state, "lines": lines, "selections": selections, "version": s.version,
		"checkoutReadiness": views.Readiness{AllGroupsSelected: len(s.selections) == 2, NoOfferExpired: true, Ready: len(s.selections) == 2}}
	if s.dest != "" {
		doc["destinationPostalPrefix"] = s.dest
	}
	if s.quoted {
		groups := []group{}
		for g := 1; g <= 2; g++ {
			offers := []offer{}
			for _, o := range []string{"a", "b"} {
				offers = append(offers, offer{fmt.Sprintf("g%d-%s", g, o), "STANDARD", "2026-12-05", "2026-12-07", "2099-01-01T00:00:00Z"})
			}
			groups = append(groups, group{g, []int{g}, offers})
		}
		doc["deliveryQuote"] = map[string]any{"quotedAt": "2026-12-02T10:00:00Z", "groups": groups}
	}
	raw, _ := json.Marshal(doc)
	return raw
}

func (s *rcmCartService) itemIDs() []string {
	ids := make([]string, 0, len(s.lines))
	for id := range s.lines {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// touch records a change of lines or destination: the quote and the selections no longer hold.
func (s *rcmCartService) touch() {
	s.quoted, s.selections = false, map[int]string{}
}

func (s *rcmCartService) ok() composition.Reply {
	return composition.Reply{Status: http.StatusOK, ContentType: "application/json", Body: s.cartJSON()}
}

func (s *rcmCartService) Do(_ context.Context, c composition.Call) (composition.Reply, error) {
	if c.Service != composition.ShoppingCart {
		return rcmProblem(http.StatusNotFound, "not-found"), nil
	}
	if c.Method == "GET" {
		return s.ok(), nil
	}
	if s.failAfter == 0 {
		s.failAfter = -1
		return composition.Reply{}, errors.New("connection reset")
	}
	if c.IdempotencyKey == "" {
		return rcmProblem(http.StatusBadRequest, "idempotency-key-required"), nil
	}
	fp := c.Method + " " + c.Path + " " + string(c.Body)
	if have, seen := s.stored[c.IdempotencyKey]; seen {
		if have.fingerprint != fp {
			s.keyReuse = append(s.keyReuse, c.Method+" "+c.Path)
			return rcmProblem(http.StatusConflict, "idempotency-key-reused"), nil
		}
		r := have.reply
		r.Replayed = true
		return r, nil
	}
	reply := s.execute(c)
	if reply.OK() {
		s.stored[c.IdempotencyKey] = rcmStored{fingerprint: fp, reply: reply}
		s.writes++
		s.seenWrites = append(s.seenWrites, c.IdempotencyKey+" "+fp)
		if s.failAfter > 0 {
			s.failAfter--
		}
	}
	return reply, nil
}

func (s *rcmCartService) execute(c composition.Call) composition.Reply {
	if s.state != stateOpen {
		return rcmProblem(http.StatusConflict, "cart-not-open")
	}
	base := "/carts/cart-1"
	switch {
	case c.Method == "POST" && c.Path == base+"/lines":
		return s.addLine(c.Body)
	case c.Method == "PUT" && c.Path == base+"/destination":
		return s.setDestination(c.Body)
	case c.Method == "POST" && c.Path == base+"/delivery-quotes":
		return s.quote()
	case c.Method == "PUT" && c.Path == base+"/delivery-selection":
		return s.selectOffer(c.Body)
	}
	item, isLine := strings.CutPrefix(c.Path, base+"/lines/")
	switch {
	case isLine && c.Method == "PUT":
		return s.setLine(item, c.Body)
	case isLine && c.Method == "DELETE":
		return s.removeLine(item)
	}
	return rcmProblem(http.StatusNotFound, "not-found")
}

func (s *rcmCartService) removeLine(item string) composition.Reply {
	if _, ok := s.lines[item]; !ok {
		return rcmProblem(http.StatusNotFound, "line-not-found")
	}
	delete(s.lines, item)
	s.touch()
	s.version++
	return s.ok()
}

func (s *rcmCartService) setDestination(body []byte) composition.Reply {
	var b struct {
		Prefix string `json:"destinationPostalPrefix"`
	}
	if json.Unmarshal(body, &b) != nil || !composition.ValidID(b.Prefix) {
		return rcmProblem(http.StatusUnprocessableEntity, "validation-failed")
	}
	if b.Prefix != s.dest {
		s.dest = b.Prefix
		s.touch()
	}
	s.version++
	return s.ok()
}

func (s *rcmCartService) quote() composition.Reply {
	if s.quoteDown {
		return rcmProblem(http.StatusServiceUnavailable, "upstream-unavailable")
	}
	if len(s.lines) == 0 || s.dest == "" {
		return rcmProblem(http.StatusUnprocessableEntity, "quote-not-possible")
	}
	s.quoted, s.selections = true, map[int]string{}
	s.version++
	return s.ok()
}

func (s *rcmCartService) addLine(body []byte) composition.Reply {
	var b struct {
		CatalogItemID string `json:"catalogItemId"`
		Quantity      int    `json:"quantity"`
	}
	if json.Unmarshal(body, &b) != nil || !composition.ValidID(b.CatalogItemID) || b.Quantity < 1 || b.Quantity > composition.MaxLineQuantity {
		return rcmProblem(http.StatusUnprocessableEntity, "validation-failed")
	}
	if _, dup := s.lines[b.CatalogItemID]; dup {
		return rcmProblem(http.StatusConflict, "line-exists")
	}
	if len(s.lines) >= composition.MaxCartLines {
		return rcmProblem(http.StatusUnprocessableEntity, "cart-full")
	}
	s.lines[b.CatalogItemID] = b.Quantity
	s.touch()
	s.version++
	return s.ok()
}

func (s *rcmCartService) setLine(item string, body []byte) composition.Reply {
	var b struct {
		Quantity int `json:"quantity"`
	}
	if _, ok := s.lines[item]; !ok {
		return rcmProblem(http.StatusNotFound, "line-not-found")
	}
	if json.Unmarshal(body, &b) != nil || b.Quantity < 1 || b.Quantity > composition.MaxLineQuantity {
		return rcmProblem(http.StatusUnprocessableEntity, "validation-failed")
	}
	s.lines[item] = b.Quantity
	s.touch()
	s.version++
	return s.ok()
}

func (s *rcmCartService) selectOffer(body []byte) composition.Reply {
	var b struct {
		GroupNo int    `json:"groupNo"`
		OfferID string `json:"offerId"`
	}
	if json.Unmarshal(body, &b) != nil || !s.quoted || (b.GroupNo != 1 && b.GroupNo != 2) || b.OfferID != fmt.Sprintf("g%d-a", b.GroupNo) && b.OfferID != fmt.Sprintf("g%d-b", b.GroupNo) {
		return rcmProblem(http.StatusUnprocessableEntity, "selection-invalid")
	}
	s.selections[b.GroupNo] = b.OfferID
	s.version++
	return s.ok()
}

// rcmHarness drives Gateway.ReplaceCart against the stateful cart service and checks it with a model of what a
// replace-all update must leave behind.
type rcmHarness struct {
	svc  *rcmCartService
	g    *Gateway
	keys int

	lastKey  string
	lastSpec CartSpec
	lastOK   bool
	lastWarn bool // the update reported a failed quote: a retry legitimately asks for it again
	lastCart views.Cart
	lastBody []byte // the provider's cart right after the last update
	cov      *modelCoverage
}

func newRCMHarness() *rcmHarness {
	svc := newRCMCartService()
	return &rcmHarness{svc: svc, g: NewGateway(svc, composition.DefaultBudgets())}
}

func (h *rcmHarness) freshKey() string {
	h.keys++
	return fmt.Sprintf("key-%d", h.keys)
}

// expireQuote drops the quote without touching the lines (an offer expired, the provider re-priced).
func (h *rcmHarness) expireQuote(*rapid.T) { h.svc.quoted, h.svc.selections = false, map[int]string{} }

// replaceSame sends the previous update again under a NEW key: nothing differs in the lines, so only a missing
// quote can make the BFF write.
func (h *rcmHarness) replaceSame(t *rapid.T) {
	if !h.lastOK || h.svc.state != stateOpen {
		return
	}
	spec := h.lastSpec
	spec.Selections = nil
	prefix, hasPrefix := composition.PostalPrefixOf(spec.PostalCode)
	untouched := h.svc.quoted && sameLines(h.svc.lines, lineSet(spec.Lines)) && (!hasPrefix || prefix == h.svc.dest)
	writes := h.svc.writes
	up, err := h.g.ReplaceCart(context.Background(), Actor{IdempotencyKey: h.freshKey()}, "cart-1", spec)
	if err != nil {
		t.Fatalf("ReplaceCart(%+v) failed: %v", spec, err)
	}
	// Nothing to change on a quoted cart: the update writes nothing (no line, no destination, no new quote).
	if untouched && h.svc.writes != writes {
		t.Fatalf("an update that changes nothing on a quoted cart executed %d writes", h.svc.writes-writes)
	}
	if untouched {
		h.cov.ran("same:untouched")
	}
	if len(h.svc.lines) > 0 && h.svc.dest != "" && !h.svc.quoted && !h.svc.quoteDown && len(spec.Lines) > 0 {
		t.Fatalf("the cart (lines %v, destination %q) was left without a quote, messages %+v", h.svc.lines, h.svc.dest, up.Messages)
	}
	h.cov.ran("same:applied")
}

func rcmDrawSpec(t *rapid.T) CartSpec {
	ids := rapid.SliceOfNDistinct(rapid.SampledFrom([]string{"p1", "p2", "p3", "p4", "p5"}), 0, 5, func(s string) string { return s }).Draw(t, "ids")
	var spec CartSpec
	for _, id := range ids {
		spec.Lines = append(spec.Lines, composition.Line{CatalogItemID: id, Quantity: rapid.IntRange(1, 3).Draw(t, "qty")})
	}
	spec.PostalCode = rapid.SampledFrom([]string{"", "", "787", "10001", "ab-c"}).Draw(t, "postal")
	for _, g := range rapid.SliceOfNDistinct(rapid.IntRange(1, 2), 0, 2, func(g int) int { return g }).Draw(t, "groups") {
		spec.Selections = append(spec.Selections, Selection{GroupNo: g, OfferID: fmt.Sprintf("g%d-%s", g, rapid.SampledFrom([]string{"a", "b"}).Draw(t, "offer"))})
	}
	return spec
}

// replace runs a valid update with a fresh key and checks what it left behind.
func (h *rcmHarness) replace(t *rapid.T) {
	spec := rcmDrawSpec(t)
	key := h.freshKey()
	before, prevDest := h.svc.writes, h.svc.dest
	up, err := h.g.ReplaceCart(context.Background(), Actor{IdempotencyKey: key}, "cart-1", spec)
	h.remember(key, spec, up, err)
	if len(h.svc.keyReuse) > 0 {
		t.Fatalf("the update with the fresh key %q was refused as a key reuse: %v", key, h.svc.keyReuse)
	}
	if h.svc.state != stateOpen {
		h.expect(t, err, composition.ErrInvalid)
		h.cov.ran("replace:closed-cart")
		return
	}
	if err != nil {
		h.checkRefused(t, spec, err)
		h.cov.ran("replace:selection-without-quote")
		return
	}
	h.checkApplied(t, spec, prevDest)
	h.checkReport(t, spec, up, before)
	h.cov.ran("replace:applied")
	if hasQuoteFailure(up.Messages) {
		h.cov.ran("replace:quote-failure-reported")
	}
}

// checkRefused: the only failure of a valid update is a selection the provider cannot take because no quote exists.
func (h *rcmHarness) checkRefused(t *rapid.T, spec CartSpec, err error) {
	var refusal *RefusalError
	needsQuote := len(spec.Selections) > 0 && !h.svc.quoted
	if !needsQuote || !errors.As(err, &refusal) || refusal.Slug != "selection-invalid" {
		t.Fatalf("ReplaceCart(%+v) failed: %v (quoted=%v)", spec, err, h.svc.quoted)
	}
}

// checkApplied: the cart holds exactly the requested lines, destination and selections, and a quote when one can exist.
func (h *rcmHarness) checkApplied(t *rapid.T, spec CartSpec, prevDest string) {
	if want := lineSet(spec.Lines); !sameLines(h.svc.lines, want) {
		t.Fatalf("cart holds %v, the update asked for %v", h.svc.lines, want)
	}
	prefix, hasPrefix := composition.PostalPrefixOf(spec.PostalCode)
	wantDest := prevDest
	if hasPrefix {
		wantDest = prefix
	}
	if h.svc.dest != wantDest {
		t.Fatalf("destination %q, want %q (postal code %q)", h.svc.dest, wantDest, spec.PostalCode)
	}
	for _, sel := range spec.Selections {
		if h.svc.selections[sel.GroupNo] != sel.OfferID {
			t.Fatalf("selection %+v not applied: %v", sel, h.svc.selections)
		}
	}
	if len(spec.Lines) > 0 && h.svc.dest != "" && !h.svc.quoted && !h.svc.quoteDown {
		t.Fatalf("a cart with lines %v and destination %q has no quote after the update", h.svc.lines, h.svc.dest)
	}
}

// checkReport: the failure of a quote is reported as a message, and only then; the answer is the provider's cart.
func (h *rcmHarness) checkReport(t *rapid.T, spec CartSpec, up views.CartUpdate, writesBefore int) {
	wantsQuote := len(spec.Lines) > 0 && h.svc.dest != ""
	switch {
	case wantsQuote && !h.svc.quoteDown && len(up.Messages) != 0:
		t.Fatalf("messages without a failure: %+v", up.Messages)
	case wantsQuote && h.svc.quoteDown && h.svc.writes > writesBefore && !h.svc.quoted && !hasQuoteFailure(up.Messages):
		t.Fatalf("the failed quote is not reported: %+v", up.Messages)
	}
	if got, _ := views.ParseCart(h.svc.cartJSON()); !sameLines(lineSet(toLines(up.Cart.Lines)), h.svc.lines) || got.Version != up.Cart.Version {
		t.Fatalf("the returned cart %+v is not the provider's cart %+v", up.Cart, got)
	}
}

func hasQuoteFailure(msgs []views.Message) bool {
	for _, m := range msgs {
		if m.Code == "delivery-quote-failed" {
			return true
		}
	}
	return false
}

func (h *rcmHarness) expect(t *rapid.T, err, want error) {
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func (h *rcmHarness) remember(key string, spec CartSpec, up views.CartUpdate, err error) {
	h.lastKey, h.lastSpec, h.lastOK, h.lastCart, h.lastWarn = key, spec, err == nil, up.Cart, hasQuoteFailure(up.Messages)
	h.lastBody = h.svc.cartJSON()
}

func lineSet(ls []composition.Line) map[string]int {
	m := make(map[string]int, len(ls))
	for _, l := range ls {
		m[l.CatalogItemID] = l.Quantity
	}
	return m
}

func sameLines(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// replaceInvalid sends an update the rules refuse (a bad line, postal code or selection, or a bad key): it is
// refused as invalid before ANY upstream call, so the cart is untouched.
func (h *rcmHarness) replaceInvalid(t *rapid.T) {
	spec := rcmDrawSpec(t)
	key := h.freshKey()
	switch rapid.IntRange(0, 6).Draw(t, "kind") {
	case 0:
		spec.Lines = append(spec.Lines, composition.Line{CatalogItemID: "p9", Quantity: 0})
	case 1:
		spec.Lines = append(spec.Lines, composition.Line{CatalogItemID: "../x", Quantity: 1})
	case 2:
		spec.Lines = append(spec.Lines, composition.Line{CatalogItemID: "p9", Quantity: 100})
	case 3:
		spec.PostalCode = "a-"
	case 4:
		spec.Selections = append(spec.Selections, Selection{GroupNo: 0, OfferID: "g1-a"})
	default:
		key = rapid.SampledFrom([]string{"", "has space", strings.Repeat("k", 129)}).Draw(t, "badKey")
	}
	writes, version := h.svc.writes, h.svc.version
	_, err := h.g.ReplaceCart(context.Background(), Actor{IdempotencyKey: key}, "cart-1", spec)
	if !errors.Is(err, composition.ErrInvalid) {
		t.Fatalf("invalid update accepted or wrong error: %v (key %q, spec %+v)", err, key, spec)
	}
	if h.svc.writes != writes || h.svc.version != version {
		t.Fatalf("a refused update changed the cart: writes %d->%d version %d->%d", writes, h.svc.writes, version, h.svc.version)
	}
	h.cov.ran("invalid:refused")
}

// retry repeats the last update with the same key while the provider's cart is exactly as that update left it:
// the provider replays it, nothing new is executed and the answer is the first answer. Once anything touched the
// cart (an outside edit, or an expired quote, which keeps the version), a retry is another request: the update
// may legitimately ask for the quote it did not need the first time.
func (h *rcmHarness) retry(t *rapid.T) {
	if h.lastKey == "" || !h.lastOK || h.lastWarn || h.svc.state != stateOpen {
		return
	}
	if string(h.svc.cartJSON()) != string(h.lastBody) {
		return
	}
	writes := h.svc.writes
	up, err := h.g.ReplaceCart(context.Background(), Actor{IdempotencyKey: h.lastKey}, "cart-1", h.lastSpec)
	if err != nil {
		t.Fatalf("retry of an applied update failed: %v", err)
	}
	if h.svc.writes != writes || !reflect.DeepEqual(up.Cart, h.lastCart) || len(up.Messages) != 0 {
		t.Fatalf("retry executed %d new writes and answered %+v %+v, the first answer was %+v", h.svc.writes-writes, up.Cart, up.Messages, h.lastCart)
	}
	h.cov.ran("retry:replayed")
}

// crashAndRetry makes the transport fail after some writes, then retries the same update with the same key:
// it must finish the job, never be refused as a key reuse and never repeat a write that was applied.
func (h *rcmHarness) crashAndRetry(t *rapid.T) {
	if h.svc.state != stateOpen {
		return
	}
	spec := rcmDrawSpec(t)
	spec.Selections = nil
	key := h.freshKey()
	h.svc.failAfter = rapid.IntRange(1, 4).Draw(t, "failAfter")
	_, first := h.g.ReplaceCart(context.Background(), Actor{IdempotencyKey: key}, "cart-1", spec)
	h.svc.failAfter = -1
	h.svc.seenWrites = nil
	up, err := h.g.ReplaceCart(context.Background(), Actor{IdempotencyKey: key}, "cart-1", spec)
	h.remember(key, spec, up, err)
	if err != nil || len(h.svc.keyReuse) > 0 {
		t.Fatalf("retry after a failure (%v): %v, key reuse %v", first, err, h.svc.keyReuse)
	}
	if !sameLines(h.svc.lines, lineSet(spec.Lines)) {
		t.Fatalf("after the retry the cart holds %v, want %v", h.svc.lines, lineSet(spec.Lines))
	}
	seen := map[string]bool{}
	for _, w := range h.svc.seenWrites {
		if seen[w] {
			t.Fatalf("the retry executed %q twice", w)
		}
		seen[w] = true
	}
	if first != nil {
		h.cov.ran("crash:recovered")
	}
}

// outside changes the cart behind the BFF's back (another page, another agent).
func (h *rcmHarness) outside(t *rapid.T) {
	id := rapid.SampledFrom([]string{"p1", "p2", "p9"}).Draw(t, "id")
	if rapid.Bool().Draw(t, "add") {
		h.svc.lines[id] = rapid.IntRange(1, 99).Draw(t, "qty")
	} else {
		delete(h.svc.lines, id)
	}
	h.svc.touch()
	h.svc.version++
}

func (h *rcmHarness) toggleOutage(*rapid.T) { h.svc.quoteDown = !h.svc.quoteDown }

func (h *rcmHarness) closeCart(t *rapid.T) {
	if rapid.IntRange(0, 5).Draw(t, "close") == 0 {
		h.svc.state = "CHECKED_OUT"
	}
}

func (h *rcmHarness) check(t *rapid.T) {
	if len(h.svc.lines) > composition.MaxCartLines {
		t.Fatalf("%d lines", len(h.svc.lines))
	}
	for id, q := range h.svc.lines {
		if q < 1 || q > composition.MaxLineQuantity || !composition.ValidID(id) {
			t.Fatalf("line %q x %d", id, q)
		}
	}
	if len(h.svc.keyReuse) > 0 {
		t.Fatalf("the BFF sent one Idempotency-Key with two different requests: %v", h.svc.keyReuse)
	}
}

// TestReplaceCartAgainstAStatefulCartProp: a model-based test of the replace-all update (update_cart) against an
// in-memory shopping-cart provider that enforces its own invariants and the idempotency contract. Whatever
// order the page, the provider outages, the crashes and a concurrent editor produce:
//   - an update leaves exactly the requested lines, destination and selections and a quote when one can exist;
//   - an invalid update is refused before any upstream call;
//   - a retry with the same key replays and executes nothing new, also after a crash half way;
//   - one Idempotency-Key never reaches the provider with two different requests.
func TestReplaceCartAgainstAStatefulCartProp(t *testing.T) { runRCMModel(t, nil) }

// TestReplaceCartAgainstAStatefulCartPropCoverage: every action ran, and an update was applied, refused for a
// closed cart, refused for a selection without a quote and refused as invalid; a failed quote was reported; a
// retry replayed and a crashed update was finished by its retry; the cart was quoted and fully selected.
func TestReplaceCartAgainstAStatefulCartPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runRCMModel(t, cov)
	cov.require(t, []string{"replace:applied", "replace:closed-cart", "replace:selection-without-quote",
		"replace:quote-failure-reported", "invalid:refused", "retry:replayed", "crash:recovered", "same:applied", "same:untouched"},
		"quoted", "all-selected")
}

func (h *rcmHarness) states() []string {
	var s []string
	if h.svc.quoted {
		s = append(s, "quoted")
	}
	if len(h.svc.selections) == 2 {
		s = append(s, "all-selected")
	}
	return s
}

func runRCMModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := newRCMHarness()
		h.cov = cov
		cov.repeat(t, map[string]func(*rapid.T){
			"replace":        h.replace,
			"replaceInvalid": h.replaceInvalid,
			"retry":          h.retry,
			"crashAndRetry":  h.crashAndRetry,
			"outside":        h.outside,
			"expireQuote":    h.expireQuote,
			"replaceSame":    h.replaceSame,
			"outage":         h.toggleOutage,
			"close":          h.closeCart,
		}, h.check, h.states)
	})
}
