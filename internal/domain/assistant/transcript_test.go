package assistant

import (
	"errors"
	"strings"
	"testing"
)

func shopper(text string) Message { return Message{Role: RoleShopper, Text: text} }

func TestValidateTranscriptAccepts(t *testing.T) {
	twenty := make([]Message, MaxMessages)
	for i := range twenty {
		twenty[i] = shopper("hi")
	}
	for name, msgs := range map[string][]Message{
		"one shopper message":   {shopper("kettle")},
		"a conversation":        {shopper("kettle"), {Role: RoleAssistant, Text: "Which one?"}, shopper("steel")},
		"twenty messages":       twenty,
		"2000 characters":       {shopper(strings.Repeat("é", MaxTextRunes))},
		"one visible character": {shopper(" a ")},
	} {
		if err := ValidateTranscript(msgs); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValidateTranscriptRefuses(t *testing.T) {
	twentyOne := make([]Message, MaxMessages+1)
	for i := range twentyOne {
		twentyOne[i] = shopper("hi")
	}
	for _, c := range []struct {
		name string
		msgs []Message
		want string
	}{
		{"none", nil, "messages must hold at least one message"},
		{"twenty-one", twentyOne, "messages may hold at most 20 messages"},
		{"unknown role", []Message{{Role: "system", Text: "x"}}, "messages[0].role must be shopper or assistant"},
		{"NUL", []Message{shopper("a\x00b")}, "messages[0].text must not contain a NUL character"},
		{"blank", []Message{shopper("ok"), shopper(" \n\t")}, "messages[1].text must not be blank"},
		{"empty", []Message{shopper("")}, "messages[0].text must not be blank"},
		{"2001 characters", []Message{shopper(strings.Repeat("é", MaxTextRunes+1))}, "messages[0].text may hold at most 2000 characters"},
		{"assistant last", []Message{shopper("hi"), {Role: RoleAssistant, Text: "hello"}}, "the last message must be the shopper's"},
	} {
		err := ValidateTranscript(c.msgs)
		var inv *InvalidError
		if !errors.As(err, &inv) || inv.Detail != c.want {
			t.Errorf("%s: error = %v, want detail %q", c.name, err, c.want)
			continue
		}
		if err.Error() != "invalid assistant turn: "+c.want {
			t.Errorf("%s: Error() = %q", c.name, err.Error())
		}
	}
}

func TestLastShopperText(t *testing.T) {
	msgs := []Message{shopper("first"), shopper("second"), {Role: RoleAssistant, Text: "answer"}}
	if got := LastShopperText(msgs); got != "second" {
		t.Fatalf("got %q", got)
	}
	if got := LastShopperText([]Message{shopper("only"), {Role: RoleAssistant, Text: "a"}}); got != "only" {
		t.Fatalf("the first message: got %q", got)
	}
	if got := LastShopperText([]Message{{Role: RoleAssistant, Text: "x"}}); got != "" {
		t.Fatalf("no shopper message: got %q", got)
	}
}

func TestValidPostalPrefix(t *testing.T) {
	for s, want := range map[string]bool{
		"787": true, "SW1": true, "a0Z": true, "zz9": true, "AZ0": true,
		"": false, "78": false, "7870": false, "78-": false, "7 8": false, "é78": false, "7/8": false,
		"@00": false, "[00": false, "`00": false, "{00": false, ":00": false,
	} {
		if got := ValidPostalPrefix(s); got != want {
			t.Errorf("ValidPostalPrefix(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestShopperMentioned(t *testing.T) {
	msgs := []Message{
		shopper("Where is my order ord-5001? Also ORD_7."),
		{Role: RoleAssistant, Text: "Order ord-9999 is late."},
		shopper("and ord.42."),
	}
	for id, want := range map[string]bool{
		"ord-5001": true, "ORD_7": true, "ord.42": true,
		"ord-9999": false, "ord-500": false, "": false, "5001": false, "ord": false,
	} {
		if got := ShopperMentioned(msgs, id); got != want {
			t.Errorf("ShopperMentioned(%q) = %v, want %v", id, got, want)
		}
	}
	if !ShopperMentioned([]Message{shopper("éord-1")}, "ord-1") {
		t.Error("a non-ASCII letter must split words")
	}
	if !ShopperMentioned([]Message{shopper("ordš")}, "ord") || ShopperMentioned([]Message{shopper("ordš")}, "orda") {
		t.Error("a letter above ASCII must split words, never alias an ASCII one")
	}
	if !ShopperMentioned([]Message{shopper("x:az09AZ")}, "az09AZ") {
		t.Error("letters and digits of every case belong to the word")
	}
}

// TestShopperMentionedRapidSeed9973806631708773265 pins the case TestShopperMentionedProp shrank to: id "ok". The
// old filler "see okx ok" really holds "ok" as a whole word, so it is mentioned; only the glued word on its own
// filler is not.
func TestShopperMentionedRapidSeed9973806631708773265(t *testing.T) {
	if !ShopperMentioned([]Message{shopper("see okx ok")}, "ok") {
		t.Error(`"ok" is a whole word of "see okx ok"`)
	}
	for _, text := range []string{"SEE okx OK", "SEE xok OK", "SEE ok-1 OK", "SEE ok_ OK"} {
		if ShopperMentioned([]Message{shopper(text)}, "ok") {
			t.Errorf(`"ok" found inside a longer word of %q`, text)
		}
	}
}
