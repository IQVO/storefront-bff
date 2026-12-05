package views

// --- shopping assistant (docs/adr/0010) ------------------------------------------

// AssistantProduct is a product a turn shows: the catalog's own price in minor
// units and its stock flags.
type AssistantProduct struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	PriceMinor  int64  `json:"priceMinor"`
	Currency    string `json:"currency"`
	InStock     bool   `json:"inStock"`
	Purchasable bool   `json:"purchasable"`
	ImageURL    string `json:"imageUrl,omitempty"`
}

// CartProposal is a cart line the assistant suggests. Nothing was added: the
// shopper's click on the page runs the add-to-cart.
type CartProposal struct {
	Kind      string `json:"kind"`
	ProductID string `json:"productId"`
	Title     string `json:"title"`
	Quantity  int    `json:"quantity"`
	Reason    string `json:"reason"`
}

// AssistantHandoff is a link into the storefront the turn suggests.
type AssistantHandoff struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

// AssistantTurn is the answer of POST /assistant/turns.
type AssistantTurn struct {
	TurnID    string             `json:"turnId"`
	Reply     string             `json:"reply"`
	Products  []AssistantProduct `json:"products"`
	Proposals []CartProposal     `json:"proposals"`
	Handoff   *AssistantHandoff  `json:"handoff,omitempty"`
	Source    string             `json:"source"`
}

// The two sources of a turn's answer.
const (
	SourceModel         = "model"
	SourceDeterministic = "deterministic"
)

// ProposalKindAddToCart is the only kind of cart proposal.
const ProposalKindAddToCart = "add_to_cart"
