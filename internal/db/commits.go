package db

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"
)

// CommitPollInterval is how often the commit watcher checks the archive.
// One PRAGMA on an idle connection: negligible, and well under the time a
// person needs to notice a new message.
const CommitPollInterval = 250 * time.Millisecond

// commitWatcher detects commits to the archive from ANY connection — this
// process's writer or another ccpeek process — with PRAGMA data_version,
// which changes whenever another connection commits. data_version is per
// connection, so the watcher owns one dedicated connection for its whole
// life; followers never pin one from the read pool, which holds only four.
type commitWatcher struct {
	mu     sync.Mutex
	subs   map[chan struct{}]bool
	cancel context.CancelFunc
	done   chan struct{}
}

// SubscribeCommits returns a channel that receives a value after the
// archive changes, and a function to stop the subscription. Signals
// coalesce: a slow subscriber sees one pending signal, never a queue. The
// first subscriber starts the watcher.
func (s *Store) SubscribeCommits() (<-chan struct{}, func(), error) {
	if s.path == "" || s.path == ":memory:" {
		return nil, nil, fmt.Errorf("commit watching needs a file-backed archive")
	}
	w := &s.commits
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cancel == nil {
		// The baseline is read HERE, before the first subscriber returns.
		// Reading it in the goroutine left a window: a commit landing
		// before that read became part of the baseline and was never
		// signalled, while the follower had already caught up and waited.
		db, err := sql.Open("sqlite", s.readDSN)
		if err != nil {
			return nil, nil, fmt.Errorf("opening commit watcher: %w", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		// A pinned connection: database/sql may otherwise close and reopen
		// it, and a new connection starts a new data_version sequence.
		conn, err := db.Conn(ctx)
		if err != nil {
			cancel()
			db.Close()
			return nil, nil, fmt.Errorf("opening commit watcher: %w", err)
		}
		var baseline int64
		if err := conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&baseline); err != nil {
			cancel()
			conn.Close()
			db.Close()
			return nil, nil, fmt.Errorf("starting commit watcher: %w", err)
		}
		w.cancel, w.done = cancel, make(chan struct{})
		w.subs = make(map[chan struct{}]bool)
		go w.run(ctx, db, conn, baseline)
	}
	ch := make(chan struct{}, 1)
	w.subs[ch] = true
	return ch, func() {
		w.mu.Lock()
		delete(w.subs, ch)
		w.mu.Unlock()
	}, nil
}

func (w *commitWatcher) run(ctx context.Context, db *sql.DB, c *sql.Conn, last int64) {
	defer close(w.done)
	defer db.Close()
	defer c.Close()
	tick := time.NewTicker(CommitPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var v int64
		if err := c.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&v); err != nil {
			// Transient (a busy checkpoint, say): try again next tick.
			continue
		}
		if v == last {
			continue
		}
		last = v
		w.mu.Lock()
		for ch := range w.subs {
			select {
			case ch <- struct{}{}:
			default: // already signalled
			}
		}
		w.mu.Unlock()
	}
}

func (w *commitWatcher) stop() {
	w.mu.Lock()
	cancel, done := w.cancel, w.done
	w.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}
