package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/ahmedelgabri/ccpeek/internal/query"
)

var (
	styleTab      = lipgloss.NewStyle().Padding(0, 1)
	styleTabOn    = styleTab.Reverse(true).Bold(true)
	styleDim      = lipgloss.NewStyle().Faint(true)
	styleCursor   = lipgloss.NewStyle().Reverse(true)
	styleLive     = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	styleUser     = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
	styleAgent    = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	styleErr      = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	styleHeadline = lipgloss.NewStyle().Bold(true)
)

// recentlyChanged is how long a session keeps its live marker after the
// feed last touched it.
const recentlyChanged = 2 * time.Minute

// View renders the whole screen.
func (m Model) View() string {
	if m.width == 0 {
		return "" // no size yet
	}
	var body string
	switch m.view {
	case viewSessions:
		body = m.viewSessions()
	case viewTail:
		body = m.viewTail()
	case viewCost:
		body = m.viewCost()
	}
	body = lipgloss.NewStyle().Height(m.bodyHeight()).MaxHeight(m.bodyHeight()).Render(body)
	return lipgloss.JoinVertical(lipgloss.Left, m.viewHeader(), body, m.viewFooter())
}

func (m Model) bodyHeight() int { return max(1, m.height-2) }

func (m Model) viewHeader() string {
	parts := []string{styleHeadline.Render(" ccpeek ")}
	for i, name := range viewNames {
		label := fmt.Sprintf("%d %s", i+1, name)
		if view(i) == m.view {
			parts = append(parts, styleTabOn.Render(label))
		} else {
			parts = append(parts, styleTab.Render(label))
		}
	}
	left := strings.Join(parts, "")
	right := ""
	if !m.lastFeed.IsZero() {
		right = styleDim.Render("updated " + ago(m.lastFeed) + " ")
	}
	gap := max(1, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	return left + strings.Repeat(" ", gap) + right
}

func (m Model) viewFooter() string {
	help := "tab views · ↑↓ move · enter tail · r reload · q quit"
	if m.view == viewTail {
		help = "↑↓/pgup/pgdn scroll · G end · f follow · tab views · q quit"
	}
	status := m.status
	if m.err != nil {
		status = styleErr.Render("error: " + m.err.Error())
	}
	return truncate(styleDim.Render(help)+"  "+status, m.width)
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
		title := s.Title
		if title == "" {
			title = s.ID
		}
		modified, _ := time.Parse(time.RFC3339, s.ModifiedAt)
		line := fmt.Sprintf("%-9s %-11s %6d %9s  %s",
			ago(modified), truncate(s.Agent, 11), s.Messages, money(s.CostUSD), title)
		line = truncate(line, m.width-2)
		if i == m.cursor {
			line = styleCursor.Render(line)
		}
		rows = append(rows, marker+" "+line)
	}
	return strings.Join(rows, "\n")
}

// tailLines renders the loaded transcript as wrapped lines.
func (m Model) tailLines() []string {
	width := max(20, m.width-4)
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
	b.WriteString(m.charts.Bars(values, labels, max(costDays, m.width-2), chartH))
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
