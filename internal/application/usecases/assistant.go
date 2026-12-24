package usecases

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/IQVO/storefront-bff/internal/application/ports"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// assistantScope is the instrumentation scope of the assistant's spans and
// metric; assistantAgentName is its gen_ai.agent.name.
const (
	assistantScope     = "github.com/IQVO/storefront-bff/internal/application/usecases/assistant"
	assistantAgentName = "storefront-assistant"
	// maxReplyRunes bounds the reply a model may give the shopper.
	maxReplyRunes = 4000
	// DefaultAssistantTurnBudget is the time budget of one turn.
	DefaultAssistantTurnBudget = 25 * time.Second
)

// AssistantShop is the narrow set of agent use cases the assistant's tools run
// in-process: the read and advice use cases behind the MCP surface's L1 and L2
// tools (docs/adr/0008, 0009). *Gateway implements it. There is no cart write.
type AssistantShop interface {
	SearchCatalog(ctx context.Context, p SearchParams) (views.SearchResult, error)
	ProductForDestination(ctx context.Context, productID, postalCode string) (views.ProductDetail, error)
	ReadCart(ctx context.Context, cartID string) (views.Cart, error)
	OrderStatus(ctx context.Context, orderID, checkoutID string) (views.Order, error)
	RankDelivery(ctx context.Context, cartID string) (views.DeliveryRanking, error)
	SuggestReorder(ctx context.Context, orderID string) (views.ReorderSuggestion, error)
}

// AssistantConfig configures the assistant use case.
type AssistantConfig struct {
	// Reasoner answers turns with a model. Nil: every turn is answered by the
	// deterministic responder (ASSISTANT_REASONER=deterministic).
	Reasoner ports.Reasoner
	// Model names the model for telemetry (gen_ai.request.model).
	Model string
	// MaxToolCalls is the tool-call budget of one turn (default 8).
	MaxToolCalls int
	// TurnBudget is the time budget of one turn (default 25 s).
	TurnBudget time.Duration
	// FallbackReserve is the part of the turn budget kept for the
	// deterministic answer when the model fails (the query budget).
	FallbackReserve time.Duration
	// DailyTokenBudget is the model tokens (input + output) this pod may
	// spend per UTC day (ASSISTANT_DAILY_TOKEN_BUDGET, default 2000000); once
	// spent, turns are answered deterministically until 00:00 UTC.
	DailyTokenBudget int64
	// Logger receives one line per fallback; never a message text.
	Logger *slog.Logger
}

// Assistant is the conversational shopping assistant (docs/adr/0010).
type Assistant struct {
	shop     AssistantShop
	cfg      AssistantConfig
	newID    func() string
	turns    metric.Int64Counter
	feedback metric.Int64Counter
	tokens   *tokenLedger
}

