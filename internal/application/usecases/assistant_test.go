package usecases

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

func TestDeterministicTurnSearchesTheShoppersWords(t *testing.T) {
	shop := newFakeShop()
	turn, err := newTestAssistant(shop, nil, 0).TakeAssistantTurn(context.Background(),
		AssistantTurnInput{Messages: say("Hi! I'm looking for a steel kettle, please")})
	if err != nil {
		t.Fatal(err)
	}
	if got := shop.queries[0]; got.Query != "steel kettle" || got.Limit != assistant.MaxProducts {
		t.Fatalf("search = %+v", got)
	}
	want := []views.AssistantProduct{
		{ID: "p1", Title: "Steel Kettle", PriceMinor: 1999, Currency: "USD", InStock: true, Purchasable: true},
		{ID: "p2", Title: "Glass Kettle", PriceMinor: 2999, Currency: "USD", InStock: true, Purchasable: true},
	}
	if turn.TurnID != "turn-1" || turn.Source != views.SourceDeterministic || !reflect.DeepEqual(turn.Products, want) {
		t.Fatalf("turn = %+v", turn)
	}
	if len(turn.Proposals) != 0 || turn.Handoff != nil || turn.Reply != `I found 2 products matching "steel kettle". Take a look below.` {
		t.Fatalf("turn = %+v", turn)
	}
}

func TestDeterministicTurnProposesTheOnlyPurchasableHit(t *testing.T) {
	shop := newFakeShop()
	shop.hits = shop.hits[:1]
	turn, err := newTestAssistant(shop, nil, 0).TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")})
	if err != nil {
		t.Fatal(err)
	}
	want := []views.CartProposal{{Kind: "add_to_cart", ProductID: "p1", Title: "Steel Kettle", Quantity: 1, Reason: "The only product that matches your search."}}
	if !reflect.DeepEqual(turn.Proposals, want) || turn.Handoff == nil || *turn.Handoff != (views.AssistantHandoff{Kind: "view_cart", Path: "/cart"}) {
		t.Fatalf("turn = %+v", turn)
	}
}

func TestDeterministicTurnAsksWhenTheMessageNamesNothing(t *testing.T) {
	shop := newFakeShop()
	turn, err := newTestAssistant(shop, nil, 0).TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("hello there")})
	if err != nil {
		t.Fatal(err)
	}
	if len(shop.calls) != 0 || !strings.HasPrefix(turn.Reply, "Tell me what you are looking for") || turn.Products == nil || turn.Proposals == nil {
		t.Fatalf("calls %v, turn %+v", shop.calls, turn)
	}
}

func TestDeterministicTurnFailsLikeTheOtherRoutes(t *testing.T) {
	for name, c := range map[string]struct {
		err, want error
	}{
		"unavailable": {composition.UpstreamError(composition.ErrUpstreamUnavailable, composition.ProductDiscovery), composition.ErrUpstreamUnavailable},
		"timeout":     {composition.UpstreamError(composition.ErrUpstreamTimeout, composition.ProductDiscovery), composition.ErrUpstreamTimeout},
		"refusal":     {&RefusalError{Status: 400, Slug: "bad-query"}, composition.ErrUpstreamUnavailable},
		"canceled":    {context.Canceled, context.Canceled},
	} {
		shop := newFakeShop()
		shop.searchErr = c.err
		_, err := newTestAssistant(shop, nil, 0).TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestInvalidTurnsAre422BeforeAnyCall(t *testing.T) {
	for name, in := range map[string]AssistantTurnInput{
		"no messages":      {},
		"assistant last":   {Messages: say("kettle", "Which one?")},
		"bad postalPrefix": {Messages: say("kettle"), PostalPrefix: "78701"},
		"blank":            {Messages: say("  ")},
	} {
		shop := newFakeShop()
		r := &scriptedReasoner{reply: "x"}
		_, err := newTestAssistant(shop, r, 0).TakeAssistantTurn(context.Background(), in)
		if !errors.Is(err, composition.ErrInvalid) || len(shop.calls) != 0 || r.brief.TurnID != "" {
			t.Errorf("%s: err = %v, calls %v", name, err, shop.calls)
		}
	}
	_, err := newTestAssistant(newFakeShop(), nil, 0).TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle"), PostalPrefix: "x"})
	if err == nil || !strings.Contains(err.Error(), "postalPrefix must be exactly three letters or digits") {
		t.Fatalf("err = %v", err)
	}
}

func TestModelFailureFallsBackToTheDeterministicAnswer(t *testing.T) {
	for name, r := range map[string]*scriptedReasoner{
		"error":       {err: errors.New("anthropic: status 529 (overloaded_error)")},
		"empty reply": {reply: "  \n "},
		"open breaker after a tool call": {steps: []toolStep{{tool: "search_catalog", args: map[string]any{"query": "glass"}}},
			err: errors.New("circuit open")},
	} {
		shop := newFakeShop()
		turn, err := newTestAssistant(shop, r, 0).TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("steel kettle")})
		if err != nil || turn.Source != views.SourceDeterministic || len(turn.Products) != 2 {
			t.Errorf("%s: turn %+v err %v", name, turn, err)
		}
		if got := shop.queries[len(shop.queries)-1].Query; got != "steel kettle" {
			t.Errorf("%s: fallback query = %q", name, got)
		}
	}
}

