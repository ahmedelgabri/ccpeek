package tui

import (
	"fmt"
	"math"
	"slices"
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
	return m, tea.Batch(cmd, m.loadReplay())
}

func (m Model) openAt(ref sessionRef, anchor *int) (Model, tea.Cmd) {
	if m.view != viewTail {
		m.returnView = m.view
		m.branches = nil
		m.folded = map[string]bool{}
	}
	m.tail, m.anchor, m.anchorPending, m.steps = ref, anchor, anchor != nil, nil
	m.readingLens, m.expandedActivity = 0, map[int]bool{}
	if anchor != nil {
		m.expandedActivity[*anchor] = true
	}
	m.transcript, m.scroll, m.follow = nil, 0, true
	m.detail, m.tools, m.toolsLoaded, m.events, m.context = nil, nil, false, nil, nil
	m.tailVer++
	m.sessTab, m.tabScroll = "transcript", 0
	m.traceDetail = nil
	m.pendingCall = nil
	m.changesOnly = false
	m.changePath, m.fromReading, m.readingCall = "", false, 0
	m.view = viewTail
	return m, m.reloadSession(-1)
}

// reloadSession refreshes the open session; from is the changed
// transcript suffix (-1: all of it).
func (m Model) reloadSession(from int) tea.Cmd {
	ref := m.tail
	cmds := []tea.Cmd{m.loadTail(ref, from), m.loadDetail(ref), m.loadTools(ref)}
	switch m.sessTab {
	case "replay", "trace":
		cmds = append(cmds, m.loadReplay())
	case "events":
		cmds = append(cmds, m.loadEvents(ref))
	case "context":
		cmds = append(cmds, m.loadContext(ref))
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
			return len(m.branchTree().rows)
		}
	case "events":
		if d != nil && len(d.Events) > 0 {
			n := 0
			for _, c := range d.Events {
				n += c
			}
			return n
		}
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

func (m Model) visibleCalls() ([]int, int) {
	end := len(m.tailLines()) - m.scroll
	var calls []int
	for line := max(0, end-m.sessionBodyHeight()); line < end; line++ {
		calls = append(calls, m.cache.toolLines[line]...)
	}
	return calls, max(0, slices.Index(calls, m.readingCall))
}

func (m Model) keySession(key string, mo motion) (Model, tea.Cmd) {
	if m.fromReading {
		if key == "esc" && m.sessTab == "trace" {
			m.sessTab, m.tabScroll, m.fromReading = "transcript", 0, false
			return m, nil
		}
		if key == "h" || key == "l" || key == "p" || key == "o" {
			m.fromReading = false
		}
	}
	if m.sessTab == "transcript" {
		switch key {
		case "v":
			m.readingLens = (m.readingLens + 1) % len(readingLenses)
			m.tailVer++
			m.scroll = 0
			if !m.follow {
				m.scroll = max(0, len(m.tailLines())-m.sessionBodyHeight())
			}
			return m, nil
		case "z", "enter":
			m.toggleActivity()
			return m, nil
		case "!":
			for i := 1; i <= len(m.tools); i++ {
				pos := (m.readingCall + i) % len(m.tools)
				if m.tools[pos].Status == "error" {
					return m.jumpToCall(pos)
				}
			}
			return m, nil
		}
	}
	if m.sessTab == "transcript" && (key == "n" || key == "N" || key == "i") {
		visible, idx := m.visibleCalls()
		if len(visible) == 0 {
			return m, nil
		}
		switch key {
		case "n":
			idx = (idx + 1) % len(visible)
		case "N":
			idx = (idx + len(visible) - 1) % len(visible)
		}
		m.readingCall = visible[idx]
		if key == "i" {
			m.sessTab, m.tabScroll, m.fromReading = "trace", m.readingCall, true
			return m, tea.Batch(m.loadReplay(), m.inspectCall(m.tools[m.readingCall].Seq))
		}
		return m, nil
	}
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
	if m.sessTab == "context" && m.context != nil && (key == "[" || key == "]") {
		points := m.context.Points
		step := 1
		if key == "[" {
			step = -1
		}
		for i := len(points) - 1 - m.tabScroll + step; i >= 0 && i < len(points); i += step {
			if points[i].AfterCompaction {
				m.tabScroll = len(points) - 1 - i
				break
			}
		}
		return m, nil
	}
	if m.sessTab == "subagents" && key == "z" {
		rows := m.branchTree().rows
		if m.tabScroll < len(rows) && len(rows[m.tabScroll].session.Children) > 0 {
			if m.folded == nil {
				m.folded = map[string]bool{}
			}
			id := rows[m.tabScroll].session.ID
			m.folded[id] = !m.folded[id]
		}
		return m, nil
	}
	if m.sessTab == "trace" && (key == "[" || key == "]") && m.tabScroll < len(m.tools) {
		var kinds []string
		seen := map[string]bool{}
		for _, t := range m.tools {
			if !seen[t.Kind] {
				kinds = append(kinds, t.Kind)
				seen[t.Kind] = true
			}
		}
		kind := stepIn(kinds, m.tools[m.tabScroll].Kind, key == "]")
		nearest := -1
		for i, t := range m.tools {
			if t.Kind != kind {
				continue
			}
			if nearest < 0 || max(i-m.tabScroll, m.tabScroll-i) < max(nearest-m.tabScroll, m.tabScroll-nearest) {
				nearest = i
			}
		}
		if nearest >= 0 {
			m.tabScroll = nearest
		}
		return m, nil
	}
	if m.sessTab == "transcript" && (key == "[" || key == "]") {
		return m, m.movePrompt(key == "]")
	}
	switch key {
	case "=":
		if d := m.traceDetail; m.sessTab == "trace" && m.tabScroll < len(m.tools) && d != nil && d.Seq == m.tools[m.tabScroll].Seq && d.NextSameSeq != nil {
			for i, t := range m.tools {
				if t.Seq == *d.NextSameSeq {
					m.tabScroll = i
					return m, m.inspectCall(t.Seq)
				}
			}
		}
		return m, nil
	case "c", "z":
		if m.sessTab == "files" {
			files := m.fileGroups()
			if m.changesOnly {
				rows := m.traceRows()
				if m.tabScroll < len(rows) {
					m.changePath = rows[m.tabScroll].Detail
				}
				m.tabScroll = 0
				for i, f := range files {
					if f.path == m.changePath {
						m.tabScroll = i
						break
					}
				}
				m.changesOnly, m.changePath = false, ""
			} else {
				if key == "z" && m.tabScroll < len(files) {
					m.changePath = files[m.tabScroll].path
				}
				m.changesOnly, m.tabScroll = true, 0
				if rows := m.traceRows(); len(rows) > 0 {
					return m, m.inspectCall(rows[0].Seq)
				}
			}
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
		m.tail, m.anchor, m.anchorPending, m.pendingCall, m.replay = sessionRef{}, nil, false, nil, nil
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
			if isTurn(row) {
				return m.jumpTo(row.MessageSeq)
			}
			if key == "o" {
				for i, c := range m.tools {
					if c.Seq == row.Seq {
						return m.jumpToCall(i)
					}
				}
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
						return m, tea.Batch(m.inspectCall(t.Seq), m.loadReplay())
					}
				}
			}
		}
		if m.sessTab == "subagents" {
			rows := m.branchTree().rows
			if m.tabScroll >= len(rows) {
				return m, nil
			}
			child := rows[m.tabScroll].session
			m.branches = append(m.branches, branch{m.tail, m.tabScroll})
			return m.openSession(sessionRef{child.Agent, child.ID})
		}
	case "t":
		pos := 0
		if rows := m.traceRows(); m.tracing() && m.tabScroll < len(rows) && !isTurn(rows[m.tabScroll]) {
			for i, t := range m.tools {
				if t.Seq == rows[m.tabScroll].Seq {
					pos = i
					break
				}
			}
		} else if m.sessTab == "transcript" && m.anchor != nil {
			for i, t := range m.tools {
				if t.MessageSeq >= *m.anchor {
					pos = i
					break
				}
			}
		}
		m.sessTab, m.tabScroll = "trace", pos
		return m, m.loadReplay()
	case "h", "[", "l", "]":
		m.sessTab, m.tabScroll = stepIn(m.visibleTabs(), m.sessTab, key == "l" || key == "]"), 0
		switch m.sessTab {
		case "subagents":
			return m.previewBranch()
		case "replay", "trace":
			return m, m.loadReplay()
		case "events":
			return m, m.loadEvents(m.tail)
		case "context":
			return m, m.loadContext(m.tail)
		}
		return m, nil
	}
	page := m.sessionBodyHeight()
	if m.sessTab != "transcript" {
		bottom := max(0, len(m.traceRows())-1)
		if m.sessTab == "context" && m.context != nil {
			last := max(0, len(m.context.Points)-1)
			m.tabScroll = mo.fromEnd(m.tabScroll, last, page)
			return m, nil
		}
		if m.sessTab == "files" && !m.changesOnly || m.sessTab == "subagents" {
			bottom = max(0, m.tabCount(m.sessTab)-1)
		} else if !m.tracing() {
			bottom = max(0, len(m.tabLines(m.bodyWidth()))-page)
		}
		m.tabScroll = mo.position(m.tabScroll, bottom, page)
		if mo != noMotion && m.sessTab == "subagents" {
			return m.previewBranch()
		}
		if mo != noMotion && m.sessTab == "files" && m.changesOnly {
			if rows := m.traceRows(); m.tabScroll < len(rows) {
				return m, m.inspectCall(rows[m.tabScroll].Seq)
			}
		}
		return m, nil
	}
	if m.anchor != nil && (mo == toBottom || key == "f") {
		m.anchor, m.anchorPending, m.follow, m.scroll = nil, false, true, 0
		return m, m.loadTail(m.tail, -1)
	}
	if mo != noMotion {
		m.anchorPending = false
	}
	// The transcript counts scroll up from its end, so down is negative.
	top := max(0, len(m.tailLines())-page)
	m.scroll = mo.fromEnd(m.scroll, top, page)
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
	}{
		{"input", t.Input, theme.TokenMix["input"]},
		{"output", t.Output, theme.TokenMix["output"]},
		{"cache read", t.CacheRead, theme.TokenMix["cacheRead"]},
		{"cache write", t.CacheWrite, theme.TokenMix["cacheWrite"]},
	}
	total := t.Input + t.Output + t.CacheRead + t.CacheWrite
	if total == 0 {
		return ""
	}
	var legend []string
	for _, p := range parts {
		if p.n > 0 {
			legend = append(legend, fmt.Sprintf("%s %s", p.label, ui.Tokens(p.n)))
		}
	}
	leg := strings.Join(legend, "  ")
	barW := max(10, width-lipgloss.Width(leg)-2)
	var bar strings.Builder
	// Round cumulative boundaries so a zero last category never gets the remainder.
	used := 0
	var cumulative int64
	for _, p := range parts {
		if p.n == 0 {
			continue
		}
		cumulative += p.n
		end := int(math.Round(float64(cumulative) / float64(total) * float64(barW)))
		cells := end - used
		used = end
		c := theme.Mix(theme.RGB("accent"), theme.RGB("surface-2"), p.mix)
		bar.WriteString(theme.FgHex(c).Render(strings.Repeat("█", max(0, cells))))
	}
	return bar.String() + "  " + ui.Faint(leg)
}

