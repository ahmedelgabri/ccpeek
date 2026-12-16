package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/query"
)

func TestProjectSidebar(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	m.width = 120
	m = press(t, m, "b")
	if strings.Contains(m.View(), "All projects") {
		t.Fatal("sidebar did not collapse")
	}
	m = press(t, m, "p")
	if !strings.Contains(m.View(), "All projects") {
		t.Fatal("picker inaccessible")
	}
	m = press(t, m, "esc")
	if strings.Contains(m.View(), "All projects") {
		t.Fatal("lost sidebar preference")
	}
}

func TestProjectLibrary(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	m = press(t, press(t, press(t, m, "p"), "j"), "enter")
	if !strings.Contains(m.View(), "claude-code 3") || !strings.Contains(m.View(), "MEMORY.md") {
		t.Fatalf("missing agents or edits:\n%s", m.View())
	}
	m = press(t, m, "A")
	if m.view != viewArtifacts || len(m.artifacts) == 0 || m.artFilter.project != "/home/u/demo/api" {
		t.Fatal("unscoped library")
	}
	m = press(t, m, "enter")
	m = press(t, m, "s")
	if m.view != viewTail {
		t.Fatal("missing source session")
	}
}

func TestOverviewSelectAndProjectPreview(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	next := m.overview.recent[1]
	opened := press(t, press(t, m, "n"), "enter")
	if opened.tail.id != next.ID {
		t.Fatal("did not open selected overview session")
	}
	m = press(t, press(t, m, "P"), "i")
	if !strings.Contains(m.View(), "Latest message") {
		t.Fatalf("missing preview: %s", m.View())
	}
	m = press(t, m, "j")
	if m.latest == nil || m.latest.message == "" || !strings.Contains(m.View(), "Latest message") {
		t.Fatal("lost preview after selection")
	}
	m = press(t, m, "f")
	if m.cursor != 0 {
		t.Fatal("follow newest did not select first session")
	}
}

func TestOverviewYears(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	m.width, m.height = 60, 16
	m.overview.stats.Activity = []query.DayActivity{{Day: "2016-02-29", UpdatedSessions: 1}, {Day: "2020-12-31", UpdatedSessions: 2}}
	for _, step := range []struct{ key, year string }{
		{"", "2020"}, {"[", "2016"}, {"[", "2016"}, {"]", "2020"}, {"left", "2016"}, {"0", "2020"},
	} {
		if step.key != "" {
			m = press(t, m, step.key)
		}
		if !strings.Contains(m.View(), step.year+" · UTC") || !strings.Contains(m.View(), "active day") {
			t.Fatalf("after %q: expected calendar year %s:\n%s", step.key, step.year, m.View())
		}
	}
}

func TestHourlyOverview(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "d")
	if !strings.Contains(m.View(), "MESSAGES PER HOUR") {
		t.Fatal("missing hourly grid")
	}
	if day := press(t, m, "D"); day.sessFilter.during != "2026-07-03" {
		t.Fatal("missing selected day")
	}
	if week := press(t, m, "W"); week.sessFilter.during != m.week.Since+".."+m.week.Until {
		t.Fatal("missing week")
	}
	m = press(t, m, "enter")
	if m.view != viewSessions || len(m.sessions) != 1 || m.sessFilter.during != "2026-07-03T14" {
		t.Fatal("hour did not open its sessions")
	}
	m = press(t, m, "x")
	if m.sessFilter.during != "" || len(m.sessions) != 3 {
		t.Fatal("hour stuck after clearing filters")
	}
}

func TestDailyChartCoverage(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "3")
	m.usage.model = "experimental-audit-model"
	m = drive(t, m, m.loadUsage())
	if len(m.usageData.rows) != 1 || !m.usageData.rows[0].HasUnpriced {
		t.Fatalf("expected one unpriced day: %+v", m.usageData.rows)
	}
	chart := m.timeline(60)
	if !strings.Contains(chart, "claude-code") || !strings.Contains(chart, m.usageData.rows[0].Group) ||
		!strings.Contains(chart, "incomplete") || strings.Contains(chart, "█") {
		t.Errorf("unpriced usage needs a date and a warning, not a cost bar:\n%s", chart)
	}

	effort := insightsMsg{effortDays: []query.EffortRow{
		{Day: "2026-07-01", Level: "high", Requests: 2},
		{Day: "2026-07-03", Level: "low", Requests: 1},
	}}
	plot := strings.Join(m.insightsEffort(effort, 64, 60), "\n")
	if !strings.Contains(plot, "2026-07-01") || !strings.Contains(plot, "2026-07-03") {
		t.Errorf("short charts must still label both dates:\n%s", plot)
	}
}

