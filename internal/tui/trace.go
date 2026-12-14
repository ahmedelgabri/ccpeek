package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// A paused replay may still have a timer in flight. Its identity keeps
// that stale tick from advancing a new replay, even in the same session.
type replayTick struct{ next int }

func (m Model) scheduleReplay() (Model, tea.Cmd) {
	if m.tabScroll >= len(m.traceRows())-1 {
		m.replay = nil
		return m, nil
	}
	tick := &replayTick{next: m.tabScroll + 1}
	m.replay = tick
	return m, tea.Tick(1500*time.Millisecond/time.Duration(max(1, m.replaySpeed)), func(time.Time) tea.Msg { return tick })
}

type replayMsg struct {
	ref   sessionRef
	steps []query.ToolCallRow
}

func (m Model) loadReplay() tea.Cmd {
	return func() tea.Msg {
		rows, err := m.svc.Replay(m.ctx, m.tail.agent, m.tail.id)
		if err != nil {
			return errMsg{err}
		}
		if rows == nil {
			rows = []query.ToolCallRow{}
		}
		return replayMsg{m.tail, rows}
	}
}

func (m Model) tracing() bool {
	return m.sessTab == "trace" || m.sessTab == "replay" || m.sessTab == "files" && m.changesOnly
}

func (m Model) traceRows() []query.ToolCallRow {
	if m.sessTab == "replay" {
		return m.steps
	}
	if m.sessTab == "files" && m.changesOnly {
		var changes []query.ToolCallRow
		for _, call := range m.tools {
			if call.Kind == "file_edit" || call.Kind == "file_write" {
				changes = append(changes, call)
			}
		}
		return changes
	}
	return m.tools
}

func isTurn(row query.ToolCallRow) bool { return row.Kind == "prompt" || row.Kind == "reply" }

func (m Model) jumpTo(seq int) (Model, tea.Cmd) {
	m.anchor, m.sessTab, m.tabScroll = &seq, "transcript", 0
	return m, m.loadTail(m.tail, -1)
}

type traceDetailMsg struct {
	ref    sessionRef
	seq    int
	detail *query.ToolCallDetail
	err    error
}

func (m Model) inspectCall(seq int) tea.Cmd {
	return func() tea.Msg {
		detail, err := m.svc.SessionToolDetail(m.ctx, m.tail.agent, m.tail.id, seq)
		return traceDetailMsg{m.tail, seq, detail, err}
	}
}

