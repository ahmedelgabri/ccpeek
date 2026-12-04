package tui

import (
	"strings"
)

// chartRenderer draws the cost view's chart. Text bars work everywhere;
// the Kitty graphics renderer replaces them where the terminal supports
// images.
type chartRenderer interface {
	// Bars draws one bar per value, scaled to the largest, in a w×h cell
	// box, with labels under the first, middle and last bars.
	Bars(values []float64, labels []string, w, h int) string
}

// textCharts draws bars with the eighth-block characters, so each cell
// row resolves eight heights.
type textCharts struct{}

var eighths = []rune(" ▁▂▃▄▅▆▇█")

func (textCharts) Bars(values []float64, labels []string, w, h int) string {
	if len(values) == 0 || h < 2 {
		return ""
	}
	rows := h - 1 // the last row holds the labels
	colW := max(1, w/len(values))
	barW := max(1, colW-1)
	top := 0.0
	for _, v := range values {
		top = max(top, v)
	}
	var b strings.Builder
	for r := rows - 1; r >= 0; r-- {
		for _, v := range values {
			eighthsHigh := 0
			if top > 0 {
				eighthsHigh = int(v / top * float64(rows*8))
			}
			level := min(8, max(0, eighthsHigh-r*8))
			b.WriteString(strings.Repeat(string(eighths[level]), barW))
			b.WriteString(strings.Repeat(" ", colW-barW))
		}
		b.WriteByte('\n')
	}
	b.WriteString(axisLabels(labels, colW, len(values)*colW))
	return b.String()
}

// axisLabels places the first, middle and last labels under their bars.
func axisLabels(labels []string, colW, width int) string {
	line := []rune(strings.Repeat(" ", width))
	put := func(i int) {
		if i < 0 || i >= len(labels) {
			return
		}
		at := min(i*colW, max(0, width-len(labels[i])))
		copy(line[at:], []rune(labels[i]))
	}
	put(0)
	put(len(labels) / 2)
	put(len(labels) - 1)
	return strings.TrimRight(string(line), " ")
}
