package composition

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func dur(n int64) time.Duration { return time.Duration(n) * time.Second }

const idAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// genID draws a string that ValidID accepts.
func genID() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		head := rapid.SampledFrom([]rune(idAlphabet)).Draw(t, "head")
		tail := rapid.StringOfN(rapid.SampledFrom([]rune(idAlphabet+"._-")), 0, maxIDLen-1, -1).Draw(t, "tail")
		return string(head) + tail
	})
}

// genLineID is a catalog item id a cart line can hold: ValidID allows 128 characters, the shopping-cart
// contract's LineInput.catalogItemId (and so ValidateLines) 64. ReorderLines takes ids from past orders, which
// the catalog issued within the line limit; a longer id is not a case the property is about.
func genLineID() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		head := rapid.SampledFrom([]rune(idAlphabet)).Draw(t, "head")
		tail := rapid.StringOfN(rapid.SampledFrom([]rune(idAlphabet+"._-")), 0, 63, -1).Draw(t, "tail")
		return string(head) + tail
	})
}

var idShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// TestValidIDMatchesItsShapeProp: ValidID accepts exactly 1..128 characters of [A-Za-z0-9._-] that start alphanumeric.
func TestValidIDMatchesItsShapeProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.OneOf(rapid.String(), genID(), rapid.StringOfN(rapid.SampledFrom([]rune(idAlphabet+"._-/: %")), 0, 130, -1)).Draw(t, "s")
		if got, want := ValidID(s), idShape.MatchString(s); got != want {
			t.Fatalf("ValidID(%q) = %v, shape says %v", s, got, want)
		}
	})
}

// TestStateRoundTripProp: Decode(Encode(s)) == s for every state of valid ids, and the empty state encodes to "".
func TestStateRoundTripProp(t *testing.T) {
	opt := func() *rapid.Generator[string] { return rapid.OneOf(rapid.Just(""), genID()) }
	rapid.Check(t, func(t *rapid.T) {
		s := State{CartID: opt().Draw(t, "cart"), ShopperID: opt().Draw(t, "shopper"), CheckoutID: opt().Draw(t, "checkout")}
		if got := DecodeState(s.Encode()); got != s {
			t.Fatalf("round trip: got %+v want %+v (encoded %q)", got, s, s.Encode())
		}
		if (s == State{}) != (s.Encode() == "") {
			t.Fatalf("the empty state, and only it, encodes to the empty string: %+v -> %q", s, s.Encode())
		}
	})
}

// TestDecodeStateOnlyKeepsValidIDsProp: whatever the cookie holds, every id of the decoded state is valid or empty,
// and decoding is stable: a decoded state re-encodes to a cookie that decodes to the same state.
func TestDecodeStateOnlyKeepsValidIDsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := rapid.OneOf(
			rapid.String(),
			rapid.StringMatching(`([csk]=[A-Za-z0-9._%/ -]{0,12}&?){0,6}`),
		).Draw(t, "raw")
		st := DecodeState(raw)
		for name, id := range map[string]string{"c": st.CartID, "s": st.ShopperID, "k": st.CheckoutID} {
			if id != "" && !ValidID(id) {
				t.Fatalf("DecodeState(%q).%s = %q is not a valid id", raw, name, id)
			}
		}
		if again := DecodeState(st.Encode()); again != st {
			t.Fatalf("not stable: %+v -> %q -> %+v", st, st.Encode(), again)
		}
	})
}

// TestValidClientKeyMatchesItsShapeProp: 1..128 visible ASCII characters, nothing else.
func TestValidClientKeyMatchesItsShapeProp(t *testing.T) {
	shape := regexp.MustCompile(`^[\x21-\x7e]{1,128}$`)
	rapid.Check(t, func(t *rapid.T) {
		k := rapid.OneOf(rapid.String(),
			rapid.StringMatching(`[!-~]{0,140}`), rapid.StringMatching(`[ -~]{0,6}`)).Draw(t, "k")
		if got, want := ValidClientKey(k), shape.MatchString(k); got != want {
			t.Fatalf("ValidClientKey(%q) = %v, shape says %v", k, got, want)
		}
	})
}

