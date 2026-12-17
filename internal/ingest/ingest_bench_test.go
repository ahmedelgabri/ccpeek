package ingest_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/claude"
	"github.com/ahmedelgabri/ccpeek/internal/adapters/opencode"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
	_ "modernc.org/sqlite"
)

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func seedClaudeCorpus(b *testing.B, sessions, turnsPerSession, plans int) string {
	b.Helper()
	root := b.TempDir()
	projDir := filepath.Join(root, "projects", "-home-u-bench")
	plansDir := filepath.Join(root, "plans")
	todosDir := filepath.Join(root, "todos")
	for _, d := range []string{projDir, plansDir, todosDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			b.Fatal(err)
		}
	}
	largeFile := strings.Repeat("func handler(w http.ResponseWriter, r *http.Request) { /* payload */ }\n", 120)
	for s := range sessions {
		sid := fmt.Sprintf("11111111-2222-4333-8444-%012d", s)
		var sb strings.Builder
		for i := range turnsPerSession {
			ts := fmt.Sprintf("2026-07-%02dT%02d:%02d:%02dZ", (s%28)+1, i%24, (i*3)%60, (i*7)%60)
			fmt.Fprintf(&sb, `{"type":"user","uuid":"u%d","timestamp":%q,"cwd":"/home/u/bench","gitBranch":"main","sessionId":%q,"message":{"role":"user","content":%s}}`+"\n",
				i, ts, sid, mustJSON(fmt.Sprintf("Refactor module %d in session %d", i, s)))
			toolName := "Edit"
			toolInput := fmt.Sprintf(`{"file_path":"/home/u/bench/mod_%d.go","old_string":"old %d","new_string":"new %d"}`, i, i, i)
			if i%5 == 0 {
				toolName = "Write"
				toolInput = fmt.Sprintf(`{"file_path":"/home/u/bench/gen_%d.go","content":%s}`, i, mustJSON(largeFile))
			}
			fmt.Fprintf(&sb, `{"type":"assistant","uuid":"a%d","parentUuid":"u%d","timestamp":%q,"cwd":"/home/u/bench","requestId":"req_%d_%d","sessionId":%q,"message":{"role":"assistant","id":"msg_%d_%d","model":"claude-sonnet-4-5-20250929","usage":{"input_tokens":1200,"output_tokens":340,"cache_read_input_tokens":8000,"cache_creation_input_tokens":150},"content":[{"type":"text","text":%s},{"type":"tool_use","id":"toolu_%d_%d","name":%q,"input":%s}]}}`+"\n",
				i, i, ts, s, i, sid, s, i, mustJSON(fmt.Sprintf("Updating module %d with clean helpers.", i)), s, i, toolName, toolInput)
			fmt.Fprintf(&sb, `{"type":"user","uuid":"r%d","parentUuid":"a%d","timestamp":%q,"sessionId":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_%d_%d","content":"ok"}]}}`+"\n",
				i, i, ts, sid, s, i)
		}
		if err := os.WriteFile(filepath.Join(projDir, sid+".jsonl"), []byte(sb.String()), 0o644); err != nil {
			b.Fatal(err)
		}
		if s < plans {
			if err := os.WriteFile(filepath.Join(plansDir, fmt.Sprintf("plan-%d.md", s)),
				[]byte(fmt.Sprintf("# Plan %d\n\nRefactor modules cleanly.\n", s)), 0o644); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(todosDir, sid+"-agent-1.json"),
				[]byte(`[{"content":"implement changes","status":"completed"}]`), 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}
	return root
}

func BenchmarkIngestCold(b *testing.B) {
	ctx := context.Background()
	table, err := pricing.Embedded()
	if err != nil {
		b.Fatal(err)
	}
	root := seedClaudeCorpus(b, 60, 25, 40)

	b.ReportAllocs()
	b.ResetTimer()
	var lastDBSize int64
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		dbPath := filepath.Join(b.TempDir(), "v2.db")
		store, err := db.Open(ctx, dbPath)
		if err != nil {
			b.Fatal(err)
		}
		runner := ingest.New(store, table, claude.New())
		opts := ingest.Options{
			ConfigRoots: map[canon.AgentSlug][]string{claude.Slug: {root}},
		}
		b.StartTimer()

		rep, err := runner.Run(ctx, opts)
		b.StopTimer()
		if err != nil {
			store.Close()
			b.Fatal(err)
		}
		if rep.Sessions != 60 {
			store.Close()
			b.Fatalf("sessions = %d, want 60", rep.Sessions)
		}
		_, _ = store.DB().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
		store.Close()
		if fi, err := os.Stat(dbPath); err == nil {
			lastDBSize = fi.Size()
		}
	}
	b.ReportMetric(float64(lastDBSize), "db-bytes/op")
}

