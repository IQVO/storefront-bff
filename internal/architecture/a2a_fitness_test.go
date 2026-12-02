package architecture

// A2A inbound adapter fitness (docs/adr/0009-a2a-agent.md).
//
//   - TestA2AAdapterDependencyRule: the adapter depends only on the application and
//     domain layers, and nothing in internal/ depends on it (cmd/a2a wires it and
//     nothing else touches it).
//   - TestNoOutboundA2AClient: no non-test source of this service imports the A2A client.
//     This agent only answers; it delegates to no sibling agent (fleet rule).
//   - TestA2AAgentIsAnAllowlistedSliceOfTheStorefront: an ALLOWLIST sensor over the
//     adapter and cmd/a2a sources. The `Shop` seam holds exactly the two use cases of
//     the two skills, the only use-case identifiers the adapter may reference are the
//     ones those skills need, and no database, broker, REST/MCP adapter or A2A client
//     is imported. Allowlist, not denylist: a new use case (a completion, a shopper
//     read) is refused without having to be named here first.
//   - TestA2ASurfaceHasNoShopperAddressCardOrPurchaseField: no struct field, json tag
//     or skill id in the adapter names a shopper, an account, an address, a card or an
//     order-completing verb. (The adapter's own tests check the same over the types and
//     the card an agent sees.)
//   - TestA2ASkillsDeclareAuthority: every a2a.AgentSkill literal carries exactly one
//     `authority:L1|L2|L3` tag (L4 is never granted here), read from the source.
//   - TestA2ASensorsBite proves each rule fires on a code fixture, so no sensor can pass
//     vacuously.

import (
	"go/ast"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	archgo "github.com/arch-go/arch-go/api"
	"github.com/arch-go/arch-go/api/configuration"
)

const (
	a2aAdapterDir = "../adapters/inbound/a2a"
	a2aCmdDir     = "../../cmd/a2a"
)

func TestA2AAdapterDependencyRule(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)

	t.Run("a2a adapter depends only on application and domain", func(t *testing.T) {
		result := archgo.CheckArchitecture(moduleInfo, configuration.Config{
			DependenciesRules: []*configuration.DependenciesRule{
				{
					Package: "**.internal.adapters.inbound.a2a.**",
					ShouldOnlyDependsOn: &configuration.Dependencies{
						Internal: []string{
							"**.internal.adapters.inbound.a2a.**",
							"**.internal.application.**",
							"**.internal.domain.**",
						},
					},
				},
			},
		})
		assertArchGoPasses(t, result)
	})

	t.Run("nothing else depends on the a2a adapter", func(t *testing.T) {
		result := archgo.CheckArchitecture(moduleInfo, configuration.Config{
			DependenciesRules: []*configuration.DependenciesRule{
				{
					Package: "**.internal.**",
					ShouldNotDependsOn: &configuration.Dependencies{
						Internal: []string{"**.internal.adapters.inbound.a2a.**"},
					},
				},
			},
		})
		assertArchGoPasses(t, result)
	})
}

// outboundA2AFragments are the import paths of an A2A client.
var outboundA2AFragments = []string{"a2a-go/v2/a2aclient", "a2a-go/a2aclient"}

// outboundA2AFindings reports every import of an A2A client in one source.
func outboundA2AFindings(t *testing.T, filename string, src any) []string {
	t.Helper()
	var out []string
	for _, p := range importsOf(t, filename, src) {
		for _, f := range outboundA2AFragments {
			if strings.Contains(p, f) {
				out = append(out, "imports "+p)
			}
		}
	}
	return out
}

func TestNoOutboundA2AClient(t *testing.T) {
	var files []string
	for _, dir := range []string{"..", "../../cmd"} {
		files = append(files, goFilesUnder(t, dir, false)...)
	}
	if len(files) < 20 {
		t.Fatalf("only %d sources found: the sensor is looking in the wrong place", len(files))
	}
	for _, path := range files {
		for _, f := range outboundA2AFindings(t, path, nil) {
			t.Errorf("ARCHITECTURE VIOLATION (outbound A2A client)\n  WHAT: %s %s\n  WHY:  storefront-bff makes no outbound A2A call: it answers delegations and delegates to no sibling agent (fleet rule .claude/rules/fleet/a2a.md, ADR 0009).\n  FIX:  remove the client; take the facts through the use cases.", filepath.ToSlash(path), f)
		}
	}
}

