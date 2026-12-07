package secrets

import (
	"context"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
)

// The scan runs while ingest writes. These tests write in the gap between
// the scanner reading a session and saving its result, and check that no
// secret is lost.

const lateToken = "xoxb-5550001112" + "22-3334445556" + "66-TGF0ZVNlY3JldEluVGhlR2Fw"

func appendSessionMessage(t *testing.T, store *db.Store, external string, seq int, text string) {
	t.Helper()
	ctx := context.Background()
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Rollback()
	id, err := w.AdvanceSession(canon.Session{Agent: "claude-code", ExternalID: external}, external+"-"+text)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.InsertMessage(id, "claude-code", canon.Message{
		Seq: seq, Role: canon.RoleUser, Content: []byte(`{"role":"user","content":"` + text + `"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
}

func findingLines(findings []Finding, session string) map[int]bool {
	out := map[int]bool{}
	for _, f := range findings {
		if f.NaturalKey == "message/claude-code/"+session {
			out[f.Line] = true
		}
	}
	return out
}

func metaValue(t *testing.T, store *db.Store, key string) string {
	t.Helper()
	v, _, err := store.GetMeta(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestScanRetriesASessionChangedWhileScanned: a message rewritten after
// the scanner read it, with nothing else about the session changing (its
// content hash and the change feed stay put). Saving the stale result
// would mark the new text as scanned for good.
func TestScanRetriesASessionChangedWhileScanned(t *testing.T) {
	store := seedStore(t)
	ctx := context.Background()
	sc, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sc.Run(ctx); err != nil {
		t.Fatal(err)
	}
	appendSessionMessage(t, store, "sess-leak", 5, "nothing here yet")

	sc.beforeSave = func(string) {
		sc.beforeSave = nil
		// Ingest must not wait for the scan.
		lockCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, unlock, err := store.LockMaintenance(lockCtx)
		if err != nil {
			t.Errorf("maintenance lock during a scan: %v", err)
		} else {
			unlock()
		}
		if _, err := store.DB().Exec(`UPDATE messages SET content = ? WHERE seq = 5`,
			`{"role":"user","content":"now with `+lateToken+`"}`); err != nil {
			t.Error(err)
		}
	}
	findings, report, err := sc.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.SessionsRetried != 1 {
		t.Errorf("report = %+v, want the session retried", report)
	}
	if findingLines(findings, "sess-leak")[5] {
		t.Fatalf("the rewritten message was reported before it was scanned")
	}
	if metaValue(t, store, "scan_incomplete") != "1" {
		t.Errorf("scan_incomplete after a retried session = %q, want 1 (a scan is still pending)", metaValue(t, store, "scan_incomplete"))
	}

	findings, report, err = sc.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.SessionsRetried != 0 || !findingLines(findings, "sess-leak")[5] {
		t.Fatalf("report = %+v, lines = %v: want the rewritten message's secret found on the next pass", report, findingLines(findings, "sess-leak"))
	}
	if metaValue(t, store, "scan_incomplete") != "0" {
		t.Errorf("scan_incomplete after a clean pass = %q, want 0", metaValue(t, store, "scan_incomplete"))
	}
}

// TestScanKeepsTheTailOfARetriedSession: a session grew (secret at seq 5)
// and grows again (seq 6) while it is scanned. The next pass must start at
// 5, not at the newer change.
func TestScanKeepsTheTailOfARetriedSession(t *testing.T) {
	store := seedStore(t)
	ctx := context.Background()
	sc, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sc.Run(ctx); err != nil {
		t.Fatal(err)
	}
	appendSessionMessage(t, store, "sess-leak", 5, "token "+lateToken)
	sc.beforeSave = func(string) {
		sc.beforeSave = nil
		appendSessionMessage(t, store, "sess-leak", 6, "nothing secret")
	}
	if _, report, err := sc.Run(ctx); err != nil || report.SessionsRetried != 1 {
		t.Fatalf("report = %+v (err %v), want the session retried", report, err)
	}
	findings, report, err := sc.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !findingLines(findings, "sess-leak")[5] {
		t.Fatalf("report = %+v, lines = %v: the secret at seq 5 was lost", report, findingLines(findings, "sess-leak"))
	}
}

// TestScanLeavesALaterChangePending: a session that was unchanged when the
// scan listed sessions gets a new message during the scan. The scan must
// not record itself as covering that write.
func TestScanLeavesALaterChangePending(t *testing.T) {
	store := seedStore(t)
	ctx := context.Background()
	w, err := store.BeginWrite(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := w.UpsertSession(canon.Session{Agent: "claude-code", ExternalID: "sess-other"}, "o")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.InsertMessage(other, "claude-code", canon.Message{Seq: 0, Role: canon.RoleUser, Content: []byte(`{"role":"user","content":"hi"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	sc, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sc.Run(ctx); err != nil {
		t.Fatal(err)
	}
	appendSessionMessage(t, store, "sess-leak", 5, "nothing here")
	sc.beforeSave = func(string) {
		sc.beforeSave = nil
		appendSessionMessage(t, store, "sess-other", 1, "token "+lateToken)
	}
	if _, _, err := sc.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if scanned, archive := metaValue(t, store, "scan_generation"), metaValue(t, store, "archive_generation"); scanned == archive {
		t.Fatalf("scan_generation = archive_generation = %s after a write the scan never read; the scan would look up to date", archive)
	}
	findings, _, err := sc.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !findingLines(findings, "sess-other")[1] {
		t.Fatalf("the secret written during the earlier scan was not found")
	}
}
