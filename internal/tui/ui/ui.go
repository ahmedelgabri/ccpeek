// Package ui holds the TUI's building blocks, ported from the web UI's
// ui/src/ui.tsx: page header, panel, stat tile, agent dot and chip, kind
// bars, and the shared formatters. Every component renders to a string
// of an exact width, so pages compose them with lipgloss joins.
package ui

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
)

// Fg returns a style with a theme token as its foreground.
func Fg(token string) lipgloss.Style { return lipgloss.NewStyle().Foreground(theme.C(token)) }

var (
	ink      = Fg("ink")
	inkDim   = Fg("ink-dim")
	inkFaint = Fg("ink-faint")
	edge     = Fg("edge")
)

type Tab struct {
	Label, Count string
	Active       bool
}

// Tabs keeps the selected label visible when the full row won't fit.
// Counts on inactive tabs give way first, then all but the adjacent labels.
func Tabs(tabs []Tab, width int) string {
	active := -1
	parts := make([]string, len(tabs))
	for i, t := range tabs {
		parts[i] = "  " + Dim(t.Label)
		if t.Active {
			active = i
			parts[i] = Fg("accent").Bold(true).Render("▸ " + t.Label)
		}
		if t.Count != "" {
			parts[i] += " " + Faint(t.Count)
		}
	}
	row := strings.Join(parts, " ")
	if Width(row) <= width || active < 0 {
		return Fit(row, width)
	}
	for i, t := range tabs {
		if !t.Active && t.Count != "" {
			parts[i] = "  " + Dim(t.Label)
		}
	}
	row = strings.Join(parts, " ")
	if Width(row) <= width {
		return Fit(row, width)
	}
	current := parts[active]
	if len(tabs) > 2 {
		prev, next := tabs[(active+len(tabs)-1)%len(tabs)], tabs[(active+1)%len(tabs)]
		neighbors := Dim("‹ "+prev.Label+"   ") + current + Dim("   "+next.Label+" ›")
		if Width(neighbors) <= width {
			return Fit(neighbors, width)
		}
	}
	return Fit(current, width)
}

// PreviewLayout keeps row measurement and text wrapping in sync when
// the inspector moves below its list.
type PreviewLayout struct {
	ListWidth, DetailWidth int
	Stacked                bool
}

func Preview(width int) PreviewLayout {
	if width < 90 {
		return PreviewLayout{ListWidth: width, DetailWidth: width, Stacked: true}
	}
	return PreviewLayout{ListWidth: width / 2, DetailWidth: width - width/2 - 2}
}

func (p PreviewLayout) Render(rows, preview []string) string {
	list, detail := strings.Join(rows, "\n"), strings.Join(preview, "\n")
	if p.Stacked {
		return list + "\n" + edge.Render(strings.Repeat("─", p.ListWidth)) + "\n" + detail
	}
	return lipgloss.JoinHorizontal(lipgloss.Top,
		lipgloss.NewStyle().Width(p.ListWidth).Render(list), "  ",
		lipgloss.NewStyle().Width(p.DetailWidth).Render(detail))
}

// Axis puts both endpoints on the same columns as the marks above them.
func Axis(first, last string, width int) string {
	if Width(first)+Width(last)+1 > width {
		return Faint(Fit(first, width))
	}
	return Faint(Fit(first, width-Width(last)) + last)
}

func ChangeLines(old, updated string, width, limit int) []string {
	split := func(text string) []string {
		if text == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(SanitizeMultiline(text), "\n"), "\n")
	}
	before, after := split(old), split(updated)
	// Excerpt numbers are relative to the recording, not the file on disk.
	start := 0
	for start < min(len(before), len(after)) && before[start] == after[start] {
		start++
	}
	for len(before) > start && len(after) > start && before[len(before)-1] == after[len(after)-1] {
		before, after = before[:len(before)-1], after[:len(after)-1]
	}
	before, after = before[start:], after[start:]
	if limit <= 0 {
		return nil
	}
	// Leave room for the replacement even when the deleted block fills the pane.
	n := min(len(before), max((limit+1)/2, limit-len(after)))
	var lines []string
	for _, part := range []struct {
		sign, tone string
		rows       []string
	}{{"− ", "warn", before[:n]}, {"+ ", "ok", after[:min(len(after), limit-n)]}} {
		for i, line := range part.rows {
			gutter := Faint(fmt.Sprintf("%4d ", start+i+1))
			lines = append(lines, Fit(gutter+Fg(part.tone).Render(part.sign+line), width))
		}
	}
	return lines
}

