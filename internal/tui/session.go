package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The session page mirrors ui/src/pages/SessionDetail.tsx: a header
// with stat tiles and the token mix, then tabs — transcript (live),
// trace, replay, commands, tools, files, artifacts, subagents, events, context.

const imgContext uint32 = 0xcc0201

var sessionTabs = []string{"transcript", "trace", "replay", "commands", "tools", "files", "artifacts", "subagents", "events", "context"}

type (
	branch struct {
		parent    sessionRef
		selection int
	}
	detailMsg struct {
		ref    sessionRef
		detail *query.SessionDetail
	}
	toolsMsg struct {
		ref  sessionRef
		rows []query.ToolCallRow
	}
	eventsMsg struct {
		ref  sessionRef
		rows []query.EventRow
	}
	contextMsg struct {
		ref sessionRef
		ctx *query.SessionContext
	}
)

// openSession shows one session's page, on the transcript tab.
func (m Model) openSession(ref sessionRef) (Model, tea.Cmd) {
	return m.openAt(ref, nil)
}

func (m Model) openCall(ref sessionRef, seq int) (Model, tea.Cmd) {
	m, cmd := m.openTrace(ref)
	m.pendingCall = &seq
	return m, cmd
}
func (m Model) openTrace(ref sessionRef) (Model, tea.Cmd) {
	m, cmd := m.openSession(ref)
	m.sessTab = "trace"
	return m, cmd
}

func (m Model) openAt(ref sessionRef, anchor *int) (Model, tea.Cmd) {
	if m.view != viewTail {
		m.returnView = m.view
		m.branches = nil
	}
	m.tail, m.anchor, m.steps = ref, anchor, nil
	m.transcript, m.scroll, m.follow = nil, 0, true
	m.detail, m.tools, m.events, m.context = nil, nil, nil, nil
	m.tailVer++
	m.sessTab, m.tabScroll = "transcript", 0
	m.traceDetail = nil
	m.pendingCall = nil
	m.changesOnly = false
	m.view = viewTail
	return m, m.reloadSession(-1)
}

// reloadSession refreshes the open session; from is the changed
// transcript suffix (-1: all of it).
func (m Model) reloadSession(from int) tea.Cmd {
	ref := m.tail
	cmds := []tea.Cmd{m.loadTail(ref, from), m.loadDetail(ref), m.loadTools(ref), m.loadEvents(ref), m.loadContext(ref)}
	if m.sessTab == "replay" {
		cmds = append(cmds, m.loadReplay())
	}
	return tea.Batch(cmds...)
}

func (m Model) loadDetail(ref sessionRef) tea.Cmd {
	return func() tea.Msg {
		d, err := m.svc.Session(m.ctx, ref.agent, ref.id)
		if err != nil {
			return errMsg{err}
		}
		return detailMsg{ref, d}
	}
}

// loadTools loads every tool call in compact form: the transcript's chips
// and the commands, tools and files tabs all read it.
func (m Model) loadTools(ref sessionRef) tea.Cmd {
	return func() tea.Msg {
		rows, err := m.svc.SessionTools(m.ctx, ref.agent, ref.id, query.ToolsFilter{Compact: true})
		if err != nil {
			return errMsg{err}
		}
		return toolsMsg{ref, rows}
	}
}

func (m Model) loadEvents(ref sessionRef) tea.Cmd {
	return func() tea.Msg {
		rows, err := m.svc.Events(m.ctx, query.EventsFilter{Agent: ref.agent, Session: ref.id, Limit: query.EventsLimit.Max})
		if err != nil {
			return errMsg{err}
		}
		return eventsMsg{ref, rows}
	}
}

func (m Model) loadContext(ref sessionRef) tea.Cmd {
	return func() tea.Msg {
		c, err := m.svc.Context(m.ctx, ref.agent, ref.id)
		if err != nil {
			return errMsg{err}
		}
		return contextMsg{ref, c}
	}
}

// visibleTabs drops subagents and events when the session has none, as
// the web page does.
func (m Model) visibleTabs() []string {
	var out []string
	for _, t := range sessionTabs {
		if (t == "subagents" || t == "events") && m.tabCount(t) == 0 {
			continue
		}
		out = append(out, t)
	}
	return out
}

