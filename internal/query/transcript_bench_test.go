package query

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// BenchmarkTranscriptPage measures one page of a long session's transcript
// — what the SPA fetches on every transcript mount and again for each page
// it scrolls into, and what `ccpeek query transcript` and the MCP
// transcript tool return.
//
// Message text lives in search_docs (messages has no text column), so the
// query LEFT JOINs it on (session_id, doc_type, seq). Without an index
// covering all three, SQLite seeks by session_id alone and then scans
// every one of the session's docs for EVERY message in the page — cost
// quadratic in session length. idx_search_docs_msg is what makes the join
// a seek.
func BenchmarkTranscriptPage(b *testing.B) {
	const messages = 6000
	ctx := context.Background()
	store, err := db.Open(ctx, filepath.Join(b.TempDir(), "v2.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()

	w, err := store.BeginWrite(ctx)
	if err != nil {
		b.Fatal(err)
	}
	sessID, err := w.UpsertSession(canon.Session{
		Agent: "claude-code", ExternalID: "bench-session",
	}, "h")
	if err != nil {
		b.Fatal(err)
	}
	for i := range messages {
		text := fmt.Sprintf("message %d: refactor the handler and explain the tradeoffs", i)
		if err := w.InsertMessage(sessID, "claude-code", canon.Message{
			Seq: i, Role: canon.RoleUser, Text: text,
			Content: []byte(`{"role":"user"}`),
		}); err != nil {
			b.Fatal(err)
		}
		if err := w.InsertSearchDoc(sessID, 0, "message", i, "", text); err != nil {
			b.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		b.Fatal(err)
	}

	svc := New(store, nil)
	b.ResetTimer()
	for b.Loop() {
		page, err := svc.Transcript(ctx, "claude-code", "bench-session",
			TranscriptOptions{Limit: 1000})
		if err != nil {
			b.Fatal(err)
		}
		if len(page) != 1000 {
			b.Fatalf("page = %d messages, want 1000", len(page))
		}
		if page[0].Text == "" {
			b.Fatal("transcript text did not come back")
		}
	}
}

func seedSessionsBench(b *testing.B, sessions, msgsPerSession int) (*db.Store, *pricing.Table) {
	b.Helper()
	ctx := context.Background()
	store, err := db.Open(ctx, filepath.Join(b.TempDir(), "v2.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { store.Close() })
	table, err := pricing.Embedded()
	if err != nil {
		b.Fatal(err)
	}
	w, err := store.BeginWrite(ctx)
	if err != nil {
		b.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	efforts := []string{"low", "medium", "high", ""}
	for i := range sessions {
		ts := base.AddDate(0, 0, i%30)
		id, err := w.UpsertSession(canon.Session{
			Agent: "claude-code", ExternalID: fmt.Sprintf("s%d", i),
			Title: fmt.Sprintf("Session %d", i), CreatedAt: ts, ModifiedAt: ts.Add(time.Hour),
		}, "h")
		if err != nil {
			b.Fatal(err)
		}
		for j := range msgsPerSession {
			if err := w.InsertMessage(id, "claude-code", canon.Message{
				Seq: j, Role: canon.RoleAssistant, Model: "claude-sonnet-4-5-20250929",
				Effort:    efforts[j%len(efforts)],
				CreatedAt: ts.Add(time.Duration(j) * time.Minute),
				Usage:     &canon.Usage{InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 5000},
			}); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := w.Commit(); err != nil {
		b.Fatal(err)
	}
	if err := store.RegenerateRollups(ctx, table); err != nil {
		b.Fatal(err)
	}
	return store, table
}

func BenchmarkSessionsPage(b *testing.B) {
	store, table := seedSessionsBench(b, 200, 100) // 20k usage rows across 200 sessions
	svc := New(store, table)
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		rows, err := svc.Sessions(ctx, SessionsFilter{Limit: 100})
		if err != nil || len(rows) != 100 {
			b.Fatalf("Sessions: len=%d err=%v", len(rows), err)
		}
	}
}

func BenchmarkEffort(b *testing.B) {
	store, table := seedSessionsBench(b, 200, 100) // 20k usage rows
	svc := New(store, table)
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		rows, err := svc.Effort(ctx, EffortFilter{GroupBy: "day"})
		if err != nil || len(rows) == 0 {
			b.Fatalf("Effort: len=%d err=%v", len(rows), err)
		}
	}
}
