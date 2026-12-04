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
)

const tailSession = "11111111-aaaa-bbbb-cccc-111111111111"

type fixture struct {
	svc    *query.Service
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
	if !strings.Contains(view, "Sessions") || !strings.Contains(view, "claude-code") {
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
		"Overview", "SESSIONS", "COST / MONTH", "TOKENS", "SCAN FINDINGS",
		"ACTIVITY — SESSIONS PER UTC DAY, LAST 52 WEEKS", "LATEST SESSIONS", "AGENTS",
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
	if !m.sessFilter.compact || m.rowHeight() != 1 {
		t.Fatal("c did not switch to compact rows")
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
