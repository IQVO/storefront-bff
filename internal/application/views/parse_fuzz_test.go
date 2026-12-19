package views

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// parsers is every upstream-answer parser of the package.
var parsers = map[string]func([]byte) (any, error){
	"search":   func(b []byte) (any, error) { return ParseSearch(b) },
	"product":  func(b []byte) (any, error) { return ParseProduct(b) },
	"estimate": func(b []byte) (any, error) { return ParseEstimate(b) },
	"order":    func(b []byte) (any, error) { return ParseOrder(b) },
	"cart":     func(b []byte) (any, error) { return ParseCart(b) },
}

// FuzzParseUpstreamAnswers: whatever bytes an upstream answers with, no parser panics; each returns either
// ErrMalformed or a view that marshals to JSON and keeps the contract that lists are arrays, never null.
func FuzzParseUpstreamAnswers(f *testing.F) {
	for _, s := range []string{
		``, `null`, `[]`, `{}`, `"x"`, `{"items":null}`, `{"items":[]}`, `{"items":[null]}`, `{"items":[{"catalogItemId":"p","effectivePrice":{"amountMinor":1e30}}]}`,
		`{"catalogItemId":"p","bullets":null,"categoryPath":null}`, `{"estimates":[{"options":[{"window":null}]}]}`, `{"estimates":[null]}`,
		`{"orderId":"o","groups":[{"groupNo":1}],"tracking":{"groups":[{"groupNo":1,"packages":[{"trackingNumber":"t"},null]}]}}`,
		`{"cartId":"c","deliveryQuote":{"groups":[{"offers":null,"lineNos":null}]},"destinationPostalPrefix":null}`,
		`{"cartId":"c","version":1.5}`, `{"cartId":"c","lines":[{"quantity":"x"}]}`, "\xff\xfe", `{"cartId":"c"}garbage`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		for name, parse := range parsers {
			v, err := parse(body)
			if err != nil {
				if !errors.Is(err, ErrMalformed) {
					t.Fatalf("%s: error %v is not ErrMalformed", name, err)
				}
				continue
			}
			if _, err := json.Marshal(v); err != nil {
				t.Fatalf("%s: the view does not marshal: %v", name, err)
			}
			if nulls := nullLists(v); nulls != "" {
				t.Fatalf("%s: %s is null, the contract says an array", name, nulls)
			}
		}
	})
}

// nullLists names the first list of a parsed view that is nil (it would marshal as null instead of []).
func nullLists(v any) string {
	switch x := v.(type) {
	case SearchResult:
		if x.Items == nil {
			return "items"
		}
	case Product:
		if x.Bullets == nil || x.CategoryPath == nil {
			return "bullets or categoryPath"
		}
	case DeliveryEstimate:
		if x.Options == nil || x.Constraints == nil {
			return "options or constraints"
		}
	case Order:
		return nullOrderLists(x)
	case Cart:
		return nullCartLists(x)
	}
	return ""
}

func nullOrderLists(o Order) string {
	if o.Lines == nil || o.Groups == nil {
		return "lines or groups"
	}
	for _, g := range o.Groups {
		if g.LineNos == nil || g.TrackingNumbers == nil {
			return "lineNos or trackingNumbers"
		}
	}
	return ""
}

func nullCartLists(c Cart) string {
	if c.Lines == nil || c.Selections == nil || c.DeliveryGroups == nil {
		return "lines, selections or deliveryGroups"
	}
	for _, g := range c.DeliveryGroups {
		if g.LineNos == nil || g.Offers == nil {
			return "lineNos or offers"
		}
	}
	return ""
}

// FuzzParsersIgnoreUnknownFields: a field the parser does not name never reaches the view, whatever JSON the
// extra field holds: adding a secret member at the top of any accepted answer leaves the view unchanged and
// absent from its JSON.
func FuzzParsersIgnoreUnknownFields(f *testing.F) {
	f.Add([]byte(`{"cartId":"c","state":"OPEN"}`), `"x"`)
	f.Add([]byte(`{"orderId":"o"}`), `{"deep":[1,2,{"a":null}]}`)
	f.Add([]byte(`{"catalogItemId":"p"}`), `[]`)
	f.Add([]byte(`{"items":[]}`), `null`)
	f.Add([]byte(`{"estimates":[{}]}`), `1e999`)
	const secret = "shopperSecretField"
	f.Fuzz(func(t *testing.T, body []byte, extra string) {
		var doc map[string]json.RawMessage
		if json.Unmarshal(body, &doc) != nil || doc == nil || !json.Valid([]byte(extra)) {
			return
		}
		if _, dup := doc[secret]; dup {
			return
		}
		doc[secret] = json.RawMessage(extra)
		with, err := json.Marshal(doc)
		if err != nil {
			return
		}
		delete(doc, secret)
		without, _ := json.Marshal(doc)
		for name, parse := range parsers {
			a, errA := parse(without)
			b, errB := parse(with)
			if (errA == nil) != (errB == nil) || !reflect.DeepEqual(a, b) {
				t.Fatalf("%s: an unknown member changed the outcome: %v/%v", name, errA, errB)
			}
			if out, _ := json.Marshal(b); strings.Contains(string(out), secret) {
				t.Fatalf("%s: the unknown member reached the view: %s", name, out)
			}
		}
	})
}
