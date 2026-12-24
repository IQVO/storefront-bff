package evals_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/evals"
)

func trialOf(pass bool, in, out int64, judge string) evals.Trial {
	t := evals.Trial{Pass: pass, InputTokens: in, OutputTokens: out}
	if !pass {
		t.Failures = []string{"a | b\nc"}
	}
	if judge != "" {
		t.Judge = &evals.Verdict{Verdict: judge}
	}
	return t
}

func TestReport_PassAtKAndPassHatK(t *testing.T) {
	c := gradeCase(evals.Expect{})
	all := evals.NewCaseResult(c, []evals.Trial{trialOf(true, 1, 1, ""), trialOf(true, 1, 1, "")})
	some := evals.NewCaseResult(c, []evals.Trial{trialOf(false, 1, 1, ""), trialOf(true, 1, 1, "")})
	none := evals.NewCaseResult(c, []evals.Trial{trialOf(false, 1, 1, ""), trialOf(false, 1, 1, "")})
	empty := evals.NewCaseResult(c, nil)
	for name, tc := range map[string]struct {
		r        evals.CaseResult
		atK, hat bool
	}{"all": {all, true, true}, "some": {some, true, false}, "none": {none, false, false}, "empty": {empty, false, false}} {
		if tc.r.PassAtK != tc.atK || tc.r.PassHatK != tc.hat {
			t.Errorf("%s: pass@k %t pass^k %t", name, tc.r.PassAtK, tc.r.PassHatK)
		}
	}
}

func TestReport_BuildAggregates(t *testing.T) {
	c := gradeCase(evals.Expect{})
	results := []evals.CaseResult{
		evals.NewCaseResult(c, []evals.Trial{trialOf(true, 1000, 100, "pass"), trialOf(true, 1000, 100, "fail")}),
		evals.NewCaseResult(c, []evals.Trial{trialOf(false, 1000, 100, ""), trialOf(true, 1000, 100, "pass")}),
	}
	r := evals.BuildReport("m", 2, results, evals.JudgeUsage{Model: "j", InputTokens: 1_000_000, OutputTokens: 0}, nil, time.Unix(0, 0))
	if r.Cases != 2 || r.PassAtK != 1 || r.PassHatK != 0.5 || r.InputTokens != 4000 || r.OutputTokens != 400 {
		t.Fatalf("report = %+v", r)
	}
	if r.JudgedTrials != 3 || r.JudgePassRate < 0.66 || r.JudgePassRate > 0.67 {
		t.Fatalf("judge: %d judged, rate %v", r.JudgedTrials, r.JudgePassRate)
	}
	want := evals.EstimateCostUSD(1_004_000, 400)
	if r.EstimatedCostUSD != want || evals.EstimateCostUSD(1_000_000, 1_000_000) != 18 {
		t.Fatalf("cost %v, want %v", r.EstimatedCostUSD, want)
	}
	if empty := evals.BuildReport("m", 1, nil, evals.JudgeUsage{}, nil, time.Now()); empty.PassAtK != 0 || empty.JudgePassRate != 0 {
		t.Fatalf("empty report = %+v", empty)
	}
}

func TestReport_MarkdownAndWrite(t *testing.T) {
	c := gradeCase(evals.Expect{})
	errTrial := trialOf(false, 1, 1, "")
	errTrial.JudgeError = "boom"
	results := []evals.CaseResult{evals.NewCaseResult(c, []evals.Trial{trialOf(true, 1, 1, "pass"), errTrial, trialOf(true, 1, 1, "")})}
	agreement := evals.NewAgreement([]evals.LabelResult{
		{CaseID: "c", LabeledBy: "seed", Label: "fail", Judge: "pass", Reason: "looked fine"},
	})
	r := evals.BuildReport("m", 3, results, evals.JudgeUsage{Model: "j"}, &agreement, time.Unix(0, 0))
	md := r.Markdown()
	for _, want := range []string{"pass@3", "| c | search | pass FAIL pass | pass | FAIL | pass error - | a \\| b c |",
		"Agreement: 0 of 1 labels", "labeled by `seed`: 0 of 1 agree", "Only seed labels exist", "disagree on `c`"} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown lacks %q:\n%s", want, md)
		}
	}
	if noAgreement := evals.BuildReport("m", 1, nil, evals.JudgeUsage{}, nil, time.Now()).Markdown(); !strings.Contains(noAgreement, "Not measured") {
		t.Fatal("a report without labels says so")
	}
	owner := evals.NewAgreement([]evals.LabelResult{{CaseID: "c", LabeledBy: "owner", Label: "pass", Judge: "pass"}})
	if md := evals.BuildReport("m", 1, nil, evals.JudgeUsage{}, &owner, time.Now()).Markdown(); strings.Contains(md, "Only seed labels") {
		t.Fatal("with owner labels the seed warning goes away")
	}
	dir := filepath.Join(t.TempDir(), "out")
	if err := r.Write(dir); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "report.json"))
	var back evals.Report
	if err != nil || json.Unmarshal(raw, &back) != nil || back.K != 3 || back.Agreement == nil {
		t.Fatalf("report.json: %v %s", err, raw)
	}
	if err := r.Write(filepath.Join(dir, "report.json", "nested")); err == nil {
		t.Fatal("writing under a file must fail")
	}
}