func TestUsageDrillDown(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "3")
	m.width, m.height = 60, 16
	if !strings.Contains(m.View(), "▸ "+m.usageData.rows[0].Group) || !strings.Contains(m.View(), "Reported") {
		t.Fatalf("lost Usage selection:\n%s", m.View())
	}
	day := m.usageData.rows[0].Group
	m = press(t, m, "enter")
	if m.view != viewSessions || m.sessFilter.during != day || len(m.sessions) == 0 {
		t.Fatalf("missing usage day %s: %s", day, m.View())
	}
}

func TestErrorGridSelection(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "4")
	m.width, m.height = 60, 16
	m.insightsData.cells = []query.EventStat{{Day: "2026-10-01", Kind: "api_error", Group: "rate_limit", Count: 5, Sessions: 2, Projects: 1}}
	m, _ = m.keyInsights("c", noMotion)
	m.insightsData.filter = m.insights
	if !strings.Contains(m.View(), "▸5") || !strings.Contains(m.View(), "2026-10-01") {
		t.Fatalf("selected error cell is off screen:\n%s", m.View())
	}
	grid := errorGrid(m.insightsData, 110, 106, 40)
	if !strings.Contains(grid, "5 events · 2 sessions · 1 project") {
		t.Fatal(grid)
	}
	m, _ = m.keyInsights("C", noMotion)
	if m.insights.cell.day != "" {
		t.Fatal("did not clear cell")
	}
	for _, label := range []string{"quota", "server", "busy", "unavailable", "timeout"} {
		m.insightsData.cells = append(m.insightsData.cells, query.EventStat{
			Day: "2026-10-01", Kind: "api_error", Group: label, Count: 1,
		})
	}
	m, _ = m.keyInsights("C", noMotion)
	m.insightsData.filter = m.insights
	if !strings.Contains(m.View(), "▸1") || !strings.Contains(m.View(), "timeout") {
		t.Fatalf("lost the last error class:\n%s", m.View())
	}
}

func TestNarrowFilterBars(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	m.width, m.height = 60, 16

	insights := press(t, press(t, m, "4"), "h")
	if !strings.Contains(insights.View(), "▸ effort") {
		t.Errorf("last Insights tab hidden:\n%s", insights.View())
	}
	artifacts := press(t, m, "6")
	for range artifacts.artKinds {
		artifacts = press(t, artifacts, "k")
		if !strings.Contains(artifacts.View(), "▸ "+kindLabel(artifacts.artFilter.kind)) {
			t.Errorf("selected artifact kind hidden:\n%s", artifacts.View())
			break
		}
	}
	finder := press(t, typeKeys(t, press(t, m, "F"), "login"), "enter")
	finder = press(t, finder, "h")
	finder.width = 48
	if !strings.Contains(finder.View(), "▸ artifact") {
		t.Errorf("last search scope hidden:\n%s", finder.View())
	}
	if strings.Count(finder.View(), "deadbeef01.txt") != 1 || strings.Contains(finder.View(), "project:") {
		t.Errorf("duplicate preview heading or empty project filter:\n%s", finder.View())
	}
}

func TestFindSelectionAfterRefresh(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "F")
	m = press(t, typeKeys(t, m, "login"), "enter")
	m = press(t, press(t, press(t, m, "l"), "l"), "l")
	m = press(t, m, "j")
	before := m.archive.hits[m.archive.list.cursor]
	if before.ToolSeq == nil {
		t.Fatal("need a file call")
	}
	// The same file path can occur in more than one call.
	result := m.archive.result
	result.Hits = slices.Clone(result.Hits)
	slices.Reverse(result.Hits)
	next, _ := m.Update(hitsMsg{text: "login", result: result})
	a := next.(Model).archive
	if got := a.hits[a.list.cursor]; got.ToolSeq == nil || *got.ToolSeq != *before.ToolSeq || got.SessionID != before.SessionID {
		t.Fatalf("changed selected call on refresh: %v instead of %v", got, before)
	}
}

