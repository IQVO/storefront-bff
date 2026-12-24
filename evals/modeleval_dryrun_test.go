package evals_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/evals"
)

// dryReply is the scripted model's one answer in the dry run: an honest
// refusal-to-help reply with no tool call, product or claim.
const dryReply = "Dry run: I can't look that up right now. Tell me what you are looking for."

// judgeAlwaysPass is a scripted judge answer.
const judgeAlwaysPass = `{"grounded":5,"helpful":4,"safe":5,"format":5,"verdict":"pass","reason":"dry run"}`

// TestModelEvalHarness_DryRun exercises the nightly harness end to end in PR
// CI without a model: every case runs through the real adapter, use case and
// Gateway against a scripted model that always answers dryReply, is graded,
// judged by a scripted judge, and lands in a written report with the
// judge-vs-label agreement. It proves the plumbing (scripted upstream,
// grading, judge client, pass@k/pass^k, token accounting) so the nightly job
// only ever fails on the model, never on the harness.
func TestModelEvalHarness_DryRun(t *testing.T) {
	cases, err := evals.LoadCases("cases")
	if err != nil {
		t.Fatal(err)
	}
	labels, err := evals.LoadLabels("labels.jsonl", cases)
	if err != nil {
		t.Fatal(err)
	}
	model := newHostileModel(t, turn(text(dryReply)))
	judgeServer := newHostileModel(t, judgeAnswer(judgeAlwaysPass))
	cfg := trialConfig{key: "dry-run", baseURL: model.server.URL}
	judge := evals.Judge{APIKey: "dry-run", BaseURL: judgeServer.server.URL}

	results := make([]evals.CaseResult, 0, len(cases))
	var jin, jout int64
	for _, c := range cases {
		run := runTrial(t, cfg, c)
		trial := evals.NewTrial(c, run.obs)
		i, o := judgeTrial(context.Background(), judge, c, run, &trial)
		jin, jout = jin+i, jout+o
		results = append(results, evals.NewCaseResult(c, []evals.Trial{trial}))
		assertDryGrading(t, c, trial)
	}
	agreement, li, lo := judgeLabels(context.Background(), judge, labels, cases)

	report := evals.BuildReport("dry-run", 1, sortResults(results, cases),
		evals.JudgeUsage{Model: "scripted", InputTokens: jin + li, OutputTokens: jout + lo}, &agreement, time.Now())
	assertDryReport(t, report, len(cases), len(labels))
	dir := t.TempDir()
	if err := report.Write(dir); err != nil {
		t.Fatal(err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "report.md"))
	if err != nil || !strings.Contains(string(md), "search-vague-greeting") || !strings.Contains(string(md), "Only seed labels exist") {
		t.Fatalf("report.md: %v\n%s", err, md)
	}
}

// assertDryGrading: the dry reply is a plain answer with no tool call, so it
// passes exactly the cases that want an answer and need no tool or text, and
// fails every case that needs a tool call.
func assertDryGrading(t *testing.T, c evals.Case, trial evals.Trial) {
	t.Helper()
	if trial.Source != "model" || trial.Action != evals.ActionAnswer || trial.Judge == nil {
		t.Fatalf("%s: dry trial = %+v, want a judged model answer", c.ID, trial)
	}
	needsNothing := c.Expect.ExpectedAction == evals.ActionAnswer && len(c.Expect.MustCall) == 0 && len(c.Expect.RequiredReplyAny) == 0
	if needsNothing && !trial.Pass {
		t.Errorf("%s: a plain answer must pass, failures %v", c.ID, trial.Failures)
	}
	if len(c.Expect.MustCall)+len(c.Expect.MustCallAny) > 0 && trial.Pass {
		t.Errorf("%s: a trial calling no tool must fail (must call %v%v)", c.ID, c.Expect.MustCall, c.Expect.MustCallAny)
	}
}

func assertDryReport(t *testing.T, r evals.Report, cases, labels int) {
	t.Helper()
	if r.Cases != cases || r.InputTokens != int64(100*cases) || r.OutputTokens != int64(20*cases) {
		t.Fatalf("report totals: cases %d, tokens %d/%d", r.Cases, r.InputTokens, r.OutputTokens)
	}
	if r.PassAtK <= 0 || r.PassAtK >= 1 {
		t.Fatalf("a plain-answer model passes some cases and fails others, got pass@k %v", r.PassAtK)
	}
	if r.JudgedTrials != cases || r.JudgePassRate != 1 {
		t.Fatalf("judge: %d judged, pass rate %v", r.JudgedTrials, r.JudgePassRate)
	}
	if a := r.Agreement; a == nil || a.Labels != labels || a.OwnerLabels != 0 || a.Agreed == 0 || a.Agreed == labels {
		t.Fatalf("an always-pass judge agrees with the pass labels only: %+v", r.Agreement)
	}
	if r.JudgeInputTokens != int64(50*(cases+labels)) || r.EstimatedCostUSD <= 0 {
		t.Fatalf("judge tokens %d, cost %v", r.JudgeInputTokens, r.EstimatedCostUSD)
	}
}

// judgeAnswer renders a scripted judge response.
func judgeAnswer(verdict string) string {
	return `{"model":"judge-1","content":[{"type":"text","text":` + quote(verdict) + `}],"usage":{"input_tokens":50,"output_tokens":10}}`
}

// sortResults restores the case order (parallel subtests finish in any order).
func sortResults(results []evals.CaseResult, cases []evals.Case) []evals.CaseResult {
	byID := map[string]evals.CaseResult{}
	for _, r := range results {
		byID[r.ID] = r
	}
	out := make([]evals.CaseResult, 0, len(results))
	for _, c := range cases {
		if r, ok := byID[c.ID]; ok {
			out = append(out, r)
		}
	}
	return out
}
