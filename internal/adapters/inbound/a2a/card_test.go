package a2a

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

const testAgentURL = "http://storefront-bff-a2a.warehouse-systems.svc.cluster.local:8093/"

func testCard() *a2a.AgentCard { return Card(Config{AgentURL: testAgentURL, Version: "1.0.0"}) }

// TestCardShape pins the identity, interface and capability surface of the Agent
// Card: the discovery contract other agents program against.
func TestCardShape(t *testing.T) {
	card := testCard()
	if card.Name != "storefront-bff" {
		t.Errorf("card name = %q, want storefront-bff", card.Name)
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("card has %d interfaces, want 1", len(card.SupportedInterfaces))
	}
	iface := card.SupportedInterfaces[0]
	if iface.URL != testAgentURL || iface.ProtocolBinding != a2a.TransportProtocolJSONRPC {
		t.Errorf("interface = %+v, want JSONRPC at the configured agent URL", iface)
	}
	if card.Capabilities.Streaming {
		t.Error("streaming must not be advertised: this is a message-only agent")
	}
	if card.SecuritySchemes != nil || card.SecurityRequirements != nil {
		t.Error("card must declare no security schemes: the surface is unauthenticated fleet-wide")
	}
	if card.Provider == nil || card.Provider.Org != "IQVO" {
		t.Errorf("provider = %+v, want IQVO", card.Provider)
	}
	if card.Version != "1.0.0" {
		t.Errorf("version = %q", card.Version)
	}
}

// TestCardSkillsAreTheTwoContractSkills pins the surface of the wave contract: exactly
// two goal-shaped skills, find_products_with_delivery (L1) and prepare_checkout (L3), each
// declaring exactly one authority level.
func TestCardSkillsAreTheTwoContractSkills(t *testing.T) {
	want := map[string][]string{
		skillFindProducts:    {"read", "authority:L1"},
		skillPrepareCheckout: {"write", "authority:L3"},
	}
	card := testCard()
	if len(card.Skills) != len(want) {
		t.Fatalf("card has %d skills, want exactly %d (curated, goal-shaped)", len(card.Skills), len(want))
	}
	for _, s := range card.Skills {
		tags, known := want[s.ID]
		if !known {
			t.Errorf("unexpected skill %q on the card", s.ID)
			continue
		}
		if s.Name == "" || s.Description == "" || len(s.Examples) == 0 {
			t.Errorf("skill %q lacks a name, description or example", s.ID)
		}
		for _, tag := range tags {
			if !slices.Contains(s.Tags, tag) {
				t.Errorf("skill %q must be tagged %q, tags = %v", s.ID, tag, s.Tags)
			}
		}
		levels := 0
		for _, tag := range s.Tags {
			if strings.HasPrefix(tag, "authority:") {
				levels++
			}
		}
		if levels != 1 {
			t.Errorf("skill %q declares %d authority levels, want exactly one", s.ID, levels)
		}
	}
}

// The card never lies about its contract: every example parses under the SAME strict
// decoder the executor uses, names its own skill and carries arguments the skill's own
// decoder accepts and its required fields are present.
func TestCardExamplesAreAcceptedByTheirOwnContract(t *testing.T) {
	for _, s := range testCard().Skills {
		for _, ex := range s.Examples {
			if err := exampleAccepted(s.ID, ex); err != nil {
				t.Errorf("skill %q example %s: %v", s.ID, ex, err)
			}
		}
	}
}

// exampleAccepted runs one example through the strict decoder and its skill's own
// argument decoder and required-field rules.
func exampleAccepted(skill, example string) error {
	var req skillRequest
	if err := decodeStrict([]byte(example), &req); err != nil {
		return fmt.Errorf("not valid under the strict decoder: %w", err)
	}
	if req.Skill != skill {
		return fmt.Errorf("names skill %q", req.Skill)
	}
	switch skill {
	case skillFindProducts:
		var args findProductsArgs
		if err := decodeStrict(req.Arguments, &args); err != nil {
			return fmt.Errorf("arguments refused: %w", err)
		}
		if args.Query == "" || args.PostalCode == "" {
			return fmt.Errorf("a required argument is missing: %+v", args)
		}
	case skillPrepareCheckout:
		var args prepareCheckoutArgs
		if err := decodeStrict(req.Arguments, &args); err != nil {
			return fmt.Errorf("arguments refused: %w", err)
		}
		if args.CartID == "" || args.IdempotencyKey == "" {
			return fmt.Errorf("a required argument is missing: %+v", args)
		}
	}
	return nil
}

