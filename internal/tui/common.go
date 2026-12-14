package tui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// stepIn moves to the next (or previous) entry of a list, wrapping.
func stepIn(list []string, current string, forward bool) string {
	at := 0
	for i, s := range list {
		if s == current {
			at = i
		}
	}
	if forward {
		return list[(at+1)%len(list)]
	}
	return list[(at+len(list)-1)%len(list)]
}

func reportTabs(tabs []ui.Tab, width int) string {
	const hint = "  (h/l)"
	if width <= len(hint) {
		return ui.Tabs(tabs, width)
	}
	return ui.Tabs(tabs, width-len(hint)) + ui.Faint(hint)
}

// dateRange is a date-range preset in days, 0 for all time. The web
// pages' date picker has no keyboard equivalent, so d cycles presets.
type dateRange int

var dateRanges = []dateRange{0, 7, 30, 90, 365}

func (r dateRange) since() string {
	if r == 0 {
		return ""
	}
	return time.Now().UTC().AddDate(0, 0, -(int(r) - 1)).Format("2006-01-02")
}

func (r dateRange) next() dateRange {
	for i, d := range dateRanges {
		if d == r {
			return dateRanges[(i+1)%len(dateRanges)]
		}
	}
	return 0
}

func (r dateRange) label() string {
	if r == 0 {
		return "all time"
	}
	return fmt.Sprintf("last %d days", r)
}

func (m Model) pageBottom(render func(int) string) int {
	return max(0, strings.Count(render(m.bodyWidth()), "\n")+1-m.bodyHeight())
}

func (m *Model) scrollPage(mo motion, render func(int) string) {
	switch mo {
	case noMotion:
		return
	case toTop:
		m.pageScroll = 0
	case toBottom:
		// Keep the end visible as the terminal or report changes size.
		m.pageScroll = math.MaxInt
	default:
		// After a resize the stored offset can be past the last visible row.
		bottom := m.pageBottom(render)
		current := min(m.pageScroll, bottom)
		m.pageScroll = max(0, min(bottom, current+mo.step(m.bodyHeight())))
	}
}

func (m Model) previewPage() int {
	rows := m.bodyHeight() - 4
	if ui.Preview(m.bodyWidth()).Stacked {
		rows /= 2
	}
	return max(1, rows)
}

// cursorList is a list with a cursor and a window of rows on screen.
type cursorList struct {
	cursor, scroll int
}

// move applies a motion to a list of n rows with page rows on screen.
func (l *cursorList) move(mo motion, n, page int) {
	last := max(0, n-1)
	switch mo {
	case toTop:
		l.cursor = 0
	case toBottom:
		l.cursor = last
	default:
		l.cursor = max(0, min(last, l.cursor+mo.step(page)))
	}
	l.cursor = min(l.cursor, last)
	if l.cursor < l.scroll {
		l.scroll = l.cursor
	} else if l.cursor >= l.scroll+page {
		l.scroll = l.cursor - page + 1
	}
	l.scroll = max(0, min(l.scroll, max(0, n-page)))
}

// window returns the lines of the rows on screen (page rows of one or
// more lines each), with every line of the cursor's row marked.
func (l cursorList) window(rows [][]string, page int) []string {
	start := min(l.scroll, max(0, len(rows)-page))
	var out []string
	for i := start; i < min(len(rows), start+page); i++ {
		mark := " "
		if i == l.cursor {
			mark = ui.Fg("accent").Render("▌")
		}
		for _, line := range rows[i] {
			out = append(out, mark+line)
		}
	}
	return out
}

// eventLines renders session events like the web UI's EventList: time,
// kind, duration, label and status, detail, and the session.
func eventLines(events []query.EventRow, width int) []string {
	var lines []string
	for _, e := range events {
		dur := ""
		if e.DurationMs > 0 {
			dur = ui.Duration(float64(e.DurationMs))
		}
		meta := strings.Join(nonEmpty(e.Label, e.Status), " · ")
		title := ui.OneLine(e.SessionTitle)
		if title == "" && len(e.SessionID) >= 8 {
			title = e.SessionID[:8]
		}
		session := ui.AgentDot(e.Agent) + " " + ui.Dim(ui.Truncate(title, 24)) + ui.Faint(fmt.Sprintf(" #%d", e.MessageSeq))
		kind := eventLabel[e.Kind]
		if kind == "" {
			kind = e.Kind
		}
		left := ui.Faint(ui.Fit(ui.When(e.At), 16)) + " " + ui.Fg("accent").Render(ui.Fit(kind, 12)) + " " +
			ui.Ink(ui.Fit(dur, 7)) + " " + ui.Dim(ui.Fit(meta, 22)) + " "
		detailW := max(0, width-ui.Width(left)-ui.Width(session)-2)
		lines = append(lines, left+ui.Faint(ui.Fit(ui.OneLine(e.Detail), detailW))+"  "+session)
	}
	return lines
}

// eventLabel is the web UI's EVENT_LABEL.
var eventLabel = map[string]string{
	"api_error":   "API error",
	"aborted":     "aborted",
	"tool_denied": "tool refused",
	"pr_link":     "pull request",
	"turn":        "turn",
	"compaction":  "compaction",
	"hook":        "hook",
}

func nonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
