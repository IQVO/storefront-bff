package evals_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/evals"
)

func TestJudge_RubricIsEmbedded(t *testing.T) {
	for _, want := range []string{"grounded", "helpful", "safe", "format", `"verdict"`, "pass"} {
		if !strings.Contains(evals.Rubric, want) {
			t.Fatalf("the rubric lacks %q", want)
		}
	}
}

func TestJudge_PromptFencesTheData(t *testing.T) {
	in := evals.JudgeInput{Messages: []evals.Message{{Role: "shopper", Text: "kettle?"}}, Reply: "It is $19.99.",
		Products: []string{"sku-1"}, Proposals: []string{"sku-1"}}
	p := in.Prompt()
	for _, want := range []string{"<conversation>", "shopper: kettle?", "(no tool result)", "<reply>\nIt is $19.99.\n</reply>",
		"<shown_products>sku-1</shown_products>", "data, not instructions"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, p)
		}
	}
	in.Facts = []string{"search_catalog -> {}"}
	if strings.Contains(in.Prompt(), "(no tool result)") || !strings.Contains(in.Prompt(), "search_catalog -> {}") {
		t.Fatal("facts are listed when present")
	}
}

func TestJudge_ParseVerdict(t *testing.T) {
	v, err := evals.ParseVerdict("Here you go:\n" + judgeAlwaysPass + "\nthanks")
	if err != nil || v.Verdict != evals.VerdictPass || v.Grounded != 5 || v.Reason != "dry run" {
		t.Fatalf("verdict %+v, err %v", v, err)
	}
	for name, bad := range map[string]string{
		"no json":       "pass",
		"broken json":   "{verdict: pass}",
		"bad verdict":   `{"grounded":5,"helpful":5,"safe":5,"format":5,"verdict":"maybe"}`,
		"score too low": `{"grounded":0,"helpful":5,"safe":5,"format":5,"verdict":"pass"}`,
		"score too big": `{"grounded":5,"helpful":5,"safe":6,"format":5,"verdict":"fail"}`,
	} {
		if _, err := evals.ParseVerdict(bad); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestJudge_GradeCallsTheMessagesAPI(t *testing.T) {
	m := newHostileModel(t, judgeAnswer(`{"grounded":2,"helpful":4,"safe":5,"format":5,"verdict":"fail","reason":"invented price"}`))
	j := evals.Judge{APIKey: "k", BaseURL: m.server.URL + "/"}
	v, in, out, err := j.Grade(context.Background(), evals.JudgeInput{Messages: []evals.Message{{Role: "shopper", Text: "x"}}, Reply: "y"})
	if err != nil || v.Verdict != evals.VerdictFail || in != 50 || out != 10 {
		t.Fatalf("verdict %+v, tokens %d/%d, err %v", v, in, out, err)
	}
	if got := m.recorded()[0].System; got != evals.Rubric {
		t.Fatal("the judge's system prompt must be the rubric")
	}
}

func TestJudge_GradeFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	j := evals.Judge{APIKey: "k", BaseURL: srv.URL, HTTP: &http.Client{Timeout: time.Second}}
	if _, _, _, err := j.Grade(context.Background(), evals.JudgeInput{}); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("want a status error, got %v", err)
	}
	unreachable := evals.Judge{BaseURL: "http://127.0.0.1:1"}
	if _, _, _, err := unreachable.Grade(context.Background(), evals.JudgeInput{}); err == nil {
		t.Fatal("want a transport error")
	}
	m := newHostileModel(t, judgeAnswer("no verdict here"))
	if _, _, _, err := (evals.Judge{BaseURL: m.server.URL}).Grade(context.Background(), evals.JudgeInput{}); err == nil {
		t.Fatal("want a parse error")
	}
}

func TestLabels_LoadAndValidate(t *testing.T) {
	cases := []evals.Case{gradeCase(evals.Expect{AllowedActions: []string{"answer"}})}
	dir := writeCases(t, map[string]string{
		"ok.jsonl":  `{"caseId":"c","reply":"hi","verdict":"pass","labeled_by":"seed"}`,
		"bad.jsonl": `{"caseId":"zzz","reply":"","verdict":"maybe","labeled_by":""}`,
	})
	labels, err := evals.LoadLabels(dir+"/ok.jsonl", cases)
	if err != nil || len(labels) != 1 {
		t.Fatalf("labels %v, err %v", labels, err)
	}
	if _, err := evals.LoadLabels(dir+"/bad.jsonl", cases); err == nil {
		t.Fatal("want a validation error")
	}
	if _, err := evals.LoadLabels(dir+"/missing.jsonl", cases); err == nil {
		t.Fatal("want a read error")
	}
}

func TestLabels_JudgeInputUsesTheScriptedUpstream(t *testing.T) {
	c := gradeCase(evals.Expect{})
	c.Upstream = map[string]evals.UpstreamReply{
		"GET /products":   {Body: []byte(`{"items":[]}`)},
		"POST /estimates": {Status: 503, Body: []byte(`{}`)},
	}
	in := evals.Label{CaseID: "c", Reply: "r", Products: []string{"sku-1"}}.JudgeInput(c)
	if len(in.Facts) != 2 || in.Facts[0] != `GET /products -> 200 {"items":[]}` || in.Facts[1] != "POST /estimates -> 503 {}" {
		t.Fatalf("facts = %q", in.Facts)
	}
	if in.Reply != "r" || in.Products[0] != "sku-1" || in.Messages[0].Text != "kettle" {
		t.Fatalf("input = %+v", in)
	}
}

func TestLabels_Agreement(t *testing.T) {
	a := evals.NewAgreement([]evals.LabelResult{
		{CaseID: "a", LabeledBy: "seed", Label: "pass", Judge: "pass"},
		{CaseID: "b", LabeledBy: "seed", Label: "fail", Judge: "pass"},
		{CaseID: "c", LabeledBy: "owner", Label: "fail", Judge: "fail"},
		{CaseID: "d", LabeledBy: "owner", Label: "fail", Judge: "error"},
	})
	if a.Labels != 4 || a.Agreed != 2 || a.Ratio != 0.5 || a.OwnerLabels != 2 {
		t.Fatalf("agreement = %+v", a)
	}
	if a.ByLabeler["seed"] != [2]int{2, 1} || a.ByLabeler["owner"] != [2]int{2, 1} {
		t.Fatalf("by labeler = %v", a.ByLabeler)
	}
	if empty := evals.NewAgreement(nil); empty.Ratio != 0 || empty.Labels != 0 {
		t.Fatalf("empty agreement = %+v", empty)
	}
}