// a2aShopMethods is the complete method set of the adapter's Shop seam: the two use
// cases the two skills run, both also behind the MCP tools.
var a2aShopMethods = []string{"FindProductsWithDelivery", "PrepareCheckout"}

// a2aAllowedSelectors maps a package qualifier to the identifiers the A2A sources may
// reference through it. Anything else (a cart write, a checkout opening, a shopper
// read) is a violation.
var a2aAllowedSelectors = map[string][]string{
	"usecases": {"FindParams", "Actor", "RefusalError", "NewGateway"},
	"rest":     {"New"},
}

// a2aForbiddenImports are import-path fragments no A2A source may use, and why.
var a2aForbiddenImports = map[string]string{
	"a2a-go/v2/a2aclient":               "an outbound A2A client (the agent only answers; ADR 0009)",
	"database/sql":                      "a database: this service owns no data",
	"jackc/pgx":                         "Postgres: this service owns no data",
	"kafka":                             "Kafka: this service publishes no fact and consumes none",
	"/internal/adapters/inbound/http":   "the REST adapter (the adapters are siblings)",
	"/internal/adapters/inbound/mcp":    "the MCP adapter (the adapters are siblings)",
	"net/http/cookiejar":                "a cookie jar: state is an argument, never a cookie",
	"modelcontextprotocol/go-sdk":       "the MCP SDK",
	"/internal/adapters/outbound/kafka": "Kafka: this service publishes no fact and consumes none",
}

// a2aSourceViolations parses one non-test Go source and returns every forbidden import,
// every non-allowlisted selector on a guarded package and, when it declares the Shop
// interface, a method-set mismatch.
func a2aSourceViolations(t *testing.T, filename string, src any) []string {
	t.Helper()
	_, f := parseSource(t, filename, src)
	out := a2aImportViolations(importsOf(t, filename, src))
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			out = append(out, a2aSelectorViolation(node)...)
		case *ast.TypeSpec:
			out = append(out, a2aShopViolation(node)...)
		}
		return true
	})
	return out
}

func a2aImportViolations(imports []string) []string {
	var out []string
	for _, p := range imports {
		for fragment, why := range a2aForbiddenImports {
			if strings.Contains(p, fragment) {
				out = append(out, "imports "+p+": "+why)
			}
		}
	}
	return out
}

func a2aSelectorViolation(node *ast.SelectorExpr) []string {
	pkg, ok := node.X.(*ast.Ident)
	if !ok {
		return nil
	}
	allowed, guarded := a2aAllowedSelectors[pkg.Name]
	if guarded && !containsString(allowed, node.Sel.Name) {
		return []string{"references " + pkg.Name + "." + node.Sel.Name + ", which is not on the allowlist"}
	}
	return nil
}

// a2aShopViolation pins the method set of a declared `Shop` interface.
func a2aShopViolation(spec *ast.TypeSpec) []string {
	iface, ok := spec.Type.(*ast.InterfaceType)
	if !ok || spec.Name.Name != "Shop" {
		return nil
	}
	var got []string
	for _, m := range iface.Methods.List {
		for _, name := range m.Names {
			got = append(got, name.Name)
		}
	}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(a2aShopMethods, ",") {
		return []string{"Shop declares " + strings.Join(got, ",") + ", want exactly " + strings.Join(a2aShopMethods, ",")}
	}
	return nil
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestA2AAgentIsAnAllowlistedSliceOfTheStorefront(t *testing.T) {
	for _, dir := range []string{a2aAdapterDir, a2aCmdDir} {
		files := goFilesUnder(t, dir, false)
		if len(files) == 0 {
			t.Fatalf("no A2A sources found under %s; the sensor is looking in the wrong place", dir)
		}
		for _, path := range files {
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			for _, v := range a2aSourceViolations(t, path, src) {
				t.Errorf("%s %s (docs/adr/0009-a2a-agent.md)", filepath.ToSlash(path), v)
			}
		}
	}
}

func TestA2ASurfaceHasNoShopperAddressCardOrPurchaseField(t *testing.T) {
	files := goFilesUnder(t, a2aAdapterDir, false)
	if len(files) < 5 {
		t.Fatalf("only %d source files found: the sensor is looking in the wrong place", len(files))
	}
	for _, path := range files {
		for _, f := range surfaceFindings(t, path, nil) {
			t.Errorf("ARCHITECTURE VIOLATION (agent surface)\n  WHAT: %s\n  WHY:  ADR 0009: the A2A agent has no shopper, me, address or card, and no skill places an order; the shopper confirms on the web page.\n  FIX:  remove it. Do NOT loosen this test.", f)
		}
		for _, f := range skillIDFindings(t, path, nil) {
			t.Errorf("ARCHITECTURE VIOLATION (agent surface)\n  WHAT: %s %s\n  WHY:  ADR 0009: a skill id never names a shopper, address or card nor completes a purchase.\n  FIX:  rename or remove it.", path, f)
		}
	}
}

// skillIDFindings reports a package-level `skill...` string constant whose value names
// something the surface must not carry or completes a purchase.
func skillIDFindings(t *testing.T, filename string, src any) []string {
	t.Helper()
	_, f := parseSource(t, filename, src)
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		if spec, ok := n.(*ast.ValueSpec); ok {
			out = append(out, skillSpecFindings(spec)...)
		}
		return true
	})
	return out
}

