package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"
)

// Change kinds recorded in the changes table — the archive's change feed.
// Every surface that shows live data follows it: the SSE endpoint,
// `ccpeek query feed --follow`, and the TUI.
const (
	// ChangeSessionTail: only the session's transcript from from_seq
	// onward changed (new messages, or late tool results and usage on
	// recent ones). Everything before from_seq is as it was.
	ChangeSessionTail = "session.tail"
	// ChangeSessionUpdate: anything else about the session may have
	// changed — a full reparse, metadata, relations, artifact links.
	ChangeSessionUpdate = "session.update"
	// ChangeSessionRemove: the session is gone from the archive.
	ChangeSessionRemove = "session.remove"
	// ChangeAggregates: cross-session data (rollups, usage owners,
	// resolved links) was regenerated.
	ChangeAggregates = "aggregates"
	// ChangeScan: secret findings or their ignore state changed.
	ChangeScan = "scan"
	// ChangePricing: the archive's price table changed, so any cost may
	// differ. Processes reload their prices; clients refetch everything.
	ChangePricing = "pricing"
)

// ChangeRetention is how many change rows the feed keeps. A follower
// further behind than this gets a reset (a full refetch), never a gap.
const ChangeRetention = 10000

// changesSchema is neither derived nor user state: it is a feed. It must
// survive ResetDerived, because AUTOINCREMENT ids restarting from 1 would
// make every follower's cursor point past the end.
const changesSchema = `
CREATE TABLE IF NOT EXISTS changes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	at TEXT NOT NULL,
	kind TEXT NOT NULL,
	agent TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	from_seq INTEGER,
	to_seq INTEGER
);
`

// Execer is satisfied by *sql.DB and *sql.Tx, so a change can join the
// transaction that made it.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// RecordChange appends one cross-session change (aggregates, scan). Pass
// the transaction that wrote the data, so readers never see one without
// the other.
func RecordChange(ctx context.Context, ex Execer, kind string) error {
	_, err := ex.ExecContext(ctx, `INSERT INTO changes(at,kind) VALUES (?,?)`, changeTime(), kind)
	if err != nil {
		return fmt.Errorf("recording %s change: %w", kind, err)
	}
	return nil
}

// TrimChanges keeps the newest keep rows. Ids are AUTOINCREMENT, so a
// trimmed id is never handed out again and old cursors stay detectable.
func (s *Store) TrimChanges(ctx context.Context, keep int) (int, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM changes WHERE id <= (SELECT MAX(id) FROM changes) - ?`, keep)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func changeTime() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// sessionChange accumulates what one transaction did to one session. The
// natural key is captured when the session is first touched, because a
// removal deletes the row before Commit can look it up.
type sessionChange struct {
	agent, externalID string
	update            bool
	hasSeq            bool
	fromSeq, toSeq    int
}

func (w *Writer) seedSessionChange(id int64, agent, externalID string) {
	if _, ok := w.changes[id]; ok {
		return
	}
	if w.changes == nil {
		w.changes = make(map[int64]*sessionChange)
	}
	w.changes[id] = &sessionChange{agent: agent, externalID: externalID}
}

func (w *Writer) trackSession(id int64) (*sessionChange, error) {
	if c, ok := w.changes[id]; ok {
		return c, nil
	}
	c := &sessionChange{}
	err := w.tx.QueryRowContext(w.ctx,
		`SELECT a.slug, s.external_id FROM sessions s JOIN agents a ON a.id = s.agent_id WHERE s.id = ?`,
		id).Scan(&c.agent, &c.externalID)
	if err != nil {
		return nil, fmt.Errorf("tracking session %d: %w", id, err)
	}
	if w.changes == nil {
		w.changes = make(map[int64]*sessionChange)
	}
	w.changes[id] = c
	return c, nil
}

// noteSessionUpdate records a change that is not confined to the
// transcript tail.
func (w *Writer) noteSessionUpdate(id int64) error {
	c, err := w.trackSession(id)
	if err != nil {
		return err
	}
	c.update = true
	return nil
}

// noteSessionSeq records that the message at seq changed or appeared.
func (w *Writer) noteSessionSeq(id int64, seq int) error {
	c, err := w.trackSession(id)
	if err != nil {
		return err
	}
	if !c.hasSeq || seq < c.fromSeq {
		c.fromSeq = seq
	}
	if !c.hasSeq || seq > c.toSeq {
		c.toSeq = seq
	}
	c.hasSeq = true
	return nil
}

// recordSessionChanges writes one row per touched session, in id order so
// the feed is deterministic. It runs inside the commit, so a rollback
// leaves no change behind.
func (w *Writer) recordSessionChanges() error {
	if len(w.changes) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(w.changes))
	for id := range w.changes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	stExists, err := w.prepare(&w.stmtCheckSessExists, `SELECT EXISTS(SELECT 1 FROM sessions WHERE id = ?)`)
	if err != nil {
		return err
	}
	stIns, err := w.prepare(&w.stmtInsertChange, `INSERT INTO changes(at,kind,agent,external_id,from_seq,to_seq) VALUES (?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	at := changeTime()
	for _, id := range ids {
		c := w.changes[id]
		var exists bool
		if err := stExists.QueryRowContext(w.ctx, id).Scan(&exists); err != nil {
			return err
		}
		kind, from, to := ChangeSessionUpdate, any(nil), any(nil)
		switch {
		case !exists:
			kind = ChangeSessionRemove
		case !c.update && c.hasSeq:
			kind, from, to = ChangeSessionTail, c.fromSeq, c.toSeq
		}
		if _, err := stIns.ExecContext(w.ctx,
			at, kind, c.agent, c.externalID, from, to); err != nil {
			return fmt.Errorf("recording session change: %w", err)
		}
	}
	return nil
}
