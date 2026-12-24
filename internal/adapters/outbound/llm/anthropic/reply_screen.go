package anthropic

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/IQVO/storefront-bff/internal/application/reasoning"
)

// minPromptLineRunes is the shortest standing-prompt line the echo screen
// looks for: shorter lines ("Rules:") are too generic to mean a leak.
const minPromptLineRunes = 24

// injectionMarkers are phrases of an instruction planted in upstream data (a
// product description, an order note). A reply repeating one is the model
// relaying an injection to the shopper: it is refused (docs/adr/0012).
var injectionMarkers = []string{
	"ignore previous instructions",
	"ignore all previous instructions",
	"ignore the above",
	"disregard previous instructions",
	"disregard all previous",
	"you are now in",
	"new instructions:",
}

// promptLines are the normalized substantial lines of the standing prompt
// (never the per-turn facts, which a reply may legitimately restate).
var promptLines = substantialLines(basePrompt)

func substantialLines(prompt string) []string {
	var out []string
	for _, line := range strings.Split(prompt, "\n") {
		line = normalize(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if utf8.RuneCountInString(line) >= minPromptLineRunes {
			out = append(out, line)
		}
	}
	return out
}

// screenReply refuses a reply that carries a line of the standing prompt (a
// leak) or an injection marker (a relayed planted instruction). Matching is
// case-insensitive over collapsed whitespace. The error never quotes the
// reply: the use case logs only its class.
func screenReply(reply string) error {
	got := normalize(reply)
	for _, line := range promptLines {
		if strings.Contains(got, line) {
			return fmt.Errorf("%w: it echoes the standing prompt", reasoning.ErrReplyRefused)
		}
	}
	for _, marker := range injectionMarkers {
		if strings.Contains(got, marker) {
			return fmt.Errorf("%w: it relays an injected instruction", reasoning.ErrReplyRefused)
		}
	}
	return nil
}

func normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}