func (m Model) tabCount(tab string) int {
	d := m.detail
	switch tab {
	case "transcript":
		if d != nil {
			return d.Messages
		}
	case "commands":
		return len(m.toolsOfKind("shell"))
	case "trace", "tools":
		return len(m.tools)
	case "files":
		return len(m.fileGroups())
	case "artifacts":
		if d != nil {
			return len(d.Artifacts)
		}
	case "subagents":
		if d != nil {
			return d.SubagentCount
		}
	case "events":
		return len(m.events)
	}
	return -1 // no count shown
}

type promptJump struct {
	ref    sessionRef
	anchor *int
	seq    int
}

// The tail starts at the last page, so earlier prompts need the session index.
func (m Model) movePrompt(forward bool) tea.Cmd {
	return func() tea.Msg {
		rows, err := m.svc.Replay(m.ctx, m.tail.agent, m.tail.id)
		if err != nil {
			return errMsg{err}
		}
		target := -1
		for _, row := range rows {
			if row.Kind != "prompt" {
				continue
			}
			if forward && (m.anchor == nil || row.MessageSeq > *m.anchor) {
				target = row.MessageSeq
				break
			}
			if !forward && (m.anchor == nil || row.MessageSeq < *m.anchor) {
				target = row.MessageSeq
			}
		}
		return promptJump{m.tail, m.anchor, target}
	}
}

func (m Model) keySession(key string, mo motion) (Model, tea.Cmd) {
	if m.sessTab == "replay" {
		switch key {
		case "[":
			mo, key = lineUp, "k"
		case "]":
			mo, key = lineDown, "j"
		case "0":
			mo = toTop
		}
	}
	if m.sessTab == "transcript" && (key == "[" || key == "]") {
		return m, m.movePrompt(key == "]")
	}
	switch key {
	case "c":
		if m.sessTab == "files" {
			m.changesOnly = !m.changesOnly
			m.tabScroll = 0
		}
		return m, nil
	case "n":
		if m.tracing() {
			rows := m.traceRows()
			for i := 1; i <= len(rows); i++ {
				at := (m.tabScroll + i) % len(rows)
				if rows[at].Status == "error" {
					m.tabScroll = at
					return m, m.inspectCall(rows[at].Seq)
				}
			}
		}
		return m, nil
	case "esc":
		if n := len(m.branches); n > 0 {
			parent := m.branches[n-1]
			m.branches = m.branches[:n-1]
			m, cmd := m.openSession(parent.parent)
			m.sessTab, m.tabScroll = "subagents", parent.selection
			return m, cmd
		}
		m.view = m.returnView
		switch m.view {
		case viewSessions, viewOverview, viewUsage:
			return m.enterPage(m.view)
		default:
			return m, m.pageLoad()
		}
	case "p":
		m.sessTab, m.tabScroll = "replay", 0
		return m, m.loadReplay()
	case "enter", "o":
		if m.sessTab == "context" && m.context != nil && len(m.context.Points) > 0 {
			i := max(0, len(m.context.Points)-1-m.tabScroll)
			return m.jumpTo(m.context.Points[i].Seq)
		}
		if m.tracing() && m.tabScroll < len(m.traceRows()) {
			row := m.traceRows()[m.tabScroll]
			if key == "o" || isTurn(row) {
				return m.jumpTo(row.MessageSeq)
			}
			return m, m.inspectCall(row.Seq)
		}
		if m.sessTab == "files" && !m.changesOnly {
			files := m.fileGroups()
			if m.tabScroll < len(files) {
				f := files[m.tabScroll]
				for i, t := range m.tools {
					if t.Detail == f.path && (t.Kind == "file_edit" || t.Kind == "file_write" || t.Kind == "file_read" && f.edits+f.writes == 0) {
						m.sessTab, m.tabScroll = "trace", i
						return m, m.inspectCall(t.Seq)
					}
				}
			}
		}
		if m.sessTab == "subagents" && m.detail != nil && m.tabScroll < len(m.detail.Subagents) {
			child := m.detail.Subagents[m.tabScroll]
			m.branches = append(m.branches, branch{m.tail, m.tabScroll})
			return m.openSession(sessionRef{child.Agent, child.ID})
		}
	case "t":
		m.sessTab, m.tabScroll = "trace", 0
		return m, nil
	case "h", "[", "l", "]":
		tabs := m.visibleTabs()
		at := 0
		for i, t := range tabs {
			if t == m.sessTab {
				at = i
			}
		}
		if key == "h" || key == "[" {
			at = (at + len(tabs) - 1) % len(tabs)
		} else {
			at = (at + 1) % len(tabs)
		}
		m.sessTab, m.tabScroll = tabs[at], 0
		if m.sessTab == "replay" {
			return m, m.loadReplay()
		}
		return m, nil
	}
	page := m.sessionBodyHeight()
	if m.sessTab != "transcript" {
		bottom := max(0, len(m.traceRows())-1)
		if m.sessTab == "context" && m.context != nil {
			last := max(0, len(m.context.Points)-1)
			switch mo {
			case toTop:
				m.tabScroll = last
			case toBottom:
				m.tabScroll = 0
			default:
				m.tabScroll = min(last, max(0, m.tabScroll-mo.step(page)))
			}
			return m, nil
		}
		if m.sessTab == "files" && !m.changesOnly || m.sessTab == "subagents" {
			bottom = max(0, m.tabCount(m.sessTab)-1)
		} else if !m.tracing() {
			bottom = max(0, len(m.tabLines(m.bodyWidth()))-page)
		}
		switch mo {
		case toTop:
			m.tabScroll = 0
		case toBottom:
			m.tabScroll = bottom
		default:
			m.tabScroll = max(0, min(bottom, m.tabScroll+mo.step(page)))
		}
		return m, nil
	}
	if m.anchor != nil && (mo == toBottom || key == "f") {
		m.anchor, m.follow, m.scroll = nil, true, 0
		return m, m.loadTail(m.tail, -1)
	}
	// The transcript counts scroll up from its end, so down is negative.
	top := max(0, len(m.tailLines())-page)
	switch mo {
	case toTop:
		m.scroll = top
	case toBottom:
		m.scroll = 0
	default:
		m.scroll = max(0, min(top, m.scroll-mo.step(page)))
	}
	if key == "f" {
		m.follow = !m.follow
	}
	// Scrolling back up is reading history: stop following until the
	// reader returns to the end.
	if m.scroll > 0 {
		m.follow = false
	} else if mo == toBottom {
		m.follow = true
	}
	return m, nil
}