// TestMintKeyProp: the minted key is deterministic, has the fixed shape, and distinct (route, subject, key)
// triples mint distinct keys (the field separator keeps ("a","bc") and ("ab","c") apart).
func TestMintKeyProp(t *testing.T) {
	field := func() *rapid.Generator[string] {
		return rapid.StringOfN(rapid.SampledFrom([]rune("ab/ {}-é")), 0, 6, -1)
	}
	shape := regexp.MustCompile(`^sf-[0-9a-f]{40}$`)
	rapid.Check(t, func(t *rapid.T) {
		a := [3]string{field().Draw(t, "route"), field().Draw(t, "subject"), field().Draw(t, "key")}
		b := [3]string{field().Draw(t, "route2"), field().Draw(t, "subject2"), field().Draw(t, "key2")}
		ka, kb := MintKey(a[0], a[1], a[2]), MintKey(b[0], b[1], b[2])
		if !shape.MatchString(ka) || ka != MintKey(a[0], a[1], a[2]) {
			t.Fatalf("MintKey%q = %q is not a stable sf-<40 hex>", a, ka)
		}
		if (a == b) != (ka == kb) {
			t.Fatalf("MintKey%q = %q, MintKey%q = %q: equal keys iff equal triples", a, ka, b, kb)
		}
	})
}

// genLines draws lines of valid, distinct ids with valid quantities.
func genLines(t *rapid.T, label string, max int) []Line {
	ids := rapid.SliceOfNDistinct(rapid.SampledFrom([]string{"a", "b", "c", "d", "e", "f", "g", "h"}), 0, max, func(s string) string { return s }).Draw(t, label+"ids")
	out := make([]Line, len(ids))
	for i, id := range ids {
		out[i] = Line{CatalogItemID: id, Quantity: rapid.IntRange(1, 3).Draw(t, label+"qty")}
	}
	return out
}

func lineMap(ls []Line) map[string]int {
	m := make(map[string]int, len(ls))
	for _, l := range ls {
		m[l.CatalogItemID] = l.Quantity
	}
	return m
}

func applyOps(current []Line, ops LineOps) map[string]int {
	m := lineMap(current)
	for _, id := range ops.Remove {
		delete(m, id)
	}
	for _, l := range ops.Set {
		m[l.CatalogItemID] = l.Quantity
	}
	for _, l := range ops.Add {
		m[l.CatalogItemID] = l.Quantity
	}
	return m
}

// TestDiffLinesTransformsCurrentIntoDesiredProp: applying the operations to the current lines gives exactly
// the desired lines; the operations are minimal (no touch of a line already as desired), sorted, and empty
// exactly when nothing differs.
func TestDiffLinesTransformsCurrentIntoDesiredProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		current, desired := genLines(t, "cur", 8), genLines(t, "des", 8)
		ops := DiffLines(current, desired)
		have, want := lineMap(current), lineMap(desired)
		if got := applyOps(current, ops); !mapsEqual(got, want) {
			t.Fatalf("apply(%+v, %+v) = %v, want %v", current, ops, got, want)
		}
		checkMinimalOps(t, ops, have, want)
		if ops.Empty() != mapsEqual(have, want) {
			t.Fatalf("Empty() = %v but current == desired is %v", ops.Empty(), mapsEqual(have, want))
		}
		byItem := func(a, b Line) int { return strings.Compare(a.CatalogItemID, b.CatalogItemID) }
		if !slices.IsSorted(ops.Remove) || !slices.IsSortedFunc(ops.Set, byItem) || !slices.IsSortedFunc(ops.Add, byItem) {
			t.Fatalf("operations are not ordered by item id: %+v", ops)
		}
	})
}

// checkMinimalOps: nothing is removed that is desired, set on a line that is absent or already right, or added twice.
func checkMinimalOps(t *rapid.T, ops LineOps, have, want map[string]int) {
	for _, id := range ops.Remove {
		if _, ok := want[id]; ok {
			t.Fatalf("removes %q that is desired", id)
		}
	}
	for _, l := range ops.Set {
		if q, ok := have[l.CatalogItemID]; !ok || q == l.Quantity {
			t.Fatalf("sets %+v on a line that is absent or already as desired", l)
		}
	}
	for _, l := range ops.Add {
		if _, ok := have[l.CatalogItemID]; ok {
			t.Fatalf("adds %+v that the cart already has", l)
		}
	}
}

