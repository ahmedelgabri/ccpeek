package ui

import (
	"fmt"
	"strings"
)

// Col is one table column. Width 0 makes it the flexible column that
// takes the width the fixed ones leave; numbers are right-aligned, as in
// the web UI's tables.
type Col struct {
	Label string
	Width int
	Right bool
}

// Table renders a header in microlabels, a rule, and rows of
// pre-styled cells, width cells wide.
func Table(cols []Col, rows [][]string, width int) string {
	fixed := 0
	for _, c := range cols {
		fixed += c.Width
	}
	flex := max(4, width-fixed-(len(cols)-1))
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = c.Width
		if c.Width == 0 {
			widths[i] = flex
		}
	}
	cell := func(i int, s string) string {
		if cols[i].Right {
			pad := widths[i] - lineWidth(s)
			if pad < 0 {
				return Fit(s, widths[i])
			}
			return strings.Repeat(" ", pad) + s
		}
		return Fit(s, widths[i])
	}
	var head []string
	for i, c := range cols {
		head = append(head, cell(i, Microlabel(c.Label)))
	}
	lines := []string{strings.Join(head, " "), Fg("edge").Render(strings.Repeat("─", max(0, width)))}
	for _, row := range rows {
		var cells []string
		for i := range cols {
			v := ""
			if i < len(row) {
				v = row[i]
			}
			cells = append(cells, cell(i, v))
		}
		lines = append(lines, strings.Join(cells, " "))
	}
	return strings.Join(lines, "\n")
}

// Duration renders milliseconds at the precision they deserve, like the
// web UI's fmtDuration: ms, then seconds, minutes, hours, days.
func Duration(ms float64) string {
	switch {
	case ms > 0 && ms < 1_000:
		return fmt.Sprintf("%dms", int(ms+0.5))
	case ms > 0 && ms < 10_000:
		return fmt.Sprintf("%.1fs", ms/1_000)
	}
	seconds := int(ms/1_000 + 0.5)
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	minutes := int(float64(seconds)/60 + 0.5)
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	hours, rest := minutes/60, minutes%60
	if hours < 24 {
		if rest > 0 {
			return fmt.Sprintf("%dh %dm", hours, rest)
		}
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dd %dh", hours/24, hours%24)
}
