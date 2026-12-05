package ports

import (
	"context"

	"github.com/IQVO/storefront-bff/internal/application/reasoning"
)

// Reasoner is the driven port behind which a model answers one turn of the
// shopping assistant (docs/adr/0010). It is told the transcript, the facts of
// the turn and the tools it may use, and it reaches those tools only through
// the ToolInvoker the use case hands it for this turn: it has no other
// actuator. Any error (a timeout, an open breaker, a refusal of the provider)
// makes the use case answer with the deterministic responder instead.
type Reasoner interface {
	Converse(ctx context.Context, brief reasoning.Brief, tools ToolInvoker) (reasoning.Reply, error)
}

// ToolInvoker runs one tool call of the turn on the model's behalf. It enforces
// the control envelope (offered tools only, the call budget, the repeat
// guard) and answers the tool's result as JSON text. An error is a refusal or
// a failed call whose text the model may read; it never ends the turn.
type ToolInvoker interface {
	Invoke(ctx context.Context, tool string, args map[string]any) (string, error)
}
