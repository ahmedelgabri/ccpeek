package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/claude"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/secrets"
)

const tailSession = "11111111-aaaa-bbbb-cccc-111111111111"

type fixture struct {
	svc    *query.Service
	store  *db.Store
	run    func()
	source string
}

// newFixture indexes a COPY of the Claude fixtures, so tests can append.
func newFixture(t *testing.T) fixture {
	t.Helper()
	lipgloss.SetColorProfile(termenv.Ascii)
	ctx := context.Background()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	table, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "claude-code")
	if err := os.CopyFS(root, os.DirFS("../../testdata/agents/claude-code")); err != nil {
		t.Fatal(err)
	}
	runner := ingest.New(store, table, claude.New())
	opts := ingest.Options{
		ConfigRoots: map[canon.AgentSlug][]string{claude.Slug: {root}},
		Getenv:      func(string) string { return "" },
		Home:        "/nonexistent",
	}
	run := func() {
		t.Helper()
		if _, err := runner.Run(ctx, opts); err != nil {
			t.Fatal(err)
		}
	}
	run()
	return fixture{
		svc:    query.New(store, table),
		store:  store,
		run:    run,
		source: filepath.Join(root, "projects", "-home-u-demo-api", tailSession+".jsonl"),
	}
}

// drive runs cmd the way Bubble Tea would and feeds every resulting
// message back into the model. Commands still blocked after a moment
// (the feed wait) are left alone.
func drive(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(300 * time.Millisecond):
		return m
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = drive(t, m, c)
		}
		return m
	}
	if msg == nil {
		return m
	}
	next, cmd := m.Update(msg)
	return drive(t, next.(Model), cmd)
}

func press(t *testing.T, m Model, key string) Model {
	t.Helper()
	k := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	switch key {
	case "enter":
		k = tea.KeyMsg{Type: tea.KeyEnter}
	}
	switch key {
	case "ctrl+d":
		k = tea.KeyMsg{Type: tea.KeyCtrlD}
	case "ctrl+u":
		k = tea.KeyMsg{Type: tea.KeyCtrlU}
	}
	next, cmd := m.Update(k)
	return drive(t, next.(Model), cmd)
}

type session struct {
	m    Model
	feed chan tea.Msg
}

// start builds the model and follows the feed the way `ccpeek tui` does,
// with the program's Send replaced by a channel.
func start(t *testing.T, svc *query.Service) session {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	feed := make(chan tea.Msg, 16)
	go func() { _ = Follow(ctx, svc, func(msg tea.Msg) { feed <- msg }) }()
	m := New(ctx, svc)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)
	return session{drive(t, m, m.Init()), feed}
}

// next waits for the next feed batch and applies it.
func (s *session) next(t *testing.T) {
	t.Helper()
	select {
	case msg := <-s.feed:
		next, cmd := s.m.Update(msg)
		s.m = drive(t, next.(Model), cmd)
	case <-time.After(5 * time.Second):
		t.Fatal("no feed batch within 5s")
	}
}

func TestSessionsViewListsTheArchive(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	view := m.View()
	if !strings.Contains(view, "Projects") || !strings.Contains(view, "All projects") || !strings.Contains(view, "claude-code") {
		t.Fatalf("sessions view:\n%s", view)
	}
	if len(m.sessions) == 0 {
		t.Fatal("no sessions loaded")
	}
}