func BenchmarkIngestOpenCodeIncremental(b *testing.B) {
	ctx := context.Background()
	table, err := pricing.Embedded()
	if err != nil {
		b.Fatal(err)
	}
	ocRoot := b.TempDir()
	ocDBPath := filepath.Join(ocRoot, "opencode.db")
	ocDB, err := sql.Open("sqlite", ocDBPath)
	if err != nil {
		b.Fatal(err)
	}
	defer ocDB.Close()

	_, err = ocDB.ExecContext(ctx, `
		CREATE TABLE session (id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_created INTEGER, time_updated INTEGER, parent_id TEXT);
		CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, data TEXT);
		CREATE TABLE part (id TEXT PRIMARY KEY, message_id TEXT, session_id TEXT, data TEXT);
	`)
	if err != nil {
		b.Fatal(err)
	}
	tx, err := ocDB.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	for s := range 80 {
		sid := fmt.Sprintf("oc-sess-%04d", s)
		if _, err := tx.ExecContext(ctx, `INSERT INTO session VALUES (?, ?, '/repo/app', 1770000000000, 1770000100000, '')`, sid, fmt.Sprintf("Session %d", s)); err != nil {
			b.Fatal(err)
		}
		for m := range 20 {
			mid := fmt.Sprintf("%s-m%03d", sid, m)
			msgData := fmt.Sprintf(`{"id":%q,"sessionID":%q,"role":"assistant","providerID":"anthropic","modelID":"claude-sonnet-4-5-20250929","time":{"created":%d},"tokens":{"input":800,"output":200,"cache":{"read":4000,"write":100}}}`, mid, sid, 1770000000000+m*1000)
			if _, err := tx.ExecContext(ctx, `INSERT INTO message VALUES (?, ?, ?)`, mid, sid, msgData); err != nil {
				b.Fatal(err)
			}
			partData := fmt.Sprintf(`{"type":"text","text":"OpenCode response %d for session %d with detailed explanation."}`, m, s)
			if _, err := tx.ExecContext(ctx, `INSERT INTO part VALUES (?, ?, ?, ?)`, mid+"-p0", mid, sid, partData); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}

	storePath := filepath.Join(b.TempDir(), "v2.db")
	store, err := db.Open(ctx, storePath)
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()

	runner := ingest.New(store, table, opencode.New())
	opts := ingest.Options{
		ConfigRoots: map[canon.AgentSlug][]string{opencode.Slug: {ocRoot}},
	}
	if _, err := runner.Run(ctx, opts); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	step := 0
	for b.Loop() {
		b.StopTimer()
		step++
		mid := fmt.Sprintf("oc-sess-0000-inc-%d", step)
		ts := 1770000200000 + step*1000
		msgData := fmt.Sprintf(`{"id":%q,"sessionID":"oc-sess-0000","role":"assistant","providerID":"anthropic","modelID":"claude-sonnet-4-5-20250929","time":{"created":%d},"tokens":{"input":900,"output":250,"cache":{"read":4500,"write":100}}}`, mid, ts)
		if _, err := ocDB.ExecContext(ctx, `INSERT INTO message VALUES (?, 'oc-sess-0000', ?)`, mid, msgData); err != nil {
			b.Fatal(err)
		}
		if _, err := ocDB.ExecContext(ctx, `INSERT INTO part VALUES (?, ?, 'oc-sess-0000', '{"type":"text","text":"incremental reply"}')`, mid+"-p0", mid); err != nil {
			b.Fatal(err)
		}
		if _, err := ocDB.ExecContext(ctx, `UPDATE session SET time_updated = ? WHERE id = 'oc-sess-0000'`, ts); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()

		if _, err := runner.Run(ctx, opts); err != nil {
			b.Fatal(err)
		}
	}
}