func mapsEqual(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// TestValidateLinesMatchesItsRulesProp: ValidateLines accepts exactly at most 50 lines, valid ids of at most
// 64 characters, quantities 1..99 and no id twice.
func TestValidateLinesMatchesItsRulesProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		item := rapid.Custom(func(t *rapid.T) Line {
			id := rapid.OneOf(rapid.SampledFrom([]string{"a", "b", "c"}), genID(), rapid.StringMatching(`[a-z/:]{0,3}`)).Draw(t, "id")
			return Line{CatalogItemID: id, Quantity: rapid.IntRange(-2, 101).Draw(t, "qty")}
		})
		full := rapid.Custom(func(t *rapid.T) []Line { // 49..52 valid, distinct lines: the limit is in reach
			n := rapid.IntRange(49, 52).Draw(t, "n")
			out := make([]Line, n)
			for i := range out {
				out[i] = Line{CatalogItemID: "item-" + strconv.Itoa(i), Quantity: rapid.IntRange(1, MaxLineQuantity).Draw(t, "q")}
			}
			return out
		})
		lines := rapid.OneOf(rapid.SliceOfN(item, 0, 52), full).Draw(t, "lines")
		want := len(lines) <= MaxCartLines
		seen := map[string]bool{}
		for _, l := range lines {
			want = want && ValidID(l.CatalogItemID) && len(l.CatalogItemID) <= 64 && l.Quantity >= 1 && l.Quantity <= MaxLineQuantity && !seen[l.CatalogItemID]
			seen[l.CatalogItemID] = true
		}
		if err := ValidateLines(lines); (err == nil) != want {
			t.Fatalf("ValidateLines(%+v) = %v, want accept=%v", lines, err, want)
		}
	})
}

// TestReorderLinesProp: one line per positive-quantity item in first-seen order, the quantity is the sum cut to
// 99, Capped names exactly the cut items, Dropped counts the items past 50, and the plan is a valid cart exactly when every kept id fits a cart line.
func TestReorderLinesProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		// genLineID (ids a cart line holds) plus ids of exactly 64 and 65 characters, on the cart's length limit: an
		// order id longer than 64 is still a valid resource id, and the plan keeps it (the oracle below says so).
		boundary := rapid.Custom(func(t *rapid.T) string {
			return "a" + strings.Repeat(rapid.SampledFrom([]string{"b", "9"}).Draw(t, "fill"), rapid.SampledFrom([]int{63, 64}).Draw(t, "rest"))
		})
		ids := rapid.SliceOfNDistinct(rapid.OneOf(genLineID(), boundary), 1, 70, func(s string) string { return s }).Draw(t, "pool")
		line := rapid.Custom(func(t *rapid.T) Line {
			return Line{CatalogItemID: rapid.SampledFrom(ids).Draw(t, "id"), Quantity: rapid.IntRange(-1, 120).Draw(t, "qty")}
		})
		in := rapid.SliceOfN(line, 0, 160).Draw(t, "in")
		before := slices.Clone(in)
		sum, order := reorderModel(in)
		plan := ReorderLines(in)

		if !slices.Equal(in, before) {
			t.Fatal("the input was modified")
		}
		kept := order[:min(len(order), MaxCartLines)]
		if plan.Lines == nil || len(plan.Lines) != len(kept) || plan.Dropped != len(order)-len(kept) {
			t.Fatalf("lines=%d dropped=%d for %d distinct items", len(plan.Lines), plan.Dropped, len(order))
		}
		var capped []string
		for i, l := range plan.Lines {
			if l.CatalogItemID != kept[i] || l.Quantity != min(sum[kept[i]], MaxLineQuantity) {
				t.Fatalf("line %d = %+v, want %s x %d", i, l, kept[i], min(sum[kept[i]], MaxLineQuantity))
			}
			if sum[kept[i]] > MaxLineQuantity {
				capped = append(capped, kept[i])
			}
		}
		if !slices.Equal(capped, plan.Capped) {
			t.Fatalf("Capped = %v, want %v", plan.Capped, capped)
		}
		// ReorderLines bounds the count and the quantities; it carries the order's ids as they are (checked
		// line by line above). So the plan is a valid cart exactly when every kept id is a valid cart line id.
		// An order id the cart refuses (longer than 64 characters) stays in the plan: Observation in PBT.md,
		// pinned by TestReorderLinesKeepsAnOverlongOrderIDAsIs.
		if err := ValidateLines(plan.Lines); (err == nil) != allCartLineIDs(kept) {
			t.Fatalf("ValidateLines(plan) = %v for ids %v", err, kept)
		}
	})
}

