package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

// writeWorkflowSources stores sources directly: the reads under test key
// on the parent session's external id and must not need a session row —
// that is the whole point of evidence-before-transcript.
func writeWorkflowSources(t *testing.T, svc *Service, sources ...canon.WorkflowSource) {
	t.Helper()
	ctx := context.Background()
	w, err := svc.store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Rollback()
	for _, src := range sources {
		if err := w.WriteWorkflowSource(src, "hash-"+src.SourcePath); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
}

func workflowFixture() []canon.WorkflowSource {
	return []canon.WorkflowSource{
		{
			Agent: "claude-code", RootPath: "/r", SourcePath: "/r/workflows/wf_1.json",
			ParentSessionExternalID: "parent-1", RunID: "wf_1", Kind: "snapshot",
			Records: []canon.WorkflowRecord{
				{Ordinal: 0, Kind: "snapshot", Label: "build-feature", Status: "completed", Model: "opus", Raw: json.RawMessage(`{"runId":"wf_1"}`)},
				{Ordinal: 1, Kind: "phase", PhaseTitle: "Write", PhaseIndex: ptr(0), Raw: json.RawMessage(`{"title":"Write"}`)},
				{Ordinal: 2, Kind: "phase", PhaseTitle: "Review", PhaseIndex: ptr(1), Raw: json.RawMessage(`{"title":"Review"}`)},
			},
		},
		{
			Agent: "claude-code", RootPath: "/r", SourcePath: "/r/subagents/workflows/wf_1/journal.jsonl",
			ParentSessionExternalID: "parent-1", RunID: "wf_1", Kind: "journal",
			Records: []canon.WorkflowRecord{
				{Ordinal: 1, Kind: "started", Line: 1, Offset: 0, AttemptID: "a1", CallKey: "write:x", Raw: json.RawMessage(`{"type":"started"}`)},
				{Ordinal: 2, Kind: "started", Line: 2, Offset: 60, AttemptID: "a2", CallKey: "write:x", Raw: json.RawMessage(`{"type":"started"}`)},
				{Ordinal: 3, Kind: "result", Line: 3, Offset: 120, AttemptID: "a2", CallKey: "write:x", Raw: json.RawMessage(`{"type":"result"}`)},
			},
		},
		{
			Agent: "claude-code", RootPath: "/r", SourcePath: "/r/subagents/workflows/wf_1/agent-a1.meta.json",
			ParentSessionExternalID: "parent-1", RunID: "wf_1", Kind: "metadata", AttemptID: "a1",
			Records: []canon.WorkflowRecord{
				{Ordinal: 0, Kind: "metadata", AttemptID: "a1", PhaseTitle: "Write", Label: "writer", Model: "sonnet", TranscriptID: "agent-a1", Raw: json.RawMessage(`{"model":"sonnet"}`)},
			},
		},
		{
			// A second run on the same session, journal-only and partial.
			Agent: "claude-code", RootPath: "/r", SourcePath: "/r/subagents/workflows/wf_2/journal.jsonl",
			ParentSessionExternalID: "parent-1", RunID: "wf_2", Kind: "journal", Partial: true,
			Records: []canon.WorkflowRecord{
				{Ordinal: 1, Kind: "started", AttemptID: "b1", CallKey: "k", Raw: json.RawMessage(`{"type":"started"}`)},
			},
		},
		{
			// Evidence under a session that has no transcript at all.
			Agent: "claude-code", RootPath: "/r", SourcePath: "/r/subagents/workflows/wf_3/journal.jsonl",
			ParentSessionExternalID: "ghost-session", RunID: "wf_3", Kind: "journal",
			Records: []canon.WorkflowRecord{
				{Ordinal: 1, Kind: "launched", Raw: json.RawMessage(`{"type":"launched"}`)},
			},
		},
	}
}

func ptr(i int) *int { return &i }

func TestSessionWorkflows(t *testing.T) {
	store, table := newStore(t)
	svc := New(store, table)
	writeWorkflowSources(t, svc, workflowFixture()...)
	ctx := context.Background()

	runs, err := svc.SessionWorkflows(ctx, "claude-code", "parent-1", WorkflowsFilter{})
	if err != nil {
		t.Fatalf("SessionWorkflows: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want 2", len(runs))
	}
	var wf1, wf2 *WorkflowRun
	for i := range runs {
		switch runs[i].RunID {
		case "wf_1":
			wf1 = &runs[i]
		case "wf_2":
			wf2 = &runs[i]
		}
	}
	if wf1 == nil || wf2 == nil {
		t.Fatalf("missing runs: %+v", runs)
	}
	if wf1.Name != "build-feature" || wf1.Status != "completed" || wf1.Model != "opus" {
		t.Errorf("wf1 snapshot fields = %+v", wf1)
	}
	if len(wf1.Phases) != 2 || wf1.Phases[0] != "Write" || wf1.Phases[1] != "Review" {
		t.Errorf("wf1 phases = %v", wf1.Phases)
	}
	if len(wf1.Attempts) != 2 || wf1.Attempts[0] != "a1" || wf1.Attempts[1] != "a2" {
		t.Errorf("wf1 attempts = %v", wf1.Attempts)
	}
	if len(wf1.Kinds) != 3 {
		t.Errorf("wf1 kinds = %v, want snapshot+journal+metadata", wf1.Kinds)
	}
	if wf1.Partial || !wf2.Partial {
		t.Errorf("partial flags wrong: wf1=%v wf2=%v", wf1.Partial, wf2.Partial)
	}
	// Journal-only run: no invented name, phases, or status.
	if wf2.Name != "" || wf2.Status != "" || len(wf2.Phases) != 0 {
		t.Errorf("wf2 invented fields: %+v", wf2)
	}
	// Evidence without an indexed transcript still answers.
	ghost, err := svc.SessionWorkflows(ctx, "claude-code", "ghost-session", WorkflowsFilter{})
	if err != nil || len(ghost) != 1 || ghost[0].RunID != "wf_3" {
		t.Fatalf("ghost session runs = %+v, %v", ghost, err)
	}
}

// Two sources of one run can hold the same ordinal for the same attempt.
// A record is identified by (source, ordinal): the source filter must
// return each source's own payload, never the other's.
func TestWorkflowRecordIdentityIsSourceScoped(t *testing.T) {
	store, table := newStore(t)
	svc := New(store, table)
	journal := func(path, marker string) canon.WorkflowSource {
		return canon.WorkflowSource{
			Agent: "claude-code", RootPath: "/r", SourcePath: path,
			ParentSessionExternalID: "parent-1", RunID: "wf_1", Kind: "journal",
			Records: []canon.WorkflowRecord{
				{Ordinal: 3, Kind: "result", AttemptID: "a1", Raw: json.RawMessage(`{"from":"` + marker + `"}`)},
			},
		}
	}
	writeWorkflowSources(t, svc, journal("/r/one/journal.jsonl", "one"), journal("/r/two/journal.jsonl", "two"))
	ctx := context.Background()
	detail, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{})
	if err != nil || len(detail.Sources) != 2 {
		t.Fatalf("detail = %+v %v", detail, err)
	}
	for _, src := range detail.Sources {
		got, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1",
			WorkflowOptions{SourceID: src.SourceID, From: 3, Limit: 1, Full: true})
		if err != nil || len(got.Sources) != 1 || len(got.Sources[0].Records) != 1 {
			t.Fatalf("source %d read = %+v %v", src.SourceID, got, err)
		}
		want := `{"from":"one"}`
		if src.SourcePath == "/r/two/journal.jsonl" {
			want = `{"from":"two"}`
		}
		if raw := string(got.Sources[0].Records[0].Raw); raw != want {
			t.Errorf("source %s returned %s, want %s", src.SourcePath, raw, want)
		}
	}
	// Both occurrences count toward the attempt; neither is merged away.
	if len(detail.Attempts) != 1 || detail.Attempts[0].Results != 2 {
		t.Fatalf("attempts = %+v", detail.Attempts)
	}
}