func skillSpecFindings(spec *ast.ValueSpec) []string {
	var out []string
	for i, name := range spec.Names {
		if !strings.HasPrefix(name.Name, "skill") || i >= len(spec.Values) {
			continue
		}
		lit, ok := spec.Values[i].(*ast.BasicLit)
		if !ok {
			continue
		}
		out = append(out, skillIDProblems(strings.Trim(lit.Value, "`\""))...)
	}
	return out
}

func skillIDProblems(id string) []string {
	var out []string
	if forbiddenSurfaceName(id) || containsString(nameWords(id), "me") {
		out = append(out, "skill id "+id+" names a shopper, account, address or card")
	}
	for _, w := range nameWords(id) {
		if surfacePurchaseVerbs[w] {
			out = append(out, "skill id "+id+" completes or changes a purchase ("+w+")")
		}
	}
	return out
}

// isSkillType reports the type expression a2a.AgentSkill.
func isSkillType(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "AgentSkill"
}

// skillLiterals returns every AgentSkill literal of a file: the explicit a2a.AgentSkill{...}
// ones and the elements of a []a2a.AgentSkill{{...}, {...}} (their type is elided).
func skillLiterals(f *ast.File) []*ast.CompositeLit {
	var out []*ast.CompositeLit
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if isSkillType(lit.Type) {
			out = append(out, lit)
		}
		if arr, isArr := lit.Type.(*ast.ArrayType); isArr && isSkillType(arr.Elt) {
			for _, e := range lit.Elts {
				if el, isLit := e.(*ast.CompositeLit); isLit && el.Type == nil {
					out = append(out, el)
				}
			}
		}
		return true
	})
	return out
}

var a2aAuthorityTag = regexp.MustCompile(`^authority:(L[1-3])$`)

// skillAuthorityFindings reports every a2a.AgentSkill literal of src that does not carry
// exactly one authority tag, and returns how many skill literals it saw.
func skillAuthorityFindings(t *testing.T, filename string, src any) (findings []string, skills int) {
	t.Helper()
	fset, f := parseSource(t, filename, src)
	for _, lit := range skillLiterals(f) {
		skills++
		levels := 0
		if tags, isLit := toolField(lit, "Tags").(*ast.CompositeLit); isLit {
			for _, e := range tags.Elts {
				if bl, isBasic := e.(*ast.BasicLit); isBasic && a2aAuthorityTag.MatchString(strings.Trim(bl.Value, "`\"")) {
					levels++
				}
			}
		}
		if levels != 1 {
			findings = append(findings, fset.Position(lit.Pos()).String()+": an a2a.AgentSkill must carry exactly one authority:L1|L2|L3 tag")
		}
	}
	return findings, skills
}

func TestA2ASkillsDeclareAuthority(t *testing.T) {
	total := 0
	for _, path := range goFilesUnder(t, a2aAdapterDir, false) {
		findings, n := skillAuthorityFindings(t, path, nil)
		total += n
		for _, f := range findings {
			t.Errorf("ARCHITECTURE VIOLATION (agent authority)\n  WHAT: %s\n  WHY:  every A2A skill declares exactly one level (.claude/rules/fleet/agent-authority.md); L4 needs an ADR of this context.\n  FIX:  add Tags: []string{..., \"authority:L1\"} (or L2, L3).", f)
		}
	}
	if total != 2 {
		t.Fatalf("found %d a2a.AgentSkill literals, want the 2 of ADR 0009: the sensor is looking in the wrong place", total)
	}
}

