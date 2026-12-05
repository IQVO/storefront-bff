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
// (docs/adr/0010). *usecases.Assistant implements it.
type AssistantTurns interface {
	TakeAssistantTurn(ctx context.Context, in usecases.AssistantTurnInput) (views.AssistantTurn, error)
}

// Option configures the edge.
type Option func(*Server)

// WithAssistant serves POST /assistant/turns with a. Without it the route
// answers 503 upstream-unavailable.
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

// assistantRoutes adds the assistant route. Like POST /delivery-estimates it is
// a safe POST: nothing is stored, an Idempotency-Key is not required and one
// that is sent is ignored. The cookie state is read, never set. The message
// texts are never logged (the access log carries the route pattern only).
func (s *Server) assistantRoutes(r chi.Router) {
	r.Post("/assistant/turns", func(w http.ResponseWriter, r *http.Request) {
		req, ok := decodeAssistantTurn(w, r)
		if !ok {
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
	})
}

// decodeAssistantTurn reads the body strictly or answers 400 malformed-request.
func decodeAssistantTurn(w http.ResponseWriter, r *http.Request) (assistantTurnRequest, bool) {
	var req assistantTurnRequest
	dec := json.NewDecoder(bytes.NewReader(readBody(r)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeProblem(w, pMalformed, "the body must be a JSON object with messages and an optional postalPrefix, and nothing else")
		return req, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeProblem(w, pMalformed, "the body must hold one JSON object and nothing after it")
		return req, false
	}
	return req, true
}