// allCartLineIDs: every id is one a cart line may carry (a valid id of at most 64 characters).
func allCartLineIDs(ids []string) bool {
	for _, id := range ids {
		if !ValidID(id) || len(id) > 64 {
			return false
		}
	}
	return true
}

// reorderModel sums the positive quantities per item and remembers the first-seen order.
func reorderModel(in []Line) (map[string]int, []string) {
	sum, order := map[string]int{}, []string{}
	for _, l := range in {
		if l.Quantity < 1 {
			continue
		}
		if _, ok := sum[l.CatalogItemID]; !ok {
			order = append(order, l.CatalogItemID)
		}
		sum[l.CatalogItemID] += l.Quantity
	}
	return sum, order
}

func genOffers(t *rapid.T) []OfferCandidate {
	day := rapid.SampledFrom([]string{"2026-12-01", "2026-12-02", "2026-12-03", "bad", ""})
	tier := rapid.SampledFrom([]string{"SAME_DAY", "NEXT_DAY", "TWO_DAY", "STANDARD", "CONSOLIDATED", "WEIRD"})
	ids := rapid.SliceOfNDistinct(rapid.StringMatching(`[a-z]{1,4}`), 0, 12, func(s string) string { return s }).Draw(t, "ids")
	out := make([]OfferCandidate, len(ids))
	for i, id := range ids {
		out[i] = OfferCandidate{
			OfferID: id, GroupNo: 1, Tier: tier.Draw(t, "tier"), EarliestDay: day.Draw(t, "earliest"), LatestDay: day.Draw(t, "latest"),
			ChargeMinor: rapid.Int64Range(0, 3).Draw(t, "charge"), ChargeKnown: rapid.Bool().Draw(t, "known"),
		}
	}
	return out
}

// TestRankOffersIsATotalOrderProp: the ranking is a permutation numbered 1..n, ordered by the ranking key,
// independent of the input order (offer ids are distinct, so the order is total) and stable on re-ranking.
func TestRankOffersIsATotalOrderProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		offers := genOffers(t)
		ranked := RankOffers(offers)
		if len(ranked) != len(offers) {
			t.Fatalf("%d offers ranked into %d", len(offers), len(ranked))
		}
		got := make([]OfferCandidate, len(ranked))
		for i, r := range ranked {
			if r.Rank != i+1 {
				t.Fatalf("rank %d at position %d", r.Rank, i)
			}
			got[i] = r.OfferCandidate
			if i > 0 && compareOffers(got[i-1], got[i]) > 0 {
				t.Fatalf("%+v ranks before %+v but compares after it", got[i-1], got[i])
			}
		}
		shuffled := rapid.Permutation(offers).Draw(t, "shuffled")
		again := RankOffers(shuffled)
		for i := range ranked {
			if again[i] != ranked[i] {
				t.Fatalf("position %d depends on input order: %+v vs %+v", i, again[i], ranked[i])
			}
		}
		if !slices.EqualFunc(RankOffers(got), ranked, func(a, b RankedOffer) bool { return a == b }) {
			t.Fatal("ranking a ranked list changed it")
		}
	})
}

