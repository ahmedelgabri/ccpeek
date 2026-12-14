package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/charts"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The Insights page mirrors ui/src/pages/Insights.tsx: seven tabs over
// session events, tool statistics, file churn and reasoning effort.

const imgEffort uint32 = 0xcc0401

var insightTabs = []string{"errors", "prs", "timing", "compaction", "hooks", "changes", "effort"}

var insightTabLabel = map[string]string{
	"errors": "errors", "prs": "pull requests", "timing": "timing", "compaction": "compaction",
	"hooks": "hooks", "changes": "changes", "effort": "effort",
}

// errorKinds is the web page's ERROR_KINDS.
const errorKinds = "api_error,aborted,tool_denied"

type errorCell struct{ kind, class, day string }
type insightsFilter struct {
	cell  errorCell
	agent string
	days  dateRange
	tab   string
}

// insightsMsg is one tab's data; only the fields its tab reads are set.
type insightsMsg struct {
	cells       []query.EventStat
	filter      insightsFilter
	stats       []query.EventStat // errors: by label; timing: by agent; hooks: by label
	statsDetail []query.EventStat // hooks: by command
	tools       []query.ToolStat
	events      []query.EventRow
	changes     []query.ChangeRow // by agent
	files       []query.ChangeRow // by file
	effort      []query.EffortRow // by level
	effortDays  []query.EffortRow // by day
}

func (m Model) loadInsights() tea.Cmd {
	f := m.insights
	return func() tea.Msg {
		out := insightsMsg{filter: f}
		since := f.days.since()
		stats := func(kind, group string) ([]query.EventStat, error) {
			return m.svc.EventStats(m.ctx, query.EventStatsFilter{Kind: kind, GroupBy: group, Agent: f.agent, Since: since})
		}
		events := func(kind, status, sort string, limit int) ([]query.EventRow, error) {
			return m.svc.Events(m.ctx, query.EventsFilter{Kind: kind, Status: status, Sort: sort, Agent: f.agent, Since: since, Limit: limit})
		}
		var err error
		switch f.tab {
		case "errors":
			if out.stats, err = stats(errorKinds, "label"); err == nil {
				if out.tools, err = m.svc.ToolStats(m.ctx, query.ToolStatsFilter{Agent: f.agent, Since: since, Limit: 1000}); err == nil {
					if out.cells, err = stats(errorKinds, "class-day"); err == nil {
						filter := query.EventsFilter{Kind: errorKinds, Agent: f.agent, Since: since, Limit: 100}
						if c := f.cell; c.day != "" {
							filter.Kind = c.kind
							filter.Class = c.class
							filter.Since = c.day
							filter.Until = c.day
						}
						out.events, err = m.svc.Events(m.ctx, filter)
					}
				}
			}
		case "prs":
			out.events, err = events("pr_link", "", "", 1000)
		case "timing":
			if out.stats, err = stats("turn", "agent"); err == nil {
				if out.tools, err = m.svc.ToolStats(m.ctx, query.ToolStatsFilter{Agent: f.agent, Since: since, Sort: "total", Limit: 15}); err == nil {
					out.events, err = events("turn", "", "duration", 20)
				}
			}
		case "compaction":
			out.events, err = events("compaction", "", "", 1000)
		case "hooks":
			if out.stats, err = stats("hook", "label"); err == nil {
				if out.statsDetail, err = stats("hook", "detail"); err == nil {
					out.events, err = events("hook", "error,blocked", "", 100)
				}
			}
		case "changes":
			if out.changes, err = m.svc.Changes(m.ctx, query.ChangesFilter{GroupBy: "agent", Agent: f.agent, Since: since}); err == nil {
				out.files, err = m.svc.Changes(m.ctx, query.ChangesFilter{GroupBy: "file", Agent: f.agent, Since: since, Limit: 50})
			}
		case "effort":
			if out.effort, err = m.svc.Effort(m.ctx, query.EffortFilter{GroupBy: "level", Agent: f.agent, Since: since}); err == nil {
				out.effortDays, err = m.svc.Effort(m.ctx, query.EffortFilter{GroupBy: "day", Agent: f.agent, Since: since})
			}
		}
		if err != nil {
			return errMsg{err}
		}
		return out
	}
}

