package http

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
	r.Attrs(func(a slog.Attr) bool {
		*h.values = append(*h.values, a.Value.String())
		return true
	})
	return nil
}

// lhRecordLogs routes the default logger to a recorder for the rest of the test.
func lhRecordLogs(t *testing.T) *[]string {
	t.Helper()
	var values []string
	prev := slog.Default()
	slog.SetDefault(slog.New(lhRecorder{values: &values}))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &values
}

// lhAssertOneLine fails when nothing was logged or an attribute holds CR or LF.
func lhAssertOneLine(t *testing.T, values []string, what string) {
	t.Helper()
	if len(values) == 0 {
		t.Fatalf("%s logged nothing", what)
	}
	for _, v := range values {
		if strings.ContainsAny(v, "\r\n") {
			t.Fatalf("%s: logged attribute %q holds a line break", what, v)
		}
	}
}

// A panic value and the request method can carry request text; the panic log must keep them on one line.
func TestLogHygiene_PanicIsLoggedOnOneLine(t *testing.T) {
	values := lhRecordLogs(t)
	boom := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("resource " + lhForged) })
	r := httptest.NewRequest(http.MethodPost, "/resources", nil)
	r.Method = "POST" + lhForged
	recoverPanic(slog.Default())(boom).ServeHTTP(httptest.NewRecorder(), r)
	lhAssertOneLine(t, *values, "a handler panic")
}

// Feedback (docs/adr/0011) logs ONE line with the turn id, the rating and the
// reason label only; a body that tries to smuggle free text is refused before
// the use case and its text reaches no log line.
func TestLogHygiene_FeedbackLogsOnlyBoundedValues(t *testing.T) {
	values := lhRecordLogs(t)
	g := usecases.NewGateway(&stubUp{}, composition.DefaultBudgets())
	asst := usecases.NewAssistant(g, usecases.AssistantConfig{Logger: slog.Default()})
	h := NewServer(g, slog.New(slog.NewTextHandler(io.Discard, nil)), true, "", WithAssistant(asst)).Handler()
	if rec := post(h, "/assistant/feedback", goodFeedback, nil); rec.Code != 202 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	lhAssertOneLine(t, *values, "assistant feedback")
	if strings.Join(*values, "|") != "turn-0123456789abcdef01234567|down|wrong_product" {
		t.Fatalf("feedback logged %q, want exactly turn_id, rating, reason", *values)
	}
	*values = nil
	free := `{"turnId":"turn-0123456789abcdef01234567","rating":"down","comment":"my-secret-phrase ` + strings.ReplaceAll(lhForged, "\r\n", `\r\n`) + `"}`
	if rec := post(h, "/assistant/feedback", free, nil); rec.Code != 400 {
		t.Fatalf("free text: %d %s", rec.Code, rec.Body)
	}
	for _, v := range *values {
		if strings.Contains(v, "my-secret-phrase") || strings.Contains(v, "forged") {
			t.Fatalf("a log attribute carries the free text: %q", v)
		}
	}
}
