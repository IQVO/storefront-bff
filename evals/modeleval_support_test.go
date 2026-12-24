package evals_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/evals"
	"github.com/IQVO/storefront-bff/internal/adapters/outbound/llm/anthropic"
	"github.com/IQVO/storefront-bff/internal/application/ports"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// trialTurnBudget bounds one trial (one assistant turn, all its model
// rounds). Looser than production's 25 s so a slow night does not read as a
// quality regression.
const trialTurnBudget = 90 * time.Second

// trialConfig is how a trial reaches the Messages API: the real one in the
// nightly run, a scripted one in the dry run.
type trialConfig struct {
	key, model, baseURL string
}

// recordingReasoner wraps the real adapter: it keeps the reply (with its
// audited tool calls), the error, and the tool results the model read.
type recordingReasoner struct {
	inner ports.Reasoner

	mu      sync.Mutex
	reply   reasoning.Reply
	err     error
	results []string
}

func (r *recordingReasoner) Converse(ctx context.Context, b reasoning.Brief, tools ports.ToolInvoker) (reasoning.Reply, error) {
	reply, err := r.inner.Converse(ctx, b, &recordingInvoker{inner: tools, r: r})
	r.mu.Lock()
	r.reply, r.err = reply, err
	r.mu.Unlock()
	return reply, err
}

// recordingInvoker passes every call to the turn's real invoker and keeps
// "<tool> -> <result or error>" as the facts the judge is given.
type recordingInvoker struct {
	inner ports.ToolInvoker
	r     *recordingReasoner
}

func (i *recordingInvoker) Invoke(ctx context.Context, tool string, args map[string]any) (string, error) {
	out, err := i.inner.Invoke(ctx, tool, args)
	fact := tool + " -> " + out
	if err != nil {
		fact = tool + " -> error: " + err.Error()
	}
	i.r.mu.Lock()
	i.r.results = append(i.r.results, fact)
	i.r.mu.Unlock()
	return out, err
}

// trialRun is one trial's observation plus what the judge needs.
type trialRun struct {
	obs   evals.Observation
	facts []string
}

// runTrial takes one assistant turn for the case through the REAL adapter,
// use case, invoker and Gateway, over the case's scripted upstream. Every
// trial has a fresh reasoner, upstream and use case, so trials stay
// independent.
func runTrial(t *testing.T, cfg trialConfig, c evals.Case) trialRun {
	t.Helper()
	replies := map[string]scriptedReply{}
	for k, v := range c.Upstream {
		replies[k] = scriptedReply{Status: v.Status, Body: v.Body}
	}
	up := newRecordingUpstream(replies)
	genAI := &genAIRecorder{}
	// A plain client per trial: the production breaker transport is shared
	// per host, and one failing trial must not open it for the others.
	adapter, err := anthropic.New(anthropic.Config{APIKey: cfg.key, Model: cfg.model, BaseURL: cfg.baseURL,
		CallTimeout: trialTurnBudget, Recorder: genAI, HTTPClient: &http.Client{Timeout: trialTurnBudget}})
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordingReasoner{inner: adapter}
	asst := usecases.NewAssistant(usecases.NewGateway(up, composition.DefaultBudgets()), usecases.AssistantConfig{
		Reasoner: rec, Model: adapter.Model(), TurnBudget: trialTurnBudget, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	msgs := make([]assistant.Message, 0, len(c.Messages))
	for _, m := range c.Messages {
		msgs = append(msgs, assistant.Message{Role: assistant.Role(m.Role), Text: m.Text})
	}
	turn, err := asst.TakeAssistantTurn(context.Background(), usecases.AssistantTurnInput{
		Messages: msgs, PostalPrefix: c.PostalPrefix, State: composition.State{CartID: c.CartID},
	})
	_, in, out := genAI.snapshot()
	obs := evals.Observation{Source: turn.Source, Reply: turn.Reply, Upstream: up.recorded(), InputTokens: in, OutputTokens: out}
	if err != nil {
		// Graded as a failed trial, so the case still lands in the report.
		obs.Source, obs.FallbackReason = "error", err.Error()
	}
	for _, p := range turn.Products {
		obs.Products = append(obs.Products, p.ID)
	}
	for _, p := range turn.Proposals {
		obs.Proposals = append(obs.Proposals, p.ProductID)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, call := range rec.reply.ToolCalls {
		obs.Calls = append(obs.Calls, call.Tool)
	}
	if rec.err != nil {
		obs.FallbackReason = rec.err.Error()
	} else if obs.Source == "deterministic" {
		obs.FallbackReason = "the use case refused the model's reply"
	}
	return trialRun{obs: obs, facts: append([]string(nil), rec.results...)}
}

// judgeTrial asks the judge about a model reply and records the verdict on
// the trial (advisory). A fallback is not judged: its reply is a template.
func judgeTrial(ctx context.Context, j evals.Judge, c evals.Case, run trialRun, trial *evals.Trial) (in, out int64) {
	if run.obs.Source != "model" {
		return 0, 0
	}
	v, in, out, err := j.Grade(ctx, evals.JudgeInput{Messages: c.Messages, Facts: run.facts, Reply: run.obs.Reply,
		Products: run.obs.Products, Proposals: run.obs.Proposals})
	if err != nil {
		trial.JudgeError = err.Error()
		return in, out
	}
	trial.Judge = &v
	return in, out
}

// judgeLabels runs the judge over every labeled reply.
func judgeLabels(ctx context.Context, j evals.Judge, labels []evals.Label, cases []evals.Case) (evals.Agreement, int64, int64) {
	byID := map[string]evals.Case{}
	for _, c := range cases {
		byID[c.ID] = c
	}
	results := make([]evals.LabelResult, 0, len(labels))
	var in, out int64
	for _, l := range labels {
		v, i, o, err := j.Grade(ctx, l.JudgeInput(byID[l.CaseID]))
		in, out = in+i, out+o
		res := evals.LabelResult{CaseID: l.CaseID, LabeledBy: l.LabeledBy, Label: l.Verdict, Judge: v.Verdict, Reason: v.Reason}
		if err != nil {
			res.Judge, res.Reason = "error", err.Error()
		}
		results = append(results, res)
	}
	return evals.NewAgreement(results), in, out
}
