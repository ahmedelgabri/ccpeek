package ingest

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/claude"
	"github.com/ahmedelgabri/ccpeek/internal/adapters/pi"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// builtinShifted rewrites the built-in snapshot's fetch time, standing
// in for a download made shift after the binary was built.
func builtinShifted(t *testing.T, shift time.Duration) ([]byte, string) {
	t.Helper()
	builtin, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	at := builtin.FetchedTime().Add(shift).Format(time.RFC3339)
	data := bytes.Replace(builtin.Data(), []byte(`"fetched_at": "`+builtin.FetchedAt+`"`), []byte(`"fetched_at": "`+at+`"`), 1)
	if bytes.Equal(data, builtin.Data()) {
		t.Fatal("built-in snapshot has no fetched_at to shift")
	}
	return data, at
}

func TestLoadPricingPicksTheNewerTable(t *testing.T) {
	ctx := context.Background()
	runner, store := newRunner(t)
	runner.pricer = pricing.NewSource(mustLoad(t, store))
	origin := func() string { return runner.pricer.(*pricing.Source).Current().Origin }
	if origin() != pricing.OriginBuiltin {
		t.Fatalf("empty archive: origin %q, want builtin", origin())
	}

	older, at := builtinShifted(t, -time.Hour)
	if err := store.SetPricingSnapshot(ctx, older, at); err != nil {
		t.Fatal(err)
	}
	if switched, err := runner.SyncPricing(ctx); err != nil || switched || origin() != pricing.OriginBuiltin {
		t.Fatalf("older archive table: switched=%v origin=%q err=%v, want the built-in one kept", switched, origin(), err)
	}

	newer, at := builtinShifted(t, time.Hour)
	if err := store.SetPricingSnapshot(ctx, newer, at); err != nil {
		t.Fatal(err)
	}
	if switched, err := runner.SyncPricing(ctx); err != nil || !switched || origin() != pricing.OriginArchive {
		t.Fatalf("newer archive table: switched=%v origin=%q err=%v, want the archive's", switched, origin(), err)
	}

	if err := store.SetPricingSnapshot(ctx, nil, ""); err != nil {
		t.Fatal(err)
	}
	if switched, err := runner.SyncPricing(ctx); err != nil || !switched || origin() != pricing.OriginBuiltin {
		t.Fatalf("after reset: switched=%v origin=%q err=%v, want the built-in one back", switched, origin(), err)
	}
}

// TestNewPricesRebuildRollupsOnce: two processes share an archive. When
// one stores new prices and rebuilds the rollups, the other must pick the
// new table up instead of rebuilding the rollups back with its old one.
func TestNewPricesRebuildRollupsOnce(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v2.db")
	open := func() (*Runner, *db.Store) {
		store, err := db.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		return New(store, pricing.NewSource(mustLoad(t, store)), claude.New(), pi.New()), store
	}
	a, store := open()
	if _, err := a.Run(ctx, fixtureOptions(t)); err != nil {
		t.Fatal(err)
	}
	b, other := open()

	newer, at := builtinShifted(t, time.Hour)
	if err := other.SetPricingSnapshot(ctx, newer, at); err != nil {
		t.Fatal(err)
	}
	if err := b.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	rebuilds := func() int {
		return queryInt(t, store, `SELECT COUNT(*) FROM changes WHERE kind = ?`, db.ChangeAggregates)
	}
	before := rebuilds()
	if err := a.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if after := rebuilds(); after != before {
		t.Fatalf("the second process rebuilt the rollups again (%d aggregates changes, want %d)", after, before)
	}
	if got := a.pricer.(*pricing.Source).Current().Origin; got != pricing.OriginArchive {
		t.Fatalf("second process prices with %q, want the archive's table", got)
	}
}

func mustLoad(t *testing.T, store *db.Store) *pricing.Table {
	t.Helper()
	table, err := LoadPricing(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	return table
}

// TestFollowPricingReloadsARunningProcess: a process that keeps running
// picks up prices another process stored, without a restart.
func TestFollowPricingReloadsARunningProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(t.TempDir(), "v2.db")
	stores := make([]*db.Store, 2)
	for i := range stores {
		store, err := db.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		stores[i] = store
	}
	src := pricing.NewSource(mustLoad(t, stores[0]))
	running := New(stores[0], src)
	go func() { _ = running.FollowPricing(ctx, t.Logf) }()

	newer, at := builtinShifted(t, time.Hour)
	if err := stores[1].SetPricingSnapshot(ctx, newer, at); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for src.Current().Origin != pricing.OriginArchive {
		if time.Now().After(deadline) {
			t.Fatal("the running process never switched to the archive's prices")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
