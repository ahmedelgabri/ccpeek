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
	// Catch up after subscribing: earlier commits are part of the watcher's baseline.
	for {
		if _, err := r.SyncPricing(ctx); err != nil && ctx.Err() == nil {
			logf("WARNING: reloading prices: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-commits:
		}
	}
}

// PricingUpdate reports what UpdatePricing did.
type PricingUpdate struct {
	// Stored is false when upstream priced everything as the table in use
	// already did: nothing was written and nothing repriced.
	Stored         bool
	Models         int
	Added, Changed int
	FetchedAt      string
}

// UpdatePricing builds a price table from LiteLLM's list (upstream, as
// pricing.Fetch returns it) and, when it prices anything differently from
// the table in use, stores it in the archive and reprices the rollups.
// Every other process reloads it through the change feed. A list with
// fewer than half the models of the table in use is refused: that is a
// broken download, not a price change.
func (r *Runner) UpdatePricing(ctx context.Context, upstream []byte, now time.Time) (PricingUpdate, error) {
	src, ok := r.pricer.(*pricing.Source)
	if !ok {
		return PricingUpdate{}, fmt.Errorf("this runner has fixed prices")
	}
	if _, err := r.SyncPricing(ctx); err != nil {
		return PricingUpdate{}, err
	}
	cur := src.Current()
	builtin, err := pricing.Embedded()
	if err != nil {
		return PricingUpdate{}, err
	}
	data, listed, err := pricing.Build(upstream, pricing.History(), now, builtin.Data(), cur.Data())
	if err != nil {
		return PricingUpdate{}, err
	}
	if listed < cur.Len()/2 {
		return PricingUpdate{}, fmt.Errorf("refusing a price list with %d models: the prices in use have %d", listed, cur.Len())
	}
	next, err := pricing.Parse(data)
	if err != nil {
		return PricingUpdate{}, err
	}
	if err := r.store.SetMeta(ctx, db.PricingCheckedMeta, now.UTC().Format(time.RFC3339)); err != nil {
		return PricingUpdate{}, err
	}
	out := PricingUpdate{Models: next.Len(), FetchedAt: cur.FetchedAt}
	if next.SameRates(cur) {
		return out, nil
	}
	out.Added, out.Changed = next.Diff(cur)
	if err := r.store.SetPricingSnapshot(ctx, data, next.FetchedAt); err != nil {
		return PricingUpdate{}, err
	}
	out.Stored, out.FetchedAt = true, next.FetchedAt
	if _, err := r.SyncPricing(ctx); err != nil {
		return out, err
	}
	return out, r.Reconcile(ctx)
}

// ResetPricing drops the archive's price table, returning every process
// to the built-in prices, and reprices the rollups. It reports false when
// the archive had no table.
func (r *Runner) ResetPricing(ctx context.Context) (bool, error) {
	_, has, err := r.store.PricingFetchedAt(ctx)
	if err != nil || !has {
		return false, err
	}
	if err := r.store.SetPricingSnapshot(ctx, nil, ""); err != nil {
		return false, err
	}
	if _, err := r.SyncPricing(ctx); err != nil {
		return true, err
	}
	return true, r.Reconcile(ctx)
}

// The lease holder looks every pricingCheckEvery whether pricingMaxAge
// has passed since the prices were last compared with upstream.
var pricingCheckEvery = time.Hour

const pricingMaxAge = 24 * time.Hour

// refreshPricingDaily runs the automatic price check until ctx ends. A
// failed check (offline, a refused list) keeps the prices in use and is
// retried at the next look, since only a finished comparison counts as a
// check.
func (r *Runner) refreshPricingDaily(ctx context.Context, opts Options) {
	for {
		due, err := r.pricingDue(ctx, time.Now())
		var res PricingUpdate
		if err == nil && due {
			var upstream []byte
			if upstream, err = opts.RefreshPricing(ctx); err == nil {
				res, err = r.UpdatePricing(ctx, upstream, time.Now())
			}
		}
		if ctx.Err() != nil {
			return
		}
		if (due || err != nil) && opts.PricingChecked != nil {
			opts.PricingChecked(res, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pricingCheckEvery):
		}
	}
}

func (r *Runner) pricingDue(ctx context.Context, now time.Time) (bool, error) {
	checked, ok, err := r.store.GetMeta(ctx, db.PricingCheckedMeta)
	if err != nil || !ok {
		return err == nil, err
	}
	at, err := time.Parse(time.RFC3339, checked)
	return err != nil || now.Sub(at) >= pricingMaxAge, nil
}
