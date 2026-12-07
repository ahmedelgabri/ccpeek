package ingest

import (
	"context"
	"time"
)

// watchLeaseRetry is how often a following process tries to take over
// indexing, so a closed indexer is replaced within this interval.
var watchLeaseRetry = 5 * time.Second

// WatchShared runs Watch only while this process holds the archive's
// watch lease (db.Store.TryWatchLease). Without the lease it waits:
// another ccpeek process is indexing, and its commits reach this one
// through the change feed. When that process exits, this one takes over
// with a catch-up pass first, since Watch itself only reacts to changes
// made after it starts.
//
// onRole, when set, is told the role whenever it changes: true while
// this process indexes, false while it follows.
func (r *Runner) WatchShared(ctx context.Context, opts Options, debounce time.Duration, onRole func(indexing bool)) error {
	followed := false
	for {
		release, ok, err := r.store.TryWatchLease()
		if err != nil {
			return err
		}
		if ok {
			defer release()
			if onRole != nil {
				onRole(true)
			}
			if followed {
				if _, err := r.Run(ctx, opts); err != nil {
					return err
				}
				if opts.WatchPass != nil {
					opts.WatchPass()
				}
			}
			if opts.RefreshPricing != nil {
				pctx, stop := context.WithCancel(ctx)
				defer stop()
				go r.refreshPricingDaily(pctx, opts)
			}
			return r.Watch(ctx, opts, debounce, nil)
		}
		if !followed && onRole != nil {
			onRole(false)
		}
		followed = true
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(watchLeaseRetry):
		}
	}
}
