package mcp_test

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// update regenerates testdata/tool_registry.golden.json:
//
//	go test ./internal/adapters/inbound/mcp -run TestToolRegistryGolden -update
var update = flag.Bool("update", false, "rewrite the MCP tool registry golden file")

// wantTools is the curated tool set and the authority level of each
// (docs/adr/0008-mcp-surface.md; the fleet vocabulary of the agentic gap
// plan, renames need a controller ruling).
var wantTools = map[string]string{
	"search_catalog":        "L1",
	"get_product":           "L1",
	"get_cart":              "L1",
	"get_order_status":      "L1",
	"rank_delivery_options": "L2",
	"suggest_reorder":       "L2",
	"create_cart":           "L3",
	"update_cart":           "L3",
	"prepare_checkout":      "L3",
}

// maxTools is the tool budget. Raising it is a deliberate, reviewed act (an
// ADR 0008 amendment); TestToolSurface still pins the exact curated set.
const maxTools = 9

const authorityKey = "com.warehouse/authority"

var (
	toolNaming = regexp.MustCompile(`^[a-z]+(_[a-z]+)+$`)
	argNaming  = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)
)

func listTools(t *testing.T) []*sdk.Tool {
	t.Helper()
	res, err := connect(t, &fakeShop{}).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	return res.Tools
}

// The mechanical gate of the surface: the advertised set is exactly the
// curated one, within the budget, snake_case verb_noun, described, and every
// argument is lowerCamelCase and documented.
func TestToolSurface(t *testing.T) {
	tools := listTools(t)
	if len(tools) > maxTools {
		t.Fatalf("advertised %d tools, over the budget of %d", len(tools), maxTools)
	}
	var got, want []string
	for _, tool := range tools {
		got = append(got, tool.Name)
		checkToolMetadata(t, tool)
		checkToolArguments(t, tool)
	}
	for name := range wantTools {
		want = append(want, name)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("advertised tools %v, want exactly %v", got, want)
	}
}

func checkToolMetadata(t *testing.T, tool *sdk.Tool) {
	t.Helper()
	if !toolNaming.MatchString(tool.Name) {
		t.Errorf("tool %q is not snake_case verb_noun", tool.Name)
	}
	if tool.Description == "" {
		t.Errorf("tool %q has no description", tool.Name)
	}
	if tool.Annotations == nil || tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
		t.Errorf("tool %q is not annotated closed-world: %+v", tool.Name, tool.Annotations)
		return
	}
	level, _ := tool.Meta[authorityKey].(string)
	if level != wantTools[tool.Name] {
		t.Errorf("tool %q declares authority %q, want %q", tool.Name, level, wantTools[tool.Name])
	}
	readOnly := level == "L1" || level == "L2"
	if tool.Annotations.ReadOnlyHint != readOnly {
		t.Errorf("tool %q (%s): ReadOnlyHint = %v, want %v: a read tool is L1 or L2, a write tool is L3", tool.Name, level, tool.Annotations.ReadOnlyHint, readOnly)
	}
	if readOnly && !tool.Annotations.IdempotentHint {
		t.Errorf("tool %q is a read tool but not annotated idempotent", tool.Name)
	}
	if !readOnly && tool.Annotations.DestructiveHint == nil {
		t.Errorf("write tool %q does not state DestructiveHint (the protocol default is destructive)", tool.Name)
	}
}

func inputProps(t *testing.T, tool *sdk.Tool) map[string]any {
	t.Helper()
	schema, isMap := tool.InputSchema.(map[string]any)
	if !isMap {
		t.Fatalf("tool %q input schema = %T", tool.Name, tool.InputSchema)
	}
	props, _ := schema["properties"].(map[string]any)
	return props
}

// requiredSet is the set of required argument names of a tool (a schema with
// no required arguments omits the key).
func requiredSet(tool *sdk.Tool) map[string]bool {
	out := map[string]bool{}
	if r, ok := tool.InputSchema.(map[string]any)["required"].([]any); ok {
		for _, v := range r {
			out[v.(string)] = true
		}
	}
	return out
}

func checkToolArguments(t *testing.T, tool *sdk.Tool) {
	t.Helper()
	props := inputProps(t, tool)
	if len(props) == 0 && tool.Name != "search_catalog" {
		t.Errorf("tool %q has no arguments in its schema", tool.Name)
	}
	for arg, p := range props {
		if !argNaming.MatchString(arg) {
			t.Errorf("tool %q argument %q is not lowerCamelCase", tool.Name, arg)
		}
		if d, _ := p.(map[string]any)["description"].(string); d == "" {
			t.Errorf("tool %q argument %q has no description", tool.Name, arg)
		}
	}
}

// Every write tool takes an explicit idempotencyKey, and nothing else does.
func TestWriteToolsRequireAnIdempotencyKey(t *testing.T) {
	for _, tool := range listTools(t) {
		required := requiredSet(tool)
		_, hasKey := inputProps(t, tool)["idempotencyKey"]
		isWrite := wantTools[tool.Name] == "L3"
		if hasKey != isWrite || required["idempotencyKey"] != isWrite {
			t.Errorf("tool %q (%s): idempotencyKey present=%v required=%v", tool.Name, wantTools[tool.Name], hasKey, required["idempotencyKey"])
		}
	}
}

// Cart and checkout ids are explicit arguments: the sf_state cookie is a
// browser concern and no tool reads state from the connection.
func TestStateIsAnExplicitArgument(t *testing.T) {
	needs := map[string]string{"get_cart": "cartId", "rank_delivery_options": "cartId", "update_cart": "cartId", "prepare_checkout": "cartId", "get_order_status": "orderId", "suggest_reorder": "orderId"}
	for _, tool := range listTools(t) {
		want, ok := needs[tool.Name]
		if !ok {
			continue
		}
		if !requiredSet(tool)[want] {
			t.Errorf("tool %q does not require %s", tool.Name, want)
		}
	}
}

