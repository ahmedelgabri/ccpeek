// Package query is the typed query service every surface consumes — web
// UI, `ccpeek query` CLI, /api/v1, and the MCP server. One implementation, many transports: anything the UI can show, an
// agent can fetch.
//
// Responses carry locators and data, never presentation URLs; the payload
// schema is versioned by the transports.
package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// exclusiveUntil converts an INCLUSIVE YYYY-MM-DD upper bound into the
// exclusive one the date comparisons use.
//
// "until" is inclusive on every transport. It used to be exclusive in the
// service, and only the web UI knew: it added a day client-side before
// sending. The CLI and MCP had no such helper, so the same nominal
// argument meant different ranges depending on who sent it, and an agent
// asking for "usage from the 1st to the 25th" silently lost the 25th.
func exclusiveUntil(until string) string {
	if until == "" {
		return ""
	}
	d, err := time.Parse("2006-01-02", until)
	if err != nil {
		// Transports validate the format; anything else passes through and
		// simply matches nothing rather than widening the range.
		return until
	}
	return d.AddDate(0, 0, 1).Format("2006-01-02")
}

// ErrNotFound marks lookups for entities that don't exist.
var ErrNotFound = errors.New("not found")

// ErrBadRequest marks caller mistakes (invalid filter values) as opposed
// to internal failures — transports map it to 400 vs 500.
var ErrBadRequest = errors.New("bad request")

func badRequest(detail string) error { return fmt.Errorf("%w: %s", ErrBadRequest, detail) }

// Service executes queries against the store.
type Service struct {
	store  *db.Store
	pricer db.Pricer
}

// New builds a Service.
func New(store *db.Store, pricer db.Pricer) *Service {
	return &Service{store: store, pricer: pricer}
}

// TokenTotals is a usage sum by token type.
type TokenTotals struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
}

// SessionSummary is one row of the primary `sessions` op.
type SessionSummary struct {
	Agent       string   `json:"agent"`
	ID          string   `json:"id"` // external id
	Title       string   `json:"title"`
	CreatedAt   string   `json:"createdAt"`
	ModifiedAt  string   `json:"modifiedAt"`
	CWD         string   `json:"cwd"`
	GitBranch   string   `json:"gitBranch,omitempty"`
	Messages    int      `json:"messages"`
	ToolCalls   int      `json:"toolCalls"`
	RecentTools []string `json:"recentTools,omitempty"`
	// Fractions of the recorded session span, omitted if any clock is missing or out of bounds.
	RecentToolPositions []float64 `json:"recentToolPositions,omitempty"`
	CostTotals
	// ParentID is set on a subagent's session: the session (or parent
	// subagent) that spawned it. SubagentType is the spawning agent type
	// (Explore, general-purpose, …). SubagentCount counts direct children.
	ParentID      string           `json:"parentId,omitempty"`
	SubagentType  string           `json:"subagentType,omitempty"`
	SubagentCount int              `json:"subagentCount,omitempty"`
	Children      []SessionSummary `json:"children,omitempty"` // only within a session's subagent tree
}

// CostTotals is priced usage: tokens by type and the automatic cost with
// its reported/estimated split. Embedded wherever usage is totalled, so
// the JSON stays flat.
type CostTotals struct {
	Tokens                TokenTotals `json:"tokens"`
	CostUSD               float64     `json:"costUSD"`
	CostUSDExact          string      `json:"costUSDExact"`
	CostReportedUSD       float64     `json:"costReportedUSD"`
	CostReportedUSDExact  string      `json:"costReportedUSDExact"`
	CostEstimatedUSD      float64     `json:"costEstimatedUSD"`
	CostEstimatedUSDExact string      `json:"costEstimatedUSDExact"`
	// UnpricedTokens counts tokens whose model the pricing table can't
	// resolve; when non-zero, CostUSD is a lower bound.
	UnpricedTokens     int64        `json:"unpricedTokens,omitempty"`
	UnpricedTokenTypes *TokenTotals `json:"unpricedTokenTypes,omitempty"`
}

// summaryColumns selects one SessionSummary row from `sessions se JOIN
// agents a`; scanSummary reads it. The session list, the session detail,
// and the detail's subagent list all read the same shape.
const summaryColumns = `a.slug, se.id, se.external_id, se.title,
	COALESCE(se.created_at, ''), COALESCE(se.modified_at, ''),
	se.cwd, se.git_branch,
	(SELECT COUNT(*) FROM messages m WHERE m.session_id = se.id),
	(SELECT COUNT(*) FROM tool_calls tc WHERE tc.session_id = se.id),
	COALESCE((SELECT p.external_id FROM session_relations r JOIN sessions p ON p.id = r.to_session_id
	          WHERE r.from_session_id = se.id AND r.kind = 'subagent_of'), ''),
	COALESCE((SELECT json_extract(r.evidence_json, '$.agentType') FROM session_relations r
	          WHERE r.from_session_id = se.id AND r.kind = 'subagent_of'), ''),
	(SELECT COUNT(*) FROM session_relations r WHERE r.to_session_id = se.id AND r.kind = 'subagent_of')`

