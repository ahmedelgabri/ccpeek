package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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
	timeline []agentDays
}

// agentDays is one agent's daily cost, for the timeline.
type agentDays struct {
	agent string
	cost  map[string]float64 // UTC day → cost
}

func (m Model) loadUsage() tea.Cmd {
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
		// The timeline: each agent's daily cost, as the web chart fetches it.
		agents := []string{f.agent}
		if f.agent == "" {
			agents = nil
			if st, err := m.svc.Stats(m.ctx); err == nil {
				for _, a := range st.Agents {
					agents = append(agents, a.Agent)
				}
			}
		}
		for _, a := range agents {
			days, err := m.svc.Usage(m.ctx, query.UsageFilter{GroupBy: "day", Agent: a, Model: f.model, Since: f.since()})
			if err != nil {
				return errMsg{err}
			}
			cost := map[string]float64{}
			for _, d := range days {
				if d.CostUSD > 0 {
					cost[d.Group] = d.CostUSD
				}
			}
			if len(cost) > 0 {
				out.timeline = append(out.timeline, agentDays{agent: a, cost: cost})
			}
		}
		return out
	}
}

func (m Model) keyUsage(key string, mo motion) (Model, tea.Cmd) {
	var reload bool
	switch key {
	case "h", "[", "l", "]":
		at := 0
		for i, g := range usageGroups {
			if g == m.usage.group {
				at = i
			}
		}
		if key == "h" || key == "[" {
			at = (at + len(usageGroups) - 1) % len(usageGroups)
		} else {
			at = (at + 1) % len(usageGroups)
		}
		m.usage.group, reload = usageGroups[at], true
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
		m.pageScroll = 0
		return m, m.loadUsage()
	}
	switch mo {
	case toTop:
		m.pageScroll = 0
	case toBottom:
		m.pageScroll = 1 << 30
	default:
		m.pageScroll = max(0, min(m.pageScroll, m.usageMaxScroll())+mo.step(m.bodyHeight()))
	}
	return m, nil
}

func (m Model) usageMaxScroll() int {
	lines := strings.Count(m.viewUsage(m.bodyWidth()), "\n") + 1
	return max(0, lines-m.bodyHeight())
}

func (m Model) viewUsage(width int) string {
	f := m.usage
	total, incomplete := 0.0, false
	var reported, estimated float64
	var tokenCount int64
	if f.group == "blocks" {
		for _, b := range m.usageData.blocks {
			total += b.CostUSD
			reported += b.CostReportedUSD
			estimated += b.CostEstimatedUSD
			tokenCount += tokens(b.Tokens)
			incomplete = incomplete || b.UnpricedTokens > 0
		}
	} else {
		for _, r := range m.usageData.rows {
			total += r.CostUSD
			reported += r.CostReportedUSD
			estimated += r.CostEstimatedUSD
			tokenCount += tokens(r.Tokens)
			incomplete = incomplete || r.HasUnpriced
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
	inner := max(1, width-4)
	if f.group != "blocks" {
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
	sections = append(sections, ui.Panel(label, m.groupBar()+"\n"+table, width))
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

func (m Model) groupBar() string {
	var parts []string
	for _, g := range usageGroups {
		if g == m.usage.group {
			parts = append(parts, ui.Fg("accent").Bold(true).Render("▸ "+g))
		} else {
			parts = append(parts, "  "+ui.Dim(g))
		}
	}
	return strings.Join(parts, " ") + "  " + ui.Faint("(h/l)")
}

// timeline is the daily cost stacked by agent, oldest day first.
func (m Model) timeline(width int) string {
	data := m.usageData.timeline
	if len(data) == 0 {
		return ui.Faint("No cost recorded in this range.")
	}
	first, last := "", time.Now().UTC().Format("2006-01-02")
	for _, a := range data {
		for d := range a.cost {
			if first == "" || d < first {
				first = d
			}
		}
	}
	if s := m.usage.since(); s != "" && s < first {
		first = s
	}
	start, errStart := time.Parse("2006-01-02", first)
	end, errEnd := time.Parse("2006-01-02", last)
	if errStart != nil || errEnd != nil || end.Before(start) {
		return ui.Faint("No cost recorded in this range.")
	}
	n := int(end.Sub(start).Hours()/24) + 1
	if n <= 0 {
		return ui.Faint("No cost recorded in this range.")
	}
	var series []charts.Series
	var legend []string
	for _, a := range data {
		values := make([]float64, n)
		for i := range n {
			values[i] = a.cost[start.AddDate(0, 0, i).Format("2006-01-02")]
		}
		token := theme.Agent(a.agent)
		series = append(series, charts.Series{Name: a.agent, Token: token, Values: values})
		legend = append(legend, ui.AgentDot(a.agent)+" "+ui.Dim(a.agent))
	}
	top := 0.0
	for i := range n {
		day := 0.0
		for _, s := range series {
			day += s.Values[i]
		}
		top = max(top, day)
	}
	chart := m.canvas.StackedBars(imgTimeline, series, n, width, 10)
	chartW := lipgloss.Width(strings.SplitN(chart, "\n", 2)[0])
	axis := ui.Faint(ui.Fit(first, chartW-len(last)) + last)
	return strings.Join(legend, "   ") + "   " + ui.Faint("max "+ui.Cost(top, false)+"/day") + "\n" + chart + "\n" + axis
}

// usageTable is the grouped table: the web page's columns, with the
// cost split as a reported/estimated bar.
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
	for _, r := range rows {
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
		lines = append(lines, ui.Fit(group, groupW)+" "+
			ui.Dim(fmt.Sprintf("%*s %*s %*s", numW, ui.Count(int(r.Sessions)), numW, ui.Tokens(tokens(r.Tokens)), numW, ui.Tokens(r.Tokens.CacheRead)))+" "+
			ui.Ink(fmt.Sprintf("%*s", numW, ui.Cost(r.CostUSD, r.HasUnpriced)))+"  "+split)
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
