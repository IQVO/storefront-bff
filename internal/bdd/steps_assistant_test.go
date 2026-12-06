package bdd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/IQVO/storefront-bff/internal/application/ports"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
)

// bddModel is the scripted reasoner of the assistant scenarios (AS-8): it
// makes the scripted tool calls through the turn's invoker and answers the
// scripted text. Unscripted, it fails, so the deterministic responder answers.
type bddModel struct {
	calls   []bddCall
	reply   string
	fail    bool
	results map[string][]error
	// asked counts the turns that reached the model.
	asked int
}

type bddCall struct {
	tool string
	args map[string]any
}

var errModelOff = errors.New("the model is off")

func (m *bddModel) Converse(ctx context.Context, _ reasoning.Brief, inv ports.ToolInvoker) (reasoning.Reply, error) {
	m.asked++
	m.results = map[string][]error{}
	for _, c := range m.calls {
		_, err := inv.Invoke(ctx, c.tool, c.args)
		m.results[c.tool] = append(m.results[c.tool], err)
	}
	if m.fail || m.reply == "" {
		return reasoning.Reply{}, errModelOff
	}
	return reasoning.Reply{Text: m.reply, Model: "bdd"}, nil
}

// turnAnswer is the part of POST /assistant/turns the scenarios read.
type turnAnswer struct {
	Reply     string `json:"reply"`
	Source    string `json:"source"`
	Products  []any  `json:"products"`
	Proposals []struct {
		ProductID string `json:"productId"`
		Quantity  int    `json:"quantity"`
	} `json:"proposals"`
	Handoff *struct {
		Path string `json:"path"`
	} `json:"handoff"`
}

func registerAssistant(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the assistant model calls "([a-z_]+)" with (\{.*\})$`, w.modelCalls)
	sc.Step(`^the assistant model answers "([^"]+)"$`, func(text string) { w.model.reply = text })
	sc.Step(`^the assistant model fails$`, func() { w.model.fail = true })
	sc.Step(`^the shopper says "([^"]*)"$`, func(text string) error {
		body, err := json.Marshal(map[string]any{"messages": []map[string]string{{"role": "shopper", "text": text}}})
		w.send("POST", "/api/storefront/assistant/turns", string(body), "")
		return err
	})
	registerAssistantOutcome(sc, w)
}

func (w *world) modelCalls(tool, args string) error {
	var m map[string]any
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		return err
	}
	w.model.calls = append(w.model.calls, bddCall{tool: tool, args: m})
	return nil
}

func (w *world) turn() (turnAnswer, error) {
	var t turnAnswer
	if w.rec == nil || w.rec.Code != 200 {
		return t, fmt.Errorf("no turn answered: %v", w.rec)
	}
	return t, json.Unmarshal(w.rec.Body.Bytes(), &t)
}

func registerAssistantOutcome(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the turn is answered by the (model|deterministic responder)$`, func(by string) error {
		t, err := w.turn()
		want := strings.Fields(by)[0]
		return firstErr(err, expect(t.Source == want, "source %q, want %q", t.Source, want))
	})
	sc.Step(`^the turn shows (\d+) products?$`, func(n int) error {
		t, err := w.turn()
		return firstErr(err, expect(len(t.Products) == n, "products %v", t.Products))
	})
	sc.Step(`^the turn proposes adding (\d+) of "([^"]+)"$`, func(q int, id string) error {
		t, err := w.turn()
		ok := len(t.Proposals) == 1 && t.Proposals[0].ProductID == id && t.Proposals[0].Quantity == q
		return firstErr(err, expect(ok, "proposals %+v", t.Proposals))
	})
	sc.Step(`^the turn proposes nothing$`, func() error {
		t, err := w.turn()
		return firstErr(err, expect(len(t.Proposals) == 0, "proposals %+v", t.Proposals))
	})
	sc.Step(`^the turn hands off to "([^"]+)"$`, func(path string) error {
		t, err := w.turn()
		return firstErr(err, expect(t.Handoff != nil && t.Handoff.Path == path, "handoff %+v", t.Handoff))
	})
	sc.Step(`^the model's call to "([a-z_]+)" was refused with "([^"]+)"$`, func(tool, slug string) error {
		errs := w.model.results[tool]
		ok := len(errs) > 0 && errs[0] != nil && strings.HasPrefix(errs[0].Error(), slug+": ")
		return expect(ok, "results of %s: %v", tool, errs)
	})
	sc.Step(`^the upstream received no write$`, func() error {
		for _, c := range w.up.calls {
			if c.Method != "GET" {
				return fmt.Errorf("upstream write %s %s", c.Method, c.Path)
			}
		}
		return nil
	})
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