// summaryRollupColumns extends summaryColumns with materialized session_rollups
// columns (aliased as sr) so clean sessions skip correlated message/tool counts
// and per-message Go pricing completely.
const summaryRollupColumns = `a.slug, se.id, se.external_id, se.title,
	COALESCE(se.created_at, ''), COALESCE(se.modified_at, ''),
	se.cwd, se.git_branch,
	CASE WHEN sr.session_id IS NOT NULL THEN sr.messages ELSE (SELECT COUNT(*) FROM messages m WHERE m.session_id = se.id) END,
	CASE WHEN sr.session_id IS NOT NULL THEN sr.tool_calls ELSE (SELECT COUNT(*) FROM tool_calls tc WHERE tc.session_id = se.id) END,
	COALESCE((SELECT p.external_id FROM session_relations r JOIN sessions p ON p.id = r.to_session_id
	          WHERE r.from_session_id = se.id AND r.kind = 'subagent_of'), ''),
	COALESCE((SELECT json_extract(r.evidence_json, '$.agentType') FROM session_relations r
	          WHERE r.from_session_id = se.id AND r.kind = 'subagent_of'), ''),
	(SELECT COUNT(*) FROM session_relations r WHERE r.to_session_id = se.id AND r.kind = 'subagent_of'),
	sr.session_id IS NOT NULL,
	COALESCE(sr.input_tokens, 0), COALESCE(sr.output_tokens, 0),
	COALESCE(sr.cache_read_tokens, 0), COALESCE(sr.cache_write_tokens, 0),
	COALESCE(sr.cost_nanos, 0), COALESCE(sr.cost_reported_nanos, 0), COALESCE(sr.cost_estimated_nanos, 0),
	COALESCE(sr.unpriced_input_tokens, 0), COALESCE(sr.unpriced_output_tokens, 0),
	COALESCE(sr.unpriced_cache_read_tokens, 0), COALESCE(sr.unpriced_cache_write_tokens, 0)`

const sessionRollupJoin = `LEFT JOIN session_rollups sr ON sr.session_id = se.id
	AND NOT EXISTS (SELECT 1 FROM dirty_sessions ds WHERE ds.session_id = se.id)`

func scanSummary(rows interface{ Scan(...any) error }, sum *SessionSummary, rowID *int64) error {
	return rows.Scan(&sum.Agent, rowID, &sum.ID, &sum.Title,
		&sum.CreatedAt, &sum.ModifiedAt, &sum.CWD, &sum.GitBranch,
		&sum.Messages, &sum.ToolCalls,
		&sum.ParentID, &sum.SubagentType, &sum.SubagentCount)
}

func scanSummaryWithRollup(rows interface{ Scan(...any) error }, sum *SessionSummary, rowID *int64) (hasRollup bool, err error) {
	_, hasRollup, err = scanSummaryWithRollupAcc(rows, sum, rowID)
	return hasRollup, err
}

func scanSummaryWithRollupAcc(rows interface{ Scan(...any) error }, sum *SessionSummary, rowID *int64) (acc costAcc, hasRollup bool, err error) {
	var totalNanos, repNanos, estNanos pricing.Amount
	var unpIn, unpOut, unpCR, unpCW int64
	if err := rows.Scan(&sum.Agent, rowID, &sum.ID, &sum.Title,
		&sum.CreatedAt, &sum.ModifiedAt, &sum.CWD, &sum.GitBranch,
		&sum.Messages, &sum.ToolCalls,
		&sum.ParentID, &sum.SubagentType, &sum.SubagentCount,
		&hasRollup,
		&sum.Tokens.Input, &sum.Tokens.Output, &sum.Tokens.CacheRead, &sum.Tokens.CacheWrite,
		&totalNanos, &repNanos, &estNanos,
		&unpIn, &unpOut, &unpCR, &unpCW); err != nil {
		return costAcc{}, false, err
	}
	if hasRollup {
		acc = costAcc{
			tokens:    sum.Tokens,
			amount:    totalNanos,
			reported:  repNanos,
			estimated: estNanos,
		}
		if n := unpIn + unpOut + unpCR + unpCW; n > 0 {
			acc.unpriced = n
			acc.unpricedTypes = &TokenTotals{
				Input: unpIn, Output: unpOut, CacheRead: unpCR, CacheWrite: unpCW,
			}
		}
		sum.CostTotals = acc.totals()
	}
	return acc, hasRollup, nil
}

// CacheVersion returns a cheap fingerprint of the current archive state
// (ingest generation, pricing rollups, dirty sessions, scan findings, and user
// annotations) so the HTTP layer can serve repeat dashboard/explorer reads from
// an in-process response cache without serving stale data.
func (s *Service) CacheVersion(ctx context.Context) (string, error) {
	var gen, fp, full string
	var dirty, findings, ann int64
	err := s.store.ReadDB().QueryRowContext(ctx, `
		SELECT COALESCE((SELECT value FROM meta WHERE key = 'archive_generation'), '0'),
		       COALESCE((SELECT value FROM meta WHERE key = 'pricing_rollup_fingerprint'), ''),
		       COALESCE((SELECT value FROM meta WHERE key = 'rollups_full'), '0'),
		       (SELECT COUNT(*) FROM dirty_sessions),
		       (SELECT COUNT(*) FROM scan_findings),
		       (SELECT COUNT(*) FROM user_annotations)`).
		Scan(&gen, &fp, &full, &dirty, &findings, &ann)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s|%s|%s|%d|%d|%d|%s", gen, fp, full, dirty, findings, ann, time.Now().UTC().Format("2006-01")), nil
}

