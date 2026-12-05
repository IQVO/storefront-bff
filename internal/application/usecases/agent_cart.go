package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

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
