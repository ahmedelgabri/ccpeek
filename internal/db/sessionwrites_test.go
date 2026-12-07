package db

import (
	"context"
	"testing"
)

// TestSessionWritesCountEveryScannedWrite: the secret scanner saves a
// session's result only if session_writes did not move while it read the
// session. That is safe only if EVERY write to what it reads moves the
// counter, whatever code path makes it, and if a value never comes back.
func TestSessionWritesCountEveryScannedWrite(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	mustExec := func(q string) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	last := int64(-1)
	moved := func(what string, session int64) {
		t.Helper()
		var n int64
		if err := s.db.QueryRowContext(ctx,
			`SELECT COALESCE((SELECT n FROM session_writes WHERE session_id = ?), 0)`, session).Scan(&n); err != nil {
			t.Fatalf("reading session_writes: %v", err)
		}
		if n <= last {
			t.Errorf("%s: session_writes = %d, want more than %d", what, n, last)
		}
		last = n
	}

	mustExec(`INSERT INTO agents (id, slug) VALUES (1, 'claude-code')`)
	mustExec(`INSERT INTO sessions (id, agent_id, external_id) VALUES (10, 1, 'sess-a')`)
	mustExec(`INSERT INTO sessions (id, agent_id, external_id) VALUES (11, 1, 'sess-b')`)
	mustExec(`INSERT INTO messages (id, session_id, seq, role) VALUES (100, 10, 0, 'user')`)
	moved("message insert", 10)
	mustExec(`UPDATE messages SET content = '{"x":1}' WHERE id = 100`)
	moved("message update", 10)
	mustExec(`INSERT INTO tool_calls (id, session_id, seq, name) VALUES (200, 10, 0, 'Bash')`)
	moved("tool call insert", 10)
	mustExec(`UPDATE tool_calls SET result_content = 'out' WHERE id = 200`)
	moved("tool result update", 10)
	mustExec(`DELETE FROM tool_calls WHERE id = 200`)
	moved("tool call delete", 10)

	// A message moved to another session changes both.
	mustExec(`UPDATE messages SET session_id = 11 WHERE id = 100`)
	moved("message moved out", 10)
	var b int64
	if err := s.db.QueryRowContext(ctx, `SELECT n FROM session_writes WHERE session_id = 11`).Scan(&b); err != nil || b == 0 {
		t.Errorf("message moved in: session_writes for 11 = %d (err %v), want > 0", b, err)
	}
	mustExec(`UPDATE messages SET session_id = 10 WHERE id = 100`)
	moved("message moved back", 10)

	// Deleting the session cascades to its rows, and a new session that
	// reuses the id keeps counting up instead of starting over.
	mustExec(`DELETE FROM sessions WHERE id = 10`)
	moved("session delete", 10)
	mustExec(`INSERT INTO sessions (id, agent_id, external_id) VALUES (10, 1, 'sess-c')`)
	mustExec(`INSERT INTO messages (session_id, seq, role) VALUES (10, 0, 'user')`)
	moved("reused session id", 10)

	// A derived reset recreates the tables; the triggers must come back
	// with them, and the counter must not restart.
	if err := s.ResetDerived(ctx); err != nil {
		t.Fatalf("ResetDerived: %v", err)
	}
	mustExec(`INSERT INTO agents (id, slug) VALUES (1, 'claude-code')`)
	mustExec(`INSERT INTO sessions (id, agent_id, external_id) VALUES (10, 1, 'sess-a')`)
	mustExec(`INSERT INTO messages (session_id, seq, role) VALUES (10, 0, 'user')`)
	moved("insert after a derived reset", 10)
}
