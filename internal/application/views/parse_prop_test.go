package views

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func genMoney() *rapid.Generator[*Money] {
	return rapid.OneOf(rapid.Just[*Money](nil), rapid.Custom(func(t *rapid.T) *Money {
		return &Money{AmountMinor: rapid.Int64().Draw(t, "amount"), Currency: rapid.StringMatching(`[A-Z]{3}`).Draw(t, "currency")}
	}))
}

func genIDs() *rapid.Generator[string] { return rapid.StringMatching(`[a-z0-9-]{1,8}`) }

func intsOf(t *rapid.T, label string) []int {
	return rapid.SliceOfN(rapid.IntRange(0, 9), 0, 3).Draw(t, label)
}

func stringsOf(t *rapid.T, label string) []string {
	return rapid.SliceOfN(rapid.String(), 0, 3).Draw(t, label)
}

// TestParseProductRoundTripProp: a product the contract can express survives marshal and parse unchanged
// (lists stay arrays, prices and flags keep their values).
func TestParseProductRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := Product{
			CatalogItemID: genIDs().Draw(t, "id"), Title: rapid.String().Draw(t, "title"), Description: rapid.String().Draw(t, "description"),
			Bullets: stringsOf(t, "bullets"), CategoryID: rapid.String().Draw(t, "cat"), CategoryPath: stringsOf(t, "path"),
			EffectivePrice: genMoney().Draw(t, "eff"), ListPrice: genMoney().Draw(t, "list"), InStock: rapid.Bool().Draw(t, "stock"),
			Purchasable: rapid.Bool().Draw(t, "buy"), Hazmat: rapid.Bool().Draw(t, "hazmat"), Fragile: rapid.Bool().Draw(t, "fragile"),
		}
		body, _ := json.Marshal(p)
		got, err := ParseProduct(body)
		if err != nil || !reflect.DeepEqual(got, p) {
			t.Fatalf("round trip of %s:\n got %+v (%v)\nwant %+v", body, got, err, p)
		}
	})
}

// TestParseSearchRoundTripProp: a page of hits survives marshal and parse in the same order with its cursor.
func TestParseSearchRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		hit := rapid.Custom(func(t *rapid.T) ProductHit {
			return ProductHit{CatalogItemID: genIDs().Draw(t, "id"), Title: rapid.String().Draw(t, "title"), CategoryID: rapid.String().Draw(t, "cat"),
				EffectivePrice: genMoney().Draw(t, "price"), InStock: rapid.Bool().Draw(t, "stock"), Purchasable: rapid.Bool().Draw(t, "buy")}
		})
		want := SearchResult{Items: rapid.SliceOfN(hit, 0, 5).Draw(t, "items"), NextCursor: rapid.String().Draw(t, "cursor")}
		body, _ := json.Marshal(want)
		got, err := ParseSearch(body)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip of %s:\n got %+v (%v)\nwant %+v", body, got, err, want)
		}
	})
}

// cartWire is the shopping-cart answer a Cart came from.
func cartWire(c Cart) map[string]any {
	doc := map[string]any{
		"cartId": c.CartID, "state": c.State, "lines": c.Lines, "selections": c.Selections, "checkoutReadiness": c.Readiness,
		"version": c.Version, "estimate": c.Estimate, "destinationPostalPrefix": nil,
	}
	if c.DestinationPostalPrefix != "" {
		doc["destinationPostalPrefix"] = c.DestinationPostalPrefix
	}
	if c.QuotedAt != "" || len(c.DeliveryGroups) > 0 {
		doc["deliveryQuote"] = map[string]any{"quotedAt": c.QuotedAt, "groups": c.DeliveryGroups}
	}
	return doc
}

