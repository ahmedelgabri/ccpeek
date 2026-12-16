package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

type branchRow struct {
	session query.SessionSummary
	depth   int
}

type branchTree struct {
	rows        []branchRow
	first, last time.Time
}

func (m Model) branchTree() branchTree {
	var tree branchTree
	if m.detail == nil {
		return tree
	}
	// Folding a branch should not rescale every other row.
	var visit func(query.SessionSummary, int, bool)
	visit = func(s query.SessionSummary, depth int, visible bool) {
		if visible && depth >= 0 {
			tree.rows = append(tree.rows, branchRow{s, depth})
		}
		start, e1 := time.Parse(time.RFC3339, s.CreatedAt)
		end, e2 := time.Parse(time.RFC3339, s.ModifiedAt)
		if e1 == nil && e2 == nil && !end.Before(start) {
			if tree.first.IsZero() || start.Before(tree.first) {
				tree.first = start
			}
			if end.After(tree.last) {
				tree.last = end
			}
		}
		for _, child := range s.Children {
			visit(child, depth+1, visible && !m.folded[s.ID])
		}
	}
	root := m.detail.SessionSummary
	root.Children = m.detail.Subagents
	visit(root, -1, true)
	return tree
}

func (tree branchTree) span(s query.SessionSummary, width int, tone string) string {
	start, e1 := time.Parse(time.RFC3339, s.CreatedAt)
	end, e2 := time.Parse(time.RFC3339, s.ModifiedAt)
	if e1 != nil || e2 != nil || end.Before(start) {
		return ui.Fit(ui.Faint("—"), width)
	}
	cells := max(1, width-9)
	scale := float64(cells-1) / max(1, tree.last.Sub(tree.first).Seconds())
	left := int(start.Sub(tree.first).Seconds() * scale)
	right := int(end.Sub(tree.first).Seconds() * scale)
	bar := strings.Repeat(" ", left) + ui.Fg(tone).Render(strings.Repeat("━", right-left+1))
	return ui.Fit(bar, cells) + " " + ui.Fit(ui.Dim(ui.Duration(float64(end.Sub(start).Milliseconds()))), 8)
}

func (m Model) previewBranch() (Model, tea.Cmd) {
	rows := m.branchTree().rows
	m.latest = nil
	if len(rows) == 0 {
		return m, nil
	}
	m.tabScroll = min(m.tabScroll, len(rows)-1)
	cmd := m.previewSession(rows[m.tabScroll].session)
	return m, cmd
}

func (m Model) branchLines(width int) []string {
	tree := m.branchTree()
	if len(tree.rows) == 0 {
		return []string{ui.Faint("No subagents.")}
	}
	heading := "Recorded spans"
	if t := m.detail.SubagentTotal; t != nil {
		heading = fmt.Sprintf("%s · %s · %s across all descendants", ui.Plural(t.Sessions, "session"), ui.Plural(t.Messages, "message"), ui.Cost(t.CostUSD, t.UnpricedTokens > 0))
	}
	label := max(10, width/3)
	axis := max(10, width-label-2)
	lines := []string{ui.Fit(ui.Faint(heading), width), ui.Fit(ui.Fit("  Parent", label+2)+tree.span(m.detail.SessionSummary, axis, "accent"), width)}
	for i, row := range tree.rows {
		s := row.session
		mark := "↳ "
		if len(s.Children) > 0 {
			mark = "▾ "
			if m.folded[s.ID] {
				mark = "▸ "
			}
		}
		tone := "tool-read"
		if row.depth > 0 {
			tone = "assistant"
		}
		prefix := "  "
		if i == m.tabScroll {
			tone = "accent"
			prefix = ui.Fg(tone).Render("▸ ")
		}
		name := prefix + strings.Repeat("  ", min(row.depth, 4)) + mark + ui.OneLine(s.Title)
		if width < 44 {
			lines = append(lines, ui.Fit(name, width-2))
			continue
		}
		lines = append(lines, ui.Fit(name, label+2)+tree.span(s, axis, tone))
	}
	if m.tabScroll < len(tree.rows) {
		s := tree.rows[m.tabScroll].session
		h := m.sessionBodyHeight()
		// Budget: 2 header lines (heading + parent) + 1 summary line + 5 preview lines = 8.
		count := min(len(tree.rows), max(1, h-8))
		start := max(0, min(m.tabScroll-count/2, len(tree.rows)-count))
		lines = append(lines[:2], lines[2+start:2+start+count]...)
		lines = append(lines, ui.Fit(ui.OneLine(s.SubagentType)+"  "+ui.When(s.CreatedAt)+"  "+ui.Plural(s.ToolCalls, "call")+" · "+ui.Tokens(tokens(s.Tokens))+" tokens · "+ui.Cost(s.CostUSD, s.UnpricedTokens > 0), width))
		lines = append(lines, m.previewLines(width)...)
	}
	return lines
}
