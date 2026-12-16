package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/charts"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The Usage page mirrors ui/src/pages/Usage.tsx: filters, the daily cost
// timeline stacked by agent, and usage grouped by day, model, project or
// agent — or the rolling 5-hour windows.

const imgTimeline uint32 = 0xcc0301

var usageGroups = []string{"day", "model", "project", "agent", "blocks"}

type usageFilter struct {
	agent, model string
	days         dateRange
	group        string
}

func (f usageFilter) since() string { return f.days.since() }

type usageMsg struct {
	filter   usageFilter
	rows     []query.UsageRow
	blocks   []query.BlockRow
	timeline []charts.DailySeries
}

func (m Model) loadUsage() tea.Cmd {
	return m.loadUsageWithTimeline(nil)
}

func (m Model) loadUsageWithTimeline(cachedTimeline []charts.DailySeries) tea.Cmd {
	f := m.usage
	return func() tea.Msg {
		out := usageMsg{filter: f}
		if f.group == "blocks" {
			blocks, err := m.svc.Blocks(m.ctx, f.agent, 36)
			if err != nil {
				return errMsg{err}
			}
			out.blocks = blocks
			return out
		}
		rows, err := m.svc.Usage(m.ctx, query.UsageFilter{GroupBy: f.group, Agent: f.agent, Model: f.model, Since: f.since()})
		if err != nil {
			return errMsg{err}
		}
		out.rows = rows
		if cachedTimeline != nil {
			out.timeline = cachedTimeline
			return out
		}
		// The timeline: each active agent's daily cost, as the web chart fetches it.
		var agents []string
		if f.agent != "" {
			agents = []string{f.agent}
		} else {
			agentRows := rows
			if f.group != "agent" {
				agentRows, err = m.svc.Usage(m.ctx, query.UsageFilter{GroupBy: "agent", Model: f.model, Since: f.since()})
				if err != nil {
					return errMsg{err}
				}
			}
			for _, a := range agentRows {
				if a.Group != "" {
					agents = append(agents, a.Group)
				}
			}
		}
		for _, a := range agents {
			days, err := m.svc.Usage(m.ctx, query.UsageFilter{GroupBy: "day", Agent: a, Model: f.model, Since: f.since()})
			if err != nil {
				return errMsg{err}
			}
			if len(days) == 0 {
				continue
			}
			series := charts.DailySeries{
				Style: charts.Series{Name: a, Token: theme.Agent(a)},
				ByDay: make(map[string]float64, len(days)),
			}
			for _, d := range days {
				series.ByDay[d.Group] = d.CostUSD
				series.Incomplete = series.Incomplete || d.HasUnpriced
			}
			out.timeline = append(out.timeline, series)
		}
		return out
	}
}

func (m Model) keyUsage(key string, mo motion) (Model, tea.Cmd) {
	rows := m.usageData.rows
	if len(rows) > 0 && m.usageData.filter == m.usage {
		i := min(m.usageIndex, len(rows)-1)
		switch key {
		case "n", "N":
			delta := 1
			if key == "N" {
				delta = -1
			}
			m.usageIndex = (i + delta + len(rows)) % len(rows)
			m.pageScroll = max(0, m.pageBottom(m.viewUsage)-(len(rows)-1-m.usageIndex)*2)
			return m, nil
		case "enter":
			group := rows[i].Group
			if group == "" {
				return m, nil
			}
			f := sessionFilter{agent: m.usage.agent, model: m.usage.model, subagents: true}
			if since := m.usage.since(); since != "" {
				f.during = since + ".." + time.Now().UTC().Format(time.DateOnly)
			}
			switch m.usage.group {
			case "day":
				f.during = group
			case "agent":
				f.agent = group
			case "model":
				f.model = group
			case "project":
				f.project = group
			}
			m.sessFilter = f
			m.cursor, m.sessScroll = 0, 0
			m.dirtySessions = true
			return m.enterPage(viewSessions)
		}
	}
	var reload, keepTimeline bool
	switch key {
	case "h", "[", "l", "]":
		prev := m.usage
		m.usage.group, reload = stepIn(usageGroups, m.usage.group, key == "l" || key == "]"), true
		keepTimeline = m.usage.group != "blocks" &&
			m.usageData.filter.group != "blocks" &&
			m.usageData.filter.agent == prev.agent &&
			m.usageData.filter.model == prev.model &&
			m.usageData.filter.days == prev.days &&
			m.usageData.timeline != nil
	case "a":
		m.usage.agent, reload = cycle(m.agentNames(), m.usage.agent), true
	case "m":
		m.usage.model, reload = cycle(m.models, m.usage.model), true
	case "d":
		m.usage.days, reload = m.usage.days.next(), true
	case "x":
		m.usage, reload = usageFilter{group: m.usage.group}, true
	}
	if reload {
		m.usageIndex = 0
		m.pageScroll = 0
		if keepTimeline {
			return m, m.loadUsageWithTimeline(m.usageData.timeline)
		}
		return m, m.loadUsage()
	}
	m.scrollPage(mo, m.viewUsage)
	return m, nil
}