func (m Model) keyInsights(key string, mo motion) (Model, tea.Cmd) {
	events := m.insightsData.events
	if key == "e" || m.inspectEvents && key == "esc" {
		m.inspectEvents = !m.inspectEvents && len(events) > 0
		m.eventList = cursorList{}
		m.pageScroll = 0
		return m, nil
	}
	if m.inspectEvents && len(events) > 0 {
		m.eventList.move(mo, len(events), m.archivePage())
		if key == "enter" {
			e := events[m.eventList.cursor]
			return m.openAt(sessionRef{e.Agent, e.SessionID}, &e.MessageSeq)
		}
		if mo != noMotion {
			return m, nil
		}
	}
	reload := true
	switch key {
	case "c", "C":
		if m.insights.tab != "errors" {
			return m, nil
		}
		cells := []errorCell{{}}
		idx := 0
		for _, s := range m.insightsData.cells {
			if s.Day == "" {
				continue
			}
			cell := errorCell{s.Kind, s.Group, s.Day}
			if cell == m.insights.cell {
				idx = len(cells)
			}
			cells = append(cells, cell)
		}
		step := 1
		if key == "C" {
			step = -1
		}
		m.insights.cell = cells[(idx+step+len(cells))%len(cells)]
	case "h", "[", "l", "]":
		m.insights.tab = stepIn(insightTabs, m.insights.tab, key == "l" || key == "]")
	case "a":
		m.insights.agent = cycle(m.agentNames(), m.insights.agent)
	case "d":
		m.insights.days = m.insights.days.next()
	case "x":
		m.insights = insightsFilter{tab: m.insights.tab}
	default:
		reload = false
	}
	if reload {
		if key != "c" && key != "C" {
			m.insights.cell = errorCell{}
		}
		m.inspectEvents = false
		m.pageScroll = 0
		return m, m.loadInsights()
	}
	m.pageScroll = scrollPage(m.pageScroll, mo, m.bodyHeight(), m.viewInsights(m.bodyWidth()))
	return m, nil
}

// stepIn moves to the next (or previous) entry of a list, wrapping.
func stepIn(list []string, current string, forward bool) string {
	at := 0
	for i, s := range list {
		if s == current {
			at = i
		}
	}
	if forward {
		return list[(at+1)%len(list)]
	}
	return list[(at+len(list)-1)%len(list)]
}

// scrollPage applies a motion to a scrolling page whose content is page.
func scrollPage(scroll int, mo motion, height int, page string) int {
	bottom := max(0, strings.Count(page, "\n")+1-height)
	switch mo {
	case toTop:
		return 0
	case toBottom:
		return bottom
	}
	return max(0, min(bottom, scroll+mo.step(height)))
}

