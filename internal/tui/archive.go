package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

type archiveState struct {
	hits                []query.SearchHit
	result              query.FindResults
	project             string
	editingProject      bool
	query, scope, agent string
	list                cursorList
	preview             []string
	request             *previewRequest
}

type hitsMsg struct {
	text, project, agent string
	result               query.FindResults
}

var findScopes = []string{"", "message", "command", "file", "artifact"}

func (m Model) filterHits() (Model, tea.Cmd) {
	a := &m.archive
	a.hits = nil
	for _, h := range a.result.Hits {
		scope := h.DocType
		if h.Artifact != "" {
			scope = "artifact"
		}
		if a.scope == "" || a.scope == scope {
			a.hits = append(a.hits, h)
		}
	}
	return m.selectArchive(noMotion)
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
		hits, err := m.svc.Find(m.ctx, a.query, query.SearchFilter{Agent: a.agent, Project: a.project})
		if err != nil {
			return errMsg{err}
		}
		return hitsMsg{a.query, a.project, a.agent, hits}
	}
}

func markedSnippet(s string) string {
	var b strings.Builder
	for {
		before, rest, found := strings.Cut(s, query.SnippetOpen)
		b.WriteString(ui.Sanitize(before))
		if !found {
			break
		}
		match, tail, _ := strings.Cut(rest, query.SnippetClose)
		b.WriteString(ui.Fg("accent").Bold(true).Render(ui.Sanitize(match)))
		s = tail
	}
	return b.String()
}

func (m Model) selectArchive(mo motion) (Model, tea.Cmd) {
	a := &m.archive
	a.list.move(mo, len(a.hits), m.archivePage())
	i := a.list.cursor
	a.preview = nil
	a.request = nil
	if len(a.hits) == 0 {
		return m, nil
	}
	req := &previewRequest{m.view, i}
	a.request = req
	return m, func() tea.Msg {
		var lines []string
		h := a.hits[i]
		lines = append(lines, ui.Ink(ui.OneLine(h.Title)), ui.Dim(ui.OneLine(h.Artifact)), "", markedSnippet(h.Snippet))
		if h.SessionID != "" {
			msgs, err := m.svc.Transcript(m.ctx, h.Agent, h.SessionID, query.TranscriptOptions{FromSeq: max(0, h.Seq-12), Limit: min(13, h.Seq+1)})
			if err != nil {
				return errMsg{err}
			}
			var prompt string
			for _, msg := range msgs {
				if msg.Seq == h.Seq {
					lines = append(lines, "", ui.Faint(fmt.Sprintf("%s · MESSAGE #%d", h.Agent, h.Seq)), ui.Truncate(ui.OneLine(msg.Text), 480))
				}
				if msg.Seq < h.Seq && msg.Role == "user" && msg.Kind == "message" && msg.Text != "" {
					prompt = msg.Text
				}
			}
			if prompt != "" {
				lines = append(lines, "", ui.Faint("Previous prompt"), ui.Truncate(ui.OneLine(prompt), 240))
			}
			if h.ToolSeq != nil {
				lines = append(lines, "", ui.Fg("accent").Render("t  Open in Trace"))
				d, err := m.svc.SessionToolDetail(m.ctx, h.Agent, h.SessionID, *h.ToolSeq)
				if err != nil {
					return errMsg{err}
				}
				lines = append(lines, ui.ChangeLines(d.Old, d.New, max(1, m.bodyWidth()/2-2), 8)...)
				if d.ResultExcerpt != "" {
					lines = append(lines, ui.Faint("Result"), ui.Truncate(ui.OneLine(d.ResultExcerpt), 240))
				}
			}
		}
		return previewMsg{req, lines}
	}
}

func (m Model) keyArchive(key string, mo motion) (Model, tea.Cmd) {
	a := &m.archive
	switch key {
	case "/", "p":
		a.editingProject = key == "p"
		m.input = textInput{active: true, value: a.query}
		if a.editingProject {
			m.input.value = a.project
		}
		return m, nil
	case "a", "h", "l":
		if key == "a" {
			a.agent = cycle(m.agentNames(), a.agent)
		} else {
			a.scope = stepIn(findScopes, a.scope, key == "l")
			a.list = cursorList{}
			return m.filterHits()
		}
		a.list = cursorList{}
		return m, m.loadArchive()
	}
	if key == "esc" {
		return m.enterPage(viewOverview)
	}
	if mo != noMotion {
		return m.selectArchive(mo)
	}
	if key == "t" && a.list.cursor < len(a.hits) {
		h := a.hits[a.list.cursor]
		if h.ToolSeq != nil {
			return m.openCall(sessionRef{h.Agent, h.SessionID}, *h.ToolSeq)
		}
	}
	if key != "enter" || len(a.hits) == 0 {
		return m, nil
	}
	h := a.hits[a.list.cursor]
	if h.SessionID != "" {
		return m.openAt(sessionRef{h.Agent, h.SessionID}, &h.Seq)
	}
	if h.Artifact != "" {
		return m.openArtifact(query.ArtifactSummary{Agent: h.Agent, Kind: h.DocType, Name: h.Artifact})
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
	q, project := a.query, a.project
	if m.input.active {
		if a.editingProject {
			project = m.input.value + "▏"
		} else {
			q = m.input.value + "▏"
		}
	}
	meta := strings.Join(nonEmpty("/ "+ui.OneLine(q), a.agent, "project: "+ui.OneLine(project)), "  ·  ")
	var scopes []string
	total := 0
	for _, n := range a.result.Counts {
		total += n
	}
	for _, scope := range findScopes {
		label := scope + " " + ui.Count(a.result.Counts[scope])
		if scope == "" {
			label = "all " + ui.Count(total)
		}
		if a.scope == scope {
			label = ui.Fg("accent").Render("▸ " + label)
		}
		scopes = append(scopes, label)
	}
	for _, hit := range a.hits {
		label := ui.AgentDot(hit.Agent) + " " + ui.Faint(ui.Fit(ui.OneLine(hit.DocType), 10)) + " " + markedSnippet(hit.Snippet)
		rows = append(rows, []string{ui.Fit(label, w-1)})
	}
	visible := a.list.window(rows, m.archivePage())
	if len(rows) == 0 {
		visible = []string{ui.Faint("No results.")}
	}
	return ui.PageHeader("Search archive", ui.Count(len(rows)), width) + "\n" + ui.Fit(ui.Dim(meta), width) + "\n" + ui.Fit(strings.Join(scopes, "   "), width) + "\n" + splitPreview(width, visible, a.preview)
}