// The compact tool projection omits timestamps. A column is a range of
// consecutive calls, not elapsed time. The cursor still visits every call.
func (m Model) traceLines(width, height int) []string {
	rows := m.traceRows()
	n := len(rows)
	if n == 0 {
		if m.sessTab == "files" {
			return []string{ui.Faint("No recorded changes. Press c to return to files.")}
		}
		if m.sessTab == "replay" && rows != nil {
			return []string{ui.Faint("No recorded turns or calls.")}
		}
		if m.detail == nil || m.detail.ToolCalls > 0 {
			return []string{ui.Faint("Loading tool calls…")}
		}
		return []string{ui.Faint("No tool calls recorded.")}
	}
	at := min(m.tabScroll, n-1)
	call := rows[at]
	lines := []string{
		ui.Fit(ui.Fg("accent").Bold(true).Render(fmt.Sprintf("%d / %d", at+1, n))+
			"  "+ui.Ink(ui.OneLine(call.Name))+"  "+ui.Faint(fmt.Sprintf("message #%d  ", call.MessageSeq))+statusText(call.Status), width),
		ui.Fit(ui.OneLine(call.Detail), width),
	}

	if d := m.traceDetail; !isTurn(call) && d != nil && d.Seq == call.Seq {
		label := "Result excerpt"
		if d.At != "" {
			label += "  " + clock(d.At)
		}
		if d.DurationMs != nil {
			label += fmt.Sprintf("  %d ms", *d.DurationMs)
		}
		result := ui.SanitizeMultiline(d.ResultExcerpt)
		if result == "" {
			result = "No result excerpt recorded."
		}
		lines = append(lines, ui.Fit(ui.Faint(label), width))
		lines = append(lines, strings.Split(lipgloss.NewStyle().Width(width).Render(result), "\n")...)
		for _, part := range []struct{ prefix, text, tone string }{{"− ", d.Old, "warn"}, {"+ ", d.New, "ok"}} {
			if part.text != "" {
				for _, line := range strings.Split(ui.SanitizeMultiline(part.text), "\n") {
					lines = append(lines, ui.Fit(ui.Fg(part.tone).Render(part.prefix+line), width))
					if len(lines) >= height {
						break
					}
				}
			}
		}
	}

	if m.sessTab == "replay" {
		return m.replayLines(rows, at, width, height, lines)
	}
	if len(lines) >= height {
		return lines[:height]
	}
	const label = 14
	cols := width - label
	if cols < 2 || height < 4 {
		return lines
	}
	column := func(i int) int { return i * (cols - 1) / max(1, n-1) }
	lanes := make(map[string][]rune)
	failures := []rune(strings.Repeat("·", cols))
	failed := 0
	var order []string
	for i, t := range rows {
		if lanes[t.Kind] == nil {
			order = append(order, t.Kind)
			lanes[t.Kind] = []rune(strings.Repeat("·", cols))
			lanes[t.Kind][column(at)] = '│'
		}
		lanes[t.Kind][column(i)] = '━'
		if t.Status == "error" {
			failed++
			failures[column(i)] = '×'
		}
	}
	lanes[call.Kind][column(at)] = '◆'
	var tracks []string
	for _, kind := range order {
		name := strings.ReplaceAll(ui.OneLine(kind), "_", " ")
		tracks = append(tracks, ui.Fg(theme.Tool(kind)).Render(ui.Fit(name, label)+string(lanes[kind])))
	}
	if failed > 0 {
		tracks = append(tracks, ui.Fg("warn").Render(ui.Fit("failures", label)+string(failures)))
	}
	if len(tracks)+len(lines) <= height {
		return append(tracks, lines...)
	}
	return append(lines, tracks[:height-len(lines)]...)
}

// Replay keeps adjacent events visible so stepping from a prompt to its
// calls does not lose the intervening reply.
func (m Model) replayLines(rows []query.ToolCallRow, at, width, height int, detail []string) []string {
	state := "Paused"
	if m.replay != nil {
		state = "Playing"
	}
	label := fmt.Sprintf("%s %d×  ", state, max(1, m.replaySpeed))
	cols := max(1, width-ui.Width(label))
	cursor := at * (cols - 1) / max(1, len(rows)-1)
	bar := ui.Fg("accent").Render(strings.Repeat("━", cursor)+"◆") + ui.Faint(strings.Repeat("─", cols-cursor-1))
	lines := []string{ui.Fit(label+bar, width)}
	if isTurn(rows[at]) && width > 0 {
		text := ui.SanitizeMultiline(rows[at].Detail)
		wrapped := strings.Split(lipgloss.NewStyle().Width(width).Render(text), "\n")
		detail = append(detail[:1], wrapped...)
	}
	count := min(5, len(rows), height-len(detail)-2)
	if count >= 2 {
		start := max(0, min(at-count/2, len(rows)-count))
		for j, row := range rows[start : start+count] {
			marker := "  "
			if start+j == at {
				marker = ui.Fg("accent").Render("▸ ")
			} else if row.Status == "error" {
				marker = ui.Fg("warn").Render("× ")
			}
			name := ui.Fg(theme.Tool(row.Kind)).Render(ui.Fit(ui.OneLine(row.Name), 12))
			lines = append(lines, ui.Fit(marker+name+" "+ui.Dim(ui.OneLine(row.Detail)), width))
		}
		lines = append(lines, ui.Fg("edge").Render(strings.Repeat("─", width)))
	}
	return append(lines, detail...)[:min(height, len(lines)+len(detail))]
}
