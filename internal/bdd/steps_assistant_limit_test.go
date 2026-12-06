package bdd

import (
	"encoding/json"
	"io"
	"log/slog"

	"github.com/cucumber/godog"

	httpin "github.com/IQVO/storefront-bff/internal/adapters/inbound/http"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
)

// registerAssistantLimits holds the steps of ADR 0011: the shopper's rating
// of a turn and the per-client rate limit of the assistant routes.
func registerAssistantLimits(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the assistant allows (\d+) requests? per minute per client$`, func(n int) {
		srv := httpin.NewServer(w.gw, slog.New(slog.NewTextHandler(io.Discard, nil)), true, "",
			httpin.WithAssistant(w.asst), httpin.WithAssistantRateLimit(usecases.NewAssistantRateLimiter(n)))
		w.edge = srv.Handler()
	})
	sc.Step(`^the shopper rates the turn "([^"]*)" as "([^"]*)"$`, func(turn, rating string) error {
		return w.rate(map[string]string{"turnId": turn, "rating": rating})
	})
	sc.Step(`^the shopper rates the turn "([^"]*)" as "([^"]*)" because "([^"]*)"$`, func(turn, rating, reason string) error {
		return w.rate(map[string]string{"turnId": turn, "rating": rating, "reason": reason})
	})
	sc.Step(`^the edge answers with an empty body$`, func() error {
		return expect(w.rec.Body.Len() == 0, "body %q", w.rec.Body)
	})
	sc.Step(`^the model was asked (\d+) times?$`, func(n int) error {
		return expect(w.model.asked == n, "the model was asked %d times", w.model.asked)
	})
}

func (w *world) rate(body map[string]string) error {
	b, err := json.Marshal(body)
	w.send("POST", "/api/storefront/assistant/feedback", string(b), "")
	return err
}
