package assistant

import (
	"strings"
	"testing"
)

func TestSearchQueryStripsFiller(t *testing.T) {
	for in, want := range map[string]string{
		"Hi! I'm looking for a steel kettle, please":      "steel kettle",
		"Do you have any USB-C chargers?":                 "usb-c chargers",
		"Can you help me find something for my dog's bed": "dog's bed",
		"hello":                                "",
		"   ":                                  "",
		"-- '' --":                             "",
		"Café crème 2 cups":                    "café crème 2 cups",
		"red blue green black white pink gray": "red blue green black white pink",
		"I want the 'best' kettle":             "kettle",
	} {
		if got := SearchQuery(in); got != want {
			t.Errorf("SearchQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchQueryIsBoundedTo200Bytes(t *testing.T) {
	long := strings.Repeat("a", 120)
	got := SearchQuery(long + " " + strings.Repeat("b", 79) + " " + "c")
	if got != long+" "+strings.Repeat("b", 79) {
		t.Fatalf("query = %q (%d bytes)", got, len(got))
	}
	if exact := SearchQuery(long + " " + strings.Repeat("b", 78) + " c"); len(exact) > MaxQueryBytes {
		t.Fatalf("query has %d bytes", len(exact))
	}
	if got := SearchQuery(strings.Repeat("x", MaxQueryBytes+1)); got != "" {
		t.Fatalf("an over-long single word = %q", got)
	}
	if got := SearchQuery(strings.Repeat("x", MaxQueryBytes)); len(got) != MaxQueryBytes {
		t.Fatalf("a 200-byte word = %d bytes", len(got))
	}
}

func TestDeterministicReply(t *testing.T) {
	for _, c := range []struct {
		query string
		found int
		want  string
	}{
		{"", 0, replyAskWhat},
		{"", 3, replyAskWhat},
		{"kettle", 0, `I could not find products matching "kettle". Try other words, or browse the categories.`},
		{"kettle", 1, `I found one product matching "kettle". Take a look below.`},
		{"kettle", 2, `I found 2 products matching "kettle". Take a look below.`},
	} {
		if got := DeterministicReply(c.query, c.found); got != c.want {
			t.Errorf("DeterministicReply(%q, %d) = %q", c.query, c.found, got)
		}
	}
}

func TestDeterministicProposal(t *testing.T) {
	buyable := Product{ID: "p1", Title: "Kettle", InStock: true, Purchasable: true}
	got, ok := DeterministicProposal([]Product{buyable})
	want := Proposal{ProductID: "p1", Title: "Kettle", Quantity: 1, Reason: "The only product that matches your search."}
	if !ok || got != want {
		t.Fatalf("proposal = %+v %v", got, ok)
	}
	for name, products := range map[string][]Product{
		"none":            nil,
		"two":             {buyable, buyable},
		"not purchasable": {{ID: "p1", InStock: true}},
		"out of stock":    {{ID: "p1", Purchasable: true}},
	} {
		if got, ok := DeterministicProposal(products); ok || got != (Proposal{}) {
			t.Errorf("%s: proposal = %+v", name, got)
		}
	}
}