// TestRankOffersPrefersTheEarlierDayThenTheCheaperChargeProp: a readable earlier day always beats a later or
// unreadable one, and on the same days a known charge beats an unknown one and a lower one beats a higher one.
func TestRankOffersPrefersTheEarlierDayThenTheCheaperChargeProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := OfferCandidate{OfferID: "a", EarliestDay: "2026-12-02", LatestDay: "2026-12-03", ChargeMinor: rapid.Int64Range(0, 9).Draw(t, "ca"), ChargeKnown: rapid.Bool().Draw(t, "ka"), Tier: "STANDARD"}
		b := a
		b.OfferID = "b"
		b.EarliestDay = rapid.SampledFrom([]string{"2026-12-03", "2026-12-30", "nope", ""}).Draw(t, "later")
		b.ChargeMinor, b.ChargeKnown = rapid.Int64Range(0, 9).Draw(t, "cb"), rapid.Bool().Draw(t, "kb")
		if r := RankOffers([]OfferCandidate{b, a}); r[0].OfferID != "a" {
			t.Fatalf("earlier day lost: %+v", r)
		}
		c := a
		c.OfferID = "c"
		c.ChargeMinor, c.ChargeKnown = rapid.Int64Range(0, 9).Draw(t, "cc"), rapid.Bool().Draw(t, "kc")
		if a.ChargeKnown == c.ChargeKnown && a.ChargeMinor == c.ChargeMinor && a.ChargeKnown {
			return
		}
		first := RankOffers([]OfferCandidate{a, c})[0]
		wantA := (a.ChargeKnown && !c.ChargeKnown) || (a.ChargeKnown && c.ChargeKnown && a.ChargeMinor < c.ChargeMinor) ||
			(a.ChargeKnown == c.ChargeKnown && !a.ChargeKnown) // two unknown charges tie: the offer id decides, "a" < "c"
		if wantA != (first.OfferID == "a") {
			t.Fatalf("charge order wrong: a=%+v c=%+v first=%s", a, c, first.OfferID)
		}
	})
}

// TestAssessCheckoutProp: a cart goes to the shopper (requires_escalation) exactly when every fact holds; a closed
// cart is not_open with one error; every other cart is incomplete with at least one error message and no info.
func TestAssessCheckoutProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f := CartFacts{
			Open: rapid.Bool().Draw(t, "open"), Lines: rapid.IntRange(0, 2).Draw(t, "lines"), DestinationSet: rapid.Bool().Draw(t, "dest"),
			QuoteIssued: rapid.Bool().Draw(t, "quote"), AllGroupsSelected: rapid.Bool().Draw(t, "sel"), NoOfferExpired: rapid.Bool().Draw(t, "noexp"),
			Ready: rapid.Bool().Draw(t, "ready"),
		}
		a := AssessCheckout(f)
		errs := countErrors(t, a)
		if !assessmentMatches(f, a, errs) {
			t.Fatalf("%+v: %+v", f, a)
		}
	})
}

// assessmentMatches states the rule: all facts -> escalate with one info; closed -> not_open with one error;
// otherwise incomplete with only errors.
func assessmentMatches(f CartFacts, a Assessment, errs int) bool {
	ok := f.Open && f.Lines > 0 && f.DestinationSet && f.QuoteIssued && f.AllGroupsSelected && f.NoOfferExpired && f.Ready
	switch {
	case ok:
		return a.Status == StatusRequiresEscalation && len(a.Messages) == 1 && a.Messages[0].Type == MessageInfo
	case !f.Open:
		return a.Status == StatusNotOpen && len(a.Messages) == 1 && errs == 1
	}
	return a.Status == StatusIncomplete && errs > 0 && errs == len(a.Messages)
}

// countErrors counts the error messages of an assessment and refuses empty or repeated ones.
func countErrors(t *rapid.T, a Assessment) int {
	codes, errs := map[string]bool{}, 0
	for _, m := range a.Messages {
		if codes[m.Code] || m.Text == "" {
			t.Fatalf("duplicate or empty message in %+v", a)
		}
		codes[m.Code] = true
		if m.Type == MessageError {
			errs++
		}
	}
	return errs
}