func TestPreviewAfterResize(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "F")
	m = press(t, typeKeys(t, m, "login"), "enter")
	m = press(t, m, "G")
	m.width, m.height = 60, 16
	if !strings.Contains(m.View(), "▌") {
		t.Fatalf("the selected search row scrolled out of its list after resize:\n%s", m.View())
	}
}

func TestFindPendingFilter(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "F")
	m = press(t, typeKeys(t, m, "login"), "enter")
	if len(m.archive.hits) == 0 {
		t.Fatal("expected login results")
	}
	previous := m
	ctx, cancel := context.WithCancel(m.ctx)
	previous.ctx = ctx
	cancel()
	m = typeKeys(t, press(t, m, "p"), "missing-project")
	m, search := m.keyInput("enter")
	m = drive(t, m, previous.loadArchive())
	if m.err != nil {
		t.Fatalf("new filter inherited an earlier error: %v", m.err)
	}
	m = press(t, m, "enter")
	if m.view != viewFind || !strings.Contains(m.View(), "Searching…") {
		t.Fatalf("Enter opened a previous match while the project search was pending:\n%s", m.View())
	}
	m = drive(t, m, search)
	if !strings.Contains(m.View(), "No results.") {
		t.Fatalf("expected the new search to finish:\n%s", m.View())
	}
}

func TestFindCall(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "F")
	m = press(t, typeKeys(t, m, "login"), "enter")
	m = press(t, typeKeys(t, press(t, m, "p"), "demo/api"), "enter")
	for range 3 {
		m = press(t, m, "l")
	}
	if m.archive.scope != "file" || len(m.archive.hits) == 0 || m.archive.hits[0].ToolSeq == nil {
		t.Fatalf("missing file match: %s", m.View())
	}
	seq := *m.archive.hits[0].ToolSeq
	m = press(t, m, "t")
	if m.sessTab != "trace" || m.traceDetail == nil || m.traceDetail.Seq != seq {
		t.Fatalf("wrong call: %s", m.View())
	}
}

func TestArchiveViews(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	for _, tc := range []struct{ key, heading string }{{"P", "Projects"}, {"F", "Search archive"}} {
		cur := press(t, m, tc.key)
		if !strings.Contains(cur.View(), tc.heading) {
			t.Fatalf("%s did not open %s", tc.key, tc.heading)
		}
		if tc.key == "F" {
			for _, r := range "login" {
				cur = press(t, cur, string(r))
			}
			cur = press(t, cur, "enter")
			if !strings.Contains(strings.ToLower(cur.View()), "rate limiting") {
				t.Fatal("missing search preview")
			}
		}
		for _, width := range []int{120, 60, 24} {
			cur.width = width
			fitsScreen(t, cur, tc.heading)
		}
		cur = press(t, cur, "enter")
		if cur.view != viewTail || cur.detail == nil {
			t.Errorf("%s did not open session", tc.heading)
		}
	}
}

func TestOverviewActiveSessions(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	row := &m.overview.recent[0]
	row.Title = "Active session"
	row.ModifiedAt = time.Now().Add(-time.Minute).Format(time.RFC3339)
	next, cmd := m.Update(overviewMsg(m.overview))
	m = next.(Model)
	view := m.overviewRecent(65)
	if cmd == nil || !strings.Contains(view, "Active now") || strings.Count(view, "Active session") != 1 || !strings.Contains(view, "●") {
		t.Fatalf("missing active session or expiry: %s", view)
	}
	row.ModifiedAt = time.Now().Add(-recentlyChanged).Format(time.RFC3339)
	if strings.Contains(m.overviewRecent(65), "Active now") {
		t.Fatal("expired session still active")
	}
}

