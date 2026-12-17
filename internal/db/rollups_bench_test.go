package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// Seeds a corpus shaped like a real one: many sessions, several days,
// a couple of models.
func seedBig(t *testing.B, s *Store, sessions, msgsPerSession int) {
	ctx := context.Background()
	w, err := s.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	models := []string{"claude-sonnet-5", "claude-haiku-4-5"}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range sessions {
		id, err := w.UpsertSession(canon.Session{
			Agent: "claude-code", ExternalID: fmt.Sprintf("s%d", i),
			CWD: fmt.Sprintf("/home/u/p%d", i%50),
		}, "h")
		if err != nil {
			t.Fatal(err)
		}
		for j := range msgsPerSession {
			if err := w.InsertMessage(id, "claude-code", canon.Message{
				Seq: j, Role: canon.RoleAssistant, Model: models[j%len(models)],
				CreatedAt: base.AddDate(0, 0, i%30).Add(time.Duration(j) * time.Minute),
				Usage:     &canon.Usage{InputTokens: 100, OutputTokens: 20},
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := s.RegenerateWorkspaces(ctx); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkRefreshRollupsOneSession(b *testing.B) {
	ctx := context.Background()
	s, err := Open(ctx, b.TempDir()+"/v2.db")
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	seedBig(b, s, 4000, 25)
	table := stubPricer{"claude-sonnet-5": {Input: 1e-6, Output: 1e-5}}
	if err := s.RegenerateRollups(ctx, table); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		w, err := s.BeginWrite(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if err := w.markSessionDirty(1); err != nil {
			b.Fatal(err)
		}
		if err := w.Commit(); err != nil {
			b.Fatal(err)
		}
		if err := s.RefreshRollups(ctx, table); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRegenerateRollups(b *testing.B) {
	ctx := context.Background()
	s, err := Open(ctx, b.TempDir()+"/v2.db")
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	seedBig(b, s, 4000, 25) // 100k usage rows, 4k sessions, 30 days, 2 models

	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message_usage`).Scan(&n); err != nil {
		b.Fatal(err)
	}
	b.Logf("corpus: %d usage rows", n)

	table := stubPricer{"claude-sonnet-5": {Input: 1e-6, Output: 1e-5}}
	b.ResetTimer()
	for b.Loop() {
		if err := s.RegenerateRollups(ctx, table); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	var days, daily int
	s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rollup_session_days`).Scan(&days)
	s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rollup_usage_daily`).Scan(&daily)
	b.Logf("wrote %d session-day rows, %d daily rows", days, daily)
}

func BenchmarkRegenerateRollupsRealPricing(b *testing.B) {
	ctx := context.Background()
	s, err := Open(ctx, b.TempDir()+"/v2.db")
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()

	table, err := pricing.Embedded()
	if err != nil {
		b.Fatal(err)
	}
	w, err := s.BeginWrite(ctx)
	if err != nil {
		b.Fatal(err)
	}
	models := []string{"claude-sonnet-4-5-20250929", "claude-opus-4-5-20251101", "claude-haiku-4-5-20251001"}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 2000 {
		id, err := w.UpsertSession(canon.Session{
			Agent: "claude-code", ExternalID: fmt.Sprintf("rp-%d", i),
			CWD: fmt.Sprintf("/home/u/p%d", i%40),
		}, "h")
		if err != nil {
			b.Fatal(err)
		}
		for j := range 25 {
			if err := w.InsertMessage(id, "claude-code", canon.Message{
				Seq: j, Role: canon.RoleAssistant, Model: models[j%len(models)],
				CreatedAt: base.AddDate(0, 0, i%30).Add(time.Duration(j) * time.Minute),
				Usage: &canon.Usage{
					InputTokens: 1200, OutputTokens: 300,
					CacheReadTokens: 8000, CacheWriteTokens: 500,
				},
			}); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := w.Commit(); err != nil {
		b.Fatal(err)
	}
	if err := s.RegenerateWorkspaces(ctx); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := s.RegenerateRollups(ctx, table); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRefreshRollupsActiveDay(b *testing.B) {
	ctx := context.Background()
	s, err := Open(ctx, b.TempDir()+"/v2.db")
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()

	table, err := pricing.Embedded()
	if err != nil {
		b.Fatal(err)
	}
	w, err := s.BeginWrite(ctx)
	if err != nil {
		b.Fatal(err)
	}
	day := time.Date(2026, 2, 15, 8, 0, 0, 0, time.UTC)
	// 100 sessions all on the SAME active day (50 msgs each = 5,000 rows on today).
	for i := range 100 {
		id, err := w.UpsertSession(canon.Session{
			Agent: "claude-code", ExternalID: fmt.Sprintf("today-%d", i),
			CWD: fmt.Sprintf("/home/u/p%d", i%10),
		}, "h")
		if err != nil {
			b.Fatal(err)
		}
		for j := range 50 {
			if err := w.InsertMessage(id, "claude-code", canon.Message{
				Seq: j, Role: canon.RoleAssistant, Model: "claude-sonnet-4-5-20250929",
				CreatedAt: day.Add(time.Duration(j) * time.Minute),
				Usage: &canon.Usage{
					InputTokens: 1200, OutputTokens: 300,
					CacheReadTokens: 8000, CacheWriteTokens: 500,
				},
			}); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := w.Commit(); err != nil {
		b.Fatal(err)
	}
	if err := s.RegenerateWorkspaces(ctx); err != nil {
		b.Fatal(err)
	}
	if err := s.RegenerateRollups(ctx, table); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		w, err := s.BeginWrite(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if err := w.markSessionDirty(1); err != nil {
			b.Fatal(err)
		}
		if err := w.Commit(); err != nil {
			b.Fatal(err)
		}
		if err := s.RefreshRollups(ctx, table); err != nil {
			b.Fatal(err)
		}
	}
}