// TestPostalPrefixOfProp: the prefix is the first three ASCII letters or digits, upper-cased; fewer than three
// means refused; a prefix is its own prefix.
func TestPostalPrefixOfProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		code := rapid.OneOf(rapid.String(), rapid.StringMatching(`[ -~]{0,10}`)).Draw(t, "code")
		alnum := asciiAlnum(code)
		got, ok := PostalPrefixOf(code)
		if ok != (len(alnum) >= PostalPrefixLength) {
			t.Fatalf("PostalPrefixOf(%q) ok=%v with %d usable characters", code, ok, len(alnum))
		}
		if !ok {
			if got != "" {
				t.Fatalf("refused code returned prefix %q", got)
			}
			return
		}
		if want := strings.ToUpper(alnum[:PostalPrefixLength]); got != want {
			t.Fatalf("PostalPrefixOf(%q) = %q, want %q", code, got, want)
		}
		if again, ok := PostalPrefixOf(got); !ok || again != got {
			t.Fatalf("prefix %q is not a fixed point (%q, %v)", got, again, ok)
		}
	})
}

// asciiAlnum keeps the ASCII letters and digits of s.
func asciiAlnum(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// luhnDigit is the check digit that makes digits (without it) pass the Luhn check.
func luhnDigit(digits []int) int {
	sum := 0
	for i := range digits {
		d := digits[len(digits)-1-i]
		if i%2 == 0 {
			d *= 2
			d = d/10 + d%10
		}
		sum += d
	}
	return (10 - sum%10) % 10
}

func digitString(ds []int) string {
	var b strings.Builder
	for _, d := range ds {
		b.WriteString(strconv.Itoa(d))
	}
	return b.String()
}

// TestLooksLikeCardNumberProp: any 13-19 digit number with a correct Luhn digit is a card number (separators
// do not matter); the same number with a wrong check digit, or any other length, is not.
func TestLooksLikeCardNumberProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(12, 20).Draw(t, "len")
		body := rapid.SliceOfN(rapid.IntRange(0, 9), n-1, n-1).Draw(t, "body")
		check := luhnDigit(body)
		bad := (check + rapid.IntRange(1, 9).Draw(t, "off")) % 10
		sep := rapid.SampledFrom([]string{"", " ", "-"}).Draw(t, "sep")
		spaced := func(ds []int) string {
			parts := make([]string, len(ds))
			for i, d := range ds {
				parts[i] = strconv.Itoa(d)
			}
			return strings.Join(parts, sep)
		}
		inRange := n >= 13 && n <= 19
		if got := LooksLikeCardNumber(spaced(append(slices.Clone(body), check))); got != inRange {
			t.Fatalf("valid Luhn of %d digits: got %v", n, got)
		}
		if LooksLikeCardNumber(spaced(append(slices.Clone(body), bad))) {
			t.Fatalf("a wrong check digit passed: %s", digitString(append(slices.Clone(body), bad)))
		}
	})
}

// TestContinueURLKeepsTheShopperOnTheStorefrontProp: for any valid web base and any cart id, the link stays on
// the base's scheme and host, carries the cart id (whatever its bytes) as the one query parameter, points at
// the checkout only for a ready cart, and is empty for a cart that is no longer open.
func TestContinueURLKeepsTheShopperOnTheStorefrontProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		host := rapid.StringMatching(`[a-z]{1,8}(\.[a-z]{2,3})?(:[0-9]{2,4})?`).Draw(t, "host")
		path := rapid.SampledFrom([]string{"", "/", "/shop", "/shop/", "//"}).Draw(t, "path")
		base := rapid.SampledFrom([]string{"http", "https"}).Draw(t, "scheme") + "://" + host + path
		if !ValidWebBase(base) {
			t.Fatalf("generated base %q should be valid", base)
		}
		cartID := rapid.String().Draw(t, "cart")
		status := rapid.SampledFrom([]string{StatusIncomplete, StatusRequiresEscalation, StatusNotOpen, "other"}).Draw(t, "status")
		got := ContinueURL(base, status, cartID)
		if status == StatusNotOpen {
			if got != "" {
				t.Fatalf("not_open has a link: %q", got)
			}
			return
		}
		u, err := url.Parse(got)
		b, _ := url.Parse(base)
		if err != nil || u.Scheme != b.Scheme || u.Host != b.Host || u.User != nil || u.Fragment != "" {
			t.Fatalf("ContinueURL(%q, %q, %q) = %q leaves the storefront (%v)", base, status, cartID, got, err)
		}
		if q := u.Query(); len(q) != 1 || !q.Has("cartId") || q.Get("cartId") != cartID {
			t.Fatalf("query %v does not carry exactly cartId=%q", q, cartID)
		}
		if page := strings.HasSuffix(u.Path, "/checkout"); page != (status == StatusRequiresEscalation) {
			t.Fatalf("%q: checkout page=%v for status %q", got, page, status)
		}
	})
}