func (m Model) tabBar(width int) string {
	var tabs []ui.Tab
	for _, t := range m.visibleTabs() {
		tab := ui.Tab{Label: t, Active: t == m.sessTab}
		if n := m.tabCount(t); n >= 0 {
			tab.Count = ui.Count(n)
		}
		tabs = append(tabs, tab)
	}
	return ui.Tabs(tabs, width) + "\n" + ui.Fg("edge").Render(strings.Repeat("─", width))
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
		start := max(0, end-h)
		body = append([]string(nil), lines[start:end]...)
		calls, idx := m.visibleCalls()
		if len(calls) > 0 {
			selected := calls[idx]
			for j, line := range body {
				if ids := m.cache.toolLines[start+j]; slices.Contains(ids, selected) {
					if len(ids) > 1 {
						line += " " + ui.Faint(fmt.Sprintf("%d/%d", slices.Index(ids, selected)+1, len(ids)))
					}
					body[j] = ui.Fg("accent").Render("▸ ") + strings.TrimPrefix(line, "  ")
				}
			}
		}
		if width >= 110 && len(m.cache.prompts) > 0 {
			rail := m.readingRail(start, h)
			body = []string{lipgloss.JoinHorizontal(lipgloss.Top, rail, strings.Join(body, "\n"))}
		}
		state := ui.Fg("ok").Render("● following")
		if !m.follow {
			state = ui.Faint(fmt.Sprintf("paused · %d lines up · G to follow", m.scroll))
		}
		header += "\n" + ui.Fit(ui.Faint(readingLenses[m.readingLens]+" · ")+state, width)
	} else if m.tracing() {
		if rows := m.traceRows(); m.sessTab == "files" && width >= 96 && m.tabScroll < len(rows) {
			call := rows[m.tabScroll]
			left := width / 3
			list := m.tabLines(left)
			selected := 0
			for i, f := range m.fileGroups() {
				if f.path == call.Detail {
					selected = i
					list[i] = ui.Fg("accent").Render("▸ ") + list[i]
					break
				}
			}
			start := max(0, min(selected-h/2, len(list)-h))
			detail := m.traceLines(width-left-2, h)
			return header + "\n" + lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(left).Render(strings.Join(list[start:min(len(list), start+h)], "\n")), "  ", strings.Join(detail, "\n"))
		}
		body = m.traceLines(width, h)
	} else {
		lines := m.tabLines(width)
		start := min(m.tabScroll, max(0, len(lines)-h))
		if m.sessTab == "context" || m.sessTab == "subagents" {
			start = 0
		}
		if m.sessTab == "files" {
			i := m.tabScroll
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

type readingPrompt struct {
	line, seq, calls, failed int
	title                    string
}

const railWidth = 30

func (m Model) readingRail(start, h int) string {
	items := m.cache.prompts
	at := 0
	for i, p := range items {
		if p.line <= start {
			at = i
		}
	}
	size := max(1, (h-1)/2)
	from := max(0, min(at-size/2, len(items)-size))
	rows := []string{ui.Microlabel("Loaded prompts")}
	for j, p := range items[from:min(len(items), from+size)] {
		name := ui.Fit(fmt.Sprintf("#%d  %s", p.seq, p.title), railWidth-3)
		if from+j == at {
			name = ui.Fg("accent").Bold(true).Render(name)
		}
		meta := ""
		if m.readingLens == 0 {
			meta = ui.Faint("  " + ui.Plural(p.calls, "call"))
		}
		if p.failed > 0 {
			meta += ui.Fg("warn").Render(fmt.Sprintf(" · %d failed", p.failed))
		}
		rows = append(rows, name, meta)
	}
	return lipgloss.NewStyle().Width(railWidth).Render(strings.Join(rows, "\n"))
}

var readingLenses = []string{"All", "Talk", "Prompts", "Tools", "Events"}

// The leading part of a group can fall out of the live tail.
func (m *Model) toggleActivity() {
	end := len(m.tailLines()) - m.scroll
	start := max(0, end-m.sessionBodyHeight())
	target := -1
	for line := start; line < end; line++ {
		if _, ok := m.cache.activityLines[line]; ok {
			if target < 0 {
				target = line
			}
			if slices.Contains(m.cache.toolLines[line], m.readingCall) {
				target = line
				break
			}
		}
	}
	if target < 0 {
		return
	}
	group := m.cache.activityLines[target]
	m.expandedActivity[group] = !m.expandedActivity[group]
	m.tailVer++
	m.scroll = max(0, len(m.tailLines())-m.sessionBodyHeight()-start)
	m.follow = false
}

func (m Model) tailLines() []string {
	width := m.bodyWidth() - 4
	if m.bodyWidth() >= 110 {
		width -= railWidth
	}
	width = min(measure, max(20, width))
	if m.cache != nil && m.cache.tailLines != nil && m.cache.tailVer == m.tailVer && m.cache.tailWidth == width {
		return m.cache.tailLines
	}
	wrap := lipgloss.NewStyle().Width(width)
	var prompts []readingPrompt
	toolLines := map[int][]int{}
	activityLines := map[int]int{}
	byMsg := map[int][]int{}
	for i, t := range m.tools {
		byMsg[t.MessageSeq] = append(byMsg[t.MessageSeq], i)
	}
	lens := readingLenses[m.readingLens]
	var lines []string
	for rest := m.transcript; len(rest) > 0; {
		first := rest[0]
		t := first.Timeline
		n := 1
		for n < len(rest) && rest[n].Timeline.Group == t.Group {
			n++
		}
		group := rest[:n]
		rest = rest[n:]
		prompt := t.Type == "prompt"
		speech := prompt || t.Type == "reply"
		if lens == "Prompts" && !prompt || lens == "Talk" && !speech {
			continue
		}
		var ids []int
		failures := 0
		for _, msg := range group {
			for _, i := range byMsg[msg.Seq] {
				ids = append(ids, i)
				if m.tools[i].Status == "error" {
					failures++
				}
			}
		}
		text := strings.TrimSpace(first.Text)
		expanded := m.expandedActivity[t.Group] && lens == "All"
		if speech && lens != "Tools" && lens != "Events" {
			name := ui.Faint(ui.OneLine(m.tail.agent))
			if prompt {
				if text == "" {
					text = ui.Plural(promptImages(first), "image")
				}
				prompts = append(prompts, readingPrompt{line: len(lines), seq: first.Seq, title: ui.OneLine(text)})
				name = ui.Fg("accent").Bold(true).Render("› You")
			}
			lines = append(lines, ui.Fit(name+ui.Faint(fmt.Sprintf("  #%d  %s", first.Seq, clock(first.CreatedAt))), width))
			if !expanded || len(t.Parts) == 0 {
				lines = appendWrapped(lines, wrap, ui.SanitizeMultiline(text), "  ", ui.Fg("ink"))
			}
			if images := promptImages(first); prompt && images > 0 && first.Text != "" {
				lines = append(lines, ui.Faint("  "+ui.Plural(images, "image")))
			}
		}
		if lens == "All" && len(prompts) > 0 {
			p := &prompts[len(prompts)-1]
			p.calls += len(ids)
			p.failed += failures
		}
		if lens == "All" && (t.Summary != "" || len(ids) > 0 || n > 1 || !speech) {
			summary := t.Summary
			if len(ids) > 0 {
				summary = strings.TrimSuffix(ui.Plural(len(ids), "call")+" · "+summary, " · ")
			}
			if summary == "" {
				summary = "Activity"
			}
			marker := "▹ "
			if expanded {
				marker = "▾ "
			} else {
				toolLines[len(lines)] = ids
			}
			if t.Alert != "" {
				summary = t.Alert + " · " + summary
			}
			note := ui.Faint(marker + ui.OneLine(summary))
			if failures > 0 {
				note = ui.Fg("warn").Render(fmt.Sprintf("%d failed · ", failures)) + note
			}
			activityLines[len(lines)] = t.Group
			lines = append(lines, "  "+ui.Fit(note, width-2))
		}
		if expanded || lens == "Tools" || lens == "Events" {
			for _, msg := range group {
				lines = m.appendActivity(lines, msg, byMsg[msg.Seq], toolLines, width)
			}
		}
		if speech && lens != "Tools" && lens != "Events" {
			lines = append(lines, "")
		}
	}
	if m.cache != nil {
		m.cache.activityLines = activityLines
		m.cache.prompts = prompts
		m.cache.toolLines = toolLines
		m.cache.tailVer, m.cache.tailWidth, m.cache.tailLines = m.tailVer, width, lines
	}
	return lines
}

func promptImages(msg query.TranscriptMessage) int {
	count := 0
	for _, img := range msg.Images {
		if !img.Result {
			count++
		}
	}
	return count
}

func (m Model) appendActivity(lines []string, msg query.TranscriptMessage, chips []int, toolLines map[int][]int, width int) []string {
	meta := msg.Timeline
	lens := readingLenses[m.readingLens]
	wrap := lipgloss.NewStyle().Width(width)
	if lens == "Tools" && len(chips) == 0 {
		return lines
	}
	if lens == "Events" && len(meta.Events) == 0 && meta.Context == "" && (meta.Type == "prompt" || meta.Type == "reply" || meta.Type == "result" || meta.Type == "activity") {
		return lines
	}
	addCall := func(i int) {
		t := m.tools[i]
		toolLines[len(lines)] = []int{i}
		name := ui.Faint(ui.OneLine(t.Name))
		if t.Status == "error" {
			name = ui.Fg("warn").Render("Failed " + ui.OneLine(t.Name))
		}
		lines = append(lines, "  "+ui.Fit(name+ui.Faint("  "+ui.OneLine(t.Detail)), width))
	}
	note := func(s string) {
		if s != "" {
			lines = appendWrapped(lines, wrap, ui.SanitizeMultiline(s), "  ", ui.Fg("ink-faint"))
		}
	}
	if lens != "Tools" {
		if meta.Label != "" || meta.ResultOf != nil {
			label := meta.Label
			if meta.ResultOf != nil {
				label += fmt.Sprintf(" · call #%d", *meta.ResultOf)
			}
			note(fmt.Sprintf("#%d  %s", msg.Seq, label))
		}
		if meta.Type != "prompt" && meta.Type != "reply" {
			note(msg.Text)
		}
		note(meta.Context)
		images := len(msg.Images)
		if meta.Type == "prompt" {
			images -= promptImages(msg)
		}
		if images > 0 {
			note(ui.Plural(images, "image"))
		}
	}
	pos := 0
	if lens == "All" && len(meta.Parts) > 0 {
		for _, part := range meta.Parts {
			switch part.Type {
			case "text":
				lines = appendWrapped(lines, wrap, ui.SanitizeMultiline(part.Text), "  ", ui.Fg("ink"))
			case "thinking":
				note("Thinking · " + part.Text)
			case "call":
				if pos < len(chips) {
					addCall(chips[pos])
					pos++
				}
			}
		}
	} else if lens == "All" && msg.Thinking != "" {
		note("Thinking · " + msg.Thinking)
	}
	if lens != "Events" {
		for _, i := range chips[pos:] {
			addCall(i)
		}
	}
	if lens != "Tools" {
		for _, e := range meta.Events {
			kind := strings.ReplaceAll(e.Kind, "_", " ")
			if kind == "compaction" && meta.Type == "compaction" {
				kind = ""
			}
			note(strings.TrimSpace(strings.Join([]string{kind, e.Label, e.Status, e.Detail}, " ")))
		}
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
			pathWidth := max(width/2, width-ui.Width(counts)-3)
			lines = append(lines, ui.Fit(ui.Ink(ui.ClipPath(g.path, pathWidth)), pathWidth)+" "+counts)
		}
	case "artifacts":
		if m.detail == nil || len(m.detail.Artifacts) == 0 {
			return none("No artifacts linked to this session.")
		}
		for _, a := range m.detail.Artifacts {
			lines = append(lines, ui.Dim(ui.Fit(ui.Sanitize(a.Kind), 14))+" "+ui.Fit(ui.Ink(ui.Sanitize(a.Name)), width-30)+" "+ui.Faint(ui.Sanitize(a.Relation)))
		}
	case "subagents":
		return m.branchLines(width)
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
		var marks []int
		peak := int64(0)
		for i, p := range c.Points {
			values[i] = float64(p.PromptTokens)
			peak = max(peak, p.PromptTokens)
			if p.AfterCompaction {
				marks = append(marks, i)
			}
		}
		last := c.Points[len(c.Points)-1].PromptTokens
		lines = append(lines, ui.Faint(fmt.Sprintf("Prompt · peak %s · last %s · %s",
			ui.Tokens(peak), ui.Tokens(last), ui.Plural(len(c.Compactions), "compaction"))), "")
		index := max(0, len(c.Points)-1-m.tabScroll)
		point := c.Points[index]
		lines[1] = ui.Fit(ui.Fg("accent").Render(fmt.Sprintf("Request %d/%d", index+1, len(c.Points)))+ui.Ink(fmt.Sprintf(" · #%d · %s prompt · %s output", point.Seq, ui.Tokens(point.PromptTokens), ui.Tokens(point.OutputTokens))), width)
		if point.AfterCompaction && index > 0 {
			before := c.Points[index-1].PromptTokens
			lines = append(lines, ui.Fit(ui.Fg("warn").Render(fmt.Sprintf("Compaction · %s → %s (%+d)", ui.Tokens(before), ui.Tokens(point.PromptTokens), point.PromptTokens-before)), width))
		}
		if point.Preview != "" {
			lines = append(lines, ui.Fit(ui.Dim(ui.OneLine(point.Preview)), width))
		}
		chartH := max(1, min(14, m.sessionBodyHeight()-len(lines)-2))
		lines = append(lines, strings.Split(m.canvas.Area(imgContext, values, marks, width, chartH), "\n")...)
		lines = append(lines, strings.Repeat(" ", charts.Column(index, len(c.Points), width))+ui.Fg("accent").Render("▲"))
		lines = append(lines, ui.Axis("first request", "last request", width))
	}
	return lines
}
