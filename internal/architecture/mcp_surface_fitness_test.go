package architecture

// The fitness sensors of the storefront MCP surface (docs/adr/0008-mcp-surface.md).
// They read the SOURCE of the adapter and of the views it returns, the way the
// other sensors of this package do, so a violation fails CI without anyone
// having to connect a client. The in-package tests of internal/adapters/inbound/mcp
// check the same rules against the schemas a client actually sees.
//
//   - TestMCPToolsDeclareAuthority: every mcp.Tool literal carries a Name and a
//     Meta built by authorityMeta(authorityL1 | authorityL2 | authorityL3); L4 is
//     never granted here.
//   - TestMCPSurfaceHasNoShopperAddressCardOrPurchaseField: no struct field, json
//     tag or tool name of the adapter or of the views names a shopper, an
//     account, an address, a card or an order-completing verb.
//   - TestMCPAdapterImportsNeitherRESTNorOutbound: the adapter never imports the
//     REST adapter, an outbound adapter or cmd (the arch-go rule enforces the
//     same on the import graph; this one names the REST adapter explicitly), and
//     the application and domain layers never import the MCP SDK.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// viewsDir is the application package whose types the MCP tools return.
const viewsDir = "../application/views"

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func parseSource(t *testing.T, filename string, src any) (*token.FileSet, *ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", filename, err)
	}
	return fset, f
}

// --- authority ------------------------------------------------------------------

var allowedAuthority = map[string]bool{"authorityL1": true, "authorityL2": true, "authorityL3": true}

// isToolLiteral reports a composite literal of type mcp.Tool.
func isToolLiteral(n ast.Node) (*ast.CompositeLit, bool) {
	lit, ok := n.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	sel, ok := lit.Type.(*ast.SelectorExpr)
	return lit, ok && sel.Sel.Name == "Tool"
}

// toolField returns the value of one keyed field of a literal.
func toolField(lit *ast.CompositeLit, key string) ast.Expr {
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == key {
				return kv.Value
			}
		}
	}
	return nil
}

// toolName is the string literal Name of a tool literal, or "".
func toolName(lit *ast.CompositeLit) string {
	bl, ok := toolField(lit, "Name").(*ast.BasicLit)
	if !ok {
		return ""
	}
	name, _ := strconv.Unquote(bl.Value)
	return name
}

// authorityFinding is the problem with the Meta of one tool literal, or "".
func authorityFinding(lit *ast.CompositeLit) string {
	call, _ := toolField(lit, "Meta").(*ast.CallExpr)
	if call == nil || len(call.Args) != 1 {
		return "does not declare its authority with Meta: authorityMeta(authorityL1|L2|L3)"
	}
	if fn, ok := call.Fun.(*ast.Ident); !ok || fn.Name != "authorityMeta" {
		return "does not declare its authority with Meta: authorityMeta(authorityL1|L2|L3)"
	}
	if arg, ok := call.Args[0].(*ast.Ident); !ok || !allowedAuthority[arg.Name] {
		return "declares an authority other than L1, L2 or L3 (L4 needs an ADR of this context)"
	}
	return ""
}

// toolAuthorityFindings reports every mcp.Tool literal of src that lacks a
// Name or a Meta of the form authorityMeta(authorityL1|L2|L3), and returns how
// many tool literals it saw.
func toolAuthorityFindings(t *testing.T, filename string, src any) (findings []string, tools int) {
	t.Helper()
	fset, f := parseSource(t, filename, src)
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := isToolLiteral(n)
		if !ok {
			return true
		}
		tools++
		pos := fset.Position(lit.Pos())
		name := toolName(lit)
		if name == "" {
			findings = append(findings, fmt.Sprintf("%s: an mcp.Tool has no literal Name", pos))
		}
		if problem := authorityFinding(lit); problem != "" {
			findings = append(findings, fmt.Sprintf("%s: tool %q %s", pos, name, problem))
		}
		return true
	})
	return findings, tools
}