// NewAssistant builds the use case over the agent use cases.
func NewAssistant(shop AssistantShop, cfg AssistantConfig) *Assistant {
	if cfg.MaxToolCalls < 1 {
		cfg.MaxToolCalls = assistant.DefaultMaxToolCalls
	}
	if cfg.TurnBudget <= 0 {
		cfg.TurnBudget = DefaultAssistantTurnBudget
	}
	if cfg.FallbackReserve <= 0 {
		cfg.FallbackReserve = composition.DefaultBudgets().Query
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	meter := otel.Meter(assistantScope)
	turns, _ := meter.Int64Counter("storefront_bff.assistant.turns",
		metric.WithDescription("Assistant turns answered, by source (model, deterministic), outcome (ok, fallback, error) and reason "+
			"(none, model_failed, timeout, breaker_open, budget_exhausted, deterministic_configured)."))
	tokens := newTokenLedger(cfg.DailyTokenBudget)
	observeBudget(meter, tokens)
	return &Assistant{shop: shop, cfg: cfg, newID: newTurnID, turns: turns, feedback: newFeedbackCounter(meter), tokens: tokens}
}

// AssistantTurnInput is one turn as the edge received it: the transcript, the
// optional destination and the cookie state (never set by this use case).
type AssistantTurnInput struct {
	Messages     []assistant.Message
	PostalPrefix string
	State        composition.State
}

// TakeAssistantTurn answers the shopper's last message. A model failure is not
// an error: the deterministic responder answers instead. Only an invalid turn
// (422) or a failing catalog search of that responder (503/504) is an error.
func (a *Assistant) TakeAssistantTurn(ctx context.Context, in AssistantTurnInput) (views.AssistantTurn, error) {
	if err := validateTurn(in); err != nil {
		return views.AssistantTurn{}, err
	}
	turnID := a.newID()
	ctx, cancel := context.WithTimeout(ctx, a.cfg.TurnBudget)
	defer cancel()
	ctx, span := otel.Tracer(assistantScope).Start(ctx, "assistant.turn", trace.WithAttributes(
		attribute.String("gen_ai.operation.name", "chat"),
		attribute.String("gen_ai.agent.name", assistantAgentName),
		attribute.String("gen_ai.request.model", a.modelName()),
		attribute.String("warehouse.goal.id", turnID),
	))
	defer span.End()
	res, err := a.answer(ctx, turnID, in)
	span.SetAttributes(attribute.Int("warehouse.goal.tool_calls", res.calls), attribute.String("storefront.assistant.outcome", res.outcome),
		attribute.String("storefront.assistant.reason", res.reason))
	source := res.turn.Source
	if err != nil {
		source = views.SourceDeterministic
		span.SetStatus(codes.Error, "assistant turn failed")
	}
	a.turns.Add(ctx, 1, metric.WithAttributes(attribute.String("source", source), attribute.String("outcome", res.outcome),
		attribute.String("reason", res.reason)))
	return res.turn, err
}

// turnResult is how a turn ended: the answer, the tool calls the model made,
// the outcome (ok, fallback, error) and the reason label.
type turnResult struct {
	turn    views.AssistantTurn
	calls   int
	outcome string
	reason  string
}

// answer asks the model when one is configured and the daily token budget
// allows, and falls back to the deterministic responder otherwise or on any
// model failure.
func (a *Assistant) answer(ctx context.Context, turnID string, in AssistantTurnInput) (turnResult, error) {
	res := turnResult{outcome: "ok", reason: a.modelGate()}
	if res.reason == ReasonNone && a.tryModel(ctx, turnID, in, &res) {
		return res, nil
	}
	if res.reason == ReasonBudgetExhausted {
		res.outcome = "fallback"
		a.cfg.Logger.WarnContext(ctx, "assistant daily token budget exhausted; answered deterministically",
			"turn_id", turnID, "reason", ReasonBudgetExhausted)
	}
	turn, err := a.deterministic(ctx, turnID, in)
	res.turn = turn
	if err != nil {
		res.outcome = "error"
		return res, err
	}
	return res, nil
}

// modelGate is ReasonNone when the model may answer, else why it may not.
func (a *Assistant) modelGate() string {
	if a.cfg.Reasoner == nil {
		return ReasonDeterministicConfigured
	}
	if !a.tokens.allow() {
		return ReasonBudgetExhausted
	}
	return ReasonNone
}

// tryModel runs the model; on failure it records the fallback in res and
// reports false.
func (a *Assistant) tryModel(ctx context.Context, turnID string, in AssistantTurnInput, res *turnResult) bool {
	turn, used, err := a.converse(ctx, turnID, in)
	res.calls = used
	if err == nil {
		res.turn = turn
		return true
	}
	res.outcome, res.reason = "fallback", fallbackReason(err)
	a.cfg.Logger.WarnContext(ctx, "assistant model unavailable; answered deterministically",
		"turn_id", turnID, "reason", reasonerFailure(err), "tool_calls", used)
	return false
}

var errEmptyReply = errors.New("the model answered no text")

// errCartActionClaim refuses a reply claiming a cart change or a purchase the
// assistant cannot make (docs/adr/0012).
var errCartActionClaim = fmt.Errorf("%w: it claims a cart change or a purchase", reasoning.ErrReplyRefused)

// converse runs the model under the turn budget minus the fallback reserve.
func (a *Assistant) converse(ctx context.Context, turnID string, in AssistantTurnInput) (views.AssistantTurn, int, error) {
	rctx, cancel := context.WithTimeout(ctx, a.reasonerBudget())
	defer cancel()
	inv := newTurnInvoker(a.shop, in, a.cfg.MaxToolCalls)
	reply, err := a.cfg.Reasoner.Converse(rctx, a.brief(turnID, in), inv)
	a.tokens.spend(reply.InputTokens + reply.OutputTokens)
	used := inv.used()
	if err != nil {
		return views.AssistantTurn{}, used, err
	}
	text := strings.TrimSpace(reply.Text)
	if text == "" {
		return views.AssistantTurn{}, used, errEmptyReply
	}
	if assistant.ClaimsCartAction(text) {
		return views.AssistantTurn{}, used, errCartActionClaim
	}
	return inv.turn(turnID, cutRunes(text, maxReplyRunes), views.SourceModel), used, nil
}

// reasonerBudget leaves the fallback reserve to the deterministic answer, and
// the model at least half of the turn.
func (a *Assistant) reasonerBudget() time.Duration {
	budget := a.cfg.TurnBudget - a.cfg.FallbackReserve
	if half := a.cfg.TurnBudget / 2; budget < half {
		return half
	}
	return budget
}

func (a *Assistant) modelName() string {
	if a.cfg.Reasoner == nil {
		return views.SourceDeterministic
	}
	return a.cfg.Model
}

// validateTurn applies the transcript and destination rules (422).
func validateTurn(in AssistantTurnInput) error {
	var inv *assistant.InvalidError
	if err := assistant.ValidateTranscript(in.Messages); errors.As(err, &inv) {
		return composition.Invalid(inv.Detail)
	}
	if in.PostalPrefix != "" && !assistant.ValidPostalPrefix(in.PostalPrefix) {
		return composition.Invalid("postalPrefix must be exactly three letters or digits")
	}
	return nil
}

// reasonerFailure names the class of a model failure for the log line; the
// error text itself is not logged.
func reasonerFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, errEmptyReply) {
		return "empty-reply"
	}
	if errors.Is(err, reasoning.ErrReplyRefused) {
		return "reply-refused"
	}
	return "failed"
}

func cutRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) > maxRunes {
		return string([]rune(s)[:maxRunes])
	}
	return s
}

func newTurnID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "turn-" + hex.EncodeToString(b[:])
}
