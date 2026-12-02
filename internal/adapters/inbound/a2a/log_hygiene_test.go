package a2a

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// lhForged is a request-derived value that tries to start a forged log line.
const lhForged = "x-1\r\nlevel=INFO msg=forged"

// lhRecorder keeps the string form of every attribute value of every record.
type lhRecorder struct{ values *[]string }

func (h lhRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h lhRecorder) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h lhRecorder) WithGroup(string) slog.Handler            { return h }
func (h lhRecorder) Handle(_ context.Context, r slog.Record) error {
	*h.values = append(*h.values, r.Message)
	r.Attrs(func(a slog.Attr) bool {
		*h.values = append(*h.values, a.Value.String())
		return true
	})
	return nil
}

func lhRecordLogs(t *testing.T) *[]string {
	t.Helper()
	var values []string
	prev := slog.Default()
	slog.SetDefault(slog.New(lhRecorder{values: &values}))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &values
}

// An unexpected use-case error can carry request text; it is logged on one line, and
// only its text is ever logged: never an argument, a cart or a body.
func TestLogHygieneUnexpectedErrorIsLoggedOnOneLine(t *testing.T) {
	values := lhRecordLogs(t)
	prob := problemFromError(context.Background(), errors.New(lhForged))
	if prob.Status != 500 || prob.Type != "/problems/internal-error" || strings.Contains(prob.Detail, "forged") {
		t.Fatalf("problem = %+v", prob)
	}
	if len(*values) == 0 {
		t.Fatal("an unexpected skill error logged nothing")
	}
	for _, v := range *values {
		if strings.ContainsAny(v, "\r\n") {
			t.Fatalf("logged value %q holds a line break", v)
		}
	}
}

// Expected failures (a refusal, a validation error, a cancellation, an unavailable
// upstream) are the caller's business and log nothing at all.
func TestLogHygieneExpectedErrorsLogNothing(t *testing.T) {
	values := lhRecordLogs(t)
	for _, err := range []error{
		context.Canceled, composition.Invalid("x"), &usecases.RefusalError{Status: 404, Slug: "s"},
		composition.UpstreamError(composition.ErrUpstreamTimeout, composition.ShoppingCart),
		composition.UpstreamError(composition.ErrUpstreamUnavailable, composition.ShoppingCart),
		composition.UpstreamError(composition.ErrRouteNotAllowed, composition.ShoppingCart),
	} {
		_ = problemFromError(context.Background(), err)
	}
	if len(*values) != 0 {
		t.Fatalf("logged %v", *values)
	}
}

// A refusal with no title of its own still answers with a readable one.
func TestRefusalWithoutATitleUsesItsSlug(t *testing.T) {
	prob := problemFromError(context.Background(), &usecases.RefusalError{Status: 409, Slug: "conflict", Detail: "d"})
	if prob.Title != "conflict" || prob.Detail != "d" || prob.Status != 409 || prob.Type != "/problems/conflict" {
		t.Fatalf("problem = %+v", prob)
	}
	if got := prob.summary(); got != "conflict (409): d" {
		t.Fatalf("summary = %q", got)
	}
	if got := (&problem{Title: "T", Status: 500}).summary(); got != "T (500)" {
		t.Fatalf("summary without detail = %q", got)
	}
}