// rollupsMatchPricer reports whether materialized cost tables were built with
// the Service's active pricing fingerprint and are not flagged for a full rebuild.
func (s *Service) rollupsMatchPricer(ctx context.Context) bool {
	fp := db.PricerFingerprint(s.pricer)
	if fp == "" {
		return false
	}
	var stored, full string
	err := s.store.ReadDB().QueryRowContext(ctx, `
		SELECT COALESCE((SELECT value FROM meta WHERE key = 'pricing_rollup_fingerprint'), ''),
		       COALESCE((SELECT value FROM meta WHERE key = 'rollups_full'), '0')`).Scan(&stored, &full)
	return err == nil && full != "1" && stored == fp
}

// SessionsFilter narrows the sessions op.
type SessionsFilter struct {
	Agent   string // slug, "" = all
	Project string // workspace canonical path, "" = all
	Model   string // sessions with ≥1 message on this model
	Since   string // inclusive YYYY-MM-DD on modified_at
	Until   string // INCLUSIVE YYYY-MM-DD upper bound on modified_at
	During  string // UTC message hour, day or inclusive date range
	Query   string // substring on title
	// Subagents includes subagent sessions, which are otherwise hidden: a
	// parent can spawn dozens, and they read as noise beside the
	// conversations a person actually had. The parent's detail lists them.
	Subagents bool
	Activity  bool // include the most recent tool kinds in call order
	Limit     int
	Offset    int
}

const workspaceSessions = `SELECT sw.session_id FROM session_workspaces sw
 JOIN workspaces w ON w.id = sw.workspace_id WHERE w.canonical_path = ?`

