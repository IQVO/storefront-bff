package assistant

import (
	"encoding/json"
	"slices"
)

// Authority is the level a tool acts at (fleet agent-authority rule). The
// assistant's model is offered L1 (read) and L2 (advise) tools only: a cart
// change is a proposal the shopper confirms with a click, never an L3 call.
type Authority string

// The two levels the assistant offers.
const (
	L1 Authority = "L1"
	L2 Authority = "L2"
)

// The tool names. The six shared with the MCP surface (docs/adr/0008, 0009)
// keep its exact names and meaning; propose_cart_line is the assistant's own.
const (
	ToolSearchCatalog       = "search_catalog"
	ToolGetProduct          = "get_product"
	ToolGetCart             = "get_cart"
	ToolGetOrderStatus      = "get_order_status"
	ToolRankDeliveryOptions = "rank_delivery_options"
	ToolSuggestReorder      = "suggest_reorder"
	ToolProposeCartLine     = "propose_cart_line"
)

// Tool is one entry of the closed catalogue.
type Tool struct {
	Name      string
	Authority Authority
}

var catalogue = []Tool{
	{ToolSearchCatalog, L1},
	{ToolGetProduct, L1},
	{ToolGetCart, L1},
	{ToolGetOrderStatus, L1},
	{ToolRankDeliveryOptions, L2},
	{ToolSuggestReorder, L2},
	{ToolProposeCartLine, L2},
}

// Catalogue is every tool the model may call, in a stable order.
func Catalogue() []Tool { return slices.Clone(catalogue) }

// AuthorityOf is the authority of an offered tool; false for any other name
// (an L3 tool of the MCP surface included).
func AuthorityOf(name string) (Authority, bool) {
	for _, t := range catalogue {
		if t.Name == name {
			return t.Authority, true
		}
	}
	return "", false
}

// DefaultMaxToolCalls is the tool-call budget of one turn.
const DefaultMaxToolCalls = 8

// Refusal says why the envelope refused a tool call ("" admits it).
type Refusal string

// The envelope's answers.
const (
	Admitted          Refusal = ""
	RefusedNotOffered Refusal = "tool-not-offered"
	RefusedBudget     Refusal = "tool-budget-exhausted"
	RefusedRepeat     Refusal = "repeated-tool-call"
)

// Envelope is the control envelope of one turn: a budget of tool calls and a
// repeat guard (the same tool with the same arguments twice in one turn is
// refused). The deadline is the caller's context. Not safe for concurrent use.
type Envelope struct {
	maxCalls int
	used     int
	seen     map[string]bool
}

// NewEnvelope builds the envelope of one turn; a budget of zero or less means
// DefaultMaxToolCalls.
func NewEnvelope(maxCalls int) *Envelope {
	if maxCalls < 1 {
		maxCalls = DefaultMaxToolCalls
	}
	return &Envelope{maxCalls: maxCalls, seen: map[string]bool{}}
}

// Admit spends one call of the budget on tool with the given canonical
// arguments, or says why it may not run. A refused call spends nothing.
func (e *Envelope) Admit(tool, canonicalArgs string) Refusal {
	if _, ok := AuthorityOf(tool); !ok {
		return RefusedNotOffered
	}
	if e.used >= e.maxCalls {
		return RefusedBudget
	}
	key := tool + "\x00" + canonicalArgs
	if e.seen[key] {
		return RefusedRepeat
	}
	e.seen[key] = true
	e.used++
	return Admitted
}

// Used is the number of calls admitted so far.
func (e *Envelope) Used() int { return e.used }

// MaxCalls is the budget of the turn.
func (e *Envelope) MaxCalls() int { return e.maxCalls }

// CanonicalArgs is the canonical form of a tool call's arguments, the key of
// the repeat guard: JSON with sorted keys, "{}" for none.
func CanonicalArgs(args map[string]any) string {
	if len(args) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	return string(raw)
}
