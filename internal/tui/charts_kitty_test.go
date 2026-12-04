package tui

import (
	"bytes"
	"image/png"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// TestKittyChartSurvivesLayout: the chart's first line carries the
// upload. Bubble Tea truncates every line to the terminal width before
// writing it; the upload must survive that, and must not count as width.
func TestKittyChartSurvivesLayout(t *testing.T) {
	charts := NewKittyCharts(8, 16)
	values := []float64{1, 0, 3, 2}
	out := charts.Bars(values, []string{"a", "b", "c", "d"}, 20, 4)
	lines := strings.Split(out, "\n")
	if len(lines) != 4 {
		t.Fatalf("lines = %d, want 3 image rows + labels", len(lines))
	}
	for i, line := range lines[:3] {
		if w := lipgloss.Width(line); w != 20 {
			t.Errorf("image row %d is %d cells, want 20", i, w)
		}
	}
	if !strings.Contains(ansi.Truncate(lines[0], 20, ""), "\x1b_Ga=T") {
		t.Error("truncating the first line to the terminal width dropped the upload")
	}
	if again := charts.Bars(values, []string{"a", "b", "c", "d"}, 20, 4); again != out {
		t.Error("unchanged data re-encoded the chart")
	}
}

func TestRasterBarsScalesAndMarksToday(t *testing.T) {
	data, err := rasterBars([]float64{2, 0, 1}, 10, 30, 20)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	opaque := func(x, y int) bool { _, _, _, a := img.At(x, y).RGBA(); return a > 0 }
	if !opaque(0, 0) {
		t.Error("the largest bar does not reach the top")
	}
	if opaque(12, 19) {
		t.Error("a zero value drew a bar")
	}
	if opaque(22, 9) || !opaque(22, 10) {
		t.Error("half the largest value is not half the height")
	}
	if r, g, b, _ := img.At(22, 19).RGBA(); uint8(r>>8) != todayColor.R || uint8(g>>8) != todayColor.G || uint8(b>>8) != todayColor.B {
		t.Error("today's bar is not in today's colour")
	}
	if opaque(9, 19) {
		t.Error("no gap between bars")
	}
}
