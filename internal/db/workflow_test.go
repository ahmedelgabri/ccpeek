package db

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

func workflowBatch(path string) canon.WorkflowSource {
	return canon.WorkflowSource{
		Agent: "claude-code", RootPath: "/synthetic", SourcePath: path,
		ParentSessionExternalID: "parent", RunID: "run", Kind: "journal",
		Records: []canon.WorkflowRecord{
			{Ordinal: 1, Kind: "started", AttemptID: "a", CallKey: "same", Raw: json.RawMessage(`{"type":"started"}`)},
			{Ordinal: 2, Kind: "started", AttemptID: "b", CallKey: "same", Raw: json.RawMessage(`{"type":"started"}`)},
		},
	}
}

func TestWorkflowSourceOwnershipAndRecovery(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	write := func(batch canon.WorkflowSource, commit bool) {
		t.Helper()
		w, err := s.BeginWrite(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Rollback()
		if err := w.WriteWorkflowSource(batch, "hash"); err != nil {
			t.Fatal(err)
		}
		if err := w.RecordSourceFile(batch.SourcePath, batch.Agent, "hash", "", "", 15); err != nil {
			t.Fatal(err)
		}
		if commit {
			if err := w.Commit(); err != nil {
				t.Fatal(err)
			}
		}
	}
	count := func(table string) int {
		t.Helper()
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	batch := workflowBatch("/synthetic/journal.jsonl")
	write(batch, true)
	write(batch, true)
	if count("workflow_records") != 2 || count("workflow_sources") != 1 || count("sessions") != 0 {
		t.Fatal("duplicate evidence or fabricated sessions")
	}
	other := workflowBatch("/synthetic/other.jsonl")
	write(other, true)
	batch.Partial = true
	batch.Records = []canon.WorkflowRecord{{Ordinal: 1, Kind: "future", Raw: json.RawMessage(`{}`)}, {Ordinal: 3, Kind: "future", Raw: json.RawMessage(`{}`)}}
	write(batch, true)
	var kind string
	if err := s.db.QueryRow(`SELECT kind FROM workflow_records WHERE source_id=(SELECT id FROM workflow_sources WHERE source_path=?) AND ordinal=1`, batch.SourcePath).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != "started" || count("workflow_records") != 5 {
		t.Fatal("partial parse discarded prior evidence")
	}
	batch.Partial = false
	batch.Records = nil
	write(batch, false)
	if count("workflow_records") != 5 {
		t.Fatal("rollback discarded evidence")
	}
	// A complete journal that ends before the stored history is a shrink,
	// not proof of absence: evidence stays and the source is flagged.
	write(batch, true)
	var partial bool
	if err := s.db.QueryRow(`SELECT partial FROM workflow_sources WHERE source_path=?`, batch.SourcePath).Scan(&partial); err != nil {
		t.Fatal(err)
	}
	if count("workflow_records") != 5 || !partial {
		t.Fatal("shrunk complete journal erased history or lost its partial flag")
	}
	// Covering the stored extent again reconciles only this owner.
	batch.Records = []canon.WorkflowRecord{{Ordinal: 3, Kind: "started", Raw: json.RawMessage(`{}`)}}
	write(batch, true)
	if err := s.db.QueryRow(`SELECT partial FROM workflow_sources WHERE source_path=?`, batch.SourcePath).Scan(&partial); err != nil {
		t.Fatal(err)
	}
	if count("workflow_records") != 3 || partial {
		t.Fatal("covering journal failed to reconcile only its owner")
	}
	if _, err := s.PruneMissingSources(ctx, func(path string) bool { return path == batch.SourcePath }); err != nil {
		t.Fatal(err)
	}
	// The predicate keeps batch and prunes other; other's records cascade.
	if count("workflow_records") != 1 || count("workflow_sources") != 1 {
		t.Fatal("explicit prune did not cascade")
	}
}

func TestWorkflowMigrationPreservesArchives(t *testing.T) {
	for _, tc := range []struct {
		name       string
		version    int
		workflows  bool
		changeFeed bool
		pricing    bool
	}{
		{name: "v24", version: 24},
		{name: "upstream-v25", version: 25, changeFeed: true},
		{name: "upstream-v26", version: 26, changeFeed: true, pricing: true},
		{name: "workflow-development-v25", version: 25, workflows: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, path := openTemp(t)
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO agents(id,slug) VALUES(1,'claude-code')`)
			exec(`INSERT INTO sessions(id,agent_id,external_id) VALUES(1,1,'retained')`)
			exec(`INSERT INTO user_annotations(entity_type,natural_key,kind,value_json,created_at) VALUES('session','claude-code/parent','note','{}','2026-01-01')`)
			if tc.workflows {
				exec(`INSERT INTO workflow_sources(id,agent_id,source_path,root_path,parent_session_external_id,run_id,kind,indexed_at,content_hash)
					VALUES(1,1,'/gone/journal.jsonl','/gone','parent','run','journal','','hash')`)
				exec(`INSERT INTO workflow_records(source_id,ordinal,kind,raw_json) VALUES(1,1,'started','{"type":"started"}')`)
			} else {
				exec(`DROP TABLE workflow_records`)
				exec(`DROP TABLE workflow_sources`)
			}
			if tc.changeFeed {
				exec(`INSERT INTO changes(id,at,kind) VALUES(42,'','aggregates')`)
			} else {
				exec(`DROP TABLE changes`)
			}
			if tc.pricing {
				exec(`INSERT INTO pricing_snapshot(id,fetched_at,data) VALUES(1,'2026-01-01','retained-price-data')`)
			} else {
				exec(`DROP TABLE pricing_snapshot`)
			}
			if err := s.writeVersion(ctx, tc.version); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			var err error
			s, err = Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for table, want := range map[string]int{
				"sessions": 1, "user_annotations": 1,
				"workflow_sources": 0, "workflow_records": 0, "changes": 0, "pricing_snapshot": 0,
			} {
				if tc.workflows && (table == "workflow_sources" || table == "workflow_records") ||
					tc.changeFeed && table == "changes" || tc.pricing && table == "pricing_snapshot" {
					want = 1
				}
				if got := count(t, s, `SELECT COUNT(*) FROM `+table); got != want {
					t.Errorf("%s rows = %d, want %d", table, got, want)
				}
			}
			if tc.workflows {
				var raw string
				if err := s.db.QueryRow(`SELECT raw_json FROM workflow_records WHERE source_id=1 AND ordinal=1`).Scan(&raw); err != nil || raw != `{"type":"started"}` {
					t.Fatalf("workflow evidence = %q, err %v", raw, err)
				}
			}
			if err := RecordChange(ctx, s.db, ChangeAggregates); err != nil {
				t.Fatalf("change feed unavailable: %v", err)
			}
			if tc.changeFeed && count(t, s, `SELECT MAX(id) FROM changes`) != 43 {
				t.Fatal("migration reset the change feed cursor")
			}
			if version, err := s.readVersion(ctx); err != nil || version != schemaVersion {
				t.Fatalf("version=%d err=%v, want %d", version, err, schemaVersion)
			}
		})
	}
}

func TestWorkflowChangesCommitAndPruneWithEvidence(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	batch := workflowBatch("/synthetic/journal.jsonl")
	write := func(commit bool) {
		t.Helper()
		w, err := s.BeginWrite(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Rollback()
		if err := w.WriteWorkflowSource(batch, "hash"); err != nil {
			t.Fatal(err)
		}
		if err := w.RecordSourceFile(batch.SourcePath, batch.Agent, "hash", "", "", 15); err != nil {
			t.Fatal(err)
		}
		if commit {
			if err := w.Commit(); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertChanges := func(want int) {
		t.Helper()
		if got := count(t, s, `SELECT COUNT(*) FROM changes WHERE kind='session.update' AND agent='claude-code' AND external_id='parent'`); got != want {
			t.Fatalf("parent updates = %d, want %d", got, want)
		}
		if got := count(t, s, `SELECT COUNT(*) FROM sessions`); got != 0 {
			t.Fatalf("workflow fabricated %d session rows", got)
		}
	}
	write(false)
	assertChanges(0)
	if got := count(t, s, `SELECT COUNT(*) FROM workflow_sources`); got != 0 {
		t.Fatalf("rollback retained %d workflow sources", got)
	}
	write(true)
	assertChanges(1)
	if got := count(t, s, `SELECT COUNT(*) FROM workflow_records`); got != 2 {
		t.Fatalf("commit retained %d records, want 2", got)
	}
	if _, err := s.PruneMissingSources(ctx, func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	assertChanges(2)
	if got := count(t, s, `SELECT COUNT(*) FROM workflow_sources`); got != 0 {
		t.Fatalf("prune retained %d workflow sources", got)
	}
}
