package query

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/db"
)

func record(t *testing.T, store *db.Store, kinds ...string) {
	t.Helper()
	tx, err := store.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, kind := range kinds {
		if err := db.RecordChange(context.Background(), tx, kind); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func ids(f Feed) []int64 {
	out := []int64{}
	for _, c := range f.Changes {
		out = append(out, c.ID)
	}
	return out
}

func TestFeedPagesAndResets(t *testing.T) {
	ctx := context.Background()
	store, table := newStore(t)
	svc := New(store, table)
	record(t, store, db.ChangeAggregates, db.ChangeAggregates, db.ChangeScan, db.ChangeAggregates, db.ChangeScan)

	cases := []struct {
		name  string
		f     FeedFilter
		trim  bool
		want  []int64
		last  int64
		more  bool
		reset bool
	}{
		{name: "latest", f: FeedFilter{Latest: true, Limit: 2}, want: []int64{4, 5}, last: 5},
		{name: "first page", f: FeedFilter{After: 1, Limit: 2}, want: []int64{2, 3}, last: 3, more: true},
		{name: "last page", f: FeedFilter{After: 3, Limit: 2}, want: []int64{4, 5}, last: 5},
		{name: "caught up", f: FeedFilter{After: 5}, want: []int64{}, last: 5},
		{name: "cursor past the archive (replaced or restored)", f: FeedFilter{After: 9}, want: []int64{}, last: 5, reset: true},
		{name: "cursor just before the oldest retained", f: FeedFilter{After: 3}, trim: true, want: []int64{4, 5}, last: 5},
		{name: "cursor in the trimmed range", f: FeedFilter{After: 1}, trim: true, want: []int64{}, last: 5, reset: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.trim {
				if _, err := store.TrimChanges(ctx, 2); err != nil {
					t.Fatal(err)
				}
			}
			got, err := svc.Feed(ctx, c.f)
			if err != nil {
				t.Fatal(err)
			}
			if g := ids(got); len(g) != len(c.want) || (len(g) > 0 && (g[0] != c.want[0] || g[len(g)-1] != c.want[len(c.want)-1])) {
				t.Errorf("ids = %v, want %v", g, c.want)
			}
			if got.Last != c.last || got.More != c.more || got.Reset != c.reset {
				t.Errorf("last/more/reset = %d/%v/%v, want %d/%v/%v", got.Last, got.More, got.Reset, c.last, c.more, c.reset)
			}
		})
	}
}

// TestFollowSeesCommitsFromAnyWriter: a follower must see commits from
// this process's writer, from a separate ccpeek process (serve and tui
// share one archive), and must get a reset instead of a huge backlog.
func TestFollowSeesCommitsFromAnyWriter(t *testing.T) {
	if path := os.Getenv("CCPEEK_TEST_FEED_PATH"); path != "" {
		store, err := db.Open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		record(t, store, db.ChangeScan)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(t.TempDir(), "v2.db")
	store, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := New(store, nil)
	head, err := svc.FeedHead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	batches := make(chan Feed, 16)
	done := make(chan error, 1)
	go func() {
		done <- svc.Follow(ctx, head, func(f Feed) error {
			batches <- f
			return nil
		})
	}()
	next := func(what string) Feed {
		t.Helper()
		select {
		case f := <-batches:
			return f
		case err := <-done:
			t.Fatalf("%s: Follow ended: %v", what, err)
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no batch within 5s", what)
		}
		return Feed{}
	}

	child := exec.Command(os.Args[0], "-test.run=^TestFollowSeesCommitsFromAnyWriter$")
	child.Env = append(os.Environ(), "CCPEEK_TEST_FEED_PATH="+path)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	if f := next("other process"); len(f.Changes) != 1 || f.Changes[0].Kind != db.ChangeScan {
		t.Fatalf("batch after the other process's commit = %+v, want one scan change", f)
	}

	record(t, store, db.ChangeAggregates)
	if f := next("same process"); len(f.Changes) != 1 || f.Changes[0].Kind != db.ChangeAggregates {
		t.Fatalf("batch after this process's commit = %+v, want one aggregates change", f)
	}

	backlog := make([]string, FollowBatchLimit+1)
	for i := range backlog {
		backlog[i] = db.ChangeAggregates
	}
	record(t, store, backlog...)
	f := next("backlog")
	if !f.Reset || len(f.Changes) != 0 || f.Last != int64(2+len(backlog)) {
		t.Fatalf("batch after a %d-change commit = reset %v, %d changes, last %d; want a reset to %d",
			len(backlog), f.Reset, len(f.Changes), f.Last, 2+len(backlog))
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Follow after cancel: %v", err)
	}
}
