package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// tracerName is the OTel instrumentation scope for MCP tool spans.
const tracerName = "github.com/IQVO/storefront-bff/internal/adapters/inbound/mcp"

const methodCallTool = "tools/call"

// spanTool bounds the tool name used on spans: it is client-chosen text.
func spanTool(name string) string {
	switch name {
	case "search_catalog", "get_product", "get_cart", "get_order_status", "rank_delivery_options",
		"suggest_reorder", "create_cart", "update_cart", "prepare_checkout":
		return name
	}
	return "unknown"
}

// traceToolCalls gives every tools/call one span, including a call the SDK
// refuses before the handler runs (unknown tool, arguments off the schema).
// Errors are marked without their text: it can quote the arguments.
func traceToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		params, isCall := req.GetParams().(*mcp.CallToolParamsRaw)
		if method != methodCallTool || !isCall {
			return next(ctx, method, req)
		}
		name := spanTool(params.Name)
		ctx, span := otel.Tracer(tracerName).Start(ctx, "mcp.tool "+name,
			trace.WithAttributes(attribute.String("mcp.tool.name", name)))
		defer span.End()
		res, err := next(ctx, method, req)
		if result, ok := res.(*mcp.CallToolResult); err != nil || (ok && result != nil && result.IsError) {
			span.SetStatus(codes.Error, "tool call failed")
		}
		return res, err
	}
}
