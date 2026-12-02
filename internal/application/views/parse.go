package views

import (
	"encoding/json"
)

type wireHit struct {
	CatalogItemID  string `json:"catalogItemId"`
	Title          string `json:"title"`
	CategoryID     string `json:"categoryId"`
	EffectivePrice *Money `json:"effectivePrice"`
	InStock        bool   `json:"inStock"`
	Purchasable    bool   `json:"purchasable"`
}

// ParseSearch builds a SearchResult from the product-discovery answer.
func ParseSearch(body []byte) (SearchResult, error) {
	var w struct {
		Items      []wireHit `json:"items"`
		NextCursor string    `json:"nextCursor"`
	}
	if err := json.Unmarshal(body, &w); err != nil || w.Items == nil {
		return SearchResult{}, ErrMalformed
	}
	out := SearchResult{Items: make([]ProductHit, 0, len(w.Items)), NextCursor: w.NextCursor}
	for _, h := range w.Items {
		out.Items = append(out.Items, ProductHit(h))
	}
	return out, nil
}

// ParseProduct builds a Product from the product-discovery answer.
func ParseProduct(body []byte) (Product, error) {
	var p Product
	if err := json.Unmarshal(body, &p); err != nil || p.CatalogItemID == "" {
		return Product{}, ErrMalformed
	}
	if p.Bullets == nil {
		p.Bullets = []string{}
	}
	if p.CategoryPath == nil {
		p.CategoryPath = []string{}
	}
	return p, nil
}

// ParseEstimate builds the delivery estimate of the FIRST item of a
// delivery-promise batch estimate (the agent surface asks for one).
func ParseEstimate(body []byte) (DeliveryEstimate, error) {
	var w struct {
		ComputedAt              string `json:"computedAt"`
		DestinationPostalPrefix string `json:"destinationPostalPrefix"`
		Estimates               []struct {
			Options []struct {
				Tier   string `json:"tier"`
				Window struct {
					Start    string `json:"start"`
					End      string `json:"end"`
					TimeZone string `json:"timeZone"`
				} `json:"window"`
				Basis        string   `json:"basis"`
				Confidence   *float64 `json:"confidence"`
				OrderByAt    string   `json:"orderByAt"`
				CapacityBand string   `json:"capacityBand"`
			} `json:"options"`
			Constraints []EstimateConstraint `json:"constraints"`
		} `json:"estimates"`
	}
	if err := json.Unmarshal(body, &w); err != nil || len(w.Estimates) == 0 {
		return DeliveryEstimate{}, ErrMalformed
	}
	first := w.Estimates[0]
	out := DeliveryEstimate{
		DestinationPostalPrefix: w.DestinationPostalPrefix, ComputedAt: w.ComputedAt,
		Options: make([]EstimateOption, 0, len(first.Options)), Constraints: first.Constraints,
	}
	for _, o := range first.Options {
		out.Options = append(out.Options, EstimateOption{
			Tier: o.Tier, WindowStart: o.Window.Start, WindowEnd: o.Window.End, TimeZone: o.Window.TimeZone,
			Basis: o.Basis, Confidence: o.Confidence, OrderByAt: o.OrderByAt, CapacityBand: o.CapacityBand,
		})
	}
	if out.Constraints == nil {
		out.Constraints = []EstimateConstraint{}
	}
	return out, nil
}

// OrderLine is one line of an order.
type OrderLine struct {
	LineNo        int    `json:"lineNo"`
	CatalogItemID string `json:"catalogItemId"`
	Quantity      int    `json:"quantity"`
}

// OrderGroup is one shipment group of an order with its promise window and
// the tracking numbers of its packages.
type OrderGroup struct {
	GroupNo           int      `json:"groupNo"`
	Tier              string   `json:"tier,omitempty"`
	Status            string   `json:"status"`
	ShipBy            string   `json:"shipBy,omitempty"`
	DeliverByEarliest string   `json:"deliverByEarliest,omitempty"`
	DeliverByLatest   string   `json:"deliverByLatest,omitempty"`
	TimeZone          string   `json:"timeZone,omitempty"`
	LineNos           []int    `json:"lineNos"`
	PromiseVerdict    string   `json:"promiseVerdict,omitempty"`
	AtRiskReason      string   `json:"atRiskReason,omitempty"`
	ShippedAt         string   `json:"shippedAt,omitempty"`
	TrackingNumbers   []string `json:"trackingNumbers"`
}