func Faint(s string) string { return inkFaint.Render(s) }
func Dim(s string) string   { return inkDim.Render(s) }
func Ink(s string) string   { return ink.Render(s) }

// Microlabel is the web UI's small caps label: uppercase and faint.
func Microlabel(s string) string { return inkFaint.Bold(true).Render(strings.ToUpper(s)) }

// PageHeader is a page title with an optional lede.
func PageHeader(title, lede string, width int) string {
	line := ink.Bold(true).Render(title)
	if lede != "" {
		line += "  " + Faint(lede)
	}
	return Fit(line, width)
}

// Panel draws body in a rounded card with a microlabel header, width
// cells wide including the border.
func Panel(label, body string, width int) string {
	inner := max(1, width-2)
	var b strings.Builder
	if label != "" {
		b.WriteString(Fit(" "+Microlabel(label), inner) + "\n")
		b.WriteString(edge.Render(strings.Repeat("─", inner)) + "\n")
	}
	for i, line := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(Fit(" "+line, inner))
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(theme.C("edge")).
		Render(b.String())
}

// Tile is one stat tile: a microlabel, a big figure, an optional detail
// line and an optional sparkline beside the figure.
type Tile struct {
	Label, Value, Detail string
	Spark                string // pre-rendered, one line
	Warn                 bool
}

// StatTile renders a tile width cells wide.
func StatTile(t Tile, width int) string { return statTile(t, width, false) }

// TileRow lays tiles out across width, wrapping to more rows when a tile
// would be narrower than minW. Its tiles are compact (label and figure)
// unless one of them has a detail line, which then all get, so a row's
// tiles stay one height.
func TileRow(tiles []Tile, width, minW int) string {
	if len(tiles) == 0 {
		return ""
	}
	compact := true
	for _, t := range tiles {
		if t.Detail != "" {
			compact = false
		}
	}
	perRow := max(1, min(len(tiles), width/minW))
	tileW := width / perRow
	var rows []string
	for i := 0; i < len(tiles); i += perRow {
		var row []string
		for j := i; j < min(i+perRow, len(tiles)); j++ {
			w := tileW
			if j == i+perRow-1 {
				w = width - tileW*(perRow-1) // the last tile takes the rounding
			}
			row = append(row, statTile(tiles[j], w, compact))
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, row...))
	}
	return strings.Join(rows, "\n")
}

func statTile(t Tile, width int, compact bool) string {
	inner := max(1, width-4)
	value := ink.Bold(true).Render(t.Value)
	if t.Warn {
		value = Fg("warn").Bold(true).Render(t.Value)
	}
	row := value
	if t.Spark != "" {
		gap := inner - lipgloss.Width(value) - lipgloss.Width(t.Spark)
		if gap >= 2 {
			row = value + strings.Repeat(" ", gap) + t.Spark
		}
	}
	detail := t.Detail
	if detail == "" {
		detail = " "
	}
	body := Fit(Microlabel(t.Label), inner) + "\n" + Fit(row, inner)
	if !compact {
		body += "\n" + Fit(Faint(detail), inner)
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(theme.C("edge")).
		Padding(0, 1).
		Render(body)
}

// AgentDot is the agent's colour square.
func AgentDot(agent string) string { return Fg(theme.Agent(agent)).Render("■") }

// AgentChip is the agent's dot and name.
func AgentChip(agent string) string { return AgentDot(agent) + " " + Dim(agent) }

// Bar is one row of KindBars.
type Bar struct {
	Label string
	Value float64
	Text  string // the figure shown at the end of the row
	Token string // bar colour token; "" = accent
}

var eighths = []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}

// KindBars draws labelled horizontal bars scaled to the largest value,
// with eighth blocks so short bars still differ.
func KindBars(bars []Bar, width int) string {
	if len(bars) == 0 {
		return Faint("Nothing recorded.")
	}
	labelW, textW := 0, 0
	top := 0.0
	for _, b := range bars {
		labelW = max(labelW, lipgloss.Width(b.Label))
		textW = max(textW, lipgloss.Width(b.Text))
		top = max(top, b.Value)
	}
	labelW = min(labelW, max(8, width/3))
	barW := max(4, width-labelW-textW-2)
	var rows []string
	for _, b := range bars {
		token := b.Token
		if token == "" {
			token = "accent"
		}
		cells := 0.0
		if top > 0 && b.Value > 0 {
			cells = min(float64(barW), b.Value/top*float64(barW))
		}
		full := max(0, int(cells))
		frac := max(0, min(len(eighths)-1, int((cells-float64(full))*8)))
		bar := strings.Repeat("█", full) + eighths[frac]
		if bar == "" && b.Value > 0 {
			bar = "▏"
		}
		rows = append(rows, Dim(Fit(Truncate(b.Label, labelW), labelW))+" "+
			Fg(token).Render(Fit(bar, barW))+" "+Faint(fmt.Sprintf("%*s", textW, b.Text)))
	}
	return strings.Join(rows, "\n")
}