// The write skill's description must promise only what the gate allows.
func TestCardDoesNotPromiseWhatTheHandOffForbids(t *testing.T) {
	card := testCard()
	for _, want := range []string{"can NOT place an order", "shopper", "no shopper, account, address or payment tool"} {
		if !strings.Contains(card.Description, want) {
			t.Errorf("the card description must say %q: %s", want, card.Description)
		}
	}
	var write *a2a.AgentSkill
	for i := range card.Skills {
		if card.Skills[i].ID == skillPrepareCheckout {
			write = &card.Skills[i]
		}
	}
	if write == nil {
		t.Fatal("no prepare_checkout skill")
	}
	for _, want := range []string{"idempotencyKey", "does NOT place an order", "continueUrl", "go-ahead"} {
		if !strings.Contains(write.Description, want) {
			t.Errorf("the write skill description must say %q: %s", want, write.Description)
		}
	}
}

// The card teaches only the camelCase vocabulary this surface accepts.
func TestCardOffersOnlyTheCamelCaseVocabulary(t *testing.T) {
	raw, err := json.Marshal(testCard())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"postal_code", "cart_id", "idempotency_key", "continue_url", "catalog_item_id", "complete_checkout"} {
		if strings.Contains(string(raw), name) {
			t.Errorf("the Agent Card mentions %q, a name this surface does not accept", name)
		}
	}
}

func TestCardSerializable(t *testing.T) {
	raw, err := json.Marshal(testCard())
	if err != nil {
		t.Fatalf("marshal card: %v", err)
	}
	var back a2a.AgentCard
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("card JSON does not round-trip: %v", err)
	}
	if back.Name != "storefront-bff" || len(back.Skills) != 2 {
		t.Errorf("round-tripped card = %q with %d skills", back.Name, len(back.Skills))
	}
}

// update regenerates testdata/agent_card.golden.json:
//
//	go test ./internal/adapters/inbound/a2a -run TestAgentCardMatchesTheGolden -update
var update = flag.Bool("update", false, "rewrite the Agent Card golden file")

// TestAgentCardMatchesTheGolden pins the whole card (skill ids, tags with their authority
// levels, descriptions, argument examples), so a change to what this agent offers is a
// reviewed diff and never a side effect. The card is also the input of the fleet card
// index and of the agent registry: a change here changes both.
func TestAgentCardMatchesTheGolden(t *testing.T) {
	got, err := json.MarshalIndent(testCard(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "agent_card.golden.json")
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("the Agent Card drifted from %s; review the change and re-run with -update.\ngot:\n%s", path, got)
	}
}

// --- the shape of what an agent can send and read ---------------------------------------

// forbiddenWords are the words of a name that would put a shopper, an account, a delivery
// address, a payment instrument or a login on this surface; forbiddenSubstrings are the
// compounds caught inside any name. Names are split into words first (capacityBand is
// "capacity" and "band", not "city"), so only a real word matches.
var (
	forbiddenWords = map[string]bool{
		"shopper": true, "shoppers": true, "customer": true, "account": true, "login": true, "session": true, "cookie": true,
		"password": true, "address": true, "addresses": true, "street": true, "line1": true, "line2": true, "city": true,
		"region": true, "country": true, "email": true, "phone": true, "card": true, "cvc": true, "cvv": true, "expiry": true,
		"holder": true, "token": true, "iban": true, "pan": true, "me": true,
	}
	forbiddenSubstrings = []string{"shopper", "address", "cardnumber", "cardholder", "paymentmethod", "securitycode", "email", "shipto"}
	camelBoundary       = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	purchaseVerbs       = map[string]bool{"complete": true, "place": true, "pay": true, "purchase": true, "buy": true, "confirm": true, "submit": true, "authorize": true, "capture": true, "cancel": true, "refund": true}
)

func forbiddenName(name string) bool {
	spaced := strings.NewReplacer("_", " ", "-", " ").Replace(camelBoundary.ReplaceAllString(name, "$1 $2"))
	for _, w := range strings.Fields(strings.ToLower(spaced)) {
		if forbiddenWords[w] {
			return true
		}
	}
	joined := strings.ToLower(name)
	for _, sub := range forbiddenSubstrings {
		if strings.Contains(joined, sub) {
			return true
		}
	}
	return false
}

func TestForbiddenNameSensorBites(t *testing.T) {
	for _, bad := range []string{"shopperId", "shipToAddressId", "address", "line1", "email", "cardNumber", "cvc", "expiry", "paymentMethodToken", "me", "customerId", "cookie", "accountId", "city", "phone", "billing_address"} {
		if !forbiddenName(bad) {
			t.Errorf("%q was not flagged", bad)
		}
	}
	for _, good := range []string{"postalCode", "destinationPostalPrefix", "cartId", "catalogItemId", "idempotencyKey", "continueUrl", "capacityBand", "effectivePrice", "windowStart", "timeZone", "amountMinor", "inStock"} {
		if forbiddenName(good) {
			t.Errorf("%q was flagged", good)
		}
	}
}

