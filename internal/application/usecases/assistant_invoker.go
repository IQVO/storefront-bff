package usecases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"unicode"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// turnInvoker runs the model's tool calls of one turn in-process, inside the
// control envelope, and collects what the turn returns: the products the tools
// showed, the proposals and whether the shopper's cart is ready for checkout.
type turnInvoker struct {
	mu        sync.Mutex
	shop      AssistantShop
	in        AssistantTurnInput
	env       *assistant.Envelope
	basket    assistant.Basket
	cartReady bool
}

func newTurnInvoker(shop AssistantShop, in AssistantTurnInput, maxCalls int) *turnInvoker {
	return &turnInvoker{shop: shop, in: in, env: assistant.NewEnvelope(maxCalls)}
}

// toolHandler runs one offered tool with its raw arguments.
type toolHandler func(t *turnInvoker, ctx context.Context, args map[string]any) (any, error)

// toolHandlers holds one handler per tool of assistant.Catalogue (a test pins
// the two sets together).
var toolHandlers = map[string]toolHandler{
	assistant.ToolSearchCatalog:       (*turnInvoker).searchCatalog,
	assistant.ToolGetProduct:          (*turnInvoker).getProduct,
	assistant.ToolGetCart:             (*turnInvoker).getCart,
	assistant.ToolGetOrderStatus:      (*turnInvoker).getOrderStatus,
	assistant.ToolRankDeliveryOptions: (*turnInvoker).rankDeliveryOptions,
	assistant.ToolSuggestReorder:      (*turnInvoker).suggestReorder,
	assistant.ToolProposeCartLine:     (*turnInvoker).proposeCartLine,
}

// Invoke implements ports.ToolInvoker: one execute_tool span per call; a tool
// that is not offered (any L3 tool), a call past the budget or a repeated call
// is refused before anything runs.
func (t *turnInvoker) Invoke(ctx context.Context, tool string, args map[string]any) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ctx, span := otel.Tracer(assistantScope).Start(ctx, "execute_tool", trace.WithAttributes(
		attribute.String("gen_ai.operation.name", "execute_tool"),
		attribute.String("gen_ai.tool.name", spanToolName(tool)),
	))
	defer span.End()
	if authority, ok := assistant.AuthorityOf(tool); ok {
		span.SetAttributes(attribute.String("warehouse.authority", string(authority)))
	}
	if refusal := t.env.Admit(tool, assistant.CanonicalArgs(args)); refusal != assistant.Admitted {
		span.SetStatus(codes.Error, string(refusal))
		return "", refusalError(refusal)
	}
	out, err := toolHandlers[tool](t, ctx, args)
	if err != nil {
		span.SetStatus(codes.Error, "tool call failed")
		return "", toolFailure(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", errors.New("internal-error: the tool result could not be encoded")
	}
	return string(raw), nil
}

// maxSpanToolName bounds a tool name the model invented on the span.
const maxSpanToolName = 64

// spanToolName is the tool name as telemetry records it: an offered name as
// is, any other name (untrusted model text) without control characters and
// cut to 64 runes (docs/adr/0012).
func spanToolName(tool string) string {
	if _, ok := assistant.AuthorityOf(tool); ok {
		return tool
	}
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, tool)
	return cutRunes(clean, maxSpanToolName)
}

func (t *turnInvoker) used() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.env.Used()
}

// turn builds the answer from what the tools collected.
func (t *turnInvoker) turn(turnID, reply, source string) views.AssistantTurn {
	t.mu.Lock()
	defer t.mu.Unlock()
	return turnOf(turnID, reply, &t.basket, t.cartReady, source)
}

// turnOf maps a basket to the answer of the edge.
func turnOf(turnID, reply string, b *assistant.Basket, cartReady bool, source string) views.AssistantTurn {
	out := views.AssistantTurn{TurnID: turnID, Reply: reply, Source: source,
		Products: []views.AssistantProduct{}, Proposals: []views.CartProposal{}}
	for _, p := range b.Products() {
		out.Products = append(out.Products, views.AssistantProduct{ID: p.ID, Title: p.Title, PriceMinor: p.PriceMinor,
			Currency: p.Currency, InStock: p.InStock, Purchasable: p.Purchasable, ImageURL: p.ImageURL})
	}
	for _, p := range b.Proposals() {
		out.Proposals = append(out.Proposals, views.CartProposal{Kind: views.ProposalKindAddToCart, ProductID: p.ProductID,
			Title: p.Title, Quantity: p.Quantity, Reason: p.Reason})
	}
	if h, ok := assistant.ChooseHandoff(cartReady, len(out.Proposals) > 0); ok {
		out.Handoff = &views.AssistantHandoff{Kind: string(h.Kind), Path: h.Path}
	}
	return out
}

// decodeArgs reads the model's arguments into dst strictly: an unknown name or
// a wrong type is refused, never ignored.
func decodeArgs(args map[string]any, dst any) error {
	raw := []byte("{}")
	if len(args) > 0 {
		var err error
		if raw, err = json.Marshal(args); err != nil {
			return composition.Invalid("the arguments are not a JSON object")
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return composition.Invalid("the arguments do not match the tool's input schema")
	}
	return nil
}

// refusalError is what the model reads when the envelope refuses a call.
func refusalError(r assistant.Refusal) error {
	text := map[assistant.Refusal]string{
		assistant.RefusedNotOffered: "this assistant has no such tool; it cannot change a cart: suggest lines with propose_cart_line",
		assistant.RefusedBudget:     "the tool-call budget of this turn is spent; answer the shopper with what you have",
		assistant.RefusedRepeat:     "this exact call was already made in this turn; use its result",
	}[r]
	return errors.New(string(r) + ": " + text)
}

// toolFailure turns a use case failure into the text the model reads: the
// edge slugs of the REST and MCP surfaces, never a cause.
func toolFailure(err error) error {
	var refusal *RefusalError
	if errors.As(err, &refusal) {
		return refusal
	}
	if errors.Is(err, composition.ErrInvalid) {
		return errors.New("validation-failed: " + trimInvalid(err))
	}
	if errors.Is(err, composition.ErrUpstreamTimeout) {
		return errors.New("gateway-timeout: the store did not answer in time")
	}
	if errors.Is(err, composition.ErrUpstreamUnavailable) {
		return errors.New("upstream-unavailable: the store cannot answer right now")
	}
	return errors.New("internal-error: the tool failed")
}

func trimInvalid(err error) string {
	return strings.TrimPrefix(err.Error(), composition.ErrInvalid.Error()+": ")
}
