package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/IQVO/storefront-bff/internal/application/errdesc"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// toolError builds a tool-level error "<slug>: <detail>". Returned from a
// handler it becomes an isError tool result, never a transport failure.
func toolError(slug, detail string) error {
	return fmt.Errorf("%s: %s", slug, detail)
}

// mapError turns a use-case error into the tool error the model sees, with the
// same slugs the REST edge uses as the last segment of its problem "type"
// (internal/adapters/inbound/http/problems.go). An upstream refusal keeps its
// own slug and a bounded detail (usecases.Refusal); an edge failure carries a
// fixed text; anything else is logged WITHOUT any request or response data
// and reported generically, so infrastructure details never reach the model.
func mapError(ctx context.Context, err error) error {
	var refusal *usecases.RefusalError
	switch {
	case errors.As(err, &refusal):
		return err
	case errors.Is(err, composition.ErrInvalid):
		return toolError("validation-failed", strings.TrimPrefix(err.Error(), composition.ErrInvalid.Error()+": "))
	case errors.Is(err, composition.ErrRouteNotAllowed):
		return toolError("route-not-allowed", "an upstream route is not on the storefront allowlist")
	case errors.Is(err, composition.ErrUpstreamTimeout):
		return toolError("gateway-timeout", "the request exceeded its time budget; retry with the same idempotencyKey if the tool takes one")
	case errors.Is(err, composition.ErrUpstreamUnavailable):
		return toolError("upstream-unavailable", "an upstream service is unavailable; retry with the same action")
	case errors.Is(err, context.Canceled):
		return toolError("client-closed-request", "the request was cancelled")
	}
	slog.ErrorContext(ctx, "mcp tool failed with an unexpected error", "error", errdesc.Log(err))
	return toolError("internal-error", "an unexpected internal error occurred")
}