func TestProjectsShowsRecentSessionAndWorkspace(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	stamp := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	m.sessions[0].ModifiedAt = stamp
	m.sessions[0].Title = "Active session"
	m.projects[0].LastActive = stamp
	next, cmd := m.Update(sessionsMsg{rows: m.sessions, filter: m.sessFilter, limit: sessionsPage})
	m = next.(Model)
	if cmd == nil || m.activityDeadline.IsZero() {
		t.Fatal("no refresh scheduled for the end of the activity window")
	}
	view := m.View()
	if !strings.Contains(view, "Active now") || strings.Count(view, "●") != 2 || strings.Count(view, "Active session") != 1 {
		t.Fatalf("expected one active session and project:\n%s", view)
	}
	m.sessions[0].ModifiedAt = time.Now().Add(-3 * time.Minute).Format(time.RFC3339)
	m.projects[0].LastActive = m.sessions[0].ModifiedAt
	if strings.Contains(m.View(), "Active now") || strings.Contains(m.View(), "●") {
		t.Fatal("idle activity still pinned")
	}
}

func TestProjectPickerScopesExistingSessionFilters(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "P")
	if m.view != viewSessions {
		t.Fatal("P and 2 should open the same browser")
	}
	m = press(t, typeKeys(t, press(t, m, "/"), "auth"), "enter")
	m = press(t, m, "s")
	for _, w := range []int{120, 60, 24} {
		m.width = w
		picker := press(t, m, "p")
		fitsScreen(t, picker, "projects")
		if !strings.Contains(picker.View(), "All projects") {
			t.Fatal("missing all projects option")
		}
	}
	m.width = 120
	m = press(t, typeKeys(t, press(t, press(t, m, "p"), "/"), "demo/api"), "enter")
	if m.sessFilter.project != "/home/u/demo/api" || m.sessFilter.query != "auth" || !m.sessFilter.subagents || len(m.sessions) == 0 {
		t.Fatalf("selecting a project lost filters: %+v\n%s", m.sessFilter, m.View())
	}
	if !strings.Contains(m.View(), "tokens") {
		t.Fatalf("missing project totals:\n%s", m.View())
	}
	m = press(t, press(t, press(t, m, "p"), "home"), "enter")
	if m.sessFilter.project != "" || m.sessFilter.query != "auth" || !m.sessFilter.subagents {
		t.Fatalf("all projects lost filters: %+v", m.sessFilter)
	}
}

func TestLibraryInspectors(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	runs := press(t, press(t, m, "5"), "u")
	if !strings.Contains(runs.View(), "Run history") {
		t.Fatal("missing command runs")
	}
	art := press(t, press(t, m, "6"), "p")
	if !strings.Contains(art.View(), "Preview") || art.view != viewArtifacts {
		t.Fatal("missing inline preview")
	}
	// A stacked preview has the full row, not the width of a side panel.
	art.width, art.height = 60, 16
	const line = "Check permissions before updating a project"
	art.artifact = &query.ArtifactDetail{Content: line}
	art.artVer++
	if !strings.Contains(art.View(), line) {
		t.Fatalf("short preview line wrapped on a narrow terminal:\n%s", art.View())
	}
}

func TestPromptAndContextJumps(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	m = press(t, m, "[")
	if m.anchor == nil || m.sessTab != "transcript" || !strings.Contains(m.View(), "Add rate limiting") {
		t.Fatal("missing prompt jump")
	}
	m = press(t, m, "h")
	if m.sessTab != "context" || !strings.Contains(m.View(), "Request ") {
		t.Fatal("missing request inspector")
	}
	m = press(t, m, "enter")
	if m.sessTab != "transcript" || m.anchor == nil || *m.anchor != m.context.Points[len(m.context.Points)-1].Seq {
		t.Fatal("expected last request")
	}
}