func (m Model) viewInsights(width int) string {
	f := m.insights
	var tabs []string
	for _, t := range insightTabs {
		if t == f.tab {
			tabs = append(tabs, ui.Fg("accent").Bold(true).Render("▸"+insightTabLabel[t]))
		} else {
			tabs = append(tabs, " "+ui.Dim(insightTabLabel[t]))
		}
	}
	agent := ui.Faint("agents")
	if f.agent != "" {
		agent = ui.Ink(f.agent)
	}
	sections := []string{
		ui.PageHeader("Insights", "", width),
		ui.Fit(ui.Dim("a:")+agent+"   "+ui.Dim("d:")+ui.Ink(f.days.label())+"   "+ui.Dim("x:")+ui.Faint("clear"), width),
		ui.Fit(strings.Join(tabs, " ")+"  "+ui.Faint("(h/l)"), width),
		ui.Fg("edge").Render(strings.Repeat("─", width)),
	}
	d := m.insightsData
	if d.filter != f {
		return strings.Join(append(sections, ui.Faint("Loading…")), "\n")
	}
	if m.inspectEvents && len(d.events) > 0 {
		var rows [][]string
		w := width
		if width >= 90 {
			w /= 2
		}
		for _, e := range d.events {
			label := strings.Join(nonEmpty(e.Kind, e.Label, e.Status), " · ")
			rows = append(rows, []string{ui.Fit(ui.AgentDot(e.Agent)+" "+ui.OneLine(label)+" "+ui.Dim(ui.When(e.At)), w-1)})
		}
		i := min(m.eventList.cursor, len(d.events)-1)
		e := d.events[i]
		preview := []string{ui.Fg("accent").Render(fmt.Sprintf("Occurrences · %d / %d", i+1, len(rows))), ui.Ink(ui.OneLine(e.SessionTitle)), ui.Dim(ui.OneLine(e.Agent) + " · " + ui.When(e.At) + fmt.Sprintf(" · #%d", e.MessageSeq)), "", ui.OneLine(e.Detail)}
		if e.DurationMs > 0 {
			preview = append(preview, ui.Duration(float64(e.DurationMs)))
		}
		return strings.Join(append(sections, splitPreview(width, m.eventList.window(rows, m.archivePage()), preview)), "\n")
	}
	inner := max(1, width-4)
	switch f.tab {
	case "errors":
		sections = append(sections, m.insightsErrors(d, width, inner, m.bodyHeight()-len(sections))...)
	case "prs":
		sections = append(sections, insightsPRs(d.events, width, inner))
	case "timing":
		sections = append(sections, insightsTiming(d, width, inner)...)
	case "compaction":
		sections = append(sections, insightsCompaction(d.events, width, inner)...)
	case "hooks":
		sections = append(sections, insightsHooks(d, width, inner)...)
	case "changes":
		sections = append(sections, insightsChanges(d, width, inner)...)
	case "effort":
		sections = append(sections, m.insightsEffort(d, width, inner)...)
	}
	return strings.Join(sections, "\n")
}

func total(stats []query.EventStat, kind string) int {
	n := 0
	for _, s := range stats {
		if s.Kind == kind {
			n += s.Count
		}
	}
	return n
}

func statBars(stats []query.EventStat, kind string, value func(query.EventStat) float64, text func(query.EventStat) string) []ui.Bar {
	var bars []ui.Bar
	for _, s := range stats {
		if kind != "" && s.Kind != kind {
			continue
		}
		label := s.Group
		if label == "" {
			label = "(none)"
		}
		bars = append(bars, ui.Bar{Label: label, Value: value(s), Text: text(s)})
	}
	return bars
}

func countOf(s query.EventStat) float64  { return float64(s.Count) }
func countText(s query.EventStat) string { return ui.Count(s.Count) }

// sideBySide puts two panels next to each other when they fit, as the
// web page's two-column grids do, and stacks them otherwise.
func sideBySide(width int, a, b func(int) string) []string {
	if width >= 100 {
		left := width / 2
		return []string{lipgloss.JoinHorizontal(lipgloss.Top, a(left), b(width-left))}
	}
	return []string{a(width), b(width)}
}

func panelBars(label string, bars []ui.Bar, empty string) func(int) string {
	return func(w int) string {
		body := ui.Faint(empty)
		if len(bars) > 0 {
			body = ui.KindBars(bars, w-4)
		}
		return ui.Panel(label, body, w)
	}
}