func genCart(t *rapid.T) Cart {
	line := rapid.Custom(func(t *rapid.T) Line {
		return Line{CatalogItemID: genIDs().Draw(t, "item"), Quantity: rapid.IntRange(1, 99).Draw(t, "qty")}
	})
	offer := rapid.Custom(func(t *rapid.T) Offer {
		return Offer{OfferID: genIDs().Draw(t, "offer"), Tier: rapid.SampledFrom([]string{"SAME_DAY", "STANDARD"}).Draw(t, "tier"),
			DeliverByEarliest: "2026-12-03", DeliverByLatest: "2026-12-04", ExpiresAt: "2026-12-02T18:00:00Z", CapacityBand: rapid.SampledFrom([]string{"", "TIGHT"}).Draw(t, "band")}
	})
	group := rapid.Custom(func(t *rapid.T) QuoteGroup {
		return QuoteGroup{GroupNo: rapid.IntRange(1, 4).Draw(t, "group"), LineNos: intsOf(t, "lineNos"), Offers: rapid.SliceOfN(offer, 0, 3).Draw(t, "offers")}
	})
	sel := rapid.Custom(func(t *rapid.T) Selection {
		return Selection{GroupNo: rapid.IntRange(1, 4).Draw(t, "selGroup"), OfferID: genIDs().Draw(t, "selOffer")}
	})
	var estimate *Estimate
	if rapid.Bool().Draw(t, "hasEstimate") {
		estimate = &Estimate{Currency: "USD", ItemsMinor: rapid.Int64().Draw(t, "items"), DeliveryMinor: rapid.Int64().Draw(t, "delivery"),
			TaxMinor: rapid.Int64().Draw(t, "tax"), TotalMinor: rapid.Int64().Draw(t, "total"), EstimateComplete: rapid.Bool().Draw(t, "complete")}
	}
	return Cart{
		CartID: genIDs().Draw(t, "cartId"), State: rapid.SampledFrom([]string{"OPEN", "CHECKED_OUT", ""}).Draw(t, "state"),
		Lines: rapid.SliceOfN(line, 0, 4).Draw(t, "lines"), DestinationPostalPrefix: rapid.SampledFrom([]string{"", "787"}).Draw(t, "dest"),
		Selections: rapid.SliceOfN(sel, 0, 3).Draw(t, "selections"), DeliveryGroups: rapid.SliceOfN(group, 0, 3).Draw(t, "groups"),
		QuotedAt: rapid.SampledFrom([]string{"", "2026-12-02T10:00:00Z"}).Draw(t, "quotedAt"), Estimate: estimate,
		Readiness: Readiness{Ready: rapid.Bool().Draw(t, "ready"), AllGroupsSelected: rapid.Bool().Draw(t, "all"), NoOfferExpired: rapid.Bool().Draw(t, "noexp")},
		Version:   rapid.Int64().Draw(t, "version"),
	}
}

// TestParseCartRoundTripProp: a cart the shopping-cart contract can express survives its wire form: the
// quote, selections, estimate and readiness come back as they were and the destination prefix maps null to "".
func TestParseCartRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		want := genCart(t)
		body, _ := json.Marshal(cartWire(want))
		got, err := ParseCart(body)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip of %s:\n got %+v (%v)\nwant %+v", body, got, err, want)
		}
		if got.HasQuote() != (len(want.DeliveryGroups) > 0) {
			t.Fatalf("HasQuote = %v with %d groups", got.HasQuote(), len(want.DeliveryGroups))
		}
	})
}

// orderWire is the composed order document an Order came from: the order with its tracking and totals members.
func orderWire(o Order) map[string]any {
	groups := make([]map[string]any, len(o.Groups))
	tracking := make([]map[string]any, 0, len(o.Groups))
	for i, g := range o.Groups {
		groups[i] = map[string]any{"groupNo": g.GroupNo, "tier": g.Tier, "status": g.Status, "shipBy": g.ShipBy, "deliverByEarliest": g.DeliverByEarliest,
			"deliverByLatest": g.DeliverByLatest, "timeZone": g.TimeZone, "lineNos": g.LineNos}
		packages := make([]map[string]any, 0, len(g.TrackingNumbers))
		for _, n := range g.TrackingNumbers {
			packages = append(packages, map[string]any{"trackingNumber": n})
		}
		tracking = append(tracking, map[string]any{"groupNo": g.GroupNo, "promiseVerdict": g.PromiseVerdict, "atRiskReason": g.AtRiskReason, "shippedAt": g.ShippedAt, "packages": packages})
	}
	doc := map[string]any{"orderId": o.OrderID, "status": o.Status, "destinationPostalPrefix": o.DestinationPostalPrefix, "placedAt": o.PlacedAt,
		"lines": o.Lines, "groups": groups, "tracking": map[string]any{"groups": tracking}}
	if o.Totals != nil {
		doc["totals"] = o.Totals
	}
	return doc
}

