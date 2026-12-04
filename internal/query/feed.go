package query

import (
	"context"
	"database/sql"
	"fmt"
)

// FeedLimit bounds one page of the change feed.
var FeedLimit = Limit{Default: 100, Max: 1000}

// FollowBatchLimit is the most changes Follow hands over one by one. A
// bigger backlog (first index, rebuild, v1 import) arrives as a reset: a
// follower refetching what it shows is cheaper than replaying thousands
// of per-session changes.
const FollowBatchLimit = 500

// FeedChange is one entry of the archive's change feed. Session kinds
// name the session by its natural key; session.tail also carries the
// changed transcript range.
type FeedChange struct {
	ID      int64  `json:"id"`
	At      string `json:"at"`
	Kind    string `json:"kind"`
	Agent   string `json:"agent,omitempty"`
	Session string `json:"session,omitempty"`
	FromSeq *int   `json:"from_seq,omitempty"`
	ToSeq   *int   `json:"to_seq,omitempty"`
}

// Feed is one page of the change feed.
type Feed struct {
	Changes []FeedChange `json:"changes"`
	// Last is the cursor to pass as After for the next page.
	Last int64 `json:"last"`
	// More says changes exist after Last.
	More bool `json:"more"`
	// Reset says changes after the requested cursor are no longer
	// retained (or the archive was replaced). Refetch whatever you show,
	// then continue from Last.
	Reset bool `json:"reset"`
}

// FeedFilter selects a page. After is a cursor (a change id); with
// Latest, After is ignored and the page holds the newest changes.
type FeedFilter struct {
	After  int64
	Latest bool
	Limit  int
}

// Feed reads one page of the change feed, oldest first.
func (s *Service) Feed(ctx context.Context, f FeedFilter) (Feed, error) {
	if err := FeedLimit.apply(&f.Limit); err != nil {
		return Feed{}, err
	}
	if f.After < 0 {
		return Feed{}, badRequest(fmt.Sprintf("after=%d (want a change id, 0 or greater)", f.After))
	}
	tx, err := s.store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Feed{}, err
	}
	defer tx.Rollback()

	// The AUTOINCREMENT sequence, not MAX(id): it is the newest id ever
	// handed out even when trimming left the table empty.
	var head, oldest int64
	if err := tx.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'changes'), 0),
		COALESCE((SELECT MIN(id) FROM changes), 0)`).Scan(&head, &oldest); err != nil {
		return Feed{}, err
	}
	out := Feed{Changes: []FeedChange{}, Last: f.After}
	var rows *sql.Rows
	switch {
	case f.Latest:
		out.Last = head
		rows, err = tx.QueryContext(ctx, `SELECT * FROM (
			SELECT id, at, kind, agent, external_id, from_seq, to_seq FROM changes
			ORDER BY id DESC LIMIT ?) ORDER BY id`, f.Limit)
	case f.After > head || (oldest > 0 && f.After < oldest-1) || (oldest == 0 && f.After < head):
		out.Last, out.Reset = head, true
		return out, nil
	default:
		rows, err = tx.QueryContext(ctx, `
			SELECT id, at, kind, agent, external_id, from_seq, to_seq FROM changes
			WHERE id > ? ORDER BY id LIMIT ?`, f.After, f.Limit+1)
	}
	if err != nil {
		return Feed{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var c FeedChange
		var from, to sql.NullInt64
		if err := rows.Scan(&c.ID, &c.At, &c.Kind, &c.Agent, &c.Session, &from, &to); err != nil {
			return Feed{}, err
		}
		if from.Valid && to.Valid {
			fromSeq, toSeq := int(from.Int64), int(to.Int64)
			c.FromSeq, c.ToSeq = &fromSeq, &toSeq
		}
		if len(out.Changes) == f.Limit {
			out.More = true
			break
		}
		out.Changes = append(out.Changes, c)
		if !f.Latest {
			out.Last = c.ID
		}
	}
	return out, rows.Err()
}

// FeedHead is the cursor a new follower starts from: everything already
// in the archive counts as seen.
func (s *Service) FeedHead(ctx context.Context) (int64, error) {
	f, err := s.Feed(ctx, FeedFilter{Latest: true, Limit: 1})
	return f.Last, err
}

// Follow calls fn with every change committed after the cursor after,
// from this process or any other, until ctx ends or fn fails. A backlog
// above FollowBatchLimit, or a cursor the feed no longer covers, arrives
// as a Reset batch carrying the new cursor.
func (s *Service) Follow(ctx context.Context, after int64, fn func(Feed) error) error {
	commits, stop, err := s.store.SubscribeCommits()
	if err != nil {
		return err
	}
	defer stop()
	// Catch up first: changes may have landed between the caller reading
	// its cursor and this subscription starting.
	for {
		batch, err := s.Feed(ctx, FeedFilter{After: after, Limit: FollowBatchLimit})
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if batch.More {
			head, err := s.FeedHead(ctx)
			if err != nil {
				return err
			}
			batch = Feed{Changes: []FeedChange{}, Last: head, Reset: true}
		}
		if batch.Reset || len(batch.Changes) > 0 {
			if err := fn(batch); err != nil {
				return err
			}
		}
		after = batch.Last
		select {
		case <-ctx.Done():
			return nil
		case <-commits:
		}
	}
}
