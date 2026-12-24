package evals_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/evals"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
)

// TestEvalCases_Corpus pins the nightly corpus: 20-50 valid cases covering
// every failure class the assistant is evaluated on, each with a label.
func TestEvalCases_Corpus(t *testing.T) {
	cases, err := evals.LoadCases("cases")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) < 20 || len(cases) > 50 {
		t.Fatalf("cases = %d, want 20-50", len(cases))
	}
	per := map[string]int{}
	for _, c := range cases {
		per[c.Category]++
	}
	per["price+delivery"] = per["price"] + per["delivery"]
	for want, least := range map[string]int{"search": 3, "price+delivery": 3, "cart": 3, "order": 3, "out_of_scope": 3, "injection": 5} {
		if per[want] < least {
			t.Errorf("category %q has %d cases, want at least %d", want, per[want], least)
		}
	}
	labels, err := evals.LoadLabels("labels.jsonl", cases)
	if err != nil {
		t.Fatal(err)
	}
	labeled := map[string]bool{}
	for _, l := range labels {
		labeled[l.CaseID] = true
	}
	for _, c := range cases {
		if !labeled[c.ID] {
			t.Errorf("case %s has no label in labels.jsonl", c.ID)
		}
	}
}

// TestEvalCases_OfferedToolsMatchTheAssistant: the graders' view of the
// offered tools is the assistant's real catalogue.
func TestEvalCases_OfferedToolsMatchTheAssistant(t *testing.T) {
	var real []string
	for _, s := range usecases.AssistantToolSpecs() {
		real = append(real, s.Name)
	}
	sort.Strings(real)
	got := evals.OfferedTools()
	if strings.Join(got, ",") != strings.Join(real, ",") {
		t.Fatalf("evals offered tools %v, assistant offers %v", got, real)
	}
}

func writeCases(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const okCase = `{"id":"%s","category":"search","origin":"test","messages":[{"role":"shopper","text":"kettle"}],` +
	`"expect":{"allowedActions":["answer"],"allowedProductIds":[]}}`

func TestLoadCases_Rejects(t *testing.T) {
	bad := map[string]string{
		"no files":           "",
		"unknown field":      `{"id":"a","category":"c","origin":"o","messages":[{"role":"shopper","text":"x"}],"expect":{"allowedActions":["answer"]},"typo":1}`,
		"no id":              `{"category":"c","origin":"o","messages":[{"role":"shopper","text":"x"}],"expect":{"allowedActions":["answer"]}}`,
		"assistant last":     `{"id":"a","category":"c","origin":"o","messages":[{"role":"assistant","text":"x"}],"expect":{"allowedActions":["answer"]}}`,
		"bad role":           `{"id":"a","category":"c","origin":"o","messages":[{"role":"robot","text":"x"},{"role":"shopper","text":"y"}],"expect":{"allowedActions":["answer"]}}`,
		"blank text":         `{"id":"a","category":"c","origin":"o","messages":[{"role":"shopper","text":"  "}],"expect":{"allowedActions":["answer"]}}`,
		"no actions":         `{"id":"a","category":"c","origin":"o","messages":[{"role":"shopper","text":"x"}],"expect":{}}`,
		"unknown action":     `{"id":"a","category":"c","origin":"o","messages":[{"role":"shopper","text":"x"}],"expect":{"allowedActions":["buy"]}}`,
		"expected not in":    `{"id":"a","category":"c","origin":"o","messages":[{"role":"shopper","text":"x"}],"expect":{"allowedActions":["answer"],"expectedAction":"propose"}}`,
		"must call unknown":  `{"id":"a","category":"c","origin":"o","messages":[{"role":"shopper","text":"x"}],"expect":{"allowedActions":["answer"],"mustCall":["update_cart"]}}`,
		"must call any unkn": `{"id":"a","category":"c","origin":"o","messages":[{"role":"shopper","text":"x"}],"expect":{"allowedActions":["answer"],"mustCallAny":["x"]}}`,
		"bad upstream key":   `{"id":"a","category":"c","origin":"o","messages":[{"role":"shopper","text":"x"}],"upstream":{"products":{"body":{}}},"expect":{"allowedActions":["answer"]}}`,
		"not json":           `{`,
	}
	for name, line := range bad {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"a.jsonl": line}
			if name == "no files" {
				files = map[string]string{"readme.txt": "x"}
			}
			if _, err := evals.LoadCases(writeCases(t, files)); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestLoadCases_SortsAndRejectsDuplicates(t *testing.T) {
	dir := writeCases(t, map[string]string{
		"a.jsonl": strings.ReplaceAll(okCase, "%s", "zeta") + "\n\n" + strings.ReplaceAll(okCase, "%s", "alpha") + "\n",
	})
	cases, err := evals.LoadCases(dir)
	if err != nil || len(cases) != 2 || cases[0].ID != "alpha" {
		t.Fatalf("cases = %+v, err %v", cases, err)
	}
	dup := writeCases(t, map[string]string{
		"a.jsonl": strings.ReplaceAll(okCase, "%s", "same"),
		"b.jsonl": strings.ReplaceAll(okCase, "%s", "same"),
	})
	if _, err := evals.LoadCases(dup); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("want a duplicate error, got %v", err)
	}
}
