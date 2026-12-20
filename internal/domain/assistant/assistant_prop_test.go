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

type basketOp struct {
	id       string
	quantity int
	reason   string
}

// basketHarness is the model of a Basket: the products in first-seen order (at most six) and the proposals, one
// per product in first-proposed order (at most four), the last one for a product winning.
type basketHarness struct {
	b     Basket
	seen  []string
	props map[string]Proposal
	order []string
}

func (h *basketHarness) draw(t *rapid.T) basketOp {
	return basketOp{
		id:       rapid.SampledFrom([]string{"a", "b", "c", "d", "e", "f", "g", "h"}).Draw(t, "id"),
		quantity: rapid.IntRange(-1, 101).Draw(t, "quantity"),
		reason:   rapid.SampledFrom([]string{"", " \n\t ", "because", "  two   words\nnewline ", strings.Repeat("é", 250)}).Draw(t, "reason"),
	}
}

func (h *basketHarness) addProduct(t *rapid.T) {
	o := h.draw(t)
	h.b.AddProduct(Product{ID: o.id})
	if len(h.seen) < MaxProducts && !contains(h.seen, o.id) {
		h.seen = append(h.seen, o.id)
	}
}

func (h *basketHarness) propose(t *rapid.T) {
	o := h.draw(t)
	reason := strings.Join(strings.Fields(o.reason), " ")
	err := h.b.Propose(Proposal{ProductID: o.id, Title: "t", Quantity: o.quantity, Reason: o.reason})
	_, have := h.props[o.id]
	wantErr := o.quantity < MinQuantity || o.quantity > MaxQuantity || reason == "" || (!have && len(h.order) >= MaxProposals)
	var inv *InvalidError
	if (err != nil) != wantErr || (err != nil && !errors.As(err, &inv)) {
		t.Fatalf("Propose(%+v) = %v, want error=%v (have=%v, proposals=%d)", o, err, wantErr, have, len(h.order))
	}
	if err != nil {
		return
	}
	if !have {
		h.order = append(h.order, o.id)
	}
	runes := []rune(reason)
	h.props[o.id] = Proposal{ProductID: o.id, Title: "t", Quantity: o.quantity, Reason: string(runes[:min(len(runes), MaxReasonRunes)])}
}

func (h *basketHarness) check(t *rapid.T) {
	gotProducts := h.b.Products()
	if len(gotProducts) != len(h.seen) {
		t.Fatalf("products %v, want %v", gotProducts, h.seen)
	}
	for i, p := range gotProducts {
		if p.ID != h.seen[i] {
			t.Fatalf("product %d = %q, want %q", i, p.ID, h.seen[i])
		}
	}
	gotProposals := h.b.Proposals()
	if len(gotProposals) != len(h.order) {
		t.Fatalf("proposals %+v, want order %v", gotProposals, h.order)
	}
	for i, p := range gotProposals {
		if !reflect.DeepEqual(p, h.props[h.order[i]]) {
			t.Fatalf("proposal %d = %+v, want %+v", i, p, h.props[h.order[i]])
		}
	}
	if len(gotProducts) > 0 {
		gotProducts[0].ID = "mutated"
		if h.b.Products()[0].ID == "mutated" {
			t.Fatal("Products returns the internal slice")
		}
	}
}

// TestBasketProp: after any sequence of AddProduct and Propose calls the basket holds at most six distinct
// products in first-seen order and at most four proposals, one per product, each refused or accepted by the rules
// and the last proposal for a product wins; the returned slices are copies.
func TestBasketProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		h := &basketHarness{props: map[string]Proposal{}}
		t.Repeat(map[string]func(*rapid.T){"addProduct": h.addProduct, "propose": h.propose, "": h.check})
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

// TestTokenBudgetProp: against a per-UTC-day ledger, over any time-ordered sequence of spends: a turn is allowed
// exactly while the day's spend is under the limit, a spend of zero or less changes nothing, a new UTC day starts
// from zero, and the instant's time zone never matters.
func TestTokenBudgetProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		limit := rapid.Int64Range(-1, 20).Draw(t, "limit")
		b := NewTokenBudget(limit)
		wantLimit := limit
		if limit < 1 {
			wantLimit = DefaultDailyTokenBudget
		}
		if b.Limit() != wantLimit {
			t.Fatalf("Limit = %d, want %d", b.Limit(), wantLimit)
		}
		ledger := map[int64]int64{}
		now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		zones := []*time.Location{time.UTC, time.FixedZone("west", -9*3600), time.FixedZone("east", 14*3600)}
		for _, step := range rapid.SliceOfN(rapid.IntRange(0, 9*3600*1000), 1, 40).Draw(t, "steps") {
			now = now.Add(time.Duration(step) * time.Second)
			local := now.In(zones[step%len(zones)])
			day := now.Unix() / 86400
			if n := rapid.Int64Range(-2, 12).Draw(t, "n"); rapid.Bool().Draw(t, "spend") {
				b.Spend(n, local)
				if n > 0 {
					ledger[day] += n
				}
			}
			if got := b.SpentOn(local); got != ledger[day] {
				t.Fatalf("SpentOn = %d, ledger says %d (day %d)", got, ledger[day], day)
			}
			if b.Allow(local) != (ledger[day] < wantLimit) {
				t.Fatalf("Allow = %v with %d spent of %d", b.Allow(local), ledger[day], wantLimit)
			}
		}
	})
}