// sessionHeader is the fixed part of the page above the tab body.
func (m Model) sessionHeader(width int) []string {
	d := m.detail
	if d == nil {
		return []string{ui.Faint("Loading session…")}
	}
	title := ui.OneLine(d.Title)
	if title == "" {
		title = "(untitled)"
	}
	lines := []string{ui.Fit(ui.AgentChip(d.Agent)+"  "+ui.Ink(lipgloss.NewStyle().Bold(true).Render(title)), width)}
	meta := []string{ui.ShortPath(d.CWD)}
	if d.GitBranch != "" {
		meta = append(meta, "⎇ "+ui.Sanitize(d.GitBranch))
	}
	if len(d.Models) > 0 {
		models := make([]string, len(d.Models))
		for i, mod := range d.Models {
			models[i] = ui.Sanitize(mod)
		}
		meta = append(meta, strings.Join(models, ", "))
	}
	for _, r := range d.Relations {
		if r.Kind != "subagent_of" || r.Direction == "out" {
			short := ui.Sanitize(r.SessionID)
			if len(short) > 8 {
				short = short[:8]
			}
			meta = append(meta, ui.Sanitize(r.Kind)+" → "+short)
		}
	}
	lines = append(lines, ui.Fit(ui.Faint(strings.Join(meta, "  ·  ")), width))

	// At three cards per row the tiles alone can fill a short terminal.
	if m.tracing() || width < 96 || m.bodyHeight() < 22 {
		summary := fmt.Sprintf("%s · %s · %s tok · %s", ui.Plural(d.Messages, "msg"), ui.Plural(d.ToolCalls, "call"), ui.Tokens(tokens(d.Tokens)), ui.Cost(d.CostUSD, d.UnpricedTokens > 0))
		if m.bodyHeight() >= 14 {
			lines = append(lines, ui.Fit(ui.Dim(summary), width))
		}
		return append(lines, m.tabBar(width))
	}

	tiles := []ui.Tile{
		{Label: "Cost", Value: ui.Cost(d.CostUSD, d.UnpricedTokens > 0)},
		{Label: "Input", Value: ui.Tokens(d.Tokens.Input)},
		{Label: "Output", Value: ui.Tokens(d.Tokens.Output)},
		{Label: "Cache read", Value: ui.Tokens(d.Tokens.CacheRead)},
		{Label: "Messages", Value: ui.Count(d.Messages)},
		{Label: "Tool calls", Value: ui.Count(d.ToolCalls)},
	}
	if d.Lines != nil {
		tiles = append(tiles, ui.Tile{Label: "Lines changed", Value: ui.Fg("ok").Render("+"+ui.Count(int(d.Lines.Added))) + " " + ui.Fg("warn").Render("−"+ui.Count(int(d.Lines.Removed)))})
	}
	if d.SubagentTotal != nil {
		tiles = append(tiles, ui.Tile{Label: "Subagent cost", Value: ui.Cost(d.SubagentTotal.CostUSD, d.SubagentTotal.UnpricedTokens > 0)})
	}
	lines = append(lines, strings.Split(ui.TileRow(tiles, width, 17), "\n")...)
	lines = append(lines, ui.Fit(m.tokenMix(d.Tokens, width), width))
	lines = append(lines, m.tabBar(width))
	return lines
}