func (m Model) insightsErrors(d insightsMsg, width, inner, height int) []string {
	calls, failed := 0, 0
	var failing [][]string
	for _, t := range d.tools {
		calls += t.Calls
		failed += t.Errors
		if t.Errors > 0 && len(failing) < 15 {
			failing = append(failing, []string{
				ui.Ink(t.Name), ui.Dim(ui.Count(t.Calls)), ui.Fg("warn").Render(ui.Count(t.Errors)),
				ui.Dim(fmt.Sprintf("%.1f%%", float64(t.Errors)/float64(t.Calls)*100)), ui.Faint(ui.Count(t.Sessions)),
			})
		}
	}
	rate, rateDetail := "—", ""
	if calls > 0 {
		rate = fmt.Sprintf("%.1f%%", float64(failed)/float64(calls)*100)
		rateDetail = fmt.Sprintf("%s of %s calls", ui.Count(failed), ui.Count(calls))
	}
	apiErrors := total(d.stats, "api_error")
	out := []string{ui.TileRow([]ui.Tile{
		{Label: "API errors", Value: ui.Count(apiErrors), Warn: apiErrors > 0},
		{Label: "Aborted turns", Value: ui.Count(total(d.stats, "aborted"))},
		{Label: "Refused tool calls", Value: ui.Count(total(d.stats, "tool_denied"))},
		{Label: "Tool failure rate", Value: rate, Detail: rateDetail},
	}, width, 27)}
	if len(d.cells) > 0 {
		w := width
		if width >= 100 {
			w = width * 3 / 5
		}
		grid := errorGrid(d, w, w-4, height)
		if w < width {
			grid = lipgloss.JoinHorizontal(lipgloss.Top, grid, eventPanel("Latest matches", d.events[:min(len(d.events), 5)], "No errors in this range.", width-w, width-w-4))
		}
		out = append(out, grid)
		// Cycling cells resets the scroll position. Keep the grid in view.
		if lipgloss.Height(out[0])+lipgloss.Height(grid) > height {
			out[0], out[1] = out[1], out[0]
		}
	}
	out = append(out, sideBySide(width,
		panelBars("API errors by class", statBars(d.stats, "api_error", countOf, countText), "No API errors in this range."),
		panelBars("Refused tool calls by reason", statBars(d.stats, "tool_denied", countOf, countText), "No refused tool calls in this range."))...)
	body := ui.Faint("No failed tool calls in this range.")
	if len(failing) > 0 {
		body = ui.Table([]ui.Col{
			{Label: "tool"},
			{Label: "calls", Width: 8, Right: true},
			{Label: "failed", Width: 8, Right: true},
			{Label: "rate", Width: 7, Right: true},
			{Label: "sessions", Width: 8, Right: true},
		}, failing, inner)
	}
	out = append(out, ui.Panel("Tools that fail most", body, width))
	if len(d.cells) > 0 && width >= 100 && len(d.events) <= 5 {
		return out
	}
	return append(out, eventPanel("Recent", d.events, "No errors in this range.", width, inner))
}

func errorGrid(d insightsMsg, width, inner, height int) string {
	var days, labels []string
	counts := map[string]map[string]int{}
	peak := 1
	current := d.filter.cell
	selected := 0
	info := "All classes · c/C select · e occurrences"
	for _, s := range d.cells {
		if s.Day == "" {
			continue
		}
		if len(days) == 0 || days[len(days)-1] != s.Day {
			days = append(days, s.Day)
		}
		name := ui.OneLine(s.Kind + " · " + s.Group)
		if counts[name] == nil {
			labels = append(labels, name)
			counts[name] = map[string]int{}
		}
		counts[name][s.Day] = s.Count
		peak = max(peak, s.Count)
		if current == (errorCell{s.Kind, s.Group, s.Day}) {
			selected = len(days) - 1
			info = fmt.Sprintf("%s · %s · %s · %s · %s", s.Day, name, ui.Plural(s.Count, "event"), ui.Plural(s.Sessions, "session"), ui.Plural(s.Projects, "project"))
		}
	}
	n := max(1, (inner-max(10, inner/3))/7)
	start := max(0, selected-n+1)
	days = days[start:min(start+n, len(days))]
	nameWidth := max(1, inner-7*len(days))
	header := ui.Fit("Class · UTC", nameWidth)
	for _, day := range days {
		header += ui.Fit(day[5:], 7)
	}
	lines := []string{ui.Fit(info, inner), ui.Dim(header)}
	selectedLabel := ui.OneLine(current.kind + " · " + current.class)
	// Pin the active class below the header when the panel itself is too tall.
	pin := len(labels)+len(lines)+4 > height && current.day != ""
	var rest []string
	for _, label := range labels {
		name := label
		if ui.Width(name) > nameWidth {
			kind, group, _ := strings.Cut(name, " · ")
			name = group + " · " + kind
		}
		line := ui.Fit(name, nameWidth)
		for _, day := range days {
			v := ui.Faint("·")
			if count := counts[label][day]; count > 0 {
				v = ui.Fg("warn").Render(string([]rune("▁▂▃▄▅▆▇█")[(count*8-1)/peak]) + " " + ui.Count(count))
			}
			if day == current.day && label == selectedLabel {
				v = ui.Fg("accent").Render("▸" + ui.Count(counts[label][day]))
			}
			line += ui.Fit(v, 7)
		}
		if pin && label == selectedLabel {
			lines = append(lines, line)
		} else {
			rest = append(rest, line)
		}
	}
	return ui.Panel("Errors by class · active days", strings.Join(append(lines, rest...), "\n"), width)
}
func eventPanel(label string, events []query.EventRow, empty string, width, inner int) string {
	body := ui.Faint(empty)
	if len(events) > 0 {
		body = strings.Join(eventLines(events, inner), "\n")
	}
	return ui.Panel(label, body, width)
}