// Sessions lists sessions newest-first — the primary op of the
// session-centric model.
func (s *Service) Sessions(ctx context.Context, f SessionsFilter) ([]SessionSummary, error) {
	if err := checkWindow(f.Since, f.Until); err != nil {
		return nil, err
	}
	if err := checkOffset(f.Offset); err != nil {
		return nil, err
	}
	if err := SessionsLimit.apply(&f.Limit); err != nil {
		return nil, err
	}
	var where []string
	var args []any
	if f.Agent != "" {
		where = append(where, `a.slug = ?`)
		args = append(args, f.Agent)
	}
	if f.Project != "" {
		// The column holds a canonical path, so the caller's must be
		// canonicalized to match it — otherwise ?project=/home/u/proj/
		// finds nothing while ?project=/home/u/proj finds everything.
		where = append(where, "se.id IN ("+workspaceSessions+")")
		args = append(args, db.CanonicalWorkspace(f.Project))
	}
	if f.Model != "" {
		where = append(where, `se.id IN (
			SELECT DISTINCT m.session_id FROM messages m WHERE m.model = ?)`)
		args = append(args, f.Model)
	}
	if f.Since != "" {
		where = append(where, `se.modified_at >= ?`)
		args = append(args, f.Since)
	}
	if f.Until != "" {
		where = append(where, `se.modified_at < ?`)
		args = append(args, exclusiveUntil(f.Until))
	}
	if f.During != "" {
		from, to, err := messageWindow(f.During)
		if err != nil {
			return nil, err
		}
		where = append(where, `se.id IN (SELECT session_id FROM messages WHERE created_at>=? AND created_at<?)`)
		args = append(args, from, to)
	}
	if f.Query != "" {
		// Escaped like every other LIKE filter in this package: a "%" or
		// "_" the user types is a literal, not a wildcard.
		where = append(where, `se.title LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(f.Query)+"%")
	}
	if !f.Subagents {
		where = append(where, `NOT EXISTS (SELECT 1 FROM session_relations r
			WHERE r.from_session_id = se.id AND r.kind = 'subagent_of')`)
	}
	clause := ""
	if len(where) > 0 {
		clause = "WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, f.Limit, f.Offset)

	if s.rollupsMatchPricer(ctx) {
		rows, err := s.store.ReadDB().QueryContext(ctx, fmt.Sprintf(`
			SELECT %s
			FROM sessions se
			JOIN agents a ON a.id = se.agent_id
			%s
			%s
			ORDER BY se.modified_at DESC, se.id DESC
			LIMIT ? OFFSET ?`, summaryRollupColumns, sessionRollupJoin, clause), args...)
		if err != nil {
			return nil, fmt.Errorf("listing sessions: %w", err)
		}
		return s.summariesWithRollups(ctx, rows, f.Activity)
	}

	rows, err := s.store.ReadDB().QueryContext(ctx, fmt.Sprintf(`
		SELECT %s
		FROM sessions se
		JOIN agents a ON a.id = se.agent_id
		%s
		ORDER BY se.modified_at DESC, se.id DESC
		LIMIT ? OFFSET ?`, summaryColumns, clause), args...)
	if err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}

	return s.summaries(ctx, rows, f.Activity)
}

// summariesWithRollups scans summaryRollupColumns rows and only runs Go-side
// pricing for rows that are dirty or not yet materialized in session_rollups.
func (s *Service) summariesWithRollups(ctx context.Context, rows *sql.Rows, activity bool) ([]SessionSummary, error) {
	defer rows.Close()
	var out []SessionSummary
	var activityIDs []int64
	var fallbackIDs []int64
	var fallbackIdx []int
	for rows.Next() {
		var sum SessionSummary
		var rowID int64
		hasRollup, err := scanSummaryWithRollup(rows, &sum, &rowID)
		if err != nil {
			return nil, err
		}
		if activity {
			activityIDs = append(activityIDs, rowID)
		}
		if !hasRollup {
			fallbackIDs = append(fallbackIDs, rowID)
			fallbackIdx = append(fallbackIdx, len(out))
		}
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(fallbackIDs) > 0 {
		fallbackSums := make([]SessionSummary, len(fallbackIDs))
		if err := s.attachCosts(ctx, fallbackIDs, fallbackSums); err != nil {
			return nil, err
		}
		for i, idx := range fallbackIdx {
			out[idx].CostTotals = fallbackSums[i].CostTotals
		}
	}
	return s.withActivity(ctx, activityIDs, out)
}

// summaries scans summaryColumns rows and attaches their costs.
func (s *Service) summaries(ctx context.Context, rows *sql.Rows, activity bool) ([]SessionSummary, error) {
	defer rows.Close()
	var out []SessionSummary
	var rowIDs []int64
	for rows.Next() {
		var sum SessionSummary
		var rowID int64
		if err := scanSummary(rows, &sum, &rowID); err != nil {
			return nil, err
		}
		out = append(out, sum)
		rowIDs = append(rowIDs, rowID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.attachCosts(ctx, rowIDs, out); err != nil {
		return nil, err
	}
	if activity {
		return s.withActivity(ctx, rowIDs, out)
	}
	return out, nil
}

// One bounded reverse index scan per session in a single page query. Neither
// large tool payloads nor the entire history belong on the session list.
func (s *Service) withActivity(ctx context.Context, ids []int64, page []SessionSummary) ([]SessionSummary, error) {
	if len(ids) == 0 {
		return page, nil
	}
	args := make([]any, len(ids))
	byID := make(map[int64]int, len(ids))
	for i, id := range ids {
		args[i] = id
		byID[id] = i
	}
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT se.id, (
			SELECT json_group_array(json_array(kind,coalesce(started_at,''))) FROM (
				SELECT kind,started_at FROM tool_calls WHERE session_id = se.id ORDER BY seq DESC LIMIT 20
			)
		)
		FROM sessions se WHERE se.id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing session activity: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var kinds []byte
		if err := rows.Scan(&id, &kinds); err != nil {
			return nil, err
		}
		session := &page[byID[id]]
		var calls [][2]string
		if err := json.Unmarshal(kinds, &calls); err != nil {
			return nil, err
		}
		slices.Reverse(calls)
		start, e1 := time.Parse(time.RFC3339, session.CreatedAt)
		end, e2 := time.Parse(time.RFC3339, session.ModifiedAt)
		timed := e1 == nil && e2 == nil && end.After(start)
		for _, call := range calls {
			session.RecentTools = append(session.RecentTools, call[0])
			if timed {
				at, err := time.Parse(time.RFC3339, call[1])
				if err != nil || at.Before(start) || at.After(end) {
					timed = false
					session.RecentToolPositions = nil
					continue
				}
				session.RecentToolPositions = append(session.RecentToolPositions, float64(at.Sub(start))/float64(end.Sub(start)))
			}
		}
	}
	return page, rows.Err()
}

// attachCost computes one session's token totals and auto-mode cost.
func (s *Service) attachCost(ctx context.Context, sessionRowID int64, sum *SessionSummary) error {
	one := []SessionSummary{*sum}
	if err := s.attachCosts(ctx, []int64{sessionRowID}, one); err != nil {
		return err
	}
	*sum = one[0]
	return nil
}

// attachCosts computes token totals and request-scoped cost for a whole page
// in one query. Rows stay independent so historical cards and context tiers
// remain correct.
func (s *Service) attachCosts(ctx context.Context, rowIDs []int64, sums []SessionSummary) error {
	accs := make([]costAcc, len(sums))
	byKey := make(map[string]*costAcc, len(rowIDs))
	for i, id := range rowIDs {
		byKey[strconv.FormatInt(id, 10)] = &accs[i]
	}
	if err := s.priceSessions(ctx, rowIDs, func(key string) *costAcc { return byKey[key] }); err != nil {
		return err
	}
	for i := range sums {
		sums[i].CostTotals = accs[i].totals()
	}
	return nil
}

// priceSessions prices the listed sessions' usage rows, keyed by session
// row id, into the accumulator slot returns (nil skips the row).
func (s *Service) priceSessions(ctx context.Context, rowIDs []int64, slot func(key string) *costAcc) error {
	if len(rowIDs) == 0 {
		return nil
	}
	args := make([]any, len(rowIDs))
	for i, id := range rowIDs {
		args[i] = id
	}
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT m.session_id, `+usageCostColumns+`
		FROM message_usage u
		JOIN messages m ON m.id = u.message_id
		JOIN sessions se ON se.id = m.session_id
		WHERE m.session_id IN (`+placeholders(len(rowIDs))+`)`, args...)
	if err != nil {
		return err
	}
	return s.priceUsageRows(rows, slot)
}

// usageCostColumns are the columns priceUsageRows reads after its key, from
// `message_usage u JOIN messages m JOIN sessions se`.
const usageCostColumns = `m.provider, m.model,
	COALESCE(m.created_at, se.created_at, ''),
	u.input_tokens, u.output_tokens, u.cache_read_tokens,
	u.cache_write_tokens, u.cache_write_1h_tokens,
	` + db.ReportedCostNanosExpr

// costAcc accumulates priced usage rows; totals() renders the result.
type costAcc struct {
	rows                        int
	tokens                      TokenTotals
	unpriced                    int64
	unpricedTypes               *TokenTotals
	amount, reported, estimated pricing.Amount
}

func (a *costAcc) add(other *costAcc) error {
	a.rows += other.rows
	a.tokens.Input += other.tokens.Input
	a.tokens.Output += other.tokens.Output
	a.tokens.CacheRead += other.tokens.CacheRead
	a.tokens.CacheWrite += other.tokens.CacheWrite
	var err error
	if a.amount, err = a.amount.Add(other.amount); err != nil {
		return err
	}
	if a.reported, err = a.reported.Add(other.reported); err != nil {
		return err
	}
	if a.estimated, err = a.estimated.Add(other.estimated); err != nil {
		return err
	}
	if other.unpricedTypes != nil {
		addUnpriced(&a.unpriced, &a.unpricedTypes, canon.Usage{
			InputTokens:      other.unpricedTypes.Input,
			OutputTokens:     other.unpricedTypes.Output,
			CacheReadTokens:  other.unpricedTypes.CacheRead,
			CacheWriteTokens: other.unpricedTypes.CacheWrite,
		})
	} else {
		a.unpriced += other.unpriced
	}
	return nil
}

func (a *costAcc) totals() CostTotals {
	return CostTotals{
		Tokens:                a.tokens,
		CostUSD:               a.amount.USD(),
		CostUSDExact:          a.amount.String(),
		CostReportedUSD:       a.reported.USD(),
		CostReportedUSDExact:  a.reported.String(),
		CostEstimatedUSD:      a.estimated.USD(),
		CostEstimatedUSDExact: a.estimated.String(),
		UnpricedTokens:        a.unpriced,
		UnpricedTokenTypes:    a.unpricedTypes,
	}
}

// priceUsageRows prices usage rows (a string key, then usageCostColumns)
// into the accumulator slot returns for each key; nil skips the row. It is
// the one place a usage row becomes a cost: sessions group by session,
// other reads by whatever key they select.
func (s *Service) priceUsageRows(rows *sql.Rows, slot func(key string) *costAcc) error {
	defer rows.Close()
	for rows.Next() {
		var key, provider, model, occurredAt string
		var usage canon.Usage
		var reported sql.NullInt64
		if err := rows.Scan(&key, &provider, &model, &occurredAt,
			&usage.InputTokens, &usage.OutputTokens, &usage.CacheReadTokens,
			&usage.CacheWriteTokens, &usage.CacheWrite1hTokens, &reported); err != nil {
			return err
		}
		acc := slot(key)
		if acc == nil {
			continue
		}
		acc.rows++
		acc.tokens.Input += usage.InputTokens
		acc.tokens.Output += usage.OutputTokens
		acc.tokens.CacheRead += usage.CacheReadTokens
		acc.tokens.CacheWrite += usage.CacheWriteTokens
		var reportedAmount *pricing.Amount
		if reported.Valid {
			amount := pricing.Amount(reported.Int64)
			reportedAmount = &amount
		}
		result, err := db.EvaluateCostAt(s.pricer, provider, model,
			db.ParseCostTime(occurredAt), usage, reportedAmount)
		if err != nil {
			return err
		}
		if acc.amount, err = acc.amount.Add(result.Amount); err != nil {
			return err
		}
		if acc.reported, err = acc.reported.Add(result.Reported); err != nil {
			return err
		}
		if acc.estimated, err = acc.estimated.Add(result.Estimated); err != nil {
			return err
		}
		addUnpriced(&acc.unpriced, &acc.unpricedTypes, result.Unpriced)
	}
	return rows.Err()
}

func addUnpriced(total *int64, breakdown **TokenTotals, u canon.Usage) {
	n := max(u.InputTokens, 0) + max(u.OutputTokens, 0) +
		max(u.CacheReadTokens, 0) + max(u.CacheWriteTokens, 0)
	if n == 0 {
		return
	}
	*total += n
	if *breakdown == nil {
		*breakdown = &TokenTotals{}
	}
	(*breakdown).Input += max(u.InputTokens, 0)
	(*breakdown).Output += max(u.OutputTokens, 0)
	(*breakdown).CacheRead += max(u.CacheReadTokens, 0)
	(*breakdown).CacheWrite += max(u.CacheWriteTokens, 0)
}

// Relation is one session-graph edge, viewed from a session.
type Relation struct {
	Kind      string `json:"kind"`
	Direction string `json:"direction"` // out: this→other, in: other→this
	SessionID string `json:"sessionId"` // the other endpoint's external id
	// AtSeq is the seq, in the PARENT session (the edge's target), of the
	// entry the child branched off after — a resumed session's last copied
	// entry, a forked agent's context end — when the agent records it.
	AtSeq *int `json:"atSeq,omitempty"`
}

// LinkedArtifact is an artifact attached to a session.
type LinkedArtifact struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Relation string `json:"relation"`
	Evidence string `json:"evidence"`
}

