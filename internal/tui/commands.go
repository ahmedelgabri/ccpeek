package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The Commands page mirrors ui/src/pages/Commands.tsx: every shell
// command the agents ran, newest first, filterable by agent, text and
// date. enter opens the command's session.

type commandsFilter struct {
	agent, query string
	days         dateRange
}

type commandsMsg struct {
	filter commandsFilter
	limit  int
	rows   []query.CommandRow
}

const commandsPage = 200

func (m Model) loadCommands(limit int) tea.Cmd {
	f := m.cmdFilter
	return func() tea.Msg {
		rows, err := m.svc.Commands(m.ctx, query.CommandsFilter{Agent: f.agent, Query: f.query, Since: f.days.since(), Limit: limit})
		if err != nil {
			return errMsg{err}
		}
		return commandsMsg{filter: f, limit: limit, rows: rows}
	}
}

// commandRowLines is how many lines one command takes: the command, its
// context, and a divider.
const commandRowLines = 3

func (m Model) keyCommands(key string, mo motion) (Model, tea.Cmd) {
	switch key {
	case "/":
		m.input = textInput{active: true, value: m.cmdFilter.query}
		return m, nil
	case "a", "d", "x":
		switch key {
		case "a":
			m.cmdFilter.agent = cycle(m.agentNames(), m.cmdFilter.agent)
		case "d":
			m.cmdFilter.days = m.cmdFilter.days.next()
		case "x":
			m.cmdFilter = commandsFilter{}
		}
		m.cmdList = cursorList{}
		return m, m.loadCommands(commandsPage)
	case "enter":
		if m.cmdList.cursor < len(m.commands) {
			c := m.commands[m.cmdList.cursor]
			return m.openSession(sessionRef{c.Agent, c.SessionID})
		}
	}
	page := max(1, (m.bodyHeight()-4)/commandRowLines)
	m.cmdList.move(mo, len(m.commands), page)
	if m.cmdMore && m.cmdList.cursor >= len(m.commands)-5 {
		m.cmdMore = false // until the answer says otherwise
		return m, m.loadCommands(min(len(m.commands)+commandsPage, query.CommandsLimit.Max))
	}
	return m, nil
}

func (m Model) viewCommands(width int) string {
	f := m.cmdFilter
	lede := ""
	if len(m.commands) > 0 {
		lede = ui.Count(len(m.commands)) + " shown"
		if m.cmdMore {
			lede = ui.Count(len(m.commands)) + "+ shown"
		}
	}
	text := ui.Faint("filter…")
	if m.input.active {
		text = ui.Ink(m.input.value) + ui.Fg("accent").Render("▏")
	} else if f.query != "" {
		text = ui.Ink("“" + f.query + "”")
	}
	agent := ui.Faint("agents")
	if f.agent != "" {
		agent = ui.Ink(f.agent)
	}
	header := []string{
		ui.PageHeader("Commands", lede, width),
		ui.Fit(ui.Dim("a:")+agent+"   "+ui.Dim("/:")+text+"   "+ui.Dim("d:")+ui.Ink(f.days.label())+"   "+ui.Dim("x:")+ui.Faint("clear"), width),
		"",
	}
	if len(m.commands) == 0 {
		return strings.Join(append(header, ui.Faint("No commands match.")), "\n")
	}
	inner := max(1, width-1)
	var rows [][]string
	for _, c := range m.commands {
		cmd := ui.Fg("tool-shell").Render("$ ") + ui.Ink(ui.OneLine(ui.ShortPath(c.Command)))
		session := ui.Sanitize(c.SessionID)
		if len(session) > 8 {
			session = session[:8]
		}
		meta := ui.ShortPath(c.CWD) + "  ·  session " + session + "  ·  " + ui.When(c.At)
		rows = append(rows, []string{
			ui.AgentDot(c.Agent) + " " + ui.Fit(cmd, inner-2),
			"  " + ui.Faint(ui.Fit(meta, inner-2)),
			ui.Fg("edge").Render(strings.Repeat("─", inner-1)),
		})
	}
	lines := m.cmdList.window(rows, max(1, (m.bodyHeight()-len(header))/commandRowLines))
	return strings.Join(append(header, lines...), "\n")
}
