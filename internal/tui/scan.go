package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// The Scan page mirrors ui/src/pages/Scan.tsx: secret findings by rule,
// active or all, each ignorable. i ignores or restores the selected
// finding through the same service call as the web UI, and the change
// feed refreshes every other open view.

type scanMsg struct {
	findings []query.ScanFinding
	rules    []query.ScanRule
	status   query.ArchiveStatus
}

type scanIgnoredMsg struct{}

func (m Model) loadScan() tea.Cmd {
	return func() tea.Msg {
		findings, err := m.svc.ScanFindings(m.ctx, true)
		if err != nil {
			return errMsg{err}
		}
		rules, err := m.svc.ScanRules(m.ctx)
		if err != nil {
			return errMsg{err}
		}
		status, err := m.svc.ArchiveStatus(m.ctx)
		if err != nil {
			return errMsg{err}
		}
		return scanMsg{findings: findings, rules: rules, status: status}
	}
}

// shownFindings are the findings on screen, grouped by rule in the rules'
// order, as the web page groups them.
func (m Model) shownFindings() []query.ScanFinding {
	order := map[string]int{}
	for i, r := range m.scan.rules {
		order[r.RuleID] = i
	}
	var out []query.ScanFinding
	for _, f := range m.scan.findings {
		if m.scanAll || !f.Ignored {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].RuleID] < order[out[j].RuleID] })
	return out
}

func (m Model) keyScan(key string, mo motion) (Model, tea.Cmd) {
	shown := m.shownFindings()
	switch key {
	case "t":
		m.scanAll, m.scanList = !m.scanAll, cursorList{}
		return m, nil
	case "i":
		if m.scanList.cursor < len(shown) {
			f := shown[m.scanList.cursor]
			return m, func() tea.Msg {
				if err := m.svc.SetScanIgnore(m.ctx, f.ID, !f.Ignored); err != nil {
					return errMsg{err}
				}
				return scanIgnoredMsg{}
			}
		}
	case "enter":
		if m.scanList.cursor < len(shown) {
			f := shown[m.scanList.cursor]
			// message/<agent>/<session id>: open the session.
			if parts := strings.SplitN(f.NaturalKey, "/", 3); f.EntityType == "message" && len(parts) == 3 {
				return m.openAt(sessionRef{parts[1], parts[2]}, &f.Line)
			}
			if parts := strings.SplitN(f.NaturalKey, "/", 4); f.EntityType == "artifact" && len(parts) == 4 {
				return m.openArtifact(query.ArtifactSummary{Agent: parts[1], Kind: parts[2], Name: parts[3]})
			}
		}
	}
	m.scanList.move(mo, len(shown), m.scanPage())
	return m, nil
}

func (m Model) scanPage() int { return max(1, m.bodyHeight()-11) }

func (m Model) viewScan(width int) string {
	shown := m.shownFindings()
	active := 0
	for _, f := range m.scan.findings {
		if !f.Ignored {
			active++
		}
	}
	rulesWithActive := 0
	for _, r := range m.scan.rules {
		if r.Active > 0 {
			rulesWithActive++
		}
	}
	mode := ui.Fg("accent").Bold(true).Render("▸ active") + " " + ui.Faint(ui.Count(active)) + "   " + ui.Dim("all") + " " + ui.Faint(ui.Count(len(m.scan.findings)))
	if m.scanAll {
		mode = ui.Dim("active") + " " + ui.Faint(ui.Count(active)) + "   " + ui.Fg("accent").Bold(true).Render("▸ all") + " " + ui.Faint(ui.Count(len(m.scan.findings)))
	}
	summary := ui.Faint("No active findings.")
	if active > 0 {
		summary = ui.Fg("warn").Render(ui.Plural(active, "active finding")) + ui.Faint(" across "+ui.Plural(rulesWithActive, "rule")+". Ignoring one survives re-scans.")
	}
	if m.scan.status.Scan.Pending {
		summary += ui.Faint("  · a scan is pending")
	}
	completed := "Not recorded"
	if stamp := m.scan.status.Scan.CompletedAt; stamp != "" {
		completed = ui.When(stamp)
	}
	index := "Latest index run · not recorded"
	if run := m.scan.status.LastRun; run != nil {
		index = fmt.Sprintf("Latest index run · %s · %d parse failures · %d truncations · %d warnings", run.Status, run.ParseFailures, run.Truncations, run.Warnings)
	}
	header := []string{
		ui.PageHeader("Secret scan", "", width),
		ui.Fit(ui.Dim("t:")+" "+mode+"   "+ui.Dim("i:")+ui.Faint("ignore/restore")+"   "+ui.Dim("enter:")+ui.Faint("open session"), width),
		ui.Fit(summary, width),
		ui.Fit(ui.Dim("Last completed scan · "+completed), width),
		ui.Fit(ui.Faint(m.scan.status.Scan.Scope), width),
		ui.Fit(ui.Faint(index), width),
		"",
	}
	if len(shown) == 0 {
		return strings.Join(header, "\n")
	}
	selected := shown[min(m.scanList.cursor, len(shown)-1)]
	header = append(header, ui.Fit(ui.Fg("warn").Render("Redacted  "+ui.OneLine(selected.MatchRedacted))+"  "+ui.Ink(ui.OneLine(selected.Description)), width), ui.Fit(ui.Dim(ui.OneLine(selected.NaturalKey))+"  "+ui.Faint(ui.When(selected.ScannedAt)), width), "")
	// Redacted matches are short ("6b58…a6"); the location needs the room.
	const ruleW, matchW = 24, 12
	var rows [][]string
	prev := ""
	for _, f := range shown {
		rule := ui.Fg("warn").Render(ui.Fit(ui.Sanitize(f.RuleID), ruleW))
		if f.RuleID == prev {
			rule = strings.Repeat(" ", ruleW) // the group continues
		}
		prev = f.RuleID
		where := ui.Sanitize(f.NaturalKey)
		if parts := strings.SplitN(f.NaturalKey, "/", 3); f.EntityType == "message" && len(parts) == 3 && len(parts[2]) >= 8 {
			where = "session " + ui.Sanitize(parts[2][:8]) + " #" + ui.Count(f.Line)
		}
		state := ui.Faint("        ")
		if f.Ignored {
			state = ui.Faint("ignored ")
		}
		redacted := ui.Sanitize(f.MatchRedacted)
		match := ui.Ink(redacted)
		if f.Ignored {
			match = ui.Faint(redacted)
		}
		if width < 65 {
			rows = append(rows, []string{ui.Fit(match+" "+state+" "+ui.OneLine(f.RuleID), width-1)})
			continue
		}
		rows = append(rows, []string{rule + " " + state + ui.Fit(match, matchW) + " " + ui.Fit(ui.Dim(where), width-1-ruleW-1-8-matchW-1)})
	}
	return strings.Join(append(header, m.scanList.window(rows, m.scanPage())...), "\n")
}
