package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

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
	err                  error
}

var findScopes = []string{"", "message", "command", "file", "artifact"}

func sameHit(a, b query.SearchHit) bool {
	if a.DocType != b.DocType || a.Agent != b.Agent || a.SessionID != b.SessionID || a.Artifact != b.Artifact || a.Seq != b.Seq {
		return false
	}
	if a.ToolSeq == nil || b.ToolSeq == nil {
		return a.ToolSeq == b.ToolSeq
	}
	return *a.ToolSeq == *b.ToolSeq
}

func (m Model) filterHits() (Model, tea.Cmd) {
	a := &m.archive
	var selected *query.SearchHit
	if a.list.cursor < len(a.hits) {
		selected = &a.hits[a.list.cursor]
	}
	a.hits = nil
	for _, h := range a.result.Hits {
		scope := h.DocType
		if h.Artifact != "" {
			scope = "artifact"
		}
		if a.scope == "" || a.scope == scope {
			if selected != nil && sameHit(*selected, h) {
				a.list.cursor = len(a.hits)
			}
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

// A new filter must invalidate both the visible hits and any pending preview
// before Enter can act on the old selection.
func (m Model) refilterArchive() (Model, tea.Cmd) {
	a := m.archive
	m.archive = archiveState{query: a.query, project: a.project, agent: a.agent, scope: a.scope}
	m.err = nil
	return m, m.loadArchive()
}

func (m Model) loadArchive() tea.Cmd {
	a := m.archive
	return func() tea.Msg {
		hits, err := m.svc.Find(m.ctx, a.query, query.SearchFilter{Agent: a.agent, Project: a.project})
		return hitsMsg{a.query, a.project, a.agent, hits, err}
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
	a.list.move(mo, len(a.hits), m.previewPage())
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
		if h.Title != "" {
			lines = append(lines, ui.Ink(ui.OneLine(h.Title)))
		}
		if h.Artifact != "" && h.Artifact != h.Title {
			lines = append(lines, ui.Dim(ui.OneLine(h.Artifact)))
		}
		lines = append(lines, "", markedSnippet(h.Snippet))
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
				lines = append(lines, ui.ChangeLines(d.Old, d.New, ui.Preview(m.bodyWidth()).DetailWidth, 8)...)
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
			a.hits = nil
			return m.filterHits()
		}
		return m.refilterArchive()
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

func (m Model) viewArchive(width int) string {
	a := m.archive
	layout := ui.Preview(width)
	var rows [][]string
	q, project := a.query, a.project
	if m.input.active {
		if a.editingProject {
			project = m.input.value + "▏"
		} else {
			q = m.input.value + "▏"
		}
	}
	if project != "" {
		project = "project: " + ui.OneLine(project)
	}
	meta := strings.Join(nonEmpty("/ "+ui.OneLine(q), a.agent, project), "  ·  ")
	if a.result.Counts == nil && a.query != "" {
		status := ui.Faint("Searching…")
		if m.err != nil {
			status = ui.Fg("warn").Render("Search failed: " + ui.OneLine(m.err.Error()))
		}
		return ui.PageHeader("Search archive", "", width) + "\n" + ui.Fit(ui.Dim(meta), width) + "\n" + ui.Fit(status, width)
	}
	var scopes []ui.Tab
	total := 0
	for _, n := range a.result.Counts {
		total += n
	}
	for _, scope := range findScopes {
		label, count := scope, a.result.Counts[scope]
		if scope == "" {
			label, count = "all", total
		}
		scopes = append(scopes, ui.Tab{Label: label, Count: ui.Count(count), Active: a.scope == scope})
	}
	for _, hit := range a.hits {
		label := ui.AgentDot(hit.Agent) + " " + ui.Faint(ui.Fit(ui.OneLine(hit.DocType), 10)) + " " + markedSnippet(hit.Snippet)
		rows = append(rows, []string{ui.Fit(label, layout.ListWidth-1)})
	}
	visible := a.list.window(rows, m.previewPage())
	if len(rows) == 0 {
		visible = []string{ui.Faint("No results.")}
	}
	return ui.PageHeader("Search archive", ui.Count(len(rows)), width) + "\n" + ui.Fit(ui.Dim(meta), width) + "\n" + ui.Tabs(scopes, width) + "\n" + layout.Render(visible, a.preview)
}
