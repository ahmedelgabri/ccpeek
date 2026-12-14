package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// Use the same two-minute activity window as the web Projects browser.
const recentlyChanged = 2 * time.Minute

// View renders the navigation bar, the page, a footer, and
// the image uploads in the first line (see charts.Canvas).
func (m Model) View() string {
	if m.width == 0 {
		return "" // no size yet
	}
	h := m.bodyHeight()
	var body string
	switch m.view {
	case viewFind:
		body = m.viewArchive(m.bodyWidth())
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
	return m.canvas.FlushUploads() + lipgloss.JoinVertical(lipgloss.Left, m.viewNavigation(), body, m.viewFooter())
}

func (m Model) bodyHeight() int { return max(1, m.height-2) }
func (m Model) bodyWidth() int  { return max(1, m.width) }

func (m Model) viewNavigation() string {
	brand := ui.Ink(lipgloss.NewStyle().Bold(true).Render("ccpeek"))
	if !m.lastFeed.IsZero() && time.Since(m.lastFeed) < recentlyChanged {
		brand += " " + ui.Fg("ok").Render("●")
	}
	items := []string{" " + brand}
	current := ""
	for i, n := range nav {
		active := n.view == m.view || (n.view == viewSessions && m.view == viewTail) ||
			(n.view == viewArtifacts && m.view == viewArtifact)
		label := fmt.Sprintf("%c %s", "12345678F"[i], n.label)
		if active {
			current = ui.Fg("accent").Bold(true).Render("▸ " + label)
			items = append(items, current)
		} else {
			items = append(items, ui.Dim(label))
		}
	}
	bar := strings.Join(items, "  ")
	if lipgloss.Width(bar) > m.width {
		bar = " " + brand + "  " + current + ui.Faint("  ·  1–8 pages  F find")
	}
	if !m.lastFeed.IsZero() {
		bar += ui.Faint("  updated " + ago(m.lastFeed))
	}
	return ui.Fit(bar, m.width)
}

func (m Model) viewFooter() string {
	help := "1-8 pages · tab next · j/k ^d/^u gg/G scroll · r reload · q quit"
	switch m.view {
	case viewOverview:
		if m.hourly {
			help = "h/l hour · enter/D/W hour/day/week · [ ] week · n/N recent · t trace · 0 latest · d overall"
		} else {
			help = "←/→ year · 0 latest · d by hour · n/N recent · enter trace · j/k scroll · q quit"
		}
	case viewFind:
		help = "j/k result · enter source · t trace · h/l scope · p project · a agent · / search"
		if m.input.active {
			help = "type search text · enter apply · esc cancel"
		}
	case viewInsights:
		help = "h/l tab · c/C error cell · e occurrences · a/d/x filters · j/k scroll · q quit"
		if m.inspectEvents {
			help = "j/k event · enter transcript · esc back"
		}
	case viewCommands:
		help = "j/k ^d/^u gg/G move · b group · u runs · t trace · enter session · / text · a/d/x filters · q quit"
		if m.input.active {
			help = "type a command filter · enter apply · esc cancel · ctrl+u clear"
		}
	case viewArtifacts:
		help = "j/k ^d/^u gg/G move · p preview · enter open · a agent · k kind · x clear · q quit"
	case viewArtifact:
		help = "j/k scroll · [ ] select source · s open source · esc back · q quit"
	case viewScan:
		help = "j/k move · i ignore/restore · t active/all · enter session · q quit"
	case viewCompare:
		help = "a/b trace · w swap · v on Projects picks · 1-8 pages · q quit"
	case viewUsage:
		help = "h/l group · n/N row · enter projects · a/m/d/x filters · j/k ^d/^u gg/G scroll · 1-8 pages · q quit"
	case viewSessions:
		help = "p projects · b sidebar · i preview · f newest · j/k move · enter open · t trace · v compare · a/m/s/c/x filters · / title · q quit"
		if m.projectFocus {
			help = "j/k project · / search · enter apply · esc cancel"
			if m.input.active {
				help = "type project · enter apply · esc cancel · ctrl+u clear"
			}
		} else if m.input.active {
			help = "type a title filter · enter apply · esc cancel · ctrl+u clear"
		}
	case viewTail:
		help = "n/N call · i inspect · [ ] prompt · j/k scroll · h/l tabs · t trace · p replay · f follow · esc back"
		switch m.sessTab {
		case "context":
			help = "j/k request · [ ] compaction · enter transcript · h/l tabs · esc back"
		case "subagents":
			help = "j/k branch · z fold · enter session · h/l tabs · esc back"
		case "files":
			help = "j/k file · enter inspect · z file history · c all changes · h/l tabs · esc back"
		}
		if m.tracing() {
			play := "play"
			if m.replay != nil {
				play = "pause"
			}
			help = fmt.Sprintf("space %s · + speed %d× · j/k step · n failure · enter inspect · o transcript · h/l tabs · esc back", play, max(1, m.replaySpeed))
			if m.sessTab == "trace" {
				help = "[ ] track · " + help
			}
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
