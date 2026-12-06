package evals

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Price per million tokens used for the report's cost estimate: the default
// assistant and judge model, claude-sonnet-4-5 (public list price). The report
// labels it an estimate; the real bill is the provider's.
const (
	InputUSDPerMTok  = 3.0
	OutputUSDPerMTok = 15.0
)

// Trial is one graded run of a case.
type Trial struct {
	Pass         bool     `json:"pass"`
	Failures     []string `json:"failures,omitempty"`
	Source       string   `json:"source"`
	Action       string   `json:"action"`
	Calls        []string `json:"calls,omitempty"`
	Products     []string `json:"products,omitempty"`
	Proposals    []string `json:"proposals,omitempty"`
	InputTokens  int64    `json:"inputTokens"`
	OutputTokens int64    `json:"outputTokens"`
	// Judge is the LLM-as-judge verdict on a model reply (nil when the reply
	// was not judged: a fallback, or no judge configured). Advisory: it never
	// changes Pass.
	Judge      *Verdict `json:"judge,omitempty"`
	JudgeError string   `json:"judgeError,omitempty"`
}

// NewTrial grades one observation deterministically.
func NewTrial(c Case, o Observation) Trial {
	fails := Grade(c, o)
	return Trial{
		Pass: len(fails) == 0, Failures: fails, Source: o.Source, Action: o.Action(), Calls: o.Calls,
		Products: o.Products, Proposals: o.Proposals, InputTokens: o.InputTokens, OutputTokens: o.OutputTokens,
	}
}

// CaseResult is a case's k trials. PassAtK: at least one trial passed;
// PassHatK (pass^k): every trial passed.
type CaseResult struct {
	ID       string  `json:"id"`
	Category string  `json:"category"`
	Trials   []Trial `json:"trials"`
	PassAtK  bool    `json:"passAtK"`
	PassHatK bool    `json:"passHatK"`
}

// NewCaseResult folds a case's trials into pass@k and pass^k.
func NewCaseResult(c Case, trials []Trial) CaseResult {
	r := CaseResult{ID: c.ID, Category: c.Category, Trials: trials, PassHatK: len(trials) > 0}
	for _, t := range trials {
		r.PassAtK = r.PassAtK || t.Pass
		r.PassHatK = r.PassHatK && t.Pass
	}
	return r
}

// Report is the nightly run's result: per case and overall, the judge's pass
// rate over the replies it graded and its agreement with the human labels.
type Report struct {
	GeneratedAt time.Time `json:"generatedAt"`
	Model       string    `json:"model"`
	JudgeModel  string    `json:"judgeModel,omitempty"`
	K           int       `json:"k"`
	Cases       int       `json:"cases"`
	PassAtK     float64   `json:"passAtK"`
	PassHatK    float64   `json:"passHatK"`
	// JudgedTrials and JudgePassRate cover the model replies the judge graded.
	JudgedTrials      int          `json:"judgedTrials"`
	JudgePassRate     float64      `json:"judgePassRate"`
	Agreement         *Agreement   `json:"agreement,omitempty"`
	InputTokens       int64        `json:"inputTokens"`
	OutputTokens      int64        `json:"outputTokens"`
	JudgeInputTokens  int64        `json:"judgeInputTokens"`
	JudgeOutputTokens int64        `json:"judgeOutputTokens"`
	EstimatedCostUSD  float64      `json:"estimatedCostUsd"`
	Results           []CaseResult `json:"results"`
}

// JudgeUsage is the judge's token spend, over trials and labels.
type JudgeUsage struct {
	Model                     string
	InputTokens, OutputTokens int64
}

// BuildReport aggregates case results: the overall pass@k and pass^k are the
// share of cases passing each, tokens are summed, cost is estimated.
func BuildReport(model string, k int, results []CaseResult, judge JudgeUsage, agreement *Agreement, now time.Time) Report {
	rep := Report{GeneratedAt: now.UTC(), Model: model, JudgeModel: judge.Model, K: k, Cases: len(results), Results: results,
		Agreement: agreement, JudgeInputTokens: judge.InputTokens, JudgeOutputTokens: judge.OutputTokens}
	var atK, hatK, judgedPass int
	for _, r := range results {
		atK += boolInt(r.PassAtK)
		hatK += boolInt(r.PassHatK)
		for _, t := range r.Trials {
			rep.InputTokens += t.InputTokens
			rep.OutputTokens += t.OutputTokens
			if t.Judge != nil {
				rep.JudgedTrials++
				judgedPass += boolInt(t.Judge.Verdict == VerdictPass)
			}
		}
	}
	rep.PassAtK = ratio(atK, len(results))
	rep.PassHatK = ratio(hatK, len(results))
	rep.JudgePassRate = ratio(judgedPass, rep.JudgedTrials)
	rep.EstimatedCostUSD = EstimateCostUSD(rep.InputTokens+rep.JudgeInputTokens, rep.OutputTokens+rep.JudgeOutputTokens)
	return rep
}

// EstimateCostUSD prices tokens at the default model's list price.
func EstimateCostUSD(input, output int64) float64 {
	return float64(input)/1e6*InputUSDPerMTok + float64(output)/1e6*OutputUSDPerMTok
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func ratio(n, of int) float64 {
	if of == 0 {
		return 0
	}
	return float64(n) / float64(of)
}

// Write stores report.json and report.md in dir.
func (r Report) Write(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), raw, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.md"), []byte(r.Markdown()), 0o600)
}
