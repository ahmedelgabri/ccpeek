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
	write(batch, true)
	if count("workflow_records") != 2 {
		t.Fatal("complete empty journal failed to reconcile only its owner")
	}
	if _, err := s.PruneMissingSources(ctx, func(path string) bool { return path == batch.SourcePath }); err != nil {
		t.Fatal(err)
	}
	if count("workflow_records") != 0 || count("workflow_sources") != 1 {
		t.Fatal("explicit prune did not cascade")
	}
}

func TestWorkflowMigrationFrom24(t *testing.T) {
	s, path := openTemp(t)
	for _, q := range []string{
		`DROP TABLE workflow_records`, `DROP TABLE workflow_sources`,
		`UPDATE meta SET value='24' WHERE key='schema_version'`,
		`INSERT INTO user_annotations(entity_type,natural_key,kind,value_json,created_at) VALUES('session','claude-code/parent','note','{}','2026-01-01')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, table := range []string{"workflow_sources", "workflow_records", "user_annotations"} {
		var count int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if table == "user_annotations" && count != 1 {
			t.Fatal("migration lost annotation")
		}
	}
	version, err := s.readVersion(context.Background())
	if err != nil || version != 25 {
		t.Fatalf("version=%d err=%v", version, err)
	}
}
