package charts

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestDailyLegendKeepsIncompleteSeriesVisible(t *testing.T) {
	var layers []DailySeries
	for _, agent := range []string{"claude-code", "pi", "codex", "opencode", "antigravity", "cursor"} {
		layers = append(layers, DailySeries{Style: Series{Name: agent, Token: "accent"}, ByDay: map[string]float64{"2026-07-14": 1}, Incomplete: agent == "cursor"})
	}
	chart := New(false, 0, 0).DailyBars(1, layers, "", 56, 1, nil)
	if !strings.Contains(ansi.Strip(chart), "cursor · incomplete") {
		t.Fatalf("warning separated from the agent:\n%s", chart)
	}
	for _, line := range strings.Split(chart, "\n") {
		if lipgloss.Width(line) > 56 {
			t.Fatalf("legend would be clipped in a 60-column panel: %s", line)
		}
	}
}

func TestStackedBarsTextStacksInOrder(t *testing.T) {
	lipgloss.SetColorProfile(termenv.Ascii)
	c := New(false, 0, 0)
	out := c.StackedBars(1, []Series{
		{Name: "a", Token: "accent", Values: []float64{1, 0, 2}},
		{Name: "b", Token: "warn", Values: []float64{1, 0, 2}},
	}, 3, 3, 4)
	// Day 3 (a=2, b=2) is the tallest and fills every row; day 1 half of
	// it; day 2 nothing.
	want := "  █\n  █\n█ █\n█ █"
	if out != want {
		t.Errorf("bars:\n%q\nwant:\n%q", out, want)
	}
}

// TestImagesFitTheirCells: a chart drawn as an image is placeholder
// cells of exactly the requested size, and its upload goes to Uploads,
// where Bubble Tea's per-line truncation keeps it intact.
func TestAreaSamplesUseFullAxis(t *testing.T) {
	area := New(false, 0, 0).Area(1, []float64{2, 1}, []int{1}, 7, 2)
	lines := strings.Split(ansi.Strip(area), "\n")
	if !strings.HasSuffix(lines[0], "┊") || !strings.HasSuffix(lines[1], "█") {
		t.Fatalf("last request not at end of axis: %q", area)
	}
}

func TestImagesFitTheirCells(t *testing.T) {
	c := New(true, 8, 16)
	area := c.Area(7, []float64{1, 4, 2, 8}, []int{2}, 30, 5)
	lines := strings.Split(area, "\n")
	if len(lines) != 5 {
		t.Fatalf("rows = %d, want 5", len(lines))
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 30 {
			t.Errorf("row %d is %d cells, want 30", i, w)
		}
	}
	up := c.Uploads()
	if !strings.Contains(up, "\x1b_Ga=T") || !strings.Contains(up, "i=7,") {
		t.Fatal("no upload for image 7")
	}
	if !strings.Contains(ansi.Truncate(up+"first line", 20, ""), "\x1b_Ga=T") {
		t.Error("truncating the first line to the terminal width dropped the upload")
	}
	before := c.Uploads()
	c.Area(7, []float64{1, 4, 2, 8}, []int{2}, 30, 5)
	if c.Uploads() != before {
		t.Error("unchanged data changed the upload")
	}
}

func TestHeatGridLevelsAndFuture(t *testing.T) {
	today := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC) // a Wednesday
	levels, months := heatGrid([]Day{{Day: "2026-12-02", Sessions: 9}, {Day: "2026-12-01", Sessions: 1}}, 2026, today)
	last := levels[48]
	if last[2] != 4 { // Wednesday, the busiest day
		t.Errorf("busiest day level = %d, want 4", last[2])
	}
	if last[1] != 2 { // sqrt(1/9)*4 = 1.33, rounded up
		t.Errorf("1-of-9 day level = %d, want 2", last[1])
	}
	if last[3] != -1 || last[6] != -1 {
		t.Error("days after today are drawn")
	}
	if len(months) != 12 {
		t.Error("missing month labels")
	}
	var canvas Canvas
	small := canvas.Heatmap(1, []Day{{Day: "2012-12-31", Sessions: 1}}, 20, 2012, today)
	if !strings.Contains(small, "■") {
		t.Errorf("missing end of year: %s", small)
	}
	for _, month := range months {
		if !strings.Contains(small, month) {
			t.Errorf("missing month %s: %s", month, small)
		}
	}
	for _, line := range strings.Split(small, "\n") {
		if lipgloss.Width(line) > 20 {
			t.Fatalf("calendar overflows: %s", line)
		}
	}
	// A leap year starting on Sunday needs 54 Monday-based columns.
	leap, _ := heatGrid([]Day{{Day: "2012-01-01", Sessions: 1}, {Day: "2012-02-29", Sessions: 1}, {Day: "2012-12-31", Sessions: 1}}, 2012, today)
	if len(leap) != 54 || leap[0][0] != -1 || leap[0][6] != 4 || leap[9][2] != 4 || leap[53][0] != 4 || leap[53][1] != -1 {
		t.Errorf("bad calendar boundaries: %v", leap)
	}
}
