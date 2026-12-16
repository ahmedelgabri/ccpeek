package db

import (
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

const (
	// ReportedCostNanosExpr is the canonical exact reported-cost read. All
	// usage queries alias message_usage as u. The REAL fallback supports rows
	// inserted by old embedders and tests; schema-v15 ingestion writes nanos.
	ReportedCostNanosExpr = `CASE WHEN u.reported_cost_usd IS NULL THEN NULL
		ELSE COALESCE(u.reported_cost_nanos,
		CAST(ROUND(u.reported_cost_usd * 1000000000) AS INTEGER)) END`
)

// CostResult keeps exact amount provenance and unpriced usage separate.
type CostResult struct {
	Amount    pricing.Amount
	Reported  pricing.Amount
	Estimated pricing.Amount
	Unpriced  canon.Usage
}

// EvaluateCost applies automatic reported-first pricing to one canonical usage
// row. Pricing is intentionally row-scoped so request tiers and effective dates
// cannot be selected from an aggregate that crossed a threshold or boundary.
func EvaluateCost(p Pricer, provider, model string, u canon.Usage) (CostResult, error) {
	var reported *pricing.Amount
	if u.ReportedCostUSD != nil {
		amount, err := pricing.AmountFromUSD(*u.ReportedCostUSD)
		if err != nil {
			return CostResult{}, err
		}
		reported = &amount
	}
	return EvaluateCostAt(p, provider, model, time.Time{}, u, reported)
}

// EvaluateCostAt is the exact storage-facing evaluator. Reported is already
// quantized at ingestion, and at selects historical cards when supported.
func EvaluateCostAt(p Pricer, provider, model string, at time.Time, u canon.Usage, reported *pricing.Amount) (CostResult, error) {
	var result CostResult
	total := usageTotal(u)
	if reported != nil && (*reported != 0 || total == 0) {
		result.Amount, result.Reported = *reported, *reported
		return result, nil
	}
	if total == 0 {
		return result, nil
	}

	pricingModel := PricingModel(provider, model)
	var rate pricing.Rate
	var ok bool
	if contextual, supportsContext := p.(interface {
		ResolveAt(string, time.Time, int64) (pricing.Rate, pricing.Resolution, bool)
	}); supportsContext {
		input := max(u.InputTokens, 0) + max(u.CacheReadTokens, 0) + max(u.CacheWriteTokens, 0)
		rate, _, ok = contextual.ResolveAt(pricingModel, at, input)
	} else {
		rate, ok = p.Lookup(pricingModel)
		if ok {
			input := max(u.InputTokens, 0) + max(u.CacheReadTokens, 0) + max(u.CacheWriteTokens, 0)
			rate, _ = rate.ForInput(input)
		}
	}
	if !ok {
		result.Unpriced = positiveUsage(u)
		return result, nil
	}
	amount, unpriced, err := rate.PriceAmount(u)
	if err != nil {
		return CostResult{}, err
	}
	result.Amount, result.Estimated, result.Unpriced = amount, amount, unpriced
	return result, nil
}

// ParseCostTime accepts both stored RFC3339 instants and price-card dates.
// A zero result means the row has no usable request time and current pricing
// semantics apply.
func ParseCostTime(value string) time.Time {
	// Fast path for the two canonical shapes stored in SQLite:
	// "2006-01-02T15:04:05Z" (20 bytes) and "2006-01-02" (10 bytes).
	if len(value) == 20 && value[4] == '-' && value[7] == '-' && value[10] == 'T' && value[13] == ':' && value[16] == ':' && value[19] == 'Z' {
		if y, ok := parse4Digits(value[0:4]); ok {
			if mo, ok := parse2Digits(value[5:7]); ok && mo >= 1 && mo <= 12 {
				if d, ok := parse2Digits(value[8:10]); ok && d >= 1 && d <= 31 {
					if h, ok := parse2Digits(value[11:13]); ok && h <= 23 {
						if mi, ok := parse2Digits(value[14:16]); ok && mi <= 59 {
							if s, ok := parse2Digits(value[17:19]); ok && s <= 59 {
								t := time.Date(y, time.Month(mo), d, h, mi, s, 0, time.UTC)
								// Validate calendar date (reject e.g. Feb 30).
								if t.Year() == y && int(t.Month()) == mo && t.Day() == d {
									return t
								}
							}
						}
					}
				}
			}
		}
	} else if len(value) == 10 && value[4] == '-' && value[7] == '-' {
		if y, ok := parse4Digits(value[0:4]); ok {
			if mo, ok := parse2Digits(value[5:7]); ok && mo >= 1 && mo <= 12 {
				if d, ok := parse2Digits(value[8:10]); ok && d >= 1 && d <= 31 {
					t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
					if t.Year() == y && int(t.Month()) == mo && t.Day() == d {
						return t
					}
				}
			}
		}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func parse2Digits(s string) (int, bool) {
	a, b := s[0]-'0', s[1]-'0'
	if a > 9 || b > 9 {
		return 0, false
	}
	return int(a)*10 + int(b), true
}

func parse4Digits(s string) (int, bool) {
	hi, ok1 := parse2Digits(s[0:2])
	lo, ok2 := parse2Digits(s[2:4])
	if !ok1 || !ok2 {
		return 0, false
	}
	return hi*100 + lo, true
}

func positiveUsage(u canon.Usage) canon.Usage {
	return canon.Usage{
		InputTokens:        max(u.InputTokens, 0),
		OutputTokens:       max(u.OutputTokens, 0),
		CacheReadTokens:    max(u.CacheReadTokens, 0),
		CacheWriteTokens:   max(u.CacheWriteTokens, 0),
		CacheWrite1hTokens: min(max(u.CacheWrite1hTokens, 0), max(u.CacheWriteTokens, 0)),
	}
}
