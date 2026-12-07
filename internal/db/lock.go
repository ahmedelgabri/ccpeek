package db

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// heldLockKey marks a context as holding the lock file at path. Keyed by
// path, so holding one lock never hides another.
type heldLockKey struct{ path string }

// LockMaintenance serializes complete maintenance passes across processes.
// The returned context allows nested operations on the same archive to reuse
// the lock. It must not escape to a concurrently running maintenance task.
func (s *Store) LockMaintenance(ctx context.Context) (context.Context, func(), error) {
	if s.path == "" || s.path == ":memory:" {
		return ctx, func() {}, nil
	}
	return lockPath(ctx, s.path)
}

// LockScan serializes secret scans across processes. It is separate from
// LockMaintenance so a scan never makes indexing wait: the scanner
// tolerates concurrent writes on its own (see secrets.Scanner.Run).
func (s *Store) LockScan(ctx context.Context) (context.Context, func(), error) {
	if s.path == "" || s.path == ":memory:" {
		return ctx, func() {}, nil
	}
	return lockPath(ctx, s.path+".scan")
}

func lockPath(ctx context.Context, path string) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	path, err := canonicalPath(path)
	if err != nil {
		return ctx, nil, err
	}
	if ctx.Value(heldLockKey{path}) != nil {
		return ctx, func() {}, nil
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return ctx, nil, fmt.Errorf("opening maintenance lock: %w", err)
	}
	timer := time.NewTicker(50 * time.Millisecond)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			f.Close()
			return ctx, nil, err
		}
		acquired, err := tryFileLock(f)
		if err != nil {
			f.Close()
			return ctx, nil, err
		}
		if acquired {
			return context.WithValue(ctx, heldLockKey{path}, true), func() { unlockFile(f); f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return ctx, nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// canonicalPath resolves symlinks, so two spellings of one archive share
// one lock file.
func canonicalPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	} else if parent, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		path = filepath.Join(parent, filepath.Base(path))
	}
	return path, nil
}

// TryWatchLease claims the right to run the archive's watch loop. Only
// one process should re-index on file changes: serve, tui and mcp each
// used to run their own loop over the same archive, doing the same work
// several times. ok=false means another process holds the lease; that
// process's commits still reach this one through the change feed. The
// operating system drops the lock when its holder exits, so a crashed
// indexer never leaves a stale lease.
func (s *Store) TryWatchLease() (release func(), ok bool, err error) {
	if s.path == "" || s.path == ":memory:" {
		return func() {}, true, nil
	}
	path, err := canonicalPath(s.path)
	if err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path+".watch.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("opening watch lease: %w", err)
	}
	ok, err = tryFileLock(f)
	if err != nil || !ok {
		f.Close()
		return nil, false, err
	}
	return func() { unlockFile(f); f.Close() }, true, nil
}