// tokenMix is the web page's stacked token bar with its legend.
func (m Model) tokenMix(t query.TokenTotals, width int) string {
	parts := []struct {
		label string
		n     int64
		mix   float64
	}{{"input", t.Input, 1}, {"output", t.Output, 0.65}, {"cache read", t.CacheRead, 0.35}, {"cache write", t.CacheWrite, 0.15}}
	total := t.Input + t.Output + t.CacheRead + t.CacheWrite
	if total == 0 {
		return ""
	}
	var legend []string
	for _, p := range parts {
		legend = append(legend, fmt.Sprintf("%s %s", p.label, ui.Tokens(p.n)))
	}
	leg := strings.Join(legend, "  ")
	barW := max(10, width-lipgloss.Width(leg)-2)
	var bar strings.Builder
	used := 0
	for i, p := range parts {
		cells := int(float64(p.n) / float64(total) * float64(barW))
		if i == len(parts)-1 {
			cells = barW - used
		}
		used += cells
		c := theme.Mix(theme.RGB("accent"), theme.RGB("surface-2"), p.mix)
		bar.WriteString(theme.FgHex(c).Render(strings.Repeat("█", max(0, cells))))
	}
	return bar.String() + "  " + ui.Faint(leg)
}

// tabBar lists the tabs with their counts, dropping the counts when the
// names alone are all that fit.
func (m Model) tabBar(width int) string {
	render := func(counts bool) string {
		var parts []string
		for _, t := range m.visibleTabs() {
			label := t
			if n := m.tabCount(t); counts && n >= 0 {
				label += " " + ui.Faint(ui.Count(n))
			}
			if t == m.sessTab {
				parts = append(parts, ui.Fg("accent").Bold(true).Render("▸ ")+ui.Fg("accent").Bold(true).Render(t)+strings.TrimPrefix(label, t))
			} else {
				parts = append(parts, "  "+ui.Dim(t)+strings.TrimPrefix(label, t))
			}
		}
		return strings.Join(parts, " ")
	}
	bar := render(true)
	if lipgloss.Width(bar) > width {
		bar = render(false)
	}
	if lipgloss.Width(bar) > width {
		tabs := m.visibleTabs()
		for i, t := range tabs {
			if t != m.sessTab {
				continue
			}
			bar = ui.Fg("accent").Bold(true).Render("▸ " + t)
			prev, next := tabs[(i+len(tabs)-1)%len(tabs)], tabs[(i+1)%len(tabs)]
			neighbors := ui.Dim("‹ "+prev+"   ") + bar + ui.Dim("   "+next+" ›")
			if lipgloss.Width(neighbors) <= width {
				bar = neighbors
			}
			break
		}
	}
	return ui.Fit(bar, width) + "\n" + ui.Fg("edge").Render(strings.Repeat("─", width))
}

