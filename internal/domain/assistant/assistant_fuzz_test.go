package assistant

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzValidateTranscript: any transcript text either is rejected with an *InvalidError, or fits every bound.
func FuzzValidateTranscript(f *testing.F) {
	for _, s := range []string{"", "hello", " ", "a\x00b", strings.Repeat("é", 2001), strings.Repeat("é", 2000), "\u00a0", "\xff"} {
		f.Add(s, "shopper", s)
	}
	f.Add("x", "assistant", "y")
	f.Add("x", "system", "y")
	f.Fuzz(func(t *testing.T, first, role, last string) {
		msgs := []Message{{Role: Role(role), Text: first}, shopperMessage(last)}
		if err := ValidateTranscript(msgs); err != nil {
			if _, ok := err.(*InvalidError); !ok { //nolint:errorlint // the concrete type is the contract here
				t.Fatalf("rejection %T is not *InvalidError", err)
			}
			return
		}
		for _, m := range msgs {
			if (m.Role != RoleShopper && m.Role != RoleAssistant) || strings.ContainsRune(m.Text, 0) ||
				strings.TrimSpace(m.Text) == "" || utf8.RuneCountInString(m.Text) > MaxTextRunes {
				t.Fatalf("accepted %q", m)
			}
		}
	})
}

// FuzzSearchQuery: any message gives a query within its bounds that no longer changes when derived again.
func FuzzSearchQuery(f *testing.F) {
	for _, s := range []string{"", "I need a kettle please", "--- ''' ---", strings.Repeat("kettle ", 100), "a-b c'd", "É\xffé", strings.Repeat("x", 300)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		q := SearchQuery(text)
		if len(q) > MaxQueryBytes || len(strings.Fields(q)) > MaxQueryWords || SearchQuery(q) != q {
			t.Fatalf("SearchQuery(%q) = %q", text, q)
		}
	})
}

// FuzzClaimsCartAction: never panics; a reply flagged as a claim names one of the acts the assistant cannot do.
func FuzzClaimsCartAction(f *testing.F) {
	for _, s := range []string{"", "I added the kettle", "I’ve placed your order", "you added it", "I\xffadded", "I   JUST   paid!!"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, reply string) {
		if !ClaimsCartAction(reply) {
			return
		}
		low := strings.ToLower(reply)
		found := false
		for _, v := range cartActionVerbs {
			found = found || strings.Contains(low, strings.Fields(v)[0])
		}
		if !found {
			t.Fatalf("%q is flagged but names no act", reply)
		}
	})
}

// FuzzShopperMentioned: never panics; a mention is a real substring of a shopper message, and an assistant
// message never counts.
func FuzzShopperMentioned(f *testing.F) {
	for _, s := range []string{"ord-1", "", "a.", "..", "é"} {
		f.Add("my order is ord-1.", s)
	}
	f.Fuzz(func(t *testing.T, text, id string) {
		if ShopperMentioned([]Message{{Role: RoleAssistant, Text: text}}, id) {
			t.Fatalf("an assistant message mentions %q", id)
		}
		if ShopperMentioned([]Message{shopperMessage(text)}, id) && (id == "" || !strings.Contains(text, id)) {
			t.Fatalf("%q reported in %q", id, text)
		}
	})
}

// FuzzCanonicalArgs: arbitrary model arguments (any JSON object) give a key that is JSON for the same
// arguments, and canonicalising the decoded key gives the key again.
func FuzzCanonicalArgs(f *testing.F) {
	for _, s := range []string{`{}`, `{"a":1,"b":[true,null,"x"]}`, `{"b":{"z":1,"a":2},"a":1e400}`, `{"":""}`, `null`, `{"a":1}{`, `{"a":9007199254740993}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var args map[string]any
		if json.Unmarshal(raw, &args) != nil {
			return
		}
		key := CanonicalArgs(args)
		if len(args) == 0 {
			if key != "{}" {
				t.Fatalf("no arguments gave %q", key)
			}
			return
		}
		var back map[string]any
		if err := json.Unmarshal([]byte(key), &back); err != nil || !reflect.DeepEqual(back, args) {
			t.Fatalf("%q does not decode back to %v (%v)", key, args, err)
		}
		if CanonicalArgs(back) != key {
			t.Fatalf("not canonical: %q", key)
		}
	})
}