func TestMCPToolsDeclareAuthority(t *testing.T) {
	if !dirExists(mcpAdapterDir) {
		t.Skip("no internal/adapters/inbound/mcp in this service: nothing to check")
	}
	total := 0
	for _, path := range goFilesUnder(t, mcpAdapterDir, false) {
		findings, n := toolAuthorityFindings(t, path, nil)
		total += n
		for _, f := range findings {
			t.Errorf("ARCHITECTURE VIOLATION (agent authority)\n  WHAT: %s\n  WHY:  every tool declares exactly one level under com.warehouse/authority (.claude/rules/fleet/agent-authority.md)\n  FIX:  register the tool with Meta: authorityMeta(authorityL1), L2 or L3.", f)
		}
	}
	if total == 0 {
		t.Fatal("no mcp.Tool literal found: the sensor is looking in the wrong place")
	}
}

func TestMCPToolsAuthoritySensorBites(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"declared", `package p; var _ = &mcp.Tool{Name: "a_b", Meta: authorityMeta(authorityL1)}`, 0},
		{"l3 declared", `package p; var _ = &mcp.Tool{Name: "a_b", Meta: authorityMeta(authorityL3)}`, 0},
		{"no meta", `package p; var _ = &mcp.Tool{Name: "a_b"}`, 1},
		{"meta of another shape", `package p; var _ = &mcp.Tool{Name: "a_b", Meta: mcp.Meta{"x": "L1"}}`, 1},
		{"l4", `package p; var _ = &mcp.Tool{Name: "a_b", Meta: authorityMeta(authorityL4)}`, 1},
		{"a literal level", `package p; var _ = &mcp.Tool{Name: "a_b", Meta: authorityMeta("L1")}`, 1},
		{"no name", `package p; var _ = &mcp.Tool{Meta: authorityMeta(authorityL1)}`, 1},
	}
	for _, c := range cases {
		got, n := toolAuthorityFindings(t, "src.go", c.src)
		if len(got) != c.want || n != 1 {
			t.Errorf("%s: findings = %v (tools %d), want %d", c.name, got, n, c.want)
		}
	}
}

// --- no shopper, address, card or purchase --------------------------------------------

var (
	surfaceCamel = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	// surfaceForbiddenWords are the words of a field, tag or tool name that
	// would put a shopper, an account, a delivery address, a payment
	// instrument or a login on the agent surface.
	surfaceForbiddenWords = map[string]bool{
		"shopper": true, "shoppers": true, "customer": true, "account": true, "login": true, "session": true, "cookie": true,
		"password": true, "address": true, "addresses": true, "street": true, "line1": true, "line2": true, "city": true,
		"region": true, "country": true, "email": true, "phone": true, "card": true, "cvc": true, "cvv": true, "expiry": true,
		"holder": true, "token": true, "iban": true, "pan": true,
	}
	surfaceForbiddenSubstrings = []string{"shopper", "address", "cardnumber", "cardholder", "paymentmethod", "securitycode", "email", "shipto"}
	// surfacePurchaseVerbs are the words of a tool name that place, pay for or
	// confirm an order (the shopper does that on the web page).
	surfacePurchaseVerbs = map[string]bool{
		"complete": true, "place": true, "pay": true, "purchase": true, "buy": true, "confirm": true, "submit": true,
		"authorize": true, "capture": true, "cancel": true, "refund": true,
	}
)

func nameWords(name string) []string {
	spaced := strings.NewReplacer("_", " ", "-", " ").Replace(surfaceCamel.ReplaceAllString(name, "$1 $2"))
	return strings.Fields(strings.ToLower(spaced))
}

func forbiddenSurfaceName(name string) bool {
	for _, w := range nameWords(name) {
		if surfaceForbiddenWords[w] {
			return true
		}
	}
	joined := strings.ToLower(name)
	for _, sub := range surfaceForbiddenSubstrings {
		if strings.Contains(joined, sub) {
			return true
		}
	}
	return false
}