// TestRateBucketProp: a full bucket gives exactly PerMinute tokens at one instant; a refused take says how long to
// wait and succeeds after exactly that wait; over any time-ordered run the successes never exceed the burst plus
// what the elapsed time refilled; Full says when the bucket is the same as a new one.
func TestRateBucketProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		per := rapid.IntRange(-1, 30).Draw(t, "per")
		b := NewRateBucket(per)
		if per < 1 {
			per = DefaultRatePerMinute
		}
		if b.PerMinute() != per {
			t.Fatalf("PerMinute = %d, want %d", b.PerMinute(), per)
		}
		start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		if !b.Full(start) {
			t.Fatal("a new bucket is not full")
		}
		now, ok := start, 0
		for _, gap := range rapid.SliceOfN(rapid.Int64Range(0, int64(3*time.Second)), 1, 80).Draw(t, "gaps") {
			now = now.Add(time.Duration(gap))
			if takeOnce(t, &b, now) {
				ok++
			}
			if limit := per + int(now.Sub(start)/b.interval()); ok > limit {
				t.Fatalf("%d takes admitted by %v, at most %d allowed", ok, now.Sub(start), limit)
			}
		}
		checkBurst(t, per, start)
	})
}

// takeOnce takes a token at now and, when refused, checks the advised wait is exact: enough, and not a nanosecond more than needed.
func takeOnce(t *rapid.T, b *RateBucket, now time.Time) bool {
	allowed, wait := b.Take(now)
	if allowed != (wait == 0) || wait < 0 {
		t.Fatalf("Take = (%v, %v)", allowed, wait)
	}
	if allowed {
		return true
	}
	probe := *b
	if again, _ := probe.Take(now.Add(wait)); !again {
		t.Fatalf("still refused after the advised wait %v", wait)
	}
	if early := wait - time.Nanosecond; early > 0 {
		probe = *b
		if again, _ := probe.Take(now.Add(early)); again {
			t.Fatalf("admitted %v before the advised wait %v", wait-early, wait)
		}
	}
	return false
}

// checkBurst: a new bucket gives exactly per tokens at one instant, then asks for one interval.
func checkBurst(t *rapid.T, per int, start time.Time) {
	fresh := NewRateBucket(per)
	for i := 0; i < per; i++ {
		if allowed, _ := fresh.Take(start); !allowed {
			t.Fatalf("take %d of a full bucket refused", i+1)
		}
	}
	if allowed, wait := fresh.Take(start); allowed || wait != fresh.interval() {
		t.Fatalf("take %d admitted or wait = %v", per+1, wait)
	}
	if fresh.Full(start) || !fresh.Full(start.Add(time.Minute)) {
		t.Fatal("Full disagrees with the refill time")
	}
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

type envelopeHarness struct {
	e      *Envelope
	max    int
	used   int
	seen   map[string]bool
	offers []string
}

func newEnvelopeHarness(max int) *envelopeHarness {
	m := max
	if m < 1 {
		m = DefaultMaxToolCalls
	}
	h := &envelopeHarness{e: NewEnvelope(max), max: m, seen: map[string]bool{}}
	for _, tl := range Catalogue() {
		h.offers = append(h.offers, tl.Name)
	}
	return h
}

func (h *envelopeHarness) admit(t *rapid.T) {
	tool := rapid.SampledFrom(append(h.offers, "complete_checkout", "", "SEARCH_CATALOG")).Draw(t, "tool")
	args := rapid.SampledFrom([]string{"{}", `{"a":1}`, `{"a":2}`}).Draw(t, "args")
	_, offered := AuthorityOf(tool)
	key := tool + "\x00" + args
	want := Admitted
	switch {
	case !offered:
		want = RefusedNotOffered
	case h.used >= h.max:
		want = RefusedBudget
	case h.seen[key]:
		want = RefusedRepeat
	}
	if got := h.e.Admit(tool, args); got != want {
		t.Fatalf("Admit(%q, %s) = %q, want %q (used %d of %d)", tool, args, got, want, h.used, h.max)
	}
	if want == Admitted {
		h.used++
		h.seen[key] = true
	}
}

func (h *envelopeHarness) check(t *rapid.T) {
	if h.e.Used() != h.used || h.e.MaxCalls() != h.max || h.e.Used() > h.e.MaxCalls() {
		t.Fatalf("used=%d max=%d, model says %d of %d", h.e.Used(), h.e.MaxCalls(), h.used, h.max)
	}
}

// TestEnvelopeProp: the control envelope against a model: an unknown tool is refused first, then an exhausted
// budget, then a repeat; only admitted calls spend budget and are remembered.
func TestEnvelopeProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		h := newEnvelopeHarness(rapid.IntRange(-1, 6).Draw(t, "max"))
		t.Repeat(map[string]func(*rapid.T){"admit": h.admit, "": h.check})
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