func TestSessionWorkflowsValidation(t *testing.T) {
	store, table := newStore(t)
	svc := New(store, table)
	ctx := context.Background()
	if _, err := svc.SessionWorkflows(ctx, "", "x", WorkflowsFilter{}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("empty agent: %v", err)
	}
	if _, err := svc.SessionWorkflows(ctx, "claude-code", "x", WorkflowsFilter{Offset: -1}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("negative offset: %v", err)
	}
	if _, err := svc.SessionWorkflows(ctx, "claude-code", "x", WorkflowsFilter{Limit: 501}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("over-cap limit: %v", err)
	}
}

func TestWorkflowDetail(t *testing.T) {
	store, table := newStore(t)
	svc := New(store, table)
	writeWorkflowSources(t, svc, workflowFixture()...)
	ctx := context.Background()

	detail, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{})
	if err != nil {
		t.Fatalf("Workflow: %v", err)
	}
	if detail.Name != "build-feature" || len(detail.Phases) != 2 || detail.Phases[1].Title != "Review" {
		t.Fatalf("detail head = %+v", detail)
	}
	if len(detail.Sources) != 3 {
		t.Fatalf("sources = %d, want 3", len(detail.Sources))
	}
	journal := detail.Sources[1]
	if journal.Kind != "journal" || journal.Total != 3 || len(journal.Records) != 3 || journal.Truncated {
		t.Fatalf("journal view = %+v", journal)
	}
	// Occurrences retained: equal call keys stay two records.
	if journal.Records[0].CallKey != "write:x" || journal.Records[1].AttemptID != "a2" {
		t.Errorf("journal records = %+v", journal.Records)
	}
	// Raw evidence is opt-in only.
	if journal.Records[0].Raw != nil {
		t.Error("raw leaked without full=true")
	}
	meta := detail.Sources[2]
	// agent-a1 has no indexed transcript, so its convention-derived
	// transcript id must not surface as a link (it would 404).
	if meta.AttemptID != "a1" || meta.Records[0].TranscriptID != "" {
		t.Errorf("metadata view = %+v", meta)
	}
	// The attempt filter keeps only that attempt's rows in shared sources,
	// keeps its own metadata source, and drops sources with no match.
	only, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{AttemptID: "a2"})
	if err != nil {
		t.Fatalf("Workflow attempt filter: %v", err)
	}
	if len(only.Sources) != 1 || only.Sources[0].Kind != "journal" || only.Sources[0].Total != 2 || len(only.Attempts) != 0 {
		t.Fatalf("attempt-filtered view = %+v", only)
	}
	for _, rec := range only.Sources[0].Records {
		if rec.AttemptID != "a2" {
			t.Fatalf("foreign record in attempt view: %+v", rec)
		}
	}
	if a1, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{AttemptID: "a1"}); err != nil || len(a1.Sources) != 2 {
		t.Fatalf("a1 view should hold its journal rows and its metadata source: %+v %v", a1, err)
	}
	if _, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{From: -1}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("negative from: %v", err)
	}
	// Once the transcript session is indexed, the same id resolves.
	if _, err := store.DB().Exec(
		`INSERT INTO sessions (agent_id, external_id) SELECT id, 'agent-a1' FROM agents WHERE slug = 'claude-code'`); err != nil {
		t.Fatal(err)
	}
	linked, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{})
	if err != nil {
		t.Fatalf("Workflow relink: %v", err)
	}
	if linked.Sources[2].Records[0].TranscriptID != "agent-a1" {
		t.Errorf("transcript link = %+v", linked.Sources[2].Records[0])
	}

	full, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{Full: true})
	if err != nil {
		t.Fatalf("Workflow full: %v", err)
	}
	if len(full.Sources[1].Records[0].Raw) == 0 {
		t.Error("full=true dropped raw evidence")
	}

	if _, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_missing", WorkflowOptions{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing run: %v", err)
	}
	if _, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{Limit: -1}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("negative limit: %v", err)
	}
	if _, err := svc.Workflow(ctx, "claude-code", "parent-1", "wf_1", WorkflowOptions{Limit: 5001}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("over-cap limit: %v", err)
	}
}

