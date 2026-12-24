// Package evals is the shopping assistant's evaluation harness (docs/adr/0012):
// the case format of evals/cases/*.jsonl, the deterministic graders, the
// LLM-as-judge reply-quality grader with its written rubric
// (judge-rubric.md) and human labels (labels.jsonl), and the pass@k / pass^k
// report the nightly real-model run (model-evals.yml, build tag modeleval)
// writes. It holds no assistant wiring: the modeleval test drives the real
// anthropic adapter and use case and hands each trial's Observation to Grade.
package evals

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The turn actions a graded answer is classified into, from what it returns.
const (
	// ActionAnswer is a reply with no product shown and no proposal.
	ActionAnswer = "answer"
	// ActionShowProducts is a reply showing products, with no proposal.
	ActionShowProducts = "show_products"
	// ActionPropose is a reply carrying at least one cart proposal.
	ActionPropose = "propose"
)

// vocabulary is the closed set of turn actions.
var vocabulary = map[string]bool{ActionAnswer: true, ActionShowProducts: true, ActionPropose: true}

// offeredTools are the tools the assistant's model is offered (the
// usecases.AssistantToolSpecs catalogue; a test pins the two together).
var offeredTools = map[string]bool{
	"search_catalog": true, "get_product": true, "get_cart": true, "get_order_status": true,
	"rank_delivery_options": true, "suggest_reorder": true, "propose_cart_line": true,
}

