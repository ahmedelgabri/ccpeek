package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

type weekMsg struct {
	until string
	week  *query.ActivityWeek
}

func (m Model) queryWeek() tea.Cmd {
	return func() tea.Msg {
		week, err := m.svc.Hourly(m.ctx, m.weekEnd)
		if err != nil {
			return errMsg{err}
		}
		return weekMsg{m.weekEnd, week}
	}
}

func (m Model) loadWeek(until string) (Model, tea.Cmd) {
	m.weekEnd, m.hour, m.week, m.pageScroll = until, -1, nil, 0
	return m, m.queryWeek()
}

// Skip blank hours so every stop can open a non-empty session list.
func (m Model) nextHour(step int) int {
	const size = 7 * 24
	pos := m.hour
	if pos < 0 && step < 0 {
		pos = 0
	}
	for range size {
		pos = (pos + size + step) % size
		if m.week.Hours[pos/24][pos%24] > 0 {
			return pos
		}
	}
	return -1
}

func (m Model) hourKey() string {
	start, _ := time.Parse(time.DateOnly, m.week.Since)
	return start.Add(time.Duration(m.hour) * time.Hour).Format("2006-01-02T15")
}

func (m Model) viewWeek(width int) string {
	w := m.week
	if w == nil {
		return ui.Faint("Loading hourly activity…")
	}
	start, _ := time.Parse(time.DateOnly, w.Since)
	peak := 1
	for _, hours := range w.Hours {
		for _, count := range hours {
			peak = max(peak, count)
		}
	}
	var grid []string
	spacing := ""
	if width >= 60 {
		spacing = " "
	}
	for i, hours := range w.Hours {
		row := ui.Dim(start.AddDate(0, 0, i).Format("01-02")) + "  "
		for h, n := range hours {
			mark := ui.Faint("·")
			if i*24+h == m.hour {
				mark = ui.Fg("accent").Reverse(true).Render("◆")
			} else if n > 0 {
				mark = ui.Fg("accent").Render(string([]rune("▂▄▆█")[(n*4-1)/peak]))
			}
			row += mark + spacing
		}
		grid = append(grid, ui.Fit(row, max(1, width-4)))
	}
	caption := "No timestamped messages."
	if m.hour >= 0 {
		caption = fmt.Sprintf("%s:00 UTC · %s", strings.Replace(m.hourKey(), "T", " ", 1), ui.Plural(w.Hours[m.hour/24][m.hour%24], "message"))
	}
	m.overview.recent = w.Recent
	return strings.Join([]string{
		ui.PageHeader("Overview", w.Since+" – "+w.Until+" UTC", width),
		overviewTotals(width, w.Sessions, w.Projects, w.Tokens, w.CostUSD, w.UnpricedTokens),
		ui.Panel("Messages per hour · UTC", strings.Join(grid, "\n")+"\n"+ui.Fit(ui.Ink(caption), max(1, width-4)), width),
		ui.Fit(ui.Faint("Includes subagents · full session totals below"), width),
		m.overviewRecent(width),
	}, "\n")
}
