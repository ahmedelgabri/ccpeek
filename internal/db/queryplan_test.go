package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// planFor returns the joined EXPLAIN QUERY PLAN rows for a query.
func planFor(t *testing.T, store *Store, query string, args ...any) string {
	t.Helper()
	rows, err := store.ReadDB().QueryContext(context.Background(),
		"EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

func planStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// The transcript reads message text out of search_docs, because messages
// has no text column. That join MUST be a seek on all three of
// (session_id, doc_type, seq): indexed on session_id alone, SQLite seeks
// the session and then scans every one of its docs once per message in the
// page, which is quadratic in session length — a 6000-message session took
// 2.5s to return a single 1000-message page, versus 6ms with the index.
//
// A plan assertion rather than a timing one: the cost only shows up on
// sessions bigger than a test wants to build, and the failure mode is a
// silently dropped index, which the plan names outright.
func TestTranscriptJoinSeeksItsIndex(t *testing.T) {
	plan := planFor(t, planStore(t), `
		SELECT m.seq, d.text_content
		FROM messages m
		LEFT JOIN search_docs d ON d.session_id = m.session_id
			AND d.doc_type = 'message' AND d.seq = m.seq
		WHERE m.session_id = ? AND m.seq >= ?
		ORDER BY m.seq LIMIT ?`, 1, 0, 1000)

	if !strings.Contains(plan, "idx_search_docs_msg") {
		t.Errorf("transcript join does not use idx_search_docs_msg:\n%s", plan)
	}
	// "SCAN d" (as opposed to "SEARCH d") is the quadratic shape.
	for line := range strings.SplitSeq(plan, "\n") {
		if strings.HasPrefix(line, "SCAN d") {
			t.Errorf("transcript scans search_docs instead of seeking it:\n%s", plan)
		}
	}
}

// Deleting a session's search docs is a session_id-only lookup. The
// composite index leads with session_id, so it serves this too — which is
// why idx_search_docs_session could be dropped rather than kept alongside.
func TestSearchDocDeleteBySessionStaysIndexed(t *testing.T) {
	plan := planFor(t, planStore(t),
		`DELETE FROM search_docs WHERE session_id = ?`, 1)
	if !strings.Contains(plan, "idx_search_docs_msg") {
		t.Errorf("delete-by-session lost its index:\n%s", plan)
	}
}

// The commands browser orders newest-first across the whole corpus and
// pages with LIMIT/OFFSET. Ordering on tc.started_at ALONE lets
// idx_tool_calls_kind (kind, started_at DESC) supply both the filter and
// the order, so the LIMIT short-circuits. The previous
// COALESCE(tc.started_at, se.created_at, ”) was an expression no index
// can serve, which forced a full materialize-and-sort of every shell call
// ever indexed before the LIMIT applied.
func TestCommandsListStopsAtTheLimit(t *testing.T) {
	plan := planFor(t, planStore(t), `
		SELECT tc.command, COALESCE(tc.started_at, ''),
		       a.slug, se.external_id, se.cwd
		FROM tool_calls tc
		JOIN sessions se ON se.id = tc.session_id
		JOIN agents a ON a.id = se.agent_id
		WHERE tc.kind = 'shell' AND tc.command <> ''
		ORDER BY tc.started_at DESC, tc.id DESC
		LIMIT ? OFFSET ?`, 100, 0)

	if !strings.Contains(plan, "idx_tool_calls_shell_cmd") {
		t.Errorf("commands list does not use idx_tool_calls_shell_cmd:\n%s", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE FOR ORDER BY") {
		t.Errorf("commands list sorts the whole result set before its LIMIT:\n%s", plan)
	}
}

// The Overview's recent-file-edits feed. Same shape as the commands list:
// the LIMIT must stop the scan, not trim a fully sorted result.
func TestRecentFileEditsStopsAtTheLimit(t *testing.T) {
	plan := planFor(t, planStore(t), `
		SELECT tc.file_path, tc.kind, a.slug, se.external_id,
		       COALESCE(tc.started_at, '')
		FROM tool_calls tc INDEXED BY `+IdxToolCallsRecentFiles+`
		JOIN sessions se ON se.id = tc.session_id
		JOIN agents a ON a.id = se.agent_id
		WHERE tc.kind IN ('file_write', 'file_edit') AND tc.file_path <> ''
		ORDER BY tc.started_at DESC LIMIT 120`)

	if !strings.Contains(plan, IdxToolCallsRecentFiles) {
		t.Errorf("recent-files feed does not use its partial index:\n%s", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE FOR ORDER BY") {
		t.Errorf("recent-files feed sorts everything before its LIMIT:\n%s", plan)
	}
}

// The link resolvers run twice per ingest pass and filter links by
// (relation, evidence). artifact_sessions holds a row per paste, shell
// snapshot, todo list and file-history link, so a scan here is a scan of
// the whole link table — on every watch-mode debounce.
func TestResolverReconcileSeeksItsLinks(t *testing.T) {
	plan := planFor(t, planStore(t), `
		SELECT ass.artifact_id, ass.session_id, ass.anchor_seq
		FROM artifact_sessions ass
		JOIN artifacts ar ON ar.id = ass.artifact_id
		WHERE ar.kind = ? AND ass.relation = ? AND ass.evidence = ?`,
		"plan", "produced_by", "content_ref")

	for line := range strings.SplitSeq(plan, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "SCAN ass") {
			t.Errorf("resolver reconcile scans the whole link table:\n%s", plan)
		}
	}
	if !strings.Contains(plan, "idx_artifact_sessions_resolver") {
		t.Errorf("resolver reconcile does not use its index:\n%s", plan)
	}
}

// Every full reparse restores usage ownership once per key the reparsed
// session owned. The ownership probe must seek messages by content id; when
// it drove from the agent's sessions instead, a parser-version bump over a
// real Claude archive took most of an hour.
func TestRestoreOwnerProbeSeeksContentID(t *testing.T) {
	plan := planFor(t, planStore(t), restoreOwnerSQL, 1, "msg", "req", 1, "msg", "req")
	if strings.Contains(plan, "sqlite_autoindex_sessions_1 (agent_id=?)") {
		t.Errorf("ownership probe scans the agent's sessions:\n%s", plan)
	}
	if n := strings.Count(plan, "idx_messages_content_id"); n != 2 {
		t.Errorf("idx_messages_content_id used %d times, want 2 (outer query and probe):\n%s", n, plan)
	}
}

func TestV28IndexesEngageOnHotQueries(t *testing.T) {
	store := planStore(t)
	cases := []struct {
		name  string
		query string
		args  []any
		want  string
	}{
		{
			name:  "UpdateToolCallResult uses partial external_id index",
			query: `UPDATE tool_calls SET result_status = ? WHERE session_id = ? AND external_id = ? AND external_id <> ''`,
			args:  []any{"ok", 1, "call-1"},
			want:  "idx_tool_calls_external",
		},
		{
			name:  "health imported session count uses partial origin index",
			query: `SELECT COUNT(*) FROM sessions WHERE origin = 'imported-v1'`,
			want:  "idx_sessions_origin_imported",
		},
		{
			name:  "incremental rollup dirty days uses rollup_session_days session index",
			query: `SELECT day FROM rollup_session_days WHERE session_id = ?`,
			args:  []any{1},
			want:  "idx_rollup_session_days_session",
		},
		{
			name:  "transcript tool chips range uses tool_calls(session_id, message_seq, seq)",
			query: `SELECT seq FROM tool_calls WHERE session_id = ? AND message_seq >= ? AND message_seq <= ? ORDER BY seq`,
			args:  []any{1, 0, 50},
			want:  "idx_tool_calls_msg_seq",
		},
		{
			name:  "history source cleanup uses history source index",
			query: `DELETE FROM history WHERE agent_id = ? AND source_path = ?`,
			args:  []any{1, "/tmp/history.jsonl"},
			want:  "idx_history_source",
		},
		{
			name:  "overview commands count uses partial shell command index",
			query: `SELECT COUNT(*) FROM tool_calls INDEXED BY ` + IdxToolCallsShellCmd + ` WHERE kind = 'shell' AND command <> ''`,
			want:  IdxToolCallsShellCmd,
		},
		{
			name:  "changes aggregate uses partial lines index",
			query: `SELECT SUM(lines_added), SUM(lines_removed) FROM tool_calls WHERE lines_added IS NOT NULL AND started_at >= ?`,
			args:  []any{"2026-01-01"},
			want:  "idx_tool_calls_lines",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := planFor(t, store, tc.query, tc.args...)
			if !strings.Contains(plan, tc.want) {
				t.Errorf("plan missing %s:\n%s", tc.want, plan)
			}
		})
	}
}

func TestV30CoveringAndSearchPlans(t *testing.T) {
	store := planStore(t)

	t.Run("hourly active sessions uses covering messages index", func(t *testing.T) {
		plan := planFor(t, store, `
			SELECT DISTINCT session_id FROM messages
			WHERE created_at >= ? AND created_at < ?`, "2026-01-01", "2026-01-08")
		if !strings.Contains(plan, "COVERING INDEX idx_messages_created_session") {
			t.Errorf("hourly active sessions not covered by idx_messages_created_session:\n%s", plan)
		}
	})

	t.Run("recent files scoped to a project drives from workspaces instead of global scan", func(t *testing.T) {
		plan := planFor(t, store, `
			SELECT tc.file_path, tc.kind, a.slug, se.external_id, COALESCE(tc.started_at, '')
			FROM tool_calls tc
			JOIN sessions se ON se.id = tc.session_id
			JOIN agents a ON a.id = se.agent_id
			WHERE tc.kind IN ('file_write', 'file_edit') AND tc.file_path <> ''
			  AND tc.session_id IN (
				SELECT sw.session_id FROM session_workspaces sw
				JOIN workspaces w ON w.id = sw.workspace_id
				WHERE w.canonical_path = ?
			  ) AND tc.result_status <> 'error'
			ORDER BY tc.started_at DESC LIMIT 120`, "/repo/demo")
		if strings.Contains(plan, IdxToolCallsRecentFiles) {
			t.Errorf("project-scoped recent files should not scan global %s:\n%s", IdxToolCallsRecentFiles, plan)
		}
		if !strings.Contains(plan, "workspaces") {
			t.Errorf("project-scoped recent files missing workspaces seek:\n%s", plan)
		}
	})

	t.Run("command search uses partial shell command index in order", func(t *testing.T) {
		plan := planFor(t, store, `
			SELECT tc.id, tc.started_at, tc.session_id, tc.message_seq, tc.seq, tc.command,
			       instr(lower(tc.command), lower(?1)) AS pos
			FROM tool_calls tc
			WHERE tc.kind = 'shell' AND tc.command <> '' AND instr(lower(tc.command), lower(?1)) > 0
			ORDER BY tc.started_at DESC, tc.id DESC LIMIT ?2`, "go test", 100)
		if !strings.Contains(plan, IdxToolCallsShellCmd) {
			t.Errorf("command search missing %s:\n%s", IdxToolCallsShellCmd, plan)
		}
		if strings.Contains(plan, "TEMP B-TREE FOR ORDER BY") {
			t.Errorf("command search should not sort in a temp B-tree:\n%s", plan)
		}
	})

	t.Run("file search uses partial file_path index", func(t *testing.T) {
		plan := planFor(t, store, `
			SELECT tc.id, tc.started_at, tc.session_id, tc.message_seq, tc.seq, tc.file_path,
			       instr(lower(tc.file_path), lower(?1)) AS pos
			FROM tool_calls tc
			WHERE tc.file_path <> '' AND instr(lower(tc.file_path), lower(?1)) > 0
			ORDER BY tc.started_at DESC, tc.id DESC LIMIT ?2`, "main.go", 100)
		if !strings.Contains(plan, "idx_tool_calls_file") {
			t.Errorf("file search missing idx_tool_calls_file:\n%s", plan)
		}
	})
}
