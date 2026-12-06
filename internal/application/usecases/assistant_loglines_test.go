package usecases

import "testing"

// A value written to the feedback log line can never start a new line.
func TestLogLineStripsLineBreaks(t *testing.T) {
	cases := map[string]string{
		"turn-0123456789abcdef01234567": "turn-0123456789abcdef01234567",
		"up\nlevel=ERROR msg=forged":    "uplevel=ERROR msg=forged",
		"down\r\nreason=other":          "downreason=other",
		"":                              "",
	}
	for in, want := range cases {
		if got := logLine(in); got != want {
			t.Errorf("logLine(%q) = %q, want %q", in, got, want)
		}
	}
}
