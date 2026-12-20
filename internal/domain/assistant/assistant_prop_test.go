package assistant

import (
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"
)

func genMessage() *rapid.Generator[Message] {
	return rapid.Custom(func(t *rapid.T) Message {
		role := rapid.SampledFrom([]Role{RoleShopper, RoleAssistant, Role(""), Role("system")}).Draw(t, "role")
		text := rapid.OneOf(
			rapid.StringMatching(`[a-z ]{1,12}`),
			rapid.SampledFrom([]string{"", " ", "\t\n", "a\x00b", "\u00a0", "hello"}),
			rapid.StringN(0, 2003, -1),
		).Draw(t, "text")
		return Message{Role: role, Text: text}
	})
}

func shopperMessage(text string) Message { return Message{Role: RoleShopper, Text: text} }

// TestValidateTranscriptMatchesItsRulesProp: a transcript is accepted exactly when it holds 1..20 messages, each by
// the shopper or the assistant with 1..2000 characters that are not blank and hold no NUL, the last one the
// shopper's; a rejection is an *InvalidError whose detail never echoes message text.
func TestValidateTranscriptMatchesItsRulesProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		valid := rapid.Custom(func(t *rapid.T) Message {
			return Message{Role: rapid.SampledFrom([]Role{RoleShopper, RoleAssistant}).Draw(t, "r"), Text: rapid.StringMatching(`[a-z]{1,6}( [a-z]{1,6}){0,2}`).Draw(t, "t")}
		})
		msgs := rapid.OneOf(rapid.SliceOfN(genMessage(), 0, 22), rapid.SliceOfN(valid, 0, 22)).Draw(t, "msgs")
		err := ValidateTranscript(msgs)
		if want := transcriptOK(msgs); (err == nil) != want {
			t.Fatalf("ValidateTranscript(%d messages) = %v, want accept=%v", len(msgs), err, want)
		}
		if err != nil {
			checkInvalid(t, err, msgs)
		}
	})
}

func transcriptOK(msgs []Message) bool {
	want := len(msgs) >= 1 && len(msgs) <= MaxMessages && msgs[len(msgs)-1].Role == RoleShopper
	for _, m := range msgs {
		want = want && (m.Role == RoleShopper || m.Role == RoleAssistant) && !strings.ContainsRune(m.Text, 0) &&
			strings.TrimSpace(m.Text) != "" && utf8.RuneCountInString(m.Text) <= MaxTextRunes
	}
	return want
}

// checkInvalid: the rejection is an *InvalidError and its detail never echoes message text.
func checkInvalid(t *rapid.T, err error, msgs []Message) {
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("rejection is %T, not *InvalidError", err)
	}
	for _, m := range msgs {
		if utf8.RuneCountInString(m.Text) > 12 && strings.Contains(inv.Detail, m.Text) { // shorter text can be a coincidence with the fixed wording
			t.Fatalf("detail %q echoes message text %q", inv.Detail, m.Text)
		}
	}
}

// TestLastShopperTextProp: the text of the last shopper message, or "" when the shopper wrote nothing.
func TestLastShopperTextProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		msgs := rapid.SliceOfN(genMessage(), 0, 8).Draw(t, "msgs")
		want := ""
		for _, m := range msgs {
			if m.Role == RoleShopper {
				want = m.Text
			}
		}
		if got := LastShopperText(msgs); got != want {
			t.Fatalf("LastShopperText = %q, want %q", got, want)
		}
	})
}

// TestShopperMentionedProp: an id typed as a whole word by the shopper is found (surrounding punctuation and a
// closing full stop do not matter); the same id inside a longer word, or only in an assistant message, is not.
func TestShopperMentionedProp(t *testing.T) {
	sep := rapid.SampledFrom([]string{" ", ", ", " (", ") ", "\n", ": ", "! ", "\""})
	rapid.Check(t, func(t *rapid.T) {
		id := rapid.StringMatching(`[a-z0-9][a-z0-9_-]{0,9}`).Draw(t, "id")
		before, after := rapid.StringMatching(`[a-z ]{0,6}`).Draw(t, "before"), rapid.StringMatching(`[a-z ]{0,6}`).Draw(t, "after")
		text := before + sep.Draw(t, "s1") + id + rapid.SampledFrom([]string{"", "."}).Draw(t, "dot") + sep.Draw(t, "s2") + after
		other := Message{Role: RoleAssistant, Text: "your order " + id}
		if !ShopperMentioned([]Message{other, shopperMessage(text)}, id) {
			t.Fatalf("%q not found in %q", id, text)
		}
		if ShopperMentioned([]Message{other}, id) {
			t.Fatal("an id only the assistant wrote counts as mentioned")
		}
		// The filler words are upper case and the id never is, so the glued word is the only place id could match.
		for _, glued := range []string{id + "x", "x" + id, id + "-1", id + "_"} {
			if glued != id && ShopperMentioned([]Message{shopperMessage("SEE " + glued + " OK")}, id) {
				t.Fatalf("%q found inside the longer word %q", id, glued)
			}
		}
		if ShopperMentioned([]Message{shopperMessage(text)}, "") {
			t.Fatal("the empty id is never mentioned")
		}
	})
}

