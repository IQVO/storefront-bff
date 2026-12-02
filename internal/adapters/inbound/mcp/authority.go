package mcp

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Authority levels (Agentic Standard v2, AS-1). Every registered tool declares
// exactly one of these in its Meta under authorityMetaKey; the fleet rule is
// .claude/rules/fleet/agent-authority.md.
//
// On this surface: L1 reads facts (search_catalog, get_product, get_cart,
// get_order_status); L2 recommends and changes nothing (rank_delivery_options, suggest_reorder);
// L3 changes the shopper's cart and expects the CALLER to hold a human's
// confirmation first (create_cart, update_cart, prepare_checkout). There is no
// L4: no tool here places an order, and an ADR of this context would have to
// grant any such envelope (ADR 0008 forbids it).
const (
	// authorityMetaKey is the tools/list _meta key carrying a tool's level.
	authorityMetaKey = "com.warehouse/authority"
	// authorityL1 reads facts and changes nothing.
	authorityL1 = "L1"
	// authorityL2 is a pure recommendation: computes a proposal, changes nothing.
	authorityL2 = "L2"
	// authorityL3 changes state; the caller is accountable and a human confirms.
	authorityL3 = "L3"
	// authorityL4 changes state inside an envelope an ADR of this context
	// grants; no such ADR exists here.
	authorityL4 = "L4" //nolint:unused // fleet-pinned shape; no L4 tool on this surface
)

// authorityMeta is the Meta a tool registers to declare its authority level.
func authorityMeta(level string) mcp.Meta {
	return mcp.Meta{authorityMetaKey: level}
}