// OrderTotals are the binding totals of the checkout that placed the order,
// present only when the caller named that checkout.
type OrderTotals struct {
	CheckoutID string `json:"checkoutId"`
	Currency   string `json:"currency"`
	TotalMinor int64  `json:"totalMinor"`
}

// Order is the status of an order: state, lines, groups with tracking. The
// shopper and the delivery address are not part of it.
type Order struct {
	OrderID                 string       `json:"orderId"`
	Status                  string       `json:"status"`
	DestinationPostalPrefix string       `json:"destinationPostalPrefix,omitempty"`
	PlacedAt                string       `json:"placedAt,omitempty"`
	Lines                   []OrderLine  `json:"lines"`
	Groups                  []OrderGroup `json:"groups"`
	Totals                  *OrderTotals `json:"totals,omitempty"`
}

type wireTrackingGroup struct {
	GroupNo        int    `json:"groupNo"`
	PromiseVerdict string `json:"promiseVerdict"`
	AtRiskReason   string `json:"atRiskReason"`
	ShippedAt      string `json:"shippedAt"`
	Packages       []struct {
		TrackingNumber string `json:"trackingNumber"`
	} `json:"packages"`
}

// ParseOrder builds an Order from the composed order document: the
// customer-ordering order with its optional "tracking" and "totals" members
// (usecases.Gateway.GetOrder).
func ParseOrder(body []byte) (Order, error) {
	var w struct {
		OrderID                 string      `json:"orderId"`
		Status                  string      `json:"status"`
		DestinationPostalPrefix string      `json:"destinationPostalPrefix"`
		PlacedAt                string      `json:"placedAt"`
		Lines                   []OrderLine `json:"lines"`
		Groups                  []struct {
			GroupNo           int    `json:"groupNo"`
			Tier              string `json:"tier"`
			Status            string `json:"status"`
			ShipBy            string `json:"shipBy"`
			DeliverByEarliest string `json:"deliverByEarliest"`
			DeliverByLatest   string `json:"deliverByLatest"`
			TimeZone          string `json:"timeZone"`
			LineNos           []int  `json:"lineNos"`
		} `json:"groups"`
		Tracking *struct {
			Groups []wireTrackingGroup `json:"groups"`
		} `json:"tracking"`
		Totals *struct {
			CheckoutID string `json:"checkoutId"`
			Currency   string `json:"currency"`
			TotalMinor int64  `json:"totalMinor"`
		} `json:"totals"`
	}
	if err := json.Unmarshal(body, &w); err != nil || w.OrderID == "" {
		return Order{}, ErrMalformed
	}
	tracking := map[int]wireTrackingGroup{}
	if w.Tracking != nil {
		for _, g := range w.Tracking.Groups {
			tracking[g.GroupNo] = g
		}
	}
	o := Order{
		OrderID: w.OrderID, Status: w.Status, DestinationPostalPrefix: w.DestinationPostalPrefix, PlacedAt: w.PlacedAt,
		Lines: w.Lines, Groups: make([]OrderGroup, 0, len(w.Groups)),
	}
	if o.Lines == nil {
		o.Lines = []OrderLine{}
	}
	for _, g := range w.Groups {
		og := OrderGroup{
			GroupNo: g.GroupNo, Tier: g.Tier, Status: g.Status, ShipBy: g.ShipBy, DeliverByEarliest: g.DeliverByEarliest,
			DeliverByLatest: g.DeliverByLatest, TimeZone: g.TimeZone, LineNos: g.LineNos, TrackingNumbers: []string{},
		}
		if og.LineNos == nil {
			og.LineNos = []int{}
		}
		if t, ok := tracking[g.GroupNo]; ok {
			og.PromiseVerdict, og.AtRiskReason, og.ShippedAt = t.PromiseVerdict, t.AtRiskReason, t.ShippedAt
			for _, p := range t.Packages {
				if p.TrackingNumber != "" {
					og.TrackingNumbers = append(og.TrackingNumbers, p.TrackingNumber)
				}
			}
		}
		o.Groups = append(o.Groups, og)
	}
	if w.Totals != nil {
		t := OrderTotals(*w.Totals)
		o.Totals = &t
	}
	return o, nil
}
