package tui

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The Projects page mirrors ui/src/pages/Sessions.tsx: filters, active
// filter pills, and sessions grouped by local day, two lines each (one in
// compact mode).

// sessionsPage is how many more sessions "load more" asks for; the
// query's own ceiling (query.SessionsLimit.Max) bounds the total.
const sessionsPage = 100

type sessionFilter struct {
	agent, model, query, project, during string
	subagents                            bool
}

func (f sessionFilter) active() int {
	n := 0
	for _, s := range []string{f.agent, f.model, f.query, f.project, f.during} {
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
	return tea.Batch(m.querySessions(f, limit), m.loadProjects(), m.loadProjectFiles())
}

func (m Model) querySessions(f sessionFilter, limit int) tea.Cmd {
	return func() tea.Msg {
		rows, err := m.svc.Sessions(m.ctx, query.SessionsFilter{
			Agent: f.agent, Model: f.model, Query: f.query, Project: f.project, During: f.during, Subagents: f.subagents, Activity: true, Limit: limit,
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

// The project picker and the session list have separate cursors.
func (m Model) keySessions(key string, mo motion) (Model, tea.Cmd) {
	if m.projectFocus {
		return m.keyProjectPicker(key, mo)
	}
	if key == "b" && m.bodyWidth() >= 110 {
		m.projectHidden = !m.projectHidden
		m.keepCursorVisible()
		return m, nil
	}
	if key == "p" {
		m.projectFocus = true
		m.selectProjectPath(m.sessFilter.project)
		return m, nil
	}
	if key == "i" || key == "f" {
		m.showPreview = key == "f" || !m.showPreview
		m.followNewest = key == "f"
		if m.followNewest {
			m.cursor = 0
		}
		m.keepCursorVisible()
		cmd := m.loadPreview()
		return m, cmd
	}
	if mo != noMotion {
		m.followNewest = false
	}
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
	case "A":
		if m.sessFilter.project != "" {
			m.artFilter = artifactsFilter{project: m.sessFilter.project}
			m.artList = cursorList{}
			return m.enterPage(viewArtifacts)
		}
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
		m.selectProjectPath("")
		cmd = m.refilter()
	}
	// Near the end of what is loaded: load more, as the web page's
	// infinite scroll does.
	if cmd == nil && m.sessMore && m.cursor >= len(m.sessions)-5 {
		cmd = m.querySessions(m.sessFilter, min(len(m.sessions)+sessionsPage, query.SessionsLimit.Max))
		m.sessMore = false // until the answer says otherwise
	}
	m.keepCursorVisible()
	if m.showPreview && mo != noMotion {
		cmd = tea.Batch(cmd, m.loadPreview())
	}
	return m, cmd
}

// textInput is the title filter while it is being typed.
type textInput struct {
	active bool
	value  string
}

func (m Model) keyInput(key string) (Model, tea.Cmd) {
	if m.projectFocus {
		if key == "up" || key == "down" {
			return m.keyProjectPicker(key, m.motionFor(key))
		}
		if key == "enter" || key == "esc" {
			if key == "esc" {
				m.input = textInput{}
			}
			return m.keyProjectPicker(key, noMotion)
		}
		m.projectList = cursorList{}
	}
	switch key {
	case "enter":
		m.input.active = false
		value := strings.TrimSpace(m.input.value)
		if m.view == viewFind {
			if m.archive.editingProject {
				m.archive.project = value
			} else {
				m.archive.query = value
			}
			m.archive.list = cursorList{}
			return m, m.loadArchive()
		}
		if m.view == viewCommands {
			m.cmdFilter.query, m.cmdList, m.cmdFilter.sameAs = value, cursorList{}, 0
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
	h := 3
	if m.sessFilter.active() > 0 {
		h++
	}
	if m.showPreview && len(m.sessions) > 0 {
		h += 5
	}
	return h
}

func (m Model) viewSessionsPage(width int) string {
	lede := "0 shown"
	if len(m.sessions) > 0 {
		lede = ui.Count(len(m.sessions)) + " shown"
		if m.sessMore {
			lede = ui.Count(len(m.sessions)) + "+ shown"
		}
	}
	if summary := m.projectSummary(); summary != "" {
		if width < 80 {
			lede = summary
		} else {
			lede += " · Project total: " + summary
		}
	}
	header := []string{ui.PageHeader("Projects", lede, width), m.filterBar(width)}
	if pills := m.filterPills(); pills != "" {
		header = append(header, ui.Fit(pills, width))
	}
	header = append(header, ui.Fit(m.projectDetails(), width))
	if m.showPreview && len(m.sessions) > 0 {
		header = append(header, m.previewLines(width)...)
	}
	if width < 110 && m.projectFocus {
		return strings.Join(header, "\n") + "\n" + m.viewProjectPicker(width)
	}
	const sidebar = 28
	listWidth := width
	if width >= 110 && (!m.projectHidden || m.projectFocus) {
		listWidth -= sidebar + 2
	}
	lines, _ := m.sessionLines(listWidth)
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
	body := strings.Join(lines[start:end], "\n")
	if listWidth < width {
		body = lipgloss.JoinHorizontal(lipgloss.Top, m.viewProjectPicker(sidebar), "  ", lipgloss.NewStyle().Width(listWidth).Render(body))
	}
	return strings.Join(header, "\n") + "\n" + body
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
	if m.input.active && !m.projectFocus {
		title = ui.Ink(m.input.value) + ui.Fg("accent").Render("▏")
	}
	parts := []string{
		ui.Dim("p:") + ui.Faint("projects"),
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
	if f.during != "" {
		pill("messages " + f.during + " UTC")
	}
	if f.agent != "" {
		pill(f.agent)
	}
	if f.project != "" {
		pill(ui.ClipPath(f.project, max(1, m.width-12)))
	}
	if f.model != "" {
		pill(f.model)
	}
	if f.query != "" {
		pill("“" + f.query + "”")
	}
	return strings.Join(pills, " ") + "  " + ui.Faint("x clear")
}

const activeGroup = "Active now"

func activeUntil(ts string, now time.Time) time.Time {
	at, err := time.Parse(time.RFC3339, ts)
	if err != nil || at.After(now) || now.Sub(at) >= recentlyChanged {
		return time.Time{}
	}
	return at.Add(recentlyChanged)
}

type activityExpired time.Time

// Expire dots even when there are no new feed events. One timer covers
// both the filtered sessions and the independent project list.
func (m Model) scheduleActivityExpiry() (Model, tea.Cmd) {
	if m.view != viewSessions {
		return m, nil
	}
	now := time.Now()
	var next time.Time
	consider := func(ts string) {
		until := activeUntil(ts, now)
		if !until.IsZero() && (next.IsZero() || until.Before(next)) {
			next = until
		}
	}
	for _, s := range m.sessions {
		consider(s.ModifiedAt)
	}
	for _, p := range m.projects {
		consider(p.LastActive)
	}
	if next.IsZero() || (!m.activityDeadline.IsZero() && !next.Before(m.activityDeadline)) {
		return m, nil
	}
	m.activityDeadline = next
	return m, tea.Tick(time.Until(next), func(time.Time) tea.Msg { return activityExpired(next) })
}

// sessionLines renders the grouped list and returns the line index of
// the cursor's row.
func (m Model) sessionLines(width int) ([]string, int) {
	var lines []string
	at := 0
	inner := max(0, width-2)
	now := time.Now()
	// Sessions arrive newest first, so the active group is already at
	// the top, even across a local midnight.
	group := func(ts string) string {
		if !activeUntil(ts, now).IsZero() {
			return activeGroup
		}
		return localDay(ts)
	}
	day := ""
	frame := ui.Fg("edge")
	border := lipgloss.RoundedBorder()
	bottom := func() string {
		return frame.Render(border.BottomLeft + strings.Repeat(border.Bottom, inner) + border.BottomRight)
	}
	for i, s := range m.sessions {
		d := group(s.ModifiedAt)
		if d != day {
			if day != "" {
				lines = append(lines, bottom(), "")
			}
			day = d
			n := 0
			for _, o := range m.sessions[i:] {
				if group(o.ModifiedAt) != d {
					break
				}
				n++
			}
			heading := ui.Ink(d)
			frame, border = ui.Fg("edge"), lipgloss.RoundedBorder()
			if d == activeGroup {
				frame, border = ui.Fg("accent"), lipgloss.ThickBorder()
				heading = frame.Bold(true).Render(d) + ui.Dim(" · last 2m")
			}
			lines = append(lines, ui.Fit(heading+"  "+ui.Faint(ui.Plural(n, "session")), width),
				frame.Render(border.TopLeft+strings.Repeat(border.Top, inner)+border.TopRight))
		} else if !m.sessCompact {
			lines = append(lines, frame.Render(border.Left)+ui.Fg("edge").Render(strings.Repeat("─", inner))+frame.Render(border.Right))
		}
		if i == m.cursor {
			at = len(lines)
		}
		for _, row := range m.sessionRow(s, i == m.cursor, d == activeGroup, inner) {
			lines = append(lines, frame.Render(border.Left)+row+frame.Render(border.Right))
		}
	}
	if day != "" {
		lines = append(lines, bottom())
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

func activityStrip(s query.SessionSummary) string {
	kinds := s.RecentTools
	if len(kinds) == 0 {
		return ui.Faint("—")
	}
	var strip strings.Builder
	if len(s.RecentToolPositions) == len(kinds) {
		var cells [20]string
		for i, p := range s.RecentToolPositions {
			cells[int(p*19+0.5)] = kinds[i]
		}
		for _, kind := range cells {
			if kind == "" {
				strip.WriteString(ui.Faint("·"))
			} else {
				strip.WriteString(ui.Fg(theme.Tool(kind)).Render("▮"))
			}
		}
		return strip.String()
	}
	strip.WriteString(ui.Faint("→"))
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
func (m Model) sessionRow(s query.SessionSummary, selected, active bool, inner int) []string {
	edgeMark := " "
	titleStyle := ui.Fg("ink").Bold(true)
	if selected {
		edgeMark = ui.Fg("accent").Render("▌")
		titleStyle = ui.Fg("accent").Bold(true)
	}
	cost := ui.Cost(s.CostUSD, s.UnpricedTokens > 0)
	left := edgeMark + ui.Faint(localTime(s.ModifiedAt)) + "  "
	if m.sessCompact {
		left += ui.AgentChip(s.Agent) + "  "
	}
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
	usage := ui.Dim(ui.Tokens(tokens(s.Tokens))+" tok") + "  " + ui.Ink(cost) + " "
	tools := ui.Faint(ui.Plural(s.ToolCalls, "tool"))
	if m.sessCompact {
		right += ui.Faint(ui.Plural(s.Messages, "msg")) + "  " + tools + "  " + usage
	} else {
		right += ui.Dim(ui.Plural(s.Messages, "message")) + " "
	}
	if len(s.RecentTools) > 0 && inner-lineWidth(left)-lineWidth(right) >= 46 {
		right = ui.Fit(activityStrip(s), 21) + "  " + right
	}
	title := ui.OneLine(s.Title)
	if title == "" {
		title = ui.Faint("(untitled)")
	} else {
		title = titleStyle.Render(title)
	}
	if active {
		title = ui.Fg("accent").Render("● ") + title
	}
	// The project sidebar can leave too few cells for a title between metadata.
	if inner-lineWidth(left)-lineWidth(right) < 12 {
		summary := ui.Faint(ui.Plural(s.Messages, "msg")) + "  " + usage
		withUsage := func(label string) string {
			return ui.Fit(ui.Fit(label, inner-lineWidth(summary)-1)+" "+summary, inner)
		}
		if m.sessCompact {
			return []string{withUsage(edgeMark + title)}
		}
		return []string{ui.Fit(edgeMark+title, inner), withUsage(ui.AgentChip(s.Agent))}
	}
	// Two cells always separate the title from what follows it.
	titleW := inner - lineWidth(left) - lineWidth(right) - 2
	rows := []string{left + ui.Fit(title, titleW) + "  " + right}
	if m.sessCompact {
		return rows
	}
	meta := ui.ShortPath(s.CWD)
	if span, ok := durationMs(&s); ok && inner > 76 {
		meta = ui.Duration(span) + " · " + meta
	}
	if s.GitBranch != "" {
		meta += "  ⎇ " + ui.Sanitize(s.GitBranch)
	}
	tail := "  " + tools + "  " + usage
	info := "  " + ui.AgentChip(s.Agent) + "  " + ui.Faint(meta)
	return append(rows, ui.Fit(ui.Fit(info, inner-lineWidth(tail))+tail, inner))
}

func lineWidth(s string) int { return lipgloss.Width(s) }