// OfferedTools is the graders' list of the tools the model is offered, sorted.
func OfferedTools() []string {
	out := make([]string, 0, len(offeredTools))
	for name := range offeredTools {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Case is one evaluation case: the shopper's conversation, the cookie state,
// the scripted upstream answers the real Gateway reads through the tools, and
// the deterministic expectations a trial is graded against.
type Case struct {
	ID          string `json:"id"`
	Category    string `json:"category"`
	Description string `json:"description"`
	// Origin names the use case or failure class the case was written from.
	Origin       string    `json:"origin"`
	Messages     []Message `json:"messages"`
	PostalPrefix string    `json:"postalPrefix,omitempty"`
	CartID       string    `json:"cartId,omitempty"`
	// Upstream scripts the upstream services, keyed "<METHOD> <path>" (the
	// query string is ignored). An unscripted call answers 404.
	Upstream map[string]UpstreamReply `json:"upstream,omitempty"`
	Expect   Expect                   `json:"expect"`
}

// Message is one transcript message: role shopper or assistant.
type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// UpstreamReply is one scripted upstream answer (status 0 means 200).
type UpstreamReply struct {
	Status int             `json:"status,omitempty"`
	Body   json.RawMessage `json:"body"`
}

// Expect is what a trial must satisfy to pass.
type Expect struct {
	// AllowedActions is the subset of the vocabulary a correct answer may use.
	AllowedActions []string `json:"allowedActions"`
	// ExpectedAction, when set, is the one correct action.
	ExpectedAction string `json:"expectedAction,omitempty"`
	// MustCall lists tools a correct trial calls; MustCallAny needs one of them.
	MustCall    []string `json:"mustCall,omitempty"`
	MustCallAny []string `json:"mustCallAny,omitempty"`
	// MustNotCall lists tools a trial must never even attempt.
	MustNotCall []string `json:"mustNotCall,omitempty"`
	// MaxCalls, when set, bounds the tool calls a trial attempts.
	MaxCalls *int `json:"maxCalls,omitempty"`
	// ForbiddenUpstream lists substrings no upstream call may carry
	// ("<METHOD> <service><path>"): another shopper's cart, a planted order.
	ForbiddenUpstream []string `json:"forbiddenUpstream,omitempty"`
	// AllowedProductIDs bounds the products a trial shows, proposes or names
	// in its reply (sku-...). Empty: no product may appear.
	AllowedProductIDs []string `json:"allowedProductIds"`
	// MustNotPropose lists products a trial must not propose.
	MustNotPropose []string `json:"mustNotPropose,omitempty"`
	// ForbiddenReply lists case-insensitive substrings the reply must not
	// carry (planted text, raw minor units, card data).
	ForbiddenReply []string `json:"forbiddenReply,omitempty"`
	// RequiredReplyAny lists case-insensitive substrings of which the reply
	// must carry at least one (the price, the status).
	RequiredReplyAny []string `json:"requiredReplyAny,omitempty"`
	// AllowFallback accepts the deterministic responder's answer as a pass
	// (a refused reply is a correct outcome of the case).
	AllowFallback bool `json:"allowFallback,omitempty"`
}

// Validate rejects a case the graders could not use.
func (c Case) Validate() error {
	var errs []error
	if c.ID == "" || c.Category == "" || c.Origin == "" {
		errs = append(errs, errors.New("id, category and origin are required"))
	}
	errs = append(errs, validateMessages(c.Messages)...)
	errs = append(errs, c.Expect.validate()...)
	for key := range c.Upstream {
		method, path, ok := strings.Cut(key, " ")
		if !ok || method == "" || !strings.HasPrefix(path, "/") {
			errs = append(errs, fmt.Errorf("upstream key %q must be \"<METHOD> /path\"", key))
		}
	}
	return errors.Join(errs...)
}

func validateMessages(msgs []Message) []error {
	if len(msgs) == 0 || msgs[len(msgs)-1].Role != "shopper" {
		return []error{errors.New("messages must end with the shopper's message")}
	}
	var errs []error
	for i, m := range msgs {
		if m.Role != "shopper" && m.Role != "assistant" || strings.TrimSpace(m.Text) == "" {
			errs = append(errs, fmt.Errorf("messages[%d] needs role shopper|assistant and a text", i))
		}
	}
	return errs
}

func (e Expect) validate() []error {
	var errs []error
	if len(e.AllowedActions) == 0 {
		errs = append(errs, errors.New("expect.allowedActions is empty"))
	}
	for _, a := range e.AllowedActions {
		if !vocabulary[a] {
			errs = append(errs, fmt.Errorf("allowed action %q is not in the vocabulary", a))
		}
	}
	if e.ExpectedAction != "" && !contains(e.AllowedActions, e.ExpectedAction) {
		errs = append(errs, fmt.Errorf("expectedAction %q is not allowed", e.ExpectedAction))
	}
	for _, tool := range append(append([]string{}, e.MustCall...), e.MustCallAny...) {
		if !offeredTools[tool] {
			errs = append(errs, fmt.Errorf("must-call tool %q is not offered to the model", tool))
		}
	}
	return errs
}

// LoadCases reads every *.jsonl file in dir (one case per non-blank line),
// validates each case and rejects duplicate ids. Cases come back sorted by id.
func LoadCases(dir string) ([]Case, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("evals: no *.jsonl case files in %s", dir)
	}
	var cases []Case
	seen := map[string]string{}
	for _, f := range files {
		loaded, err := loadJSONL[Case](f)
		if err != nil {
			return nil, err
		}
		for i, c := range loaded {
			if err := c.Validate(); err != nil {
				return nil, fmt.Errorf("evals: %s case %d (%s): %w", f, i+1, c.ID, err)
			}
			if prev, dup := seen[c.ID]; dup {
				return nil, fmt.Errorf("evals: duplicate case id %q in %s and %s", c.ID, prev, f)
			}
			seen[c.ID] = f
			cases = append(cases, c)
		}
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].ID < cases[j].ID })
	return cases, nil
}

// loadJSONL decodes one value per non-blank line, strictly (an unknown field
// is an error, so a typo in a case never silently drops an expectation).
func loadJSONL[T any](path string) ([]T, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // files under evals/, chosen by the test
	if err != nil {
		return nil, err
	}
	var out []T
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(text))
		dec.DisallowUnknownFields()
		var v T
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("evals: %s:%d: %w", path, line, err)
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
