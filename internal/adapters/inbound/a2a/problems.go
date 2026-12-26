package a2a

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/IQVO/storefront-bff/internal/application/errdesc"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// statusClientClosed is the de-facto status for a caller that went away, as on
// the REST edge.
const statusClientClosed = 499

func newProblem(status int, slug, title, detail string) *problem {
	return &problem{Type: problemBase + slug, Title: title, Detail: detail, Status: status}
}

// The request-shape problems belong to A2A only; every other slug is the one the
// REST edge and the MCP surface use for the same outcome.

func problemMalformedRequest(detail string) *problem {
	return newProblem(http.StatusBadRequest, "malformed-skill-request", "Malformed skill request", detail)
}

func problemUnknownSkill(skill string) *problem {
	return newProblem(http.StatusBadRequest, "unknown-skill", "Unknown skill",
		fmt.Sprintf("skill %q is not offered by this agent; the Agent Card lists the supported skills", skill))
}

func problemInvalidArgument(detail string) *problem {
	return newProblem(http.StatusBadRequest, "invalid-argument", "Invalid skill argument", detail)
}

// problemFromError maps a use-case error to a problem answer with the SAME
// classification as the REST edge (problems.go writeError) and the MCP surface
// (mapError): an upstream refusal keeps its own status, slug and bounded text; an
// edge failure carries a fixed text; anything else is logged WITHOUT any request
// or response data and reported generically, so infrastructure details never reach
// the agent.
func problemFromError(ctx context.Context, err error) *problem {
	var refusal *usecases.RefusalError
	switch {
	case errors.As(err, &refusal):
		title := refusal.Title
		if title == "" {
			title = refusal.Slug
		}
		return newProblem(refusal.Status, refusal.Slug, title, refusal.Detail)
	case errors.Is(err, composition.ErrInvalid):
		return newProblem(http.StatusUnprocessableEntity, "validation-failed", "Validation failed",
			strings.TrimPrefix(err.Error(), composition.ErrInvalid.Error()+": "))
	case errors.Is(err, composition.ErrRouteNotAllowed):
		return newProblem(http.StatusInternalServerError, "route-not-allowed", "An upstream route is not on the storefront allowlist", "")
	case errors.Is(err, composition.ErrUpstreamTimeout):
		return newProblem(http.StatusGatewayTimeout, "gateway-timeout", "The request exceeded its time budget",
			"retry with the same idempotencyKey if the skill takes one")
	case errors.Is(err, composition.ErrUpstreamUnavailable):
		return newProblem(http.StatusServiceUnavailable, "upstream-unavailable", "An upstream service is unavailable; retry with the same action", "")
	case errors.Is(err, context.Canceled):
		return newProblem(statusClientClosed, "client-closed-request", "Client closed the request", "")
	default:
		slog.ErrorContext(ctx, "a2a skill failed with an unexpected error", "error", errdesc.Log(err))
		return newProblem(http.StatusInternalServerError, "internal-error", "Internal server error",
			"the skill failed; see server logs (trace id in the response metadata)")
	}
}