func TestAModelThatHangsLeavesTimeForTheFallback(t *testing.T) {
	shop := newFakeShop()
	a := NewAssistant(shop, AssistantConfig{Reasoner: &scriptedReasoner{hang: true}, TurnBudget: 300 * time.Millisecond, FallbackReserve: 100 * time.Millisecond})
	start := time.Now()
	turn, err := a.TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")})
	if err != nil || turn.Source != views.SourceDeterministic {
		t.Fatalf("turn %+v err %v", turn, err)
	}
	if took := time.Since(start); took < 150*time.Millisecond || took > 2*time.Second {
		t.Fatalf("the model had %v; want the turn budget minus the reserve", took)
	}
}

func TestReasonerBudgetKeepsAtLeastHalfTheTurn(t *testing.T) {
	for _, c := range []struct{ turn, reserve, want time.Duration }{
		{25 * time.Second, 2 * time.Second, 23 * time.Second},
		{3 * time.Second, 2 * time.Second, 1500 * time.Millisecond},
		{4 * time.Second, 2 * time.Second, 2 * time.Second},
	} {
		a := NewAssistant(newFakeShop(), AssistantConfig{TurnBudget: c.turn, FallbackReserve: c.reserve})
		if got := a.reasonerBudget(); got != c.want {
			t.Errorf("budget(%v, %v) = %v, want %v", c.turn, c.reserve, got, c.want)
		}
	}
}

func TestNewAssistantDefaults(t *testing.T) {
	a := NewAssistant(newFakeShop(), AssistantConfig{})
	if a.cfg.MaxToolCalls != 8 || a.cfg.TurnBudget != 25*time.Second || a.cfg.FallbackReserve != 2*time.Second || a.cfg.Logger == nil {
		t.Fatalf("cfg = %+v", a.cfg)
	}
	if id := a.newID(); !strings.HasPrefix(id, "turn-") || len(id) != 29 || id == a.newID() {
		t.Fatalf("turn id %q", id)
	}
	if a.modelName() != "deterministic" {
		t.Fatalf("model name = %q", a.modelName())
	}
	if a.tokens.limit() != 2_000_000 {
		t.Fatalf("daily token budget = %d", a.tokens.limit())
	}
}

func TestReasonerFailureClasses(t *testing.T) {
	for err, want := range map[error]string{
		context.DeadlineExceeded: "deadline", context.Canceled: "canceled", errEmptyReply: "empty-reply", errors.New("x"): "failed",
	} {
		if got := reasonerFailure(err); got != want {
			t.Errorf("reasonerFailure(%v) = %q", err, got)
		}
	}
}
