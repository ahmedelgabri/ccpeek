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

func seedQueryCorpus(b *testing.B) (*db.Store, *Service) {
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
	agents := []canon.AgentSlug{"claude-code", "codex", "pi", "opencode"}
	base := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	for i := range 200 {
		ag := agents[i%len(agents)]
		ts := base.AddDate(0, 0, i%30)
		id, err := w.UpsertSession(canon.Session{
			Agent:      ag,
			ExternalID: fmt.Sprintf("sess-%d", i),
			Title:      fmt.Sprintf("Implement feature %d in router", i),
			CWD:        fmt.Sprintf("/home/u/repo-%d", i%10),
			CreatedAt:  ts,
			ModifiedAt: ts.Add(30 * time.Minute),
		}, fmt.Sprintf("h%d", i))
		if err != nil {
			b.Fatal(err)
		}
		for j := range 40 {
			at := ts.Add(time.Duration(j) * time.Minute)
			text := fmt.Sprintf("Step %d: inspect router handler and update performance benchmark %d", j, i)
			content := fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":%q},{"type":"tool_use","id":"call_%d_%d","name":"Bash","input":{"command":"go test ./internal/query"}}]}`, text, i, j)
			if err := w.WriteMessage(id, ag, canon.Message{
				Seq:       j,
				Role:      canon.RoleAssistant,
				Model:     "claude-sonnet-4-5-20250929",
				CreatedAt: at,
				Text:      text,
				Content:   []byte(content),
				Usage:     &canon.Usage{InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 4000},
			}); err != nil {
				b.Fatal(err)
			}
			kind := canon.ToolShell
			cmd := fmt.Sprintf("go test -run TestRouter%d ./internal/query", j)
			fp := ""
			if j%2 == 1 {
				kind = canon.ToolFileEdit
				cmd = ""
				fp = fmt.Sprintf("/home/u/repo-%d/internal/handler_%d.go", i%10, j)
			}
			if err := w.InsertToolCall(id, canon.ToolCall{
				MessageSeq: j,
				Seq:        j,
				ExternalID: fmt.Sprintf("call_%d_%d", i, j),
				Name:       "Bash",
				Kind:       kind,
				Command:    cmd,
				FilePath:   fp,
				StartedAt:  at,
			}); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := w.Commit(); err != nil {
		b.Fatal(err)
	}
	if err := store.RegenerateWorkspaces(ctx); err != nil {
		b.Fatal(err)
	}
	if err := store.RegenerateRollups(ctx, table); err != nil {
		b.Fatal(err)
	}
	return store, New(store, table)
}

func BenchmarkStats(b *testing.B) {
	_, svc := seedQueryCorpus(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		st, err := svc.Stats(ctx)
		if err != nil || st.Sessions == 0 {
			b.Fatalf("Stats: err=%v sessions=%d", err, st.Sessions)
		}
	}
}

func BenchmarkFind(b *testing.B) {
	_, svc := seedQueryCorpus(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := svc.Find(ctx, "router", SearchFilter{})
		if err != nil || len(res.Hits) == 0 {
			b.Fatalf("Find: err=%v hits=%d", err, len(res.Hits))
		}
	}
}

func BenchmarkTranscriptTimeline(b *testing.B) {
	_, svc := seedQueryCorpus(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		msgs, err := svc.Transcript(ctx, "claude-code", "sess-0", TranscriptOptions{
			Limit:    1000,
			Timeline: true,
			Thinking: true,
		})
		if err != nil || len(msgs) == 0 {
			b.Fatalf("Transcript: err=%v len=%d", err, len(msgs))
		}
	}
}

func BenchmarkUsageCostTimelineWaterfall(b *testing.B) {
	_, svc := seedQueryCorpus(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		agents, err := svc.Usage(ctx, UsageFilter{GroupBy: "agent"})
		if err != nil {
			b.Fatal(err)
		}
		for _, a := range agents {
			if _, err := svc.Usage(ctx, UsageFilter{GroupBy: "day", Agent: a.Group}); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkUsageDayAgentSingleQuery(b *testing.B) {
	_, svc := seedQueryCorpus(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rows, err := svc.Usage(ctx, UsageFilter{GroupBy: "day-agent"})
		if err != nil || len(rows) == 0 {
			b.Fatalf("Usage(day-agent): err=%v len=%d", err, len(rows))
		}
	}
}
