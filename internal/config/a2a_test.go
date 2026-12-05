package config

import (
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

func a2aEnv(extra map[string]string) func(string) string {
	m := map[string]string{"A2A_AGENT_URL": "http://storefront-bff-a2a.warehouse-systems.svc.cluster.local:8093/"}
	for k, v := range extra {
		m[k] = v
	}
	base := mcpEnv(m)
	return func(k string) string { return base(k) }
}

func TestLoadA2ADefaults(t *testing.T) {
	cfg, err := LoadA2A(a2aEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":8093" || cfg.AgentURL != "http://storefront-bff-a2a.warehouse-systems.svc.cluster.local:8093/" || cfg.WebURL != "https://shop.example" ||
		cfg.Budgets != composition.DefaultBudgets() || len(cfg.Upstreams) != 6 {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestLoadA2AOverrides(t *testing.T) {
	cfg, err := LoadA2A(a2aEnv(map[string]string{"A2A_ADDR": ":9093", "BUDGET_QUERY_MS": "1500", "A2A_AGENT_URL": " https://agents.example/api/a2a/storefront-bff "}))
	if err != nil || cfg.Addr != ":9093" || cfg.Budgets.Query != 1500*time.Millisecond || cfg.AgentURL != "https://agents.example/api/a2a/storefront-bff" {
		t.Fatalf("cfg = %+v err = %v", cfg, err)
	}
}

func TestLoadA2AReportsEveryProblemTogether(t *testing.T) {
	_, err := LoadA2A(func(string) string { return "" })
	if err == nil {
		t.Fatal("empty environment accepted")
	}
	for _, want := range []string{"A2A_AGENT_URL is required", "STOREFRONT_WEB_URL is required", "PRODUCT_DISCOVERY_URL is required", "PRICING_URL is required"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestLoadA2ARefusesARelativeOrDecoratedURLs(t *testing.T) {
	for _, name := range []string{"A2A_AGENT_URL", "STOREFRONT_WEB_URL"} {
		for _, bad := range []string{"agent.example", "/a2a", "ftp://agent.example", "https://u:pw@agent.example", "https://agent.example?x=1", "https://agent.example/#a"} {
			_, err := LoadA2A(a2aEnv(map[string]string{name: bad}))
			if err == nil || !strings.Contains(err.Error(), name+" must be an absolute") {
				t.Errorf("%s=%q: err = %v", name, bad, err)
			}
		}
	}
}

// The agent reads nothing a database or a broker would need.
func TestLoadA2AReadsNoDatabaseOrBrokerVariable(t *testing.T) {
	var asked []string
	_, _ = LoadA2A(func(k string) string {
		asked = append(asked, k)
		return a2aEnv(nil)(k)
	})
	for _, k := range asked {
		if strings.Contains(k, "DATABASE") || strings.Contains(k, "KAFKA") || strings.Contains(k, "BROKER") {
			t.Errorf("LoadA2A read %s", k)
		}
	}
}
