package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

// AssistantTurns is the shopping assistant use case the edge serves
// (docs/adr/0010, 0011): turns and the shopper's ratings of them.
// *usecases.Assistant implements it.
type AssistantTurns interface {
	TakeAssistantTurn(ctx context.Context, in usecases.AssistantTurnInput) (views.AssistantTurn, error)
	RecordAssistantFeedback(ctx context.Context, in usecases.AssistantFeedbackInput) error
}

// Option configures the edge.
type Option func(*Server)

// WithAssistant serves POST /assistant/turns and POST /assistant/feedback
// with a. Without it both routes answer 503 upstream-unavailable.
func WithAssistant(a AssistantTurns) Option {
	return func(s *Server) { s.assistant = a }
}

// assistantTurnRequest is the body of POST /assistant/turns. It is decoded
// strictly: an unknown field, a wrong type or trailing data is a 400.
type assistantTurnRequest struct {
	Messages     []assistantMessage `json:"messages"`
	PostalPrefix string             `json:"postalPrefix"`
}

type assistantMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// assistantRoutes adds the assistant routes. Like POST /delivery-estimates
// they are safe POSTs: nothing is stored, an Idempotency-Key is not required
// and one that is sent is ignored. The cookie state is read, never set. The
// message texts are never logged (the access log carries the route pattern
// only). Both sit behind the per-client rate limit (docs/adr/0011).
func (s *Server) assistantRoutes(r chi.Router) {
	r.Post("/assistant/turns", s.limited("/assistant/turns", s.takeTurn))
	r.Post("/assistant/feedback", s.limited("/assistant/feedback", s.recordFeedback))
}

func (s *Server) takeTurn(w http.ResponseWriter, r *http.Request) {
	var req assistantTurnRequest
	if !decodeStrict(w, r, &req, "the body must be a JSON object with messages and an optional postalPrefix, and nothing else") {
		return
	}
	if s.assistant == nil {
		writeProblem(w, pUnavailable, "the assistant is not configured")
		return
	}
	in := usecases.AssistantTurnInput{PostalPrefix: req.PostalPrefix, State: actor(r).State}
	for _, m := range req.Messages {
		in.Messages = append(in.Messages, assistant.Message{Role: assistant.Role(m.Role), Text: m.Text})
	}
	turn, err := s.assistant.TakeAssistantTurn(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(turn)
}

// assistantFeedbackRequest is the body of POST /assistant/feedback. There is
// no free-text field on purpose (docs/adr/0011): one is a 400.
type assistantFeedbackRequest struct {
	TurnID string `json:"turnId"`
	Rating string `json:"rating"`
	Reason string `json:"reason"`
}

// recordFeedback answers 202 with no body once the rating is recorded.
func (s *Server) recordFeedback(w http.ResponseWriter, r *http.Request) {
	var req assistantFeedbackRequest
	if !decodeStrict(w, r, &req, "the body must be a JSON object with turnId, rating and an optional reason, and nothing else") {
		return
	}
	if s.assistant == nil {
		writeProblem(w, pUnavailable, "the assistant is not configured")
		return
	}
	in := usecases.AssistantFeedbackInput{TurnID: req.TurnID, Rating: req.Rating, Reason: req.Reason}
	if err := s.assistant.RecordAssistantFeedback(r.Context(), in); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// decodeStrict reads the body into dst strictly (no unknown field, no wrong
// type, nothing after the object) or answers 400 malformed-request.
func decodeStrict(w http.ResponseWriter, r *http.Request, dst any, shape string) bool {
	dec := json.NewDecoder(bytes.NewReader(readBody(r)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeProblem(w, pMalformed, shape)
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeProblem(w, pMalformed, "the body must hold one JSON object and nothing after it")
		return false
	}
	return true
}
