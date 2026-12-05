package config

import (
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

func mcpEnv(extra map[string]string) func(string) string {
	m := map[string]string{
		"PRODUCT_DISCOVERY_URL": "http://pd", "DELIVERY_PROMISE_URL": "http://dp", "SHOPPING_CART_URL": "http://sc",
		"CHECKOUT_URL": "http://co", "CUSTOMER_ORDERING_URL": "http://cu", "PRICING_URL": "http://pr",
		"STOREFRONT_WEB_URL": "https://shop.example",
	}
	for k, v := range extra {
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

func TestLoadMCPDefaults(t *testing.T) {
	cfg, err := LoadMCP(mcpEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":8090" || cfg.WebURL != "https://shop.example" || cfg.Budgets != composition.DefaultBudgets() ||
		cfg.Upstreams[composition.Pricing] != "http://pr" || len(cfg.Upstreams) != 6 {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestLoadMCPOverrides(t *testing.T) {
	cfg, err := LoadMCP(mcpEnv(map[string]string{"MCP_ADDR": ":9999", "BUDGET_QUERY_MS": "1500", "STOREFRONT_WEB_URL": " http://localhost:8081/store "}))
	if err != nil || cfg.Addr != ":9999" || cfg.Budgets.Query != 1500*time.Millisecond || cfg.WebURL != "http://localhost:8081/store" {
		t.Fatalf("cfg = %+v err = %v", cfg, err)
	}
}

func TestLoadMCPReportsEveryProblemTogether(t *testing.T) {
	_, err := LoadMCP(func(k string) string {
		if k == "BUDGET_COMMAND_MS" {
			return "0"
		}
		return ""
	})
	if err == nil {
		t.Fatal("empty environment accepted")
	}
	for _, want := range []string{"PRODUCT_DISCOVERY_URL is required", "PRICING_URL is required", "STOREFRONT_WEB_URL is required", "BUDGET_COMMAND_MS must be a positive"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestLoadMCPRefusesARelativeOrDecoratedWebURL(t *testing.T) {
	for _, bad := range []string{"shop.example", "/store", "ftp://shop.example", "https://u:p@shop.example", "https://shop.example?x=1", "https://shop.example/#a"} {
		_, err := LoadMCP(mcpEnv(map[string]string{"STOREFRONT_WEB_URL": bad}))
		if err == nil || !strings.Contains(err.Error(), "STOREFRONT_WEB_URL must be an absolute") {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
}
