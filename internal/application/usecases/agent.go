package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// This file holds the use cases of the agent surface (the MCP adapter). Each
// one is built from the route use cases the REST edge calls (SearchProducts,
// GetCart, AddLine, ...), so the closed allowlist, the time budgets, the
// breaker below them and the Idempotency-Key minting are the very same code.
// What an agent gets back is a typed view (internal/application/views), never
// a relayed body: the cookie, the shopper and any address stay on the REST
// edge.

// RefusalError is an upstream answer that is not a success, reduced to what an
// agent may read: the problem's stable slug, its title and a bounded detail.
// It is an error so a use case can return it where it would return a view.
type RefusalError struct {
	Status int
	Slug   string
	Title  string
	Detail string
}

// stateOpen is the state of a cart that can still change and be checked out.
const stateOpen = "OPEN"

// Bodies of the cart commands the agent use cases send. Typed, so the wire
// names live in one place (the contract of shopping-cart).
type (
	quantityBody struct {
		Quantity int `json:"quantity"`
	}
	addLineBody struct {
		CatalogItemID string `json:"catalogItemId"`
		Quantity      int    `json:"quantity"`
	}
	destinationBody struct {
		Prefix string `json:"destinationPostalPrefix"`
	}
)

// maxProblemText bounds the title and detail copied out of an upstream problem.
const maxProblemText = 200

func (r *RefusalError) Error() string {
	if r.Detail != "" {
		return r.Slug + ": " + r.Detail
	}
	return r.Slug + ": " + r.Title
}

