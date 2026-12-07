package pricing

import (
	"sync/atomic"
	"time"
)

// Source is the price table one process uses. A long-lived process swaps
// it when the archive gets a new table, so it delegates every lookup to
// the current one. Work that must not mix two tables, such as a rollup
// rebuild, takes Current once and uses only that.
type Source struct{ table atomic.Pointer[Table] }

// NewSource starts with t.
func NewSource(t *Table) *Source {
	s := &Source{}
	s.table.Store(t)
	return s
}

// Current is the table in use.
func (s *Source) Current() *Table { return s.table.Load() }

// Set switches to t.
func (s *Source) Set(t *Table) { s.table.Store(t) }

func (s *Source) Lookup(model string) (Rate, bool) { return s.Current().Lookup(model) }

func (s *Source) Resolve(model string) (Rate, string, bool) { return s.Current().Resolve(model) }

func (s *Source) ResolveAt(model string, at time.Time, inputTokens int64) (Rate, Resolution, bool) {
	return s.Current().ResolveAt(model, at, inputTokens)
}

func (s *Source) Fingerprint() string { return s.Current().Fingerprint() }

func (s *Source) Provenance() (source, fetchedAt, algorithm string) {
	return s.Current().Provenance()
}
