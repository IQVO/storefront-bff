package views

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseCartNamesEveryFieldItKeeps(t *testing.T) {
	body := `{"cartId":"c1","shopperId":"shopper-9","ownerEmail":"a@b.c","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":2,"note":"x"}],"destinationPostalPrefix":"787","selections":[{"groupNo":1,"offerId":"o1"}],
	"deliveryQuote":{"quotedAt":"2026-12-02T10:00:00Z","groups":[{"groupNo":1,"lineNos":[1],"offers":[{"offerId":"o1","groupNo":1,"tier":"NEXT_DAY","deliverByEarliest":"2026-12-03","deliverByLatest":"2026-12-04","expiresAt":"2026-12-02T18:00:00Z","capacityBand":"TIGHT"}]}]},
	"estimate":{"currency":"USD","itemsMinor":1,"deliveryMinor":2,"taxMinor":3,"totalMinor":6,"estimateComplete":true},"checkoutReadiness":{"ready":true,"allGroupsSelected":true,"noOfferExpired":true},"version":4}`
	c, err := ParseCart([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if c.CartID != "c1" || c.State != "OPEN" || c.Version != 4 || c.DestinationPostalPrefix != "787" || c.QuotedAt == "" || !c.HasQuote() ||
		c.Estimate.TotalMinor != 6 || !c.Readiness.Ready || c.Selections[0].OfferID != "o1" || c.DeliveryGroups[0].Offers[0].CapacityBand != "TIGHT" {
		t.Fatalf("cart = %+v", c)
	}
	out, _ := json.Marshal(c)
	for _, leak := range []string{"shopper", "Email", "owner", "note"} {
		if strings.Contains(string(out), leak) {
			t.Fatalf("view leaks %q: %s", leak, out)
		}
	}
}

func TestParseCartDefaultsAreNonNil(t *testing.T) {
	c, err := ParseCart([]byte(`{"cartId":"c1","state":"OPEN","destinationPostalPrefix":null,"deliveryQuote":{"groups":[{"groupNo":1}]}}`))
	if err != nil || c.Lines == nil || c.Selections == nil || c.DeliveryGroups[0].LineNos == nil || c.DeliveryGroups[0].Offers == nil || c.DestinationPostalPrefix != "" {
		t.Fatalf("cart = %+v err = %v", c, err)
	}
	if c.Estimate != nil {
		t.Fatalf("estimate = %+v", c.Estimate)
	}
	out, _ := json.Marshal(c)
	if strings.Contains(string(out), "null") {
		t.Fatalf("a null reached the wire: %s", out)
	}
}

func second[T any](_ T, err error) error { return err }

func TestParsersRejectMalformedDocuments(t *testing.T) {
	for name, err := range map[string]error{
		"cart not json":     second(ParseCart([]byte(`x`))),
		"cart no id":        second(ParseCart([]byte(`{}`))),
		"search not json":   second(ParseSearch([]byte(`x`))),
		"search no items":   second(ParseSearch([]byte(`{}`))),
		"product not json":  second(ParseProduct([]byte(`x`))),
		"product no id":     second(ParseProduct([]byte(`{}`))),
		"estimate not json": second(ParseEstimate([]byte(`x`))),
		"estimate no entry": second(ParseEstimate([]byte(`{"estimates":[]}`))),
		"order not json":    second(ParseOrder([]byte(`x`))),
		"order no id":       second(ParseOrder([]byte(`{}`))),
	} {
		if !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestParseSearch(t *testing.T) {
	s, err := ParseSearch([]byte(`{"items":[{"catalogItemId":"p1","title":"T","categoryId":"c","effectivePrice":{"amountMinor":5,"currency":"USD"},"inStock":true,"purchasable":true,"sellerId":"x"}]}`))
	if err != nil || len(s.Items) != 1 || s.Items[0].CategoryID != "c" || !s.Items[0].InStock || s.NextCursor != "" {
		t.Fatalf("search = %+v err = %v", s, err)
	}
	empty, err := ParseSearch([]byte(`{"items":[]}`))
	if err != nil || empty.Items == nil {
		t.Fatalf("empty search = %+v err = %v", empty, err)
	}
}

func TestParseProduct(t *testing.T) {
	p, err := ParseProduct([]byte(`{"catalogItemId":"p1","title":"T","description":"d","bullets":["b"],"categoryPath":["a","b"],"hazmat":true}`))
	if err != nil || p.Description != "d" || !p.Hazmat || !reflect.DeepEqual(p.CategoryPath, []string{"a", "b"}) {
		t.Fatalf("product = %+v err = %v", p, err)
	}
	bare, _ := ParseProduct([]byte(`{"catalogItemId":"p1"}`))
	if bare.Bullets == nil || bare.CategoryPath == nil {
		t.Fatalf("bare product = %+v", bare)
	}
}

func TestParseEstimateTakesTheFirstItem(t *testing.T) {
	e, err := ParseEstimate([]byte(`{"computedAt":"t","destinationPostalPrefix":"787","estimates":[{"options":[{"tier":"STANDARD","window":{"start":"a","end":"b"},"basis":"NOMINAL","orderByAt":"o","confidence":0.5}]},{"options":[]}]}`))
	if err != nil || e.DestinationPostalPrefix != "787" || len(e.Options) != 1 || e.Options[0].WindowEnd != "b" || *e.Options[0].Confidence != 0.5 || e.Constraints == nil {
		t.Fatalf("estimate = %+v err = %v", e, err)
	}
}

func TestParseOrderDropsTheShopperAndTheAddress(t *testing.T) {
	body := `{"orderId":"o1","shopperId":"s-secret","status":"SHIPPED","destinationPostalPrefix":"787","shipTo":{"line1":"1 Main"},"lines":[{"lineNo":1,"catalogItemId":"p1","quantity":1}],
	"groups":[{"groupNo":1,"tier":"NEXT_DAY","status":"SHIPPED","lineNos":[1]},{"groupNo":2,"status":"PLACED"}],
	"tracking":{"groups":[{"groupNo":1,"packages":[{"trackingNumber":"T1","destinationKind":"SHIP_TO"},{"trackingNumber":""}],"atRiskReason":"weather"}]},
	"totals":{"checkoutId":"k1","currency":"USD","totalMinor":9,"groups":[]}}`
	o, err := ParseOrder([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if o.Totals == nil || o.Totals.TotalMinor != 9 || !reflect.DeepEqual(o.Groups[0].TrackingNumbers, []string{"T1"}) || o.Groups[0].AtRiskReason != "weather" ||
		o.Groups[1].TrackingNumbers == nil || o.Groups[1].LineNos == nil {
		t.Fatalf("order = %+v", o)
	}
	out, _ := json.Marshal(o)
	for _, leak := range []string{"shopper", "shipTo", "Main", "SHIP_TO"} {
		if strings.Contains(string(out), leak) {
			t.Fatalf("view leaks %q: %s", leak, out)
		}
	}
	bare, _ := ParseOrder([]byte(`{"orderId":"o1"}`))
	if bare.Lines == nil || bare.Groups == nil || bare.Totals != nil {
		t.Fatalf("bare order = %+v", bare)
	}
}
