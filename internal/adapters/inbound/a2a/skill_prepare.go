package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// viaA2A is the surface this adapter stamps on its writes, set by the adapter and
// never by the caller. This service has no event to carry an `initiated_by`; the
// attribution is the trace span attribute `initiated_by.via` and the key
// namespace below.
const viaA2A = "a2a"

// keyNamespace prefixes the caller's idempotencyKey before it becomes the
// upstream key (composition.MintKey), so a key used on the MCP surface for the same
// cart is another request here, exactly like the `a2a.` fingerprint prefix of the
// other agents. The prefix is part of the 128-character bound.
const keyNamespace = "a2a."

// maxSkillKeyLen is the longest idempotencyKey the skill accepts: the shared bound
// minus the namespace.
const maxSkillKeyLen = composition.MaxClientKeyLen - len(keyNamespace)

// prepareCheckoutArgs are the arguments of prepare_checkout, the names of the MCP
// tool. There is nothing else to give: no shopper, no address, no payment method.
type prepareCheckoutArgs struct {
	CartID         string `json:"cartId"`
	IdempotencyKey string `json:"idempotencyKey"`
}

// prepareCheckout is the L3 write skill: it runs the SAME use case as the MCP tool
// prepare_checkout (Gateway.PrepareCheckout) with the same keyed quote refresh, and
// returns the status, the messages and the continue URL where the SHOPPER confirms.
// It does not complete a checkout and nothing here can: there is no seam for it.
//
// The guard: the idempotencyKey is required and shaped before any use case runs, and
// is namespaced so the A2A and MCP surfaces never share an upstream key.
func (d Deps) prepareCheckout(ctx context.Context, rawArgs json.RawMessage) (skillDTO, *problem) {
	var args prepareCheckoutArgs
	if err := decodeStrict(rawArgs, &args); err != nil {
		return skillDTO{}, problemInvalidArgument(fmt.Sprintf("arguments: %v", err))
	}
	if strings.TrimSpace(args.CartID) == "" {
		return skillDTO{}, problemInvalidArgument("cartId is required")
	}
	if args.IdempotencyKey == "" {
		return skillDTO{}, problemInvalidArgument("idempotencyKey is required: a new random value (1 to 124 visible ASCII characters) for each intended preparation, reused only to retry it")
	}
	if len(args.IdempotencyKey) > maxSkillKeyLen || !composition.ValidClientKey(args.IdempotencyKey) {
		return skillDTO{}, problemInvalidArgument(fmt.Sprintf("idempotencyKey must be 1 to %d visible ASCII characters", maxSkillKeyLen))
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("initiated_by.via", viaA2A))
	prepared, err := d.Shop.PrepareCheckout(ctx, usecases.Actor{IdempotencyKey: keyNamespace + args.IdempotencyKey}, args.CartID, d.WebURL)
	if err != nil {
		return skillDTO{}, problemFromError(ctx, err)
	}
	dto := toCheckoutDTO(prepared)
	return skillDTO{Checkout: &dto, summary: summarizeCheckout(dto)}, nil
}
