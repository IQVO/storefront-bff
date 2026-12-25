package architecture

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Observability standard v2: every binary logs through telemetry.WithTraceContext.
// (The BFF has no database, so the reference's pool sensor has nothing to guard.)
var (
	jsonHandler = regexp.MustCompile(`slog\.NewJSONHandler\(`)
	wrapped     = regexp.MustCompile(`telemetry\.WithTraceContext\(slog\.NewJSONHandler\(`)
)

func unwrappedLoggers(src string) int {
	return len(jsonHandler.FindAllString(src, -1)) - len(wrapped.FindAllString(src, -1))
}

func TestLoggersCarryTraceContext(t *testing.T) {
	for _, root := range []string{"../../cmd", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if unwrappedLoggers(string(b)) > 0 {
				t.Errorf("%s: WHAT: slog JSON handler without trace ids. WHY: log lines cannot be joined to traces. FIX: wrap it in telemetry.WithTraceContext(...)", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoggerDetectorFailsOnABadFixture(t *testing.T) {
	if unwrappedLoggers(`slog.New(slog.NewJSONHandler(os.Stdout, nil))`) == 0 {
		t.Error("an unwrapped handler passed")
	}
}