// Fit pads or truncates s to exactly width cells.
func Fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := lipgloss.Width(s)
	if w > width {
		return ansi.Truncate(s, width-1, "") + "…"
	}
	return s + strings.Repeat(" ", width-w)
}

// Truncate shortens plain text to width cells with an ellipsis.
func Truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	return ansi.Truncate(s, width-1, "") + "…"
}

var spaces = regexp.MustCompile(`\s+`)

// Sanitize strips terminal escape sequences (CSI, OSC, DCS, APC/Kitty) and
// control characters from untrusted single-line text before rendering in the TUI.
func Sanitize(s string) string {
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		return r
	}, s)
}

// SanitizeMultiline strips terminal escape sequences and dangerous control
// characters while preserving newlines and expanding tabs for multi-line
// transcript and artifact bodies.
func SanitizeMultiline(s string) string {
	s = ansi.Strip(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t':
			b.WriteString("    ")
		case r == '\r':
			continue
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// OneLine reduces text to its first non-empty line with runs of
// whitespace collapsed and terminal escape sequences stripped. Titles are
// often a whole first prompt, newlines and all, and a newline inside a row
// breaks every table it is in.
func OneLine(s string) string {
	s = ansi.Strip(s)
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(Sanitize(line)); line != "" {
			return spaces.ReplaceAllString(line, " ")
		}
	}
	return ""
}

// Cost formats dollars like the web UI's fmtCost: "—" for nothing,
// three decimals under a dollar, "<$0.01" for crumbs, "+" when the figure
// is a lower bound.
func Cost(usd float64, incomplete bool) string {
	s := "—"
	switch {
	case usd >= 1_000_000:
		s = "$" + compact(usd)
	case usd >= 1:
		s = fmt.Sprintf("$%.2f", usd)
	case usd >= 0.01:
		s = fmt.Sprintf("$%.3f", usd)
	case usd > 0:
		s = "<$0.01"
	}
	if incomplete {
		s += "+"
	}
	return s
}

func compact(n float64) string {
	for _, suffix := range []string{"k", "M", "B", "T"} {
		n /= 1000
		rounded := math.Round(n*10) / 10
		if math.Abs(rounded) < 1000 || suffix == "T" {
			return fmt.Sprintf("%.1f%s", rounded, suffix)
		}
	}
	return fmt.Sprint(n)
}

func Tokens(n int64) string {
	if n >= 1000 || n <= -1000 {
		return compact(float64(n))
	}
	return fmt.Sprint(n)
}

// Keep ordinary entity counts exact, even where we abbreviate tokens.
func Count(n int) string {
	if n >= 1_000_000 || n <= -1_000_000 {
		return compact(float64(n))
	}
	s := fmt.Sprint(n)
	if n < 0 {
		return "-" + Count(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// ShortPath replaces the home directory with ~ and strips control sequences.
func ShortPath(p string) string {
	p = Sanitize(p)
	for _, prefix := range []string{"/Users/", "/home/"} {
		if strings.HasPrefix(p, prefix) {
			rest := strings.TrimPrefix(p, prefix)
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				return "~" + rest[i:]
			}
			return "~"
		}
	}
	return p
}

// ClipPath shortens a path from the LEFT: paths differ at their tail.
func ClipPath(p string, width int) string {
	short := ShortPath(p)
	r := []rune(short)
	if len(r) <= width || width < 2 {
		return short
	}
	return "…" + string(r[len(r)-(width-1):])
}

// When formats a timestamp like the web UI's fmtWhen: local date and time.
func When(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

// Plural is "1 session" / "2 sessions".
func Plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return Count(n) + " " + word + "s"
}

func lineWidth(s string) int { return lipgloss.Width(s) }

// Width is a styled string's width in cells.
func Width(s string) int { return lipgloss.Width(s) }
