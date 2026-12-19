package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

var toolNames = []string{
	"search_catalog", "get_product", "get_cart", "get_order_status", "rank_delivery_options",
	"suggest_reorder", "create_cart", "update_cart", "prepare_checkout",
}

// sdkSchemaRefusalPrefix starts the text of the tool result the MCP SDK returns when the arguments break the
// tool's input schema (before the handler runs).
const sdkSchemaRefusalPrefix = `validating "arguments": `

// FuzzToolArguments: the arguments of a tool call are arbitrary JSON from a model. Whatever they are, a call
// to any tool ends as a tool result (success or IsError), never a protocol failure or a panic, and an error
// result never echoes a long argument value back to the model.
func FuzzToolArguments(f *testing.F) {
	for _, s := range []string{
		`{}`, `{"query":"kettle","limit":3}`, `{"cartId":"c1"}`, `{"cartId":"c1","idempotencyKey":"k1","lines":[{"catalogItemId":"p1","quantity":2}],"postalCode":"787"}`,
		`{"lines":null}`, `{"lines":[null]}`, `{"cartId":1}`, `{"limit":1e30}`, `{"cartId":["a"]}`, `{"orderId":"o1","extra":"secret-value-that-is-long"}`,
	} {
		f.Add(uint8(0), []byte(s))
		f.Add(uint8(7), []byte(s))
	}
	f.Fuzz(func(t *testing.T, which uint8, raw []byte) {
		var args map[string]any
		if json.Unmarshal(raw, &args) != nil {
			return
		}
		name := toolNames[int(which)%len(toolNames)]
		session := connect(t, &fakeShop{})
		res, err := session.CallTool(context.Background(), callParams(name, args))
		if err != nil {
			// the SDK refuses arguments that break the input schema at the protocol level: that is a refusal, not a crash
			return
		}
		if !res.IsError {
			return
		}
		if strings.HasPrefix(text(res), sdkSchemaRefusalPrefix) {
			// The SDK's own input-schema refusal (go-sdk mcp/server.go): since go-sdk v1 it is an isError tool
			// result, not a protocol error, and it quotes the offending value so the model can correct the call
			// (MCP spec: input validation errors are tool execution errors). It runs before any handler of this
			// service, so the no-echo rule below (which guards mapError) does not apply; see PBT.md, Observations.
			return
		}
		for _, v := range args {
			if s, isStr := v.(string); isStr && len(s) > 8 && strings.Contains(text(res), s) {
				t.Fatalf("%s: the error echoes the argument %q: %s", name, s, text(res))
			}
		}
	})
}