// jsonNames collects every json field name of a type, recursively through structs,
// slices, pointers and maps.
func jsonNames(t reflect.Type, seen map[reflect.Type]bool, out *[]string) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return
	}
	seen[t] = true
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" {
			name = f.Name
		}
		*out = append(*out, name)
		jsonNames(f.Type, seen, out)
	}
}

// ADR 0009: no shopper, address or card field in anything an agent sends to or reads
// from this agent, and no skill that completes a purchase. The check reads the argument
// types the decoders use, the answer types of both skills, the skill ids and the card
// (descriptions and examples), so it covers the whole contract.
func TestNoShopperAddressCardOrPurchaseFieldAnywhereOnTheAgent(t *testing.T) {
	var names []string
	seen := map[reflect.Type]bool{}
	for _, v := range []any{findProductsArgs{}, prepareCheckoutArgs{}, skillRequest{}, envelope{}} {
		jsonNames(reflect.TypeOf(v), seen, &names)
	}
	for _, n := range names {
		if forbiddenName(n) {
			t.Errorf("the field %q names a shopper, an account, an address or a card (ADR 0009)", n)
		}
	}
	for _, want := range []string{"query", "postalCode", "cartId", "idempotencyKey", "continueUrl", "products", "delivery"} {
		if !slices.Contains(names, want) {
			t.Fatalf("the scan did not reach %q (names: %v); it would pass vacuously", want, names)
		}
	}
	for _, s := range testCard().Skills {
		for _, problem := range skillSurfaceProblems(t, s) {
			t.Error(problem)
		}
	}
}

// skillSurfaceProblems reports what a skill's id and examples carry that the surface must not.
func skillSurfaceProblems(t *testing.T, s a2a.AgentSkill) []string {
	t.Helper()
	var out []string
	if forbiddenName(s.ID) {
		out = append(out, fmt.Sprintf("skill id %q names a shopper, account, address or card", s.ID))
	}
	for _, w := range strings.Split(s.ID, "_") {
		if purchaseVerbs[w] {
			out = append(out, fmt.Sprintf("skill id %q contains the order-completing verb %q: the shopper confirms on the web page", s.ID, w))
		}
	}
	for _, ex := range s.Examples {
		var req struct {
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal([]byte(ex), &req); err != nil {
			t.Fatalf("example %q: %v", ex, err)
		}
		for k := range req.Arguments {
			if forbiddenName(k) {
				out = append(out, fmt.Sprintf("skill %q example carries the argument %q", s.ID, k))
			}
		}
	}
	return out
}

// What the card SAYS about shoppers and addresses is only ever a refusal: the description
// may name the words to say the agent has none, the examples and tags may not.
func TestCardTagsCarryNoForbiddenWord(t *testing.T) {
	for _, s := range testCard().Skills {
		for _, tag := range s.Tags {
			if forbiddenName(tag) {
				t.Errorf("skill %q has the tag %q", s.ID, tag)
			}
		}
	}
}

// --- request parsing, below the wire ------------------------------------------------------

func TestParseSkillRequestRefusesAnEmptyMessage(t *testing.T) {
	for name, ec := range map[string]*a2asrv.ExecutorContext{
		"no message": {},
		"no parts":   {Message: &a2a.Message{}},
	} {
		if _, prob := parseSkillRequest(ec); prob == nil || prob.Type != "/problems/malformed-skill-request" {
			t.Errorf("%s: problem = %+v", name, prob)
		}
	}
}

func TestDecodeStrictRejectsTrailingDataOfAnyShape(t *testing.T) {
	var v struct {
		A int `json:"a"`
	}
	for _, bad := range []string{`{"a":1} {"a":2}`, `{"a":1}}`, `{"a":1} x`, `{"a":1}]`, `{"b":1}`} {
		if err := decodeStrict([]byte(bad), &v); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, good := range []string{`{"a":1}`, ` {"a":1} `, "", "   "} {
		if err := decodeStrict([]byte(good), &v); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
}

func TestExecutorAnswersAnUnknownSkillAsAMessage(t *testing.T) {
	ec := &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(map[string]any{"skill": "nope"}))}
	for ev, err := range NewExecutor(Deps{}).Execute(context.Background(), ec) {
		msg, ok := ev.(*a2a.Message)
		if err != nil || !ok || len(msg.Parts) != 2 {
			t.Fatalf("event = %#v err = %v", ev, err)
		}
		return
	}
	t.Fatal("the executor yielded no event")
}