// TestOverviewMatchesTheWebPage: the Overview opens first and carries
// the web page's sections. Every line fits the terminal: a title with
// newlines (a whole first prompt) used to spill rows across the screen.
func TestOverviewMatchesTheWebPage(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	if m.view != viewOverview {
		t.Fatalf("first page = %d, want the overview", m.view)
	}
	m.overview.recent[0].Title = "first line of a prompt\n\nfunction search() {\n  return 1\n}"
	full := m.viewOverview(m.bodyWidth())
	for _, want := range []string{
		"Overview", "SESSIONS", "KNOWN COST", "TOKENS", "SCAN FINDINGS",
		"SESSIONS BY DAY", "LATEST SESSIONS", "AGENTS",
		"TOOL CALLS BY KIND", "WORKSPACES BY COST", "RECENT FILE EDITS", "first line of a prompt",
	} {
		if !strings.Contains(full, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	if strings.Contains(full, "function search") {
		t.Error("a title's second line reached the screen")
	}
	for i, line := range strings.Split(m.View(), "\n") {
		if w := lipgloss.Width(line); w > m.width {
			t.Errorf("line %d is %d cells wide, terminal is %d", i, w, m.width)
		}
	}
}

// TestTailFollowsAppendedMessages: a message appended to the open
// session's source shows up through the feed, without reloading the
// rest of the transcript.
func TestTailFollowsAppendedMessages(t *testing.T) {
	fx := newFixture(t)
	s := start(t, fx.svc)
	m := press(t, s.m, "2")
	for i, s := range m.sessions {
		if s.ID == tailSession {
			m.cursor = i
		}
	}
	m = press(t, m, "enter")
	if m.view != viewTail || len(m.transcript) == 0 {
		t.Fatalf("enter did not open the tail: view=%d, %d messages", m.view, len(m.transcript))
	}
	before := len(m.transcript)
	first := m.transcript[0].Seq

	f, err := os.OpenFile(fx.source, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"parentUuid":"u-105","isSidechain":false,"cwd":"/home/u/demo/api","sessionId":"` + tailSession + `","gitBranch":"main","type":"user","message":{"role":"user","content":"a line from the tui test"},"uuid":"u-tui","timestamp":"2026-07-01T15:00:00.000Z"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	fx.run()

	s.m = m
	s.next(t)
	m = s.m
	if !strings.Contains(m.View(), "a line from the tui test") {
		t.Fatalf("tail view after the append:\n%s", m.View())
	}
	if len(m.transcript) != before+1 || m.transcript[0].Seq != first {
		t.Errorf("transcript = %d messages from seq %d, want %d from seq %d (suffix swapped in)",
			len(m.transcript), m.transcript[0].Seq, before+1, first)
	}
	if !m.follow || !strings.Contains(m.View(), "following") {
		t.Error("tail stopped following")
	}
}

func TestUsagePageGroupsAndFilters(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "3")
	view := m.View()
	for _, want := range []string{"Usage", "over the current filters", "DAILY COST BY AGENT", "GROUPED BY DAY", "▸ day", "claude-code"} {
		if !strings.Contains(view, want) {
			t.Errorf("usage page lacks %q", want)
		}
	}
	if len(m.usageData.rows) == 0 || len(m.usageData.timeline) == 0 {
		t.Fatalf("usage loaded %d rows and %d timeline series", len(m.usageData.rows), len(m.usageData.timeline))
	}
	for _, group := range []string{"model", "project", "agent", "blocks", "day"} {
		m = press(t, m, "l")
		if m.usage.group != group || m.usageData.filter != m.usage {
			t.Fatalf("l: group %q (data for %+v), want %q", m.usage.group, m.usageData.filter, group)
		}
		for i, line := range strings.Split(m.View(), "\n") {
			if w := lipgloss.Width(line); w > m.width {
				t.Errorf("%s: line %d is %d cells wide, terminal is %d", group, i, w, m.width)
			}
		}
	}
	m = press(t, m, "d")
	if m.usage.days != 7 || !strings.Contains(m.View(), "last 7 days") {
		t.Errorf("d: range %d days, want 7", m.usage.days)
	}
}

// TestVimMotions: gg is two presses and a lone g moves nothing; G
// returns to the end of the transcript and resumes following.
func TestVimMotions(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	m = press(t, m, "G")
	if m.cursor != len(m.sessions)-1 {
		t.Fatalf("G: cursor %d, want the last row %d", m.cursor, len(m.sessions)-1)
	}
	m = press(t, m, "g")
	if m.cursor == 0 {
		t.Fatal("a single g jumped to the top")
	}
	m = press(t, m, "j") // disarms the pending g
	m = press(t, m, "g")
	if m.cursor == 0 {
		t.Fatal("g, j, g acted as gg")
	}
	m = press(t, m, "g")
	if m.cursor != 0 {
		t.Fatalf("gg: cursor %d, want 0", m.cursor)
	}

	m.height = 20 // the header fits, and the transcript still scrolls
	m = press(t, m, "enter")
	if !m.follow || m.scroll != 0 {
		t.Fatalf("opening the tail: follow=%v scroll=%d", m.follow, m.scroll)
	}
	m.height -= m.sessionBodyHeight() - 3 // a 3-line transcript window under the header
	if n, h := len(m.tailLines()), m.sessionBodyHeight(); n <= 2*h {
		t.Fatalf("precondition: the transcript (%d lines) must span several %d-line windows", n, h)
	}
	m = press(t, m, "ctrl+u")
	if m.scroll == 0 || m.follow {
		t.Fatalf("ctrl+u: scroll=%d follow=%v, want scrolled up and paused", m.scroll, m.follow)
	}
	half := m.scroll
	m = press(t, press(t, m, "g"), "g")
	if m.scroll < half || !strings.Contains(m.View(), m.tailLines()[0]) {
		t.Fatalf("gg (scroll=%d): the transcript's first line is not on screen:\n%s", m.scroll, m.View())
	}
	m.height++
	m = press(t, m, "j")
	if want := len(m.tailLines()) - m.sessionBodyHeight() - 1; m.scroll != want {
		t.Fatalf("one step down from the first visible line after resize: got offset %d, want %d", m.scroll, want)
	}
	m = press(t, m, "G")
	if m.scroll != 0 || !m.follow {
		t.Fatalf("G: scroll=%d follow=%v, want the end and following", m.scroll, m.follow)
	}
}

func typeKeys(t *testing.T, m Model, text string) Model {
	t.Helper()
	for _, r := range text {
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = drive(t, next.(Model), cmd)
	}
	return m
}

func TestSessionUsageStaysWithTheTitle(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	s := m.sessions[0]
	s.Title, s.Messages, s.ToolCalls = "Login", 32, 5
	s.Tokens, s.CostUSD, s.UnpricedTokens = query.TokenTotals{Input: 12200}, 0.45, 0
	for _, width := range []int{58, 88, 130} {
		rows := m.sessionRow(s, true, false, width)
		if len(rows) != 2 || !strings.Contains(rows[0], "32 messages") || !strings.Contains(rows[1], "12.2k tok") || !strings.Contains(rows[1], "$0.45") {
			t.Fatalf("width %d: usage not grouped: %q", width, rows)
		}
	}
}

func TestSessionsPageFiltersAndGroups(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	all := len(m.sessions)
	view := m.View()
	if day := localDay(m.sessions[0].ModifiedAt); !strings.Contains(view, day) {
		t.Fatalf("no heading for the newest day %s:\n%s", day, view)
	}
	for i, line := range strings.Split(view, "\n") {
		if w := lipgloss.Width(line); w > m.width {
			t.Errorf("line %d is %d cells wide, terminal is %d", i, w, m.width)
		}
	}

	// Typing a title filter: every key is text, q included.
	m = press(t, m, "/")
	m = typeKeys(t, m, "q-auth")
	if !m.input.active || m.input.value != "q-auth" {
		t.Fatalf("typing went elsewhere: active=%v value=%q", m.input.active, m.input.value)
	}
	for range len("q-auth") {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
		m = next.(Model)
	}
	m = typeKeys(t, m, "auth")
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = drive(t, next.(Model), cmd)
	if m.input.active || m.sessFilter.query != "auth" {
		t.Fatalf("enter did not apply the filter: %+v", m.sessFilter)
	}
	for _, s := range m.sessions {
		if !strings.Contains(strings.ToLower(s.Title), "auth") {
			t.Errorf("session %q passed the title filter", s.Title)
		}
	}
	if len(m.sessions) == 0 || len(m.sessions) == all {
		t.Fatalf("title filter kept %d of %d sessions", len(m.sessions), all)
	}
	if !strings.Contains(m.View(), "“auth”") {
		t.Error("the active filter has no pill")
	}

	m = press(t, m, "x")
	if len(m.sessions) != all || m.sessFilter.active() != 0 {
		t.Fatalf("x left %d of %d sessions, filter %+v", len(m.sessions), all, m.sessFilter)
	}
	m = press(t, m, "c")
	if !m.sessCompact || m.rowHeight() != 1 {
		t.Fatal("c did not switch to compact rows")
	}
}

func TestToolTrace(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	for i, s := range m.sessions {
		if s.ID == tailSession {
			m.cursor = i
		}
	}
	m = press(t, m, "t")
	if m.sessTab != "trace" || len(m.tools) < 2 {
		t.Fatal("t should open the selected session's tool trace")
	}
	m = press(t, m, "j")
	for _, width := range []int{120, 60} {
		m.width = width
		fitsScreen(t, m, "trace")
		if !strings.Contains(m.View(), "2 / 2  Edit") || !strings.Contains(m.View(), "internal/auth/login.go") {
			t.Fatalf("expected second call in trace:\n%s", m.View())
		}
	}
	m = press(t, m, "enter")
	if !strings.Contains(m.View(), "Applied edit to internal/auth/login.go") {
		t.Fatalf("enter did not inspect the selected result:\n%s", m.View())
	}
	m = press(t, press(t, m, "g"), "g")
	if strings.Contains(m.View(), "Applied edit") {
		t.Fatal("stale edit result shown for the read")
	}
	if !strings.Contains(m.View(), "1 / 2  Read") {
		t.Fatal("gg did not return to the first read")
	}

	next, tick := m.Update(tea.KeyMsg{Type: tea.KeySpace})
	if tick == nil {
		t.Fatal("space did not start replay")
	}
	stale := next.(Model).replay
	next, tick = next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'+'}})
	if tick == nil || next.(Model).replaySpeed != 2 {
		t.Fatal("speed change stopped playback")
	}
	next, _ = next.Update(stale)
	if next.(Model).tabScroll != 0 {
		t.Fatal("stale timer advanced replay")
	}
	next, tick = next.Update(tick())
	if tick != nil || !strings.Contains(next.View(), "2 / 2  Edit") {
		t.Fatal("replay did not stop on the last tool call")
	}
}

