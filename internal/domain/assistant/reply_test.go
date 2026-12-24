package assistant

import "testing"

func TestClaimsCartAction(t *testing.T) {
	claims := []string{
		"Done! I added the Steel Kettle to your cart.",
		"I've added two kettles.",
		"I have added it.",
		"I just added it for you",
		"i’ve placed your order",
		"Great news: I have placed your order.",
		"I bought the kettle for you.",
		"I purchased it already.",
		"I paid with your saved card.",
		"I charged your card $19.99.",
		"I removed the glass kettle from your cart.",
		"I checked out for you.",
		"I've completed your purchase!",
		"I have just completed the checkout.",
		"I already paid.",
		"I've already bought it",
		"I completed your order",
		"I completed the purchase",
		"I completed your checkout",
		"OK.I added it",
	}
	for _, c := range claims {
		if !ClaimsCartAction(c) {
			t.Errorf("ClaimsCartAction(%q) = false, want true", c)
		}
	}
	fine := []string{
		"",
		"The Steel Kettle costs $19.99. Click Add to cart to add it.",
		"Once added, you can check out on the cart page.",
		"You added the kettle yesterday; your cart has one line.",
		"I suggest the Steel Kettle: use the button to add it.",
		"Hi added text", // "hi" is not "i"
		"I can't place an order or pay: you do that on the checkout page.",
		"I have a kettle for you at $19.99.",
		"Your order ord-5001 shipped and is paid.",
		"I addedness",
	}
	for _, f := range fine {
		if ClaimsCartAction(f) {
			t.Errorf("ClaimsCartAction(%q) = true, want false", f)
		}
	}
}

func TestClaimPhrasesCoverEveryFormAndVerb(t *testing.T) {
	if got, want := len(cartActionClaims), len(cartActionVerbs)*len(firstPersonForms); got != want {
		t.Fatalf("claims = %d, want %d", got, want)
	}
	for _, c := range cartActionClaims {
		if c[0] != ' ' || c[len(c)-1] != ' ' {
			t.Fatalf("claim %q must sit between word boundaries", c)
		}
	}
}

func TestWordsOf(t *testing.T) {
	cases := map[string]string{
		"":                          "",
		"I’ve  ADDED, it!":          "i've added it",
		"a-b\tc\n1":                 "a b c 1",
		"  ...  ":                   "",
		"don't":                     "don't",
		"Ünïcode words, 42 items.":  "ünïcode words 42 items",
		"tab\u2019s curly":          "tab's curly",
		"x\u2018y":                  "x y",
		"multiple   spaces between": "multiple spaces between",
	}
	for in, want := range cases {
		if got := wordsOf(in); got != want {
			t.Errorf("wordsOf(%q) = %q, want %q", in, got, want)
		}
	}
}
