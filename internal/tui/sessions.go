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

// The Sessions page mirrors ui/src/pages/Sessions.tsx: filters, active
// filter pills, and sessions grouped by local day, two lines each (one in
// compact mode).

// sessionsPage is how many more sessions "load more" asks for; the
// query's own ceiling (query.SessionsLimit.Max) bounds the total.
const sessionsPage = 100

type sessionFilter struct {
	agent, model, query, project string
	subagents                    bool
}

func (f sessionFilter) active() int {
	n := 0
	for _, s := range []string{f.agent, f.model, f.query, f.project} {
		if s != "" {
			n++
		}
	}
	return n
}

type sessionsMsg struct {
	filter sessionFilter
	limit  int
	rows   []query.SessionSummary
}

type modelsMsg []string

// loadSessions loads the first limit sessions matching the filter. A
// refresh reloads everything shown, so the list never shrinks under the
// reader.
func (m Model) loadSessions() tea.Cmd {
	f, limit := m.sessFilter, max(sessionsPage, min(len(m.sessions), query.SessionsLimit.Max))
	return m.querySessions(f, limit)
}

func (m Model) querySessions(f sessionFilter, limit int) tea.Cmd {
	return func() tea.Msg {
		rows, err := m.svc.Sessions(m.ctx, query.SessionsFilter{
			Agent: f.agent, Model: f.model, Query: f.query, Project: f.project, Subagents: f.subagents, Activity: true, Limit: limit,
		})
		if err != nil {
			return errMsg{err}
		}
		return sessionsMsg{filter: f, limit: limit, rows: rows}
	}
}

func (m Model) loadModels() tea.Cmd {
	return func() tea.Msg {
		rows, err := m.svc.Usage(m.ctx, query.UsageFilter{GroupBy: "model"})
		if err != nil {
			return errMsg{err}
		}
		var out []string
		for _, r := range rows {
			if r.Group != "" {
				out = append(out, r.Group)
			}
		}
		return modelsMsg(out)
	}
}

// keySessions handles the Sessions page's keys; it reports whether the
// key was the page's.
func (m Model) keySessions(key string, mo motion) (Model, tea.Cmd) {
	last := max(0, len(m.sessions)-1)
	switch mo {
	case toTop:
		m.cursor = 0
	case toBottom:
		m.cursor = last
	default:
		m.cursor = max(0, min(last, m.cursor+mo.step(m.bodyHeight()/m.rowHeight())))
	}
	var cmd tea.Cmd
	switch key {
	case "enter", "t":
		if m.cursor < len(m.sessions) {
			s := m.sessions[m.cursor]
			ref := sessionRef{s.Agent, s.ID}
			if key == "t" {
				return m.openTrace(ref)
			}
			return m.openSession(ref)
		}
	case "v":
		if m.cursor < len(m.sessions) {
			s := m.sessions[m.cursor]
			return m.pickForCompare(sessionRef{s.Agent, s.ID})
		}
	case "/":
		m.input = textInput{active: true, value: m.sessFilter.query}
	case "a":
		m.sessFilter.agent = cycle(m.agentNames(), m.sessFilter.agent)
		cmd = m.refilter()
	case "m":
		m.sessFilter.model = cycle(m.models, m.sessFilter.model)
		cmd = m.refilter()
	case "s":
		m.sessFilter.subagents = !m.sessFilter.subagents
		cmd = m.refilter()
	case "c":
		m.sessCompact = !m.sessCompact
	case "x":
		m.sessFilter = sessionFilter{}
		cmd = m.refilter()
	}
	// Near the end of what is loaded: load more, as the web page's
	// infinite scroll does.
	if cmd == nil && m.sessMore && m.cursor >= len(m.sessions)-5 {
		cmd = m.querySessions(m.sessFilter, min(len(m.sessions)+sessionsPage, query.SessionsLimit.Max))
		m.sessMore = false // until the answer says otherwise
	}
	m.keepCursorVisible()
	return m, cmd
}

// textInput is the title filter while it is being typed.
type textInput struct {
	active bool
	value  string
}