// surfaceFieldFindings reports a struct field whose name or json tag is forbidden.
func surfaceFieldFindings(fset *token.FileSet, v *ast.Field) []string {
	var out []string
	for _, name := range v.Names {
		if forbiddenSurfaceName(name.Name) {
			out = append(out, fmt.Sprintf("%s field %q", fset.Position(name.Pos()), name.Name))
		}
	}
	if v.Tag == nil {
		return out
	}
	raw, _ := strconv.Unquote(v.Tag.Value)
	if jsonName, _, _ := strings.Cut(reflect.StructTag(raw).Get("json"), ","); jsonName != "" && forbiddenSurfaceName(jsonName) {
		out = append(out, fmt.Sprintf("%s json name %q", fset.Position(v.Tag.Pos()), jsonName))
	}
	return out
}

// toolNameFindings reports a tool whose name is forbidden or completes a purchase.
func toolNameFindings(fset *token.FileSet, lit *ast.CompositeLit) []string {
	name := toolName(lit)
	pos := fset.Position(lit.Pos())
	var out []string
	if forbiddenSurfaceName(name) {
		out = append(out, fmt.Sprintf("%s tool %q", pos, name))
	}
	for _, w := range nameWords(name) {
		if surfacePurchaseVerbs[w] {
			out = append(out, fmt.Sprintf("%s tool %q completes or changes a purchase (%q)", pos, name, w))
		}
	}
	return out
}

// surfaceFindings reports the struct fields, json tags and tool Names of one
// source file that name something the agent surface must not carry.
func surfaceFindings(t *testing.T, filename string, src any) []string {
	t.Helper()
	fset, f := parseSource(t, filename, src)
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		if field, ok := n.(*ast.Field); ok {
			out = append(out, surfaceFieldFindings(fset, field)...)
		}
		if lit, ok := isToolLiteral(n); ok {
			out = append(out, toolNameFindings(fset, lit)...)
		}
		return true
	})
	return out
}

func TestMCPSurfaceHasNoShopperAddressCardOrPurchaseField(t *testing.T) {
	if !dirExists(mcpAdapterDir) {
		t.Skip("no internal/adapters/inbound/mcp in this service: nothing to check")
	}
	files := append(goFilesUnder(t, mcpAdapterDir, false), goFilesUnder(t, viewsDir, false)...)
	if len(files) < 3 {
		t.Fatalf("only %d source files found: the sensor is looking in the wrong place", len(files))
	}
	for _, path := range files {
		for _, f := range surfaceFindings(t, path, nil) {
			t.Errorf("ARCHITECTURE VIOLATION (agent surface)\n  WHAT: %s\n  WHY:  ADR 0008: the agent surface has no shopper, me, address or card, and no tool places an order; the shopper confirms on the web page.\n  FIX:  remove it. Do NOT loosen this test.", f)
		}
	}
}

func TestMCPSurfaceSensorBites(t *testing.T) {
	bad := []string{
		`package p; type T struct{ ShopperID string }`,
		`package p; type T struct{ X string ` + "`json:\"shipToAddressId\"`" + ` }`,
		`package p; type T struct{ Address string }`,
		`package p; type T struct{ Email string }`,
		`package p; type T struct{ CardNumber string }`,
		`package p; type T struct{ PAN string }`,
		`package p; type T struct{ PaymentMethodToken string }`,
		`package p; var _ = &mcp.Tool{Name: "complete_checkout"}`,
		`package p; var _ = &mcp.Tool{Name: "place_order"}`,
		`package p; var _ = &mcp.Tool{Name: "get_me_shopper"}`,
		`package p; var _ = &mcp.Tool{Name: "get_address"}`,
		`package p; var _ = &mcp.Tool{Name: "cancel_order"}`,
	}
	for _, src := range bad {
		if got := surfaceFindings(t, "src.go", src); len(got) == 0 {
			t.Errorf("not flagged: %s", src)
		}
	}
	good := []string{
		`package p; type T struct{ PostalCode string ` + "`json:\"postalCode\"`" + `; CapacityBand string; ContinueURL string; TrackingNumbers []string; IdempotencyKey string }`,
		`package p; var _ = &mcp.Tool{Name: "prepare_checkout"}`,
		`package p; var _ = &mcp.Tool{Name: "get_order_status"}`,
		`package p; var _ = &mcp.Tool{Name: "rank_delivery_options"}`,
	}
	for _, src := range good {
		if got := surfaceFindings(t, "src.go", src); len(got) != 0 {
			t.Errorf("flagged %s: %v", src, got)
		}
	}
}

