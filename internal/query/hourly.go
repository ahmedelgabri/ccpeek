package query

import (
	"context"
	"strings"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// ActivityWeek buckets timestamped transcript entries, not session updates.
// An overnight session can contribute to multiple hours but counts once.
type ActivityWeek struct {
	Since          string           `json:"since"`
	Until          string           `json:"until"`
	Hours          [7][24]int       `json:"hours"`
	Sessions       int              `json:"sessions"`
	Projects       int              `json:"projects"`
	Tokens         int64            `json:"tokens"`
	CostUSD        float64          `json:"costUSD"`
	UnpricedTokens int64            `json:"unpricedTokens"`
	Recent         []SessionSummary `json:"recent"`
}

const hourLayout = "2006-01-02T15"

func messageWindow(during string) (string, string, error) {
	if at, err := time.Parse(hourLayout, during); err == nil {
		return during, at.Add(time.Hour).Format(hourLayout), nil
	}
	first, last, span := strings.Cut(during, "..")
	if !span {
		last = first
	}
	if first == "" || last == "" || first > last || checkWindow(first, last) != nil {
		return "", "", badRequest("during must be a UTC date, date range (YYYY-MM-DD..YYYY-MM-DD), or hour (YYYY-MM-DDTHH)")
	}
	return first, exclusiveUntil(last), nil
}

func (s *Service) Hourly(ctx context.Context, until string) (*ActivityWeek, error) {
	rdb := s.store.ReadDB()
	if until == "" {
		// Anchor old archives at the latest record rather than a blank week.
		if err := rdb.QueryRowContext(ctx, `SELECT COALESCE(substr(NULLIF(MAX(created_at),''),1,10),date('now')) FROM messages`).Scan(&until); err != nil {
			return nil, err
		}
	}
	end, err := time.Parse(time.DateOnly, until)
	if err != nil {
		return nil, badRequest("until must be a YYYY-MM-DD date")
	}
	week := &ActivityWeek{Since: end.AddDate(0, 0, -6).Format(time.DateOnly), Until: until}
	after := exclusiveUntil(until)
	rows, err := rdb.QueryContext(ctx, `SELECT substr(created_at,1,13),count(*) FROM messages
 WHERE created_at>=? AND created_at<? GROUP BY 1`, week.Since, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket string
		var count int
		if err := rows.Scan(&bucket, &count); err != nil {
			return nil, err
		}
		at, err := time.Parse(hourLayout, bucket)
		if err != nil {
			continue
		}
		day := 6 - int(end.Sub(at.Truncate(24*time.Hour))/(24*time.Hour))
		week.Hours[day][at.Hour()] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	err = rdb.QueryRowContext(ctx, `WITH active AS (SELECT DISTINCT session_id FROM messages WHERE created_at>=? AND created_at<?)
 SELECT (SELECT COUNT(*) FROM active),COUNT(DISTINCT sw.workspace_id)
 FROM active JOIN session_workspaces sw ON sw.session_id=active.session_id`, week.Since, after).Scan(&week.Sessions, &week.Projects)
	if err != nil {
		return nil, err
	}
	var cost pricing.Amount
	err = rdb.QueryRowContext(ctx, `SELECT COALESCE(SUM(input_tokens+output_tokens+cache_read_tokens+cache_write_tokens),0),COALESCE(SUM(cost_nanos),0),
 COALESCE(SUM(unpriced_input_tokens+unpriced_output_tokens+unpriced_cache_read_tokens+unpriced_cache_write_tokens),0)
 FROM rollup_usage_daily WHERE day>=? AND day<?`, week.Since, after).Scan(&week.Tokens, &cost, &week.UnpricedTokens)
	if err != nil {
		return nil, err
	}
	week.CostUSD = cost.USD()
	week.Recent, err = s.Sessions(ctx, SessionsFilter{During: week.Since + ".." + until, Subagents: true, Activity: true, Limit: 18})
	return week, err
}