func genOrder(t *rapid.T) Order {
	line := rapid.Custom(func(t *rapid.T) OrderLine {
		return OrderLine{LineNo: rapid.IntRange(1, 5).Draw(t, "lineNo"), CatalogItemID: genIDs().Draw(t, "item"), Quantity: rapid.IntRange(1, 9).Draw(t, "qty")}
	})
	group := rapid.Custom(func(t *rapid.T) OrderGroup {
		return OrderGroup{GroupNo: 0, Tier: rapid.SampledFrom([]string{"", "STANDARD"}).Draw(t, "tier"), Status: rapid.SampledFrom([]string{"PLACED", "SHIPPED"}).Draw(t, "status"),
			ShipBy: rapid.SampledFrom([]string{"", "2026-12-03T10:00:00Z"}).Draw(t, "shipBy"), DeliverByEarliest: "2026-12-04", DeliverByLatest: "2026-12-05",
			TimeZone: rapid.SampledFrom([]string{"", "America/Chicago"}).Draw(t, "tz"), LineNos: intsOf(t, "lineNos"),
			PromiseVerdict: rapid.SampledFrom([]string{"", "ON_TRACK", "AT_RISK"}).Draw(t, "verdict"), AtRiskReason: rapid.SampledFrom([]string{"", "WEATHER"}).Draw(t, "reason"),
			ShippedAt: rapid.SampledFrom([]string{"", "2026-12-03T12:00:00Z"}).Draw(t, "shippedAt"), TrackingNumbers: rapid.SliceOfN(rapid.StringMatching(`[A-Z0-9]{4,10}`), 0, 3).Draw(t, "tracking")}
	})
	groups := rapid.SliceOfN(group, 0, 4).Draw(t, "groups")
	for i := range groups {
		groups[i].GroupNo = i + 1 // each group number once, so each group has its own tracking
	}
	o := Order{OrderID: genIDs().Draw(t, "orderId"), Status: rapid.SampledFrom([]string{"PLACED", "SHIPPED", "CANCELLED"}).Draw(t, "ostatus"),
		DestinationPostalPrefix: rapid.SampledFrom([]string{"", "787"}).Draw(t, "dest"), PlacedAt: rapid.SampledFrom([]string{"", "2026-12-01T09:00:00Z"}).Draw(t, "placed"),
		Lines: rapid.SliceOfN(line, 0, 4).Draw(t, "lines"), Groups: groups}
	if rapid.Bool().Draw(t, "totals") {
		o.Totals = &OrderTotals{CheckoutID: genIDs().Draw(t, "checkout"), Currency: "USD", TotalMinor: rapid.Int64().Draw(t, "total")}
	}
	return o
}

// TestParseOrderRoundTripProp: the order and its tracking, composed upstream as two members of one document,
// come back as one view: each group gets the verdict, shipment time and tracking numbers of the tracking group
// with its own number, and only those.
func TestParseOrderRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		want := genOrder(t)
		body, _ := json.Marshal(orderWire(want))
		got, err := ParseOrder(body)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip of %s:\n got %+v (%v)\nwant %+v", body, got, err, want)
		}
	})
}

