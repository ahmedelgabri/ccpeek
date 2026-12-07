package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/claude"
)

// TestWatchSharedFollowsThenTakesOver: while another holder has the
// watch lease this runner must not index; once the holder lets go it
// takes over and catches up on what changed in between.
func TestWatchSharedFollowsThenTakesOver(t *testing.T) {
	saved := watchLeaseRetry
	watchLeaseRetry = 50 * time.Millisecond
	t.Cleanup(func() { watchLeaseRetry = saved })

	runner, store := newRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tmp := t.TempDir()
	copyDir(t, fixturePath(t, "claude-code"), filepath.Join(tmp, "claude-code"))
	opts := fixtureOptions(t)
	opts.ConfigRoots[claude.Slug] = []string{filepath.Join(tmp, "claude-code")}
	if _, err := runner.Run(ctx, opts); err != nil {
		t.Fatal(err)
	}

	// The other indexer. flock conflicts between two opens of the lock
	// file even inside one process, exactly as between two processes.
	release, ok, err := store.TryWatchLease()
	if err != nil || !ok {
		t.Fatalf("taking the lease: ok=%v err=%v", ok, err)
	}
	roles := make(chan bool, 4)
	done := make(chan error, 1)
	go func() {
		done <- runner.WatchShared(ctx, opts, 20*time.Millisecond, func(indexing bool) { roles <- indexing })
	}()
	if indexing := <-roles; indexing {
		t.Fatal("indexed while another process held the lease")
	}

	target := filepath.Join(tmp, "claude-code", "projects", "-home-u-demo-api",
		"11111111-aaaa-bbbb-cccc-111111111111.jsonl")
	f, err := os.OpenFile(target, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"parentUuid":"u-105","isSidechain":false,"cwd":"/home/u/demo/api","sessionId":"11111111-aaaa-bbbb-cccc-111111111111","gitBranch":"main","type":"user","message":{"role":"user","content":"while following"},"uuid":"u-follow","timestamp":"2026-07-01T15:00:00.000Z"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	head := queryInt(t, store, `SELECT COALESCE(MAX(id), 0) FROM changes`)
	time.Sleep(10 * watchLeaseRetry)
	if n := queryInt(t, store, `SELECT COUNT(*) FROM changes WHERE id > ?`, head); n != 0 {
		t.Fatalf("follower wrote %d changes; only the lease holder may index", n)
	}

	release()
	select {
	case indexing := <-roles:
		if !indexing {
			t.Fatal("role after the holder let go = following, want indexing")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never took over after the holder let go")
	}
	deadline := time.Now().Add(5 * time.Second)
	for queryInt(t, store, `SELECT COUNT(*) FROM messages WHERE external_id = 'u-follow'`) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("takeover did not catch up on the change made while following")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Like Watch, an error after cancellation is the cancellation itself;
	// callers ignore it once ctx is done.
	cancel()
	<-done
}
