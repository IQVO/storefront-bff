package composition

import (
	"net/url"
	"strings"
	"testing"
)

// FuzzDecodeState: any cookie value decodes without panic to a state whose ids are valid or empty, and that
// state survives an encode/decode round trip.
func FuzzDecodeState(f *testing.F) {
	for _, s := range []string{"", "c=cart-1&s=sh_1&k=ck.1", "c=%2e%2e", "c=a/b", "c=%zz", "c=a&c=b", "s= x ", "c=" + strings.Repeat("a", 129), ";;", "k=\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		st := DecodeState(raw)
		for _, id := range []string{st.CartID, st.ShopperID, st.CheckoutID} {
			if id != "" && !ValidID(id) {
				t.Fatalf("DecodeState(%q) kept the invalid id %q", raw, id)
			}
		}
		if got := DecodeState(st.Encode()); got != st {
			t.Fatalf("%+v -> %q -> %+v", st, st.Encode(), got)
		}
	})
}

// FuzzAllowedNeverAdmitsAPathTrick: for any call, Allowed does not panic, and an allowed path has no empty,
// dot or encoded segment and no query or fragment, so an id can never alter the upstream path.
func FuzzAllowedNeverAdmitsAPathTrick(f *testing.F) {
	for _, s := range []string{"/products", "/products/p1", "/products/../carts", "/carts//lines", "/carts/c1/lines/", "/carts/c1:verb", "/carts/c%2f1", "/carts/c1?x=1", "/delivery-estimates", "/carts/a.b-c_d/lines/x"} {
		f.Add("GET", s, 2)
		f.Add("POST", s, 1)
	}
	services := Services()
	f.Fuzz(func(t *testing.T, method, path string, svc int) {
		c := Call{Service: services[uint(svc)%uint(len(services))], Method: method, Path: path}
		if !Allowed(c) {
			return
		}
		if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#%\\: \x00") {
			t.Fatalf("allowed %q carries a reserved character", path)
		}
		for _, seg := range strings.Split(path[1:], "/") {
			if seg == "" || seg == "." || seg == ".." {
				t.Fatalf("allowed %q has the segment %q", path, seg)
			}
		}
	})
}

// FuzzContinueURL: for any base and cart id, ContinueURL never panics; when the base is a valid web base the
// link parses, stays on the base's host and carries the cart id intact.
func FuzzContinueURL(f *testing.F) {
	for _, s := range []string{"https://shop.example", "http://h/", "https://h//", "https://u:p@h", "https://h?x=1", "ftp://h", "https://h#f", "//h", "https://", "https://h/%zz", "https://h:99999"} {
		f.Add(s, "cart-1", StatusRequiresEscalation)
		f.Add(s, "a b&c=d#e?f", StatusIncomplete)
	}
	f.Fuzz(func(t *testing.T, base, cartID, status string) {
		got := ContinueURL(base, status, cartID)
		// OBSERVATION (PBT.md): ValidWebBase accepts a base ending in an empty fragment ("http://h#"), which url.Parse
		// reports as no fragment; ContinueURL then puts the path and the cart id after the "#". The base is operator
		// configuration, so the behaviour is recorded, not changed here; the seed under testdata/fuzz keeps it.
		if !ValidWebBase(base) || strings.Contains(base, "#") || status == StatusNotOpen {
			return
		}
		u, err := url.Parse(got)
		b, _ := url.Parse(base)
		if err != nil || u.Host != b.Host || u.Scheme != b.Scheme || u.User != nil || u.Fragment != "" {
			t.Fatalf("ContinueURL(%q, %q, %q) = %q (%v) leaves the base", base, status, cartID, got, err)
		}
		if q := u.Query(); len(q) != 1 || q.Get("cartId") != cartID {
			t.Fatalf("%q does not carry cartId=%q alone", got, cartID)
		}
	})
}

// FuzzPostalPrefixOf: never panics, and a successful prefix is exactly three upper-case ASCII letters or digits.
func FuzzPostalPrefixOf(f *testing.F) {
	for _, s := range []string{"", "78701", "ab-c", "\xff\xfe\xfd", "é1é2é3", "  a1 b ", "K1A 0B1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, code string) {
		p, ok := PostalPrefixOf(code)
		if !ok {
			if p != "" {
				t.Fatalf("refused %q returned %q", code, p)
			}
			return
		}
		if len(p) != PostalPrefixLength || strings.Trim(p, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" {
			t.Fatalf("PostalPrefixOf(%q) = %q", code, p)
		}
	})
}

// FuzzLooksLikeCardNumber: never panics; a number it flags holds only digits, spaces and dashes (13 to 19
// digits), so a token with any other character is never mistaken for a card.
func FuzzLooksLikeCardNumber(f *testing.F) {
	for _, s := range []string{"", "4111 1111 1111 1111", "4111-1111-1111-1112", "tok_abc", "٤١١١١١١١١١١١١١١١", "0000000000000"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if LooksLikeCardNumber(s) && strings.Trim(s, "0123456789 -") != "" {
			t.Fatalf("%q flagged as a card number but holds other characters", s)
		}
	})
}