func insightsPRs(events []query.EventRow, width, inner int) string {
	type pr struct {
		url, repo, last string
		number          int
		sessions        []query.EventRow
	}
	var order []string
	by := map[string]*pr{}
	for _, e := range events {
		if e.Detail == "" {
			continue
		}
		p, ok := by[e.Detail]
		if !ok {
			p = &pr{url: e.Detail, repo: e.Label, last: e.At}
			var payload struct {
				Number *int `json:"number"`
			}
			if json.Unmarshal(e.Payload, &payload) == nil && payload.Number != nil {
				p.number = *payload.Number
			}
			by[e.Detail] = p
			order = append(order, e.Detail)
		}
		seen := false
		for _, s := range p.sessions {
			seen = seen || s.SessionID == e.SessionID
		}
		if !seen {
			p.sessions = append(p.sessions, e)
		}
	}
	if len(order) == 0 {
		return ui.Panel("0 pull requests", ui.Faint("No pull requests linked in this range."), width)
	}
	var lines []string
	for _, u := range order {
		p := by[u]
		name := p.repo
		if p.number > 0 {
			name += fmt.Sprintf("#%d", p.number)
		}
		var sessions []string
		for _, s := range p.sessions {
			title := ui.OneLine(s.SessionTitle)
			if title == "" && len(s.SessionID) >= 8 {
				title = s.SessionID[:8]
			}
			sessions = append(sessions, ui.AgentDot(s.Agent)+" "+ui.Dim(ui.Truncate(title, 30)))
		}
		lines = append(lines, ui.Fit(ui.Faint(ui.Fit(ui.When(p.last), 17))+ui.Fg("accent").Render(name)+"  "+strings.Join(sessions, "  "), inner))
	}
	return ui.Panel(ui.Plural(len(order), "pull request"), strings.Join(lines, "\n"), width)
}

func insightsTiming(d insightsMsg, width, inner int) []string {
	turns, totalMs, maxMs := 0, int64(0), int64(0)
	for _, a := range d.stats {
		turns += a.Count
		totalMs += a.TotalMs
		maxMs = max(maxMs, a.MaxMs)
	}
	avg, longest := "—", "—"
	if turns > 0 {
		avg = ui.Duration(float64(totalMs) / float64(turns))
	}
	if maxMs > 0 {
		longest = ui.Duration(float64(maxMs))
	}
	out := []string{ui.TileRow([]ui.Tile{
		{Label: "Timed turns", Value: ui.Count(turns)},
		{Label: "Average turn", Value: avg},
		{Label: "Longest turn", Value: longest},
		{Label: "Time in turns", Value: ui.Duration(float64(totalMs))},
	}, width, 18)}
	out = append(out, panelBars("Average turn by agent",
		statBars(d.stats, "", func(s query.EventStat) float64 { return s.AvgMs }, func(s query.EventStat) string { return ui.Duration(s.AvgMs) }),
		"No timed turns in this range.")(width))
	var rows [][]string
	for _, t := range d.tools {
		if t.Timed == 0 {
			continue
		}
		rows = append(rows, []string{
			ui.Ink(t.Name), ui.Dim(ui.Count(t.Timed)) + ui.Faint(" / "+ui.Count(t.Calls)),
			ui.Ink(ui.Duration(float64(t.TotalMs))), ui.Dim(ui.Duration(t.AvgMs)), ui.Dim(ui.Duration(float64(t.MaxMs))),
		})
	}
	body := ui.Faint("No timed tool calls in this range.")
	if len(rows) > 0 {
		body = ui.Table([]ui.Col{
			{Label: "tool"},
			{Label: "timed calls", Width: 16, Right: true},
			{Label: "total", Width: 9, Right: true},
			{Label: "avg", Width: 8, Right: true},
			{Label: "max", Width: 8, Right: true},
		}, rows, inner)
	}
	out = append(out, ui.Panel("Where tool time goes — call to result, including waits for your approval or answer", body, width))
	return append(out, eventPanel("Longest turns", d.events, "No timed turns in this range.", width, inner))
}

