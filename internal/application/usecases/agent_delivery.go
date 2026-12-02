package usecases

import (
	"context"
	"encoding/json"
	"time"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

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