// Only the arguments described as optional are optional on the wire.
func TestOptionalInputsAreNotRequired(t *testing.T) {
	for _, tool := range listTools(t) {
		props := inputProps(t, tool)
		required := requiredSet(tool)
		for arg, p := range props {
			desc, _ := p.(map[string]any)["description"].(string)
			optional := regexp.MustCompile(`(?i)\boptional\b`).MatchString(desc)
			if optional && required[arg] {
				t.Errorf("tool %q: %q is described as optional but required by its schema", tool.Name, arg)
			}
		}
	}
}

// forbiddenWords are the words of a property or tool name that would put a
// shopper, an account, a delivery address, a payment instrument or a login on
// this surface; forbiddenSubstrings are the compounds caught inside any name.
// Names are split into words first (capacityBand is "capacity" and "band", not
// "city"), so only a real word matches.
var (
	forbiddenWords = map[string]bool{
		"shopper": true, "shoppers": true, "customer": true, "account": true, "login": true, "session": true, "cookie": true,
		"password": true, "address": true, "addresses": true, "street": true, "line1": true, "line2": true, "city": true,
		"region": true, "country": true, "email": true, "phone": true, "card": true, "cvc": true, "cvv": true, "expiry": true,
		"holder": true, "token": true, "iban": true, "pan": true, "me": true,
	}
	forbiddenSubstrings = []string{"shopper", "address", "cardnumber", "cardholder", "paymentmethod", "securitycode", "email"}
	camelBoundary       = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// forbiddenName reports whether a name is one of those.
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

// completeVerbs are the words of a tool that places, pays or confirms an order.
var completeVerbs = []string{"complete", "place", "pay", "purchase", "buy", "confirm", "checkout_cart", "submit", "authorize", "capture", "cancel", "refund"}

// propertyNames collects every property name of a JSON schema, recursively.
func propertyNames(schema any, out *[]string) {
	switch v := schema.(type) {
	case map[string]any:
		if props, ok := v["properties"].(map[string]any); ok {
			for name, sub := range props {
				*out = append(*out, name)
				propertyNames(sub, out)
			}
		}
		for key, sub := range v {
			if key != "properties" {
				propertyNames(sub, out)
			}
		}
	case []any:
		for _, sub := range v {
			propertyNames(sub, out)
		}
	}
}

// ADR 0008: no shopper, no \"me\", no address, no card and no order-placing
// tool; no input or output property of any tool carries such a field. The
// scan reads the schemas a client sees, so it also covers the views behind
// the outputs.
func TestNoShopperAddressCardOrCompleteToolOrField(t *testing.T) {
	for _, tool := range listTools(t) {
		name := strings.ToLower(tool.Name)
		if forbiddenName(tool.Name) {
			t.Errorf("tool name %q names a shopper, account, address or card", tool.Name)
		}
		for _, word := range strings.Split(name, "_") {
			for _, verb := range completeVerbs {
				if word == verb {
					t.Errorf("tool %q contains the order-completing verb %q: the shopper confirms on the web page (ADR 0008)", tool.Name, verb)
				}
			}
		}
		var props []string
		propertyNames(tool.InputSchema, &props)
		propertyNames(tool.OutputSchema, &props)
		if len(props) == 0 {
			t.Errorf("tool %q: the scan found no properties; it would pass vacuously", tool.Name)
		}
		for _, p := range props {
			if forbiddenName(p) {
				t.Errorf("tool %q has the property %q: no shopper, address or card field may appear in a tool input or output (ADR 0008)", tool.Name, p)
			}
		}
	}
}

// The schema sensor must be able to fail: it flags the names it exists for and
// not the ones the surface legitimately carries.
func TestForbiddenNameSensorBites(t *testing.T) {
	for _, bad := range []string{"shopperId", "shipToAddressId", "address", "line1", "postalAddress", "email", "cardNumber", "cvc", "expiry", "paymentMethodToken", "me", "get_me", "customerId", "cookie", "accountId", "city", "region", "phone", "get_me", "me_account", "cardHolderName", "billing_address"} {
		if !forbiddenName(bad) {
			t.Errorf("%q was not flagged", bad)
		}
	}
	for _, good := range []string{"postalCode", "destinationPostalPrefix", "cartId", "orderId", "checkoutId", "catalogItemId", "idempotencyKey", "trackingNumbers", "continueUrl", "cursor", "nextCursor", "offerId", "deliverByEarliest", "timeZone", "amountMinor"} {
		if forbiddenName(good) {
			t.Errorf("%q was flagged", good)
		}
	}
	var props []string
	propertyNames(map[string]any{"properties": map[string]any{"a": map[string]any{"properties": map[string]any{"shopperId": map[string]any{}}}}, "items": []any{map[string]any{"properties": map[string]any{"b": 1}}}}, &props)
	sort.Strings(props)
	if strings.Join(props, ",") != "a,b,shopperId" {
		t.Fatalf("propertyNames = %v", props)
	}
}

// TestToolRegistryGolden pins the whole advertised registry (names,
// descriptions, annotations, authority meta, input AND output schemas) byte
// for byte, so any change to what an MCP client sees shows up as a reviewed
// golden diff.
func TestToolRegistryGolden(t *testing.T) {
	tools := listTools(t)
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	got, err := json.MarshalIndent(tools, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')

	path := filepath.Join("testdata", "tool_registry.golden.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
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
		t.Fatalf("the MCP tool registry drifted from %s; review the change and re-run with -update.\ngot:\n%s", path, got)
	}
}