// TestAllowedRoutesAreExactlyTheTemplatesProp: every template filled with valid ids is allowed; the same path
// with another method or an invalid id in a slot is not; the returned map is a copy.
func TestAllowedRoutesAreExactlyTheTemplatesProp(t *testing.T) {
	routes := AllowedRoutes()
	type tpl struct {
		svc          Service
		method, path string
	}
	var all []tpl
	for _, s := range Services() {
		for _, r := range routes[s] {
			m, p, _ := strings.Cut(r, " ")
			all = append(all, tpl{s, m, p})
		}
	}
	rapid.Check(t, func(t *rapid.T) {
		r := rapid.SampledFrom(all).Draw(t, "route")
		segs, first := fillSlots(t, strings.Split(r.path, "/"))
		call := Call{Service: r.svc, Method: r.method, Path: strings.Join(segs, "/")}
		if !Allowed(call) {
			t.Fatalf("%+v is refused", call)
		}
		other := call
		other.Method = rapid.SampledFrom([]string{"PATCH", "TRACE", "HEAD", "get", ""}).Draw(t, "method")
		if Allowed(other) {
			t.Fatalf("%+v is allowed", other)
		}
		if first >= 0 {
			badSegs := slices.Clone(segs)
			badSegs[first] = rapid.SampledFrom([]string{"", "..", ".", "a/b", "a:verb", "-x", "a b"}).Draw(t, "bad")
			if bad := (Call{Service: r.svc, Method: r.method, Path: strings.Join(badSegs, "/")}); Allowed(bad) {
				t.Fatalf("%+v is allowed", bad)
			}
		}
		routes[r.svc][0] = "MUTATED"
		if AllowedRoutes()[r.svc][0] == "MUTATED" {
			t.Fatal("AllowedRoutes leaks the internal list")
		}
	})
}

// fillSlots replaces every {} segment by a valid id and returns the index of the first one (-1 when none).
func fillSlots(t *rapid.T, segs []string) ([]string, int) {
	first := -1
	for i, s := range segs {
		if s != "{}" {
			continue
		}
		segs[i] = genID().Draw(t, "id")
		if first < 0 {
			first = i
		}
	}
	return segs, first
}

// TestBudgetsForProp: every class gets its own budget; an unknown class falls back to the command budget; only
// all-positive budgets validate.
func TestBudgetsForProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		d := rapid.Int64Range(-2, 3)
		b := Budgets{Query: 0, Command: 0, Confirm: 0}
		q, c, f := d.Draw(t, "q"), d.Draw(t, "c"), d.Draw(t, "f")
		b.Query, b.Command, b.Confirm = dur(q), dur(c), dur(f)
		if b.For(Query) != b.Query || b.For(Command) != b.Command || b.For(Confirm) != b.Confirm {
			t.Fatalf("For maps a class to another budget: %+v", b)
		}
		if got := b.For(Class(rapid.IntRange(3, 100).Draw(t, "unknown"))); got != b.Command {
			t.Fatalf("unknown class got %v, want the command budget %v", got, b.Command)
		}
		if (b.Validate() == nil) != (q > 0 && c > 0 && f > 0) {
			t.Fatalf("Validate(%+v) = %v", b, b.Validate())
		}
	})
}
