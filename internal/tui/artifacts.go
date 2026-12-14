package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The Artifacts page mirrors ui/src/pages/Artifacts.tsx (kinds with
// counts, then the artifacts) and ArtifactDetail.tsx (content, linked
// sessions, metadata). Content shows as text: the web UI renders
// markdown, and HTML reports open safely only in the browser.

type (
	artifactsFilter struct{ agent, kind, project string }
	artifactKey     struct{ agent, kind, name string }
)

type (
	artifactsMsg struct {
		filter artifactsFilter
		rows   []query.ArtifactSummary
		kinds  []query.KindCount
		limit  int
	}
	artifactMsg struct {
		key    artifactKey
		detail *query.ArtifactDetail
	}
)

const artifactsPage = 500

func (m Model) loadArtifacts(limit int) tea.Cmd {
	f := m.artFilter
	return func() tea.Msg {
		rows, err := m.svc.Artifacts(m.ctx, query.ArtifactsFilter{Agent: f.agent, Kind: f.kind, Project: f.project, Limit: limit})
		if err != nil {
			return errMsg{err}
		}
		kinds, err := m.svc.ArtifactKinds(m.ctx, f.agent, f.project)
		if err != nil {
			return errMsg{err}
		}
		return artifactsMsg{filter: f, rows: rows, kinds: kinds, limit: limit}
	}
}

func (m Model) loadArtifact(a query.ArtifactSummary) tea.Cmd {
	key := artifactKey{agent: a.Agent, kind: a.Kind, name: a.Name}
	return func() tea.Msg {
		d, err := m.svc.Artifact(m.ctx, a.Agent, a.Kind, a.Name, nil)
		if err != nil {
			return errMsg{err}
		}
		return artifactMsg{key: key, detail: d}
	}
}

func kindLabel(kind string) string { return strings.ReplaceAll(kind, "_", " ") }

func fmtBytes(n int) string {
	switch {
	case n >= 1_048_576:
		return fmt.Sprintf("%.1f MB", float64(n)/1_048_576)
	case n >= 1_024:
		return fmt.Sprintf("%.1f KB", float64(n)/1_024)
	}
	return fmt.Sprintf("%d B", n)
}

func (m Model) openArtifact(a query.ArtifactSummary) (Model, tea.Cmd) {
	m.artReturn = m.view
	m.artSource = 0
	m.view, m.artOpen, m.artifact, m.tabScroll = viewArtifact, artifactKey{a.Agent, a.Kind, a.Name}, nil, 0
	m.artVer++
	return m, m.loadArtifact(a)
}

func (m *Model) previewArtifact() tea.Cmd {
	if m.artList.cursor >= len(m.artifacts) {
		return nil
	}
	a := m.artifacts[m.artList.cursor]
	m.artOpen = artifactKey{a.Agent, a.Kind, a.Name}
	m.artifact = nil
	m.artVer++
	return m.loadArtifact(a)
}

func (m Model) keyArtifacts(key string, mo motion) (Model, tea.Cmd) {
	if key == "esc" && m.artFilter.project != "" {
		m.artFilter = artifactsFilter{}
		return m.enterPage(viewSessions)
	}
	switch key {
	case "p":
		m.artPreview = !m.artPreview
		if !m.artPreview {
			return m, nil
		}
		cmd := m.previewArtifact()
		return m, cmd
	case "a", "k", "x":
		switch key {
		case "a":
			m.artFilter.agent = cycle(m.agentNames(), m.artFilter.agent)
			m.artFilter.kind = ""
		case "k":
			var kinds []string
			for _, k := range m.artKinds {
				kinds = append(kinds, k.Kind)
			}
			m.artFilter.kind = cycle(kinds, m.artFilter.kind)
		case "x":
			m.artFilter = artifactsFilter{}
		}
		m.artList = cursorList{}
		return m, m.loadArtifacts(artifactsPage)
	case "enter":
		if m.artList.cursor < len(m.artifacts) {
			return m.openArtifact(m.artifacts[m.artList.cursor])
		}
	}
	m.artList.move(mo, len(m.artifacts), m.artifactsPage())
	if m.artMore && m.artList.cursor >= len(m.artifacts)-5 {
		m.artMore = false
		nextLimit := len(m.artifacts) + artifactsPage
		if query.ArtifactsLimit.Max > 0 {
			nextLimit = min(nextLimit, query.ArtifactsLimit.Max)
		}
		return m, m.loadArtifacts(nextLimit)
	}
	if m.artPreview && mo != noMotion {
		cmd := m.previewArtifact()
		return m, cmd
	}
	return m, nil
}

func (m Model) artifactsPage() int {
	if m.artPreview {
		return m.previewPage()
	}
	return max(1, m.bodyHeight()-6)
}

func (m Model) viewArtifacts(width int) string {
	f := m.artFilter
	agent := ui.Faint("agents")
	if f.agent != "" {
		agent = ui.Ink(f.agent)
	}
	total := 0
	var kinds []string
	for _, k := range m.artKinds {
		total += k.Count
		label := kindLabel(k.Kind) + " " + ui.Faint(ui.Count(k.Count))
		if k.Kind == f.kind {
			label = ui.Fg("accent").Bold(true).Render("▸ "+kindLabel(k.Kind)) + " " + ui.Faint(ui.Count(k.Count))
		}
		kinds = append(kinds, label)
	}
	all := "all kinds " + ui.Faint(ui.Count(total))
	if f.kind == "" {
		all = ui.Fg("accent").Bold(true).Render("▸ all kinds") + " " + ui.Faint(ui.Count(total))
	}
	lede := ui.Count(len(m.artifacts)) + " shown"
	if m.artMore {
		lede = ui.Count(len(m.artifacts)) + "+ shown"
	}
	if f.project != "" {
		lede += " · esc " + ui.ShortPath(f.project)
	}
	header := []string{
		ui.PageHeader("Artifacts", lede, width),
		ui.Fit(ui.Dim("a:")+agent+"   "+ui.Dim("k:")+ui.Dim(" ")+strings.Join(append([]string{all}, kinds...), "   ")+"   "+ui.Dim("x:")+ui.Faint("clear"), width),
		"",
	}
	if len(m.artifacts) == 0 {
		return strings.Join(append(header, ui.Faint("No artifacts.")), "\n")
	}
	layout := ui.Preview(width)
	if m.artPreview {
		width = layout.ListWidth
	}
	var rows [][]string
	for _, a := range m.artifacts {
		right := ""
		if a.Sessions > 0 {
			right = ui.Faint(ui.Plural(a.Sessions, "session")) + "  "
		}
		right += ui.Dim(fmt.Sprintf("%9s", fmtBytes(a.Size)))
		left := ui.AgentDot(a.Agent) + " " + ui.Faint(ui.Fit(kindLabel(a.Kind), 16)) + " "
		if width < 65 {
			left = ui.AgentDot(a.Agent) + " "
			right = ""
		}
		rows = append(rows, []string{left + ui.Fit(ui.Ink(ui.Sanitize(a.Name)), width-1-ui.Width(left)-ui.Width(right)-2) + "  " + right})
	}
	visible := m.artList.window(rows, m.artifactsPage())
	if m.artPreview {
		preview := []string{ui.Fg("accent").Render("Preview")}
		if m.artifact != nil {
			preview = append(preview, m.artifactBodyAll(layout.DetailWidth)...)
		}
		return strings.Join(header, "\n") + "\n" + layout.Render(visible, preview)
	}
	return strings.Join(append(header, visible...), "\n")
}

// viewArtifact is one artifact: its identity, linked sessions, content
// and metadata, scrolled with tabScroll.
func (m Model) viewArtifact(width int) string {
	a := m.artifact
	if a == nil {
		return ui.Faint("Loading artifact…")
	}
	source := ui.Plural(len(a.SessionIDs), "linked session")
	if len(a.SessionIDs) > 0 {
		source += " · s open " + ui.OneLine(a.SessionIDs[m.artSource%len(a.SessionIDs)])
	}
	header := []string{
		ui.Fit(ui.AgentChip(a.Agent)+"  "+ui.Faint(kindLabel(a.Kind))+"  "+ui.Ink(lipgloss.NewStyle().Bold(true).Render(ui.Sanitize(a.Name))), width),
		ui.Fit(ui.Faint(fmtBytes(a.Size)+"  ·  "+source), width),
		ui.Fg("edge").Render(strings.Repeat("─", width)),
	}
	return strings.Join(append(header, m.artifactBody(width)...), "\n")
}

func (m Model) artifactBody(width int) []string {
	body := m.artifactBodyAll(width)
	page := max(1, m.bodyHeight()-3)
	start := min(m.tabScroll, max(0, len(body)-page))
	start = min(start, len(body))
	return body[start:]
}

func (m Model) keyArtifact(key string, mo motion) (Model, tea.Cmd) {
	if key == "esc" {
		m.view = m.artReturn
		return m, nil
	}
	if a := m.artifact; a != nil && len(a.SessionIDs) > 0 {
		n := len(a.SessionIDs)
		switch key {
		case "[", "]":
			step := 1
			if key == "[" {
				step = -1
			}
			m.artSource = (m.artSource + n + step) % n
			return m, nil
		case "s":
			id := a.SessionIDs[m.artSource%n]
			ref := sessionRef{a.Agent, id}
			if seq, ok := a.SessionAnchors[id]; ok {
				return m.openAt(ref, &seq)
			}
			return m.openSession(ref)
		}
	}
	if m.artifact != nil {
		page := max(1, m.bodyHeight()-3)
		bottom := max(0, len(m.artifactBodyAll(m.bodyWidth()))-page)
		switch mo {
		case toTop:
			m.tabScroll = 0
		case toBottom:
			m.tabScroll = bottom
		default:
			m.tabScroll = max(0, min(bottom, m.tabScroll+mo.step(page)))
		}
	}
	return m, nil
}

// artifactBodyAll is the whole body, unscrolled, cached by (artVer, width).
func (m Model) artifactBodyAll(width int) []string {
	if m.cache != nil && m.cache.artLines != nil && m.cache.artVer == m.artVer && m.cache.artWidth == width {
		return m.cache.artLines
	}
	a := m.artifact
	var body []string
	if len(a.SessionIDs) > 0 {
		var ids []string
		for _, id := range a.SessionIDs {
			id = ui.Sanitize(id)
			if len(id) > 8 {
				id = id[:8]
			}
			ids = append(ids, id)
		}
		body = append(body, ui.Faint("sessions: "+strings.Join(ids, "  ")), "")
	}
	switch {
	case a.Kind == string(canon.ArtifactUsageReport): // the one HTML kind, as the API serves it
		body = append(body, ui.Faint("An HTML report: open it in the web UI (ccpeek --open), where it renders sandboxed."))
	case a.Content != "":
		wrap := lipgloss.NewStyle().Width(max(1, min(measure, width-2)))
		body = append(body, strings.Split(wrap.Render(ui.SanitizeMultiline(a.Content)), "\n")...)
	default:
		body = append(body, ui.Faint("(no content)"))
	}
	if a.Metadata != "" {
		var pretty bytes.Buffer
		if json.Indent(&pretty, []byte(a.Metadata), "", "  ") == nil {
			body = append(body, "", ui.Microlabel("Structured metadata"))
			for _, line := range strings.Split(pretty.String(), "\n") {
				body = append(body, ui.Dim(ui.Fit(ui.Sanitize(line), width)))
			}
		}
	}
	if m.cache != nil {
		m.cache.artVer, m.cache.artWidth, m.cache.artLines = m.artVer, width, body
	}
	return body
}
