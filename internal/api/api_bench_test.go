package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
	"github.com/ahmedelgabri/ccpeek/internal/query"
)

func BenchmarkAPITranscriptTimelineHTTP(b *testing.B) {
	ctx := context.Background()
	store, err := db.Open(ctx, filepath.Join(b.TempDir(), "v2.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	table, err := pricing.Embedded()
	if err != nil {
		b.Fatal(err)
	}
	w, err := store.BeginWrite(ctx)
	if err != nil {
		b.Fatal(err)
	}
	id, err := w.UpsertSession(canon.Session{
		Agent: "claude-code", ExternalID: "bench-http",
		CreatedAt: time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC),
	}, "h")
	if err != nil {
		b.Fatal(err)
	}
	prose := "Here is the **plan** for refactoring:\n\n```go\nfunc foo(x int) int { return x + 1 }\n```\n\n- Step 1: benchmark\n- Step 2: optimize\n"
	for i := range 200 {
		content := fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":%q},{"type":"tool_use","id":"t%d","name":"Edit","input":{"file_path":"a.go"}},{"type":"text","text":%q}]}`,
			prose, i, "Done with edit "+fmt.Sprint(i)+".")
		if err := w.WriteMessage(id, "claude-code", canon.Message{
			Seq:     i,
			Role:    canon.RoleAssistant,
			Text:    prose + "\nDone with edit " + fmt.Sprint(i) + ".",
			Content: []byte(content),
		}); err != nil {
			b.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		b.Fatal(err)
	}

	h := Handler(query.New(store, table), Deps{})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/claude-code/bench-http/transcript?limit=1000&timeline=true&thinking=true", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "plan") {
			b.Fatalf("code=%d len=%d", rec.Code, rec.Body.Len())
		}
	}
}

func BenchmarkAPIStatsCachedHTTP(b *testing.B) {
	ctx := context.Background()
	store, err := db.Open(ctx, filepath.Join(b.TempDir(), "v2.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	table, err := pricing.Embedded()
	if err != nil {
		b.Fatal(err)
	}
	w, err := store.BeginWrite(ctx)
	if err != nil {
		b.Fatal(err)
	}
	for s := range 50 {
		id, err := w.UpsertSession(canon.Session{
			Agent: "claude-code", ExternalID: fmt.Sprintf("stats-%d", s),
			CWD:       fmt.Sprintf("/repo/p%d", s%5),
			CreatedAt: time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC),
		}, fmt.Sprintf("h%d", s))
		if err != nil {
			b.Fatal(err)
		}
		for m := range 20 {
			if err := w.WriteMessage(id, "claude-code", canon.Message{
				Seq: m, Role: canon.RoleAssistant, Model: "claude-sonnet-4-5-20250929",
				CreatedAt: time.Date(2026, 2, 1, 10, m, 0, 0, time.UTC),
				Text:      "reply", Content: []byte(`{"role":"assistant"}`),
				Usage: &canon.Usage{InputTokens: 500, OutputTokens: 100},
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

	h := Handler(query.New(store, table), Deps{})
	// Warm the cache once.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/stats", nil))
	if rec.Code != http.StatusOK {
		b.Fatalf("warm status=%d", rec.Code)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/stats", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("code=%d", rec.Code)
		}
	}
}