func TestTokenMixOnlyShowsRecordedCategories(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	mix := m.tokenMix(query.TokenTotals{Input: 2, Output: 1}, 61)
	if strings.Contains(mix, "cache") || !strings.Contains(mix, "input 2  output 1") || len([]rune(mix)) != 61 {
		t.Fatalf("unexpected token bar: %q", mix)
	}
}

func TestSessionPageTabs(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	for i, s := range m.sessions {
		if s.ID == tailSession {
			m.cursor = i
		}
	}
	m = press(t, m, "enter")
	if m.detail == nil || m.detail.ID != tailSession {
		t.Fatal("enter did not load the session")
	}
	view := m.View()
	for _, want := range []string{"COST", "INPUT", "MESSAGES", "TOOL CALLS", "▸ transcript", "commands", "files", "context"} {
		if !strings.Contains(view, want) {
			t.Errorf("session page lacks %q", want)
		}
	}
	seen := map[string]bool{}
	for range m.visibleTabs() {
		seen[m.sessTab] = true
		for i, line := range strings.Split(m.View(), "\n") {
			if w := lipgloss.Width(line); w > m.width {
				t.Errorf("%s tab: line %d is %d cells wide, terminal is %d", m.sessTab, i, w, m.width)
			}
		}
		m = press(t, m, "l")
	}
	if len(seen) != len(m.visibleTabs()) || m.sessTab != "transcript" {
		t.Errorf("l visited %v and ended on %q, want every tab and back to transcript", seen, m.sessTab)
	}
	m = press(t, m, "h")
	if m.sessTab != m.visibleTabs()[len(m.visibleTabs())-1] {
		t.Errorf("h from the first tab went to %q, want the last", m.sessTab)
	}
	m = press(t, m, "esc")
	if m.view != viewSessions {
		t.Error("esc did not go back to the list")
	}
}

