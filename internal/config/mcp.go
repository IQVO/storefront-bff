package config

import (
	"fmt"
	"strings"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// MCPConfig is the validated boot configuration of cmd/mcp: the same six
// upstreams and budgets as the REST edge, the listen address of the MCP
// server and the web storefront the hand-off URL points into.
type MCPConfig struct {
	Addr      string
	Upstreams map[composition.Service]string
	Budgets   composition.Budgets
	// WebURL is the absolute URL of the web storefront (STOREFRONT_WEB_URL),
	// the base of the continue_url prepare_checkout returns.
	WebURL string
}

// LoadMCP reads and validates the environment of cmd/mcp. Every problem is
// reported together; STOREFRONT_WEB_URL has no default because a hand-off
// that points nowhere is worse than a server that refuses to boot.
func LoadMCP(getenv func(string) string) (MCPConfig, error) {
	cfg := MCPConfig{Addr: valueOr(getenv("MCP_ADDR"), ":8090")}
	var problems []string
	cfg.Upstreams, cfg.Budgets, problems = loadShared(getenv)
	switch v := strings.TrimSpace(getenv("STOREFRONT_WEB_URL")); {
	case v == "":
		problems = append(problems, "STOREFRONT_WEB_URL is required")
	case !composition.ValidWebBase(v):
		problems = append(problems, "STOREFRONT_WEB_URL must be an absolute http(s) URL without user info, query or fragment")
	default:
		cfg.WebURL = v
	}
	if len(problems) > 0 {
		return MCPConfig{}, fmt.Errorf("invalid configuration: %s", strings.Join(problems, "; "))
	}
	return cfg, nil
}