func (m Model) viewUsage(width int) string {
	f := m.usage
	total, incomplete := 0.0, false
	var reported, estimated float64
	var tokenCount, unpriced int64
	unknown := false
	if f.group == "blocks" {
		for _, b := range m.usageData.blocks {
			total += b.CostUSD
			reported += b.CostReportedUSD
			estimated += b.CostEstimatedUSD
			tokenCount += tokens(b.Tokens)
			incomplete = incomplete || b.UnpricedTokens > 0
			unpriced += b.UnpricedTokens
		}
	} else {
		for _, r := range m.usageData.rows {
			total += r.CostUSD
			reported += r.CostReportedUSD
			estimated += r.CostEstimatedUSD
			tokenCount += tokens(r.Tokens)
			incomplete = incomplete || r.HasUnpriced
			if r.UnpricedTokenTypes != nil {
				unpriced += tokens(*r.UnpricedTokenTypes)
			} else if r.HasUnpriced {
				unknown = true
			}
		}
	}
	scope := "over the current filters"
	if f.group == "blocks" {
		scope = "across shown windows"
	}
	sections := []string{
		ui.PageHeader("Usage", ui.Cost(total, incomplete)+" "+scope, width),
		m.usageFilterBar(width),
		ui.Fit(ui.Ink(ui.Tokens(tokenCount)+" tokens  ")+ui.Fg("accent").Render(fmt.Sprintf("■ Reported $%.4f", reported))+ui.Fg("tool-read").Render(fmt.Sprintf("   ■ Estimated $%.4f", estimated)), width),
	}
	if incomplete {
		note := fmt.Sprintf("%d unpriced tokens", unpriced)
		if unknown {
			note = "Unpriced token count unavailable"
		}
		sections = append(sections, ui.Fit(ui.Fg("warn").Render(note), width))
	}
	inner := max(1, width-4)
	if f.group != "blocks" {
		if rows := m.usageData.rows; m.bodyHeight() < 20 && len(rows) > 0 {
			row := rows[min(m.usageIndex, len(rows)-1)]
			sections = append(sections, ui.Fit(ui.Fg("accent").Render("▸ "+ui.OneLine(row.Group))+"  "+ui.Cost(row.CostUSD, row.HasUnpriced), width),
				usageSplit(row, width))
		}
		sections = append(sections, ui.Panel("Daily cost by agent", m.timeline(inner), width))
	}
	label := "Grouped by " + f.group
	if f.group == "blocks" {
		label = "Rolling 5-hour windows"
	}
	table := m.usageTable(inner)
	if f.group == "blocks" {
		table = m.blocksTable(inner)
	}
	sections = append(sections, ui.Panel(label, m.groupBar(inner)+"\n"+table, width))
	return strings.Join(sections, "\n")
}

func (m Model) usageFilterBar(width int) string {
	val := func(s, all string) string {
		if s == "" {
			return ui.Faint(all)
		}
		return ui.Ink(s)
	}
	rng := m.usage.days.label()
	parts := []string{
		ui.Dim("a:") + val(m.usage.agent, "agents"),
		ui.Dim("m:") + val(m.usage.model, "models"),
		ui.Dim("d:") + ui.Ink(rng),
		ui.Dim("x:") + ui.Faint("clear"),
	}
	return ui.Fit(strings.Join(parts, "   "), width)
}

func (m Model) groupBar(width int) string {
	var tabs []ui.Tab
	for _, g := range usageGroups {
		tabs = append(tabs, ui.Tab{Label: g, Active: g == m.usage.group})
	}
	return reportTabs(tabs, width)
}

// timeline is the daily cost stacked by agent, oldest day first.
func (m Model) timeline(width int) string {
	rows := max(1, min(9, m.bodyHeight()-18))
	chart := m.canvas.DailyBars(imgTimeline, m.usageData.timeline, m.usage.since(), width, rows,
		func(peak float64) string { return ui.Cost(peak, false) })
	if chart == "" {
		return ui.Faint("No cost recorded in this range.")
	}
	return chart
}