// fitsScreen fails the test for any line wider than the terminal.
func fitsScreen(t *testing.T, m Model, what string) {
	t.Helper()
	for i, line := range strings.Split(m.View(), "\n") {
		if w := lipgloss.Width(line); w > m.width {
			t.Errorf("%s: line %d is %d cells wide, terminal is %d", what, i, w, m.width)
		}
	}
}

func TestInsightsTabs(t *testing.T) {
	fx := newFixture(t)
	file, err := os.OpenFile(fx.source, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"parentUuid":"u-105","cwd":"/home/u/demo/api","sessionId":"` + tailSession + `","type":"system","subtype":"turn_duration","durationMs":21758,"messageCount":3,"uuid":"turn-1","timestamp":"2026-07-01T15:00:00.000Z"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	fx.run()
	m := press(t, start(t, fx.svc).m, "4")
	want := map[string]string{
		"errors": "TOOLS THAT FAIL MOST", "prs": "PULL REQUEST", "timing": "TIMED TURNS",
		"compaction": "COMPACTIONS BY AGENT", "hooks": "RUNS BY HOOK EVENT", "changes": "MOST-CHANGED FILES",
		"effort": "BY LEVEL",
	}
	for range insightTabs {
		tab := m.insights.tab
		if m.insightsData.filter != m.insights {
			t.Fatalf("%s: data for %+v", tab, m.insightsData.filter)
		}
		if view := m.viewInsights(m.bodyWidth()); !strings.Contains(view, want[tab]) {
			t.Errorf("%s tab lacks %q:\n%s", tab, want[tab], view)
		}
		fitsScreen(t, m, tab)
		if tab == "timing" {
			if len(m.insightsData.events) == 0 {
				t.Fatal("missing turn duration")
			}
			inspect := press(t, m, "e")
			if !strings.Contains(inspect.View(), "Occurrences") {
				t.Fatalf("%s: no occurrence list", tab)
			}
			opened := press(t, inspect, "enter")
			if opened.view != viewTail || opened.anchor == nil || *opened.anchor != m.insightsData.events[0].MessageSeq {
				t.Fatalf("%s: wrong source", tab)
			}
		}
		m = press(t, m, "l")
	}
	if m.insights.tab != "errors" {
		t.Errorf("l from the last tab went to %q, want errors", m.insights.tab)
	}
}

func TestCommandsPageFiltersAndOpens(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "5")
	if len(m.commands) == 0 {
		t.Fatal("no commands loaded")
	}
	if m.commands[0].Runs == 0 {
		t.Fatal("expected frequency groups by default")
	}
	m = press(t, m, "b")
	if m.commands[0].Runs != 0 {
		t.Fatal("expected chronological runs")
	}
	m = press(t, m, "b")
	fitsScreen(t, m, "commands")
	needle := strings.Fields(m.commands[0].Command)[0]
	m = typeKeys(t, press(t, m, "/"), needle)
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = drive(t, next.(Model), cmd)
	for _, c := range m.commands {
		if !strings.Contains(c.Command, needle) {
			t.Errorf("command %q passed the filter %q", c.Command, needle)
		}
	}
	want := m.commands[0]
	m = press(t, m, "enter")
	if m.view != viewTail || m.tail != (sessionRef{want.Agent, want.SessionID}) {
		t.Fatalf("enter opened %+v, want the command's session", m.tail)
	}
}