var postalShape = regexp.MustCompile(`^[A-Za-z0-9]{3}$`)

// TestValidPostalPrefixProp: exactly three ASCII letters or digits.
func TestValidPostalPrefixProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.OneOf(rapid.String(), rapid.StringMatching(`[A-Za-z0-9 -]{0,5}`), rapid.StringMatching(`[A-Za-z0-9]{3}`)).Draw(t, "s")
		if got := ValidPostalPrefix(s); got != postalShape.MatchString(s) {
			t.Fatalf("ValidPostalPrefix(%q) = %v", s, got)
		}
	})
}

// TestSearchQueryProp: the query is at most six lower-case non-filler words in at most 200 bytes, and deriving a
// query from a query changes nothing.
func TestSearchQueryProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		text := rapid.OneOf(rapid.String(), rapid.StringMatching(`([A-Za-z0-9'-]{1,8}[ ,.!?]{1,2}){0,12}`)).Draw(t, "text")
		q := SearchQuery(text)
		words := strings.Fields(q)
		if len(words) > MaxQueryWords || len(q) > MaxQueryBytes || strings.Join(words, " ") != q {
			t.Fatalf("SearchQuery(%q) = %q breaks the bounds", text, q)
		}
		for _, w := range words {
			if filler[w] || w != strings.ToLower(w) || w != strings.Trim(w, "-'") {
				t.Fatalf("SearchQuery(%q) keeps %q", text, w)
			}
		}
		if again := SearchQuery(q); again != q {
			t.Fatalf("SearchQuery is not idempotent: %q -> %q", q, again)
		}
	})
}

// TestDeterministicAnswerProp: the deterministic reply names the query and the count of what was found, and the
// one proposal it makes is always one the basket accepts and never for a product that cannot be bought.
func TestDeterministicAnswerProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		query := rapid.StringMatching(`[a-z]{0,6}`).Draw(t, "query")
		found := rapid.IntRange(0, 12).Draw(t, "found")
		reply := DeterministicReply(query, found)
		if (query == "") != (reply == replyAskWhat) || (query != "" && !strings.Contains(reply, `"`+query+`"`)) {
			t.Fatalf("DeterministicReply(%q, %d) = %q", query, found, reply)
		}
		if ClaimsCartAction(reply) {
			t.Fatalf("the deterministic reply claims a cart action: %q", reply)
		}
		products := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) Product {
			return Product{ID: rapid.StringMatching(`[a-z]{1,3}`).Draw(t, "id"), Title: "t", InStock: rapid.Bool().Draw(t, "stock"), Purchasable: rapid.Bool().Draw(t, "buy")}
		}), 0, 3).Draw(t, "products")
		p, ok := DeterministicProposal(products)
		if want := len(products) == 1 && products[0].InStock && products[0].Purchasable; ok != want {
			t.Fatalf("DeterministicProposal(%+v) ok=%v want %v", products, ok, want)
		}
		if ok {
			var b Basket
			if err := b.Propose(p); err != nil {
				t.Fatalf("the basket refuses the deterministic proposal %+v: %v", p, err)
			}
		}
	})
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}

// TestChooseHandoffProp: a ready cart goes to the checkout, otherwise proposals go to the cart page, otherwise
// there is no hand-off.
func TestChooseHandoffProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ready, proposals := rapid.Bool().Draw(t, "ready"), rapid.Bool().Draw(t, "proposals")
		h, ok := ChooseHandoff(ready, proposals)
		switch {
		case ready:
			if !ok || h.Kind != HandoffCheckout || h.Path != "/checkout" {
				t.Fatalf("ready: %+v %v", h, ok)
			}
		case proposals:
			if !ok || h.Kind != HandoffViewCart || h.Path != "/cart" {
				t.Fatalf("proposals: %+v %v", h, ok)
			}
		case ok || h != (Handoff{}):
			t.Fatalf("nothing to hand off, got %+v", h)
		}
	})
}

// TestRetryAfterSecondsProp: the wait in whole seconds, rounded up, at least 1.
func TestRetryAfterSecondsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		wait := time.Duration(rapid.Int64Range(-int64(time.Second), int64(10*time.Minute)).Draw(t, "wait"))
		got := RetryAfterSeconds(wait)
		if got < 1 || (wait > 0 && (time.Duration(got)*time.Second < wait || time.Duration(got-1)*time.Second >= wait)) {
			t.Fatalf("RetryAfterSeconds(%v) = %d", wait, got)
		}
	})
}