// --- imports --------------------------------------------------------------------------

func importsOf(t *testing.T, filename string, src any) []string {
	t.Helper()
	_, f := parseSource(t, filename, src)
	var out []string
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		out = append(out, p)
	}
	return out
}

// mcpAdapterForbiddenImports are what the MCP adapter must never import.
var mcpAdapterForbiddenImports = []string{
	modulePath + "/internal/adapters/inbound/http",
	modulePath + "/internal/adapters/outbound",
	modulePath + "/cmd",
}

func forbiddenImportFindings(imports []string, forbidden []string) []string {
	var out []string
	for _, p := range imports {
		for _, bad := range forbidden {
			if p == bad || strings.HasPrefix(p, bad+"/") {
				out = append(out, p)
			}
		}
	}
	return out
}

func TestMCPAdapterImportsNeitherRESTNorOutbound(t *testing.T) {
	if !dirExists(mcpAdapterDir) {
		t.Skip("no internal/adapters/inbound/mcp in this service: nothing to check")
	}
	for _, path := range goFilesUnder(t, mcpAdapterDir, true) {
		for _, p := range forbiddenImportFindings(importsOf(t, path, nil), mcpAdapterForbiddenImports) {
			t.Errorf("ARCHITECTURE VIOLATION (MCP adapter dependency)\n  WHAT: %s imports %s\n  WHY:  the MCP adapter is additive: it calls the application use cases and never the REST adapter, an outbound adapter or cmd (ADR 0008).\n  FIX:  go through usecases.Gateway.", filepath.ToSlash(path), p)
		}
	}
}

func TestApplicationAndDomainStayFreeOfTheMCPSDK(t *testing.T) {
	var files []string
	for _, dir := range []string{"../application", "../domain"} {
		files = append(files, goFilesUnder(t, dir, false)...)
	}
	if len(files) == 0 {
		t.Fatal("no application or domain sources found")
	}
	for _, path := range files {
		for _, p := range forbiddenImportFindings(importsOf(t, path, nil), []string{"github.com/modelcontextprotocol", modulePath + "/internal/adapters"}) {
			t.Errorf("ARCHITECTURE VIOLATION: %s imports %s; the application and domain layers know no protocol SDK and no adapter", filepath.ToSlash(path), p)
		}
	}
}

func TestMCPImportSensorBites(t *testing.T) {
	src := `package p
import (
	"github.com/IQVO/storefront-bff/internal/adapters/inbound/http"
	"github.com/IQVO/storefront-bff/internal/adapters/outbound/rest"
	"github.com/IQVO/storefront-bff/cmd/api"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/adapters/inbound/requestlog"
)`
	got := forbiddenImportFindings(importsOf(t, "src.go", src), mcpAdapterForbiddenImports)
	if len(got) != 3 {
		t.Fatalf("flagged %v, want the REST adapter, the outbound adapter and cmd", got)
	}
	if got := forbiddenImportFindings([]string{"github.com/modelcontextprotocol/go-sdk/mcp"}, []string{"github.com/modelcontextprotocol"}); len(got) != 1 {
		t.Fatalf("SDK import not flagged: %v", got)
	}
}