func insightsCompaction(events []query.EventRow, width, inner int) []string {
	sessions := map[string]bool{}
	byAgent := map[string]int{}
	manual := 0
	var pre []float64
	for _, e := range events {
		sessions[e.Agent+"/"+e.SessionID] = true
		byAgent[e.Agent]++
		if e.Label == "manual" {
			manual++
		}
		var payload struct {
			PreTokens *float64 `json:"preTokens"`
		}
		if json.Unmarshal(e.Payload, &payload) == nil && payload.PreTokens != nil && *payload.PreTokens > 0 {
			pre = append(pre, *payload.PreTokens)
		}
	}
	avg := "—"
	if len(pre) > 0 {
		sum := 0.0
		for _, p := range pre {
			sum += p
		}
		avg = ui.Tokens(int64(sum / float64(len(pre))))
	}
	var bars []ui.Bar
	for agent, n := range byAgent {
		bars = append(bars, ui.Bar{Label: agent, Value: float64(n), Text: ui.Count(n), Token: theme.Agent(agent)})
	}
	sort.Slice(bars, func(i, j int) bool { return bars[i].Value > bars[j].Value })
	return []string{
		ui.TileRow([]ui.Tile{
			{Label: "Compactions", Value: ui.Count(len(events))},
			{Label: "Sessions", Value: ui.Count(len(sessions))},
			{Label: "Manual", Value: ui.Count(manual)},
			{Label: "Average context before", Value: avg},
		}, width, 26),
		panelBars("Compactions by agent", bars, "No compactions in this range.")(width),
		eventPanel("Recent", events, "No compactions in this range.", width, inner),
	}
}

func insightsHooks(d insightsMsg, width, inner int) []string {
	runs, failures, totalMs := 0, 0, int64(0)
	for _, e := range d.stats {
		runs += e.Count
		failures += e.Failures
		totalMs += e.TotalMs
	}
	var rows [][]string
	for _, c := range d.statsDetail {
		cmd := ui.OneLine(c.Group)
		if cmd == "" {
			cmd = ui.Faint("(no command recorded)")
		}
		failed := ui.Faint(ui.Count(c.Failures))
		if c.Failures > 0 {
			failed = ui.Fg("warn").Render(ui.Count(c.Failures))
		}
		rows = append(rows, []string{
			ui.Ink(cmd), ui.Dim(ui.Count(c.Count)), failed,
			ui.Dim(ui.Duration(c.AvgMs)), ui.Dim(ui.Duration(float64(c.MaxMs))), ui.Ink(ui.Duration(float64(c.TotalMs))),
		})
	}
	body := ui.Faint("No hook runs in this range.")
	if len(rows) > 0 {
		body = ui.Table([]ui.Col{
			{Label: "command"},
			{Label: "runs", Width: 7, Right: true},
			{Label: "failed", Width: 7, Right: true},
			{Label: "avg", Width: 7, Right: true},
			{Label: "max", Width: 7, Right: true},
			{Label: "total", Width: 8, Right: true},
		}, rows, inner)
	}
	return []string{
		ui.TileRow([]ui.Tile{
			{Label: "Hook runs", Value: ui.Count(runs)},
			{Label: "Failed or blocked", Value: ui.Count(failures), Warn: failures > 0},
			{Label: "Time in hooks", Value: ui.Duration(float64(totalMs))},
			{Label: "Commands", Value: ui.Count(len(d.statsDetail))},
		}, width, 22),
		panelBars("Runs by hook event", statBars(d.stats, "", countOf, countText), "No hook runs in this range.")(width),
		ui.Panel("By command", body, width),
		eventPanel("Failed and blocked runs", d.events, "No failed hook runs in this range.", width, inner),
	}
}

