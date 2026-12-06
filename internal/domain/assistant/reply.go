package assistant

import (
	"strings"
	"unicode"
)

// The assistant reads and proposes; it never changes a cart, places an order
// or pays (docs/adr/0010). A reply in which it claims, in the first person,
// to have done one of those is out of its vocabulary: the shopper would
// believe something happened that did not (docs/adr/0012).

// cartActionVerbs are the acts the assistant cannot perform.
var cartActionVerbs = []string{
	"added", "removed", "placed", "bought", "purchased", "paid", "charged", "checked out", "completed the purchase",
	"completed your purchase", "completed your order", "completed the checkout", "completed your checkout",
}

// firstPersonForms are the ways a reply says "I did it".
var firstPersonForms = []string{"i ", "i've ", "i have ", "i just ", "i've just ", "i have just ", "i already ", "i've already "}

// cartActionClaims are the claim phrases, each between word boundaries.
var cartActionClaims = claimPhrases()

func claimPhrases() []string {
	out := make([]string, 0, len(cartActionVerbs)*len(firstPersonForms))
	for _, form := range firstPersonForms {
		for _, verb := range cartActionVerbs {
			out = append(out, " "+form+verb+" ")
		}
	}
	return out
}

// ClaimsCartAction reports whether reply claims, in the first person, that
// the assistant changed a cart, placed an order or paid ("I added the kettle
// to your cart", "I've placed your order"). Case, punctuation and the curly
// apostrophe do not matter; "you added" or "once added" are not claims.
func ClaimsCartAction(reply string) bool {
	text := " " + wordsOf(reply) + " "
	for _, claim := range cartActionClaims {
		if strings.Contains(text, claim) {
			return true
		}
	}
	return false
}

// wordsOf lower-cases s, keeps letters, digits and apostrophes (the curly
// one folded to '), and joins the words with single spaces.
func wordsOf(s string) string {
	s = strings.ReplaceAll(strings.ToLower(s), "\u2019", "'")
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
	}), " ")
}
