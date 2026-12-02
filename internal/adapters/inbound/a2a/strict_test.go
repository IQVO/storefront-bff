package a2a_test

import (
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

func TestUnknownSkillIsAnsweredNotRaised(t *testing.T) {
	shop := &fakeShop{}
	w := newWire(t, shop)
	// Every purchase-shaped or shopper-shaped skill an agent might try is simply not offered.
	for _, skill := range []string{"complete_checkout", "place_order", "get_me", "create_cart", "update_cart", "get_order_status", "Find_Products_With_Delivery", "x"} {
		env, text := w.skill(t, skill, map[string]any{"cartId": "c"})
		wantProblem(t, env, 400, "unknown-skill")
		if env.Skill != skill || text == "" {
			t.Fatalf("skill %q: env %+v text %q", skill, env, text)
		}
	}
	if len(shop.calls) != 0 {
		t.Fatalf("a use case ran for an unknown skill: %v", shop.calls)
	}
}

func TestUnknownArgumentsAreRefusedNeverIgnored(t *testing.T) {
	shop := &fakeShop{}
	w := newWire(t, shop)
	for name, c := range map[string]struct {
		skill string
		args  map[string]any
	}{
		"a misspelled postal code":         {skillFind, map[string]any{"query": "k", "postalcodes": "787"}},
		"a shopper id on find":             {skillFind, map[string]any{"query": "k", "postalCode": "787", "shopperId": "s-1"}},
		"an address on find":               {skillFind, map[string]any{"query": "k", "postalCode": "787", "address": "1 Main St"}},
		"a cart on find":                   {skillFind, map[string]any{"query": "k", "postalCode": "787", "cartId": "c1"}},
		"a shopper id on prepare":          {skillPrepare, map[string]any{"cartId": "c", "idempotencyKey": "k", "shopperId": "s-1"}},
		"an address id on prepare":         {skillPrepare, map[string]any{"cartId": "c", "idempotencyKey": "k", "shipToAddressId": "a-1"}},
		"a payment token on prepare":       {skillPrepare, map[string]any{"cartId": "c", "idempotencyKey": "k", "paymentToken": "tok"}},
		"a query on prepare":               {skillPrepare, map[string]any{"cartId": "c", "idempotencyKey": "k", "query": "x"}},
		"a complete flag on prepare":       {skillPrepare, map[string]any{"cartId": "c", "idempotencyKey": "k", "complete": true}},
		"a wrong type":                     {skillFind, map[string]any{"query": 7, "postalCode": "787"}},
		"a fractional limit":               {skillFind, map[string]any{"query": "k", "postalCode": "787", "limit": 1.5}},
		"arguments that are not an object": {skillFind, nil},
	} {
		args := c.args
		var env wireEnvelope
		if args == nil {
			env, _ = w.call(t, a2a.NewDataPart(map[string]any{"skill": c.skill, "arguments": []any{"k"}}))
		} else {
			env, _ = w.skill(t, c.skill, args)
		}
		wantProblem(t, env, 400, "invalid-argument")
		if len(shop.calls) != 0 {
			t.Fatalf("%s: a use case ran: %v", name, shop.calls)
		}
	}
}

func TestMalformedSkillRequestsAreAnsweredInBand(t *testing.T) {
	shop := &fakeShop{}
	w := newWire(t, shop)
	for name, part := range map[string]*a2a.Part{
		"an unknown top-level field":   a2a.NewDataPart(map[string]any{"skill": skillFind, "arguments": map[string]any{}, "extra": 1}),
		"no skill":                     a2a.NewDataPart(map[string]any{"arguments": map[string]any{}}),
		"text that is not json":        a2a.NewTextPart("find me a kettle"),
		"trailing data after json":     a2a.NewTextPart(`{"skill":"find_products_with_delivery","arguments":{"query":"k","postalCode":"787"}} {"skill":"prepare_checkout"}`),
		"a stray closing brace":        a2a.NewTextPart(`{"skill":"find_products_with_delivery","arguments":{"query":"k","postalCode":"787"}}}`),
		"a json array":                 a2a.NewDataPart([]any{1}),
		"a skill that is not a string": a2a.NewDataPart(map[string]any{"skill": 5}),
	} {
		env, _ := w.call(t, part)
		wantProblem(t, env, 400, "malformed-skill-request")
		if name == "no skill" && env.Skill != "" {
			t.Fatalf("an answer without a skill names none: %+v", env)
		}
	}
	if len(shop.calls) != 0 {
		t.Fatalf("a use case ran: %v", shop.calls)
	}
}

func TestAPartThatIsNotJSONIsAnsweredInBand(t *testing.T) {
	env, _ := newWire(t, &fakeShop{}).call(t, a2a.NewRawPart([]byte("abc")))
	wantProblem(t, env, 400, "malformed-skill-request")
}

// Absent arguments are the empty object: the skill's own required-field check speaks.
func TestAbsentArgumentsFallThroughToTheRequiredFieldCheck(t *testing.T) {
	shop := &fakeShop{}
	env, _ := newWire(t, shop).call(t, a2a.NewDataPart(map[string]any{"skill": skillPrepare}))
	wantProblem(t, env, 400, "invalid-argument")
	if env.Problem.Detail != "cartId is required" {
		t.Fatalf("detail = %q", env.Problem.Detail)
	}
}