func insightsChanges(d insightsMsg, width, inner int) []string {
	added, removed, changes := int64(0), int64(0), 0
	var bars []ui.Bar
	for _, a := range d.changes {
		added += a.Added
		removed += a.Removed
		changes += a.Changes
		bars = append(bars, ui.Bar{Label: a.Group, Value: float64(a.Added + a.Removed), Text: ui.Count(int(a.Added + a.Removed)), Token: theme.Agent(a.Group)})
	}
	net := added - removed
	sign := "+"
	if net < 0 {
		sign, net = "−", -net
	}
	var rows [][]string
	for _, r := range d.files {
		rows = append(rows, []string{
			ui.Ink(ui.ClipPath(r.Group, inner-40)), ui.Dim(ui.Count(r.Changes)),
			ui.Fg("ok").Render("+" + ui.Count(int(r.Added))), ui.Fg("warn").Render("−" + ui.Count(int(r.Removed))), ui.Faint(ui.Count(r.Sessions)),
		})
	}
	body := ui.Faint("No sized file changes in this range.")
	if len(rows) > 0 {
		body = ui.Table([]ui.Col{
			{Label: "file"},
			{Label: "changes", Width: 8, Right: true},
			{Label: "added", Width: 9, Right: true},
			{Label: "removed", Width: 9, Right: true},
			{Label: "sessions", Width: 8, Right: true},
		}, rows, inner)
	}
	return []string{
		ui.TileRow([]ui.Tile{
			{Label: "Lines added", Value: ui.Fg("ok").Render("+" + ui.Count(int(added)))},
			{Label: "Lines removed", Value: ui.Fg("warn").Render("−" + ui.Count(int(removed)))},
			{Label: "File changes", Value: ui.Count(changes)},
			{Label: "Net", Value: sign + ui.Count(int(net))},
		}, width, 18),
		panelBars("Lines changed by agent", bars, "No sized file changes in this range.")(width),
		ui.Panel("Most-changed files", body, width),
	}
}

// effortLevels and levelShade follow ui/src/pages/insights/levels.ts:
// higher levels carry more of the accent; "not recorded" is neutral.
var effortLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

func levelRank(level string) int {
	if level == "" {
		return 99
	}
	for i, l := range effortLevels {
		if l == level {
			return i
		}
	}
	return len(effortLevels)
}

func levelShade(level string) charts.Series {
	if level == "" {
		return charts.Series{Name: "not recorded", Token: "edge-strong"}
	}
	weight := 0.5
	if i := levelRank(level); i < len(effortLevels) {
		weight = 0.2 + float64(i)/float64(len(effortLevels)-1)*0.8
	}
	return charts.Series{Name: level, Color: theme.Mix(theme.RGB("accent"), theme.RGB("surface-1"), weight)}
}

