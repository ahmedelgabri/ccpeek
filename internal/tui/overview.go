package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/charts"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// Image ids of the Overview's charts.
const (
	imgSparkSessions uint32 = 0xcc0101
	imgSparkCost     uint32 = 0xcc0102
	imgHeatmap       uint32 = 0xcc0103
)

type overviewData struct {
	stats    *query.Stats
	recent   []query.SessionSummary
	projects []query.UsageRow
}

type overviewMsg overviewData

func (m Model) loadOverview() tea.Cmd {
	load := func() tea.Msg {
		stats, err := m.svc.Stats(m.ctx)
		if err != nil {
			return errMsg{err}
		}
		recent, err := m.svc.Sessions(m.ctx, query.SessionsFilter{Limit: 18, Activity: true})
		if err != nil {
			return errMsg{err}
		}
		// Nine: the panel shows eight, and one group can be the blank
		// "no workspace" bucket, as on the web page.
		projects, err := m.svc.Usage(m.ctx, query.UsageFilter{GroupBy: "project", Limit: 9})
		if err != nil {
			return errMsg{err}
		}
		return overviewMsg{stats: stats, recent: recent, projects: projects}
	}
	if m.hourly {
		return tea.Batch(load, m.queryWeek())
	}
	return load
}

// lastDays zero-fills the last n UTC days, oldest first: idle days are
// part of the trend.
func lastDays(activity []query.DayActivity, n int, today time.Time) []query.DayActivity {
	by := map[string]query.DayActivity{}
	for _, d := range activity {
		by[d.Day] = d
	}
	out := make([]query.DayActivity, n)
	for i := range n {
		day := today.AddDate(0, 0, i-(n-1)).Format("2006-01-02")
		out[i] = by[day]
		out[i].Day = day
	}
	return out
}

func (m Model) viewOverview(width int) string {
	if m.hourly {
		return m.viewWeek(width)
	}
	st := m.overview.stats
	if st == nil {
		return ui.Faint("Loading overview…")
	}
	if st.Sessions == 0 {
		return ui.PageHeader("Overview", "", width) + "\n\n" +
			ui.Panel("Nothing indexed yet", "ccpeek found no agent sessions. Check the agent folders\nwith `ccpeek doctor`, or pass --claude-dir / --root.", width)
	}
	today := time.Now().UTC()
	last30 := lastDays(st.Activity, 30, today)
	sessionsSeries := make([]float64, len(last30))
	costSeries := make([]float64, len(last30))
	for i, d := range last30 {
		sessionsSeries[i], costSeries[i] = float64(d.Sessions), d.CostUSD
	}

	findings := ui.Count(st.ScanFindings)
	if st.ScanFindings > 0 {
		findings = ui.Fg("warn").Render(findings)
	}
	extras := ui.Fit(ui.Microlabel("Commands")+" "+ui.Count(st.Commands)+"    "+ui.Microlabel("Artifacts")+" "+ui.Count(st.Artifacts)+"    "+ui.Microlabel("Scan findings")+" "+findings, width)
	var sections []string
	if width < 88 || m.bodyHeight() < 20 {
		// At 60 × 16 the calendar and a single line of totals fill the viewport.
		sections = append(sections,
			overviewTotals(width, st.Sessions, st.Projects, st.Tokens, st.CostUSD, st.UnpricedTokens),
			m.overviewCalendar(width, today), extras,
			ui.Fit(ui.Plural(st.Messages, "message")+" · "+ui.Plural(st.ToolCalls, "tool call")+" · "+ui.Cost(st.CostMonthUSD, st.CostMonthUnpricedTokens > 0)+" this month", width))
	} else {
		sections = append(sections, ui.PageHeader("Overview", "Overall · all-time totals", width),
			m.overviewTiles(st, width, sessionsSeries, costSeries), extras)
		if width >= 112 {
			// Leave room for all 54 week columns plus weekday labels and the panel.
			leftW := max(60, width/2)
			left := m.overviewCalendar(leftW, today) + "\n" + m.overviewSide(st, leftW)
			right := m.overviewRecent(width - leftW - 1)
			return strings.Join(append(sections, lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right)), "\n")
		}
		sections = append(sections, m.overviewCalendar(width, today))
	}
	sections = append(sections, m.overviewRecent(width), m.overviewSide(st, width))
	return strings.Join(sections, "\n")
}

