package config

import (
	"fmt"
	"strings"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// A2AConfig is the validated boot configuration of cmd/a2a (ADR 0009): the same
// six upstreams and budgets as the REST edge and the MCP server, the listen
// address of the A2A server, the absolute URL the Agent Card advertises and the
// web storefront the hand-off URL points into. There is no database, no broker
// and no peer agent: nothing else is read.
type A2AConfig struct {
	Addr      string
	Upstreams map[composition.Service]string
	Budgets   composition.Budgets
	// AgentURL is the absolute URL agent clients dial (A2A_AGENT_URL), advertised on the card.
	AgentURL string
	// WebURL is the absolute URL of the web storefront (STOREFRONT_WEB_URL),
	// the base of the continue_url prepare_checkout returns.
	WebURL string
}

// LoadA2A reads and validates the environment of cmd/a2a. Every problem is
// reported together. A2A_AGENT_URL and STOREFRONT_WEB_URL have no default: a card
// that advertises nothing dialable and a hand-off that points nowhere are worse
// than a server that refuses to boot.
func LoadA2A(getenv func(string) string) (A2AConfig, error) {
	cfg := A2AConfig{Addr: valueOr(getenv("A2A_ADDR"), ":8093")}
	var problems []string
	cfg.Upstreams, cfg.Budgets, problems = loadShared(getenv)
	var ok bool
	if cfg.AgentURL, ok = absoluteURL(getenv, "A2A_AGENT_URL", &problems); !ok {
		cfg.AgentURL = ""
	}
	if cfg.WebURL, ok = absoluteURL(getenv, "STOREFRONT_WEB_URL", &problems); !ok {
		cfg.WebURL = ""
	}
	if len(problems) > 0 {
		return A2AConfig{}, fmt.Errorf("invalid configuration: %s", strings.Join(problems, "; "))
	}
	return cfg, nil
}

// absoluteURL reads a required absolute http(s) URL variable, recording what is wrong with it.
func absoluteURL(getenv func(string) string, name string, problems *[]string) (string, bool) {
	v := strings.TrimSpace(getenv(name))
	switch {
	case v == "":
		*problems = append(*problems, name+" is required")
	case !composition.ValidWebBase(v):
		*problems = append(*problems, name+" must be an absolute http(s) URL without user info, query or fragment")
	default:
		return v, true
	}
	return "", false
}
