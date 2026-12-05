// Package assistant holds the pure rules of the storefront shopping assistant
// (docs/adr/0010): the transcript the page sends, the closed catalogue of tools
// the model may call and their authority, the control envelope of one turn,
// the products and cart proposals a turn may return, and the deterministic
// responder that answers when no model does. No I/O, standard library only.
package assistant

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Role is who wrote one message of the transcript.
type Role string

// The two roles of a transcript. The shopper writes, the assistant answers.
const (
	RoleShopper   Role = "shopper"
	RoleAssistant Role = "assistant"
)

// Transcript bounds (pinned by the contract of POST /assistant/turns).
const (
	MaxMessages  = 20
	MaxTextRunes = 2000
)

// Message is one message of the transcript the page sends back each turn: the
// BFF stores nothing, so the conversation travels with the request.
type Message struct {
	Role Role
	Text string
}

// InvalidError is a transcript the page sent that breaks the rules. Detail is
// safe to return to the client: it names the rule, never the message text.
type InvalidError struct {
	Detail string
}

func (e *InvalidError) Error() string { return "invalid assistant turn: " + e.Detail }

func invalid(format string, args ...any) error {
	return &InvalidError{Detail: fmt.Sprintf(format, args...)}
}

// ValidateTranscript checks the rules of a turn's transcript: 1 to 20
// messages, each written by the shopper or the assistant, each 1 to 2000
// characters that are not all blank and hold no NUL, the last one the
// shopper's (a turn answers the shopper).
func ValidateTranscript(msgs []Message) error {
	if len(msgs) == 0 {
		return invalid("messages must hold at least one message")
	}
	if len(msgs) > MaxMessages {
		return invalid("messages may hold at most %d messages", MaxMessages)
	}
	for i, m := range msgs {
		if err := validateMessage(i, m); err != nil {
			return err
		}
	}
	if msgs[len(msgs)-1].Role != RoleShopper {
		return invalid("the last message must be the shopper's")
	}
	return nil
}

func validateMessage(i int, m Message) error {
	if m.Role != RoleShopper && m.Role != RoleAssistant {
		return invalid("messages[%d].role must be shopper or assistant", i)
	}
	if strings.ContainsRune(m.Text, 0) {
		return invalid("messages[%d].text must not contain a NUL character", i)
	}
	if strings.TrimSpace(m.Text) == "" {
		return invalid("messages[%d].text must not be blank", i)
	}
	if utf8.RuneCountInString(m.Text) > MaxTextRunes {
		return invalid("messages[%d].text may hold at most %d characters", i, MaxTextRunes)
	}
	return nil
}

// LastShopperText is the text of the last shopper message ("" when none).
func LastShopperText(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleShopper {
			return msgs[i].Text
		}
	}
	return ""
}

// ValidPostalPrefix reports whether s is a destination postal prefix: exactly
// three ASCII letters or digits. Never an address.
func ValidPostalPrefix(s string) bool {
	if len(s) != 3 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isASCIIAlnum(rune(s[i])) {
			return false
		}
	}
	return true
}

func isASCIIAlnum(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// ShopperMentioned reports whether id appears as a whole word in one of the
// shopper's own messages. The assistant reads an order only by an id the
// shopper typed, never by one the model made up or took from elsewhere.
func ShopperMentioned(msgs []Message, id string) bool {
	if id == "" {
		return false
	}
	for _, m := range msgs {
		if m.Role == RoleShopper && hasWord(m.Text, id) {
			return true
		}
	}
	return false
}

// hasWord splits text into words of letters, digits, '.', '_' and '-' (a
// trailing full stop is punctuation, not part of the id) and looks for id.
func hasWord(text, id string) bool {
	words := strings.FieldsFunc(text, func(r rune) bool {
		return !isASCIIAlnum(r) && r != '.' && r != '_' && r != '-'
	})
	for _, w := range words {
		if strings.TrimRight(w, ".") == id {
			return true
		}
	}
	return false
}
