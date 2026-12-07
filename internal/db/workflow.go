package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

const workflowSchema = `
CREATE TABLE IF NOT EXISTS workflow_sources (
 id INTEGER PRIMARY KEY,
 agent_id INTEGER NOT NULL REFERENCES agents(id),
 source_path TEXT NOT NULL,
 root_path TEXT NOT NULL,
 parent_session_external_id TEXT NOT NULL,
 run_id TEXT NOT NULL,
 kind TEXT NOT NULL,
 attempt_id TEXT NOT NULL DEFAULT '',
 partial INTEGER NOT NULL DEFAULT 0,
 indexed_at TEXT NOT NULL,
 content_hash TEXT NOT NULL,
 UNIQUE(agent_id, source_path)
);
CREATE INDEX IF NOT EXISTS idx_workflow_sources_run ON workflow_sources(agent_id, root_path, parent_session_external_id, run_id);
CREATE INDEX IF NOT EXISTS idx_workflow_sources_path ON workflow_sources(source_path);
CREATE TABLE IF NOT EXISTS workflow_records (
 source_id INTEGER NOT NULL REFERENCES workflow_sources(id) ON DELETE CASCADE,
 ordinal INTEGER NOT NULL,
 kind TEXT NOT NULL,
 line INTEGER NOT NULL DEFAULT 0,
 byte_offset INTEGER NOT NULL DEFAULT 0,
 attempt_id TEXT NOT NULL DEFAULT '',
 call_key TEXT NOT NULL DEFAULT '',
 phase_title TEXT NOT NULL DEFAULT '',
 phase_index INTEGER,
 label TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT '',
 model TEXT NOT NULL DEFAULT '',
 transcript_external_id TEXT NOT NULL DEFAULT '',
 raw_json TEXT NOT NULL,
 PRIMARY KEY(source_id, ordinal)
);
CREATE INDEX IF NOT EXISTS idx_workflow_records_attempt ON workflow_records(attempt_id, source_id);
`

// WriteWorkflowSource stores one bounded native observation in the caller's
// source transaction. Complete observations replace their own records. Partial
// observations only add previously unseen ordinals, preserving prior evidence
// at ambiguous positions until a complete parse can reconcile the source.
// Parent and transcript IDs deliberately do not require existing session rows.
func (w *Writer) WriteWorkflowSource(source canon.WorkflowSource, contentHash string) error {
	if source.Agent == "" || source.SourcePath == "" || source.RootPath == "" || source.ParentSessionExternalID == "" || source.RunID == "" {
		return fmt.Errorf("workflow source missing identity")
	}
	switch source.Kind {
	case "snapshot", "journal", "metadata":
	default:
		return fmt.Errorf("unsupported workflow source kind %q", source.Kind)
	}
	seen := make(map[int]bool, len(source.Records))
	for _, record := range source.Records {
		if record.Ordinal < 0 || record.Line < 0 || record.Offset < 0 || record.Kind == "" || seen[record.Ordinal] || !json.Valid(record.Raw) {
			return fmt.Errorf("invalid workflow record at ordinal %d", record.Ordinal)
		}
		seen[record.Ordinal] = true
	}
	agentID, err := w.EnsureAgent(source.Agent)
	if err != nil {
		return err
	}
	// Coordinates cannot drift on partial reads: their identity comes from the
	// path. Valid source replacements update evidence, never other owners.
	var sourceID int64
	err = w.tx.QueryRowContext(w.ctx, `
	 INSERT INTO workflow_sources(agent_id,source_path,root_path,parent_session_external_id,run_id,kind,attempt_id,partial,indexed_at,content_hash)
	 VALUES(?,?,?,?,?,?,?,?,?,?)
	 ON CONFLICT(agent_id,source_path) DO UPDATE SET
	 root_path=excluded.root_path,parent_session_external_id=excluded.parent_session_external_id,
	 run_id=excluded.run_id,kind=excluded.kind,attempt_id=excluded.attempt_id,
	 partial=excluded.partial,indexed_at=excluded.indexed_at,content_hash=excluded.content_hash
	 RETURNING id`, agentID, source.SourcePath, source.RootPath, source.ParentSessionExternalID,
		source.RunID, source.Kind, source.AttemptID, source.Partial, time.Now().UTC().Format(time.RFC3339Nano), contentHash).Scan(&sourceID)
	if err != nil {
		return fmt.Errorf("writing workflow source: %w", err)
	}
	// Journals are append-only natively. A complete observation that ends
	// before the stored history (truncate-rewrite window, or a replaced
	// shorter file) is not proof the earlier occurrences never happened:
	// treat it as partial so archived evidence survives, and flag the
	// source until a later observation covers the stored range again.
	// This detects extent only (ordinals are journal line numbers): a
	// rewrite reaching the stored extent with different content at
	// existing lines still replaces them as a complete observation.
	partial := source.Partial
	if !partial && source.Kind == "journal" {
		var storedMax sql.NullInt64
		if err := w.tx.QueryRowContext(w.ctx,
			`SELECT MAX(ordinal) FROM workflow_records WHERE source_id=?`, sourceID).Scan(&storedMax); err != nil {
			return fmt.Errorf("reading workflow journal extent: %w", err)
		}
		observedMax := -1
		for _, record := range source.Records {
			observedMax = max(observedMax, record.Ordinal)
		}
		if storedMax.Valid && int64(observedMax) < storedMax.Int64 {
			partial = true
			if _, err := w.tx.ExecContext(w.ctx, `UPDATE workflow_sources SET partial=1 WHERE id=?`, sourceID); err != nil {
				return fmt.Errorf("flagging shrunk workflow journal: %w", err)
			}
		}
	}
	if !partial {
		if _, err := w.tx.ExecContext(w.ctx, `DELETE FROM workflow_records WHERE source_id=?`, sourceID); err != nil {
			return fmt.Errorf("clearing workflow records: %w", err)
		}
	}
	stmt, err := w.tx.PrepareContext(w.ctx, `INSERT INTO workflow_records
	 (source_id,ordinal,kind,line,byte_offset,attempt_id,call_key,phase_title,phase_index,label,status,model,transcript_external_id,raw_json)
	 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(source_id,ordinal) DO NOTHING`)
	if err != nil {
		return fmt.Errorf("preparing workflow records: %w", err)
	}
	defer stmt.Close()
	for _, record := range source.Records {
		if _, err := stmt.ExecContext(w.ctx, sourceID, record.Ordinal, record.Kind, record.Line, record.Offset,
			record.AttemptID, record.CallKey, record.PhaseTitle, record.PhaseIndex, record.Label, record.Status,
			record.Model, record.TranscriptID, string(record.Raw)); err != nil {
			return fmt.Errorf("writing workflow record %d: %w", record.Ordinal, err)
		}
	}
	// Workflow evidence can arrive before its parent transcript. Address the
	// parent by natural key so followers refresh without creating a session.
	_, err = w.tx.ExecContext(w.ctx,
		`INSERT INTO changes(at,kind,agent,external_id) VALUES (?,?,?,?)`,
		changeTime(), ChangeSessionUpdate, source.Agent, source.ParentSessionExternalID)
	if err != nil {
		return fmt.Errorf("recording workflow change: %w", err)
	}
	return nil
}