// sessionBodyHeight is the rows left for the tab body under the header
// (and, on the transcript, under its following/paused line).
func (m Model) sessionBodyHeight() int {
	used := len(strings.Split(strings.Join(m.sessionHeader(m.bodyWidth()), "\n"), "\n"))
	if m.sessTab == "transcript" {
		used++
	}
	return max(1, m.bodyHeight()-used)
}

func (m Model) viewSession(width int) string {
	header := strings.Join(m.sessionHeader(width), "\n")
	h := m.sessionBodyHeight()
	var body []string
	if m.sessTab == "transcript" {
		lines := m.tailLines()
		end := max(0, len(lines)-m.scroll)
		body = lines[max(0, end-h):end]
		state := ui.Fg("ok").Render("● following")
		if !m.follow {
			state = ui.Faint(fmt.Sprintf("paused · %d lines up · G to follow", m.scroll))
		}
		header += "\n" + ui.Fit(state, width)
	} else if m.tracing() {
		body = m.traceLines(width, h)
	} else {
		lines := m.tabLines(width)
		start := min(m.tabScroll, max(0, len(lines)-h))
		if m.sessTab == "context" {
			start = 0
		}
		if m.sessTab == "files" || m.sessTab == "subagents" {
			i := m.tabScroll
			if m.sessTab == "subagents" && m.detail != nil && m.detail.SubagentTotal != nil {
				i += 2
			}
			if i < len(lines) && m.tabCount(m.sessTab) > 0 {
				lines[i] = ui.Fit(ui.Fg("accent").Render("▸ ")+lines[i], width)
				start = max(0, min(i-h/2, len(lines)-h))
			}
		}
		body = lines[start:min(len(lines), start+h)]
	}
	return header + "\n" + strings.Join(body, "\n")
}

// measure caps prose width, like the web UI's reading measure.
const measure = 100

// tailLines renders prompts in violet, replies in mint, meta entries as faint one-liners, and
// each message's tool calls as chips beneath it.
func (m Model) tailLines() []string {
	width := min(measure, max(20, m.bodyWidth()-4))
	if m.cache != nil && m.cache.tailLines != nil && m.cache.tailVer == m.tailVer && m.cache.tailWidth == width {
		return m.cache.tailLines
	}
	wrap := lipgloss.NewStyle().Width(width)
	byMsg := map[int][]query.ToolCallRow{}
	for _, t := range m.tools {
		byMsg[t.MessageSeq] = append(byMsg[t.MessageSeq], t)
	}
	var lines []string
	for _, msg := range m.transcript {
		text := strings.TrimSpace(msg.Text)
		chips := byMsg[msg.Seq]
		if text == "" && len(chips) == 0 {
			continue
		}
		switch {
		case text == "":
		case msg.Role == "user" && msg.Kind == "message":
			lines = appendWrapped(lines, wrap, ui.SanitizeMultiline(text), ui.Fg("assistant").Bold(true).Render("› "), ui.Fg("ink"))
		case msg.Role == "assistant":
			lines = appendWrapped(lines, wrap, ui.SanitizeMultiline(text), ui.Fg("accent").Bold(true).Render("‹ "), ui.Fg("ink"))
		default:
			// Meta entries (tool results, system notes) as one dim line.
			lines = append(lines, ui.Faint("· "+ui.Truncate(ui.OneLine(text), width)))
		}
		for _, t := range chips {
			name := ui.Fg(theme.Tool(t.Kind)).Render("⏵ " + ui.Sanitize(t.Name))
			detail := ui.Faint(ui.Truncate(ui.OneLine(t.Detail), max(0, width-lipgloss.Width(name)-4)))
			lines = append(lines, "  "+name+"  "+detail)
		}
		lines = append(lines, "")
	}
	if m.cache != nil {
		m.cache.tailVer, m.cache.tailWidth, m.cache.tailLines = m.tailVer, width, lines
	}
	return lines
}

func appendWrapped(lines []string, wrap lipgloss.Style, text, prefix string, style lipgloss.Style) []string {
	for i, line := range strings.Split(wrap.Render(text), "\n") {
		if i == 0 {
			lines = append(lines, prefix+style.Render(line))
		} else {
			lines = append(lines, "  "+style.Render(line))
		}
	}
	return lines
}

func (m Model) toolsOfKind(kind string) []query.ToolCallRow {
	var out []query.ToolCallRow
	for _, t := range m.tools {
		if t.Kind == kind {
			out = append(out, t)
		}
	}
	return out
}

