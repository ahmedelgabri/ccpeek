package ingest

import (
	"context"
	"fmt"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// LoadPricing returns the price table for store: the archive's own table
// (written by `ccpeek pricing update`) when it was fetched after the
// built-in one, else the built-in one. A release with newer prices wins
// over an older download without touching the archive, and every process
// of this version picks the same table, so they never rebuild the rollups
// against each other.
func LoadPricing(ctx context.Context, store *db.Store) (*pricing.Table, error) {
	builtin, err := pricing.Embedded()
	if err != nil {
		return nil, err
	}
	data, fetchedAt, ok, err := store.PricingSnapshot(ctx)
	if err != nil || !ok || !archiveWins(fetchedAt, builtin) {
		return builtin, err
	}
	t, err := pricing.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("reading the archive's prices (`ccpeek pricing reset` returns to the built-in ones): %w", err)
	}
	t.Origin = pricing.OriginArchive
	return t, nil
}

func archiveWins(fetchedAt string, builtin *pricing.Table) bool {
	at, err := time.Parse(time.RFC3339, fetchedAt)
	return err == nil && at.After(builtin.FetchedTime())
}

// prices is the table this runner prices with right now. Work that must
// not mix two tables takes it once.
func (r *Runner) prices() db.Pricer {
	if src, ok := r.pricer.(*pricing.Source); ok {
		return src.Current()
	}
	return r.pricer
}

// SyncPricing switches the runner's price Source to the table LoadPricing
// would pick now, when that differs from the one in use, and reports
// whether it switched. The check is one tiny query, so it runs on every
// commit. A runner built with a fixed pricer never switches.
func (r *Runner) SyncPricing(ctx context.Context) (bool, error) {
	src, ok := r.pricer.(*pricing.Source)
	if !ok {
		return false, nil
	}
	builtin, err := pricing.Embedded()
	if err != nil {
		return false, err
	}
	fetchedAt, has, err := r.store.PricingFetchedAt(ctx)
	if err != nil {
		return false, err
	}
	cur := src.Current()
	if has && archiveWins(fetchedAt, builtin) {
		if cur.Origin == pricing.OriginArchive && cur.FetchedAt == fetchedAt {
			return false, nil
		}
	} else if cur.Origin == pricing.OriginBuiltin {
		return false, nil
	}
	t, err := LoadPricing(ctx, r.store)
	if err != nil {
		return false, err
	}
	src.Set(t)
	return true, nil
}

// FollowPricing keeps the runner's prices in step with the archive until
// ctx ends: any process's commit triggers SyncPricing. A failed check is
// logged and retried on the next commit.
func (r *Runner) FollowPricing(ctx context.Context, logf func(string, ...any)) error {
	commits, stop, err := r.store.SubscribeCommits()
	if err != nil {
		return err
	}
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-commits:
			if _, err := r.SyncPricing(ctx); err != nil && ctx.Err() == nil {
				logf("WARNING: reloading prices: %v\n", err)
			}
		}
	}
}
