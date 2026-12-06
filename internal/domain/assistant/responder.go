package assistant

import (
	"fmt"
	"strings"
	"unicode"
)

// Bounds of the search query the deterministic responder derives.
const (
	MaxQueryWords = 6
	MaxQueryBytes = 200
)

// filler are the words of a chat message that say nothing about the product:
// greetings, requests, pronouns and articles. What is left is the query.
var filler = map[string]bool{
	"a": true, "an": true, "the": true, "some": true, "any": true, "of": true, "for": true, "to": true,
	"with": true, "and": true, "or": true, "in": true, "on": true, "at": true, "my": true, "me": true,
	"i": true, "im": true, "i'm": true, "we": true, "you": true, "your": true, "it": true, "is": true,
	"are": true, "be": true, "do": true, "does": true, "have": true, "has": true, "there": true,
	"want": true, "wanna": true, "need": true, "would": true, "like": true, "love": true, "looking": true,
	"look": true, "search": true, "find": true, "show": true, "get": true, "buy": true, "can": true,
	"could": true, "please": true, "pls": true, "help": true, "hi": true, "hello": true, "hey": true,
	"thanks": true, "thank": true, "what": true, "which": true, "something": true, "anything": true,
	"good": true, "best": true, "new": true, "sell": true, "got": true,
}

// SearchQuery turns the shopper's message into a catalog search: the words
// that are not filler, lower-cased, at most six of them and 200 bytes. ""
// means the message names nothing to search for.
func SearchQuery(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '\''
	})
	var kept []string
	size := 0
	for _, w := range words {
		w = strings.Trim(w, "-'")
		if w == "" || filler[w] {
			continue
		}
		if len(kept) == MaxQueryWords || size+len(w) > MaxQueryBytes {
			break
		}
		kept = append(kept, w)
		size += len(w) + 1
	}
	return strings.Join(kept, " ")
}

// The fixed replies of the deterministic responder.
const (
	replyAskWhat = "Tell me what you are looking for (a product name, a category or what you need it for) and I will search the catalog."
	replyNone    = "I could not find products matching %q. Try other words, or browse the categories."
	replyOne     = "I found one product matching %q. Take a look below."
	replyMany    = "I found %d products matching %q. Take a look below."
)

// DeterministicReply is the reply text for a search with query that found
// found products.
func DeterministicReply(query string, found int) string {
	if query == "" {
		return replyAskWhat
	}
	if found == 0 {
		return fmt.Sprintf(replyNone, query)
	}
	if found == 1 {
		return fmt.Sprintf(replyOne, query)
	}
	return fmt.Sprintf(replyMany, found, query)
}

// DeterministicProposal is the one proposal the deterministic responder
// makes: a single unit of the only product the search found, when that product
// can be bought (purchasable and in stock). Any other result proposes nothing.
func DeterministicProposal(products []Product) (Proposal, bool) {
	if len(products) != 1 {
		return Proposal{}, false
	}
	p := products[0]
	if !p.Purchasable || !p.InStock {
		return Proposal{}, false
	}
	return Proposal{ProductID: p.ID, Title: p.Title, Quantity: 1, Reason: "The only product that matches your search."}, true
}
