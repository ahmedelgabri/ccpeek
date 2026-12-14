package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/claude"
	"github.com/ahmedelgabri/ccpeek/internal/adapters/codex"
	"github.com/ahmedelgabri/ccpeek/internal/adapters/opencode"
	"github.com/ahmedelgabri/ccpeek/internal/adapters/pi"
	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

const (
	claudeSession1 = "11111111-aaaa-bbbb-cccc-111111111111"
	claudeSession3 = "33333333-aaaa-bbbb-cccc-333333333333"
	piMain         = "9f8e7d6c-1111-2222-3333-444455556666"
	piFork         = "1a2b3c4d-7777-8888-9999-000011112222"
)

// fixtureService ingests the named agents' fixture corpora into a fresh
// store and returns a service over it. The three builders it replaces
// differed only in WHICH agents they ingested, and each carried its own
// copy of the store/pricing/abs-path/options dance — including one
// written out inline inside a test.
//
// The fixture directory is the agent's own slug, so adding a corpus is
// one map entry.
func fixtureService(t *testing.T, slugs ...canon.AgentSlug) *Service {
	t.Helper()
	known := map[canon.AgentSlug]agent.Adapter{
		claude.Slug:   claude.New(),
		pi.Slug:       pi.New(),
		codex.Slug:    codex.New(),
		opencode.Slug: opencode.New(),
	}
	adapters := make([]agent.Adapter, 0, len(slugs))
	roots := make(map[canon.AgentSlug][]string, len(slugs))
	for _, slug := range slugs {
		a, ok := known[slug]
		if !ok {
			t.Fatalf("no fixture adapter registered for %q", slug)
		}
		dir, err := filepath.Abs(filepath.Join("../../testdata/agents", string(slug)))
		if err != nil {
			t.Fatal(err)
		}
		adapters = append(adapters, a)
		roots[slug] = []string{dir}
	}
	return ingestRoots(t, roots, adapters...)
}

