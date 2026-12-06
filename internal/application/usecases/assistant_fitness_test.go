package usecases

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

// TestAssistantToolsAreTheL1AndL2ToolsOfTheMCPSurface pins AS-1 (docs/adr/0010):
// the model is offered exactly the L1/L2 tools of the MCP golden registry,
// under the same names and levels, plus the assistant's own L2
// propose_cart_line. An L3 tool can never reach the model. The golden is read
// as data, so the application layer does not import the MCP adapter.
func TestAssistantToolsAreTheL1AndL2ToolsOfTheMCPSurface(t *testing.T) {
	raw, err := os.ReadFile("../../adapters/inbound/mcp/testdata/tool_registry.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden []struct {
		Name string            `json:"name"`
		Meta map[string]string `json:"_meta"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	want := []string{"propose_cart_line=L2"}
	for _, tool := range golden {
		if level := tool.Meta["com.warehouse/authority"]; level == "L1" || level == "L2" {
			want = append(want, tool.Name+"="+level)
		}
	}
	var got []string
	for _, spec := range AssistantToolSpecs() {
		got = append(got, spec.Name+"="+string(spec.Authority))
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") || len(want) < 7 {
		t.Fatalf("assistant tools = %v\nwant (golden L1/L2 + propose_cart_line) = %v", got, want)
	}
}

func TestEveryOfferedToolHasAHandlerAndASchema(t *testing.T) {
	var names []string
	for _, tool := range assistant.Catalogue() {
		names = append(names, tool.Name)
		if toolHandlers[tool.Name] == nil {
			t.Errorf("%s has no handler", tool.Name)
		}
	}
	if len(toolHandlers) != len(names) || len(toolDocs) != len(names) {
		t.Fatalf("handlers %d, docs %d, catalogue %d", len(toolHandlers), len(toolDocs), len(names))
	}
	for _, spec := range AssistantToolSpecs() {
		if spec.Description == "" || spec.InputSchema["type"] != "object" || spec.InputSchema["additionalProperties"] != false {
			t.Errorf("%s: spec %+v", spec.Name, spec)
		}
	}
}

func TestBriefStatesTheTurnFacts(t *testing.T) {
	a := newTestAssistant(newFakeShop(), nil, 3)
	b := a.brief("turn-9", AssistantTurnInput{Messages: say("x"), PostalPrefix: "787"})
	want := []string{"You may make at most 3 tool calls in this turn.",
		"The shopper's delivery destination postal prefix is 787.", "The shopper has no cart yet."}
	if b.TurnID != "turn-9" || !slices.Equal(b.Facts, want) || len(b.Tools) != 7 || len(b.Messages) != 1 {
		t.Fatalf("brief = %+v", b)
	}
	in := AssistantTurnInput{Messages: say("x")}
	in.State.CartID = "c1"
	b = a.brief("t", in)
	if b.Facts[1] != "The shopper has not given a delivery destination." || !strings.HasPrefix(b.Facts[2], "The shopper has a cart") {
		t.Fatalf("facts = %v", b.Facts)
	}
}

// The turn and each tool call are spans with the GenAI and goal attributes,
// and the turn counter records source and outcome.
func TestAssistantTelemetry(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	reader := sdkmetric.NewManualReader()
	prevT, prevM := otel.GetTracerProvider(), otel.GetMeterProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetTracerProvider(prevT); otel.SetMeterProvider(prevM) })

	r := &scriptedReasoner{steps: []toolStep{step("search_catalog", "query", "kettle")}, reply: "ok"}
	if _, err := newTestAssistant(newFakeShop(), r, 0).TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")}); err != nil {
		t.Fatal(err)
	}
	attrs := spanAttributes(exp.GetSpans())
	expectAttrs(t, attrs["assistant.turn"], map[attribute.Key]string{"gen_ai.operation.name": "chat", "gen_ai.agent.name": "storefront-assistant",
		"gen_ai.request.model": "test-model", "warehouse.goal.id": "turn-1", "warehouse.goal.tool_calls": "1"})
	expectAttrs(t, attrs["execute_tool"], map[attribute.Key]string{"gen_ai.operation.name": "execute_tool",
		"gen_ai.tool.name": "search_catalog", "warehouse.authority": "L1"})
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	var m metricdata.Metrics
	for _, got := range rm.ScopeMetrics[0].Metrics {
		if got.Name == "storefront_bff.assistant.turns" {
			m = got
		}
	}
	point := m.Data.(metricdata.Sum[int64]).DataPoints[0]
	src, _ := point.Attributes.Value("source")
	out, _ := point.Attributes.Value("outcome")
	reason, _ := point.Attributes.Value("reason")
	if point.Value != 1 || src.AsString() != "model" || out.AsString() != "ok" || reason.AsString() != "none" || point.Attributes.Len() != 3 {
		t.Fatalf("metric = %+v", m)
	}
	expectAttrs(t, attrs["assistant.turn"], map[attribute.Key]string{"storefront.assistant.reason": "none"})
}

func spanAttributes(spans tracetest.SpanStubs) map[string]map[attribute.Key]string {
	attrs := map[string]map[attribute.Key]string{}
	for _, s := range spans {
		attrs[s.Name] = map[attribute.Key]string{}
		for _, kv := range s.Attributes {
			attrs[s.Name][kv.Key] = kv.Value.String()
		}
	}
	return attrs
}

func expectAttrs(t *testing.T, got, want map[attribute.Key]string) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("attribute %s = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
}