func (m Model) insightsEffort(d insightsMsg, width, inner int) []string {
	rows := append([]query.EffortRow(nil), d.effort...)
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Agent != rows[j].Agent {
			return rows[i].Agent < rows[j].Agent
		}
		return levelRank(rows[i].Level) < levelRank(rows[j].Level)
	})
	recordedReq, allReq := 0, 0
	cost, incomplete := 0.0, false
	perLevel := map[string]int{}
	for _, r := range rows {
		allReq += r.Requests
		if r.Level != "" {
			recordedReq += r.Requests
			perLevel[r.Level] += r.Requests
			cost += r.CostUSD
			incomplete = incomplete || r.UnpricedTokens > 0
		}
	}
	top, topN := "—", 0
	for l, n := range perLevel {
		if n > topN || (n == topN && l < top) {
			top, topN = l, n
		}
	}
	out := []string{ui.TileRow([]ui.Tile{
		{Label: "Requests with a level", Value: ui.Count(recordedReq), Detail: "of " + ui.Count(allReq)},
		{Label: "Most used", Value: ui.Sanitize(top)},
		{Label: "Levels seen", Value: ui.Count(len(perLevel))},
		{Label: "Cost at a recorded level", Value: ui.Cost(cost, incomplete)},
	}, width, 26)}

	// The timeline: requests per day stacked by level.
	if len(d.effortDays) > 0 {
		days := map[string]bool{}
		levels := map[string]bool{}
		for _, r := range d.effortDays {
			if _, err := time.Parse("2006-01-02", r.Day); err != nil {
				continue
			}
			days[r.Day] = true
			levels[r.Level] = true
		}
		var dayList, levelList []string
		for day := range days {
			dayList = append(dayList, day)
		}
		for l := range levels {
			levelList = append(levelList, l)
		}
		sort.Strings(dayList)
		sort.Slice(levelList, func(i, j int) bool { return levelRank(levelList[i]) < levelRank(levelList[j]) })
		if len(dayList) > 0 {
			start, _ := time.Parse("2006-01-02", dayList[0])
			end, _ := time.Parse("2006-01-02", dayList[len(dayList)-1])
			n := int(end.Sub(start).Hours()/24) + 1
			if n > 0 {
				index := map[string]int{}
				var series []charts.Series
				var legend []string
				for _, l := range levelList {
					s := levelShade(l)
					s.Values = make([]float64, n)
					index[l] = len(series)
					series = append(series, s)
					if s.Token != "" {
						legend = append(legend, ui.Fg(s.Token).Render("■")+" "+ui.Dim(s.Name))
					} else {
						legend = append(legend, theme.FgHex(s.Color).Render("■")+" "+ui.Dim(s.Name))
					}
				}
				for _, r := range d.effortDays {
					t, err := time.Parse("2006-01-02", r.Day)
					if err != nil {
						continue
					}
					idx := int(t.Sub(start).Hours() / 24)
					if idx >= 0 && idx < n {
						series[index[r.Level]].Values[idx] += float64(r.Requests)
					}
				}
				chart := m.canvas.StackedBars(imgEffort, series, n, inner, 8)
				chartW := ui.Width(strings.SplitN(chart, "\n", 2)[0])
				axis := ui.Faint(ui.Fit(dayList[0], chartW-10) + dayList[len(dayList)-1])
				out = append(out, ui.Panel("Requests per day by level", strings.Join(legend, "   ")+"\n"+chart+"\n"+axis, width))
			}
		}
	}

	var table [][]string
	for _, r := range rows {
		level := r.Level
		if level == "" {
			level = ui.Faint("not recorded")
		}
		per := "—"
		if r.Requests > 0 {
			per = ui.Cost(r.CostUSD/float64(r.Requests), r.UnpricedTokens > 0)
		}
		table = append(table, []string{
			ui.AgentChip(r.Agent), level, ui.Dim(ui.Count(r.Requests)),
			ui.Dim(ui.Tokens(r.Tokens.Output)), ui.Ink(ui.Cost(r.CostUSD, r.UnpricedTokens > 0)), ui.Dim(per),
		})
	}
	body := ui.Faint("No model requests in this range.")
	if len(table) > 0 {
		body = ui.Table([]ui.Col{
			{Label: "agent", Width: 16},
			{Label: "level"},
			{Label: "requests", Width: 9, Right: true},
			{Label: "output", Width: 8, Right: true},
			{Label: "cost", Width: 10, Right: true},
			{Label: "per request", Width: 11, Right: true},
		}, table, inner)
	}
	return append(out, ui.Panel("By level", body, width))
}
