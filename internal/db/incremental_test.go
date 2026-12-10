package db

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

type countingPricer struct{ calls int }

func (p *countingPricer) Lookup(string) (pricing.Rate, bool) {
	p.calls++
	return pricing.Rate{Input: 0.000001, Output: 0.00001}, true
}

func rollupSnapshot(t *testing.T, store *Store) string {
	t.Helper()
	var out []string
	for _, q := range []string{
		`SELECT * FROM rollup_usage_daily ORDER BY 1,2,3,4`,
		`SELECT * FROM rollup_session_days ORDER BY 1,2,3,4,5`,
		`SELECT * FROM rollup_effort_daily ORDER BY 1,2,3`,
		`SELECT * FROM session_rollups ORDER BY 1`,
	} {
		rows, err := store.DB().Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			values := make([]any, len(cols))
			dest := make([]any, len(cols))
			for i := range values {
				dest[i] = &values[i]
			}
			if err := rows.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprint(values))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return strings.Join(out, "\n")
}

func TestIncrementalRollupsMatchFullRebuild(t *testing.T) {
	ctx := context.Background()
	store, _ := openTemp(t)
	pricer := &countingPricer{}
	put := func(name, cwd string, day int, tokens int64) {
		t.Helper()
		w, err := store.BeginWrite(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Rollback()
		at := time.Date(2026, 7, day, 0, 0, 0, 0, time.UTC)
		id, err := w.UpsertSession(canon.Session{Agent: "claude-code", ExternalID: name, SourcePath: "/" + name, CWD: cwd, CreatedAt: at}, "hash")
		if err != nil {
			t.Fatal(err)
		}
		if err := w.ClearSessionChildren(id); err != nil {
			t.Fatal(err)
		}
		if err := w.InsertMessage(id, "claude-code", canon.Message{Seq: 0, Role: canon.RoleAssistant, Model: "model", CreatedAt: at, Usage: &canon.Usage{InputTokens: tokens, OutputTokens: 20}}); err != nil {
			t.Fatal(err)
		}
		if err := w.RecordSourceFile("/"+name, "claude-code", "hash", "", "", 1); err != nil {
			t.Fatal(err)
		}
		if err := w.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func() {
		t.Helper()
		if err := store.RefreshWorkspaces(ctx); err != nil {
			t.Fatal(err)
		}
		if err := store.RefreshRollups(ctx, pricer); err != nil {
			t.Fatal(err)
		}
	}
	equivalent := func() {
		t.Helper()
		incremental := rollupSnapshot(t, store)
		if err := store.RegenerateRollups(ctx, pricer); err != nil {
			t.Fatal(err)
		}
		full := rollupSnapshot(t, store)
		if full != incremental {
			t.Fatalf("incremental:\n%s\nfull:\n%s", incremental, full)
		}
	}
	put("a", "/first", 1, 100)
	put("b", "/second", 2, 200)
	put("c", "/third", 3, 300)
	refresh()
	equivalent()
	stableID := count(t, store, `SELECT id FROM workspaces WHERE canonical_path='/third'`)
	pricer.calls = 0
	put("a", "/renamed", 4, 400)
	refresh()
	if pricer.calls != 1 {
		t.Fatalf("repriced %d rows, want only the changed day", pricer.calls)
	}
	if id := count(t, store, `SELECT id FROM workspaces WHERE canonical_path='/third'`); id != stableID {
		t.Fatalf("workspace changed from %d to %d", stableID, id)
	}
	equivalent()
	// Keep another session on the old day to exercise deletion plus regrouping.
	put("d", "/second", 2, 500)
	refresh()
	equivalent()
	if _, err := store.PruneMissingSources(ctx, func(path string) bool { return path != "/b" }); err != nil {
		t.Fatal(err)
	}
	refresh()
	equivalent()
	if _, err := store.PruneMissingSources(ctx, func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	refresh()
	equivalent()
	if n := count(t, store, `SELECT COUNT(*) FROM rollup_usage_daily`); n != 0 {
		t.Fatalf("stale final rollups=%d", n)
	}
}

func TestIncrementalRollupsEffortNullMessageTimeAndToolCallDirty(t *testing.T) {
	ctx := context.Background()
	store, _ := openTemp(t)
	pricer := &countingPricer{}

	// Seed a session with a non-null session CreatedAt but a NULL message
	// CreatedAt (which rollup_effort_daily indexes under day='').
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Rollback()
	at := time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC)
	sessID, err := w.UpsertSession(canon.Session{
		Agent: "claude-code", ExternalID: "null-msg-ts", SourcePath: "/null-msg-ts", CreatedAt: at,
	}, "h1")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.InsertMessage(sessID, "claude-code", canon.Message{
		Seq: 0, Role: canon.RoleAssistant, Model: "model", Effort: "high",
		Usage: &canon.Usage{InputTokens: 100, OutputTokens: 20},
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordSourceFile("/null-msg-ts", "claude-code", "h1", "", "", 1); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshRollups(ctx, pricer); err != nil {
		t.Fatal(err)
	}
	if n := count(t, store, `SELECT COUNT(*) FROM rollup_effort_daily WHERE day = ''`); n != 1 {
		t.Fatalf("expected 1 day='' effort rollup row, got %d", n)
	}

	// Inserting a tool call on an existing session without touching the
	// session/messages must still dirty session_rollups.tool_calls.
	w2, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Rollback()
	if err := w2.InsertToolCall(sessID, canon.ToolCall{MessageSeq: 0, Seq: 0, Name: "Bash", Kind: canon.ToolShell}); err != nil {
		t.Fatal(err)
	}
	if err := w2.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshRollups(ctx, pricer); err != nil {
		t.Fatal(err)
	}
	if n := count(t, store, `SELECT tool_calls FROM session_rollups WHERE session_id = ?`, sessID); n != 1 {
		t.Fatalf("session_rollups.tool_calls = %d, want 1", n)
	}

	// Pruning the session must clear its stale day='' row in rollup_effort_daily
	// during incremental RefreshRollups.
	if _, err := store.PruneMissingSources(ctx, func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshRollups(ctx, pricer); err != nil {
		t.Fatal(err)
	}
	incremental := rollupSnapshot(t, store)
	if n := count(t, store, `SELECT COUNT(*) FROM rollup_effort_daily`); n != 0 {
		t.Fatalf("stale rollup_effort_daily rows after prune = %d", n)
	}
	if err := store.RegenerateRollups(ctx, pricer); err != nil {
		t.Fatal(err)
	}
	if full := rollupSnapshot(t, store); full != incremental {
		t.Fatalf("incremental:\n%s\nfull:\n%s", incremental, full)
	}
}
