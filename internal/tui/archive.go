package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

type archiveState struct {
	projects            []query.Project
	live                []query.SessionSummary
	hits                []query.SearchHit
	query, scope, agent string
	list                cursorList
	preview             []string
	selected            sessionRef
	request             *previewRequest
}

type projectsMsg []query.Project
type monitorMsg []query.SessionSummary
type hitsMsg struct {
	query, scope, agent string
	hits                []query.SearchHit
}
type previewRequest struct {
	page  view
	index int
}
type previewMsg struct {
	request *previewRequest
	lines   []string
}

func (m Model) loadArchive() tea.Cmd {
	a := m.archive
	return func() tea.Msg {
		switch m.view {
		case viewProjects:
			data, err := m.svc.Projects(m.ctx)
			if err != nil {
				return errMsg{err}
			}
			return projectsMsg(data)
		case viewLive:
			data, err := m.svc.Sessions(m.ctx, query.SessionsFilter{Limit: 40, Activity: true, Subagents: true})
			if err != nil {
				return errMsg{err}
			}
			return monitorMsg(data)
		default:
			hits, err := m.svc.Search(m.ctx, a.query, query.SearchFilter{Limit: 100, Agent: a.agent, Scope: a.scope})
			if err != nil {
				return errMsg{err}
			}
			return hitsMsg{a.query, a.scope, a.agent, hits}
		}
	}
}

func (m Model) archiveCount() int {
	switch m.view {
	case viewProjects:
		return len(m.archive.projects)
	case viewLive:
		return len(m.archive.live)
	default:
		return len(m.archive.hits)
	}
}

func (m Model) selectArchive(mo motion) (Model, tea.Cmd) {
	a := &m.archive
	a.list.move(mo, m.archiveCount(), m.archivePage())
	i := a.list.cursor
	a.preview = nil
	a.request = nil
	if m.archiveCount() == 0 {
		return m, nil
	}
	req := &previewRequest{m.view, i}
	a.request = req
	return m, func() tea.Msg {
		var lines []string
		switch m.view {
		case viewProjects:
			p := a.projects[i]
			cost := "No usage recorded"
			if u := p.Usage; u != nil {
				cost = ui.Tokens(tokens(u.Tokens)) + " tokens  " + ui.Cost(u.CostUSD, u.HasUnpriced)
			}
			lines = append(lines, ui.Ink(ui.ShortPath(p.Path)), ui.Dim(ui.Plural(p.Sessions, "session")+"  "+cost), "", ui.Faint("LATEST SESSIONS"))
			rows, err := m.svc.Sessions(m.ctx, query.SessionsFilter{Project: p.Path, Subagents: true, Limit: 12})
			if err != nil {
				return errMsg{err}
			}
			for _, s := range rows {
				lines = append(lines, ui.AgentChip(s.Agent)+" "+ui.OneLine(s.Title))
			}
		case viewLive:
			s := a.live[i]
			lines = append(lines, ui.Ink(ui.OneLine(s.Title)), ui.Dim(ui.ShortPath(s.CWD)), activityStrip(s.RecentTools))
			msgs, err := m.svc.Transcript(m.ctx, s.Agent, s.ID, query.TranscriptOptions{FromSeq: max(0, s.Messages-1), Limit: 1})
			if err != nil {
				return errMsg{err}
			}
			if len(msgs) > 0 {
				msg := msgs[0]
				lines = append(lines, ui.Faint(fmt.Sprintf("LATEST MESSAGE · %s · #%d", ui.OneLine(msg.Role), msg.Seq)), ui.Truncate(ui.OneLine(msg.Text), 160), "")
			}
			lines = append(lines, ui.Faint("RECENT CALLS"))
			rows, err := m.svc.SessionTools(m.ctx, s.Agent, s.ID, query.ToolsFilter{Limit: 5, Offset: max(0, s.ToolCalls-5)})
			if err != nil {
				return errMsg{err}
			}
			if len(rows) == 0 {
				lines = append(lines, "No tool calls recorded.")
			}
			for j := len(rows) - 1; j >= 0; j-- {
				t := rows[j]
				lines = append(lines, ui.Fg(theme.Tool(t.Kind)).Render(ui.OneLine(t.Name))+" "+statusText(t.Status), "  "+ui.OneLine(t.Detail))
			}
		case viewFind:
			h := a.hits[i]
			lines = append(lines, ui.Ink(ui.OneLine(h.Title)), ui.Dim(ui.OneLine(h.Artifact)), "", ui.OneLine(h.Snippet))
			if h.SessionID != "" {
				msgs, err := m.svc.Transcript(m.ctx, h.Agent, h.SessionID, query.TranscriptOptions{FromSeq: h.Seq, Limit: 1})
				if err != nil {
					return errMsg{err}
				}
				if len(msgs) > 0 && msgs[0].Seq == h.Seq {
					lines = append(lines, "", ui.Faint(fmt.Sprintf("%s · MESSAGE #%d", h.Agent, h.Seq)), ui.Truncate(ui.OneLine(msgs[0].Text), 480))
				}
			}
		}
		return previewMsg{req, lines}
	}
}

