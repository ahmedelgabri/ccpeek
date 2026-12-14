package tui

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

type projectPreview struct {
	message string
	calls   []query.ToolCallRow
}
type previewLoaded struct {
	request *projectPreview
	data    projectPreview
}

func (m *Model) loadPreview() tea.Cmd {
	if !m.showPreview || m.cursor >= len(m.sessions) {
		m.latest = nil
		return nil
	}
	return m.previewSession(m.sessions[m.cursor])
}

func (m *Model) previewSession(s query.SessionSummary) tea.Cmd {
	request := &projectPreview{}
	m.latest = request
	return func() tea.Msg {
		msgs, err := m.svc.Transcript(m.ctx, s.Agent, s.ID, query.TranscriptOptions{FromSeq: max(0, s.Messages-1), Limit: 1})
		if err != nil {
			return errMsg{err}
		}
		data := projectPreview{message: "No message recorded"}
		if len(msgs) > 0 {
			data.message = ui.OneLine(msgs[0].Role + " · " + msgs[0].Text)
		}
		data.calls, err = m.svc.SessionTools(m.ctx, s.Agent, s.ID, query.ToolsFilter{Offset: max(0, s.ToolCalls-3), Limit: 3, Compact: true})
		if err != nil {
			return errMsg{err}
		}
		return previewLoaded{request, data}
	}
}

func (m Model) previewLines(width int) []string {
	mode := "Selected · f follow newest"
	if m.view == viewTail {
		mode = "Selected branch"
	} else if m.followNewest {
		mode = "Following newest"
	}
	rows := []string{ui.Fit(ui.Fg("accent").Render("Latest message · "+mode), width), ui.Fit("Loading…", width), "", "", ""}
	if p := m.latest; p != nil && p.message != "" {
		rows[1] = ui.Fit(p.message, width)
		for i, c := range p.calls {
			rows[i+2] = ui.Fit(ui.Dim(ui.OneLine(c.Name+" · "+c.Detail))+" "+statusText(c.Status), width)
		}
	}
	return rows
}

type projectFilesMsg struct {
	path  string
	files []query.FileTouch
}

func (m Model) loadProjectFiles() tea.Cmd {
	path := m.sessFilter.project
	if path == "" {
		return nil
	}
	return func() tea.Msg {
		files, err := m.svc.RecentFiles(m.ctx, path)
		if err != nil {
			return errMsg{err}
		}
		return projectFilesMsg{path, files}
	}
}

type projectsMsg []query.Project

func (m Model) loadProjects() tea.Cmd {
	return func() tea.Msg {
		data, err := m.svc.Projects(m.ctx)
		if err != nil {
			return errMsg{err}
		}
		return projectsMsg(data)
	}
}

// An empty path scopes the stream to the archive, including sessions
// with no workspace. Searching the picker never changes the title filter.
func (m Model) projectOptions() []query.Project {
	var rows []query.Project
	if !m.projectFocus || !m.input.active || m.input.value == "" {
		return append([]query.Project{{}}, m.projects...)
	}
	needle := strings.ToLower(m.input.value)
	for _, p := range m.projects {
		if strings.Contains(strings.ToLower(p.Path), needle) || strings.Contains(strings.ToLower(ui.ShortPath(p.Path)), needle) {
			rows = append(rows, p)
		}
	}
	return rows
}

func (m Model) projectPage() int { return max(1, (m.listHeight()-1)/2) }

func (m *Model) selectProjectPath(path string) {
	m.projectList = cursorList{}
	options := m.projectOptions()
	for i, p := range options {
		if p.Path == path {
			m.projectList.cursor = i
			break
		}
	}
	m.projectList.move(noMotion, len(options), m.projectPage())
}

