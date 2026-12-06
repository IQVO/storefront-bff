// Package reasoning holds the data that crosses the Reasoner port of the
// shopping assistant (docs/adr/0010): what the model is told (a Brief) and
// what it answers (a Reply). The port itself is an interface in
// internal/application/ports, which may hold interfaces only.
package reasoning

import (
	"errors"

	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

// Brief is everything a Reasoner may know for one turn: the transcript the
// page sent, the facts of the turn the use case states (destination, whether
// the shopper has a cart) and the tools it may call. Nothing else.
type Brief struct {
	// TurnID identifies the turn (the goal id of the control envelope).
	TurnID string
	// Messages is the validated transcript, oldest first, the shopper's last.
	Messages []assistant.Message
	// Facts are short statements about this turn, one per line, appended to
	// the adapter's own system prompt.
	Facts []string
	// Tools are the L1/L2 tools the model is offered; nothing else exists.
	Tools []ToolSpec
}

// ToolSpec is one tool offered to the model.
type ToolSpec struct {
	Name        string
	Description string
	Authority   assistant.Authority
	// InputSchema is the JSON schema of the arguments (an object).
	InputSchema map[string]any
}

// Reply is a Reasoner's answer to the turn.
type Reply struct {
	// Text is the reply to the shopper: plain text, no markup promised.
	Text string
	// Model names the model that answered, for telemetry.
	Model string
	// ToolCalls is the audit of every tool call the model asked for, in order.
	ToolCalls []ToolCall
	// InputTokens and OutputTokens are the model tokens the turn spent over
	// every round, as the provider counted them. A Reasoner that fails returns
	// what it spent before the failure, so the daily token budget counts it.
	InputTokens  int64
	OutputTokens int64
}

// ErrBreakerOpen is wrapped by a Reasoner's error when the model API's
// circuit breaker refused the call without sending it: the use case labels
// the fallback breaker_open.
var ErrBreakerOpen = errors.New("reasoning: the model API's circuit breaker is open")

// ErrReplyRefused is wrapped by an error when a model's reply may not reach
// the shopper (docs/adr/0012): it echoes the standing prompt or an
// instruction planted in tool data, or it claims a cart change or a purchase
// the assistant cannot make. Like any model failure, the use case answers
// with the deterministic responder instead.
var ErrReplyRefused = errors.New("reasoning: the model's reply was refused")

// ToolCall is one audited call: the tool and "ok" or why it failed. The
// arguments are not kept: they can carry what the shopper typed.
type ToolCall struct {
	Tool    string
	Outcome string
}