// SessionDetail is the `session` op: one session with everything related.
type SessionDetail struct {
	SessionSummary
	Relations []Relation       `json:"relations,omitempty"`
	Artifacts []LinkedArtifact `json:"artifacts,omitempty"`
	Models    []string         `json:"models,omitempty"`
	// Subagents lists the sessions this one spawned directly, oldest first.
	// SubagentTotal sums every descendant (subagents of subagents too):
	// the session's own cost covers only its own turns.
	Subagents     []SessionSummary `json:"subagents,omitempty"`
	SubagentTotal *SubagentTotal   `json:"subagentTotal,omitempty"`
	// Events counts the session's events by kind; list them with the
	// session-events op.
	Events map[string]int `json:"events,omitempty"`
	// Lines is the session's file churn, where change sizes are known.
	Lines *LineTotals `json:"lines,omitempty"`
}

// SubagentTotal is the usage and cost of all of a session's descendant
// subagent sessions taken together.
type SubagentTotal struct {
	Sessions int `json:"sessions"`
	Messages int `json:"messages"`
	CostTotals
}

// Session returns one session with its relations and linked artifacts.
func (s *Service) Session(ctx context.Context, agentSlug, externalID string) (*SessionDetail, error) {
	rowID, err := s.sessionRowID(ctx, agentSlug, externalID)
	if err != nil {
		return nil, err
	}

	detail := &SessionDetail{}
	var ignored int64
	if s.rollupsMatchPricer(ctx) {
		hasRollup, err := scanSummaryWithRollup(s.store.ReadDB().QueryRowContext(ctx, `
			SELECT `+summaryRollupColumns+`
			FROM sessions se JOIN agents a ON a.id = se.agent_id
			`+sessionRollupJoin+`
			WHERE se.id = ?`, rowID), &detail.SessionSummary, &ignored)
		if err != nil {
			return nil, err
		}
		if !hasRollup {
			if err := s.attachCost(ctx, rowID, &detail.SessionSummary); err != nil {
				return nil, err
			}
		}
	} else {
		err = scanSummary(s.store.ReadDB().QueryRowContext(ctx, `
			SELECT `+summaryColumns+`
			FROM sessions se JOIN agents a ON a.id = se.agent_id
			WHERE se.id = ?`, rowID), &detail.SessionSummary, &ignored)
		if err != nil {
			return nil, err
		}
		if err := s.attachCost(ctx, rowID, &detail.SessionSummary); err != nil {
			return nil, err
		}
	}
	if detail.ToolCalls > 0 {
		page, err := s.withActivity(ctx, []int64{rowID}, []SessionSummary{detail.SessionSummary})
		if err != nil {
			return nil, err
		}
		detail.SessionSummary = page[0]
	}
	if detail.SubagentCount > 0 {
		if err := s.attachSubagents(ctx, rowID, detail); err != nil {
			return nil, err
		}
	}
	if err := s.attachEventCounts(ctx, rowID, detail); err != nil {
		return nil, err
	}
	if err := s.attachLineTotals(ctx, rowID, detail); err != nil {
		return nil, err
	}

	// Only fork relations carry a branch point; skip the message lookup
	// for the rest.
	const branchSeq = `CASE WHEN json_extract(r.evidence_json, '$.branchUuid') <> '' THEN
		(SELECT m.seq FROM messages m
		 WHERE m.session_id = r.to_session_id
		   AND m.external_id = json_extract(r.evidence_json, '$.branchUuid')) END`
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT r.kind, 'out', other.external_id, `+branchSeq+`
		FROM session_relations r JOIN sessions other ON other.id = r.to_session_id
		WHERE r.from_session_id = ?
		UNION ALL
		SELECT r.kind, 'in', other.external_id, `+branchSeq+`
		FROM session_relations r JOIN sessions other ON other.id = r.from_session_id
		WHERE r.to_session_id = ?`, rowID, rowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rel Relation
		if err := rows.Scan(&rel.Kind, &rel.Direction, &rel.SessionID, &rel.AtSeq); err != nil {
			return nil, err
		}
		detail.Relations = append(detail.Relations, rel)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	arts, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT ar.kind, ar.name, ass.relation, ass.evidence
		FROM artifact_sessions ass
		JOIN artifacts ar ON ar.id = ass.artifact_id
		WHERE ass.session_id = ?
		ORDER BY ar.kind, ar.name`, rowID)
	if err != nil {
		return nil, err
	}
	defer arts.Close()
	for arts.Next() {
		var la LinkedArtifact
		if err := arts.Scan(&la.Kind, &la.Name, &la.Relation, &la.Evidence); err != nil {
			return nil, err
		}
		detail.Artifacts = append(detail.Artifacts, la)
	}
	if err := arts.Err(); err != nil {
		return nil, err
	}

	models, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT DISTINCT model FROM messages
		WHERE session_id = ? AND model <> '' ORDER BY model`, rowID)
	if err != nil {
		return nil, err
	}
	defer models.Close()
	for models.Next() {
		var m string
		if err := models.Scan(&m); err != nil {
			return nil, err
		}
		detail.Models = append(detail.Models, m)
	}
	return detail, models.Err()
}

// TranscriptMessage is one entry of the `transcript` op. ExternalID and
// ParentID expose the agent's native entry tree (Claude parentUuid, Pi
// id/parentId) so callers can render branches.
type TranscriptMessage struct {
	Seq         int    `json:"seq"`
	ExternalID  string `json:"externalId,omitempty"`
	ParentID    string `json:"parentId,omitempty"`
	Role        string `json:"role"`
	Kind        string `json:"kind"`
	CreatedAt   string `json:"createdAt"`
	Provider    string `json:"provider,omitempty"`
	Model       string `json:"model,omitempty"`
	IsSidechain bool   `json:"isSidechain,omitempty"`
	Text        string `json:"text"`
	// HTML is Text rendered as sanitized markdown; the HTTP layer fills it
	// for the web UI, the CLI/MCP transports leave it empty.
	HTML string `json:"html,omitempty"`
	// Content carries the raw agent payload only when the caller opts in.
	Content string `json:"content,omitempty"`
	// Thinking is the model's reasoning text, only when the caller opts in:
	// it is often longer than the reply itself.
	Thinking string `json:"thinking,omitempty"`
	// Images lists the entry's images; fetch one's bytes with MessageImage
	// (HTTP: .../transcript/{seq}/images/{index}).
	Images   []TranscriptImage `json:"images,omitempty"`
	Timeline *TimelineEntry    `json:"timeline,omitempty"`
}

// TranscriptImage describes one image of a transcript entry.
type TranscriptImage struct {
	Result    bool   `json:"result,omitempty"`
	Index     int    `json:"index"`
	MediaType string `json:"mediaType"`
}

// TranscriptOptions bound the transcript op (token-budget friendly).
type TranscriptOptions struct {
	FromSeq int
	Limit   int
	Full    bool // include raw content payloads
	// Thinking includes reasoning text. Off by default for the same reason
	// raw payloads are: token budget.
	Thinking bool
	Timeline bool
}

// Transcript returns a session's entries in seq order.
func (s *Service) Transcript(ctx context.Context, agentSlug, externalID string, opts TranscriptOptions) ([]TranscriptMessage, error) {
	// The bounds are checked before the session is looked up: a malformed
	// one is a caller mistake whether or not the session exists. The
	// transcript pages by seq rather than by offset, so there is no offset
	// to check — a negative from_seq is its own check, and used to pass
	// through to `m.seq >= -5`, returning the WHOLE transcript with a
	// success status on the CLI and MCP while HTTP answered 400.
	if err := TranscriptLimit.apply(&opts.Limit); err != nil {
		return nil, err
	}
	if err := checkSeq("from_seq", opts.FromSeq); err != nil {
		return nil, err
	}
	rowID, err := s.sessionRowID(ctx, agentSlug, externalID)
	if err != nil {
		return nil, err
	}
	contentExpr := "''"
	oversizedExpr := "0"
	metaExpr := "''"
	if opts.Full {
		contentExpr = "m.content"
	} else if opts.Timeline {
		// Messages with precomputed timeline_meta of '-' or 'r:<id>' need no
		// m.content read at all. Only rows with '' (unmigrated) or '+' fetch
		// m.content (capped at 512 KiB; larger rows use compactTimelineRaw).
		contentExpr = `CASE WHEN (m.timeline_meta = '' OR m.timeline_meta = '+') AND octet_length(m.content)<=524288 THEN m.content ELSE '' END`
		oversizedExpr = `CASE WHEN octet_length(m.content)>524288 AND NOT (m.timeline_meta LIKE 'r:%') THEN 1 ELSE 0 END`
		metaExpr = "m.timeline_meta"
	}
	thinkingExpr := "''"
	if opts.Thinking {
		thinkingExpr = "m.thinking_text"
	}
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT m.seq, m.external_id, m.parent_external_id,
		       m.role, m.kind, COALESCE(m.created_at, ''), m.provider, m.model,
		       m.is_sidechain, m.text_content, `+contentExpr+`, `+oversizedExpr+`, `+thinkingExpr+`, m.images_json, m.effort, `+metaExpr+`
		FROM messages m
		WHERE m.session_id = ? AND m.seq >= ?
		ORDER BY m.seq LIMIT ?`, rowID, opts.FromSeq, opts.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type oversizedRef struct {
		idx    int
		images string
		effort string
	}
	var out []TranscriptMessage
	var oversized []oversizedRef
	for rows.Next() {
		var tm TranscriptMessage
		var sidechain, isOversized int
		var text sql.NullString
		var content, images, effort, timelineMeta string
		if err := rows.Scan(&tm.Seq, &tm.ExternalID, &tm.ParentID,
			&tm.Role, &tm.Kind, &tm.CreatedAt, &tm.Provider,
			&tm.Model, &sidechain, &text, &content, &isOversized, &tm.Thinking, &images, &effort, &timelineMeta); err != nil {
			return nil, err
		}
		for i, ref := range imageRefs(images) {
			tm.Images = append(tm.Images, TranscriptImage{Index: i, MediaType: ref.MediaType})
		}
		tm.IsSidechain = sidechain != 0
		tm.Text = text.String
		if opts.Timeline {
			if isOversized != 0 {
				oversized = append(oversized, oversizedRef{idx: len(out), images: images, effort: effort})
			} else {
				tm.projectTimelineWithMeta(agentSlug, content, images, timelineMeta)
				tm.Timeline.Effort = effort
			}
		}
		if opts.Full {
			tm.Content = content
		}
		out = append(out, tm)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if opts.Timeline {
		for _, ref := range oversized {
			tm := &out[ref.idx]
			compact, err := s.compactTimelineRaw(ctx, rowID, tm.Seq, agentSlug, tm.Role, tm.Kind)
			if err != nil {
				return nil, err
			}
			tm.projectTimelineWithMeta(agentSlug, compact, ref.images, "+")
			tm.Timeline.Effort = ref.effort
		}
		if err := s.timelineDetails(ctx, rowID, out); err != nil {
			return nil, err
		}
		groupTimeline(out)
	}
	return out, nil
}