func (m Model) keyInput(key string) (Model, tea.Cmd) {
	switch key {
	case "enter":
		m.input.active = false
		value := strings.TrimSpace(m.input.value)
		if m.view == viewFind {
			m.archive.query, m.archive.list = value, cursorList{}
			return m, m.loadArchive()
		}
		if m.view == viewCommands {
			m.cmdFilter.query, m.cmdList, m.cmdExact = value, cursorList{}, ""
			return m, m.loadCommands(commandsPage)
		}
		m.sessFilter.query = value
		return m, m.refilter()
	case "esc":
		m.input.active = false
	case "backspace":
		if r := []rune(m.input.value); len(r) > 0 {
			m.input.value = string(r[:len(r)-1])
		}
	case "ctrl+u":
		m.input.value = ""
	default:
		if r := []rune(key); len(r) == 1 || key == " " {
			m.input.value += key
		}
	}
	return m, nil
}

// refilter restarts the list for a changed filter.
func (m *Model) refilter() tea.Cmd {
	m.cursor, m.sessScroll = 0, 0
	return m.querySessions(m.sessFilter, sessionsPage)
}

func (m Model) agentNames() []string {
	if m.overview.stats == nil {
		return nil
	}
	var out []string
	for _, a := range m.overview.stats.Agents {
		out = append(out, a.Agent)
	}
	return out
}

// cycle steps "" → each option → "".
func cycle(options []string, current string) string {
	if current == "" {
		if len(options) == 0 {
			return ""
		}
		return options[0]
	}
	for i, o := range options {
		if o == current && i+1 < len(options) {
			return options[i+1]
		}
	}
	return ""
}

func (m Model) rowHeight() int {
	if m.sessCompact {
		return 1
	}
	return 3 // two lines and a divider
}

// keepCursorVisible scrolls the list so the cursor's row is on screen.
func (m *Model) keepCursorVisible() {
	_, at := m.sessionLines(m.bodyWidth())
	h := m.listHeight()
	if at < m.sessScroll {
		m.sessScroll = max(0, at-1) // keep the day heading above in view
	} else if at+m.rowHeight() > m.sessScroll+h {
		m.sessScroll = at + m.rowHeight() - h
	}
}

// listHeight is the rows left for the list under the page's header.
func (m Model) listHeight() int { return max(1, m.bodyHeight()-m.sessionsHeaderHeight()) }

func (m Model) sessionsHeaderHeight() int {
	if m.sessFilter.active() > 0 {
		return 4
	}
	return 3
}

func (m Model) viewSessionsPage(width int) string {
	lede := ""
	if len(m.sessions) > 0 {
		lede = ui.Count(len(m.sessions)) + " shown"
		if m.sessMore {
			lede = ui.Count(len(m.sessions)) + "+ shown"
		}
	}
	header := []string{ui.PageHeader("Sessions", lede, width), m.filterBar(width)}
	if pills := m.filterPills(); pills != "" {
		header = append(header, ui.Fit(pills, width))
	}
	header = append(header, "")
	lines, _ := m.sessionLines(width)
	if len(m.sessions) == 0 {
		note := "No sessions match."
		if m.sessFilter.active() > 0 {
			note += " Try clearing a filter (x)."
		}
		lines = []string{ui.Faint(note)}
	}
	h := m.listHeight()
	start := min(m.sessScroll, max(0, len(lines)-h))
	end := min(len(lines), start+h)
	return strings.Join(append(header, lines[start:end]...), "\n")
}

func (m Model) filterBar(width int) string {
	val := func(s, all string) string {
		if s == "" {
			return ui.Faint(all)
		}
		return ui.Ink(s)
	}
	toggle := func(on bool, label string) string {
		if on {
			return ui.Fg("accent").Render("■ " + label)
		}
		return ui.Faint("□ " + label)
	}
	title := val(m.sessFilter.query, "title…")
	if m.input.active {
		title = ui.Ink(m.input.value) + ui.Fg("accent").Render("▏")
	}
	parts := []string{
		ui.Dim("a:") + val(m.sessFilter.agent, "agents"),
		ui.Dim("m:") + val(m.sessFilter.model, "models"),
		ui.Dim("/:") + title,
		ui.Dim("s:") + toggle(m.sessFilter.subagents, "subagents"),
		ui.Dim("c:") + toggle(m.sessCompact, "compact"),
	}
	return ui.Fit(strings.Join(parts, "   "), width)
}

// filterPills names every active filter, as the web page's pills do.
func (m Model) filterPills() string {
	f := m.sessFilter
	if f.active() == 0 {
		return ""
	}
	var pills []string
	pill := func(s string) { pills = append(pills, ui.Dim("["+s+"]")) }
	if f.agent != "" {
		pill(f.agent)
	}
	if f.project != "" {
		pill(ui.ShortPath(f.project))
	}
	if f.model != "" {
		pill(f.model)
	}
	if f.query != "" {
		pill("“" + f.query + "”")
	}
	return strings.Join(pills, " ") + "  " + ui.Faint("x clear")
}