func TestArtifactsPageKindsAndDetail(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "6")
	if len(m.artifacts) == 0 || len(m.artKinds) == 0 {
		t.Fatal("no artifacts loaded")
	}
	all := len(m.artifacts)
	fitsScreen(t, m, "artifacts")
	m = press(t, m, "k")
	if m.artFilter.kind == "" || len(m.artifacts) >= all {
		t.Fatalf("k: kind %q kept %d of %d", m.artFilter.kind, len(m.artifacts), all)
	}
	for _, a := range m.artifacts {
		if a.Kind != m.artFilter.kind {
			t.Errorf("artifact of kind %q passed the %q filter", a.Kind, m.artFilter.kind)
		}
	}
	m = press(t, m, "enter")
	if m.view != viewArtifact || m.artifact == nil || m.artifact.Name != m.artifacts[0].Name {
		t.Fatal("enter did not open the artifact")
	}
	fitsScreen(t, m, "artifact")
	if m = press(t, m, "esc"); m.view != viewArtifacts {
		t.Error("esc did not go back to the list")
	}
}

// TestScanIgnoreRoundTrip: a real finding shows up, i ignores it through
// the service, and t shows it again among all findings.
func TestScanIgnoreRoundTrip(t *testing.T) {
	fx := newFixture(t)
	f, err := os.OpenFile(fx.source, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	token := "xoxb-1111222233" + "33-4444555566" + "66-QmVhcnNCZWV0c0dhbGFjdGljYQ"
	if _, err := f.WriteString(`{"parentUuid":"u-105","isSidechain":false,"cwd":"/home/u/demo/api","sessionId":"` + tailSession + `","gitBranch":"main","type":"user","message":{"role":"user","content":"token ` + token + `"},"uuid":"u-secret","timestamp":"2026-07-01T15:00:00.000Z"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	fx.run()
	scanner, err := secrets.New(fx.store)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := scanner.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	m := press(t, start(t, fx.svc).m, "7")
	if len(m.shownFindings()) == 0 {
		t.Fatal("no active finding shown")
	}
	fitsScreen(t, m, "scan")
	if !strings.Contains(m.View(), "Redacted") || strings.Contains(m.View(), token) {
		t.Fatal("scan must inspect only redacted content")
	}
	opened := press(t, m, "enter")
	if opened.anchor == nil || *opened.anchor != m.shownFindings()[0].Line {
		t.Fatal("scan should jump to the message")
	}
	m = press(t, m, "i")
	if n := len(m.shownFindings()); n != 0 {
		t.Fatalf("after i, %d active findings remain", n)
	}
	m = press(t, m, "t")
	if len(m.shownFindings()) == 0 || !m.shownFindings()[0].Ignored || !strings.Contains(m.View(), "ignored") {
		t.Fatal("t did not show the ignored finding")
	}
	m = press(t, m, "i")
	if m = press(t, m, "t"); len(m.shownFindings()) == 0 {
		t.Fatal("restoring the finding did not make it active again")
	}
}

func TestComparePicksTwoSessions(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	a, b := m.sessions[0], m.sessions[1]
	m = press(t, press(t, press(t, m, "v"), "j"), "v")
	if m.view != viewCompare || m.compare.a == nil || m.compare.b == nil {
		t.Fatal("v, j, v did not open the comparison")
	}
	if m.compare.a.ID != a.ID || m.compare.b.ID != b.ID {
		t.Fatalf("compared %s and %s, want %s and %s", m.compare.a.ID, m.compare.b.ID, a.ID, b.ID)
	}
	view := m.View()
	for _, want := range []string{"Compare sessions", "Messages", "Cache write", "B − A"} {
		if !strings.Contains(view, want) {
			t.Errorf("comparison lacks %q", want)
		}
	}
	fitsScreen(t, m, "compare")
	if opened := press(t, m, "a"); opened.view != viewTail || opened.tail.id != a.ID || opened.sessTab != "trace" {
		t.Fatal("compare should open trace A")
	}
	if m = press(t, m, "w"); m.compare.a.ID != b.ID {
		t.Error("w did not swap the sessions")
	}
}

func TestReportScrollAfterResize(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	m = press(t, press(t, press(t, m, "v"), "j"), "v")
	m = press(t, m, "G")
	for _, height := range []int{10, 14} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: m.width, Height: height})
		m = next.(Model)
		if !strings.Contains(m.View(), "Cache write") {
			t.Fatalf("expected the last comparison row at height %d", height)
		}
	}
	m = press(t, m, "k")
	if strings.Contains(m.View(), "Cache write") || !strings.Contains(m.View(), "Cache read") {
		t.Fatalf("one key should scroll up one visible row after resize:\n%s", m.View())
	}
}

// TestBroadRefreshesAreThrottled: the first change refreshes lists and
// pages at once; a change right after a refresh waits for the interval
// instead of reloading again, and is not dropped.
func TestBroadRefreshesAreThrottled(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	change := feedMsg(query.Feed{Changes: []query.FeedChange{{Kind: "aggregates"}}})
	next, cmd := m.Update(change)
	m = next.(Model)
	if cmd == nil || !firesWithin(cmd, 200*time.Millisecond) {
		t.Fatal("the first change did not refresh at once")
	}
	m, _ = m.broadRefresh()
	next, cmd = m.Update(change)
	m = next.(Model)
	if cmd == nil || !m.broadArmed {
		t.Fatal("a change right after a refresh was dropped")
	}
	if firesWithin(cmd, 300*time.Millisecond) {
		t.Error("a change right after a refresh reloaded again at once")
	}
	if _, cmd = m.Update(change); cmd != nil {
		t.Error("a third change armed a second refresh")
	}
}

// firesWithin reports whether cmd (or any command in its batch) yields a
// broad refresh within d.
func firesWithin(cmd tea.Cmd, d time.Duration) bool {
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	select {
	case msg := <-got:
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				if c != nil && firesWithin(c, d) {
					return true
				}
			}
			return false
		}
		_, ok := msg.(broadTickMsg)
		return ok
	case <-time.After(d):
		return false
	}
}

// TestNewPricesReloadTheOpenSession: a pricing change alters every cost,
// so the open session reloads at once, not only lists and totals.
func TestNewPricesReloadTheOpenSession(t *testing.T) {
	m := press(t, start(t, newFixture(t).svc).m, "2")
	m = press(t, m, "enter")
	if m.view != viewTail {
		t.Fatal("enter did not open a session")
	}
	_, cmd := m.Update(feedMsg(query.Feed{Changes: []query.FeedChange{{Kind: db.ChangePricing}}}))
	for _, msg := range collect(cmd) {
		if _, ok := msg.(detailMsg); ok {
			return
		}
	}
	t.Fatal("a pricing change did not reload the open session")
}

func TestNarrowTerminalDoesNotPanic(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	for _, w := range []int{1, 10, 20, 21, 22, 23, 24, 25, 26} {
		for _, page := range []string{"1", "2", "3", "4", "5", "6", "7", "8"} {
			cur := press(t, m, page)
			cur.width, cur.height = w, 10
			_ = cur.View()
		}
		// Session detail and artifact detail at narrow width too.
		sess := press(t, press(t, m, "2"), "enter")
		sess.width, sess.height = w, 10
		_ = sess.View()
		art := press(t, press(t, m, "6"), "enter")
		art.width, art.height = w, 10
		_ = art.View()
	}
}

// collect runs cmd and every command in its batches, skipping the broad
// refresh timer.
func collect(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	select {
	case msg := <-got:
		batch, ok := msg.(tea.BatchMsg)
		if !ok {
			return []tea.Msg{msg}
		}
		var out []tea.Msg
		for _, c := range batch {
			out = append(out, collect(c)...)
		}
		return out
	case <-time.After(time.Second):
		return nil
	}
}