func TestWorkflowDetailTruncation(t *testing.T) {
	store, table := newStore(t)
	svc := New(store, table)
	records := make([]canon.WorkflowRecord, 6)
	for i := range records {
		records[i] = canon.WorkflowRecord{Ordinal: i + 1, Kind: "started", AttemptID: "a", Raw: json.RawMessage(`{}`)}
	}
	writeWorkflowSources(t, svc, canon.WorkflowSource{
		Agent: "claude-code", RootPath: "/r", SourcePath: "/r/journal.jsonl",
		ParentSessionExternalID: "p", RunID: "wf_big", Kind: "journal", Records: records,
	})
	detail, err := svc.Workflow(context.Background(), "claude-code", "p", "wf_big", WorkflowOptions{Limit: 2})
	if err != nil {
		t.Fatalf("Workflow: %v", err)
	}
	src := detail.Sources[0]
	if src.Total != 6 || len(src.Records) != 2 || !src.Truncated {
		t.Fatalf("truncation view = total %d records %d truncated %v", src.Total, len(src.Records), src.Truncated)
	}
}

// The detail page limit must not limit attempt summaries or cause the
// transcript lookup to exceed SQLite's bind parameter limit.
func TestWorkflowManyAttemptTranscripts(t *testing.T) {
	store, table := newStore(t)
	svc := New(store, table)
	const count = 33000
	src := canon.WorkflowSource{
		Agent: "claude-code", RootPath: "/r", SourcePath: "/r/journal.jsonl",
		ParentSessionExternalID: "parent", RunID: "wf_large", Kind: "journal",
	}
	for i := range count {
		id := fmt.Sprintf("a%d", i)
		src.Records = append(src.Records, canon.WorkflowRecord{
			Ordinal: i + 1, Kind: "started", AttemptID: id,
			TranscriptID: "agent-" + id, Raw: json.RawMessage(`{"type":"started"}`),
		})
	}
	writeWorkflowSources(t, svc, src)
	// Resolve IDs throughout the result set, including the final attempt.
	indexed := map[string]bool{}
	for i := 0; i < count; i += 1000 {
		indexed[fmt.Sprintf("a%d", i)] = true
	}
	indexed[fmt.Sprintf("a%d", count-1)] = true
	for id := range indexed {
		if _, err := store.DB().Exec(`INSERT INTO sessions (agent_id, external_id)
			SELECT id, ? FROM agents WHERE slug = 'claude-code'`, "agent-"+id); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := svc.Workflow(context.Background(), "claude-code", "parent", "wf_large", WorkflowOptions{Limit: 1})
	if err != nil {
		t.Fatalf("Workflow: %v", err)
	}
	if len(detail.Attempts) != count {
		t.Fatalf("attempt count = %d, want %d", len(detail.Attempts), count)
	}
	for _, attempt := range detail.Attempts {
		want := ""
		if indexed[attempt.ID] {
			want = "agent-" + attempt.ID
		}
		if attempt.TranscriptID != want {
			t.Errorf("attempt %s transcript = %q, want %q", attempt.ID, attempt.TranscriptID, want)
		}
	}
	if got := detail.Sources[0].Records; len(got) != 1 || got[0].TranscriptID != "agent-a0" {
		t.Fatalf("paged records = %+v, want one resolved transcript", got)
	}
}