func overviewTotals(width, sessions, projects int, tokens int64, cost float64, unpriced int64) string {
	return ui.Fit(fmt.Sprintf("%s · %s · %s tokens · %s", ui.Plural(sessions, "session"), ui.Plural(projects, "project"), ui.Tokens(tokens), ui.Cost(cost, unpriced > 0)), width)
}

func (m Model) activityYears() ([]string, int) {
	var years []string
	for _, d := range m.overview.stats.Activity {
		if len(d.Day) == 10 && (len(years) == 0 || years[len(years)-1] != d.Day[:4]) {
			years = append(years, d.Day[:4])
		}
	}
	i := slices.Index(years, m.activityYear)
	if i < 0 {
		i = len(years) - 1
	}
	return years, i
}

func (m Model) overviewCalendar(width int, today time.Time) string {
	years, i := m.activityYears()
	if i < 0 {
		return ui.Faint("No dated activity.")
	}
	year, _ := strconv.Atoi(years[i])
	var days []charts.Day
	count := 0
	for _, d := range m.overview.stats.Activity {
		if strings.HasPrefix(d.Day, years[i]+"-") && d.UpdatedSessions > 0 {
			days = append(days, charts.Day{Day: d.Day, Sessions: d.UpdatedSessions})
			count += d.UpdatedSessions
		}
	}
	caption := ui.Plural(count, "session") + " last updated · " + ui.Plural(len(days), "active day")
	grid := m.canvas.Heatmap(imgHeatmap, days, width-4, year, today)
	title := "Sessions by day · " + years[i] + " · UTC"
	if width < 36 {
		title = years[i] + " · UTC"
	}
	return ui.Panel(title, grid+"\n"+ui.Faint(caption), width)
}

func (m Model) overviewTiles(st *query.Stats, width int, sessions, cost []float64) string {
	sparkW := max(6, width/12)
	tiles := []ui.Tile{
		{Label: "Sessions", Value: ui.Count(st.Sessions), Detail: ui.Plural(st.Messages, "message"), Spark: m.canvas.Sparkline(imgSparkSessions, sessions, sparkW)},
		{Label: "Projects", Value: ui.Count(st.Projects), Detail: ui.Plural(len(st.Agents), "agent")},
		{Label: "Tokens", Value: ui.Tokens(st.Tokens), Detail: ui.Plural(st.ToolCalls, "tool call")},
		{
			Label: "Known cost", Value: ui.Cost(st.CostUSD, st.UnpricedTokens > 0),
			Detail: ui.Cost(st.CostMonthUSD, st.CostMonthUnpricedTokens > 0) + " this month",
			Spark:  m.canvas.Sparkline(imgSparkCost, cost, sparkW),
		},
	}
	return ui.TileRow(tiles, width, 22)
}