func (s *Service) sessionRowID(ctx context.Context, agentSlug, externalID string) (int64, error) {
	var id int64
	err := s.store.ReadDB().QueryRowContext(ctx, `
		SELECT se.id FROM sessions se
		JOIN agents a ON a.id = se.agent_id
		WHERE a.slug = ? AND se.external_id = ?`, agentSlug, externalID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: session %s/%s", ErrNotFound, agentSlug, externalID)
	}
	return id, err
}

// SessionMessageCount returns a session's message count without loading full
// session detail, relations, subagents, or pricing.
func (s *Service) SessionMessageCount(ctx context.Context, agentSlug, externalID string) (int, error) {
	rowID, err := s.sessionRowID(ctx, agentSlug, externalID)
	if err != nil {
		return 0, err
	}
	var n int
	err = s.store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id = ?`, rowID).Scan(&n)
	return n, err
}

// attachSubagents lists a session's direct subagents and totals all of
// its descendants.
func (s *Service) attachSubagents(ctx context.Context, rowID int64, detail *SessionDetail) error {
	useRollups := s.rollupsMatchPricer(ctx)
	cols := summaryColumns
	join := ""
	if useRollups {
		cols = summaryRollupColumns
		join = sessionRollupJoin
	}
	descendants, err := s.store.ReadDB().QueryContext(ctx, `
		WITH RECURSIVE d(id) AS (
			SELECT from_session_id FROM session_relations
			WHERE to_session_id = ? AND kind = 'subagent_of'
			UNION
			SELECT r.from_session_id FROM session_relations r JOIN d ON r.to_session_id = d.id
			WHERE r.kind = 'subagent_of'
		)
		SELECT `+cols+` FROM d JOIN sessions se ON se.id=d.id JOIN agents a ON a.id=se.agent_id
 `+join+`
 WHERE se.id<>? ORDER BY se.created_at,se.id`, rowID, rowID)
	if err != nil {
		return err
	}
	defer descendants.Close()
	total := &SubagentTotal{}
	var all []SessionSummary
	var accs []costAcc
	var fallbackIDs []int64
	var fallbackIdx []int
	for descendants.Next() {
		var id int64
		var child SessionSummary
		var acc costAcc
		hasRollup := false
		if useRollups {
			acc, hasRollup, err = scanSummaryWithRollupAcc(descendants, &child, &id)
		} else {
			err = scanSummary(descendants, &child, &id)
		}
		if err != nil {
			return err
		}
		if !hasRollup {
			fallbackIDs = append(fallbackIDs, id)
			fallbackIdx = append(fallbackIdx, len(all))
		}
		all = append(all, child)
		accs = append(accs, acc)
		total.Sessions++
		total.Messages += child.Messages
	}
	if err := descendants.Err(); err != nil {
		return err
	}
	if len(fallbackIDs) > 0 {
		byKey := make(map[string]*costAcc, len(fallbackIDs))
		for i, id := range fallbackIDs {
			byKey[strconv.FormatInt(id, 10)] = &accs[fallbackIdx[i]]
		}
		if err := s.priceSessions(ctx, fallbackIDs, func(key string) *costAcc { return byKey[key] }); err != nil {
			return err
		}
		for _, idx := range fallbackIdx {
			all[idx].CostTotals = accs[idx].totals()
		}
	}
	var totalAcc costAcc
	for i := range accs {
		if err := totalAcc.add(&accs[i]); err != nil {
			return err
		}
	}
	// Group after scanning: a child may have an earlier clock than its parent.
	byParent := make(map[string][]SessionSummary)
	for _, child := range all {
		byParent[child.ParentID] = append(byParent[child.ParentID], child)
	}
	var tree func(string) []SessionSummary
	tree = func(parent string) []SessionSummary {
		children := byParent[parent]
		delete(byParent, parent)
		for i := range children {
			children[i].Children = tree(children[i].ID)
		}
		return children
	}
	detail.Subagents = tree(detail.ID)
	total.CostTotals = totalAcc.totals()
	detail.SubagentTotal = total
	return nil
}
