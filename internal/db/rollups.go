package db

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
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

// RegenerateRollups fully rebuilds all usage materializations. Reported
// non-zero costs win per row; missing and zero-with-usage reports are calculated.
// Missing model or cache-bucket rates remain visible as unpriced.
func (s *Store) RegenerateRollups(ctx context.Context, pricer Pricer) error {
	return s.regenerateRollups(ctx, pricer, true)
}

// RefreshRollups reprices only dirty sessions and re-aggregates affected days
// from rollup_session_days / session_effort_daily. A pricing or schema change
// still triggers a complete rebuild.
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

	if full {
		for _, q := range []string{
			`DELETE FROM rollup_usage_daily`,
			`DELETE FROM rollup_session_days`,
			`DELETE FROM rollup_effort_daily`,
			`DELETE FROM session_effort_daily`,
			`DELETE FROM session_rollups`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("clearing rollups: %w", err)
			}
		}
	} else {
		// Record every day previously or currently touched by dirty sessions so
		// re-aggregation covers moved timestamps, workspace changes, and deleted
		// sessions without scanning untouched sessions on those days.
		for _, q := range []string{
			`DROP TABLE IF EXISTS temp.ccpeek_dirty_days`,
			`CREATE TEMP TABLE ccpeek_dirty_days(day TEXT PRIMARY KEY)`,
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT day FROM rollup_session_days WHERE session_id IN (SELECT session_id FROM dirty_sessions)`,
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT day FROM session_effort_daily WHERE session_id IN (SELECT session_id FROM dirty_sessions)`,
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT substr(COALESCE(m.created_at,s.created_at,''),1,10) FROM messages m JOIN sessions s ON s.id=m.session_id WHERE s.id IN (SELECT session_id FROM dirty_sessions)`,
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT substr(COALESCE(m.created_at,''),1,10) FROM messages m WHERE m.session_id IN (SELECT session_id FROM dirty_sessions)`,
			`INSERT OR IGNORE INTO ccpeek_dirty_days SELECT '' WHERE EXISTS(SELECT 1 FROM rollup_effort_daily WHERE day = '')`,
			`DELETE FROM rollup_session_days WHERE session_id IN (SELECT session_id FROM dirty_sessions)`,
			`DELETE FROM session_effort_daily WHERE session_id IN (SELECT session_id FROM dirty_sessions)`,
			`DELETE FROM session_rollups WHERE session_id IN (SELECT session_id FROM dirty_sessions)`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
	}

	// Preload session metadata (agent_id, workspace_ids, created_at) once so the
	// hot message_usage scan only joins messages (2 tables instead of 4).
	type sessMeta struct {
		agentID    int64
		createdAt  string
		workspaces []int64
	}
	sessQuery := `
		SELECT s.id, s.agent_id, COALESCE(s.created_at, ''), COALESCE(sw.workspace_id, 0)
		FROM sessions s
		LEFT JOIN session_workspaces sw ON sw.session_id = s.id`
	if !full {
		sessQuery += ` WHERE s.id IN (SELECT session_id FROM dirty_sessions)`
	}
	srows, err := tx.QueryContext(ctx, sessQuery)
	if err != nil {
		return fmt.Errorf("reading sessions for rollups: %w", err)
	}
	metaBySession := make(map[int64]*sessMeta, 256)
	var allSessionIDs []int64
	for srows.Next() {
		var sid, aid, wid int64
		var createdAt string
		if err := srows.Scan(&sid, &aid, &createdAt, &wid); err != nil {
			srows.Close()
			return err
		}
		sm := metaBySession[sid]
		if sm == nil {
			sm = &sessMeta{agentID: aid, createdAt: createdAt}
			metaBySession[sid] = sm
			allSessionIDs = append(allSessionIDs, sid)
		}
		sm.workspaces = append(sm.workspaces, wid)
	}
	if err := srows.Err(); err != nil {
		srows.Close()
		return err
	}
	srows.Close()

	type sessUsageKey struct {
		day                  string
		agentID, workspaceID int64
		model                string
		sessionID            int64
	}
	type sessUsageRow struct {
		sessUsageKey
		messages        int64
		in, out, cr, cw int64
		cost            pricing.Amount
		reported        pricing.Amount
		estimated       pricing.Amount
		unpriced        canon.Usage
	}
	type sessEffortKey struct {
		day       string
		agentID   int64
		effort    string
		sessionID int64
	}
	type sessEffortRow struct {
		sessEffortKey
		requests        int64
		in, out, cr, cw int64
		cost            pricing.Amount
		reported        pricing.Amount
		estimated       pricing.Amount
		unpriced        canon.Usage
	}
	type dailyKey struct {
		day                  string
		agentID, workspaceID int64
		model                string
	}
	type dailyRow struct {
		dailyKey
		sessions, messages int64
		in, out, cr, cw    int64
		cost               pricing.Amount
		reported           pricing.Amount
		estimated          pricing.Amount
		unpriced           canon.Usage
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

	sessUsage := make(map[sessUsageKey]*sessUsageRow, len(allSessionIDs)*2)
	sessEffort := make(map[sessEffortKey]*sessEffortRow, len(allSessionIDs))
	sessionCosts := make(map[int64]*sessionCostRow, len(allSessionIDs))

	type pmKey struct{ provider, model string }
	pmCache := make(map[pmKey]string, 16)
	resolvePM := func(provider, model string) string {
		if provider == "" {
			return model
		}
		k := pmKey{provider, model}
		if v, ok := pmCache[k]; ok {
			return v
		}
		v := PricingModel(provider, model)
		pmCache[k] = v
		return v
	}

	var lastOccurred string
	var lastTime time.Time

	contextualPricer, supportsContext := pricer.(interface {
		ResolveAt(string, time.Time, int64) (pricing.Rate, pricing.Resolution, bool)
	})

	usageQuery := `
		SELECT
			COALESCE(m.created_at, ''),
			m.role, m.effort,
			m.provider, m.model, m.session_id,
			u.input_tokens, u.output_tokens, u.cache_read_tokens,
			u.cache_write_tokens, u.cache_write_1h_tokens,
			` + ReportedCostNanosExpr + `
		FROM message_usage u
		JOIN messages m ON m.id = u.message_id`
	if !full {
		usageQuery += ` WHERE m.session_id IN (SELECT session_id FROM dirty_sessions)`
	}

	rows, err := tx.QueryContext(ctx, usageQuery)
	if err != nil {
		return fmt.Errorf("reading usage for rollups: %w", err)
	}
	for rows.Next() {
		var msgCreatedAt, role, effort, provider, model string
		var sessionID int64
		var usage canon.Usage
		var reported sql.NullInt64
		if err := rows.Scan(&msgCreatedAt, &role, &effort,
			&provider, &model, &sessionID, &usage.InputTokens,
			&usage.OutputTokens, &usage.CacheReadTokens, &usage.CacheWriteTokens,
			&usage.CacheWrite1hTokens, &reported); err != nil {
			rows.Close()
			return err
		}
		sm := metaBySession[sessionID]
		if sm == nil {
			continue
		}
		occurredAt := msgCreatedAt
		if occurredAt == "" {
			occurredAt = sm.createdAt
		}
		day := dayOf(occurredAt)

		var cost CostResult
		total := usageTotal(usage)
		if reported.Valid && (reported.Int64 != 0 || total == 0) {
			amt := pricing.Amount(reported.Int64)
			cost.Amount, cost.Reported = amt, amt
		} else if total != 0 {
			pm := resolvePM(provider, model)
			var rate pricing.Rate
			var ok bool
			if supportsContext {
				if occurredAt != lastOccurred {
					lastOccurred = occurredAt
					lastTime = ParseCostTime(occurredAt)
				}
				input := max(usage.InputTokens, 0) + max(usage.CacheReadTokens, 0) + max(usage.CacheWriteTokens, 0)
				rate, _, ok = contextualPricer.ResolveAt(pm, lastTime, input)
			} else {
				rate, ok = pricer.Lookup(pm)
				if ok {
					input := max(usage.InputTokens, 0) + max(usage.CacheReadTokens, 0) + max(usage.CacheWriteTokens, 0)
					rate, _ = rate.ForInput(input)
				}
			}
			if !ok {
				cost.Unpriced = positiveUsage(usage)
			} else {
				amt, unpriced, perr := rate.PriceAmount(usage)
				if perr != nil {
					rows.Close()
					return fmt.Errorf("pricing usage: %w", perr)
				}
				cost.Amount, cost.Estimated, cost.Unpriced = amt, amt, unpriced
			}
		}

		for _, workspaceID := range sm.workspaces {
			sk := sessUsageKey{day: day, agentID: sm.agentID, workspaceID: workspaceID, model: model, sessionID: sessionID}
			su := sessUsage[sk]
			if su == nil {
				su = &sessUsageRow{sessUsageKey: sk}
				sessUsage[sk] = su
			}
			su.messages++
			su.in += usage.InputTokens
			su.out += usage.OutputTokens
			su.cr += usage.CacheReadTokens
			su.cw += usage.CacheWriteTokens
			if su.cost, err = su.cost.Add(cost.Amount); err != nil {
				rows.Close()
				return err
			}
			if su.reported, err = su.reported.Add(cost.Reported); err != nil {
				rows.Close()
				return err
			}
			if su.estimated, err = su.estimated.Add(cost.Estimated); err != nil {
				rows.Close()
				return err
			}
			addUsage(&su.unpriced, cost.Unpriced)

			if role == string(canon.RoleAssistant) {
				ek := sessEffortKey{day: dayOf(msgCreatedAt), agentID: sm.agentID, effort: effort, sessionID: sessionID}
				se := sessEffort[ek]
				if se == nil {
					se = &sessEffortRow{sessEffortKey: ek}
					sessEffort[ek] = se
				}
				se.requests++
				se.in += usage.InputTokens
				se.out += usage.OutputTokens
				se.cr += usage.CacheReadTokens
				se.cw += usage.CacheWriteTokens
				if se.cost, err = se.cost.Add(cost.Amount); err != nil {
					rows.Close()
					return err
				}
				if se.reported, err = se.reported.Add(cost.Reported); err != nil {
					rows.Close()
					return err
				}
				if se.estimated, err = se.estimated.Add(cost.Estimated); err != nil {
					rows.Close()
					return err
				}
				addUsage(&se.unpriced, cost.Unpriced)
			}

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
				rows.Close()
				return err
			}
			if sr.reported, err = sr.reported.Add(cost.Reported); err != nil {
				rows.Close()
				return err
			}
			if sr.estimated, err = sr.estimated.Add(cost.Estimated); err != nil {
				rows.Close()
				return err
			}
			addUsage(&sr.unpriced, cost.Unpriced)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	// Insert in PRIMARY KEY order so SQLite appends sequentially to B-tree leaves.
	sessUsageList := make([]*sessUsageRow, 0, len(sessUsage))
	for _, r := range sessUsage {
		sessUsageList = append(sessUsageList, r)
	}
	slices.SortFunc(sessUsageList, func(a, b *sessUsageRow) int {
		return cmp.Or(
			cmp.Compare(a.day, b.day),
			cmp.Compare(a.agentID, b.agentID),
			cmp.Compare(a.workspaceID, b.workspaceID),
			cmp.Compare(a.model, b.model),
			cmp.Compare(a.sessionID, b.sessionID),
		)
	})

	sdStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO rollup_session_days
			(day, agent_id, workspace_id, model, session_id,
			 messages, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
			 cost_nanos, cost_reported_nanos, cost_estimated_nanos,
			 unpriced_input_tokens, unpriced_output_tokens,
			 unpriced_cache_read_tokens, unpriced_cache_write_tokens)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer sdStmt.Close()
	for _, r := range sessUsageList {
		if _, err := sdStmt.ExecContext(ctx,
			r.day, r.agentID, r.workspaceID, r.model, r.sessionID,
			r.messages, r.in, r.out, r.cr, r.cw,
			int64(r.cost), int64(r.reported), int64(r.estimated),
			r.unpriced.InputTokens, r.unpriced.OutputTokens,
			r.unpriced.CacheReadTokens, r.unpriced.CacheWriteTokens); err != nil {
			return fmt.Errorf("writing session day: %w", err)
		}
	}

	sessEffortList := make([]*sessEffortRow, 0, len(sessEffort))
	for _, r := range sessEffort {
		sessEffortList = append(sessEffortList, r)
	}
	slices.SortFunc(sessEffortList, func(a, b *sessEffortRow) int {
		return cmp.Or(
			cmp.Compare(a.day, b.day),
			cmp.Compare(a.agentID, b.agentID),
			cmp.Compare(a.effort, b.effort),
			cmp.Compare(a.sessionID, b.sessionID),
		)
	})

	seStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO session_effort_daily
			(day, agent_id, effort, session_id, requests,
			 input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
			 cost_nanos, cost_reported_nanos, cost_estimated_nanos,
			 unpriced_input_tokens, unpriced_output_tokens,
			 unpriced_cache_read_tokens, unpriced_cache_write_tokens)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer seStmt.Close()
	for _, er := range sessEffortList {
		if _, err := seStmt.ExecContext(ctx,
			er.day, er.agentID, er.effort, er.sessionID, er.requests,
			er.in, er.out, er.cr, er.cw,
			int64(er.cost), int64(er.reported), int64(er.estimated),
			er.unpriced.InputTokens, er.unpriced.OutputTokens,
			er.unpriced.CacheReadTokens, er.unpriced.CacheWriteTokens); err != nil {
			return fmt.Errorf("writing session daily effort: %w", err)
		}
	}

	if full {
		daily := make(map[dailyKey]*dailyRow, 256)
		var dailyOrder []dailyKey
		for _, r := range sessUsageList {
			dk := dailyKey{day: r.day, agentID: r.agentID, workspaceID: r.workspaceID, model: r.model}
			d := daily[dk]
			if d == nil {
				d = &dailyRow{dailyKey: dk}
				daily[dk] = d
				dailyOrder = append(dailyOrder, dk)
			}
			d.sessions++
			d.messages += r.messages
			d.in += r.in
			d.out += r.out
			d.cr += r.cr
			d.cw += r.cw
			if d.cost, err = d.cost.Add(r.cost); err != nil {
				return err
			}
			if d.reported, err = d.reported.Add(r.reported); err != nil {
				return err
			}
			if d.estimated, err = d.estimated.Add(r.estimated); err != nil {
				return err
			}
			addUsage(&d.unpriced, r.unpriced)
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
		for _, dk := range dailyOrder {
			r := daily[dk]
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

		effortDaily := make(map[effortKey]*effortRow, 128)
		var effortOrder []effortKey
		for _, se := range sessEffortList {
			dk := effortKey{day: se.day, agentID: se.agentID, effort: se.effort}
			er := effortDaily[dk]
			if er == nil {
				er = &effortRow{effortKey: dk}
				effortDaily[dk] = er
				effortOrder = append(effortOrder, dk)
			}
			er.requests += se.requests
			er.in += se.in
			er.out += se.out
			er.cr += se.cr
			er.cw += se.cw
			if er.cost, err = er.cost.Add(se.cost); err != nil {
				return err
			}
			if er.reported, err = er.reported.Add(se.reported); err != nil {
				return err
			}
			if er.estimated, err = er.estimated.Add(se.estimated); err != nil {
				return err
			}
			addUsage(&er.unpriced, se.unpriced)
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
		for _, dk := range effortOrder {
			er := effortDaily[dk]
			if _, err := effortStmt.ExecContext(ctx, er.day, er.agentID, er.effort, er.requests,
				er.in, er.out, er.cr, er.cw,
				int64(er.cost), int64(er.reported), int64(er.estimated),
				er.unpriced.InputTokens, er.unpriced.OutputTokens,
				er.unpriced.CacheReadTokens, er.unpriced.CacheWriteTokens); err != nil {
				return fmt.Errorf("writing effort rollup: %w", err)
			}
		}
	} else {
		// Incremental: re-aggregate ONLY affected days in SQL directly from
		// rollup_session_days / session_effort_daily without scanning untouched
		// sessions' messages.
		for _, q := range []string{
			`DELETE FROM rollup_usage_daily WHERE day IN (SELECT day FROM ccpeek_dirty_days)`,
			`DELETE FROM rollup_effort_daily WHERE day IN (SELECT day FROM ccpeek_dirty_days)`,
			`INSERT INTO rollup_usage_daily
				(day, agent_id, workspace_id, model, sessions, messages,
				 input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
				 cost_usd, cost_reported_usd, cost_estimated_usd,
				 cost_nanos, cost_reported_nanos, cost_estimated_nanos,
				 unpriced_input_tokens, unpriced_output_tokens,
				 unpriced_cache_read_tokens, unpriced_cache_write_tokens, priced)
			 SELECT day, agent_id, workspace_id, model,
			        COUNT(DISTINCT session_id), SUM(messages),
			        SUM(input_tokens), SUM(output_tokens),
			        SUM(cache_read_tokens), SUM(cache_write_tokens),
			        CAST(SUM(cost_nanos) AS REAL) / 1000000000.0,
			        CAST(SUM(cost_reported_nanos) AS REAL) / 1000000000.0,
			        CAST(SUM(cost_estimated_nanos) AS REAL) / 1000000000.0,
			        SUM(cost_nanos), SUM(cost_reported_nanos), SUM(cost_estimated_nanos),
			        SUM(unpriced_input_tokens), SUM(unpriced_output_tokens),
			        SUM(unpriced_cache_read_tokens), SUM(unpriced_cache_write_tokens),
			        CASE WHEN SUM(unpriced_input_tokens) + SUM(unpriced_output_tokens) +
			                  SUM(unpriced_cache_read_tokens) + SUM(unpriced_cache_write_tokens) = 0
			             THEN 1 ELSE 0 END
			 FROM rollup_session_days
			 WHERE day IN (SELECT day FROM ccpeek_dirty_days)
			 GROUP BY day, agent_id, workspace_id, model`,
			`INSERT INTO rollup_effort_daily
				(day, agent_id, effort, requests,
				 input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
				 cost_nanos, cost_reported_nanos, cost_estimated_nanos,
				 unpriced_input_tokens, unpriced_output_tokens,
				 unpriced_cache_read_tokens, unpriced_cache_write_tokens)
			 SELECT day, agent_id, effort, SUM(requests),
			        SUM(input_tokens), SUM(output_tokens),
			        SUM(cache_read_tokens), SUM(cache_write_tokens),
			        SUM(cost_nanos), SUM(cost_reported_nanos), SUM(cost_estimated_nanos),
			        SUM(unpriced_input_tokens), SUM(unpriced_output_tokens),
			        SUM(unpriced_cache_read_tokens), SUM(unpriced_cache_write_tokens)
			 FROM session_effort_daily
			 WHERE day IN (SELECT day FROM ccpeek_dirty_days)
			 GROUP BY day, agent_id, effort`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("refreshing daily rollups: %w", err)
			}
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
		msgCounts := make(map[int64]int64, len(allSessionIDs))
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

		toolCounts := make(map[int64]int64, len(allSessionIDs))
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

		slices.Sort(allSessionIDs)
		for _, sid := range allSessionIDs {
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
	} else {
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
	if full && s.path != "" && s.path != ":memory:" {
		_, _ = s.db.ExecContext(ctx, `PRAGMA optimize`)
	}
	return nil
}