func TestA2ASkillAuthoritySensorBites(t *testing.T) {
	cases := map[string]int{
		`package p; var _ = a2a.AgentSkill{ID: "x", Tags: []string{"read", "authority:L1"}}`:         0,
		`package p; var _ = a2a.AgentSkill{ID: "x", Tags: []string{"write", "authority:L3"}}`:        0,
		`package p; var _ = a2a.AgentSkill{ID: "x", Tags: []string{"read"}}`:                         1,
		`package p; var _ = []a2a.AgentSkill{{ID: "x", Tags: []string{"authority:L2"}}}`:             0,
		`package p; var _ = []a2a.AgentSkill{{ID: "x"}}`:                                             1,
		`package p; var _ = a2a.AgentSkill{ID: "x"}`:                                                 1,
		`package p; var _ = a2a.AgentSkill{ID: "x", Tags: []string{"authority:L4"}}`:                 1,
		`package p; var _ = a2a.AgentSkill{ID: "x", Tags: []string{"authority:L1", "authority:L3"}}`: 1,
		`package p; var _ = a2a.AgentSkill{ID: "x", Tags: []string{"authority:l1"}}`:                 1,
	}
	for src, want := range cases {
		got, n := skillAuthorityFindings(t, "src.go", src)
		if len(got) != want || n != 1 {
			t.Errorf("%s: findings = %v (skills %d), want %d", src, got, n, want)
		}
	}
}

func TestA2ASensorsBite(t *testing.T) {
	badSources := map[string]string{
		"a cart write":           "package x\nvar _ = usecases.ReplaceCart\n",
		"a checkout opening":     "package x\nvar _ = usecases.OpenSession\n",
		"a REST adapter import":  "package x\nimport _ \"github.com/IQVO/storefront-bff/internal/adapters/inbound/http\"\n",
		"an MCP adapter import":  "package x\nimport _ \"github.com/IQVO/storefront-bff/internal/adapters/inbound/mcp\"\n",
		"an A2A client import":   "package x\nimport _ \"github.com/a2aproject/a2a-go/v2/a2aclient\"\n",
		"a database import":      "package x\nimport _ \"database/sql\"\n",
		"a pgx import":           "package x\nimport _ \"github.com/jackc/pgx/v5\"\n",
		"a kafka import":         "package x\nimport _ \"github.com/segmentio/kafka-go\"\n",
		"a write on Shop":        "package x\ntype Shop interface{ FindProductsWithDelivery(); PrepareCheckout(); CompleteCheckout() }\n",
		"a missing Shop method":  "package x\ntype Shop interface{ PrepareCheckout() }\n",
		"an unlisted rest ident": "package x\nvar _ = rest.NewSomething\n",
	}
	for name, src := range badSources {
		if got := a2aSourceViolations(t, "fixture.go", src); len(got) == 0 {
			t.Errorf("the allowlist sensor does not flag %s", name)
		}
	}
	good := "package x\n// usecases.ReplaceCart is only named here\nimport _ \"github.com/a2aproject/a2a-go/v2/a2asrv\"\n" +
		"var _ = usecases.FindParams{}\nvar _ = usecases.Actor{}\nvar _ = rest.New\n" +
		"type Shop interface{ PrepareCheckout(); FindProductsWithDelivery() }\n"
	if got := a2aSourceViolations(t, "fixture.go", good); len(got) != 0 {
		t.Errorf("false positive on the real wiring: %v", got)
	}
	if got := outboundA2AFindings(t, "fixture.go", "package x\nimport _ \"github.com/a2aproject/a2a-go/v2/a2aclient\"\n"); len(got) != 1 {
		t.Errorf("the outbound client sensor does not flag an a2aclient import: %v", got)
	}
	if got := outboundA2AFindings(t, "fixture.go", "package x\nimport _ \"github.com/a2aproject/a2a-go/v2/a2asrv\"\n"); len(got) != 0 {
		t.Errorf("the outbound client sensor flags the server SDK: %v", got)
	}
	for _, bad := range []string{`const skillCompleteCheckout = "complete_checkout"`, `const skillGetMe = "get_me"`, `const skillShopperAddress = "shopper_address"`, `const skillPlaceOrder = "place_order"`} {
		if got := skillIDFindings(t, "fixture.go", "package x\n"+bad+"\n"); len(got) == 0 {
			t.Errorf("the skill id sensor does not flag %s", bad)
		}
	}
	if got := skillIDFindings(t, "fixture.go", "package x\nconst (\n\tskillFindProducts = \"find_products_with_delivery\"\n\tskillPrepareCheckout = \"prepare_checkout\"\n)\n"); len(got) != 0 {
		t.Errorf("the skill id sensor flags the real skills: %v", got)
	}
}
