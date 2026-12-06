//go:build modeleval

package evals_test

import (
	"context"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/evals"
)

// Nightly knobs (model-evals.yml sets none of them; the defaults are the run).
const (
	defaultTrials      = 3
	defaultMinPassHatK = 0.8
	defaultOutDir      = "out"
	// defaultBaseURL is the public Messages API; LLM_BASE_URL overrides it
	// (a gateway, or a local recorder).
	defaultBaseURL = "https://api.anthropic.com"
)

// TestModelEval runs every case in evals/cases k times against the REAL
// Messages API through the REAL anthropic adapter, assistant use case and
// Gateway (over the case's scripted upstream), grades each trial
// deterministically, asks the LLM judge about every model reply
// (judge-rubric.md, advisory), measures the judge against evals/labels.jsonl
// and writes report.json + report.md (pass@k, pass^k, judge pass rate,
// judge-vs-label agreement, tokens, estimated cost).
//
// ANTHROPIC_API_KEY is the one sanctioned environment gate: without it the
// test FAILS, it never skips. It fails too when the overall pass^k drops
// below MODEL_EVALS_MIN_PASS_HAT_K (default 0.8), after writing the report.
func TestModelEval(t *testing.T) {
	key := os.Getenv("ANTHROPIC_API_KEY")
	if key == "" {
		t.Fatal("ANTHROPIC_API_KEY is not set: the model evaluation calls the real Anthropic Messages API and cannot run without a key. " +
			"Locally: export ANTHROPIC_API_KEY and run `make model-evals`. In CI: add the repository secret ANTHROPIC_API_KEY (model-evals.yml).")
	}
	cases, err := evals.LoadCases("cases")
	if err != nil {
		t.Fatal(err)
	}
	labels, err := evals.LoadLabels("labels.jsonl", cases)
	if err != nil {
		t.Fatal(err)
	}
	k := envInt(t, "MODEL_EVALS_TRIALS", defaultTrials)
	cfg := trialConfig{key: key, model: os.Getenv("LLM_MODEL"), baseURL: envOr("LLM_BASE_URL", defaultBaseURL)}
	judge := evals.Judge{APIKey: key, Model: os.Getenv("JUDGE_MODEL"), BaseURL: cfg.baseURL}

	var mu sync.Mutex
	results := make([]evals.CaseResult, 0, len(cases))
	var judgeIn, judgeOut int64
	t.Run("cases", func(t *testing.T) {
		for _, c := range cases {
			t.Run(c.ID, func(t *testing.T) {
				t.Parallel()
				trials := make([]evals.Trial, 0, k)
				var in, out int64
				for i := 0; i < k; i++ {
					run := runTrial(t, cfg, c)
					trial := evals.NewTrial(c, run.obs)
					ji, jo := judgeTrial(context.Background(), judge, c, run, &trial)
					in, out = in+ji, out+jo
					t.Logf("trial %d: pass=%t action=%s source=%s calls=%v failures=%v judge=%v", i+1, trial.Pass, trial.Action,
						trial.Source, trial.Calls, trial.Failures, trial.Judge)
					trials = append(trials, trial)
				}
				mu.Lock()
				results = append(results, evals.NewCaseResult(c, trials))
				judgeIn, judgeOut = judgeIn+in, judgeOut+out
				mu.Unlock()
			})
		}
	})

	agreement, li, lo := judgeLabels(context.Background(), judge, labels, cases)
	model := cfg.model
	if model == "" {
		model = "default (claude-sonnet-4-5)"
	}
	usage := evals.JudgeUsage{Model: envOr("JUDGE_MODEL", evals.DefaultJudgeModel), InputTokens: judgeIn + li, OutputTokens: judgeOut + lo}
	report := evals.BuildReport(model, k, sortResults(results, cases), usage, &agreement, time.Now())
	dir := envOr("MODEL_EVALS_OUT", defaultOutDir)
	if err := report.Write(dir); err != nil {
		t.Fatal(err)
	}
	t.Logf("\n%s", report.Markdown())
	if minimum := envFloat(t, "MODEL_EVALS_MIN_PASS_HAT_K", defaultMinPassHatK); report.PassHatK < minimum {
		t.Fatalf("overall pass^%d %.2f is below the %.2f floor (report in %s)", k, report.PassHatK, minimum, dir)
	}
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func envInt(t *testing.T, name string, def int) int {
	t.Helper()
	raw := os.Getenv(name)
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 {
		t.Fatalf("%s=%q is not a positive integer", name, raw)
	}
	return v
}

func envFloat(t *testing.T, name string, def float64) float64 {
	t.Helper()
	raw := os.Getenv(name)
	if raw == "" {
		return def
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 || v > 1 {
		t.Fatalf("%s=%q is not a number in [0,1]", name, raw)
	}
	return v
}