// genJSONValue draws a JSON value as encoding/json decodes it.
func genJSONValue(depth int) *rapid.Generator[any] {
	leaf := rapid.OneOf(
		rapid.Just[any](nil), rapid.Bool().AsAny(), rapid.String().AsAny(),
		rapid.Float64Range(-1e9, 1e9).AsAny(),
	)
	if depth == 0 {
		return leaf
	}
	return rapid.OneOf(leaf,
		rapid.SliceOfN(rapid.Deferred(func() *rapid.Generator[any] { return genJSONValue(depth - 1) }), 0, 3).AsAny(),
		rapid.MapOfN(rapid.StringN(0, 4, -1), rapid.Deferred(func() *rapid.Generator[any] { return genJSONValue(depth - 1) }), 0, 3).AsAny(),
	)
}

// TestCanonicalArgsProp: the repeat-guard key of a call is JSON that decodes back to the same arguments, "{}"
// for none, and the same for two maps with the same content (key order never matters).
func TestCanonicalArgsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		args := rapid.MapOfN(rapid.StringN(0, 5, -1), genJSONValue(2), 0, 5).Draw(t, "args")
		got := CanonicalArgs(args)
		if len(args) == 0 {
			if got != "{}" {
				t.Fatalf("no arguments: %q", got)
			}
			return
		}
		var back map[string]any
		if err := json.Unmarshal([]byte(got), &back); err != nil || !reflect.DeepEqual(back, args) {
			t.Fatalf("CanonicalArgs(%v) = %q decodes to %v (%v)", args, got, back, err)
		}
		copied := make(map[string]any, len(args))
		for k, v := range args {
			copied[k] = v
		}
		if again := CanonicalArgs(copied); again != got {
			t.Fatalf("same content, other key: %q vs %q", again, got)
		}
	})
}

// TestClaimsCartActionProp: a first-person claim of a cart change or a purchase is caught whatever the case,
// punctuation, apostrophe or surrounding words; text made only of words that cannot form a claim never is.
func TestClaimsCartActionProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		form := rapid.SampledFrom(firstPersonForms).Draw(t, "form")
		verb := rapid.SampledFrom(cartActionVerbs).Draw(t, "verb")
		claim := strings.TrimSpace(form + verb)
		claim = rapid.SampledFrom([]func(string) string{strings.ToUpper, strings.ToLower, strings.Title}).Draw(t, "case")(claim) //nolint:staticcheck // ASCII words only
		if rapid.Bool().Draw(t, "curly") {
			claim = strings.ReplaceAll(claim, "'", "\u2019")
		}
		pre := rapid.SampledFrom([]string{"", "Sure! ", "ok, ", "\n"}).Draw(t, "pre")
		post := rapid.SampledFrom([]string{" the kettle.", ", done", "!", " it"}).Draw(t, "post")
		if text := pre + claim + post; !ClaimsCartAction(text) {
			t.Fatalf("claim missed: %q", text)
		}
		innocent := rapid.SliceOfN(rapid.SampledFrom([]string{"you", "added", "the", "kettle", "once", "we", "they", "removed", "paid", "it", "was", "bought"}), 0, 10).Draw(t, "words")
		if text := strings.Join(innocent, " "); ClaimsCartAction(text) {
			t.Fatalf("false claim: %q", text)
		}
	})
}

// TestValidateFeedbackProp: accepted exactly for a minted turn id, up or down and a reason from the closed set
// (or none); the label of a reason is the reason or "none".
func TestValidateFeedbackProp(t *testing.T) {
	turnShape := regexp.MustCompile(`^turn-[0-9a-f]{24}$`)
	rapid.Check(t, func(t *rapid.T) {
		id := rapid.OneOf(rapid.StringMatching(`turn-[0-9a-f]{24}`), rapid.StringMatching(`turn-[0-9a-fA-F]{20,26}`), rapid.String()).Draw(t, "id")
		rating := rapid.SampledFrom([]string{RatingUp, RatingDown, "", "UP", "meh"}).Draw(t, "rating")
		reason := rapid.SampledFrom(append(FeedbackReasons(), "", "other ", "OTHER", "free text")).Draw(t, "reason")
		want := turnShape.MatchString(id) && (rating == RatingUp || rating == RatingDown) && (reason == "" || contains(FeedbackReasons(), reason))
		err := ValidateFeedback(id, rating, reason)
		if (err == nil) != want || ValidTurnID(id) != turnShape.MatchString(id) {
			t.Fatalf("ValidateFeedback(%q, %q, %q) = %v, want accept=%v", id, rating, reason, err, want)
		}
		if err != nil && (strings.Contains(err.Error(), id) && len(id) > 3 || (reason != "" && strings.Contains(err.Error(), reason+"\""))) {
			t.Fatalf("error echoes the input: %v", err)
		}
		if label := FeedbackReasonLabel(reason); (reason == "") != (label == NoFeedbackReason) || (reason != "" && label != reason) {
			t.Fatalf("label %q for reason %q", label, reason)
		}
	})
}
