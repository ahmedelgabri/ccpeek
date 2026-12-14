package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// recentlyChanged is how long a session keeps its live marker after the
// feed last touched it.
const recentlyChanged = 2 * time.Minute

// sidebarW is the nav column's width, as the web UI's sidebar.
const sidebarW = 16

// View renders the whole screen: the sidebar, the page, a footer, and
// the image uploads in the first line (see charts.Canvas).
func (m Model) View() string {
	if m.width == 0 {
		return "" // no size yet
	}
	h := m.bodyHeight()
	var body string
	switch m.view {
	case viewOverview:
		lines := strings.Split(m.viewOverview(m.bodyWidth()), "\n")
		scroll := min(m.pageScroll, max(0, len(lines)-h))
		body = strings.Join(lines[scroll:min(len(lines), scroll+h)], "\n")
	case viewSessions:
		body = m.viewSessionsPage(m.bodyWidth())
	case viewTail:
		body = m.viewSession(m.bodyWidth())
	case viewInsights, viewCompare:
		page := m.viewInsights
		if m.view == viewCompare {
			page = m.viewCompare
		}
		lines := strings.Split(page(m.bodyWidth()), "\n")
		scroll := min(m.pageScroll, max(0, len(lines)-h))
		body = strings.Join(lines[scroll:min(len(lines), scroll+h)], "\n")
	case viewCommands:
		body = m.viewCommands(m.bodyWidth())
	case viewArtifacts:
		body = m.viewArtifacts(m.bodyWidth())
	case viewArtifact:
		body = m.viewArtifact(m.bodyWidth())
	case viewScan:
		body = m.viewScan(m.bodyWidth())
	case viewUsage:
		lines := strings.Split(m.viewUsage(m.bodyWidth()), "\n")
		scroll := min(m.pageScroll, max(0, len(lines)-h))
		body = strings.Join(lines[scroll:min(len(lines), scroll+h)], "\n")
	}
	body = lipgloss.NewStyle().Width(m.bodyWidth()).Height(h).MaxHeight(h).Render(body)
	main := lipgloss.JoinHorizontal(lipgloss.Top, m.viewSidebar(h), " ", body)
	return m.canvas.FlushUploads() + lipgloss.JoinVertical(lipgloss.Left, main, m.viewFooter())
}

func (m Model) bodyHeight() int { return max(1, m.height-1) }
func (m Model) bodyWidth() int {
	if w := m.width - sidebarW - 2; w > 0 {
		return w
	}
	return max(1, m.width)
}

func (m Model) viewSidebar(height int) string {
	brand := ui.Ink(lipgloss.NewStyle().Bold(true).Render("ccpeek"))
	if !m.lastFeed.IsZero() && time.Since(m.lastFeed) < recentlyChanged {
		brand += " " + ui.Fg("ok").Render("●")
	}
	lines := []string{" " + brand, " " + ui.Faint("experimental"), ""}
	for i, n := range nav {
		active := n.view == m.view || (n.view == viewSessions && m.view == viewTail) ||
			(n.view == viewArtifacts && m.view == viewArtifact)
		label := fmt.Sprintf("%d %s", i+1, n.label)
		if active {
			lines = append(lines, ui.Fg("accent").Render("▌")+ui.Fg("accent").Bold(true).Render(label))
		} else {
			lines = append(lines, " "+ui.Dim(label))
		}
	}
	for len(lines) < height-1 {
		lines = append(lines, "")
	}
	updated := ""
	if !m.lastFeed.IsZero() {
		updated = " updated " + ago(m.lastFeed)
	}
	lines = append(lines, ui.Faint(updated))
	return lipgloss.NewStyle().Width(sidebarW).Height(height).MaxHeight(height).
		BorderStyle(lipgloss.NormalBorder()).BorderRight(true).BorderForeground(theme.C("edge")).
		Render(strings.Join(lines, "\n"))
}

func (m Model) viewFooter() string {
	help := "1-8 pages · tab next · j/k ^d/^u gg/G scroll · r reload · q quit"
	switch m.view {
	case viewInsights:
		help = "h/l tab · a/d/x filters · j/k ^d/^u gg/G scroll · 1-8 pages · q quit"
	case viewCommands:
		help = "j/k ^d/^u gg/G move · u runs · enter session · / text · a/d/x filters · q quit"
		if m.input.active {
			help = "type a command filter · enter apply · esc cancel · ctrl+u clear"
		}
	case viewArtifacts:
		help = "j/k ^d/^u gg/G move · enter open · a agent · k kind · x clear · q quit"
	case viewArtifact:
		help = "j/k ^d/^u gg/G scroll · esc back · q quit"
	case viewScan:
		help = "j/k move · i ignore/restore · t active/all · enter session · q quit"
	case viewCompare:
		help = "w swap · v on Sessions picks · 1-8 pages · q quit"
	case viewUsage:
		help = "h/l group · a/m/d/x filters · j/k ^d/^u gg/G scroll · 1-8 pages · q quit"
	case viewSessions:
		help = "j/k ^d/^u gg/G move · enter open · t trace · v compare · a/m/s/c/x filters · / title · q quit"
		if m.input.active {
			help = "type a title filter · enter apply · esc cancel · ctrl+u clear"
		}
	case viewTail:
		help = "h/l tabs · t trace · p replay · j/k scroll · [ ] prompt · f follow · esc back"
		switch m.sessTab {
		case "context":
			help = "j/k request · enter transcript · h/l tabs · esc back"
		case "subagents":
			help = "j/k branch · enter session · h/l tabs · esc back"
		case "files":
			help = "j/k file · enter inspect · c change history · h/l tabs · esc back"
		}
		if m.tracing() {
			play := "play"
			if m.replay != nil {
				play = "pause"
			}
			help = fmt.Sprintf("space %s · + speed %d× · j/k step · n failure · enter inspect · o transcript · h/l tabs · esc back", play, max(1, m.replaySpeed))
			if m.sessTab == "replay" {
				help = "space " + play + " · [ ] step · 0 rewind · + speed · enter inspect · o transcript · h/l tabs"
			}
			if m.sessTab == "files" {
				help = "c files · " + help
			}
		}
	}
	status := ui.Faint(m.status)
	if m.err != nil {
		status = ui.Fg("warn").Render("error: " + m.err.Error())
	}
	return ui.Fit(" "+ui.Faint(help)+"  "+status, m.width)
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func tokens(t query.TokenTotals) int64 { return t.Input + t.Output + t.CacheRead + t.CacheWrite }