// TestParseEstimateTakesTheFirstItemProp: of a batch estimate only the first item's options and constraints are
// read, in order; the destination and time come from the batch.
func TestParseEstimateTakesTheFirstItemProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		option := rapid.Custom(func(t *rapid.T) map[string]any {
			return map[string]any{"tier": rapid.SampledFrom([]string{"SAME_DAY", "STANDARD"}).Draw(t, "tier"),
				"window": map[string]any{"start": "2026-12-03T14:00:00Z", "end": "2026-12-04T02:00:00Z", "timeZone": rapid.SampledFrom([]string{"", "UTC"}).Draw(t, "tz")},
				"basis":  rapid.String().Draw(t, "basis")}
		})
		item := rapid.Custom(func(t *rapid.T) map[string]any {
			return map[string]any{"options": rapid.SliceOfN(option, 0, 3).Draw(t, "options"),
				"constraints": rapid.SliceOfN(rapid.Custom(func(t *rapid.T) EstimateConstraint {
					return EstimateConstraint{Tier: rapid.SampledFrom([]string{"", "SAME_DAY"}).Draw(t, "ctier"), Code: genIDs().Draw(t, "code")}
				}), 0, 2).Draw(t, "constraints")}
		})
		items := rapid.SliceOfN(item, 1, 3).Draw(t, "items")
		doc := map[string]any{"computedAt": "2026-12-02T10:00:00Z", "destinationPostalPrefix": "787", "estimates": items}
		body, _ := json.Marshal(doc)
		got, err := ParseEstimate(body)
		if err != nil || got.DestinationPostalPrefix != "787" || got.ComputedAt != "2026-12-02T10:00:00Z" {
			t.Fatalf("ParseEstimate(%s) = %+v, %v", body, got, err)
		}
		first := items[0]["options"].([]map[string]any)
		if len(got.Options) != len(first) || len(got.Constraints) != len(items[0]["constraints"].([]EstimateConstraint)) {
			t.Fatalf("took %d options and %d constraints, the first item has %d and %d", len(got.Options), len(got.Constraints), len(first), len(items[0]["constraints"].([]EstimateConstraint)))
		}
		for i, o := range first {
			w := o["window"].(map[string]any)
			if got.Options[i].Tier != o["tier"] || got.Options[i].WindowStart != w["start"] || got.Options[i].WindowEnd != w["end"] || got.Options[i].TimeZone != w["timeZone"] || got.Options[i].Basis != o["basis"] {
				t.Fatalf("option %d = %+v, want %v", i, got.Options[i], o)
			}
		}
	})
}

const secretMarker = "SECRET-SHOPPER-DATA"

// seed walks a decoded document and adds a secret member to every object, so a parser that copies an
// unlisted field anywhere in the tree shows it.
func seed(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			x[k] = seed(child)
		}
		x["shopperId"] = secretMarker
		x["address"] = map[string]any{"line1": secretMarker}
		return x
	case []any:
		for i, child := range x {
			x[i] = seed(child)
		}
		return x
	}
	return v
}

// TestParsersNeverLeakAnUnnamedFieldProp: a shopper id or a saved address added at any depth of an upstream
// answer changes nothing in the view and is absent from its JSON (the safe shape is the default).
func TestParsersNeverLeakAnUnnamedFieldProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cart := cartWire(genCart(t))
		order := orderWire(genOrder(t))
		for name, doc := range map[string]map[string]any{"cart": cart, "order": order} {
			plain, _ := json.Marshal(doc)
			var generic any
			dec := json.NewDecoder(strings.NewReader(string(plain)))
			dec.UseNumber() // int64 values must not pass through float64
			if err := dec.Decode(&generic); err != nil {
				t.Fatal(err)
			}
			seeded, _ := json.Marshal(seed(generic))
			a, errA := parsers[name](plain)
			b, errB := parsers[name](seeded)
			if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
				t.Fatalf("%s: seeding changed the view (%v, %v)\n%s", name, errA, errB, seeded)
			}
			if out, _ := json.Marshal(b); strings.Contains(string(out), secretMarker) {
				t.Fatalf("%s: %s leaked into %s", name, secretMarker, out)
			}
		}
	})
}
