package ingest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/claude"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

const workflowParent = "11111111-2222-3333-4444-555555555555"

func seedWorkflow(t *testing.T, root string) (snapshot, journal, metadata string) {
	t.Helper()
	session := filepath.Join(root, "projects", "synthetic", workflowParent)
	snapshot = filepath.Join(session, "workflows", "wf_synthetic-001.json")
	journal = filepath.Join(session, "subagents", "workflows", "wf_synthetic-001", "journal.jsonl")
	metadata = filepath.Join(filepath.Dir(journal), "agent-a0000000000000008.meta.json")
	for fixture, path := range map[string]string{
		"run-completed.json": snapshot, "journal-replacement.jsonl": journal,
		"agent-a0000000000000008.meta.json": metadata,
	} {
		raw, err := os.ReadFile(filepath.Join("../adapters/claude/testdata/workflows", fixture))
		if err != nil {
			t.Fatal(err)
		}
		writeSource(t, path, string(raw))
		old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func TestWorkflowHistoricalBackfillAndRestart(t *testing.T) {
	ctx := context.Background()
	archive := filepath.Join(t.TempDir(), "archive.db")
	store, err := db.Open(ctx, archive)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	prices, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	runner := New(store, prices, claude.New())
	root := t.TempDir()
	snapshot, journal, metadata := seedWorkflow(t, root)
	opts := isolatedOptions(root)
	run := func() *Report {
		t.Helper()
		report, err := runner.Run(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Issues) != 0 {
			t.Fatalf("issues: %+v", report.Issues)
		}
		return report
	}
	if report := run(); report.FilesChanged != 3 || report.WorkflowRecords != 34 {
		t.Fatalf("initial ingest: %+v", report)
	}
	if queryInt(t, store, `SELECT COUNT(*) FROM sessions`) != 0 {
		t.Fatal("workflow created fake sessions")
	}
	if queryInt(t, store, `SELECT COUNT(*) FROM workflow_records WHERE kind='started'`) != 9 {
		t.Fatal("replacement attempts lost")
	}
	if run().FilesChanged != 0 {
		t.Fatal("identical evidence reparsed")
	}
	// Simulate an older parser/archive that had fingerprints but no workflow rows.
	if _, err := store.DB().Exec(`DELETE FROM workflow_sources; UPDATE source_files SET parse_version=14`); err != nil {
		t.Fatal(err)
	}
	if report := run(); report.FilesChanged != 3 || queryInt(t, store, `SELECT COUNT(*) FROM workflow_records`) != 34 {
		t.Fatal("parser-version backfill failed")
	}
	// Metadata-only rewrite invalidates independently, before its transcript exists.
	writeSource(t, metadata, `{"workflowPhase":"Review","model":"changed","description":"updated"}`)
	if run().FilesChanged != 1 || queryInt(t, store, `SELECT COUNT(*) FROM workflow_records WHERE kind='metadata' AND model='changed'`) != 1 {
		t.Fatal("metadata-only change not indexed")
	}
	// Journal-only append preserves ordered occurrences, even repeated keys/IDs.
	appendTo(t, journal, "{\"type\":\"started\",\"key\":\"opaque\",\"agentId\":\"late\"}\n")
	if run().FilesChanged != 1 || queryInt(t, store, `SELECT COUNT(*) FROM workflow_records WHERE kind='started'`) != 10 {
		t.Fatal("journal-only change not indexed")
	}
	// A later transcript joins by the existing external ID; no copy of its messages
	// belongs to the workflow evidence store and no workflow usage is added.
	transcript := filepath.Join(filepath.Dir(journal), "agent-a0000000000000008.jsonl")
	writeSource(t, transcript, usageLine(100))
	parentTranscript := filepath.Join(root, "projects", "synthetic", workflowParent+".jsonl")
	writeSource(t, parentTranscript, `{"type":"user","uuid":"parent-msg","message":{"role":"user","content":"parent"}}`+"\n")
	run()
	if queryInt(t, store, `SELECT COUNT(*) FROM sessions WHERE external_id='agent-a0000000000000008'`) != 1 {
		t.Fatal("late transcript not indexed")
	}
	beforeMessages := queryInt(t, store, `SELECT COUNT(*) FROM messages`)
	beforeUsage := queryInt(t, store, `SELECT COALESCE(SUM(input_tokens),0) FROM message_usage`)
	writeSource(t, metadata, `{"workflowPhase":"Review","model":"again"}`)
	run()
	if queryInt(t, store, `SELECT COUNT(*) FROM messages`) != beforeMessages || queryInt(t, store, `SELECT COALESCE(SUM(input_tokens),0) FROM message_usage`) != beforeUsage {
		t.Fatal("metadata changed transcript or usage")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = db.Open(ctx, archive)
	if err != nil {
		t.Fatal(err)
	}
	runner = New(store, prices, claude.New())
	for _, path := range []string{snapshot, journal, metadata} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if queryInt(t, store, `SELECT COUNT(*) FROM workflow_sources`) != 3 || queryInt(t, store, `SELECT COUNT(*) FROM workflow_records`) != 35 {
		t.Fatal("restart/missing sources lost archive")
	}
	opts.Prune = true
	run()
	if queryInt(t, store, `SELECT COUNT(*) FROM workflow_sources`) != 0 || queryInt(t, store, `SELECT COUNT(*) FROM workflow_records`) != 0 {
		t.Fatal("explicit prune failed")
	}
}

func TestWorkflowIncompleteWritesPreserveArchive(t *testing.T) {
	runner, store := newRunner(t)
	root := t.TempDir()
	snapshot, journal, _ := seedWorkflow(t, root)
	opts := isolatedOptions(root)
	ctx := context.Background()
	if _, err := runner.Run(ctx, opts); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, path, content string }{
		{"snapshot", snapshot, `{"runId":`},
		{"journal tail", journal, "{\"type\":\"launched\"}\n{\"type\":"},
		{"empty journal", journal, ""},
		{"whitespace journal", journal, " \n\t\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original, err := os.ReadFile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			var hash string
			if err := store.DB().QueryRow(`SELECT content_hash FROM source_files WHERE path=?`, tc.path).Scan(&hash); err != nil {
				t.Fatal(err)
			}
			writeSource(t, tc.path, tc.content)
			report, err := runner.Run(ctx, opts)
			if err != nil || len(report.Issues) == 0 {
				t.Fatalf("expected diagnostic: %+v %v", report, err)
			}
			if queryInt(t, store, `SELECT COUNT(*) FROM workflow_records`) != 34 || queryInt(t, store, `SELECT COUNT(*) FROM source_files WHERE path=? AND content_hash=?`, tc.path, hash) != 1 {
				t.Fatal("incomplete write replaced valid evidence/fingerprint")
			}
			writeSource(t, tc.path, string(original))
			if _, err := runner.Run(ctx, opts); err != nil {
				t.Fatal(err)
			}
		})
	}
	// A valid unknown variant must not freeze known status updates.
	raw, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(raw), `"status": "completed"`, `"status": "future-state"`, 1)
	changed = strings.Replace(changed, `"workflowProgress": [`, `"workflowProgress": [{"type":"future"},`, 1)
	writeSource(t, snapshot, changed)
	if _, err := runner.Run(ctx, opts); err != nil {
		t.Fatal(err)
	}
	if queryInt(t, store, `SELECT COUNT(*) FROM workflow_records WHERE kind='snapshot' AND status='future-state'`) != 1 {
		t.Fatal("unknown variant froze status update")
	}
}

