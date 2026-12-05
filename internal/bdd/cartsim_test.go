package bdd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// cartSim is a scripted shopping-cart service with memory: just enough of its
// contract (shopping-cart.openapi.yaml) for a journey that builds a cart over
// several calls. Carts are created sequentially (cart-1, cart-2 ...), a quote
// offers NEXT_DAY and STANDARD, an Idempotency-Key is stored with the request
// it first carried (the same request replays, another is 409
// idempotency-key-reused) and the cart's own JSON carries a shopperId the
// agent surface must never relay.
type cartSim struct {
	mu    sync.Mutex
	carts map[string]*simCart
	seq   int
	keys  map[string]simStored
}

type simStored struct {
	fingerprint string
	reply       composition.Reply
}

type simCart struct {
	id      string
	state   string
	lines   []map[string]any
	dest    string
	quoted  bool
	selects map[int]string
	version int
}

func newCartSim() *cartSim {
	return &cartSim{carts: map[string]*simCart{}, keys: map[string]simStored{}}
}

func jsonReply(status int, v any) composition.Reply {
	b, _ := json.Marshal(v)
	return composition.Reply{Status: status, ContentType: "application/json", Body: b}
}

func problemReply(status int, slug, title string) composition.Reply {
	b, _ := json.Marshal(map[string]any{"type": "/problems/" + slug, "title": title, "status": status})
	return composition.Reply{Status: status, ContentType: "application/problem+json", Body: b}
}

// do answers one shopping-cart call.
func (s *cartSim) do(c composition.Call) composition.Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Method != http.MethodGet && c.IdempotencyKey != "" {
		fp := c.Method + " " + c.Path + " " + string(c.Body)
		if st, seen := s.keys[c.IdempotencyKey]; seen {
			if st.fingerprint != fp {
				return problemReply(http.StatusConflict, "idempotency-key-reused", "Idempotency-Key reused with another request")
			}
			r := st.reply
			r.Replayed = true
			return r
		}
		r := s.route(c)
		if r.OK() {
			s.keys[c.IdempotencyKey] = simStored{fingerprint: fp, reply: r}
		}
		return r
	}
	return s.route(c)
}

func (s *cartSim) route(c composition.Call) composition.Reply {
	segs := strings.Split(strings.Trim(c.Path, "/"), "/")
	if len(segs) == 1 && c.Method == http.MethodPost {
		s.seq++
		cart := &simCart{id: fmt.Sprintf("cart-%d", s.seq), state: "OPEN", selects: map[int]string{}, version: 1}
		s.carts[cart.id] = cart
		return jsonReply(http.StatusCreated, s.view(cart))
	}
	if len(segs) < 2 {
		return problemReply(http.StatusNotFound, "not-found", "No such cart route")
	}
	cart, ok := s.carts[segs[1]]
	if !ok {
		return problemReply(http.StatusNotFound, "not-found", "Cart not found")
	}
	handler, ok := simRoutes[c.Method+" "+routeShape(segs[2:])]
	if !ok {
		return problemReply(http.StatusNotFound, "not-found", "No such cart route")
	}
	if c.Method != http.MethodGet {
		cart.version++
	}
	if refusal := handler(cart, segs[2:], c.Body); refusal != nil {
		return *refusal
	}
	return jsonReply(http.StatusOK, s.view(cart))
}

// routeShape names the part of a cart path after the id: "" (the cart itself),
// "lines", "lines/{}" or the action segment.
func routeShape(rest []string) string {
	if len(rest) == 2 && rest[0] == "lines" {
		return "lines/{}"
	}
	return strings.Join(rest, "/")
}

// simRoutes are the cart routes the agent surface uses; a handler returns a
// refusal or nil.
var simRoutes = map[string]func(*simCart, []string, []byte) *composition.Reply{
	"GET ":                   func(*simCart, []string, []byte) *composition.Reply { return nil },
	"POST lines":             (*simCart).postLine,
	"PUT lines/{}":           (*simCart).putLine,
	"DELETE lines/{}":        (*simCart).deleteLine,
	"PUT destination":        (*simCart).putDestination,
	"POST delivery-quotes":   (*simCart).postQuote,
	"PUT delivery-selection": (*simCart).putSelection,
}

func refuse(status int, slug, title string) *composition.Reply {
	r := problemReply(status, slug, title)
	return &r
}

func (c *simCart) postLine(_ []string, body []byte) *composition.Reply {
	var in struct {
		CatalogItemID string `json:"catalogItemId"`
		Quantity      int    `json:"quantity"`
	}
	_ = json.Unmarshal(body, &in)
	c.addLine(in.CatalogItemID, in.Quantity)
	c.invalidateQuote()
	return nil
}

