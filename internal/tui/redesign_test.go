package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveViews(t *testing.T) {
	m := start(t, newFixture(t).svc).m
	for _, tc := range []struct{ key, heading string }{{"P", "Projects"}, {"L", "Live monitor"}, {"F", "Search archive"}} {
		cur := press(t, m, tc.key)
		if !strings.Contains(cur.View(), tc.heading) {
			t.Fatalf("%s did not open %s", tc.key, tc.heading)
		}
		if tc.key == "L" && !strings.Contains(cur.View(), "LATEST MESSAGE") {
			t.Fatal("monitor needs message activity even without tools")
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
		if tc.key == "P" {
			cur = press(t, cur, "enter")
		}
		if cur.view != viewTail || cur.detail == nil {
			t.Errorf("%s did not open session", tc.heading)
		}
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