// ingestRoots ingests the given agent roots, and nothing from the
// developer's machine, into a fresh store.
func ingestRoots(t *testing.T, roots map[canon.AgentSlug][]string, adapters ...agent.Adapter) *Service {
	t.Helper()
	store, table := newStore(t)
	if _, err := ingest.New(store, table, adapters...).Run(context.Background(), ingest.Options{
		ConfigRoots: roots,
		Getenv:      func(string) string { return "" },
		Home:        "/nonexistent",
	}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	return New(store, table)
}

// newService is the default corpus: Claude Code plus Pi.
func newService(t *testing.T) *Service {
	t.Helper()
	return fixtureService(t, claude.Slug, pi.Slug)
}

func TestSessionsList(t *testing.T) {
	s := newService(t)
	sessions, err := s.Sessions(context.Background(), SessionsFilter{})
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if len(sessions) != 5 {
		t.Fatalf("sessions = %d, want 5", len(sessions))
	}
	// Newest-first by modified_at: claude session 3 (2026-07-03) first.
	if sessions[0].ID != claudeSession3 {
		t.Errorf("first session = %s, want %s", sessions[0].ID, claudeSession3)
	}

	// Real token totals on the earliest claude session.
	var s1 *SessionSummary
	for i := range sessions {
		if sessions[i].ID == claudeSession1 {
			s1 = &sessions[i]
		}
	}
	if s1 == nil {
		t.Fatal("session 1 missing")
	}
	if s1.Tokens.Input != 26 || s1.Tokens.Output != 317 ||
		s1.Tokens.CacheWrite != 2550 || s1.Tokens.CacheRead != 4950 {
		t.Errorf("session1 tokens = %+v", s1.Tokens)
	}
	if s1.CostUSD <= 0 {
		t.Errorf("session1 cost = %v, want > 0", s1.CostUSD)
	}
	if s1.Messages != 7 || s1.ToolCalls != 2 {
		t.Errorf("session1 counts = %d msgs / %d tools", s1.Messages, s1.ToolCalls)
	}
}

func TestProjectActivity(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	projects, err := s.Projects(ctx)
	if err != nil || len(projects) != 1 {
		t.Fatalf("projects=%v %v", projects, err)
	}
	p := projects[0]
	if p.Agents["claude-code"] != 3 || p.Agents["pi"] != 2 || p.Daily[6] != 1 || p.Daily[5] != 2 || p.Daily[4] != 2 {
		t.Fatalf("membership: %+v", p)
	}
	files, err := s.RecentFiles(ctx, p.Path+"/")
	if err != nil || len(files) == 0 {
		t.Fatalf("edits: %+v, %v", files, err)
	}
	for _, path := range []string{p.Path, "/not-the-project"} {
		artifacts, err := s.Artifacts(ctx, ArtifactsFilter{Project: path})
		if err != nil {
			t.Fatal(err)
		}
		kinds, err := s.ArtifactKinds(ctx, "", path)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, k := range kinds {
			count += k.Count
		}
		if len(artifacts) != count || (path == p.Path) != (count > 0) {
			t.Fatalf("%s: %d artifacts vs %+v", path, len(artifacts), kinds)
		}
	}
}

func TestOverviewArchiveYears(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	seedUsage(t, store, []usageSeed{
		{"first", "model-a", "2016-02-29T12:00:00Z"},
		{"later", "model-b", "2020-12-31T23:59:00Z"},
	})
	if err := store.RegenerateWorkspaces(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	stats, err := New(store, table).Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Projects != 1 || len(stats.Activity) != 2 || stats.Activity[0].UpdatedSessions != 1 || stats.Activity[0].Day != "2016-02-29" || stats.Activity[1].Day != "2020-12-31" {
		t.Fatalf("missing archive history: %+v", stats.Activity)
	}
}

func TestHourlyActivity(t *testing.T) {
	ctx := context.Background()
	s := fixtureService(t, claude.Slug)
	week, err := s.Hourly(ctx, "2026-07-01")
	if err != nil {
		t.Fatal(err)
	}
	// The resumed session copies two entries from July 1 but ends on July 2.
	// Both timelines have messages in the hour; usage still counts only once.
	if week.Since != "2026-06-25" || week.Sessions != 2 || week.Projects != 1 || week.Hours[6][10] != 9 || len(week.Recent) != 2 || !strings.HasPrefix(week.Recent[0].ModifiedAt, "2026-07-02") || week.Tokens != 7843 || week.CostUSD <= 0 {
		t.Fatalf("wrong week: %+v", week)
	}
	for during, want := range map[string]int{"2026-07-01T10": 2, "2026-07-01T11": 0, "2026-07-01": 2, "2026-07-01..2026-07-03": 3} {
		rows, err := s.Sessions(ctx, SessionsFilter{During: during})
		if err != nil || len(rows) != want {
			t.Errorf("%s: %d rows, %v", during, len(rows), err)
		}
	}
	if _, err := s.Sessions(ctx, SessionsFilter{During: "2026-07-01T26"}); !errors.Is(err, ErrBadRequest) {
		t.Fatal(err)
	}
}

func TestRecentToolActivity(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	id, err := w.UpsertSession(canon.Session{Agent: "claude-code", ExternalID: "activity", CreatedAt: start, ModifiedAt: start.Add(40 * time.Second)}, "hash")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 21 {
		kind := canon.ToolFileRead
		if i == 0 {
			kind = canon.ToolShell
		} else if i == 20 {
			kind = canon.ToolFileEdit
		}
		if err := w.InsertToolCall(id, canon.ToolCall{Seq: i, Name: string(kind), Kind: kind, StartedAt: start.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)
	check := func(activity bool, want string) {
		t.Helper()
		rows, err := svc.Sessions(ctx, SessionsFilter{Activity: activity})
		if err != nil || len(rows) != 1 {
			t.Fatalf("sessions: %d rows, err %v", len(rows), err)
		}
		if activity {
			positions := rows[0].RecentToolPositions
			if len(positions) != 20 || positions[19] != 0.5 {
				t.Fatalf("expected last call halfway through session: %v", positions)
			}
		}
		if got := strings.Join(rows[0].RecentTools, ","); got != want || rows[0].ToolCalls != 21 {
			t.Fatalf("got %d calls with activity %q, want 21 and %q", rows[0].ToolCalls, got, want)
		}
	}
	want := strings.Repeat("file_read,", 19) + "file_edit"
	check(false, "")
	check(true, want)
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	check(true, want)
}

func TestSessionsFilters(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	piOnly, err := s.Sessions(ctx, SessionsFilter{Agent: "pi"})
	if err != nil || len(piOnly) != 2 {
		t.Fatalf("pi sessions = %d (err %v), want 2", len(piOnly), err)
	}

	proj, err := s.Sessions(ctx, SessionsFilter{Project: "/home/u/demo/api"})
	if err != nil || len(proj) != 5 {
		t.Fatalf("project sessions = %d (err %v), want 5", len(proj), err)
	}

	since, err := s.Sessions(ctx, SessionsFilter{Since: "2026-07-03"})
	if err != nil || len(since) != 1 {
		t.Fatalf("since sessions = %d (err %v), want 1", len(since), err)
	}

	titled, err := s.Sessions(ctx, SessionsFilter{Query: "rate limiting"})
	if err != nil || len(titled) == 0 {
		t.Fatalf("title filter = %d (err %v), want >0", len(titled), err)
	}

	// LIKE metacharacters are literal, matching how the commands and
	// history filters in this package already behave. Unescaped, "%" is a
	// wildcard that matches every session — the filter would appear to do
	// nothing rather than to find nothing.
	for _, q := range []string{"%", "_ate limiting", "rate%limiting"} {
		got, err := s.Sessions(ctx, SessionsFilter{Query: q})
		if err != nil {
			t.Fatalf("Sessions(%q): %v", q, err)
		}
		if len(got) != 0 {
			t.Errorf("title filter %q matched %d sessions, want 0 — wildcards must be literal", q, len(got))
		}
	}
}

func TestSessionDetail(t *testing.T) {
	s := newService(t)
	detail, err := s.Session(context.Background(), "claude-code", claudeSession1)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	// Linked artifacts: todo (filename uuid), task group (id match), facet.
	kinds := map[string]bool{}
	for _, a := range detail.Artifacts {
		kinds[a.Kind] = true
	}
	for _, want := range []string{"todo_list", "task_group", "usage_facet"} {
		if !kinds[want] {
			t.Errorf("missing linked artifact %s (have %v)", want, detail.Artifacts)
		}
	}
	if len(detail.Models) != 2 {
		t.Errorf("models = %v, want 2 (sonnet + haiku)", detail.Models)
	}

	// The unpriced sidechain model shows up as unpriced tokens on session 3.
	d3, err := s.Session(context.Background(), "claude-code", claudeSession3)
	if err != nil {
		t.Fatal(err)
	}
	if d3.UnpricedTokens == 0 {
		t.Error("session3 unpriced tokens = 0, want > 0 (experimental model)")
	}

	// Pi fork relation is visible from both ends.
	pf, err := s.Session(context.Background(), "pi", piFork)
	if err != nil {
		t.Fatal(err)
	}
	if len(pf.Relations) != 1 || pf.Relations[0].Kind != "fork_of" ||
		pf.Relations[0].Direction != "out" || pf.Relations[0].SessionID != piMain {
		t.Errorf("fork relations = %+v", pf.Relations)
	}
	pm, err := s.Session(context.Background(), "pi", piMain)
	if err != nil {
		t.Fatal(err)
	}
	if len(pm.Relations) != 1 || pm.Relations[0].Direction != "in" {
		t.Errorf("main relations = %+v", pm.Relations)
	}

	if _, err := s.Session(context.Background(), "claude-code", "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing session err = %v, want ErrNotFound", err)
	}
}

func TestTranscript(t *testing.T) {
	s := newService(t)
	msgs, err := s.Transcript(context.Background(), "claude-code", claudeSession1, TranscriptOptions{})
	if err != nil {
		t.Fatalf("Transcript: %v", err)
	}
	if len(msgs) != 7 {
		t.Fatalf("transcript entries = %d, want 7", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[0].Text == "" {
		t.Errorf("first entry = %+v", msgs[0])
	}
	if msgs[0].Content != "" {
		t.Error("content included without Full option")
	}

	// Range + full payload.
	tail, err := s.Transcript(context.Background(), "claude-code", claudeSession1,
		TranscriptOptions{FromSeq: 5, Limit: 10, Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(tail) != 2 {
		t.Fatalf("tail = %d entries, want 2", len(tail))
	}
	if tail[0].Seq != 5 || tail[0].Content == "" {
		t.Errorf("tail[0] = %+v", tail[0])
	}
}

func TestUsageAggregates(t *testing.T) {
	s := newService(t)
	ctx := context.Background()

	byModel, err := s.Usage(ctx, UsageFilter{GroupBy: "model"})
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	groups := map[string]UsageRow{}
	for _, r := range byModel {
		groups[r.Group] = r
	}
	if _, ok := groups["claude-sonnet-5"]; !ok {
		t.Errorf("no sonnet group: %v", groups)
	}
	if g := groups["experimental-audit-model"]; !g.HasUnpriced {
		t.Errorf("experimental model not flagged unpriced: %+v", g)
	}

	byAgent, err := s.Usage(ctx, UsageFilter{GroupBy: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byAgent) != 2 {
		t.Fatalf("agent groups = %d, want 2", len(byAgent))
	}

	// until is INCLUSIVE on every transport, so a single-day range names
	// the same date twice.
	byDay, err := s.Usage(ctx, UsageFilter{GroupBy: "day", Since: "2026-07-01", Until: "2026-07-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byDay) != 1 || byDay[0].Group != "2026-07-01" {
		t.Errorf("day groups = %+v, want exactly 2026-07-01", byDay)
	}
	twoDays, err := s.Usage(ctx, UsageFilter{GroupBy: "day", Since: "2026-07-01", Until: "2026-07-02"})
	if err != nil {
		t.Fatal(err)
	}
	if len(twoDays) != 2 {
		t.Errorf("two-day range = %d groups, want 2 (the bound is inclusive)", len(twoDays))
	}

	if _, err := s.Usage(ctx, UsageFilter{GroupBy: "bogus"}); err == nil {
		t.Error("bogus group accepted")
	}
}

func TestSearch(t *testing.T) {
	s := newService(t)
	hits, err := s.Search(context.Background(), "rate limiting", SearchFilter{})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("no hits")
	}
	var messageHit, artifactHit bool
	for _, h := range hits {
		if h.DocType == "message" && h.SessionID != "" {
			messageHit = true
		}
		if h.DocType == "plan" && h.Artifact != "" {
			artifactHit = true
		}
		if h.Snippet == "" {
			t.Errorf("hit without snippet: %+v", h)
		}
	}
	if !messageHit {
		t.Error("no message hit resolving to a session")
	}
	if !artifactHit {
		t.Error("no plan artifact hit")
	}

	// Operators in user input must not break MATCH.
	if _, err := s.Search(context.Background(), `AND OR "unbalanced`, SearchFilter{}); err != nil {
		t.Errorf("operator input errored: %v", err)
	}
}

func TestFindCombinesSources(t *testing.T) {
	s := newService(t)
	out, err := s.Find(context.Background(), "login", SearchFilter{Project: "demo/api"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Counts["file"] == 0 || out.Counts["message"] == 0 {
		t.Fatalf("missing sources: %+v", out.Counts)
	}
	found := false
	for _, h := range out.Hits {
		if h.DocType == "file" && h.ToolSeq != nil && h.SessionID != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("no traceable file match")
	}
}

func TestArchiveSearchScopes(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	for scope, q := range map[string]string{"file": "login.go", "message": "rate limiting", "artifact": "rate limiting"} {
		hits, err := s.Search(ctx, q, SearchFilter{Scope: scope})
		if err != nil || len(hits) == 0 {
			t.Fatalf("%s search: %v %v", scope, hits, err)
		}
		for _, h := range hits {
			if (scope == "artifact") != (h.Artifact != "") || !strings.Contains(h.Snippet, SnippetOpen) {
				t.Fatalf("unexpected %s result: %+v", scope, h)
			}
		}
		hits, err = s.Search(ctx, q, SearchFilter{Scope: scope, Project: "/not-a-fixture/"})
		if err != nil || len(hits) != 0 {
			t.Fatalf("project filter: %v %v", hits, err)
		}
	}
	cmds, err := s.Commands(ctx, CommandsFilter{Limit: 1})
	if err != nil || len(cmds) == 0 {
		t.Fatalf("missing fixture command: %v", err)
	}
	hits, err := s.Search(ctx, cmds[0].Command, SearchFilter{Scope: "command", Agent: cmds[0].Agent})
	if err != nil || len(hits) == 0 || hits[0].SessionID != cmds[0].SessionID {
		t.Fatalf("command search: %v %v", hits, err)
	}
}

// TestReasoningSemanticsAcrossProviders pins the provider-specific
// reasoning contract end to end: OpenCode reports reasoning ADDITIVELY
// (folded into billable output by its adapter), Codex reports it as a
// SUBSET of output (never re-added). If either side regresses — dropped
// OpenCode reasoning or double-counted Codex reasoning — the exact
// token totals here break.
func TestReportedZeroAndPartialPricingAgreeAcrossSurfaces(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	table, err := pricing.Parse([]byte(`{
		"source":"test","fetched_at":"2026-08-21T00:00:00Z",
		"models":{"provider/model-a":{"input":2,"output":3}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 8, 21, 10, 0, 0, 0, time.UTC)
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id, err := w.UpsertSession(canon.Session{
		Agent: "opencode", ExternalID: "zero", CWD: "/tmp/project",
		CreatedAt: at, ModifiedAt: at,
	}, "hash")
	if err != nil {
		t.Fatal(err)
	}
	zero := 0.0
	if err := w.InsertMessage(id, "opencode", canon.Message{
		Seq: 0, Role: canon.RoleAssistant, CreatedAt: at,
		Provider: "provider", Model: "model-a",
		Usage: &canon.Usage{
			InputTokens: 10, CacheReadTokens: 5, ReportedCostUSD: &zero,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := store.RegenerateWorkspaces(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	sessions, err := svc.Sessions(ctx, SessionsFilter{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v err=%v", sessions, err)
	}
	// Input is priced (10×2); absent cache-read pricing leaves five tokens
	// unpriced. The raw reported zero falls through rather than suppressing both.
	if sessions[0].CostUSD != 20 || sessions[0].UnpricedTokens != 5 ||
		sessions[0].UnpricedTokenTypes == nil || sessions[0].UnpricedTokenTypes.CacheRead != 5 {
		t.Errorf("session cost provenance = %+v", sessions[0])
	}
	blocks, err := svc.Blocks(ctx, "", 10)
	if err != nil || len(blocks) != 1 {
		t.Fatalf("blocks = %+v err=%v", blocks, err)
	}
	if blocks[0].CostUSD != 20 || blocks[0].UnpricedTokens != 5 {
		t.Errorf("block = %+v", blocks[0])
	}
	usage, err := svc.Usage(ctx, UsageFilter{GroupBy: "day"})
	if err != nil || len(usage) != 1 {
		t.Fatalf("usage = %+v err=%v", usage, err)
	}
	if usage[0].CostUSD != 20 || usage[0].CostReportedUSD != 0 ||
		usage[0].CostEstimatedUSD != 20 || !usage[0].HasUnpriced ||
		usage[0].UnpricedTokenTypes == nil || usage[0].UnpricedTokenTypes.CacheRead != 5 {
		t.Errorf("usage row = %+v", usage[0])
	}
}

func TestPricingDiagnostics(t *testing.T) {
	svc := newService(t)
	info, err := svc.Pricing(context.Background(), "anthropic/claude-sonnet-5")
	if err != nil {
		t.Fatal(err)
	}
	if info.Fingerprint == "" || info.Source == "" || info.Algorithm == "" ||
		!info.Resolved || info.ResolvedModel == "" || info.Rates == nil {
		t.Errorf("pricing diagnostics = %+v", info)
	}
}

func TestReasoningSemanticsAcrossProviders(t *testing.T) {
	svc := fixtureService(t, codex.Slug, opencode.Slug)
	sessions, err := svc.Sessions(context.Background(), SessionsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var oc, cx *SessionSummary
	for i := range sessions {
		switch sessions[i].Agent {
		case "opencode":
			oc = &sessions[i]
		case "codex":
			cx = &sessions[i]
		}
	}
	if oc == nil || cx == nil {
		t.Fatalf("missing sessions: opencode=%v codex=%v", oc != nil, cx != nil)
	}

	// OpenCode fixture: msg_002 output 510 + reasoning 90, msg_003
	// output 120 + reasoning 30 → billable output 750 (720 would mean
	// reasoning was dropped).
	if oc.Tokens.Output != 750 {
		t.Errorf("opencode output = %d, want 750 (reasoning folded in)", oc.Tokens.Output)
	}
	// msg_003 carries no reported cost, so its 450 tokens price through
	// the fallback — the total must exceed msg_002's reported 0.0142.
	if oc.CostUSD <= 0.0142 {
		t.Errorf("opencode cost = %v, want > 0.0142 (fallback priced the reasoning message)", oc.CostUSD)
	}

	// Codex fixture: cumulative output 1220 with reasoning 800 as a
	// SUBSET — 2020 would mean reasoning was double-counted.
	if cx.Tokens.Output != 1220 {
		t.Errorf("codex output = %d, want 1220 (reasoning is a subset, not added)", cx.Tokens.Output)
	}
}

// TestBlocksDistinctSessionsAcrossModels: three sessions share one
// 5-hour window with disjoint model sets (two on model-a, one on
// model-b). The window must report 3 sessions — the old per-model
// maximum reported 2, presenting a floor as an exact count.
func TestBlocksDistinctSessionsAcrossModels(t *testing.T) {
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

	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// All inside the same UTC-aligned window (10:00–15:00).
	at := func(s string) time.Time {
		ts, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	seed := []struct {
		session, model, ts string
	}{
		{"blk-1", "model-a", "2026-07-01T10:05:00Z"},
		{"blk-2", "model-b", "2026-07-01T10:30:00Z"},
		{"blk-3", "model-a", "2026-07-01T11:00:00Z"},
	}
	for _, s := range seed {
		id, err := w.UpsertSession(canon.Session{
			Agent: "claude-code", ExternalID: s.session,
		}, "h-"+s.session)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.InsertMessage(id, "claude-code", canon.Message{
			Seq: 0, Role: canon.RoleAssistant, Kind: canon.KindMessage,
			CreatedAt: at(s.ts), Model: s.model,
			Usage: &canon.Usage{InputTokens: 100, OutputTokens: 10},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}

	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	blocks, err := New(store, table).Blocks(ctx, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 {
		t.Fatalf("blocks = %d, want 1 window", len(blocks))
	}
	if blocks[0].Sessions != 3 {
		t.Errorf("window sessions = %d, want 3 true distinct", blocks[0].Sessions)
	}
	if blocks[0].Messages != 3 {
		t.Errorf("window messages = %d, want 3", blocks[0].Messages)
	}
}

// TestNoSilentCaps seeds one row past every previously clamped surface
// and proves completeness: Artifacts honors an explicit 501 limit and
// pages to the full set, Usage returns all groups by default (101 days
// would have been cut to 100), and SessionTools pages to the full set
// with a default of everything.
func TestNoSilentCaps(t *testing.T) {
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

	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := w.UpsertSession(canon.Session{
		Agent: "claude-code", ExternalID: "caps-session",
	}, "h-caps")
	if err != nil {
		t.Fatal(err)
	}
	// 101 usage days (the old Usage default returned 100).
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 101; i++ {
		if err := w.InsertMessage(sessionID, "claude-code", canon.Message{
			Seq: i, Role: canon.RoleAssistant, Kind: canon.KindMessage,
			CreatedAt: base.AddDate(0, 0, i), Model: "model-a",
			Usage: &canon.Usage{InputTokens: 10, OutputTokens: 1},
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 501 artifacts (the old Artifacts clamp was 500).
	for i := 0; i < 501; i++ {
		if _, err := w.UpsertArtifact(canon.Artifact{
			Agent: "claude-code", Kind: canon.ArtifactPlan,
			Name: fmt.Sprintf("plan-%03d.md", i), Content: "x",
		}, fmt.Sprintf("h-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	// 5 tool calls, paged by 2.
	for i := 0; i < 5; i++ {
		if err := w.InsertToolCall(sessionID, canon.ToolCall{
			Seq: i, Name: "Bash", Kind: canon.ToolShell,
			Input: json.RawMessage(fmt.Sprintf(`{"command":"echo %d"}`, i)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	// Usage: all 101 day groups with no limit given.
	usage, err := svc.Usage(ctx, UsageFilter{GroupBy: "day"})
	if err != nil {
		t.Fatal(err)
	}
	if len(usage) != 101 {
		t.Errorf("usage day groups = %d, want 101 (silently capped?)", len(usage))
	}

	// Artifacts: explicit limit past the old clamp is honored…
	arts, err := svc.Artifacts(ctx, ArtifactsFilter{Limit: 501})
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 501 {
		t.Errorf("artifacts with limit 501 = %d, want 501", len(arts))
	}
	// …and offset pages cover the full set exactly once.
	seen := map[string]bool{}
	for offset := 0; ; offset += 100 {
		page, err := svc.Artifacts(ctx, ArtifactsFilter{Limit: 100, Offset: offset})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range page {
			if seen[a.Name] {
				t.Errorf("artifact %q returned twice across pages", a.Name)
			}
			seen[a.Name] = true
		}
		if len(page) < 100 {
			break
		}
	}
	if len(seen) != 501 {
		t.Errorf("artifacts across pages = %d, want 501", len(seen))
	}

	// Tools: default returns everything; pages of 2 cover the set.
	all, err := svc.SessionTools(ctx, "claude-code", "caps-session", ToolsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 5 {
		t.Errorf("tools default = %d, want 5 (all)", len(all))
	}
	var paged []ToolCallRow
	for offset := 0; ; offset += 2 {
		page, err := svc.SessionTools(ctx, "claude-code", "caps-session",
			ToolsFilter{Limit: 2, Offset: offset})
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, page...)
		if len(page) < 2 {
			break
		}
	}
	if len(paged) != 5 {
		t.Errorf("tools across pages = %d, want 5", len(paged))
	}
}

// TestToolChipsAndLazyDetail pins the split projection: compact chip
// rows are range-scoped and capped (no timestamps, no diff payloads —
// those can reach 16 KiB each), the plain list carries full detail but
// still no excerpts, and the per-call detail lookup is where old/new
// live, fetched only when a row expands.
func TestToolChipsAndLazyDetail(t *testing.T) {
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
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := w.UpsertSession(canon.Session{
		Agent: "claude-code", ExternalID: "chips-session",
	}, "h-chips")
	if err != nil {
		t.Fatal(err)
	}
	longCmd := strings.Repeat("echo very-long-command && ", 20)
	bigOld := strings.Repeat("o", 4000)
	bigNew := strings.Repeat("n", 4000)
	edit, _ := json.Marshal(map[string]string{
		"file_path": "a.go", "old_string": bigOld, "new_string": bigNew,
	})
	// Command/OldText/NewText are what the adapter lifts out of Input; the
	// query layer reads only those, so the fixture supplies both halves
	// exactly as a real adapter does.
	calls := []canon.ToolCall{
		{
			Seq: 0, MessageSeq: 1, Name: "Bash", Kind: canon.ToolShell,
			Input:   json.RawMessage(`{"command":"` + longCmd + `"}`),
			Command: longCmd,
		},
		{
			Seq: 1, MessageSeq: 5, Name: "Edit", Kind: canon.ToolFileEdit,
			Input: edit, FilePath: "a.go",
			OldText: bigOld, NewText: bigNew,
		},
		{
			Seq: 2, MessageSeq: 9, Name: "Read", Kind: canon.ToolFileRead,
			Input: json.RawMessage(`{"file_path":"b.go"}`), FilePath: "b.go",
		},
		{Seq: 3, MessageSeq: 10, Name: "Bash", Kind: canon.ToolShell, Command: longCmd + "x"},
		{Seq: 4, MessageSeq: 11, Name: "Bash", Kind: canon.ToolShell, Command: longCmd},
	}
	for _, c := range calls {
		if err := w.InsertToolCall(sessionID, c); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	// Compact chips scoped to message seqs 2..9: the shell call at 1 is
	// outside the range; detail is capped at chip size; At is empty.
	chips, err := svc.SessionTools(ctx, "claude-code", "chips-session",
		ToolsFilter{Compact: true, FromSeq: 2, ToSeq: 9})
	if err != nil {
		t.Fatal(err)
	}
	if len(chips) != 2 || chips[0].Seq != 1 || chips[1].Seq != 2 {
		t.Fatalf("chips = %+v, want calls 1 and 2", chips)
	}
	for _, c := range chips {
		if len(c.Detail) > 120 {
			t.Errorf("chip detail = %d bytes, want <= 120", len(c.Detail))
		}
		if c.At != "" {
			t.Errorf("chip carries a timestamp: %q", c.At)
		}
	}

	// The full list keeps full detail (the long shell command) but the
	// row type carries no excerpt fields at all — those live behind the
	// per-call detail.
	full, err := svc.SessionTools(ctx, "claude-code", "chips-session", ToolsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(full) != 5 || len(full[0].Detail) <= 120 {
		t.Fatalf("full list = %d rows, first detail %d bytes", len(full), len(full[0].Detail))
	}

	run, err := svc.SessionToolDetail(ctx, "claude-code", "chips-session", 0)
	if err != nil || run.NextSameSeq == nil || *run.NextSameSeq != 4 {
		t.Fatalf("expected exact repetition after common chip prefix: %+v, %v", run, err)
	}
	detail, err := svc.SessionToolDetail(ctx, "claude-code", "chips-session", 1)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Old != bigOld || detail.New != bigNew {
		t.Errorf("detail excerpts = %d/%d bytes, want %d/%d",
			len(detail.Old), len(detail.New), len(bigOld), len(bigNew))
	}
	if _, err := svc.SessionToolDetail(ctx, "claude-code", "chips-session", 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown seq error = %v, want ErrNotFound", err)
	}
}

// TestHistoryQueryable: prompt history is a first-class read — filter
// by agent and prompt substring, page, and see the session link when
// one resolved. (It was previously stored but unreachable.)
func TestHistoryQueryable(t *testing.T) {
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
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.UpsertSession(canon.Session{
		Agent: "claude-code", ExternalID: "hist-sess",
	}, "h"); err != nil {
		t.Fatal(err)
	}
	entries := []canon.HistoryEntry{
		{
			Agent: "claude-code", Display: "fix the rate limiter",
			Timestamp: time.UnixMilli(1751713260000), SessionExternalID: "hist-sess",
		},
		{
			Agent: "claude-code", Display: "write release notes",
			Timestamp: time.UnixMilli(1751713270000),
		},
	}
	for _, e := range entries {
		if err := w.InsertHistory(e, "/x/history.jsonl"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	all, err := svc.History(ctx, HistoryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("history = %d rows, want 2", len(all))
	}
	if all[0].Display != "write release notes" {
		t.Errorf("order = %q first, want newest first", all[0].Display)
	}
	if all[1].SessionID != "hist-sess" {
		t.Errorf("linked entry sessionId = %q, want hist-sess", all[1].SessionID)
	}
	if all[0].At == "" {
		t.Error("timestamp not rendered")
	}

	filtered, err := svc.History(ctx, HistoryFilter{Query: "rate limiter"})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].Display != "fix the rate limiter" {
		t.Errorf("substring filter = %+v", filtered)
	}
}

// usageSeed is one seeded usage-bearing message.
type usageSeed struct{ session, model, ts string }

// seedUsage writes one usage-bearing assistant message per entry.
func seedUsage(t *testing.T, store *db.Store, rows []usageSeed) {
	t.Helper()
	ctx := context.Background()
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seq := map[string]int{}
	for _, r := range rows {
		ts, err := time.Parse(time.RFC3339, r.ts)
		if err != nil {
			t.Fatal(err)
		}
		// Session timestamps track the messages, so date filters over
		// sessions and over usage see the same corpus.
		id, err := w.UpsertSession(canon.Session{
			Agent: "claude-code", ExternalID: r.session, CWD: "/home/u/proj",
			CreatedAt: ts, ModifiedAt: ts,
		}, "h-"+r.session)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.InsertMessage(id, "claude-code", canon.Message{
			Seq: seq[r.session], Role: canon.RoleAssistant, Kind: canon.KindMessage,
			CreatedAt: ts, Model: r.model,
			Usage: &canon.Usage{InputTokens: 100, OutputTokens: 10},
		}); err != nil {
			t.Fatal(err)
		}
		seq[r.session]++
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
}

func newStore(t *testing.T) (*db.Store, *pricing.Table) {
	t.Helper()
	store, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	table, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return store, table
}

func TestAutomaticCostAgreesAcrossSurfaces(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	table, err := pricing.Parse([]byte(`{
		"source":"test","fetched_at":"2026-01-01T00:00:00Z",
		"models":{"model":{"input":9,"output":9,"tiers":[{"above_input_tokens":4,"input":2}]}},
		"history":{"model":[{"effective_from":"2026-01-01","effective_to":"2027-01-01","rate":{"input":1,"output":1}}]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	id, err := w.UpsertSession(canon.Session{Agent: "claude-code", ExternalID: "automatic-cost", CreatedAt: at, ModifiedAt: at}, "hash")
	if err != nil {
		t.Fatal(err)
	}
	reported := 7.0
	for seq, usage := range []canon.Usage{{InputTokens: 2, ReportedCostUSD: &reported}, {InputTokens: 5}} {
		if err := w.InsertMessage(id, "claude-code", canon.Message{Seq: seq, Role: canon.RoleAssistant, CreatedAt: at.Add(time.Duration(seq) * time.Minute), Model: "model", Usage: &usage}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := store.RegenerateWorkspaces(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	sessions, err := svc.Sessions(ctx, SessionsFilter{})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	detail, err := svc.Session(ctx, "claude-code", "automatic-cost")
	if err != nil {
		t.Fatal(err)
	}
	blocks, err := svc.Blocks(ctx, "", 10)
	if err != nil || len(blocks) != 1 {
		t.Fatalf("blocks = %+v, %v", blocks, err)
	}
	usage, err := svc.Usage(ctx, UsageFilter{GroupBy: "day"})
	if err != nil || len(usage) != 1 {
		t.Fatalf("usage = %+v, %v", usage, err)
	}
	stats, err := svc.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for surface, got := range map[string]string{
		"sessions": sessions[0].CostUSDExact,
		"session":  detail.CostUSDExact,
		"blocks":   blocks[0].CostUSDExact,
		"usage":    usage[0].CostUSDExact,
		"stats":    stats.CostUSDExact,
	} {
		if got != "17" {
			t.Errorf("%s exact cost = %q, want 17", surface, got)
		}
	}
}

// Session counts must stay true distinct counts per group after the
// switch to the rollup side table — a session spanning two models on one
// day is ONE session that day, not two, and one spanning two days is one
// session per day but one session overall when grouped by model.
func TestUsageDistinctSessionsPerGrouping(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	seedUsage(t, store, []usageSeed{
		{"s1", "model-a", "2026-07-01T10:00:00Z"},
		{"s1", "model-b", "2026-07-01T11:00:00Z"}, // same session+day, 2nd model
		{"s1", "model-a", "2026-07-02T10:00:00Z"}, // same session, next day
		{"s2", "model-a", "2026-07-01T12:00:00Z"},
	})
	if err := store.RegenerateWorkspaces(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	byDay, err := svc.Usage(ctx, UsageFilter{GroupBy: "day"})
	if err != nil {
		t.Fatal(err)
	}
	days := map[string]int64{}
	for _, r := range byDay {
		days[r.Group] = r.Sessions
	}
	if days["2026-07-01"] != 2 {
		t.Errorf("2026-07-01 sessions = %d, want 2 (s1 counted once despite two models)", days["2026-07-01"])
	}
	if days["2026-07-02"] != 1 {
		t.Errorf("2026-07-02 sessions = %d, want 1", days["2026-07-02"])
	}

	byModel, err := svc.Usage(ctx, UsageFilter{GroupBy: "model"})
	if err != nil {
		t.Fatal(err)
	}
	models := map[string]int64{}
	for _, r := range byModel {
		models[r.Group] = r.Sessions
	}
	if models["model-a"] != 2 {
		t.Errorf("model-a sessions = %d, want 2 (s1 counted once across two days)", models["model-a"])
	}
	if models["model-b"] != 1 {
		t.Errorf("model-b sessions = %d, want 1", models["model-b"])
	}

	byProject, err := svc.Usage(ctx, UsageFilter{GroupBy: "project"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byProject) != 1 || byProject[0].Sessions != 2 {
		t.Errorf("project groups = %+v, want one group with 2 sessions", byProject)
	}
}

// The date filters still narrow the distinct counts the same way they
// narrow the aggregates.
func TestUsageDistinctSessionsRespectFilters(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	seedUsage(t, store, []usageSeed{
		{"s1", "model-a", "2026-07-01T10:00:00Z"},
		{"s2", "model-a", "2026-07-05T10:00:00Z"},
		{"s3", "model-b", "2026-07-09T10:00:00Z"},
	})
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	rows, err := svc.Usage(ctx, UsageFilter{
		GroupBy: "agent", Since: "2026-07-04", Until: "2026-07-08",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one agent group", rows)
	}
	if rows[0].Sessions != 1 {
		t.Errorf("sessions in range = %d, want 1 (only s2)", rows[0].Sessions)
	}

	// The inclusive upper bound reaches the named day itself.
	rows, err = svc.Usage(ctx, UsageFilter{
		GroupBy: "agent", Since: "2026-07-04", Until: "2026-07-09",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Sessions != 2 {
		t.Errorf("range ending on the 9th = %+v, want 2 sessions (s2 and s3)", rows)
	}

	rows, err = svc.Usage(ctx, UsageFilter{GroupBy: "agent", Model: "model-b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Sessions != 1 {
		t.Errorf("model-filtered rows = %+v, want one group with 1 session", rows)
	}
}

// Blocks anchors its window on the newest indexed usage, not on wall
// clock: an archive whose last session was weeks ago must still show that
// week's windows rather than an empty view.
func TestBlocksAnchorsOnNewestActivity(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	// Deliberately in the past relative to any plausible "now".
	seedUsage(t, store, []usageSeed{
		{"old-1", "model-a", "2020-03-01T10:05:00Z"},
		{"old-2", "model-a", "2020-03-01T16:00:00Z"}, // the next window
	})
	// Blocks anchors on the rollups, which every ingest pass regenerates.
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	blocks, err := svc.Blocks(ctx, "", 24)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 {
		t.Fatalf("blocks = %d, want 2 windows from a stale archive", len(blocks))
	}
	if blocks[0].Start < blocks[1].Start {
		t.Error("blocks are not newest-first")
	}
	for _, b := range blocks {
		if b.Active {
			t.Errorf("window %s marked active, but now is not inside it", b.Start)
		}
	}
}

// The limit bounds how far back the aggregate reaches, so old history is
// not scanned to answer about recent windows.
func TestBlocksLimitBoundsTheWindowRange(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	// Five windows, one every 5 hours, plus one far older.
	seedUsage(t, store, []usageSeed{
		{"a", "model-a", "2020-01-01T00:00:00Z"}, // ancient, far outside any limit
		{"b", "model-a", "2026-07-01T00:05:00Z"},
		{"c", "model-a", "2026-07-01T05:05:00Z"},
		{"d", "model-a", "2026-07-01T10:05:00Z"},
		{"e", "model-a", "2026-07-01T15:05:00Z"},
	})
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	all, err := svc.Blocks(ctx, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	// The ancient row is ~2400 windows back, well past a 200-window reach.
	if len(all) != 4 {
		t.Fatalf("blocks = %d, want the 4 recent windows", len(all))
	}

	few, err := svc.Blocks(ctx, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(few) > 3 {
		t.Errorf("blocks with limit 2 = %d, want at most 3 (limit plus slack)", len(few))
	}
	if few[0].Start != all[0].Start {
		t.Errorf("newest window = %s, want %s", few[0].Start, all[0].Start)
	}
}

// An empty store answers with no windows rather than failing.
func TestBlocksEmptyStore(t *testing.T) {
	store, table := newStore(t)
	blocks, err := New(store, table).Blocks(context.Background(), "", 24)
	if err != nil {
		t.Fatalf("Blocks on an empty store: %v", err)
	}
	if len(blocks) != 0 {
		t.Errorf("blocks = %d, want 0", len(blocks))
	}
}

// Snippet delimiters must be distinguishable from the content. With
// brackets they were not: the corpus is source code and transcripts, so a
// hit inside a markdown link, a slice expression or a JSON array produced
// stray, unbalanced marks in the UI.
func TestSearchSnippetDelimitersSurviveBracketyContent(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)

	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id, err := w.UpsertSession(canon.Session{
		Agent: "claude-code", ExternalID: "brackets",
	}, "h")
	if err != nil {
		t.Fatal(err)
	}
	// Short enough that the whole line fits inside the snippet window, so
	// a missing bracket means mangling rather than elision.
	body := "[docs] wins[:limit] [1,2,3] zebrafish"
	if err := w.InsertMessage(id, "claude-code", canon.Message{
		Seq: 0, Role: canon.RoleUser, Content: []byte(`{}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.InsertSearchDoc(id, 0, "message", 0, "", body); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}

	hits, err := New(store, table).Search(ctx, "zebrafish", SearchFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("hits = %d, want 1", len(hits))
	}
	snippet := hits[0].Snippet

	// The match is wrapped in the control-character delimiters…
	if !strings.Contains(snippet, SnippetOpen+"zebrafish"+SnippetClose) {
		t.Errorf("match not delimited in %q", snippet)
	}
	// …and exactly one pair of them exists, however many brackets the
	// content carries.
	if got := strings.Count(snippet, SnippetOpen); got != 1 {
		t.Errorf("open delimiters = %d, want 1, in %q", got, snippet)
	}
	if got := strings.Count(snippet, SnippetClose); got != 1 {
		t.Errorf("close delimiters = %d, want 1, in %q", got, snippet)
	}
	// The literal brackets are still literal brackets.
	for _, literal := range []string{"[docs]", "wins[:limit]", "[1,2,3]"} {
		if !strings.Contains(snippet, literal) {
			t.Errorf("content %q was mangled out of %q", literal, snippet)
		}
	}
}

// "until" means the same thing on every transport: inclusive. It used to
// be exclusive in the service, with only the web UI compensating by
// adding a day client-side, so the same nominal argument produced
// different ranges depending on who sent it.
func TestUntilIsInclusiveEverywhere(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	seedUsage(t, store, []usageSeed{
		{"before", "model-a", "2026-07-01T10:00:00Z"},
		{"onTheDay", "model-a", "2026-07-02T23:59:00Z"},
		{"after", "model-a", "2026-07-03T00:01:00Z"},
	})
	if err := store.RegenerateWorkspaces(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.RegenerateRollups(ctx, table); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	// Usage: the named day is in.
	days, err := svc.Usage(ctx, UsageFilter{GroupBy: "day", Until: "2026-07-02"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range days {
		got[r.Group] = true
	}
	if !got["2026-07-02"] {
		t.Error("usage until=2026-07-02 excluded that day")
	}
	if got["2026-07-03"] {
		t.Error("usage until=2026-07-02 reached past the bound")
	}

	// Sessions: same rule, against modified_at.
	sessions, err := svc.Sessions(ctx, SessionsFilter{Until: "2026-07-02"})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, s := range sessions {
		ids[s.ID] = true
	}
	if !ids["onTheDay"] {
		t.Error("sessions until=2026-07-02 excluded a session modified that day")
	}
	if ids["after"] {
		t.Error("sessions until=2026-07-02 reached past the bound")
	}

	// A single-day window is since == until and is not empty.
	oneDay, err := svc.Sessions(ctx, SessionsFilter{Since: "2026-07-02", Until: "2026-07-02"})
	if err != nil {
		t.Fatal(err)
	}
	if len(oneDay) != 1 || oneDay[0].ID != "onTheDay" {
		t.Errorf("single-day window = %+v, want just onTheDay", oneDay)
	}
}

// Artifact size is reported in BYTES: SQLite's LENGTH() counts characters
// on a TEXT value, so for non-ASCII content the figure the UI formats as
// KB/MB was under the real one.
func TestArtifactSizeIsBytes(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)

	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Repeat("日", 100) // 100 characters, 300 bytes
	if _, err := w.UpsertArtifact(canon.Artifact{
		Agent: "claude-code", Kind: canon.ArtifactPlan, Name: "multibyte.md",
		Content: content,
	}, "h"); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}

	svc := New(store, table)
	list, err := svc.Artifacts(ctx, ArtifactsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("artifacts = %d, want 1", len(list))
	}
	if list[0].Size != len(content) {
		t.Errorf("list size = %d, want %d bytes (not %d characters)",
			list[0].Size, len(content), len([]rune(content)))
	}

	detail, err := svc.Artifact(ctx, "claude-code", "plan", "multibyte.md", nil)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Size != len(content) {
		t.Errorf("detail size = %d, want %d bytes", detail.Size, len(content))
	}
}

// workspaces.canonical_path holds a canonical path, so a caller-supplied
// one has to be canonicalized before it is compared — otherwise the
// write-side canonicalization silently made `?project=/home/u/proj/`
// match nothing while `/home/u/proj` matched everything.
func TestProjectFilterCanonicalizesTheCallerPath(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	seedUsage(t, store, []usageSeed{
		{"in-proj", "model-a", "2026-07-01T10:00:00Z"},
	})
	if err := store.RegenerateWorkspaces(ctx); err != nil {
		t.Fatal(err)
	}
	svc := New(store, table)

	// Every spelling of the same directory finds the session.
	for _, project := range []string{
		"/home/u/proj",
		"/home/u/proj/",
		"/home/u/proj//",
		"/home/u/./proj",
		"  /home/u/proj  ",
	} {
		got, err := svc.Sessions(ctx, SessionsFilter{Project: project})
		if err != nil {
			t.Fatalf("project=%q: %v", project, err)
		}
		if len(got) != 1 || got[0].ID != "in-proj" {
			t.Errorf("project=%q matched %d sessions, want 1", project, len(got))
		}
	}

	// A genuinely different directory still matches nothing.
	if got, err := svc.Sessions(ctx, SessionsFilter{Project: "/home/u/other"}); err != nil || len(got) != 0 {
		t.Errorf("unrelated project matched %d sessions (err %v), want 0", len(got), err)
	}
}

// A subagent's turns are billed, so they must count — but as their own
// sessions, hidden from the list by default and totalled on the parent,
// including subagents spawned by subagents.
func TestSubagentSessionsRollUpUnderTheirParent(t *testing.T) {
	const parent = "22222222-aaaa-bbbb-cccc-222222222222"
	root := t.TempDir()
	sessDir := filepath.Join(root, "projects", "-w", parent)
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(sessDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	turn := func(uuid, msgID string, ts string) string {
		return `{"type":"user","sessionId":"` + parent + `","uuid":"` + uuid + `u","timestamp":"` + ts + `","message":{"role":"user","content":"go"}}` + "\n" +
			`{"type":"assistant","sessionId":"` + parent + `","uuid":"` + uuid + `a","requestId":"req_` + msgID + `","timestamp":"` + ts + `",` +
			`"message":{"id":"` + msgID + `","role":"assistant","model":"claude-haiku-4-5-20251001","content":[{"type":"text","text":"ok"}],` +
			`"usage":{"input_tokens":1000,"output_tokens":100}}}` + "\n"
	}
	write("../"+parent+".jsonl", turn("p", "msg_p", "2026-10-01T10:00:00Z"))
	write("subagents/agent-a1.jsonl", turn("a", "msg_a", "2026-10-01T10:01:00Z"))
	write("subagents/agent-a1.meta.json", `{"agentType":"Explore","description":"Map it"}`)
	write("subagents/workflows/wf_1/agent-b2.jsonl", turn("b", "msg_b", "2026-10-01T10:02:00Z"))
	write("subagents/workflows/wf_1/agent-b2.meta.json", `{"agentType":"workflow-subagent","parentAgentId":"a1"}`)

	s := claudeRootService(t, root)
	ctx := context.Background()

	listed, err := s.Sessions(ctx, SessionsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != parent || listed[0].SubagentCount != 1 {
		t.Fatalf("default list = %+v, want only the parent with 1 direct subagent", listed)
	}
	all, err := s.Sessions(ctx, SessionsFilter{Subagents: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("subagents=true listed %d sessions, want 3", len(all))
	}

	detail, err := s.Session(ctx, string(claude.Slug), parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Subagents) != 1 || detail.Subagents[0].ID != "agent-a1" ||
		detail.Subagents[0].SubagentType != "Explore" || detail.Subagents[0].Title != "Map it" {
		t.Fatalf("direct subagents = %+v", detail.Subagents)
	}
	children := detail.Subagents[0].Children
	if len(children) != 1 || children[0].ID != "agent-b2" || children[0].Tokens.Input != 1000 {
		t.Fatalf("nested branch: %+v", children)
	}
	total := detail.SubagentTotal
	if total == nil || total.Sessions != 2 || total.Tokens.Input != 2000 ||
		total.CostUSD <= 0 || total.CostUSD != 2*detail.CostUSD {
		t.Fatalf("subagent total = %+v (own cost %v), want both descendants at twice the parent's cost", total, detail.CostUSD)
	}
}

// claudeRootService ingests a Claude Code root built by a test.
// claudeSessionsService ingests Claude sessions (id → JSONL body) from one
// project directory.
func claudeSessionsService(t *testing.T, sessions map[string]string) *Service {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "projects", "-w")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for id, body := range sessions {
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return claudeRootService(t, root)
}

func claudeRootService(t *testing.T, root string) *Service {
	t.Helper()
	return ingestRoots(t, map[canon.AgentSlug][]string{claude.Slug: {root}}, claude.New())
}

// A resumed session names its parent and the parent entry it branched
// after, so either side can jump to the branch point.
func TestResumedSessionRelationCarriesBranchSeq(t *testing.T) {
	const (
		parent = "55555555-0000-0000-0000-000000000001"
		child  = "55555555-0000-0000-0000-000000000002"
	)
	line := func(session, uuid string) string {
		return `{"type":"user","uuid":"` + uuid + `","sessionId":"` + session +
			`","timestamp":"2026-10-01T10:00:00Z","message":{"role":"user","content":"hi"}}` + "\n"
	}
	s := claudeSessionsService(t, map[string]string{
		parent: line(parent, "p0") + line(parent, "p1") + line(parent, "p2"),
		child:  line(parent, "p0") + line(parent, "p1") + line(child, "c0"),
	})
	ctx := context.Background()
	for id, want := range map[string]string{child: "out", parent: "in"} {
		d, err := s.Session(ctx, string(claude.Slug), id)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Relations) != 1 || d.Relations[0].Kind != "resumed_from" ||
			d.Relations[0].Direction != want || d.Relations[0].AtSeq == nil || *d.Relations[0].AtSeq != 1 {
			t.Errorf("%s relations = %+v, want one %s resumed_from edge at parent seq 1", id, d.Relations, want)
		}
	}
}

// Errors recorded in transcripts surface as events the Insights page can
// count by class and list with their transcript anchor, beside per-tool
// failure counts.
func TestErrorEventsAndToolFailuresAggregate(t *testing.T) {
	const id = "88888888-0000-0000-0000-000000000001"
	head := `"sessionId":"` + id + `","timestamp":"2026-10-01T10:00:00Z",`
	body := `{"type":"assistant",` + head + `"uuid":"a","isApiErrorMessage":true,"apiErrorStatus":429,"error":"rate_limit","message":{"id":"x1","role":"assistant","content":[{"type":"text","text":"limit"}]}}` + "\n" +
		`{"type":"assistant",` + head + `"uuid":"b","isApiErrorMessage":true,"error":"server_error","message":{"id":"x2","role":"assistant","content":[{"type":"text","text":"boom"}]}}` + "\n" +
		`{"type":"assistant",` + head + `"uuid":"c","message":{"id":"x3","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"false"}}]}}` + "\n" +
		`{"type":"user",` + head + `"uuid":"d","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"exit 1"}]}}` + "\n"
	s := claudeSessionsService(t, map[string]string{id: body})
	ctx := context.Background()

	stats, err := s.EventStats(ctx, EventStatsFilter{Kind: "api_error"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats) != 2 || stats[0].Count != 1 || stats[0].Sessions != 1 {
		t.Errorf("api_error by label = %+v, want rate_limit and server_error once each", stats)
	}
	classes, err := s.EventStats(ctx, EventStatsFilter{Kind: "api_error", GroupBy: "class"})
	if err != nil || len(classes) != 2 || classes[0].Group != "rate_limit" || classes[0].Status != "429" || classes[0].Sessions != 1 || classes[1].Status != "" {
		t.Fatalf("error class totals: %+v %v", classes, err)
	}
	cells, err := s.EventStats(ctx, EventStatsFilter{Kind: "api_error", GroupBy: "class-day"})
	if err != nil || len(cells) != 2 || cells[0].Day != "2026-10-01" || cells[0].Count != 1 {
		t.Fatalf("class by day: %+v %v", cells, err)
	}
	filtered, err := s.Events(ctx, EventsFilter{Kind: "api_error", Class: "rate_limit", Since: cells[0].Day, Until: cells[0].Day, Limit: 1})
	if err != nil || len(filtered) != 1 || filtered[0].Label != "rate_limit" {
		t.Fatalf("filter before limit: %+v %v", filtered, err)
	}
	events, err := s.Events(ctx, EventsFilter{Agent: string(claude.Slug), Session: id})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].SessionID != id {
		t.Errorf("session events = %+v", events)
	}
	tools, err := s.ToolStats(ctx, ToolStatsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Name != "Bash" || tools[0].Calls != 1 || tools[0].Errors != 1 {
		t.Errorf("tool stats = %+v, want Bash 1 call 1 error", tools)
	}
}

// A tool's run time is its result's arrival minus its call, to the
// millisecond (stored timestamps are second-precision text), and a turn's
// recorded wall time lands as a turn event.
func TestToolAndTurnTiming(t *testing.T) {
	const id = "aaaaaaaa-0000-0000-0000-000000000009"
	head := func(ts string) string { return `"sessionId":"` + id + `","timestamp":"` + ts + `",` }
	body := `{"type":"assistant",` + head("2026-10-01T10:00:00.000Z") + `"uuid":"a","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"sleep 1"}}]}}` + "\n" +
		`{"type":"user",` + head("2026-10-01T10:00:01.250Z") + `"uuid":"b","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}` + "\n" +
		`{"type":"system","subtype":"turn_duration","durationMs":21758,"messageCount":3,` + head("2026-10-01T10:00:02.000Z") + `"uuid":"c"}` + "\n"
	s := claudeSessionsService(t, map[string]string{id: body})
	ctx := context.Background()
	tools, err := s.ToolStats(ctx, ToolStatsFilter{Sort: "avg"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Timed != 1 || tools[0].AvgMs != 1250 || tools[0].MaxMs != 1250 {
		t.Errorf("tool timing = %+v, want Bash at exactly 1250ms", tools)
	}
	turns, err := s.Events(ctx, EventsFilter{Kind: "turn", Sort: "duration"})
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0].DurationMs != 21758 {
		t.Errorf("turns = %+v, want one 21758ms turn", turns)
	}
}

// Context fill is the prompt each request sent (input plus cache reads and
// writes); a compaction lands between the requests it separates.
func TestContextFillAndCompactions(t *testing.T) {
	const id = "bbbbbbbb-0000-0000-0000-00000000000c"
	head := `"sessionId":"` + id + `","timestamp":"2026-10-01T10:00:00Z",`
	req := func(uuid, msgID string, input, cacheRead int) string {
		return `{"type":"assistant",` + head + `"uuid":"` + uuid + `","requestId":"r` + msgID + `","message":{"id":"` + msgID +
			`","role":"assistant","model":"claude-haiku-4-5-20251001","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":` +
			strconv.Itoa(input) + `,"cache_read_input_tokens":` + strconv.Itoa(cacheRead) + `,"output_tokens":10}}}` + "\n"
	}
	body := req("a", "m1", 100, 150000) +
		`{"type":"system","subtype":"compact_boundary","content":"Conversation compacted",` + head + `"uuid":"c","compactMetadata":{"trigger":"auto","preTokens":150100,"postTokens":9000}}` + "\n" +
		req("b", "m2", 100, 9000)
	s := claudeSessionsService(t, map[string]string{id: body})
	got, err := s.Context(context.Background(), string(claude.Slug), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Points) != 2 || got.Points[0].PromptTokens != 150100 || got.Points[1].PromptTokens != 9100 {
		t.Errorf("points = %+v", got.Points)
	}
	if got.Points[1].Preview != "ok" || !got.Points[1].AfterCompaction || got.Points[0].AfterCompaction {
		t.Fatalf("compaction marker: %+v", got.Points)
	}
	if len(got.Compactions) != 1 || got.Compactions[0].Label != "auto" || got.Compactions[0].MessageSeq != 1 {
		t.Errorf("compactions = %+v", got.Compactions)
	}
}

// Every hook run is an attachment line; runs aggregate per command with
// their failures, and failing runs list on their own. Hook output is
// never stored.
func TestHookRunsAggregatePerCommand(t *testing.T) {
	const id = "cccccccc-0000-0000-0000-00000000000d"
	head := `"sessionId":"` + id + `","timestamp":"2026-10-01T10:00:00Z",`
	hook := func(uuid, typ, command string, exit string, ms int) string {
		return `{"type":"attachment",` + head + `"uuid":"` + uuid + `","attachment":{"type":"` + typ + `","hookEvent":"PreToolUse","hookName":"PreToolUse:Bash","command":"` +
			command + `","exitCode":` + exit + `,"durationMs":` + strconv.Itoa(ms) + `,"stdout":"SECRET-OUTPUT","stderr":""}}` + "\n"
	}
	body := `{"type":"user",` + head + `"uuid":"u","message":{"role":"user","content":"go"}}` + "\n" +
		hook("h1", "hook_success", "lint.sh", "0", 40) + hook("h2", "hook_success", "lint.sh", "0", 60) +
		hook("h3", "hook_success", "missing.sh", "127", 5) +
		`{"type":"attachment",` + head + `"uuid":"h4","attachment":{"type":"hook_blocking_error","hookEvent":"Stop","hookName":"Stop","blockingError":{}}}` + "\n"
	s := claudeSessionsService(t, map[string]string{id: body})
	ctx := context.Background()
	stats, err := s.EventStats(ctx, EventStatsFilter{Kind: "hook", GroupBy: "detail"})
	if err != nil {
		t.Fatal(err)
	}
	byCommand := map[string]EventStat{}
	for _, st := range stats {
		byCommand[st.Group] = st
	}
	if lint := byCommand["lint.sh"]; lint.Count != 2 || lint.Failures != 0 || lint.AvgMs != 50 {
		t.Errorf("lint.sh = %+v, want 2 runs, no failures, 50ms average", lint)
	}
	if missing := byCommand["missing.sh"]; missing.Failures != 1 {
		t.Errorf("missing.sh = %+v, want 1 failure", missing)
	}
	failing, err := s.Events(ctx, EventsFilter{Kind: "hook", Status: "error,blocked"})
	if err != nil {
		t.Fatal(err)
	}
	if len(failing) != 2 {
		t.Errorf("failing hooks = %+v, want the 127 and the block", failing)
	}
	all, _ := s.Events(ctx, EventsFilter{Kind: "hook"})
	for _, e := range all {
		if strings.Contains(e.Detail+string(e.Payload), "SECRET-OUTPUT") {
			t.Errorf("hook output stored: %+v", e)
		}
	}
}

// An edit's size comes from its structured patch, a new file's from its
// content; both roll up per file and onto the session.
func TestFileChangeLinesRollUp(t *testing.T) {
	const id = "dddddddd-0000-0000-0000-00000000000e"
	head := `"sessionId":"` + id + `","timestamp":"2026-10-01T10:00:00Z",`
	call := func(uuid, tool, name, path string) string {
		return `{"type":"assistant",` + head + `"uuid":"` + uuid + `","message":{"id":"m` + uuid + `","role":"assistant","content":[{"type":"tool_use","id":"` + tool + `","name":"` + name + `","input":{"file_path":"` + path + `"}}]}}` + "\n"
	}
	result := func(uuid, tool, payload string) string {
		return `{"type":"user",` + head + `"uuid":"` + uuid + `","toolUseResult":` + payload + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + tool + `","content":"ok"}]}}` + "\n"
	}
	body := call("a", "t1", "Edit", "/w/a.go") +
		result("b", "t1", `{"filePath":"/w/a.go","structuredPatch":[{"oldStart":1,"oldLines":2,"newStart":1,"newLines":3,"lines":[" keep","-old","+new","+more"]}]}`) +
		call("c", "t2", "Write", "/w/b.go") +
		result("d", "t2", `{"type":"create","filePath":"/w/b.go","content":"one\ntwo\nthree\n","structuredPatch":[]}`) +
		call("e", "t3", "Read", "/w/a.go") +
		result("f", "t3", `{"type":"text","file":{"filePath":"/w/a.go"}}`)
	s := claudeSessionsService(t, map[string]string{id: body})
	ctx := context.Background()
	files, err := s.Changes(ctx, ChangesFilter{GroupBy: "file"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ChangeRow{}
	for _, f := range files {
		got[f.Group] = f
	}
	if len(files) != 2 || got["/w/a.go"].Added != 2 || got["/w/a.go"].Removed != 1 || got["/w/b.go"].Added != 3 {
		t.Errorf("changes by file = %+v", files)
	}
	d, err := s.Session(ctx, string(claude.Slug), id)
	if err != nil {
		t.Fatal(err)
	}
	if d.Lines == nil || d.Lines.Added != 5 || d.Lines.Removed != 1 || d.Lines.Files != 2 {
		t.Errorf("session lines = %+v", d.Lines)
	}
}

// Agents that pass relative paths would merge every repository's README.md
// into one row; changed files resolve against the session's directory.
func TestChangedFilesResolveAgainstSessionCWD(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sessions", "--w--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, cwd := range []string{"/repo/one", "/repo/two"} {
		id := "rel-" + strconv.Itoa(i)
		lines := []string{
			`{"type":"session","version":3,"id":"` + id + `","timestamp":"2026-10-08T20:00:00.000Z","cwd":"` + cwd + `"}`,
			`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-10-08T20:00:01.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"write","arguments":{"path":"README.md","content":"hi\n"}}]}}`,
		}
		if err := os.WriteFile(filepath.Join(dir, "2026-10-08T20-00-00-000Z_"+id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := ingestRoots(t, map[canon.AgentSlug][]string{pi.Slug: {root}}, pi.New())
	files, err := s.Changes(context.Background(), ChangesFilter{GroupBy: "file"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Group == files[1].Group || !strings.HasPrefix(files[0].Group, "/repo/") {
		t.Errorf("files = %+v, want /repo/one/README.md and /repo/two/README.md apart", files)
	}
}

// Effort splits a session's requests and cost by the level each turn ran
// at — a per-turn override beats the session setting — and the split adds
// up to the session's own cost.
func TestEffortSplitsCostByLevel(t *testing.T) {
	const id = "eeeeeeee-0000-0000-0000-00000000000f"
	req := func(uuid, effort string) string {
		return `{"type":"assistant","sessionId":"` + id + `","timestamp":"2026-10-01T10:00:00Z","uuid":"` + uuid + `","requestId":"r` + uuid + `",` + effort +
			`"message":{"id":"m` + uuid + `","role":"assistant","model":"claude-haiku-4-5-20251001","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1000,"output_tokens":100}}}` + "\n"
	}
	body := req("a", `"effort":"high",`) + req("b", `"effort":"high","perTurnEffort":"medium",`) + req("c", `"effort":"high",`)
	s := claudeSessionsService(t, map[string]string{id: body})
	ctx := context.Background()
	rows, err := s.Effort(ctx, EffortFilter{})
	if err != nil {
		t.Fatal(err)
	}
	levels := map[string]EffortRow{}
	var total float64
	for _, r := range rows {
		levels[r.Level] = r
		total += r.CostUSD
	}
	if len(rows) != 2 || levels["high"].Requests != 2 || levels["medium"].Requests != 1 || levels["high"].Agent != "claude-code" {
		t.Fatalf("effort rows = %+v", rows)
	}
	d, err := s.Session(ctx, string(claude.Slug), id)
	if err != nil {
		t.Fatal(err)
	}
	if total <= 0 || math.Abs(total-d.CostUSD) > 1e-9 {
		t.Errorf("effort cost %v does not add up to the session's %v", total, d.CostUSD)
	}
}

// Resuming copies a session's history into the new file, so a turn exists
// in every session of the chain; it is charged where it happened — the
// session that ended first — whichever copy indexed first. Here the
// resumed file sorts (and indexes) before its parent.
func TestResumedTurnsAreChargedWhereTheyHappened(t *testing.T) {
	const (
		parent  = "ffffffff-0000-0000-0000-000000000001"
		resumed = "00000000-0000-0000-0000-000000000002"
	)
	turn := func(session, n, ts string) string {
		return `{"type":"assistant","sessionId":"` + session + `","timestamp":"` + ts + `","uuid":"u` + n + `","requestId":"req` + n + `",` +
			`"message":{"id":"msg` + n + `","role":"assistant","model":"claude-haiku-4-5-20251001","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1000,"output_tokens":100}}}` + "\n"
	}
	files := map[string]string{
		parent:  turn(parent, "1", "2026-10-01T10:00:00Z") + turn(parent, "2", "2026-10-01T10:01:00Z"),
		resumed: turn(parent, "1", "2026-10-01T10:00:00Z") + turn(parent, "2", "2026-10-01T10:01:00Z") + turn(resumed, "3", "2026-10-02T09:00:00Z"),
	}
	s := claudeSessionsService(t, files)
	ctx := context.Background()
	inputs := map[string]int64{}
	for _, id := range []string{parent, resumed} {
		d, err := s.Session(ctx, string(claude.Slug), id)
		if err != nil {
			t.Fatal(err)
		}
		inputs[id] = d.Tokens.Input
	}
	if inputs[parent] != 2000 || inputs[resumed] != 1000 {
		t.Errorf("input tokens = %v, want the parent charged its 2 turns and the resumed session its 1", inputs)
	}
}
