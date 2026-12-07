package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// pricingSchema holds at most one row: the price table `ccpeek pricing
// update` downloaded, as snapshot JSON (pricing.Build). Like the change
// feed it is not derived from agent sources, so ResetDerived keeps it.
const pricingSchema = `
CREATE TABLE IF NOT EXISTS pricing_snapshot (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	fetched_at TEXT NOT NULL,
	data BLOB NOT NULL
);`

// PricingCheckedMeta records the last time the prices were compared with
// upstream, changed or not, so the daily refresh runs once a day.
const PricingCheckedMeta = "pricing_checked_at"

// PricingFetchedAt reports when the archive's price table was fetched;
// ok=false when the archive has none. It is cheap enough to run on every
// commit, which is how processes notice a new table.
func (s *Store) PricingFetchedAt(ctx context.Context) (string, bool, error) {
	var at string
	err := s.readDB.QueryRowContext(ctx, `SELECT fetched_at FROM pricing_snapshot WHERE id = 1`).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return at, err == nil, err
}

// PricingSnapshot returns the archive's price table; ok=false when it has
// none.
func (s *Store) PricingSnapshot(ctx context.Context) (data []byte, fetchedAt string, ok bool, err error) {
	err = s.readDB.QueryRowContext(ctx, `SELECT data, fetched_at FROM pricing_snapshot WHERE id = 1`).Scan(&data, &fetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", false, nil
	}
	return data, fetchedAt, err == nil, err
}

// SetPricingSnapshot replaces the archive's price table, or removes it
// when data is nil, and records a pricing change in the same transaction.
func (s *Store) SetPricingSnapshot(ctx context.Context, data []byte, fetchedAt string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if data == nil {
		_, err = tx.ExecContext(ctx, `DELETE FROM pricing_snapshot`)
	} else {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO pricing_snapshot (id, fetched_at, data) VALUES (1, ?, ?)
			ON CONFLICT(id) DO UPDATE SET fetched_at = excluded.fetched_at, data = excluded.data`,
			fetchedAt, data)
	}
	if err != nil {
		return fmt.Errorf("storing prices: %w", err)
	}
	if err := RecordChange(ctx, tx, ChangePricing); err != nil {
		return err
	}
	return tx.Commit()
}
