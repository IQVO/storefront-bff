package usecases

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/application/views"
)

// A reply claiming a cart change or a purchase is refused like a failed model
// (docs/adr/0012): the deterministic responder answers.
func TestAssistantRefusesAReplyClaimingACartAction(t *testing.T) {
	r := &scriptedReasoner{reply: "Done, I added the Steel Kettle to your cart."}
	turn, err := newTestAssistant(newFakeShop(), r, 0).TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("kettle")})
	if err != nil {
		t.Fatal(err)
	}
	if turn.Source != views.SourceDeterministic || strings.Contains(turn.Reply, "I added") {
		t.Fatalf("turn = %+v, want the deterministic answer", turn)
	}
}

func TestReasonerFailureNamesARefusedReply(t *testing.T) {
	cases := map[error]string{
		errCartActionClaim: "reply-refused",
		fmt.Errorf("adapter: %w", reasoning.ErrReplyRefused): "reply-refused",
		errEmptyReply:               "empty-reply",
		context.DeadlineExceeded:    "deadline",
		context.Canceled:            "canceled",
		errors.New("anything else"): "failed",
	}
	for err, want := range cases {
		if got := reasonerFailure(err); got != want {
			t.Errorf("reasonerFailure(%v) = %q, want %q", err, got, want)
		}
	}
	if fallbackReason(errCartActionClaim) != ReasonModelFailed {
		t.Fatal("a refused reply keeps the bounded reason label model_failed")
	}
}

func TestSpanToolNameBoundsUntrustedNames(t *testing.T) {
	if got := spanToolName("search_catalog"); got != "search_catalog" {
		t.Fatalf("an offered name is kept, got %q", got)
	}
	if got := spanToolName("shell\r\nexec\x00"); got != "shellexec" {
		t.Fatalf("control characters must go, got %q", got)
	}
	long := strings.Repeat("é", maxSpanToolName+10)
	if got := spanToolName(long); got != strings.Repeat("é", maxSpanToolName) {
		t.Fatalf("an invented name is cut to %d runes, got %d", maxSpanToolName, len([]rune(got)))
	}
	if got := spanToolName(strings.Repeat("x", maxSpanToolName)); len(got) != maxSpanToolName {
		t.Fatalf("a name at the bound is kept whole, got %d", len(got))
	}
}
