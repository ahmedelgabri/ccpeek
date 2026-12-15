package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// Pricer resolves a model identifier to per-token rates. Satisfied by
// *pricing.Table.
type Pricer interface {
	Lookup(model string) (pricing.Rate, bool)
}

// FingerprintedPricer is implemented by immutable pricing tables. The
// fingerprint covers both source bytes and cost-algorithm semantics.
type FingerprintedPricer interface {
	Fingerprint() string
}

const pricingFingerprintMeta = "pricing_rollup_fingerprint"

// PricerFingerprint returns an empty string for synthetic/test pricers whose
// rollups cannot become stale independently of the process that supplied them.
func PricerFingerprint(p Pricer) string {
	if fp, ok := p.(FingerprintedPricer); ok {
		return fp.Fingerprint()
	}
	return ""
}

// PricingModel preserves provider identity for exact lookup while retaining
// the model as the user-facing grouping value. Lookup normalization can still
// fall back to the bare model when no provider-specific key exists.
func PricingModel(provider, model string) string {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" || model == "" || strings.Contains(model, "/") {
		return model
	}
	return provider + "/" + model
}

func usageTotal(u canon.Usage) int64 {
	return max(u.InputTokens, 0) + max(u.OutputTokens, 0) +
		max(u.CacheReadTokens, 0) + max(u.CacheWriteTokens, 0)
}

func addUsage(dst *canon.Usage, src canon.Usage) {
	dst.InputTokens += src.InputTokens
	dst.OutputTokens += src.OutputTokens
	dst.CacheReadTokens += src.CacheReadTokens
	dst.CacheWriteTokens += src.CacheWriteTokens
	dst.CacheWrite1hTokens += src.CacheWrite1hTokens
}

func dayOf(value string) string {
	if len(value) >= len("2006-01-02") {
		return value[:len("2006-01-02")]
	}
	return value
}

// RollupsNeedRegeneration reports whether materialized cost was built with a
// different pricing snapshot/algorithm. Empty rollups with usage also rebuild,
// preserving the migration self-heal behavior.
func (s *Store) RollupsNeedRegeneration(ctx context.Context, p Pricer) (bool, error) {
	full, err := s.rollupsNeedFullRegeneration(ctx, p)
	if err != nil || full {
		return full, err
	}
	var dirty bool
	err = s.ReadDB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM dirty_sessions)`).Scan(&dirty)
	return dirty, err
}

func (s *Store) rollupsNeedFullRegeneration(ctx context.Context, p Pricer) (bool, error) {
	var rollups, usage, hasSessions, hasSessionRollups, full bool
	var stored string
	if err := s.ReadDB().QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM rollup_usage_daily),
		       EXISTS(SELECT 1 FROM message_usage),
		       EXISTS(SELECT 1 FROM sessions),
		       EXISTS(SELECT 1 FROM session_rollups),
		       COALESCE((SELECT value FROM meta WHERE key = 'rollups_full'), '0') = '1',
		       COALESCE((SELECT value FROM meta WHERE key = ?), '')`,
		pricingFingerprintMeta).Scan(&rollups, &usage, &hasSessions, &hasSessionRollups, &full, &stored); err != nil {
		return false, err
	}
	if full {
		return true, nil
	}
	if hasSessions && !hasSessionRollups {
		return true, nil
	}
	if !usage {
		// A source prune or manual cleanup can remove the final usage row.
		// Any remaining rollup is then stale data and must be cleared.
		return rollups, nil
	}
	if !rollups {
		return true, nil
	}
	fingerprint := PricerFingerprint(p)
	return fingerprint != "" && fingerprint != stored, nil
}

// RegenerateRollups fully rebuilds both usage materializations. Reported
// non-zero costs win per row; missing and zero-with-usage reports are calculated.
// Missing model or cache-bucket rates remain visible as unpriced.
func (s *Store) RegenerateRollups(ctx context.Context, pricer Pricer) error {
	return s.regenerateRollups(ctx, pricer, true)
}

