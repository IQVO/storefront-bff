package usecases

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// This file holds the use cases of the agent surface (the MCP adapter). Each
// one is built from the route use cases the REST edge calls (SearchProducts,
// GetCart, AddLine, ...), so the closed allowlist, the time budgets, the
// breaker below them and the Idempotency-Key minting are the very same code.
// What an agent gets back is a typed view (internal/application/views), never
// a relayed body: the cookie, the shopper and any address stay on the REST
// edge.

// RefusalError is an upstream answer that is not a success, reduced to what an
// agent may read: the problem's stable slug, its title and a bounded detail.
// It is an error so a use case can return it where it would return a view.
type RefusalError struct {
	Status int
	Slug   string
	Title  string
	Detail string
}

// stateOpen is the state of a cart that can still change and be checked out.
const stateOpen = "OPEN"

// Bodies of the cart commands the agent use cases send. Typed, so the wire
// names live in one place (the contract of shopping-cart).
type (
	quantityBody struct {
		Quantity int `json:"quantity"`
	}
	addLineBody struct {
		CatalogItemID string `json:"catalogItemId"`
		Quantity      int    `json:"quantity"`
	}
	destinationBody struct {
		Prefix string `json:"destinationPostalPrefix"`
	}
)

// maxProblemText bounds the title and detail copied out of an upstream problem.
const maxProblemText = 200

func (r *RefusalError) Error() string {
	if r.Detail != "" {
		return r.Slug + ": " + r.Detail
	}
	return r.Slug + ": " + r.Title
}

// refusalOf reads an upstream problem+json answer. An answer that is not a
// problem document still yields a refusal named after its status.
func refusalOf(reply composition.Reply) *RefusalError {
	var p struct {
		Type   string `json:"type"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(reply.Body, &p)
	slug := p.Type
	if i := strings.LastIndex(slug, "/"); i >= 0 {
		slug = slug[i+1:]
	}
	if slug == "" || len(slug) > 64 || strings.ContainsAny(slug, " \t\r\n:") {
		slug = "upstream-" + strconv.Itoa(reply.Status)
	}
	return &RefusalError{Status: reply.Status, Slug: slug, Title: cleanText(p.Title), Detail: cleanText(p.Detail)}
}

// cleanText keeps a problem's text short and on one line.
func cleanText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxProblemText {
		s = string(r[:maxProblemText])
	}
	return s
}

// mustBeOK turns a non-2xx reply into its RefusalError.
func mustBeOK(out Outcome) error {
	if out.Reply.OK() {
		return nil
	}
	return refusalOf(out.Reply)
}

func malformed(s composition.Service) error {
	return composition.UpstreamError(composition.ErrUpstreamUnavailable, s)
}

func toMessages(in []composition.Message) []views.Message {
	out := make([]views.Message, 0, len(in))
	for _, m := range in {
		out = append(out, views.Message{Type: m.Type, Code: m.Code, Text: m.Text})
	}
	return out
}

func requireKey(a Actor) error {
	if !composition.ValidClientKey(a.IdempotencyKey) {
		return composition.Invalid("idempotencyKey is required: 1 to 128 visible ASCII characters, new for each intended action and reused only to retry it")
	}
	return nil
}
