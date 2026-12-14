package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/charts"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The Overview page mirrors ui/src/pages/Overview.tsx: six stat tiles,
// the 52-week heatmap, latest sessions beside agents, tool kinds,
// workspaces by cost and recent file edits.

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
	return func() tea.Msg {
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

	sections := []string{
		ui.PageHeader("Overview", fmt.Sprintf("all time · %s across %s",
			ui.Plural(st.Sessions, "session"), ui.Plural(len(st.Agents), "agent")), width),
		m.overviewTiles(st, width, sessionsSeries, costSeries),
		ui.Fit(ui.Fg("accent").Render(" L  Live monitor     P  Projects     F  Search archive")+"    "+ui.Faint("enter  latest trace"), width),
		ui.Panel("Activity — sessions per UTC day, last 52 weeks",
			m.canvas.Heatmap(imgHeatmap, heatDays(st.Activity), width-4, today), width),
	}

	if width >= 120 {
		leftW := width * 3 / 5
		rightW := width - leftW - 1
		left, right := m.overviewRecent(leftW), m.overviewSide(st, rightW)
		sections = append(sections, lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right))
	} else {
		left, right := m.overviewRecent(width), m.overviewSide(st, width)
		sections = append(sections, left, right)
	}
	return strings.Join(sections, "\n")
}

func heatDays(activity []query.DayActivity) []charts.Day {
	out := make([]charts.Day, len(activity))
	for i, d := range activity {
		out[i] = charts.Day{Day: d.Day, Sessions: d.Sessions}
	}
	return out
}

func (m Model) overviewTiles(st *query.Stats, width int, sessions, cost []float64) string {
	perRow := 2
	switch {
	case width >= 6*24:
		perRow = 6
	case width >= 3*24:
		perRow = 3
	}
	tileW := width / perRow
	sparkW := max(6, tileW/3)
	tiles := []ui.Tile{
		{Label: "Sessions", Value: ui.Count(st.Sessions), Spark: m.canvas.Sparkline(imgSparkSessions, sessions, sparkW)},
		{
			Label: "Cost / month", Value: ui.Cost(st.CostMonthUSD, st.CostMonthUnpricedTokens > 0),
			Detail: ui.Cost(st.CostUSD, st.UnpricedTokens > 0) + " all time",
			Spark:  m.canvas.Sparkline(imgSparkCost, cost, sparkW),
		},
		{Label: "Tokens", Value: ui.Tokens(st.Tokens), Detail: ui.Count(st.Messages) + " messages"},
		{Label: "Commands", Value: ui.Count(st.Commands), Detail: ui.Count(st.ToolCalls) + " tool calls"},
		{Label: "Artifacts", Value: ui.Count(st.Artifacts)},
		{Label: "Scan findings", Value: ui.Count(st.ScanFindings), Warn: st.ScanFindings > 0},
	}
	var rows []string
	for i := 0; i < len(tiles); i += perRow {
		var row []string
		for j := i; j < min(i+perRow, len(tiles)); j++ {
			w := tileW
			if j == i+perRow-1 {
				w = width - tileW*(perRow-1) // the last tile takes the rounding
			}
			row = append(row, ui.StatTile(tiles[j], w))
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, row...))
	}
	return strings.Join(rows, "\n")
}

func (m Model) overviewRecent(width int) string {
	inner := max(0, width-4)
	if len(m.overview.recent) == 0 {
		return ui.Panel("Latest sessions", ui.Faint("No sessions yet."), width)
	}
	var rows []string
	for i, s := range m.overview.recent {
		if i > 0 {
			rows = append(rows, ui.Fg("edge").Render(strings.Repeat("─", inner)))
		}
		cost := ui.Cost(s.CostUSD, s.UnpricedTokens > 0)
		title := ui.OneLine(s.Title)
		if title == "" {
			title = ui.Faint("(untitled)")
		}
		strip := ""
		if inner >= 58 && len(s.RecentTools) > 0 {
			strip = activityStrip(s.RecentTools) + "  "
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

// overviewMaxScroll is how far the Overview page can scroll.
func (m Model) overviewMaxScroll() int {
	lines := strings.Count(m.viewOverview(m.bodyWidth()), "\n") + 1
	return max(0, lines-m.bodyHeight())
}
