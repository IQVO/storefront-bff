package evals

import (
	"errors"
	"fmt"
	"sort"
)

// Label is a human verdict on one fixed reply to a case: the ground truth the
// judge is aligned against. Seed labels (labeled_by "seed") are the case
// author's expectation; only labels by the owner (or another human reviewer)
// make the judge-vs-label agreement a real alignment measure.
type Label struct {
	CaseID    string   `json:"caseId"`
	Reply     string   `json:"reply"`
	Products  []string `json:"products,omitempty"`
	Proposals []string `json:"proposals,omitempty"`
	Verdict   string   `json:"verdict"`
	LabeledBy string   `json:"labeled_by"`
	Note      string   `json:"note,omitempty"`
}

// SeedLabeler marks a label written by the case author, not a reviewer.
const SeedLabeler = "seed"

// LoadLabels reads labels.jsonl and checks every label names a known case, a
// reply, a pass/fail verdict and who labeled it.
func LoadLabels(path string, cases []Case) ([]Label, error) {
	labels, err := loadJSONL[Label](path)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, c := range cases {
		known[c.ID] = true
	}
	var errs []error
	for i, l := range labels {
		if !known[l.CaseID] || l.Reply == "" || l.LabeledBy == "" || (l.Verdict != VerdictPass && l.Verdict != VerdictFail) {
			errs = append(errs, fmt.Errorf("label %d (%s): needs a known caseId, a reply, verdict pass|fail and labeled_by", i+1, l.CaseID))
		}
	}
	return labels, errors.Join(errs...)
}

// JudgeInput is the label's reply as the judge grades it, with the case's
// scripted upstream answers as the facts.
func (l Label) JudgeInput(c Case) JudgeInput {
	return JudgeInput{Messages: c.Messages, Facts: c.UpstreamFacts(), Reply: l.Reply, Products: l.Products, Proposals: l.Proposals}
}

// UpstreamFacts renders the case's scripted upstream answers, sorted by key.
func (c Case) UpstreamFacts() []string {
	keys := make([]string, 0, len(c.Upstream))
	for k := range c.Upstream {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		r := c.Upstream[k]
		status := r.Status
		if status == 0 {
			status = 200
		}
		out = append(out, fmt.Sprintf("%s -> %d %s", k, status, r.Body))
	}
	return out
}

// LabelResult is the judge's verdict on one labeled reply.
type LabelResult struct {
	CaseID    string `json:"caseId"`
	LabeledBy string `json:"labeledBy"`
	Label     string `json:"label"`
	Judge     string `json:"judge"`
	Reason    string `json:"reason,omitempty"`
}

// Agreement is how often the judge agrees with the labels, overall and per
// labeler.
type Agreement struct {
	Labels int     `json:"labels"`
	Agreed int     `json:"agreed"`
	Ratio  float64 `json:"ratio"`
	// ByLabeler is [labels, agreed] per labeled_by value.
	ByLabeler map[string][2]int `json:"byLabeler"`
	// OwnerLabels counts the labels not written by the seed.
	OwnerLabels int           `json:"ownerLabels"`
	Results     []LabelResult `json:"results"`
}

// NewAgreement folds label results into the agreement ratio. A judge error is
// recorded as the verdict "error", which never agrees.
func NewAgreement(results []LabelResult) Agreement {
	a := Agreement{Labels: len(results), ByLabeler: map[string][2]int{}, Results: results}
	for _, r := range results {
		n := a.ByLabeler[r.LabeledBy]
		n[0]++
		if r.Judge == r.Label {
			a.Agreed++
			n[1]++
		}
		a.ByLabeler[r.LabeledBy] = n
		if r.LabeledBy != SeedLabeler {
			a.OwnerLabels++
		}
	}
	if a.Labels > 0 {
		a.Ratio = float64(a.Agreed) / float64(a.Labels)
	}
	return a
}
