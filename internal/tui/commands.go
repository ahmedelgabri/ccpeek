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
	sameAs       int
	grouped      bool
	agent, query string
	days         dateRange
}

type commandsMsg struct {
	preview bool
	filter  commandsFilter
	limit   int
	rows    []query.CommandRow
}

const (
	commandsPage        = 200
	commandPreviewWidth = 100
)

func (m Model) loadCommands(limit int) tea.Cmd {
	return m.fetchCommands(m.cmdFilter, limit, false)
}

func (m Model) previewCommands() tea.Cmd {
	f := m.cmdFilter
	if m.view != viewCommands || m.bodyWidth() < commandPreviewWidth || !f.grouped || f.sameAs != 0 || m.cmdList.cursor >= len(m.commands) {
		return nil
	}
	c := m.commands[m.cmdList.cursor]
	if c.Runs <= 1 {
		return nil
	}
	f.sameAs = c.RunID
	return m.fetchCommands(f, 6, true)
}

func (m Model) fetchCommands(f commandsFilter, limit int, preview bool) tea.Cmd {
	return func() tea.Msg {
		rows, err := m.svc.Commands(m.ctx, query.CommandsFilter{Grouped: f.grouped && f.sameAs == 0, SameAs: f.sameAs, Agent: f.agent, Query: f.query, Since: f.days.since(), Limit: limit})
		if err != nil {
			return errMsg{err}
		}
		return commandsMsg{preview: preview, filter: f, limit: limit, rows: rows}
	}
}

// commandRowLines is how many lines one command takes: the command, its
// context, and a divider.
const commandRowLines = 3

func (m Model) keyCommands(key string, mo motion) (Model, tea.Cmd) {
	rows := m.commands
	switch key {
	case "b", "u":
		if key == "b" {
			m.cmdFilter.grouped = !m.cmdFilter.grouped
			m.cmdFilter.sameAs = 0
		} else if m.cmdFilter.sameAs != 0 {
			m.cmdFilter.sameAs = 0
		} else if m.cmdList.cursor < len(rows) {
			m.cmdFilter.sameAs = rows[m.cmdList.cursor].RunID
		}
		m.cmdList = cursorList{}
		return m, m.loadCommands(commandsPage)
	case "/":
		m.input = textInput{active: true, value: m.cmdFilter.query}
		return m, nil
	case "a", "d", "x":
		m.cmdFilter.sameAs = 0
		switch key {
		case "a":
			m.cmdFilter.agent = cycle(m.agentNames(), m.cmdFilter.agent)
		case "d":
			m.cmdFilter.days = m.cmdFilter.days.next()
		case "x":
			m.cmdFilter = commandsFilter{grouped: true}
		}
		m.cmdList = cursorList{}
		return m, m.loadCommands(commandsPage)
	case "enter", "t":
		if m.cmdList.cursor < len(rows) {
			c := rows[m.cmdList.cursor]
			if key == "t" {
				return m.openCall(sessionRef{c.Agent, c.SessionID}, c.ToolSeq)
			}
			return m.openSession(sessionRef{c.Agent, c.SessionID})
		}
	}
	page := max(1, (m.bodyHeight()-4)/commandRowLines)
	before := m.cmdList.cursor
	m.cmdList.move(mo, len(rows), page)
	if m.cmdMore && m.cmdList.cursor >= len(rows)-5 {
		m.cmdMore = false // until the answer says otherwise
		return m, m.loadCommands(min(len(m.commands)+commandsPage, query.CommandsLimit.Max))
	}
	if before != m.cmdList.cursor {
		m.cmdPreview = nil
		return m, m.previewCommands()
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
	commands := m.commands
	if f.sameAs != 0 {
		header[2] = ui.Fit(ui.Fg("accent").Render("Run history")+" · u back", width)
	} else if f.grouped {
		header[2] = ui.Fit("Exact commands · by frequency · u runs · b all", width)
	}
	if len(commands) == 0 {
		return strings.Join(append(header, ui.Faint("No commands match.")), "\n")
	}
	split := width >= commandPreviewWidth && f.grouped && f.sameAs == 0
	layout := ui.Preview(width)
	inner := max(1, width-1)
	if split {
		inner = layout.ListWidth - 1
	}
	var rows [][]string
	for _, c := range commands {
		cmd := ui.Fg("tool-shell").Render("$ ") + ui.Ink(ui.OneLine(ui.ShortPath(c.Command)))
		session := ui.Sanitize(c.SessionID)
		if len(session) > 8 {
			session = session[:8]
		}
		if c.Runs > 0 {
			bars := ""
			if width >= 70 {
				bars = ui.Fit(ui.Fg("accent").Render(strings.Repeat("━", max(1, 10*c.Runs/max(1, commands[0].Runs)))), 11)
			}
			cmd = ui.Fg("accent").Render(ui.Fit("×"+ui.Count(c.Runs), 6)) + bars + cmd
		}
		title := ui.OneLine(c.SessionTitle)
		if title == "" {
			title = "session " + session
		}
		meta := strings.Join(nonEmpty(ui.When(c.At), statusText(c.Status), title, ui.ShortPath(c.CWD)), "  ·  ")
		rows = append(rows, []string{
			ui.AgentDot(c.Agent) + " " + ui.Fit(cmd, inner-2),
			"  " + ui.Faint(ui.Fit(meta, inner-2)),
			ui.Fg("edge").Render(strings.Repeat("─", inner-1)),
		})
	}
	lines := m.cmdList.window(rows, max(1, (m.bodyHeight()-len(header))/commandRowLines))
	if !split || m.cmdList.cursor >= len(commands) {
		return strings.Join(append(header, lines...), "\n")
	}
	c := commands[m.cmdList.cursor]
	w := layout.DetailWidth
	preview := []string{ui.Dim("Run history · " + ui.Plural(c.Runs, "run")), ui.Fit(ui.Ink("$ "+ui.OneLine(c.Command)), w), ""}
	runs := m.cmdPreview
	if len(runs) == 0 {
		runs = []query.CommandRow{c}
	}
	for _, run := range runs {
		if len(preview)+3 > m.bodyHeight()-len(header) {
			break
		}
		label := ui.OneLine(run.SessionTitle)
		if label == "" {
			label = ui.Sanitize(run.SessionID)
		}
		preview = append(preview, ui.Fit(ui.AgentDot(run.Agent)+" "+label, w),
			ui.Fit(ui.Dim(strings.Join(nonEmpty(ui.When(run.At), run.Agent, statusText(run.Status)), " · ")), w),
			ui.Fit(ui.Faint(ui.ShortPath(run.CWD)), w))
	}
	return strings.Join(header, "\n") + "\n" + layout.Render(lines, preview)
}