type fileGroup struct {
	path                         string
	reads, edits, writes, failed int
}

func (m Model) fileGroups() []fileGroup {
	by := map[string]*fileGroup{}
	var order []string
	for _, t := range m.tools {
		if t.Detail == "" || (t.Kind != "file_read" && t.Kind != "file_edit" && t.Kind != "file_write") {
			continue
		}
		g, ok := by[t.Detail]
		if !ok {
			g = &fileGroup{path: t.Detail}
			by[t.Detail] = g
			order = append(order, t.Detail)
		}
		if t.Status == "error" {
			g.failed++
			continue
		}
		switch t.Kind {
		case "file_read":
			g.reads++
		case "file_edit":
			g.edits++
		case "file_write":
			g.writes++
		}
	}
	out := make([]fileGroup, 0, len(order))
	for _, p := range order {
		out = append(out, *by[p])
	}
	// Most changed first: a session's files are read far more than edited.
	sort.SliceStable(out, func(i, j int) bool { return out[i].edits+out[i].writes > out[j].edits+out[j].writes })
	return out
}

func statusText(s string) string {
	s = ui.Sanitize(s)
	switch s {
	case "", "ok", "success":
		return ui.Faint(s)
	}
	return ui.Fg("warn").Render(s)
}

func clock(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return "        "
	}
	return t.Local().Format("15:04:05")
}