// sessionLines renders the grouped list and returns the line index of
// the cursor's row.
func (m Model) sessionLines(width int) ([]string, int) {
	var lines []string
	at := 0
	inner := max(0, width-2)
	day := ""
	for i, s := range m.sessions {
		d := localDay(s.ModifiedAt)
		if d != day {
			if day != "" {
				lines = append(lines, ui.Fg("edge").Render("╰"+strings.Repeat("─", inner)+"╯"), "")
			}
			day = d
			n := 0
			for _, o := range m.sessions[i:] {
				if localDay(o.ModifiedAt) != d {
					break
				}
				n++
			}
			lines = append(lines, ui.Ink(d)+"  "+ui.Faint(ui.Plural(n, "session")),
				ui.Fg("edge").Render("╭"+strings.Repeat("─", inner)+"╮"))
		} else if !m.sessCompact {
			lines = append(lines, ui.Fg("edge").Render("│"+strings.Repeat("─", inner)+"│"))
		}
		if i == m.cursor {
			at = len(lines)
		}
		for _, row := range m.sessionRow(s, i == m.cursor, inner) {
			lines = append(lines, ui.Fg("edge").Render("│")+row+ui.Fg("edge").Render("│"))
		}
	}
	if day != "" {
		lines = append(lines, ui.Fg("edge").Render("╰"+strings.Repeat("─", inner)+"╯"))
	}
	return lines, at
}

func localDay(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return "(no date)"
	}
	return t.Local().Format("2006-01-02")
}

func activityStrip(kinds []string) string {
	var strip strings.Builder
	for _, kind := range kinds {
		strip.WriteString(ui.Fg(theme.Tool(kind)).Render("▮"))
	}
	return strip.String()
}

func localTime(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return "     "
	}
	return t.Local().Format("15:04")
}

// sessionRow is one session's lines inside the group box, inner cells
// wide. The selected row gets the web page's accent edge.
func (m Model) sessionRow(s query.SessionSummary, selected bool, inner int) []string {
	edgeMark := " "
	titleStyle := ui.Fg("ink").Bold(true)
	if selected {
		edgeMark = ui.Fg("accent").Render("▌")
		titleStyle = ui.Fg("accent").Bold(true)
	}
	live := " "
	if at, ok := m.changedAt[sessionRef{s.Agent, s.ID}.key()]; ok && time.Since(at) < recentlyChanged {
		live = ui.Fg("ok").Render("●")
	}
	cost := ui.Cost(s.CostUSD, s.UnpricedTokens > 0)
	left := edgeMark + ui.Faint(localTime(s.ModifiedAt)) + live + " " + ui.AgentChip(s.Agent) + "  "
	if s.ParentID != "" {
		sub := ui.Sanitize(s.SubagentType)
		if sub == "" {
			sub = "subagent"
		}
		left += ui.Faint("↳ "+sub) + "  "
	}
	right := ""
	if s.SubagentCount > 0 {
		right += ui.Faint("+"+ui.Plural(s.SubagentCount, "subagent")) + "  "
	}
	counts := fmt.Sprintf("%s msgs · %s tools · %s tok", ui.Count(s.Messages), ui.Count(s.ToolCalls), ui.Tokens(tokens(s.Tokens)))
	if m.sessCompact {
		right += ui.Faint(counts) + "  "
	}
	if inner >= 100 && len(s.RecentTools) > 0 {
		right = ui.Fit(activityStrip(s.RecentTools), 20) + "  " + right
	}
	right += ui.Ink(cost) + " "
	title := ui.OneLine(s.Title)
	if title == "" {
		title = ui.Faint("(untitled)")
	} else {
		title = titleStyle.Render(title)
	}
	// Two cells always separate the title from what follows it.
	titleW := max(4, inner-lineWidth(left)-lineWidth(right)-2)
	rows := []string{left + ui.Fit(title, titleW) + "  " + right}
	if m.sessCompact {
		return rows
	}
	meta := ui.ShortPath(s.CWD)
	if s.GitBranch != "" {
		meta += "  ⎇ " + ui.Sanitize(s.GitBranch)
	}
	tail := "  " + counts + " "
	return append(rows, "  "+ui.Faint(ui.Fit(meta, inner-2-lineWidth(tail))+tail))
}

func lineWidth(s string) int { return lipgloss.Width(s) }
