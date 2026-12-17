package secrets

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
)

// BenchmarkScanArtifacts measures the artifact pass over a corpus the size
// of a real first scan — 5000 artifacts of ~2 KiB, every one of them
// changed. Content is secret-free on purpose: the detector's regex cost is
// identical whatever the fetch strategy is, so keeping findings at zero
// leaves the fetch as the signal.
//
// This is what justified paging the content fetch. Measured on this
// machine, over three runs each: ~790ms paged vs ~1073ms when every worker
// issued its own SELECT, and the paged form allocates fewer bytes as well
// — the cursor is back-pressured by the worker limit, so it never holds
// more than one page's worth of rows in flight.
func BenchmarkScanArtifacts(b *testing.B) {
	const (
		artifacts    = 5000
		contentBytes = 2 << 10
	)
	ctx := context.Background()
	store, err := db.Open(ctx, filepath.Join(b.TempDir(), "v2.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()

	body := strings.Repeat("export PATH=/usr/bin:/bin\n", contentBytes/26+1)
	w, err := store.BeginWrite(ctx)
	if err != nil {
		b.Fatal(err)
	}
	for i := range artifacts {
		if _, err := w.UpsertArtifact(canon.Artifact{
			Agent: "claude-code", Kind: canon.ArtifactShellSnapshot,
			Name:    fmt.Sprintf("snapshot-%d.sh", i),
			Content: fmt.Sprintf("# artifact %d\n%s", i, body),
		}, fmt.Sprintf("h%d", i)); err != nil {
			b.Fatal(err)
		}
	}
	if err := w.Commit(); err != nil {
		b.Fatal(err)
	}

	sc, err := New(store)
	if err != nil {
		b.Fatal(err)
	}

	for b.Loop() {
		b.StopTimer()
		// Every iteration must scan the whole corpus, so forget the state
		// the previous one recorded.
		if _, err := store.DB().ExecContext(ctx, `DELETE FROM scan_state`); err != nil {
			b.Fatal(err)
		}
		state, err := sc.loadState(ctx)
		if err != nil {
			b.Fatal(err)
		}
		var report Report
		b.StartTimer()

		if err := sc.scanArtifacts(ctx, state, &report); err != nil {
			b.Fatal(err)
		}
		if report.ArtifactsScanned != artifacts {
			b.Fatalf("scanned %d artifacts, want %d", report.ArtifactsScanned, artifacts)
		}
	}
}

func BenchmarkScanSessions(b *testing.B) {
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
	const sessions = 64
	body := strings.Repeat("The handler validates request parameters and returns JSON payloads cleanly.\n", 8)
	for s := range sessions {
		id, err := w.UpsertSession(canon.Session{
			Agent: "claude-code", ExternalID: fmt.Sprintf("scan-s-%d", s),
		}, fmt.Sprintf("hash-%d", s))
		if err != nil {
			b.Fatal(err)
		}
		msgs := 20
		if s == 0 || s == 32 {
			msgs = 160 // simulate large sessions causing chunk barriers
		}
		for m := range msgs {
			inputJSON := fmt.Sprintf(`{"file_path":"/repo/pkg/file_%d.go","old_string":"alpha beta gamma","new_string":%q}`, m, body)
			content := fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":%q},{"type":"tool_use","id":"t%d","name":"Edit","input":%s}]}`, body, m, inputJSON)
			if err := w.WriteMessage(id, "claude-code", canon.Message{
				Seq:     m,
				Role:    canon.RoleAssistant,
				Text:    body,
				Content: []byte(content),
			}); err != nil {
				b.Fatal(err)
			}
			if err := w.InsertToolCall(id, canon.ToolCall{
				MessageSeq:    m,
				Seq:           m,
				ExternalID:    fmt.Sprintf("t%d", m),
				Name:          "Edit",
				Kind:          canon.ToolFileEdit,
				Input:         []byte(inputJSON),
				ResultStatus:  "ok",
				ResultExcerpt: "Updated file successfully.",
			}); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := w.Commit(); err != nil {
		b.Fatal(err)
	}

	sc, err := New(store)
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		if _, err := store.DB().ExecContext(ctx, `DELETE FROM scan_state; DELETE FROM scan_findings`); err != nil {
			b.Fatal(err)
		}
		state, err := sc.loadState(ctx)
		if err != nil {
			b.Fatal(err)
		}
		var report Report
		b.StartTimer()

		if _, err := sc.scanSessions(ctx, state, &report); err != nil {
			b.Fatal(err)
		}
		if report.SessionsScanned != sessions {
			b.Fatalf("scanned %d sessions, want %d", report.SessionsScanned, sessions)
		}
	}
}