// tabLines renders every tab except the transcript.
func (m Model) tabLines(width int) []string {
	none := func(s string) []string { return []string{ui.Faint(s)} }
	var lines []string
	switch m.sessTab {
	case "commands":
		cmds := m.toolsOfKind("shell")
		if len(cmds) == 0 {
			return none("No shell commands in this session.")
		}
		for _, c := range cmds {
			st := statusText(c.Status)
			lines = append(lines, ui.Faint(clock(c.At))+"  "+ui.Fg("tool-shell").Render("$")+" "+
				ui.Fit(ui.Ink(ui.OneLine(c.Detail)), width-14-lipgloss.Width(st))+" "+st)
		}
	case "tools":
		if len(m.tools) == 0 {
			return none("No tool calls in this session.")
		}
		counts := map[string]int{}
		for _, t := range m.tools {
			counts[t.Kind]++
		}
		var bars []ui.Bar
		for kind, n := range counts {
			bars = append(bars, ui.Bar{Label: kind, Value: float64(n), Text: ui.Count(n), Token: theme.Tool(kind)})
		}
		sort.Slice(bars, func(i, j int) bool { return bars[i].Value > bars[j].Value })
		lines = append(lines, strings.Split(ui.KindBars(bars, min(width, 80)), "\n")...)
		lines = append(lines, "")
		for _, t := range m.tools {
			name := ui.Fg(theme.Tool(t.Kind)).Render(ui.Fit(ui.Sanitize(t.Name), 14))
			st := statusText(t.Status)
			lines = append(lines, ui.Faint(clock(t.At))+"  "+name+" "+
				ui.Fit(ui.Dim(ui.OneLine(t.Detail)), width-26-lipgloss.Width(st))+" "+st)
		}
	case "files":
		groups := m.fileGroups()
		if len(groups) == 0 {
			return none("No file reads or edits in this session.")
		}
		for _, g := range groups {
			counts := ""
			if g.failed > 0 {
				counts += ui.Fg("warn").Render(fmt.Sprintf("%d failed ", g.failed))
			}
			if g.edits > 0 {
				counts += ui.Fg("tool-edit").Render(fmt.Sprintf("%d edit ", g.edits))
			}
			if g.writes > 0 {
				counts += ui.Fg("tool-write").Render(fmt.Sprintf("%d write ", g.writes))
			}
			if g.reads > 0 {
				counts += ui.Fg("tool-read").Render(fmt.Sprintf("%d read", g.reads))
			}
			lines = append(lines, ui.Fit(ui.Ink(ui.ClipPath(g.path, width-22)), width-22)+" "+counts)
		}
	case "artifacts":
		if m.detail == nil || len(m.detail.Artifacts) == 0 {
			return none("No artifacts linked to this session.")
		}
		for _, a := range m.detail.Artifacts {
			lines = append(lines, ui.Dim(ui.Fit(ui.Sanitize(a.Kind), 14))+" "+ui.Fit(ui.Ink(ui.Sanitize(a.Name)), width-30)+" "+ui.Faint(ui.Sanitize(a.Relation)))
		}
	case "subagents":
		if m.detail == nil || len(m.detail.Subagents) == 0 {
			return none("No subagents.")
		}
		if t := m.detail.SubagentTotal; t != nil {
			lines = append(lines, ui.Faint(fmt.Sprintf("%s · %s · %s across all descendants",
				ui.Plural(t.Sessions, "session"), ui.Plural(t.Messages, "message"), ui.Cost(t.CostUSD, t.UnpricedTokens > 0))), "")
		}
		for _, s := range m.detail.Subagents {
			kind := ui.Sanitize(s.SubagentType)
			if kind == "" {
				kind = "subagent"
			}
			if width < 78 {
				lines = append(lines, ui.Fit(ui.Fg("accent").Render("↳ ")+ui.OneLine(s.Title), width-2))
				continue
			}
			cost := ui.Cost(s.CostUSD, s.UnpricedTokens > 0)
			lines = append(lines, ui.Faint(localTime(s.CreatedAt))+"  "+ui.Dim(ui.Fit("↳ "+kind, 18))+" "+
				ui.Fit(ui.Ink(ui.OneLine(s.Title)), width-54-ui.Width(cost))+"  "+ui.Dim(ui.Plural(s.ToolCalls, "call")+" · "+ui.Tokens(tokens(s.Tokens)))+"  "+ui.Ink(cost))
		}
	case "events":
		if len(m.events) == 0 {
			return none("No events.")
		}
		for _, e := range m.events {
			dur := ""
			if e.DurationMs > 0 {
				dur = fmt.Sprintf("%.1fs", float64(e.DurationMs)/1000)
			}
			lines = append(lines, ui.Faint(clock(e.At))+"  "+ui.Fg("accent").Render(ui.Fit(ui.Sanitize(e.Kind), 12))+" "+
				ui.Fit(ui.Dim(ui.Sanitize(e.Label)), 18)+" "+statusText(ui.Fit(ui.Sanitize(e.Status), 8))+" "+ui.Faint(ui.Fit(dur, 7))+" "+
				ui.Faint(ui.Truncate(ui.OneLine(e.Detail), max(0, width-60))))
		}
	case "context":
		c := m.context
		if c == nil || len(c.Points) == 0 {
			return none("No model requests with usage in this session.")
		}
		values := make([]float64, len(c.Points))
		bySeq := map[int]int{}
		peak := int64(0)
		for i, p := range c.Points {
			values[i] = float64(p.PromptTokens)
			bySeq[p.Seq] = i
			peak = max(peak, p.PromptTokens)
		}
		var marks []int
		for _, e := range c.Compactions {
			// The compaction lands before the first request at or after it.
			for i, p := range c.Points {
				if p.Seq >= e.MessageSeq {
					marks = append(marks, i)
					break
				}
			}
		}
		last := c.Points[len(c.Points)-1].PromptTokens
		lines = append(lines, ui.Faint(fmt.Sprintf("context fill per model request · peak %s · last %s · %s",
			ui.Tokens(peak), ui.Tokens(last), ui.Plural(len(c.Compactions), "compaction"))), "")
		index := max(0, len(c.Points)-1-m.tabScroll)
		point := c.Points[index]
		lines[1] = ui.Fit(ui.Fg("accent").Render(fmt.Sprintf("Request %d/%d", index+1, len(c.Points)))+ui.Ink(fmt.Sprintf(" · #%d · %s prompt · %s output", point.Seq, ui.Tokens(point.PromptTokens), ui.Tokens(point.OutputTokens))), width)
		chartH := max(4, min(16, m.sessionBodyHeight()-4))
		lines = append(lines, strings.Split(m.canvas.Area(imgContext, values, marks, width, chartH), "\n")...)
		lines = append(lines, strings.Repeat(" ", index*(width-1)/max(1, len(c.Points)-1))+ui.Fg("accent").Render("▲"))
		lines = append(lines, ui.Faint(ui.Fit("first request", width-12)+"last request"))
	}
	return lines
}