// usageTable is the grouped table: the web page's columns, with the
// cost split as a reported/estimated bar.
func usageSplit(r query.UsageRow, width int) string {
	return ui.Fit(ui.Faint("  Reported $"+r.CostReportedUSDExact+" · Estimated $"+r.CostEstimatedUSDExact), width)
}

func (m Model) usageTable(width int) string {
	rows := m.usageData.rows
	if len(rows) == 0 {
		return ui.Faint("No usage in this range.")
	}
	const numW = 10
	splitW := max(8, width/5)
	groupW := max(10, width-4*numW-splitW-5)
	head := ui.Microlabel(ui.Fit(m.usage.group, groupW)) + " " +
		ui.Microlabel(fmt.Sprintf("%*s %*s %*s %*s", numW, "sessions", numW, "tokens", numW, "cache rd", numW, "cost")) + "  " +
		ui.Microlabel("cost split")
	lines := []string{head, ui.Fg("edge").Render(strings.Repeat("─", width))}
	maxCost := 0.0
	for _, r := range rows {
		maxCost = max(maxCost, r.CostUSD)
	}
	reported := ui.Fg("accent")
	estimated := ui.Fg("tool-read")
	for i, r := range rows {
		group := ui.Sanitize(r.Group)
		switch {
		case group == "":
			group = ui.Faint("(none)")
		case m.usage.group == "project":
			group = ui.ClipPath(r.Group, groupW)
		case m.usage.group == "agent":
			group = ui.AgentChip(group)
		}
		// As on the web table: the bar's length is the row's share of the
		// largest cost, and the reported/estimated split sits inside it.
		split := ""
		if r.CostUSD > 0 && maxCost > 0 {
			cells := max(1, min(splitW, int(r.CostUSD/maxCost*float64(splitW)+0.5)))
			rep := max(0, min(cells, int(r.CostReportedUSD/r.CostUSD*float64(cells)+0.5)))
			split = reported.Render(strings.Repeat("█", rep)) + estimated.Render(strings.Repeat("█", cells-rep))
		}
		if i == min(m.usageIndex, len(rows)-1) {
			group = ui.Fg("accent").Render("▸ ") + group
		}
		lines = append(lines, ui.Fit(group, groupW)+" "+
			ui.Dim(fmt.Sprintf("%*s %*s %*s", numW, ui.Count(int(r.Sessions)), numW, ui.Tokens(tokens(r.Tokens)), numW, ui.Tokens(r.Tokens.CacheRead)))+" "+
			ui.Ink(fmt.Sprintf("%*s", numW, ui.Cost(r.CostUSD, r.HasUnpriced)))+"  "+split)
		lines = append(lines, usageSplit(r, width))
	}
	lines = append(lines, "", reported.Render("■")+ui.Faint(" reported  ")+estimated.Render("■")+ui.Faint(" estimated"))
	return strings.Join(lines, "\n")
}

func (m Model) blocksTable(width int) string {
	blocks := m.usageData.blocks
	if len(blocks) == 0 {
		return ui.Faint("No usage in any recent 5-hour window.")
	}
	const numW = 10
	shareW := max(8, width-24-3*numW-4)
	lines := []string{
		ui.Microlabel(ui.Fit("window", 24)) + " " + ui.Microlabel(fmt.Sprintf("%*s %*s %*s", numW, "sessions", numW, "tokens", numW, "cost")) + "  " + ui.Microlabel("token share"),
		ui.Fg("edge").Render(strings.Repeat("─", width)),
	}
	topTokens := int64(1)
	for _, b := range blocks {
		topTokens = max(topTokens, tokens(b.Tokens))
	}
	for _, b := range blocks {
		start, _ := time.Parse(time.RFC3339, b.Start)
		end, _ := time.Parse(time.RFC3339, b.End)
		window := start.Local().Format("2006-01-02 15:04") + "–" + end.Local().Format("15:04")
		if b.Active {
			window = ui.Fg("ok").Render("● ") + window
		} else {
			window = "  " + window
		}
		share := strings.Repeat("█", int(float64(tokens(b.Tokens))/float64(topTokens)*float64(shareW)))
		lines = append(lines, ui.Fit(window, 24)+" "+
			ui.Dim(fmt.Sprintf("%*s %*s", numW, ui.Count(int(b.Sessions)), numW, ui.Tokens(tokens(b.Tokens))))+" "+
			ui.Ink(fmt.Sprintf("%*s", numW, ui.Cost(b.CostUSD, b.UnpricedTokens > 0)))+"  "+ui.Fg("accent").Render(share))
	}
	return strings.Join(lines, "\n")
}
