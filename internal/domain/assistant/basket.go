package assistant

import "strings"

// Bounds of what one turn returns.
const (
	MaxProducts    = 6
	MaxProposals   = 4
	MinQuantity    = 1
	MaxQuantity    = 99
	MaxReasonRunes = 200
)

// Product is a product the turn shows the shopper, as the catalog answered it.
type Product struct {
	ID          string
	Title       string
	PriceMinor  int64
	Currency    string
	InStock     bool
	Purchasable bool
	ImageURL    string
}

// Proposal is a cart line the assistant suggests. It changes nothing: the
// shopper's click on the page runs the add-to-cart.
type Proposal struct {
	ProductID string
	Title     string
	Quantity  int
	Reason    string
}

// Basket collects what a turn returns: the products the tools showed (first
// seen first, each once, at most six) and the proposals (each product once,
// at most four).
type Basket struct {
	products  []Product
	proposals []Proposal
}

// AddProduct keeps p unless the basket already shows it or is full.
func (b *Basket) AddProduct(p Product) {
	if len(b.products) >= MaxProducts {
		return
	}
	for _, have := range b.products {
		if have.ID == p.ID {
			return
		}
	}
	b.products = append(b.products, p)
}

// Propose records a proposal. A second proposal for the same product replaces
// the first; a quantity off 1..99, a blank reason, or a fifth product is
// refused. The reason is kept on one line and cut to 200 characters.
func (b *Basket) Propose(p Proposal) error {
	if p.Quantity < MinQuantity || p.Quantity > MaxQuantity {
		return invalid("quantity must be between %d and %d", MinQuantity, MaxQuantity)
	}
	p.Reason = oneLine(p.Reason, MaxReasonRunes)
	if p.Reason == "" {
		return invalid("reason must not be blank")
	}
	for i, have := range b.proposals {
		if have.ProductID == p.ProductID {
			b.proposals[i] = p
			return nil
		}
	}
	if len(b.proposals) >= MaxProposals {
		return invalid("a turn may propose at most %d products", MaxProposals)
	}
	b.proposals = append(b.proposals, p)
	return nil
}

// Products are the products to show, never nil.
func (b *Basket) Products() []Product { return append([]Product{}, b.products...) }

// Proposals are the cart proposals, never nil.
func (b *Basket) Proposals() []Proposal { return append([]Proposal{}, b.proposals...) }

// oneLine collapses whitespace and cuts s to max runes.
func oneLine(s string, maxRunes int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	return string(r[:min(len(r), maxRunes)])
}

// HandoffKind is where the page sends the shopper next.
type HandoffKind string

// The two hand-offs. The page owns both pages; the assistant only links them.
const (
	HandoffViewCart HandoffKind = "view_cart"
	HandoffCheckout HandoffKind = "checkout"
)

// Handoff is a link into the storefront the turn suggests.
type Handoff struct {
	Kind HandoffKind
	Path string
}

// ChooseHandoff picks the hand-off of a turn: checkout when the shopper's cart
// was read and is ready for checkout, the cart page when the turn proposes
// lines, none otherwise.
func ChooseHandoff(cartReady, hasProposals bool) (Handoff, bool) {
	if cartReady {
		return Handoff{Kind: HandoffCheckout, Path: "/checkout"}, true
	}
	if hasProposals {
		return Handoff{Kind: HandoffViewCart, Path: "/cart"}, true
	}
	return Handoff{}, false
}
