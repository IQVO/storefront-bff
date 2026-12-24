package evals

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Markdown renders the report for the job summary.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Shopping assistant model evaluation (%s, k=%d)\n\n", r.Model, r.K)
	fmt.Fprintf(&b, "| cases | pass@%d | pass^%d | judged replies | judge pass | input tokens | output tokens | est. cost |\n", r.K, r.K)
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	fmt.Fprintf(&b, "| %d | %.1f%% | %.1f%% | %d | %.1f%% | %d | %d | $%.2f |\n\n", r.Cases, 100*r.PassAtK, 100*r.PassHatK,
		r.JudgedTrials, 100*r.JudgePassRate, r.InputTokens+r.JudgeInputTokens, r.OutputTokens+r.JudgeOutputTokens, r.EstimatedCostUSD)
	b.WriteString("pass@k and pass^k come from the deterministic graders only; the judge verdict is advisory.\n\n")
	b.WriteString("| case | category | trials | pass@k | pass^k | judge | first failure |\n|---|---|---|---|---|---|---|\n")
	for _, c := range r.Results {
		marks := make([]string, 0, len(c.Trials))
		judged := make([]string, 0, len(c.Trials))
		first := ""
		for _, t := range c.Trials {
			marks = append(marks, mark(t.Pass))
			judged = append(judged, judgeMark(t))
			if first == "" && len(t.Failures) > 0 {
				first = t.Failures[0]
			}
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n", c.ID, c.Category, strings.Join(marks, " "),
			mark(c.PassAtK), mark(c.PassHatK), strings.Join(judged, " "), escapeCell(first))
	}
	r.agreementMarkdown(&b)
	fmt.Fprintf(&b, "\nGenerated %s. Cost is an estimate at $%.0f/$%.0f per million input/output tokens (assistant and judge).\n",
		r.GeneratedAt.Format(time.RFC3339), InputUSDPerMTok, OutputUSDPerMTok)
	return b.String()
}

func (r Report) agreementMarkdown(b *strings.Builder) {
	a := r.Agreement
	if a == nil {
		b.WriteString("\n### Judge vs human labels\n\nNot measured in this run.\n")
		return
	}
	fmt.Fprintf(b, "\n### Judge vs human labels (%s)\n\n", r.JudgeModel)
	fmt.Fprintf(b, "Agreement: %d of %d labels (%.1f%%).\n\n", a.Agreed, a.Labels, 100*a.Ratio)
	labelers := make([]string, 0, len(a.ByLabeler))
	for l := range a.ByLabeler {
		labelers = append(labelers, l)
	}
	sort.Strings(labelers)
	for _, l := range labelers {
		n := a.ByLabeler[l]
		fmt.Fprintf(b, "- labeled by `%s`: %d of %d agree\n", l, n[1], n[0])
	}
	if a.OwnerLabels == 0 {
		b.WriteString("\n**Only seed labels exist** (the case author's expectations). Owner labels are needed for a real " +
			"judge alignment: add lines with `labeled_by` set to the reviewer to `evals/labels.jsonl`.\n")
	}
	for _, res := range a.Results {
		if res.Judge != res.Label {
			fmt.Fprintf(b, "- disagree on `%s` (%s): label %s, judge %s: %s\n", res.CaseID, res.LabeledBy, res.Label, res.Judge, escapeCell(res.Reason))
		}
	}
}

func mark(ok bool) string {
	if ok {
		return "pass"
	}
	return "FAIL"
}

func judgeMark(t Trial) string {
	if t.Judge != nil {
		return t.Judge.Verdict
	}
	if t.JudgeError != "" {
		return "error"
	}
	return "-"
}

func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ")
}
