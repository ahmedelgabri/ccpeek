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