func (c *simCart) putLine(rest []string, body []byte) *composition.Reply {
	var in struct {
		Quantity int `json:"quantity"`
	}
	_ = json.Unmarshal(body, &in)
	c.setLine(rest[1], in.Quantity)
	c.invalidateQuote()
	return nil
}

func (c *simCart) deleteLine(rest []string, _ []byte) *composition.Reply {
	c.removeLine(rest[1])
	c.invalidateQuote()
	return nil
}

func (c *simCart) putDestination(_ []string, body []byte) *composition.Reply {
	var in struct {
		Prefix string `json:"destinationPostalPrefix"`
	}
	_ = json.Unmarshal(body, &in)
	c.dest = in.Prefix
	c.invalidateQuote()
	return nil
}

func (c *simCart) postQuote(_ []string, _ []byte) *composition.Reply {
	if len(c.lines) == 0 || c.dest == "" {
		return refuse(http.StatusUnprocessableEntity, "validation-failed", "A quote needs lines and a destination")
	}
	c.quoted, c.selects = true, map[int]string{}
	return nil
}

func (c *simCart) putSelection(_ []string, body []byte) *composition.Reply {
	var in struct {
		GroupNo int    `json:"groupNo"`
		OfferID string `json:"offerId"`
	}
	_ = json.Unmarshal(body, &in)
	if !c.quoted || in.GroupNo != 1 || (in.OfferID != "of-nd" && in.OfferID != "of-std") {
		return refuse(http.StatusUnprocessableEntity, "validation-failed", "Unknown offer")
	}
	c.selects[in.GroupNo] = in.OfferID
	return nil
}

func (c *simCart) addLine(id string, qty int) {
	for _, l := range c.lines {
		if l["catalogItemId"] == id {
			l["quantity"] = l["quantity"].(int) + qty
			return
		}
	}
	c.lines = append(c.lines, map[string]any{"catalogItemId": id, "quantity": qty})
}

func (c *simCart) setLine(id string, qty int) {
	for _, l := range c.lines {
		if l["catalogItemId"] == id {
			l["quantity"] = qty
		}
	}
}

func (c *simCart) removeLine(id string) {
	kept := c.lines[:0]
	for _, l := range c.lines {
		if l["catalogItemId"] != id {
			kept = append(kept, l)
		}
	}
	c.lines = kept
}

func (c *simCart) invalidateQuote() { c.quoted, c.selects = false, map[int]string{} }

func (s *cartSim) view(c *simCart) map[string]any {
	lines := c.lines
	if lines == nil {
		lines = []map[string]any{}
	}
	selections := []map[string]any{}
	var groups []int
	for g := range c.selects {
		groups = append(groups, g)
	}
	sort.Ints(groups)
	for _, g := range groups {
		selections = append(selections, map[string]any{"groupNo": g, "offerId": c.selects[g]})
	}
	v := map[string]any{
		"cartId": c.id, "shopperId": "shopper-hidden", "state": c.state, "lines": lines, "selections": selections,
		"destinationPostalPrefix": nil, "version": c.version,
		"estimate":          map[string]any{"currency": "USD", "itemsMinor": 1999, "deliveryMinor": 0, "taxMinor": 0, "totalMinor": 1999, "estimateComplete": c.quoted},
		"checkoutReadiness": map[string]any{"ready": c.quoted && len(c.selects) == 1, "allGroupsSelected": c.quoted && len(c.selects) == 1, "noOfferExpired": true},
	}
	if c.dest != "" {
		v["destinationPostalPrefix"] = c.dest
	}
	if c.quoted {
		lineNos := []int{}
		for i := range c.lines {
			lineNos = append(lineNos, i+1)
		}
		v["deliveryQuote"] = map[string]any{
			"quotedAt": "2026-12-02T10:00:00Z", "unavailableTiers": []string{}, "unavailable": []any{},
			"groups": []map[string]any{{"groupNo": 1, "lineNos": lineNos, "offers": []map[string]any{
				{"offerId": "of-std", "groupNo": 1, "tier": "STANDARD", "deliverByEarliest": "2099-12-05", "deliverByLatest": "2099-12-07", "expiresAt": "2099-01-01T00:00:00Z"},
				{"offerId": "of-nd", "groupNo": 1, "tier": "NEXT_DAY", "deliverByEarliest": "2099-12-03", "deliverByLatest": "2099-12-04", "expiresAt": "2099-01-01T00:00:00Z", "capacityBand": "TIGHT"},
			}}},
		}
	}
	return v
}
