package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	// A writer can commit after the initial load but before the follower subscribes.
	newer, at := builtinShifted(t, time.Hour)
	if err := stores[1].SetPricingSnapshot(ctx, newer, at); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- running.FollowPricing(ctx, t.Logf) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	waitFor := func(origin string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for src.Current().Origin != origin {
			if time.Now().After(deadline) {
				t.Fatalf("prices stayed on %q, want %q", src.Current().Origin, origin)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFor(pricing.OriginArchive)
	if err := stores[1].SetPricingSnapshot(ctx, nil, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(pricing.OriginBuiltin)
}

// upstreamFrom turns a snapshot's models back into LiteLLM's field names,
// with edit applied to each entry: a stand-in for a download.
func upstreamFrom(t *testing.T, snapshot []byte, edit func(model string, entry map[string]float64)) []byte {
	t.Helper()
	var snap struct {
		Models map[string]map[string]any `json:"models"`
	}
	if err := json.Unmarshal(snapshot, &snap); err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{
		"input": "input_cost_per_token", "output": "output_cost_per_token",
		"cache_write": "cache_creation_input_token_cost", "cache_write_1h": "cache_creation_input_token_cost_above_1hr",
		"cache_read": "cache_read_input_token_cost",
	}
	out := map[string]map[string]float64{}
	for model, rate := range snap.Models {
		entry := map[string]float64{}
		for k, v := range rate {
			if name, ok := fields[k]; ok {
				entry[name] = v.(float64)
			}
		}
		if edit != nil {
			edit(model, entry)
		}
		out[model] = entry
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestUpdatePricingStoresOnlyChangedPrices(t *testing.T) {
	ctx := context.Background()
	runner, store := newRunner(t)
	src := pricing.NewSource(mustLoad(t, store))
	runner.pricer = src
	if _, err := runner.Run(ctx, fixtureOptions(t)); err != nil {
		t.Fatal(err)
	}
	builtin := src.Current()
	const model = "claude-sonnet-4-5"
	upstream := upstreamFrom(t, builtin.Data(), func(m string, e map[string]float64) {
		if m == model {
			e["input_cost_per_token"] *= 2
		}
	})
	now := builtin.FetchedTime().Add(time.Hour)

	res, err := runner.UpdatePricing(ctx, upstream, now)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stored || res.Changed == 0 {
		t.Fatalf("a changed price was not stored: %+v", res)
	}
	if src.Current().Origin != pricing.OriginArchive {
		t.Fatalf("still pricing with %q after an update", src.Current().Origin)
	}
	was, ok := builtin.Lookup(model)
	if !ok || was.Input == 0 {
		t.Fatalf("the built-in table does not price %s", model)
	}
	now2, _ := src.Lookup(model)
	if now2.Input != 2*was.Input {
		t.Fatalf("%s input = %v, want %v", model, now2.Input, 2*was.Input)
	}
	if need, err := store.RollupsNeedRegeneration(ctx, src.Current()); err != nil || need {
		t.Fatalf("rollups not repriced after the update: need=%v err=%v", need, err)
	}

	// The same list a day later: nothing to store, but the check is recorded.
	pricingChanges := func() int {
		return queryInt(t, store, `SELECT COUNT(*) FROM changes WHERE kind = ?`, db.ChangePricing)
	}
	before := pricingChanges()
	res, err = runner.UpdatePricing(ctx, upstream, now.Add(24*time.Hour))
	if err != nil || res.Stored {
		t.Fatalf("unchanged prices were stored again: %+v %v", res, err)
	}
	if pricingChanges() != before {
		t.Fatal("unchanged prices recorded a pricing change")
	}
	if checked, _, _ := store.GetMeta(ctx, db.PricingCheckedMeta); checked != now.Add(24*time.Hour).UTC().Format(time.RFC3339) {
		t.Fatalf("checked_at = %q, want the second check", checked)
	}

	if _, err := runner.UpdatePricing(ctx, []byte(`{"m": {"input_cost_per_token": 1, "output_cost_per_token": 1}}`), now); err == nil {
		t.Fatal("a list that lost almost every model was accepted")
	}

	if dropped, err := runner.ResetPricing(ctx); err != nil || !dropped {
		t.Fatalf("reset: dropped=%v err=%v", dropped, err)
	}
	if src.Current().Origin != pricing.OriginBuiltin {
		t.Fatal("reset left the downloaded prices in use")
	}
}

// TestDailyPriceCheck: a failed fetch is retried at the next look; after
// a successful one, the next fetch waits a day.
func TestDailyPriceCheck(t *testing.T) {
	saved := pricingCheckEvery
	pricingCheckEvery = 20 * time.Millisecond
	t.Cleanup(func() { pricingCheckEvery = saved })

	runner, store := newRunner(t)
	src := pricing.NewSource(mustLoad(t, store))
	runner.pricer = src
	upstream := upstreamFrom(t, src.Current().Data(), nil)
	fetches := make(chan struct{}, 10)
	offline := true
	reports := make(chan error, 10)
	opts := Options{
		RefreshPricing: func(context.Context) ([]byte, error) {
			fetches <- struct{}{}
			if offline {
				offline = false
				return nil, errors.New("offline")
			}
			return upstream, nil
		},
		PricingChecked: func(_ PricingUpdate, err error) { reports <- err },
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runner.refreshPricingDaily(ctx, opts); close(done) }()

	if err := <-reports; err == nil {
		t.Fatal("the failed first fetch was not reported")
	}
	if err := <-reports; err != nil {
		t.Fatalf("the retry failed: %v", err)
	}
	time.Sleep(10 * pricingCheckEvery)
	cancel()
	<-done
	if n := len(fetches); n != 2 {
		t.Fatalf("%d fetches, want 2: one failure, then one check for the day", n)
	}
	if _, ok, _ := store.GetMeta(context.Background(), db.PricingCheckedMeta); !ok {
		t.Fatal("the successful check was not recorded")
	}
}
