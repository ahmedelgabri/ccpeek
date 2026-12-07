package db

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

func feed(t *testing.T, store *Store) string {
	t.Helper()
	rows, err := store.DB().Query(`SELECT id, kind, agent, external_id, COALESCE(from_seq,-1), COALESCE(to_seq,-1) FROM changes ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id int64
		var kind, agent, ext string
		var from, to int
		if err := rows.Scan(&id, &kind, &agent, &ext, &from, &to); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d %s %s/%s %d..%d", id, kind, agent, ext, from, to))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

// TestChangesDescribeEachTransaction walks one session through the
// writes the pipeline makes — full parse, tail parse, failed parse,
// removal — and checks the feed says exactly what each one did.
func TestChangesDescribeEachTransaction(t *testing.T) {
	ctx := context.Background()
	store, _ := openTemp(t)
	sess := canon.Session{Agent: "claude-code", ExternalID: "s1", SourcePath: "/s1.jsonl"}
	write := func(fn func(w *Writer, id int64) error, commit bool) {
		t.Helper()
		w, err := store.BeginWrite(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Rollback()
		id, _ := w.sessionID(sess.Agent, sess.ExternalID)
		if err := fn(w, id); err != nil {
			t.Fatal(err)
		}
		if commit {
			if err := w.Commit(); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Full parse: three messages, a tool call on seq 1 still waiting for
	// its result.
	write(func(w *Writer, _ int64) error {
		id, err := w.UpsertSession(sess, "h1")
		if err != nil {
			return err
		}
		if err := w.ClearSessionChildren(id); err != nil {
			return err
		}
		for seq := 0; seq < 3; seq++ {
			if err := w.WriteMessage(id, sess.Agent, canon.Message{Seq: seq, Role: canon.RoleAssistant, Kind: canon.KindMessage, Text: "m"}); err != nil {
				return err
			}
		}
		return w.InsertToolCall(id, canon.ToolCall{MessageSeq: 1, Seq: 0, ExternalID: "call-1", Name: "Bash"})
	}, true)

	// Tail parse: two new messages, and the result for the call on seq 1.
	// The changed range must start at seq 1, not at the first new seq.
	write(func(w *Writer, _ int64) error {
		id, err := w.AdvanceSession(sess, "h2")
		if err != nil {
			return err
		}
		for seq := 3; seq < 5; seq++ {
			if err := w.WriteMessage(id, sess.Agent, canon.Message{Seq: seq, Role: canon.RoleUser, Kind: canon.KindMessage, Text: "m"}); err != nil {
				return err
			}
		}
		return w.UpdateToolCallResult(id, canon.ToolResult{CallExternalID: "call-1", Status: "ok"})
	}, true)

	// A parse that fails rolls back and must leave no change behind.
	write(func(w *Writer, id int64) error {
		return w.WriteMessage(id, sess.Agent, canon.Message{Seq: 5, Role: canon.RoleUser, Kind: canon.KindMessage, Text: "m"})
	}, false)

	// The source no longer contains the session.
	write(func(w *Writer, _ int64) error {
		return w.ReconcileSource(sess.Agent, sess.SourcePath, map[int64]bool{}, map[int64]bool{})
	}, true)

	want := strings.Join([]string{
		"1 session.update claude-code/s1 -1..-1",
		"2 session.tail claude-code/s1 1..4",
		"3 session.remove claude-code/s1 -1..-1",
	}, "\n")
	if got := feed(t, store); got != want {
		t.Errorf("feed:\n%s\nwant:\n%s", got, want)
	}
}

func TestTrimChangesNeverReusesIDs(t *testing.T) {
	ctx := context.Background()
	store, _ := openTemp(t)
	for range 5 {
		if err := RecordChange(ctx, store.DB(), ChangeAggregates); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := store.TrimChanges(ctx, 2); err != nil || n != 3 {
		t.Fatalf("trimmed %d (err %v), want 3", n, err)
	}
	if err := RecordChange(ctx, store.DB(), ChangeScan); err != nil {
		t.Fatal(err)
	}
	want := "4 aggregates / -1..-1\n5 aggregates / -1..-1\n6 scan / -1..-1"
	if got := feed(t, store); got != want {
		t.Errorf("feed:\n%s\nwant:\n%s", got, want)
	}
}

// TestV25AddsTheChangeFeed upgrades an archive from before the feed and
// checks its sessions survive and new writes reach the feed.
func TestV25AddsTheChangeFeed(t *testing.T) {
	ctx := context.Background()
	store, path := openTemp(t)
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.UpsertSession(canon.Session{Agent: "pi", ExternalID: "kept", SourcePath: "/pi/kept.jsonl"}, "h"); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP TABLE changes`, `UPDATE meta SET value='24' WHERE key='schema_version'`} {
		if _, err := store.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()

	store, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if n := count(t, store, `SELECT COUNT(*) FROM sessions WHERE external_id = 'kept'`); n != 1 {
		t.Fatal("migration lost a session")
	}
	if err := RecordChange(ctx, store.DB(), ChangeAggregates); err != nil {
		t.Fatalf("feed unusable after migration: %v", err)
	}
}

// TestCommitRightAfterSubscribingIsSignalled: a follower catches up, then
// waits for a signal. A commit landing between subscribing and the
// watcher's first data_version read must still be signalled, or the
// follower waits for the NEXT commit.
func TestCommitRightAfterSubscribingIsSignalled(t *testing.T) {
	store, _ := openTemp(t)
	commits, stop, err := store.SubscribeCommits()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := RecordChange(context.Background(), store.DB(), ChangeScan); err != nil {
		t.Fatal(err)
	}
	select {
	case <-commits:
	case <-time.After(5 * CommitPollInterval):
		t.Fatal("commit made right after subscribing was never signalled")
	}
}
