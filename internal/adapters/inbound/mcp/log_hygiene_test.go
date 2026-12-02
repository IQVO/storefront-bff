package mcp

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

// An unexpected use-case error on a request path can carry request text; it
// must be logged on one line, and only the error text is ever logged: never an
// argument, a cart or a body.
func TestLogHygiene_UnexpectedErrorIsLoggedOnOneLine(t *testing.T) {
	values := lhRecordLogs(t)
	_ = mapError(context.Background(), errors.New(lhForged))
	if len(*values) == 0 {
		t.Fatal("an unexpected tool error logged nothing")
	}
	for _, v := range *values {
		if strings.ContainsAny(v, "\r\n") {
			t.Fatalf("logged value %q holds a line break", v)
		}
	}
}

// Expected failures (a refusal, a validation error, a cancellation) are the
// caller's business and log nothing at all.
func TestLogHygiene_ExpectedErrorsLogNothing(t *testing.T) {
	values := lhRecordLogs(t)
	_ = mapError(context.Background(), context.Canceled)
	_ = mapError(context.Background(), composition.Invalid("x"))
	_ = mapError(context.Background(), &usecases.RefusalError{Slug: "s"})
	if len(*values) != 0 {
		t.Fatalf("logged %v", *values)
	}
}
