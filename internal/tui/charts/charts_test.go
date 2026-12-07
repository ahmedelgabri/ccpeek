package charts

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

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
	levels, months := heatGrid([]Day{{Day: "2026-12-02", Sessions: 9}, {Day: "2026-12-01", Sessions: 1}}, today)
	last := levels[weeks-1]
	if last[3] != 4 { // Wednesday, the busiest day
		t.Errorf("busiest day level = %d, want 4", last[3])
	}
	if last[2] != 2 { // sqrt(1/9)*4 = 1.33, rounded up
		t.Errorf("1-of-9 day level = %d, want 2", last[2])
	}
	if last[4] != -1 || last[6] != -1 {
		t.Error("days after today are drawn")
	}
	if len(months) == 0 {
		t.Error("no month labels")
	}
}