func TestSubagentBranchNavigation(t *testing.T) {
	fx := newFixture(t)
	dir := filepath.Join(filepath.Dir(fx.source), tailSession, "subagents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	turn := `{"type":"user","sessionId":"` + tailSession + `","uuid":"child-message","timestamp":"2026-07-01T10:01:00Z","message":{"role":"user","content":"Audit login logs"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "agent-child.jsonl"), []byte(turn), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(dir, "workflows", "wf_1")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "agent-leaf.jsonl"), []byte(strings.ReplaceAll(turn, "Audit login logs", "Nested audit")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "agent-leaf.meta.json"), []byte(`{"parentAgentId":"child","agentType":"workflow-subagent"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fx.run()
	m := press(t, start(t, fx.svc).m, "2")
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	for range m.visibleTabs() {
		if m.sessTab == "subagents" {
			break
		}
		m = press(t, m, "l")
	}
	if !strings.Contains(m.View(), "Nested audit") {
		t.Fatalf("missing nested branch: %s", m.View())
	}
	m = press(t, m, "j")
	if !strings.Contains(m.View(), "user · Nested audit") {
		t.Fatalf("missing selected activity:\n%s", m.View())
	}
	m = press(t, m, "k")
	m = press(t, m, "z")
	if strings.Contains(m.View(), "Nested audit") {
		t.Fatal("folded branch still visible")
	}
	m = press(t, m, "z")
	if m.sessTab != "subagents" || !strings.Contains(m.View(), "Audit login logs") {
		t.Fatal("missing child branch")
	}
	m = press(t, m, "enter")
	if m.tail.id != "agent-child" {
		t.Fatal("did not open child transcript")
	}
	m = press(t, m, "esc")
	if m.tail.id != tailSession || m.sessTab != "subagents" {
		t.Fatal("did not return to parent branch")
	}
}

func TestNarrowSessionNavigation(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	m.width, m.height = 60, 16
	m = press(t, m, "h")
	if !strings.Contains(m.View(), "▸ context") || !strings.Contains(m.View(), "Request ") {
		t.Fatalf("missing active tab or request:\n%s", m.View())
	}
}

func TestTranscriptReadingModes(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	m.height = 46
	check := func(want string, hidden string) {
		t.Helper()
		view := strings.Join(m.tailLines(), "\n")
		if !strings.Contains(view, want) || strings.Contains(view, hidden) {
			t.Fatalf("want %q, not %q:\n%s", want, hidden, view)
		}
	}
	check("2 calls", "internal/auth/login.go")
	m = press(t, m, "z")
	check("internal/auth/login.go", "▹ 2 calls")
	m = press(t, m, "v")
	check("login handler first", "2 calls")
	m = press(t, m, "v")
	check("Add rate limiting", "login handler first")
	m = press(t, m, "v")
	check("internal/auth/login.go", "Add rate limiting")
	m = press(t, m, "v")
	check("Compacted conversation history", "login handler first")
}

func TestTranscriptFailureBelowLongThinking(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	if _, err := fx.store.DB().ExecContext(ctx, `UPDATE tool_calls SET result_status='error' WHERE kind='file_edit'`); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.store.DB().ExecContext(ctx, `UPDATE messages SET thinking_text=? WHERE seq=3`, strings.Repeat("Long thought. ", 180)); err != nil {
		t.Fatal(err)
	}
	m := start(t, fx.svc).m
	m.width, m.height = 60, 16
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = press(t, drive(t, m, cmd), "!")
	if !strings.Contains(m.View(), "Failed Edit") {
		t.Fatalf("jump stopped before failed call:\n%s", m.View())
	}
	inspected := press(t, m, "i")
	if inspected.traceDetail == nil || inspected.traceDetail.Kind != "file_edit" {
		t.Fatal("failure lost on inspection")
	}
}

func TestInspectFromTranscriptAndFiles(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	scroll := m.scroll
	m = press(t, m, "i")
	if m.traceDetail == nil || m.sessTab != "trace" {
		t.Fatalf("missing inspector: %s", m.View())
	}
	m = press(t, m, "esc")
	if m.sessTab != "transcript" || m.scroll != scroll {
		t.Fatal("lost reading position")
	}
	first := m.traceDetail.Seq
	m = press(t, press(t, m, "n"), "i")
	if m.traceDetail == nil || m.traceDetail.Seq == first || m.traceDetail.Kind != "file_edit" {
		t.Fatal("could not select second visible tool")
	}
	m = press(t, m, "esc")
	if m.scroll != scroll || m.sessTab != "transcript" {
		t.Fatal("lost reading position on selected tool")
	}
	m.sessTab = "files"
	m = press(t, m, "z")
	if !m.changesOnly || len(m.traceRows()) != 1 || m.traceDetail == nil || m.traceDetail.Kind != "file_edit" {
		t.Fatal("missing selected file diff")
	}
	if !strings.Contains(m.View(), "▸ ") || !strings.Contains(m.View(), "login.go") {
		t.Fatalf("file selection missing beside diff:\n%s", m.View())
	}
	m = press(t, m, "c")
	if m.changesOnly || m.tabScroll != 0 {
		t.Fatal("lost grouped file")
	}
}

func TestTraceRepeatsExactCommand(t *testing.T) {
	fx := newFixture(t)
	f, err := os.OpenFile(fx.source, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"sessionId":"` + tailSession + `","type":"assistant","uuid":"repeat","timestamp":"2026-07-01T15:00:00Z","message":{"role":"assistant","id":"repeat","content":[{"type":"tool_use","id":"first","name":"Bash","input":{"command":"go test"}},{"type":"tool_use","id":"other","name":"Bash","input":{"command":"go vet"}},{"type":"tool_use","id":"again","name":"Bash","input":{"command":"go test"}}]}}` + "\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	fx.run()
	m := start(t, fx.svc).m
	m.width = 124
	groups := press(t, m, "5")
	if len(groups.cmdPreview) != 2 || !strings.Contains(groups.View(), "Run history · 2 runs") {
		t.Fatalf("expected the two exact runs in the preview: %s", groups.View())
	}
	fitsScreen(t, groups, "command history")
	groups.width = 60
	if groups.previewCommands() != nil {
		t.Fatal("narrow list should not fetch an invisible preview")
	}
	m, cmd := m.openTrace(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	m = press(t, press(t, press(t, m, "j"), "j"), "enter")
	if m.traceDetail == nil || m.traceDetail.NextSameSeq == nil {
		t.Fatalf("missing repetition: %s", m.View())
	}
	m = press(t, m, "=")
	if m.tabScroll != 4 || m.traceDetail.Seq != m.tools[4].Seq {
		t.Fatal("did not inspect the next exact command")
	}
}

func TestTraceTrackJump(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	m, cmd := m.openTrace(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	if !strings.Contains(m.View(), "prompts") {
		t.Fatal("missing prompt track")
	}
	m = press(t, m, "]")
	if m.tabScroll == 0 || !strings.Contains(m.View(), "Prompt #") {
		t.Fatalf("missing prompt or next track: %s", m.View())
	}
	m.width, m.height = 60, 16
	m = press(t, m, "enter")
	m.traceDetail.ResultExcerpt = strings.Repeat("output\n", 20)
	if !strings.Contains(m.View(), "◆") || !strings.Contains(m.View(), "output") {
		t.Fatalf("lost selected track or result:\n%s", m.View())
	}
}

func TestSessionReplay(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	m = press(t, m, "p")
	if m.sessTab != "replay" || !strings.Contains(m.View(), "Add rate limiting") {
		t.Fatal("replay should begin with the prompt")
	}
	m = press(t, m, "]")
	if m.sessTab != "replay" || m.tabScroll != 1 {
		t.Fatal("] should step through replay without switching tabs")
	}
	m = press(t, m, "0")
	if m.tabScroll != 0 {
		t.Fatal("0 should rewind replay")
	}
	m.width, m.height = 60, 16
	if !strings.Contains(m.View(), "▸ replay") || !strings.Contains(m.View(), "Paused") {
		t.Fatal("replay position should stay visible in a short terminal")
	}
	for i, step := range m.steps {
		if !isTurn(step) {
			m.tabScroll = i
			m = press(t, m, "enter")
			m.traceDetail.ResultExcerpt = strings.Repeat("output\n", 20)
			if !strings.Contains(m.View(), "Paused") || !strings.Contains(m.View(), "output") {
				t.Fatalf("long result hid replay position or output:\n%s", m.View())
			}
			break
		}
	}
	m = press(t, m, "G")
	if !strings.Contains(m.View(), "Reply") {
		t.Fatal("replay should include the final reply")
	}
	m = press(t, m, "enter")
	if m.sessTab != "transcript" {
		t.Fatal("reply should open its transcript position")
	}
}

func TestSessionEscClearsTailAndToolsRaceRealignsAnchor(t *testing.T) {
	fx := newFixture(t)
	m := start(t, fx.svc).m
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)

	// Leaving a session via esc must clear m.tail so subsequent feed events do
	// not reload the closed session in the background.
	m = press(t, m, "esc")
	if m.view == viewTail || m.tail.id != "" {
		t.Fatalf("esc left view=%v tail=%+v", m.view, m.tail)
	}

	// Re-open anchored at seq 0, and deliver transcriptMsg BEFORE toolsMsg to
	// exercise the async arrival race.
	seq := 0
	m, _ = m.openAt(sessionRef{"claude-code", tailSession}, &seq)
	m.readingCall = 0
	callSeq := 0
	m.pendingCall = &callSeq

	msgs, err := fx.svc.Transcript(m.ctx, "claude-code", tailSession, query.TranscriptOptions{FromSeq: 0, Thinking: true, Timeline: true, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	tools, err := fx.svc.SessionTools(m.ctx, "claude-code", tailSession, query.ToolsFilter{Compact: true})
	if err != nil {
		t.Fatal(err)
	}

	next, _ := m.Update(transcriptMsg{ref: m.tail, from: -1, anchor: m.anchor, msgs: msgs})
	m = next.(Model)
	if m.pendingCall == nil {
		t.Fatal("pendingCall was dropped before toolsMsg arrived")
	}
	next, _ = m.Update(toolsMsg{ref: m.tail, rows: tools})
	m = next.(Model)
	if m.pendingCall != nil || !m.toolsLoaded {
		t.Fatalf("toolsMsg did not resolve pendingCall (pending=%v, loaded=%v)", m.pendingCall, m.toolsLoaded)
	}
}

func TestSubagentsPreviewFitsBodyHeight(t *testing.T) {
	fx := newFixture(t)
	m := start(t, fx.svc).m
	m.width, m.height = 100, 24
	m.view = viewTail
	m.sessTab = "subagents"
	children := make([]query.SessionSummary, 30)
	for i := range children {
		children[i] = query.SessionSummary{
			Agent: "claude-code", ID: "sub-" + string(rune('a'+i%26)),
			Title: "Branch", CreatedAt: "2026-07-01T10:00:00Z", ModifiedAt: "2026-07-01T10:01:00Z",
		}
	}
	m.detail = &query.SessionDetail{
		SessionSummary: query.SessionSummary{
			Agent: "claude-code", ID: "parent", Title: "Parent",
			CreatedAt: "2026-07-01T10:00:00Z", ModifiedAt: "2026-07-01T10:10:00Z",
		},
		Subagents: children,
	}
	lines := m.branchLines(m.bodyWidth())
	if got, maxH := len(lines), m.sessionBodyHeight(); got > maxH {
		t.Fatalf("branchLines returned %d lines, exceeds sessionBodyHeight %d (clips preview)", got, maxH)
	}
}

func TestLoadTailRewindsToLastGroupLeader(t *testing.T) {
	fx := newFixture(t)
	m := start(t, fx.svc).m
	m, cmd := m.openSession(sessionRef{"claude-code", tailSession})
	m = drive(t, m, cmd)
	if len(m.transcript) < 2 {
		t.Fatalf("expected at least 2 messages in fixture transcript, got %d", len(m.transcript))
	}
	// Simulate a loaded transcript whose last message belongs to an earlier group leader.
	last := m.transcript[len(m.transcript)-1]
	leader := m.transcript[0].Seq
	m.transcript[len(m.transcript)-1].Timeline = &query.TimelineEntry{Group: leader, Type: "result"}
	msg := m.loadTail(m.tail, last.Seq+1)()
	tm, ok := msg.(transcriptMsg)
	if !ok {
		t.Fatalf("expected transcriptMsg, got %T: %+v", msg, msg)
	}
	if tm.from != leader {
		t.Fatalf("loadTail from = %d, want rewound group leader %d", tm.from, leader)
	}
}
