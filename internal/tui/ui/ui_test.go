package ui

import "testing"

// TestDurationMatchesTheWebUI: the same spans read the same as
// ui/src/time.ts's fmtDuration.
func TestDurationMatchesTheWebUI(t *testing.T) {
	cases := map[float64]string{
		0: "0s", 340: "340ms", 2_340: "2.3s", 42_000: "42s", 90_000: "2m",
		3_600_000: "1h", 5_400_000: "1h 30m", 172_800_000: "2d 0h", 90_000_000: "1d 1h",
	}
	for ms, want := range cases {
		if got := Duration(ms); got != want {
			t.Errorf("Duration(%v) = %q, want %q", ms, got, want)
		}
	}
}

func TestOneLineKeepsTheFirstLine(t *testing.T) {
	if got := OneLine("\n  first   line \n\nsecond"); got != "first line" {
		t.Errorf("OneLine = %q", got)
	}
}

func TestSanitizeStripsTerminalEscapes(t *testing.T) {
	osc52 := "\x1b]52;c;YWJj\x07hello\x1b[31m world\x1b[0m\x1b_Ga=d\x1b\\\x9b2J"
	if got := Sanitize(osc52); got != "hello world" {
		t.Errorf("Sanitize = %q, want %q", got, "hello world")
	}
	multi := "line1\x1b]0;pwn\x07\r\n\tline2\x1b[2J"
	if got := SanitizeMultiline(multi); got != "line1\n    line2" {
		t.Errorf("SanitizeMultiline = %q, want %q", got, "line1\n    line2")
	}
	if got := OneLine("\x1b]52;c;YWJj\x07  first  line\nsecond"); got != "first line" {
		t.Errorf("OneLine(osc52) = %q", got)
	}
}