// RefreshRollups reprices only days touched by changed or deleted sessions.
// A pricing or schema change still requires a complete rebuild.
func (s *Store) RefreshRollups(ctx context.Context, pricer Pricer) error {
	ctx, unlock, err := s.LockMaintenance(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	full, err := s.rollupsNeedFullRegeneration(ctx, pricer)
	if err != nil {
		return err
	}
	return s.regenerateRollups(ctx, pricer, full)
}

func (s *Store) regenerateRollups(ctx context.Context, pricer Pricer, full bool) error {
	ctx, unlock, err := s.LockMaintenance(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if !full {
		var hasDirty bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM dirty_sessions)`).Scan(&hasDirty); err != nil {
			return err
		}
		if !hasDirty {
			return nil
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	deleteFilter := ""
	var dirtyDays []string
	var dirtyDaySet map[string]bool
	var dirtySessions map[int64]bool
	if !full {
		dirtySessions = map[int64]bool{}
		srows, err := tx.QueryContext(ctx, `SELECT session_id FROM dirty_sessions`)
		if err != nil {
			return err
		}
		for srows.Next() {
			var sid int64
			if err := srows.Scan(&sid); err != nil {
				srows.Close()
				return err
			}
			dirtySessions[sid] = true
		}
		if err := srows.Err(); err != nil {
			srows.Close()
			return err
		}
		srows.Close()

		for _, q := range []string{
			`DROP TABLE IF EXISTS temp.ccpeek_dirty_days`,
			`CREATE TEMP TABLE ccpeek_dirty_days(day TEXT PRIMARY KEY)`,
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT day FROM rollup_session_days WHERE session_id IN (SELECT session_id FROM dirty_sessions)`,
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT substr(COALESCE(m.created_at,s.created_at,''),1,10) FROM messages m JOIN sessions s ON s.id=m.session_id WHERE s.id IN (SELECT session_id FROM dirty_sessions)`,
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT substr(COALESCE(m.created_at,''),1,10) FROM messages m WHERE m.session_id IN (SELECT session_id FROM dirty_sessions)`,
			// Effort rollups key NULL m.created_at under day='', whereas rollup_session_days
			// falls back to s.created_at. If any '' effort bucket exists, refresh it so
			// pruned or newly-timestamped messages cannot leave stale day='' rows behind.
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT '' WHERE EXISTS(SELECT 1 FROM rollup_effort_daily WHERE day = '')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		drows, err := tx.QueryContext(ctx, `SELECT day FROM ccpeek_dirty_days ORDER BY day`)
		if err != nil {
			return err
		}
		dirtyDaySet = map[string]bool{}
		for drows.Next() {
			var d string
			if err := drows.Scan(&d); err != nil {
				drows.Close()
				return err
			}
			dirtyDays = append(dirtyDays, d)
			dirtyDaySet[d] = true
		}
		if err := drows.Err(); err != nil {
			drows.Close()
			return err
		}
		drows.Close()
		deleteFilter = ` WHERE day IN (SELECT day FROM ccpeek_dirty_days)`
	}
	if full || len(dirtyDays) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM rollup_usage_daily`+deleteFilter); err != nil {
			return fmt.Errorf("clearing rollups: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM rollup_session_days`+deleteFilter); err != nil {
			return fmt.Errorf("clearing session days: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM rollup_effort_daily`+deleteFilter); err != nil {
			return fmt.Errorf("clearing effort rollups: %w", err)
		}
	}
	if full {
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_rollups`); err != nil {
			return fmt.Errorf("clearing session rollups: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_rollups WHERE session_id IN (SELECT session_id FROM dirty_sessions)`); err != nil {
			return fmt.Errorf("clearing dirty session rollups: %w", err)
		}
	}

	type key struct {
		day                  string
		agentID, workspaceID int64
		model                string
	}
	type rollupRow struct {
		key
		sessions, messages int64
		in, out, cr, cw    int64
		cost               pricing.Amount
		reported           pricing.Amount
		estimated          pricing.Amount
		unpriced           canon.Usage
		seenSessions       map[int64]bool
	}
	type effortKey struct {
		day     string
		agentID int64
		effort  string
	}
	type effortRow struct {
		effortKey
		requests        int64
		in, out, cr, cw int64
		cost            pricing.Amount
		reported        pricing.Amount
		estimated       pricing.Amount
		unpriced        canon.Usage
	}
	type sessionCostRow struct {
		in, out, cr, cw int64
		cost            pricing.Amount
		reported        pricing.Amount
		estimated       pricing.Amount
		unpriced        canon.Usage
	}

	sessionDays, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO rollup_session_days
			(day, agent_id, workspace_id, model, session_id)
		VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer sessionDays.Close()

	daily := map[key]*rollupRow{}
	var order []key
	effortDaily := map[effortKey]*effortRow{}
	var effortOrder []effortKey
	sessionCosts := map[int64]*sessionCostRow{}

	const usageSelect = `
		SELECT
			COALESCE(m.created_at, s.created_at, '') AS occurred_at,
			COALESCE(m.created_at, '') AS msg_created_at,
			m.role, m.effort,
			s.agent_id,
			COALESCE(sw.workspace_id, 0) AS workspace_id,
			m.provider, m.model, s.id,
			u.input_tokens, u.output_tokens, u.cache_read_tokens,
			u.cache_write_tokens, u.cache_write_1h_tokens,
			` + ReportedCostNanosExpr + `
		FROM message_usage u
		JOIN messages m ON m.id = u.message_id
		JOIN sessions s ON s.id = m.session_id
		LEFT JOIN session_workspaces sw ON sw.session_id = s.id`

	type scanMode struct {
		includeDaily   bool
		includeEffort  bool
		includeSession bool
	}

	scanUsage := func(mode scanMode, query string, args ...any) error {
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("reading usage for rollups: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var occurredAt, msgCreatedAt, role, effort, provider string
			var k key
			var sessionID int64
			var usage canon.Usage
			var reported sql.NullInt64
			if err := rows.Scan(&occurredAt, &msgCreatedAt, &role, &effort,
				&k.agentID, &k.workspaceID,
				&provider, &k.model, &sessionID, &usage.InputTokens,
				&usage.OutputTokens, &usage.CacheReadTokens, &usage.CacheWriteTokens,
				&usage.CacheWrite1hTokens, &reported); err != nil {
				return err
			}
			k.day = dayOf(occurredAt)

			var reportedAmount *pricing.Amount
			if reported.Valid {
				amount := pricing.Amount(reported.Int64)
				reportedAmount = &amount
			}
			at := ParseCostTime(occurredAt)
			cost, err := EvaluateCostAt(pricer, provider, k.model, at, usage, reportedAmount)
			if err != nil {
				return fmt.Errorf("pricing usage: %w", err)
			}

			if mode.includeDaily {
				r := daily[k]
				if r == nil {
					r = &rollupRow{key: k, seenSessions: map[int64]bool{}}
					daily[k] = r
					order = append(order, k)
				}
				if !r.seenSessions[sessionID] {
					r.seenSessions[sessionID] = true
					r.sessions++
					if _, err := sessionDays.ExecContext(ctx,
						k.day, k.agentID, k.workspaceID, k.model, sessionID); err != nil {
						return fmt.Errorf("writing session day: %w", err)
					}
				}
				r.messages++
				r.in += usage.InputTokens
				r.out += usage.OutputTokens
				r.cr += usage.CacheReadTokens
				r.cw += usage.CacheWriteTokens
				if r.cost, err = r.cost.Add(cost.Amount); err != nil {
					return err
				}
				if r.reported, err = r.reported.Add(cost.Reported); err != nil {
					return err
				}
				if r.estimated, err = r.estimated.Add(cost.Estimated); err != nil {
					return err
				}
				addUsage(&r.unpriced, cost.Unpriced)
			}

			if mode.includeEffort && role == string(canon.RoleAssistant) {
				ek := effortKey{day: dayOf(msgCreatedAt), agentID: k.agentID, effort: effort}
				if full || dirtyDaySet[ek.day] {
					er := effortDaily[ek]
					if er == nil {
						er = &effortRow{effortKey: ek}
						effortDaily[ek] = er
						effortOrder = append(effortOrder, ek)
					}
					er.requests++
					er.in += usage.InputTokens
					er.out += usage.OutputTokens
					er.cr += usage.CacheReadTokens
					er.cw += usage.CacheWriteTokens
					if er.cost, err = er.cost.Add(cost.Amount); err != nil {
						return err
					}
					if er.reported, err = er.reported.Add(cost.Reported); err != nil {
						return err
					}
					if er.estimated, err = er.estimated.Add(cost.Estimated); err != nil {
						return err
					}
					addUsage(&er.unpriced, cost.Unpriced)
				}
			}

			if mode.includeSession && (full || dirtySessions[sessionID]) {
				sr := sessionCosts[sessionID]
				if sr == nil {
					sr = &sessionCostRow{}
					sessionCosts[sessionID] = sr
				}
				sr.in += usage.InputTokens
				sr.out += usage.OutputTokens
				sr.cr += usage.CacheReadTokens
				sr.cw += usage.CacheWriteTokens
				if sr.cost, err = sr.cost.Add(cost.Amount); err != nil {
					return err
				}
				if sr.reported, err = sr.reported.Add(cost.Reported); err != nil {
					return err
				}
				if sr.estimated, err = sr.estimated.Add(cost.Estimated); err != nil {
					return err
				}
				addUsage(&sr.unpriced, cost.Unpriced)
			}
		}
		return rows.Err()
	}

	// Pricing is request-scoped: a SQL aggregate could cross a long-context
	// threshold or effective-date boundary. Scan canonical rows and fold exact
	// automatic reported-first amounts into the daily and per-session materializations.
	// For small incremental dirty sets, use sargable date ranges per dirty day
	// so idx_messages_created_session and idx_sessions_created avoid a full table scan.
	allModes := scanMode{includeDaily: true, includeEffort: true, includeSession: true}
	switch {
	case full:
		if err := scanUsage(allModes, usageSelect); err != nil {
			return err
		}
	case len(dirtyDays) == 0:
		// Dirty sessions had no messages or rollup rows; nothing to scan.
	case len(dirtyDays) <= 60:
		for _, d := range dirtyDays {
			if t, err := time.Parse("2006-01-02", d); err == nil {
				nextDay := t.AddDate(0, 0, 1).Format("2006-01-02")
				if err := scanUsage(allModes, usageSelect+` WHERE m.created_at >= ? AND m.created_at < ?`, d, nextDay); err != nil {
					return err
				}
				// Rows with NULL m.created_at fall back to s.created_at for daily
				// and session rollups, while their effort day is "" (handled below
				// whenever "" is in dirtyDays).
				if err := scanUsage(scanMode{includeDaily: true, includeSession: true}, usageSelect+` WHERE m.created_at IS NULL AND s.created_at >= ? AND s.created_at < ?`, d, nextDay); err != nil {
					return err
				}
			} else {
				if err := scanUsage(scanMode{includeDaily: true, includeSession: true}, usageSelect+` WHERE substr(COALESCE(m.created_at,s.created_at,''),1,10) = ?`, d); err != nil {
					return err
				}
				if d == "" {
					if err := scanUsage(scanMode{includeEffort: true}, usageSelect+` WHERE m.role = 'assistant' AND m.created_at IS NULL`); err != nil {
						return err
					}
				} else {
					if err := scanUsage(scanMode{includeEffort: true}, usageSelect+` WHERE m.role = 'assistant' AND substr(COALESCE(m.created_at,''),1,10) = ?`, d); err != nil {
						return err
					}
				}
			}
		}
	default:
		if err := scanUsage(allModes, usageSelect+` WHERE substr(COALESCE(m.created_at,s.created_at,''),1,10) IN (SELECT day FROM ccpeek_dirty_days)`); err != nil {
			return err
		}
		if dirtyDaySet[""] {
			if err := scanUsage(scanMode{includeEffort: true}, usageSelect+` WHERE m.role = 'assistant' AND m.created_at IS NULL AND substr(COALESCE(s.created_at,''),1,10) NOT IN (SELECT day FROM ccpeek_dirty_days)`); err != nil {
				return err
			}
		}
	}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO rollup_usage_daily
			(day, agent_id, workspace_id, model, sessions, messages,
			 input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
			 cost_usd, cost_reported_usd, cost_estimated_usd,
			 cost_nanos, cost_reported_nanos, cost_estimated_nanos,
			 unpriced_input_tokens, unpriced_output_tokens,
			 unpriced_cache_read_tokens, unpriced_cache_write_tokens, priced)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, k := range order {
		r := daily[k]
		if _, err := stmt.ExecContext(ctx, r.day, r.agentID, r.workspaceID,
			r.model, r.sessions, r.messages, r.in, r.out, r.cr, r.cw,
			r.cost.USD(), r.reported.USD(), r.estimated.USD(),
			int64(r.cost), int64(r.reported), int64(r.estimated),
			r.unpriced.InputTokens, r.unpriced.OutputTokens,
			r.unpriced.CacheReadTokens, r.unpriced.CacheWriteTokens,
			boolInt(usageTotal(r.unpriced) == 0)); err != nil {
			return fmt.Errorf("writing rollup: %w", err)
		}
	}

	effortStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO rollup_effort_daily
			(day, agent_id, effort, requests,
			 input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
			 cost_nanos, cost_reported_nanos, cost_estimated_nanos,
			 unpriced_input_tokens, unpriced_output_tokens,
			 unpriced_cache_read_tokens, unpriced_cache_write_tokens)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer effortStmt.Close()
	for _, ek := range effortOrder {
		er := effortDaily[ek]
		if _, err := effortStmt.ExecContext(ctx, er.day, er.agentID, er.effort, er.requests,
			er.in, er.out, er.cr, er.cw,
			int64(er.cost), int64(er.reported), int64(er.estimated),
			er.unpriced.InputTokens, er.unpriced.OutputTokens,
			er.unpriced.CacheReadTokens, er.unpriced.CacheWriteTokens); err != nil {
			return fmt.Errorf("writing effort rollup: %w", err)
		}
	}

	sessRollupStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO session_rollups
			(session_id, messages, tool_calls,
			 input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
			 cost_nanos, cost_reported_nanos, cost_estimated_nanos,
			 unpriced_input_tokens, unpriced_output_tokens,
			 unpriced_cache_read_tokens, unpriced_cache_write_tokens)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer sessRollupStmt.Close()

	if full {
		msgCounts := map[int64]int64{}
		mrows, err := tx.QueryContext(ctx, `SELECT session_id, COUNT(*) FROM messages GROUP BY session_id`)
		if err != nil {
			return fmt.Errorf("counting session messages: %w", err)
		}
		for mrows.Next() {
			var sid, n int64
			if err := mrows.Scan(&sid, &n); err != nil {
				mrows.Close()
				return err
			}
			msgCounts[sid] = n
		}
		if err := mrows.Err(); err != nil {
			mrows.Close()
			return err
		}
		mrows.Close()

		toolCounts := map[int64]int64{}
		trows, err := tx.QueryContext(ctx, `SELECT session_id, COUNT(*) FROM tool_calls GROUP BY session_id`)
		if err != nil {
			return fmt.Errorf("counting session tool calls: %w", err)
		}
		for trows.Next() {
			var sid, n int64
			if err := trows.Scan(&sid, &n); err != nil {
				trows.Close()
				return err
			}
			toolCounts[sid] = n
		}
		if err := trows.Err(); err != nil {
			trows.Close()
			return err
		}
		trows.Close()

		var allIDs []int64
		idRows, err := tx.QueryContext(ctx, `SELECT id FROM sessions`)
		if err != nil {
			return fmt.Errorf("listing sessions for rollups: %w", err)
		}
		for idRows.Next() {
			var sid int64
			if err := idRows.Scan(&sid); err != nil {
				idRows.Close()
				return err
			}
			allIDs = append(allIDs, sid)
		}
		if err := idRows.Err(); err != nil {
			idRows.Close()
			return err
		}
		idRows.Close()

		for _, sid := range allIDs {
			var sc sessionCostRow
			if got := sessionCosts[sid]; got != nil {
				sc = *got
			}
			if _, err := sessRollupStmt.ExecContext(ctx, sid, msgCounts[sid], toolCounts[sid],
				sc.in, sc.out, sc.cr, sc.cw,
				int64(sc.cost), int64(sc.reported), int64(sc.estimated),
				sc.unpriced.InputTokens, sc.unpriced.OutputTokens,
				sc.unpriced.CacheReadTokens, sc.unpriced.CacheWriteTokens); err != nil {
				return fmt.Errorf("writing session rollup %d: %w", sid, err)
			}
		}
	} else if len(dirtySessions) > 0 {
		type dirtyCounts struct {
			sid, msgs, tools int64
		}
		var rowsToWrite []dirtyCounts
		crows, err := tx.QueryContext(ctx, `
			SELECT s.id,
			       (SELECT COUNT(*) FROM messages m WHERE m.session_id = s.id),
			       (SELECT COUNT(*) FROM tool_calls tc WHERE tc.session_id = s.id)
			FROM sessions s
			WHERE s.id IN (SELECT session_id FROM dirty_sessions)`)
		if err != nil {
			return fmt.Errorf("counting dirty session rows: %w", err)
		}
		for crows.Next() {
			var c dirtyCounts
			if err := crows.Scan(&c.sid, &c.msgs, &c.tools); err != nil {
				crows.Close()
				return err
			}
			rowsToWrite = append(rowsToWrite, c)
		}
		if err := crows.Err(); err != nil {
			crows.Close()
			return err
		}
		crows.Close()

		for _, c := range rowsToWrite {
			var sc sessionCostRow
			if got := sessionCosts[c.sid]; got != nil {
				sc = *got
			}
			if _, err := sessRollupStmt.ExecContext(ctx, c.sid, c.msgs, c.tools,
				sc.in, sc.out, sc.cr, sc.cw,
				int64(sc.cost), int64(sc.reported), int64(sc.estimated),
				sc.unpriced.InputTokens, sc.unpriced.OutputTokens,
				sc.unpriced.CacheReadTokens, sc.unpriced.CacheWriteTokens); err != nil {
				return fmt.Errorf("writing dirty session rollup %d: %w", c.sid, err)
			}
		}
	}
	if fingerprint := PricerFingerprint(pricer); fingerprint != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			pricingFingerprintMeta, fingerprint); err != nil {
			return fmt.Errorf("recording pricing fingerprint: %w", err)
		}
	}
	for _, q := range []string{`DELETE FROM dirty_sessions`, `INSERT OR REPLACE INTO meta(key,value) VALUES ('rollups_full','0')`, `DROP TABLE IF EXISTS temp.ccpeek_dirty_days`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.path != "" && s.path != ":memory:" {
		_, _ = s.db.ExecContext(ctx, `PRAGMA optimize`)
	}
	return nil
}