// A journal rewritten to a shorter, valid prefix (truncate-rewrite window,
// or a replaced file) must not erase archived occurrences. The source is
// marked partial until a complete observation again covers what was stored.
func TestWorkflowJournalShrinkPreservesHistory(t *testing.T) {
	runner, store := newRunner(t)
	root := t.TempDir()
	_, journal, _ := seedWorkflow(t, root)
	opts := isolatedOptions(root)
	ctx := context.Background()
	if _, err := runner.Run(ctx, opts); err != nil {
		t.Fatal(err)
	}
	results := `SELECT COUNT(*) FROM workflow_records WHERE kind='result'`
	partial := `SELECT partial FROM workflow_sources WHERE kind='journal'`
	before := queryInt(t, store, results)
	if before != 7 {
		t.Fatalf("seeded results = %d, want 7", before)
	}
	original, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(original), "\n")
	writeSource(t, journal, strings.Join(lines[:3], ""))
	if _, err := runner.Run(ctx, opts); err != nil {
		t.Fatal(err)
	}
	if got := queryInt(t, store, results); got != before {
		t.Fatalf("shrunk journal erased results: %d -> %d", before, got)
	}
	if queryInt(t, store, partial) != 1 {
		t.Fatal("shrunk journal not marked partial")
	}
	// Once the journal again covers the stored history, reconciliation is
	// safe: the complete observation replaces and partial clears.
	writeSource(t, journal, string(original)+"{\"type\":\"started\",\"key\":\"after\",\"agentId\":\"after\"}\n")
	if _, err := runner.Run(ctx, opts); err != nil {
		t.Fatal(err)
	}
	if queryInt(t, store, partial) != 0 || queryInt(t, store, results) != before ||
		queryInt(t, store, `SELECT COUNT(*) FROM workflow_records WHERE attempt_id='after'`) != 1 {
		t.Fatal("regrown journal did not reconcile")
	}
}

func TestWorkflowWatchMetadataOnlyChange(t *testing.T) {
	runner, store := newRunner(t)
	root := t.TempDir()
	_, _, metadata := seedWorkflow(t, root)
	opts := isolatedOptions(root)
	if _, err := runner.Run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	writeSource(t, metadata, `{"model":"watch-update"}`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	changes := 0
	err := runner.poll(ctx, opts, pollTimings{idle: time.Millisecond, fast: time.Millisecond, hotFor: time.Second, debounce: time.Millisecond}, func(report *Report) {
		changes++
		cancel()
	})
	if !errors.Is(err, context.Canceled) || changes != 1 || queryInt(t, store, `SELECT COUNT(*) FROM workflow_records WHERE model='watch-update'`) != 1 {
		t.Fatalf("watch changes=%d err=%v", changes, err)
	}
}

// The live-following path: a journal append picked up by a watch pass
// persists the new record and reports a change — the same signal the
// server broadcasts as an SSE invalidation.
func TestWorkflowWatchJournalAppend(t *testing.T) {
	runner, store := newRunner(t)
	root := t.TempDir()
	_, journal, _ := seedWorkflow(t, root)
	opts := isolatedOptions(root)
	if _, err := runner.Run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	before := queryInt(t, store, `SELECT COUNT(*) FROM workflow_records`)
	appendTo(t, journal, "{\"type\":\"result\",\"key\":\"late\",\"agentId\":\"late\",\"result\":\"done\"}\n")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	changes := 0
	err := runner.poll(ctx, opts, pollTimings{idle: time.Millisecond, fast: time.Millisecond, hotFor: time.Second, debounce: time.Millisecond}, func(report *Report) {
		changes++
		cancel()
	})
	if !errors.Is(err, context.Canceled) || changes != 1 ||
		queryInt(t, store, `SELECT COUNT(*) FROM workflow_records`) != before+1 {
		t.Fatalf("watch changes=%d err=%v", changes, err)
	}
}