func (m Model) keyArchive(key string, mo motion) (Model, tea.Cmd) {
	a := &m.archive
	if m.view == viewFind {
		switch key {
		case "/":
			m.input = textInput{active: true, value: a.query}
			return m, nil
		case "a", "h", "l":
			if key == "a" {
				a.agent = cycle(m.agentNames(), a.agent)
			} else {
				a.scope = stepIn([]string{"", "message", "command", "file", "artifact"}, a.scope, key == "l")
			}
			a.list = cursorList{}
			return m, m.loadArchive()
		}
	}
	if m.view == viewLive && key == "f" {
		a.selected = sessionRef{}
		return m.selectArchive(toTop)
	}
	if key == "esc" {
		return m.enterPage(viewOverview)
	}
	if mo != noMotion {
		if m.view == viewLive && len(a.live) > 0 {
			next, cmd := m.selectArchive(mo)
			s := next.archive.live[next.archive.list.cursor]
			next.archive.selected = sessionRef{s.Agent, s.ID}
			return next, cmd
		}
		return m.selectArchive(mo)
	}
	if key == "t" && m.view == viewLive && len(a.live) > 0 {
		s := a.live[a.list.cursor]
		return m.openTrace(sessionRef{s.Agent, s.ID})
	}
	if key != "enter" || m.archiveCount() == 0 {
		return m, nil
	}
	i := a.list.cursor
	switch m.view {
	case viewProjects:
		m.sessFilter = sessionFilter{project: a.projects[i].Path, subagents: true}
		m.view = viewSessions
		cmd := m.refilter()
		return m, cmd
	case viewLive:
		s := a.live[i]
		return m.openSession(sessionRef{s.Agent, s.ID})
	case viewFind:
		h := a.hits[i]
		if h.SessionID != "" {
			return m.openAt(sessionRef{h.Agent, h.SessionID}, &h.Seq)
		}
		if h.Artifact != "" {
			return m.openArtifact(query.ArtifactSummary{Agent: h.Agent, Kind: h.DocType, Name: h.Artifact})
		}
	}
	return m, nil
}

func (m Model) archivePage() int {
	if m.width < 90 {
		return max(1, (m.bodyHeight()-4)/2)
	}
	return max(1, m.bodyHeight()-4)
}

func splitPreview(width int, rows, preview []string) string {
	if width < 90 {
		return strings.Join(rows, "\n") + "\n" + ui.Fg("edge").Render(strings.Repeat("─", width)) + "\n" + strings.Join(preview, "\n")
	}
	left := width / 2
	return lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(left).Render(strings.Join(rows, "\n")), "  ", lipgloss.NewStyle().Width(max(1, width-left-2)).Render(strings.Join(preview, "\n")))
}

func (m Model) viewArchive(width int) string {
	a := m.archive
	w := width
	if width >= 90 {
		w = width / 2
	}
	var rows [][]string
	heading, meta := "Projects", "Latest activity · includes subagents"
	switch m.view {
	case viewProjects:
		for _, p := range a.projects {
			rows = append(rows, []string{ui.Fit(ui.ShortPath(p.Path), w-10) + ui.Dim(ui.Fit(fmt.Sprintf(" %d", p.Sessions), 9))})
		}
	case viewLive:
		heading, meta = "Live monitor", "Recent indexed activity · following newest"
		if a.selected.id != "" {
			meta = "Following selected session"
		}
		for _, s := range a.live {
			label := ui.Faint(localTime(s.ModifiedAt)) + " " + ui.AgentChip(s.Agent) + " " + ui.OneLine(s.Title)
			rows = append(rows, []string{ui.Fit(label, w-1)})
		}
	case viewFind:
		heading = "Search archive"
		q := a.query
		if m.input.active {
			q = m.input.value + "▏"
		}
		meta = strings.Join(nonEmpty("text", a.agent, a.scope, "/ "+ui.Sanitize(q)), "  ·  ")
		for _, hit := range a.hits {
			label := ui.AgentDot(hit.Agent) + " " + ui.Faint(ui.Fit(ui.OneLine(hit.DocType), 10)) + " " + ui.OneLine(hit.Snippet)
			rows = append(rows, []string{ui.Fit(label, w-1)})
		}
	}
	visible := a.list.window(rows, m.archivePage())
	if len(rows) == 0 {
		visible = []string{ui.Faint("No results.")}
	}
	return ui.PageHeader(heading, ui.Count(len(rows)), width) + "\n" + ui.Fit(ui.Dim(meta), width) + "\n\n" + splitPreview(width, visible, a.preview)
}
