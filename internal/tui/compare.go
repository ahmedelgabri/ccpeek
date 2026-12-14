package tui

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The Compare page mirrors ui/src/pages/Compare.tsx: two sessions side
// by side with the difference. v on the Projects page picks them.

type compareMsg struct {
	refA, refB sessionRef
	a, b       *query.SessionDetail
}

func (m Model) loadCompare() tea.Cmd {
	a, b := m.compareA, m.compareB
	return func() tea.Msg {
		out := compareMsg{refA: a, refB: b}
		var err error
		if a.id != "" {
			if out.a, err = m.svc.Session(m.ctx, a.agent, a.id); err != nil {
				return errMsg{err}
			}
		}
		if b.id != "" {
			if out.b, err = m.svc.Session(m.ctx, b.agent, b.id); err != nil {
				return errMsg{err}
			}
		}
		return out
	}
}

// pickForCompare is v on the Projects page: the first pick is A, the
// second B, which opens the comparison.
func (m Model) pickForCompare(ref sessionRef) (Model, tea.Cmd) {
	if m.compareA.id == "" || m.compareB.id != "" {
		m.compareA, m.compareB = ref, sessionRef{}
		m.status = "compare: picked A — press v on another session for B"
		return m, nil
	}
	m.compareB, m.view, m.pageScroll = ref, viewCompare, 0
	return m, m.loadCompare()
}

func (m Model) keyCompare(key string) (Model, tea.Cmd) {
	if key == "a" && m.compare.a != nil {
		return m.openTrace(m.compareA)
	}
	if key == "b" && m.compare.b != nil {
		return m.openTrace(m.compareB)
	}
	if key == "w" && m.compareA.id != "" && m.compareB.id != "" {
		m.compareA, m.compareB = m.compareB, m.compareA
		m.compare.a, m.compare.b = m.compare.b, m.compare.a
	}
	return m, nil
}

func durationMs(d *query.SessionSummary) (float64, bool) {
	start, err1 := time.Parse(time.RFC3339, d.CreatedAt)
	end, err2 := time.Parse(time.RFC3339, d.ModifiedAt)
	if err1 != nil || err2 != nil || end.Before(start) {
		return 0, false
	}
	return float64(end.Sub(start).Milliseconds()), true
}

func formatDelta(delta float64, format func(float64) string) string {
	switch {
	case delta == 0:
		return "—"
	case delta > 0:
		return "+" + format(delta)
	}
	return "−" + format(-delta)
}

func (m Model) viewCompare(width int) string {
	a, b := m.compare.a, m.compare.b
	header := []string{ui.PageHeader("Compare sessions", "", width)}
	if a == nil || b == nil {
		return strings.Join(append(header, "", ui.Faint("Pick two sessions on the Projects page (2): v on the first, v on the second.")), "\n")
	}
	name := func(d *query.SessionDetail) string {
		title := ui.OneLine(d.Title)
		if title == "" {
			title = "(untitled)"
		}
		return ui.AgentDot(d.Agent) + " " + ui.Ink(title)
	}
	header = append(header, ui.Fit(ui.Dim("A ")+name(a), width), ui.Fit(ui.Dim("B ")+name(b), width),
		ui.Fit(ui.Dim("w:")+ui.Faint("swap")+"   "+ui.Dim("v:")+ui.Faint("on the Projects page picks again"), width), "")

	var rows [][]string
	text := func(label, va, vb string) {
		rows = append(rows, []string{ui.Dim(label), ui.Ink(va), ui.Ink(vb), ""})
	}
	// num follows NumericRow: the larger figure is bright, the smaller dim;
	// only cost has a better direction (lower), coloured ok or warn.
	num := func(label string, va, vb float64, format func(float64) string, lower bool) {
		style := func(v, other float64) string {
			switch {
			case lower:
				return ui.Ink(format(v))
			case v > other:
				return ui.Ink(format(v))
			case v < other:
				return ui.Dim(format(v))
			}
			return ui.Ink(format(v))
		}
		delta := formatDelta(vb-va, format)
		tone := ui.Dim(delta)
		if lower && vb != va {
			tone = ui.Fg("ok").Render(delta)
			if vb > va {
				tone = ui.Fg("warn").Render(delta)
			}
		}
		left, right := style(va, vb), style(vb, va)
		if width >= 88 && max(va, vb) > 0 {
			bar := func(v float64, color string) string {
				return ui.Fit(ui.Fg(color).Render(strings.Repeat("━", int(v/max(va, vb)*8+0.5))), 9)
			}
			left, right = bar(va, "tool-read")+left, bar(vb, "accent")+right
		}
		rows = append(rows, []string{ui.Dim(label), left, right, tone})
	}
	count := func(n float64) string { return ui.Count(int(n)) }
	toks := func(n float64) string { return ui.Tokens(int64(n)) }
	text("Recent calls", activityStrip(a.SessionSummary), activityStrip(b.SessionSummary))
	text("Started", ui.When(a.CreatedAt), ui.When(b.CreatedAt))
	da, okA := durationMs(&a.SessionSummary)
	db, okB := durationMs(&b.SessionSummary)
	if okA && okB {
		num("Duration", da, db, ui.Duration, false)
	} else {
		format := func(v float64, ok bool) string {
			if !ok {
				return "—"
			}
			return ui.Duration(v)
		}
		text("Duration", format(da, okA), format(db, okB))
	}
	colW := max(12, (width-16-12-4)/2)
	text("Workspace", ui.ClipPath(a.CWD, colW), ui.ClipPath(b.CWD, colW))
	if a.UnpricedTokens > 0 || b.UnpricedTokens > 0 {
		text("Cost", ui.Cost(a.CostUSD, a.UnpricedTokens > 0), ui.Cost(b.CostUSD, b.UnpricedTokens > 0))
	} else {
		num("Cost", a.CostUSD, b.CostUSD, func(n float64) string { return ui.Cost(n, false) }, true)
	}
	if a.Lines != nil || b.Lines != nil {
		files := func(t *query.LineTotals) string {
			if t == nil {
				return "—"
			}
			return ui.Count(t.Files)
		}
		text("Files w/ lines", files(a.Lines), files(b.Lines))
	}
	if a.Lines != nil && b.Lines != nil {
		num("Lines added", float64(a.Lines.Added), float64(b.Lines.Added), count, false)
		num("Lines removed", float64(a.Lines.Removed), float64(b.Lines.Removed), count, false)
	}
	num("Messages", float64(a.Messages), float64(b.Messages), count, false)
	num("Tool calls", float64(a.ToolCalls), float64(b.ToolCalls), count, false)
	num("Input tokens", float64(a.Tokens.Input), float64(b.Tokens.Input), toks, false)
	num("Output tokens", float64(a.Tokens.Output), float64(b.Tokens.Output), toks, false)
	num("Cache read", float64(a.Tokens.CacheRead), float64(b.Tokens.CacheRead), toks, false)
	num("Cache write", float64(a.Tokens.CacheWrite), float64(b.Tokens.CacheWrite), toks, false)
	table := ui.Table([]ui.Col{
		{Label: "metric", Width: 16},
		{Label: "A", Width: colW, Right: true},
		{Label: "B", Width: colW, Right: true},
		{Label: "B − A", Width: 12, Right: true},
	}, rows, width)
	return strings.Join(header, "\n") + "\n" + table
}