func (m Model) keyProjectPicker(key string, mo motion) (Model, tea.Cmd) {
	switch key {
	case "esc", "p":
		m.projectFocus = false
		m.selectProjectPath(m.sessFilter.project)
	case "/":
		m.input = textInput{active: true}
		m.projectList = cursorList{}
	case "enter":
		options := m.projectOptions()
		if m.projectList.cursor >= len(options) {
			return m, nil
		}
		m.sessFilter.project = options[m.projectList.cursor].Path
		m.input = textInput{}
		m.projectFocus = false
		m.selectProjectPath(m.sessFilter.project)
		cmd := m.refilter()
		return m, tea.Batch(cmd, m.loadProjectFiles())
	default:
		m.projectList.move(mo, len(m.projectOptions()), m.projectPage())
	}
	return m, nil
}

func (m Model) projectSummary() string {
	if m.sessFilter.project == "" {
		return ""
	}
	for _, p := range m.projects {
		if p.Path != m.sessFilter.project {
			continue
		}
		cost := "No usage recorded"
		if u := p.Usage; u != nil {
			cost = ui.Tokens(tokens(u.Tokens)) + " tokens  " + ui.Cost(u.CostUSD, u.HasUnpriced)
		}
		return ui.Plural(p.Sessions, "session") + "  " + cost
	}
	return ""
}

func (m Model) projectDetails() string {
	path := m.sessFilter.project
	if path == "" {
		return ""
	}
	parts := []string{ui.Fg("accent").Render("A artifacts")}
	for _, p := range m.projects {
		if p.Path == path {
			for _, agent := range m.agentNames() {
				if n := p.Agents[agent]; n > 0 {
					parts = append(parts, ui.OneLine(agent)+" "+ui.Count(n))
				}
			}
			break
		}
	}
	if f := m.projectFiles; f.path == path && len(f.files) > 0 {
		parts = append(parts, "Latest: "+ui.ClipPath(f.files[0].Path, 32))
	}
	return strings.Join(parts, "  ")
}

func (m Model) viewProjectPicker(width int) string {
	heading := ui.Dim("p  Projects · 7d to update")
	if m.projectFocus {
		heading = ui.Fg("accent").Render("/  Filter projects")
		if m.input.active {
			heading = ui.Ink("/ " + ui.OneLine(m.input.value) + "▏")
		}
	}
	options := m.projectOptions()
	list := m.projectList
	page := m.projectPage()
	list.move(noMotion, len(options), page)
	lines := []string{ui.Fit(heading, width)}
	if len(options) == 0 {
		lines = append(lines, ui.Fit(ui.Faint("No matching projects."), width))
	}
	now := time.Now()
	for i := list.scroll; i < min(len(options), list.scroll+page); i++ {
		p := options[i]
		dot := ""
		if !activeUntil(p.LastActive, now).IsZero() {
			dot = ui.Fg("accent").Render("● ")
		}
		name := ui.ClipPath(p.Path, width-2-ui.Width(dot))
		meta := ui.Count(p.Sessions) + " sess  " + localDay(p.LastActive)
		if p.LastActive != "" && width >= 24 {
			values := make([]float64, len(p.Daily))
			for i, n := range p.Daily {
				values[i] = float64(n)
			}
			meta = ui.Count(p.Sessions) + " " + m.canvas.Sparkline(0xcc0400+uint32(i-list.scroll), values, 7) + " " + localDay(p.LastActive)
		}
		if p.Path == "" {
			name = "All projects"
			meta = ui.Plural(len(m.projects), "project")
		}
		mark := "  "
		if p.Path == m.sessFilter.project {
			name = ui.Fg("accent").Bold(true).Render(name)
		}
		if i == list.cursor {
			mark = ui.Fg("accent").Render("▌ ")
			if m.projectFocus {
				mark = ui.Fg("accent").Render("▸ ")
			}
		}
		lines = append(lines, ui.Fit(mark+dot+name, width), ui.Fit("  "+ui.Faint(meta), width))
	}
	return strings.Join(lines, "\n")
}
