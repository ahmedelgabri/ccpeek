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

var (
	styleDim      = lipgloss.NewStyle().Faint(true)
	styleCursor   = lipgloss.NewStyle().Reverse(true)
	styleLive     = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	styleUser     = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
	styleAgent    = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	styleHeadline = lipgloss.NewStyle().Bold(true)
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
		body = m.viewSessions()
	case viewTail:
		body = m.viewTail()
	case viewCost:
		body = m.viewCost()
	}
	body = lipgloss.NewStyle().Width(m.bodyWidth()).Height(h).MaxHeight(h).Render(body)
	main := lipgloss.JoinHorizontal(lipgloss.Top, m.viewSidebar(h), " ", body)
	return m.canvas.Uploads() + lipgloss.JoinVertical(lipgloss.Left, main, m.viewFooter())
}

func (m Model) bodyHeight() int { return max(1, m.height-1) }
func (m Model) bodyWidth() int  { return max(20, m.width-sidebarW-2) } // sidebar, its border, a gap

func (m Model) viewSidebar(height int) string {
	brand := ui.Ink(lipgloss.NewStyle().Bold(true).Render("ccpeek"))
	if !m.lastFeed.IsZero() && time.Since(m.lastFeed) < recentlyChanged {
		brand += " " + ui.Fg("ok").Render("●")
	}
	lines := []string{" " + brand, ""}
	for i, n := range nav {
		active := n.view == m.view || (n.view == viewSessions && m.view == viewTail)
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
	help := "1-3 pages · tab next · j/k ^d/^u gg/G scroll · r reload · q quit"
	switch m.view {
	case viewSessions:
		help = "j/k ^d/^u gg/G move · enter open · 1-3 pages · r reload · q quit"
	case viewTail:
		help = "j/k ^d/^u ^f/^b scroll · gg top · G end+follow · f follow · esc back · q quit"
	}
	status := ui.Faint(m.status)
	if m.err != nil {
		status = ui.Fg("warn").Render("error: " + m.err.Error())
	}
	return ui.Fit(" "+ui.Faint(help)+"  "+status, m.width)
}

func (m Model) viewSessions() string {
	if len(m.sessions) == 0 {
		return styleDim.Render("No sessions indexed yet.")
	}
	h := m.bodyHeight()
	first := 0
	if m.cursor >= h {
		first = m.cursor - h + 1
	}
	var rows []string
	for i := first; i < min(len(m.sessions), first+h); i++ {
		s := m.sessions[i]
		marker := " "
		if at, ok := m.changedAt[sessionRef{s.Agent, s.ID}.key()]; ok && time.Since(at) < recentlyChanged {
			marker = styleLive.Render("●")
		}
		title := ui.OneLine(s.Title)
		if title == "" {
			title = s.ID
		}
		modified, _ := time.Parse(time.RFC3339, s.ModifiedAt)
		line := fmt.Sprintf("%-9s %-11s %6d %9s  %s",
			ago(modified), truncate(s.Agent, 11), s.Messages, money(s.CostUSD), title)
		line = truncate(line, m.bodyWidth()-2)
		if i == m.cursor {
			line = styleCursor.Render(line)
		}
		rows = append(rows, marker+" "+line)
	}
	return strings.Join(rows, "\n")
}

// tailLines renders the loaded transcript as wrapped lines.
func (m Model) tailLines() []string {
	width := max(20, m.bodyWidth()-4)
	wrap := lipgloss.NewStyle().Width(width)
	var lines []string
	for _, msg := range m.transcript {
		text := strings.TrimSpace(msg.Text)
		if text == "" {
			continue
		}
		prefix := styleDim.Render("· ")
		style := styleDim
		switch {
		case msg.Role == "user" && msg.Kind == "message":
			prefix, style = styleUser.Render("› "), lipgloss.NewStyle()
		case msg.Role == "assistant":
			prefix, style = styleAgent.Render("‹ "), lipgloss.NewStyle()
		}
		for i, line := range strings.Split(wrap.Render(text), "\n") {
			if i == 0 {
				lines = append(lines, prefix+style.Render(line))
			} else {
				lines = append(lines, "  "+style.Render(line))
			}
		}
		lines = append(lines, "")
	}
	return lines
}

func (m Model) viewTail() string {
	if m.tail.id == "" {
		return styleDim.Render("Pick a session in the sessions view (1) and press enter.")
	}
	head := styleHeadline.Render(m.tail.agent + " · " + m.tail.id)
	if m.follow {
		head += "  " + styleLive.Render("following")
	} else {
		head += "  " + styleDim.Render(fmt.Sprintf("paused, %d lines up (G to follow)", m.scroll))
	}
	lines := m.tailLines()
	h := m.bodyHeight() - 1
	end := max(0, len(lines)-m.scroll)
	start := max(0, end-h)
	return head + "\n" + strings.Join(lines[start:end], "\n")
}

func (m Model) viewCost() string {
	var b strings.Builder
	today := "$0.00"
	if m.today != nil {
		today = fmt.Sprintf("%s  · %d sessions · %s tokens", money(m.today.CostUSD), m.today.Sessions, count(tokens(m.today.Tokens)))
	}
	fmt.Fprintf(&b, "%s %s\n", styleHeadline.Render("Today (UTC)"), today)
	block := styleDim.Render("no activity in the current 5-hour window")
	if m.block != nil {
		start, _ := time.Parse(time.RFC3339, m.block.Start)
		end, _ := time.Parse(time.RFC3339, m.block.End)
		block = fmt.Sprintf("%s  · %s–%s UTC · %s tokens", money(m.block.CostUSD),
			start.Format("15:04"), end.Format("15:04"), count(tokens(m.block.Tokens)))
	}
	fmt.Fprintf(&b, "%s %s\n\n", styleHeadline.Render("5-hour window"), block)

	values, labels := m.dailySeries()
	top := 0.0
	for _, v := range values {
		top = max(top, v)
	}
	fmt.Fprintf(&b, "%s %s\n", styleHeadline.Render(fmt.Sprintf("Last %d days", costDays)), styleDim.Render("max "+money(top)))
	chartH := max(3, m.bodyHeight()-6)
	b.WriteString(m.charts.Bars(values, labels, max(costDays, m.bodyWidth()-2), chartH))
	return b.String()
}

// dailySeries is the last costDays days, oldest first, zero-filled: the
// usage op returns only days with activity.
func (m Model) dailySeries() ([]float64, []string) {
	byDay := map[string]float64{}
	for _, d := range m.days {
		byDay[d.Group] = d.CostUSD
	}
	now := time.Now().UTC()
	values := make([]float64, costDays)
	labels := make([]string, costDays)
	for i := range costDays {
		day := now.AddDate(0, 0, i-(costDays-1))
		values[i] = byDay[day.Format("2006-01-02")]
		labels[i] = day.Format("01-02")
	}
	return values, labels
}

func money(v float64) string { return fmt.Sprintf("$%.2f", v) }

func count(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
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

func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	runes := []rune(s)
	for len(runes) > 0 && lipgloss.Width(string(runes))+1 > width {
		runes = runes[:len(runes)-1]
	}
	return string(runes) + "…"
}

func tokens(t query.TokenTotals) int64 { return t.Input + t.Output + t.CacheRead + t.CacheWrite }