// refusalOf reads an upstream problem+json answer. An answer that is not a
// problem document still yields a refusal named after its status.
func refusalOf(reply composition.Reply) *RefusalError {
	var p struct {
		Type   string `json:"type"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(reply.Body, &p)
	slug := p.Type
	if i := strings.LastIndex(slug, "/"); i >= 0 {
		slug = slug[i+1:]
	}
	if slug == "" || len(slug) > 64 || strings.ContainsAny(slug, " \t\r\n:") {
		slug = "upstream-" + strconv.Itoa(reply.Status)
	}
	return &RefusalError{Status: reply.Status, Slug: slug, Title: cleanText(p.Title), Detail: cleanText(p.Detail)}
}

// cleanText keeps a problem's text short and on one line.
func cleanText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxProblemText {
		s = string(r[:maxProblemText])
	}
	return s
}

// mustBeOK turns a non-2xx reply into its RefusalError.
func mustBeOK(out Outcome) error {
	if out.Reply.OK() {
		return nil
	}
	return refusalOf(out.Reply)
}

func malformed(s composition.Service) error {
	return composition.UpstreamError(composition.ErrUpstreamUnavailable, s)
}

func toMessages(in []composition.Message) []views.Message {
	out := make([]views.Message, 0, len(in))
	for _, m := range in {
		out = append(out, views.Message{Type: m.Type, Code: m.Code, Text: m.Text})
	}
	return out
}

func requireKey(a Actor) error {
	if !composition.ValidClientKey(a.IdempotencyKey) {
		return composition.Invalid("idempotencyKey is required: 1 to 128 visible ASCII characters, new for each intended action and reused only to retry it")
	}
	return nil
}

// --- search and product ------------------------------------------------------------

// SearchParams are the filters of search_catalog. Zero values mean "not set".
type SearchParams struct {
	Query      string
	CategoryID string
	InStock    *bool
	PriceMin   *int64
	PriceMax   *int64
	Sort       string
	Limit      int
	Cursor     string
}

const (
	maxSearchText   = 200
	maxSearchLimit  = 50
	maxCursorLength = 512
)

// SearchCatalog relays GET /products with the validated filters.
func (g *Gateway) SearchCatalog(ctx context.Context, p SearchParams) (views.SearchResult, error) {
	q, err := p.query()
	if err != nil {
		return views.SearchResult{}, err
	}
	out, err := g.SearchProducts(ctx, q)
	if err != nil {
		return views.SearchResult{}, err
	}
	if err := mustBeOK(out); err != nil {
		return views.SearchResult{}, err
	}
	res, err := views.ParseSearch(out.Reply.Body)
	if err != nil {
		return views.SearchResult{}, malformed(composition.ProductDiscovery)
	}
	return res, nil
}

// query validates the filters and builds the upstream query string.
func (p SearchParams) query() (url.Values, error) {
	q := url.Values{}
	for _, f := range []struct {
		k, v string
		max  int
	}{{"q", p.Query, maxSearchText}, {"categoryId", p.CategoryID, 128}, {"sort", p.Sort, 32}, {"cursor", p.Cursor, maxCursorLength}} {
		if f.v == "" {
			continue
		}
		if len(f.v) > f.max || strings.ContainsRune(f.v, 0) {
			return nil, composition.Invalid(f.k + " is too long or malformed")
		}
		q.Set(f.k, f.v)
	}
	if p.InStock != nil {
		q.Set("inStock", strconv.FormatBool(*p.InStock))
	}
	for k, v := range map[string]*int64{"priceMin": p.PriceMin, "priceMax": p.PriceMax} {
		if v == nil {
			continue
		}
		if *v < 0 {
			return nil, composition.Invalid(k + " must not be negative")
		}
		q.Set(k, strconv.FormatInt(*v, 10))
	}
	if p.Limit != 0 {
		if p.Limit < 1 || p.Limit > maxSearchLimit {
			return nil, composition.Invalid(fmt.Sprintf("limit must be between 1 and %d", maxSearchLimit))
		}
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	return q, nil
}

// ProductForDestination reads a product (with its price) and, when a postal
// code is given, the advisory delivery estimate of one unit for that
// destination. The estimate is a query that stores nothing; when it cannot be
// had the product still answers, with a message saying so.
func (g *Gateway) ProductForDestination(ctx context.Context, productID, postalCode string) (views.ProductDetail, error) {
	if !composition.ValidID(productID) {
		return views.ProductDetail{}, composition.Invalid("product id is malformed")
	}
	prefix := ""
	if postalCode != "" {
		var ok bool
		if prefix, ok = composition.PostalPrefixOf(postalCode); !ok {
			return views.ProductDetail{}, composition.Invalid("postalCode needs at least three letters or digits")
		}
	}
	ctx, cancel := g.begin(ctx, composition.Query)
	defer cancel()
	out, err := g.GetProduct(ctx, productID)
	if err != nil {
		return views.ProductDetail{}, err
	}
	if err := mustBeOK(out); err != nil {
		return views.ProductDetail{}, err
	}
	product, err := views.ParseProduct(out.Reply.Body)
	if err != nil {
		return views.ProductDetail{}, malformed(composition.ProductDiscovery)
	}
	detail := views.ProductDetail{Product: product, Messages: []views.Message{}}
	if prefix == "" {
		return detail, nil
	}
	body, err := json.Marshal(deliveryEstimatesRequest{PostalPrefix: prefix, Items: []estimateItem{{CatalogItemID: productID, Quantity: 1}}})
	if err != nil {
		return views.ProductDetail{}, err
	}
	est, err := g.DeliveryEstimates(ctx, body)
	if err != nil && !isSoft(err) {
		return views.ProductDetail{}, err
	}
	if err == nil && est.Reply.OK() {
		if de, perr := views.ParseEstimate(est.Reply.Body); perr == nil {
			detail.Delivery = &de
			return detail, nil
		}
	}
	detail.Messages = append(detail.Messages, views.Message{Type: composition.MessageWarning, Code: "delivery-estimate-unavailable",
		Text: "The delivery estimate for this destination is unavailable right now; the product details are still current."})
	return detail, nil
}

// isSoft reports an upstream failure a composed answer can survive: the
// dependency is down or slow, which is not the caller's mistake. A cancelled
// context is not soft.
func isSoft(err error) bool {
	return errors.Is(err, composition.ErrUpstreamTimeout) || errors.Is(err, composition.ErrUpstreamUnavailable)
}

// --- cart ----------------------------------------------------------------------------

// ReadCart reads one cart as a view.
func (g *Gateway) ReadCart(ctx context.Context, cartID string) (views.Cart, error) {
	out, err := g.GetCart(ctx, cartID)
	if err != nil {
		return views.Cart{}, err
	}
	if err := mustBeOK(out); err != nil {
		return views.Cart{}, err
	}
	c, err := views.ParseCart(out.Reply.Body)
	if err != nil {
		return views.Cart{}, malformed(composition.ShoppingCart)
	}
	return c, nil
}

// OpenAnonymousCart creates an empty cart that no shopper owns (POST /carts
// with an empty body and no cookie state). The Idempotency-Key is the caller's.
func (g *Gateway) OpenAnonymousCart(ctx context.Context, a Actor) (views.Cart, error) {
	if err := requireKey(a); err != nil {
		return views.Cart{}, err
	}
	a.State = composition.State{}
	out, err := g.CreateCart(ctx, a, nil)
	if err != nil {
		return views.Cart{}, err
	}
	if err := mustBeOK(out); err != nil {
		return views.Cart{}, err
	}
	c, err := views.ParseCart(out.Reply.Body)
	if err != nil {
		return views.Cart{}, malformed(composition.ShoppingCart)
	}
	return c, nil
}

// Selection chooses one quoted delivery offer for a shipment group.
type Selection struct {
	GroupNo int    `json:"groupNo"`
	OfferID string `json:"offerId"`
}

// CartSpec is the desired state of a cart in a replace-all update: exactly
// these lines; the destination when a postal code is given; these delivery
// selections when any are given.
type CartSpec struct {
	Lines      []composition.Line
	PostalCode string
	Selections []Selection
}

func (s CartSpec) validate() (prefix string, err error) {
	if err := composition.ValidateLines(s.Lines); err != nil {
		return "", err
	}
	if s.PostalCode != "" {
		var ok bool
		if prefix, ok = composition.PostalPrefixOf(s.PostalCode); !ok {
			return "", composition.Invalid("postalCode needs at least three letters or digits")
		}
	}
	for _, sel := range s.Selections {
		if sel.GroupNo < 1 || !composition.ValidID(sel.OfferID) {
			return "", composition.Invalid("every delivery selection needs a groupNo of 1 or more and an offerId")
		}
	}
	return prefix, nil
}

func toLines(in []views.Line) []composition.Line {
	out := make([]composition.Line, 0, len(in))
	for _, l := range in {
		out = append(out, composition.Line{CatalogItemID: l.CatalogItemID, Quantity: l.Quantity})
	}
	return out
}

// ReplaceCart makes an open cart hold exactly spec.Lines (lines not listed are
// removed, quantities are set, new lines are added), sets the destination
// when a postal code is given, asks for a fresh delivery quote when the lines
// or the destination changed (or none exists), and then applies the delivery
// selections. Every step is one of the route use cases the REST edge uses,
// each keyed from the caller's Idempotency-Key and the route, so retrying the
// whole call with the same key replays what was done and continues with what
// was not. The whole call runs under the command budget; nothing is retried.
// A quote that cannot be had is reported as a message, not as a failure.
func (g *Gateway) ReplaceCart(ctx context.Context, a Actor, cartID string, spec CartSpec) (views.CartUpdate, error) {
	if !composition.ValidID(cartID) {
		return views.CartUpdate{}, composition.Invalid("cart id is malformed")
	}
	if err := requireKey(a); err != nil {
		return views.CartUpdate{}, err
	}
	prefix, err := spec.validate()
	if err != nil {
		return views.CartUpdate{}, err
	}
	a.State = composition.State{CartID: cartID}
	ctx, cancel := g.begin(ctx, composition.Command)
	defer cancel()

	cart, err := g.ReadCart(ctx, cartID)
	if err != nil {
		return views.CartUpdate{}, err
	}
	if cart.State != stateOpen {
		return views.CartUpdate{}, composition.Invalid("the cart is not open; create a new cart")
	}
	changed, err := g.applyLines(ctx, a, cartID, composition.DiffLines(toLines(cart.Lines), spec.Lines))
	if err != nil {
		return views.CartUpdate{}, err
	}
	destination, moved, err := g.applyDestination(ctx, a, cartID, cart.DestinationPostalPrefix, prefix)
	if err != nil {
		return views.CartUpdate{}, err
	}
	var msgs []composition.Message
	if len(spec.Lines) > 0 && destination != "" && (changed || moved || !cart.HasQuote()) {
		msgs = g.requote(ctx, a, cartID, msgs)
	}
	if err := g.applySelections(ctx, a, cartID, spec.Selections); err != nil {
		return views.CartUpdate{}, err
	}
	final, err := g.ReadCart(ctx, cartID)
	if err != nil {
		return views.CartUpdate{}, err
	}
	return views.CartUpdate{Cart: final, Messages: toMessages(msgs)}, nil
}

// applySelections chooses the given delivery offers, one step per group.
func (g *Gateway) applySelections(ctx context.Context, a Actor, cartID string, selections []Selection) error {
	for _, sel := range selections {
		body, _ := json.Marshal(sel)
		if err := g.step(g.SelectDelivery(ctx, a.sub("select", strconv.Itoa(sel.GroupNo)), cartID, body)); err != nil {
			return err
		}
	}
	return nil
}

// applyDestination sets the destination when the update names a different one
// and reports the destination the cart has afterwards.
func (g *Gateway) applyDestination(ctx context.Context, a Actor, cartID, current, wanted string) (destination string, moved bool, err error) {
	if wanted == "" || wanted == current {
		return current, false, nil
	}
	body, _ := json.Marshal(destinationBody{Prefix: wanted})
	if err := g.step(g.SetDestination(ctx, a, cartID, body)); err != nil {
		return current, false, err
	}
	return wanted, true, nil
}

// sub scopes the caller's Idempotency-Key to one step of a composite update.
// Several steps of one update share a route (every added line is a POST
// /carts/{id}/lines, every selection a PUT .../delivery-selection), and one
// key must never reach the same route with two bodies: the provider would
// answer 409 idempotency-key-reused to the second line of a perfectly valid
// update. The scoped key is still fully determined by the caller's key, so a
// retry of the same update replays exactly the steps that were done.
func (a Actor) sub(kind, id string) Actor {
	a.IdempotencyKey += "/" + kind + "/" + id
	return a
}

// step checks one write step: a transport or budget error and an upstream
// refusal both stop the update.
func (g *Gateway) step(out Outcome, err error) error {
	if err != nil {
		return err
	}
	return mustBeOK(out)
}

// applyLines performs the removals, quantity changes and additions of a diff,
// in that order, and reports whether any was needed.
func (g *Gateway) applyLines(ctx context.Context, a Actor, cartID string, ops composition.LineOps) (bool, error) {
	for _, id := range ops.Remove {
		if err := g.step(g.RemoveLine(ctx, a, cartID, id)); err != nil {
			return true, err
		}
	}
	for _, l := range ops.Set {
		body, _ := json.Marshal(quantityBody{Quantity: l.Quantity})
		if err := g.step(g.SetLineQuantity(ctx, a, cartID, l.CatalogItemID, body)); err != nil {
			return true, err
		}
	}
	for _, l := range ops.Add {
		body, _ := json.Marshal(addLineBody{CatalogItemID: l.CatalogItemID, Quantity: l.Quantity})
		if err := g.step(g.AddLine(ctx, a.sub("add", l.CatalogItemID), cartID, body)); err != nil {
			return true, err
		}
	}
	return !ops.Empty(), nil
}

// requote asks the cart for a fresh delivery quote. A refusal or an
// unreachable provider becomes a message so the edits already made are not
// hidden behind an error; a cancelled context still propagates through the
// next call.
func (g *Gateway) requote(ctx context.Context, a Actor, cartID string, msgs []composition.Message) []composition.Message {
	out, err := g.QuoteDelivery(ctx, a, cartID)
	if err == nil && out.Reply.OK() {
		return msgs
	}
	reason := "upstream-unavailable"
	switch {
	case err == nil:
		reason = refusalOf(out.Reply).Slug
	case errors.Is(err, composition.ErrUpstreamTimeout):
		reason = "gateway-timeout"
	}
	return append(msgs, composition.Message{Type: composition.MessageWarning, Code: "delivery-quote-failed",
		Text: "Delivery could not be quoted for this cart (" + reason + "); the cart changes were saved. Call update_cart again to retry."})
}

// --- delivery ranking -------------------------------------------------------------------

// RankDelivery ranks the quoted delivery offers of a cart, group by group,
// with the order decided by composition.RankOffers (earliest delivery day,
// then lowest delivery charge, ...). Offers that expired are listed apart and
// never recommended. It reads the cart and the current charge schedule and
// changes nothing.
func (g *Gateway) RankDelivery(ctx context.Context, cartID string) (views.DeliveryRanking, error) {
	if !composition.ValidID(cartID) {
		return views.DeliveryRanking{}, composition.Invalid("cart id is malformed")
	}
	ctx, cancel := g.begin(ctx, composition.Query)
	defer cancel()
	cart, err := g.ReadCart(ctx, cartID)
	if err != nil {
		return views.DeliveryRanking{}, err
	}
	res := views.DeliveryRanking{
		CartID: cart.CartID, DestinationPostalPrefix: cart.DestinationPostalPrefix, Basis: composition.RankingBasis,
		Groups: []views.GroupRanking{}, Messages: []views.Message{},
	}
	if !cart.HasQuote() {
		res.Messages = append(res.Messages, views.Message{Type: composition.MessageInfo, Code: "delivery-quote-required",
			Text: "The cart has no delivery quote to rank; call update_cart with lines and a postal code to request one."})
		return res, nil
	}
	charges := g.chargesByTier(ctx)
	if charges == nil {
		res.Messages = append(res.Messages, views.Message{Type: composition.MessageWarning, Code: "delivery-charges-unavailable",
			Text: "Delivery charges could not be read, so offers on the same day are ranked without them."})
	}
	selected := map[int]string{}
	for _, s := range cart.Selections {
		selected[s.GroupNo] = s.OfferID
	}
	now := g.now()
	for _, grp := range cart.DeliveryGroups {
		res.Groups = append(res.Groups, g.rankGroup(grp, charges, selected[grp.GroupNo], now))
	}
	return res, nil
}

func (g *Gateway) rankGroup(grp views.QuoteGroup, charges map[string]tierCharge, selectedOffer string, now time.Time) views.GroupRanking {
	out := views.GroupRanking{GroupNo: grp.GroupNo, LineNos: grp.LineNos, Ranked: []views.RankedOffer{}, ExpiredOfferIDs: []string{}}
	byID := map[string]views.Offer{}
	var live []composition.OfferCandidate
	for _, o := range grp.Offers {
		if expired(o.ExpiresAt, now) {
			out.ExpiredOfferIDs = append(out.ExpiredOfferIDs, o.OfferID)
			continue
		}
		byID[o.OfferID] = o
		c := composition.OfferCandidate{OfferID: o.OfferID, GroupNo: grp.GroupNo, Tier: o.Tier, EarliestDay: day(o.DeliverByEarliest), LatestDay: day(o.DeliverByLatest)}
		if tc, ok := charges[o.Tier]; ok {
			if m := money(tc.Charge); m != nil {
				c.ChargeMinor, c.ChargeKnown = m.AmountMinor, true
			}
		}
		live = append(live, c)
	}
	for _, r := range composition.RankOffers(live) {
		o := byID[r.OfferID]
		ro := views.RankedOffer{Rank: r.Rank, OfferID: o.OfferID, Tier: o.Tier, DeliverByEarliest: o.DeliverByEarliest,
			DeliverByLatest: o.DeliverByLatest, ExpiresAt: o.ExpiresAt, CapacityBand: o.CapacityBand, Selected: o.OfferID == selectedOffer}
		if tc, ok := charges[o.Tier]; ok {
			ro.Charge, ro.FreeOver = money(tc.Charge), money(tc.FreeOver)
		}
		out.Ranked = append(out.Ranked, ro)
	}
	if len(out.Ranked) > 0 {
		out.RecommendedOfferID = out.Ranked[0].OfferID
	}
	return out
}

// expired reports an offer whose expiry has passed; an expiry that does not
// parse counts as expired, so an unreadable offer is never recommended.
func expired(expiresAt string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339, expiresAt)
	return err != nil || !t.After(now)
}

// day keeps the calendar day of a date or date-time.
func day(s string) string {
	if len(s) > len("2006-01-02") {
		return s[:len("2006-01-02")]
	}
	return s
}

func money(raw json.RawMessage) *views.Money {
	if len(raw) == 0 {
		return nil
	}
	var m views.Money
	if json.Unmarshal(raw, &m) != nil || m.Currency == "" {
		return nil
	}
	return &m
}

// --- checkout preparation ----------------------------------------------------------------

// PrepareCheckout readies a cart for the shopper to review on the web
// storefront and says where. It refreshes the delivery quote when the cart
// has none or an offer expired (a keyed write on the cart), reads the cart's
// own readiness, and returns a status, messages and the continue URL under
// webBase. It never opens a checkout session and never places an order: the
// shopper signs in, picks an address and a payment method and confirms on the
// web page, so the approval is the shopper's own click.
func (g *Gateway) PrepareCheckout(ctx context.Context, a Actor, cartID, webBase string) (views.CheckoutPreparation, error) {
	if !composition.ValidID(cartID) {
		return views.CheckoutPreparation{}, composition.Invalid("cart id is malformed")
	}
	if err := requireKey(a); err != nil {
		return views.CheckoutPreparation{}, err
	}
	a.State = composition.State{CartID: cartID}
	ctx, cancel := g.begin(ctx, composition.Command)
	defer cancel()
	cart, err := g.ReadCart(ctx, cartID)
	if err != nil {
		return views.CheckoutPreparation{}, err
	}
	var extra []composition.Message
	needsQuote := cart.State == stateOpen && len(cart.Lines) > 0 && cart.DestinationPostalPrefix != "" &&
		(!cart.HasQuote() || !cart.Readiness.NoOfferExpired)
	if needsQuote {
		extra = g.requote(ctx, a, cartID, extra)
		if cart, err = g.ReadCart(ctx, cartID); err != nil {
			return views.CheckoutPreparation{}, err
		}
	}
	as := composition.AssessCheckout(composition.CartFacts{
		Open: cart.State == stateOpen, Lines: len(cart.Lines), DestinationSet: cart.DestinationPostalPrefix != "",
		QuoteIssued: cart.HasQuote(), AllGroupsSelected: cart.Readiness.AllGroupsSelected,
		NoOfferExpired: cart.Readiness.NoOfferExpired, Ready: cart.Readiness.Ready,
	})
	return views.CheckoutPreparation{
		CartID: cart.CartID, Status: as.Status, Messages: toMessages(append(as.Messages, extra...)),
		ContinueURL: composition.ContinueURL(webBase, as.Status, cart.CartID), Cart: cart,
	}, nil
}

// --- order status ---------------------------------------------------------------------------

// OrderStatus reads an order with its tracking. A checkout id the caller
// names (it is explicit here, where the REST edge reads it from the cookie)
// joins that checkout's binding totals when it placed this order.
func (g *Gateway) OrderStatus(ctx context.Context, orderID, checkoutID string) (views.Order, error) {
	if checkoutID != "" && !composition.ValidID(checkoutID) {
		return views.Order{}, composition.Invalid("checkout id is malformed")
	}
	out, err := g.GetOrder(ctx, Actor{State: composition.State{CheckoutID: checkoutID}}, orderID)
	if err != nil {
		return views.Order{}, err
	}
	if err := mustBeOK(out); err != nil {
		return views.Order{}, err
	}
	o, err := views.ParseOrder(out.Reply.Body)
	if err != nil {
		return views.Order{}, malformed(composition.CustomerOrdering)
	}
	return o, nil
}