func (m Model) overviewRecent(width int) string {
	inner := max(0, width-4)
	if len(m.overview.recent) == 0 {
		return ui.Panel("Latest sessions", ui.Faint("No sessions yet."), width)
	}
	var rows []string
	now := time.Now()
	wasActive := false
	for i, s := range m.overview.recent {
		active := !activeUntil(s.ModifiedAt, now).IsZero()
		if i > 0 {
			rows = append(rows, ui.Fg("edge").Render(strings.Repeat("─", inner)))
		}
		if active && !wasActive {
			rows = append(rows, ui.Fg("accent").Render(activeGroup)+"  "+ui.Faint("Last 2 min"))
		}
		if !active && wasActive {
			rows = append(rows, ui.Dim("Earlier"))
		}
		wasActive = active
		cost := ui.Cost(s.CostUSD, s.UnpricedTokens > 0)
		title := ui.OneLine(s.Title)
		if title == "" {
			title = ui.Faint("(untitled)")
		}
		if active {
			title = ui.Fg("accent").Render("● ") + title
		}
		if i == min(m.recentIndex, len(m.overview.recent)-1) {
			title = ui.Fg("accent").Render("▸ ") + title
		}
		strip := ""
		if inner >= 58 && len(s.RecentTools) > 0 {
			strip = activityStrip(s) + "  "
		}
		rows = append(rows, ui.AgentDot(s.Agent)+" "+ui.Fit(title, inner-3-ui.Width(cost)-ui.Width(strip))+" "+strip+ui.Ink(cost))
		meta := fmt.Sprintf("%s · %s tok", ui.Plural(s.Messages, "msg"), ui.Tokens(tokens(s.Tokens)))
		when := ui.When(s.ModifiedAt)
		path := ui.ClipPath(s.CWD, max(4, inner-2-ui.Width(when)-ui.Width(meta)-4))
		rows = append(rows, "  "+ui.Faint(ui.Fit(when+"  "+path, inner-2-ui.Width(meta))+meta))
	}
	return ui.Panel("Latest sessions", strings.Join(rows, "\n"), width)
}

func (m Model) overviewSide(st *query.Stats, width int) string {
	inner := max(0, width-4)
	var agents []string
	for _, a := range st.Agents {
		figures := fmt.Sprintf("%s sess  %s tok  %s", ui.Count(a.Sessions), ui.Tokens(a.Tokens),
			ui.Cost(a.CostUSD, a.UnpricedTokens > 0))
		agents = append(agents, ui.Fit(ui.AgentChip(a.Agent), inner-ui.Width(figures))+ui.Dim(figures))
	}
	if len(agents) == 0 {
		agents = []string{ui.Faint("No agents detected.")}
	}

	var kinds []ui.Bar
	for _, k := range st.ToolKinds {
		kinds = append(kinds, ui.Bar{Label: k.Kind, Value: float64(k.Count), Text: ui.Count(k.Count)})
	}

	var workspaces []ui.Bar
	for _, p := range m.overview.projects {
		if p.Group == "" || len(workspaces) == 8 {
			continue
		}
		workspaces = append(workspaces, ui.Bar{
			Label: ui.ClipPath(p.Group, inner/2), Value: p.CostUSD,
			Text: ui.Cost(p.CostUSD, p.HasUnpriced),
		})
	}

	var files []string
	for i, f := range st.RecentFiles {
		if i == 8 {
			break
		}
		kind := ui.Sanitize(strings.TrimPrefix(f.Kind, "file_"))
		files = append(files, ui.AgentDot(f.Agent)+" "+ui.Fit(ui.ClipPath(f.Path, inner-ui.Width(kind)-3), inner-ui.Width(kind)-3)+" "+ui.Faint(kind))
	}
	if len(files) == 0 {
		files = []string{ui.Faint("No file edits recorded.")}
	}

	return strings.Join([]string{
		ui.Panel("Agents", strings.Join(agents, "\n"), width),
		ui.Panel("Tool calls by kind", ui.KindBars(kinds, inner), width),
		ui.Panel("Workspaces by cost", ui.KindBars(workspaces, inner), width),
		ui.Panel("Recent file edits", strings.Join(files, "\n"), width),
	}, "\n")
}

func (m Model) recentKey(key string) (Model, tea.Cmd) {
	rows := m.overview.recent
	if m.hourly {
		if m.week == nil {
			return m, nil
		}
		rows = m.week.Recent
	}
	if len(rows) == 0 {
		return m, nil
	}
	i := min(m.recentIndex, len(rows)-1)
	if key == "t" || key == "enter" {
		s := rows[i]
		return m.openTrace(sessionRef{s.Agent, s.ID})
	}
	step := 1
	if key == "N" {
		step = -1
	}
	m.recentIndex = (i + step + len(rows)) % len(rows)
	lines := strings.Split(m.viewOverview(m.bodyWidth()), "\n")
	for j, line := range lines {
		if strings.Contains(line, "▸ ") {
			m.pageScroll = max(0, j-m.bodyHeight()/2)
			break
		}
	}
	return m, nil
}
