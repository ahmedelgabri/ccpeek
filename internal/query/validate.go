package query

import (
	"fmt"
	"time"
)

// Filter validation lives HERE, not in a transport, because there are
// three transports and only one query layer. internal/api parsed and
// rejected malformed dates and negative limits; `ccpeek query` and the MCP
// server passed the same strings straight through. So
// `ccpeek query usage --since notadate` matched nothing and exited 3
// ("valid query, no results") while GET /api/v1/usage?since=notadate
// correctly answered 400 — the agent-facing surface being poorer than the
// UI's, which is the opposite of the point.
//
// query.Usage already validated its `group` this way; these are its
// siblings. What genuinely belongs to a transport is turning "10" into an
// int, which is all internal/api's params does now.

// checkWindow rejects a malformed Since/Until bound. Absent is fine: an
// unset window means "everything".
func checkWindow(since, until string) error {
	for _, b := range []struct{ name, value string }{
		{"since", since},
		{"until", until},
	} {
		if b.value == "" {
			continue
		}
		if _, err := time.Parse("2006-01-02", b.value); err != nil {
			return fmt.Errorf("%w: %s=%q (want a YYYY-MM-DD date)",
				ErrBadRequest, b.name, b.value)
		}
	}
	return nil
}

// checkOffset rejects a negative offset. Zero is not an error — it is how
// every filter spells "unset".
//
// The limit is NOT checked here: it belongs to Limit.apply, which every
// op calls anyway. Split across two calls, a negative limit was rejected
// only where the caller remembered both — and Blocks remembered one, so
// `ccpeek query blocks --limit -5` answered in full while the same limit
// on `sessions` was a 400.
func checkOffset(offset int) error {
	if offset < 0 {
		return fmt.Errorf("%w: offset=%d (want a non-negative integer)", ErrBadRequest, offset)
	}
	return nil
}

// checkSeq rejects a negative entry-sequence bound. Zero is "unset" here
// too: from_seq 0 starts at the first entry and to_seq 0 is unbounded, so
// only a negative value is a mistake — and a silent one, because
// `seq >= -5` matches every row and reads as a successful full answer.
func checkSeq(name string, seq int) error {
	if seq < 0 {
		return fmt.Errorf("%w: %s=%d (want a non-negative integer)", ErrBadRequest, name, seq)
	}
	return nil
}

// Limit is one op's page-size policy: the size applied when the caller
// omits limit, and the largest limit accepted. Both numbers are declared
// HERE and read by the ops registry that documents them to every
// transport, so an advertised bound and an enforced one cannot drift.
type Limit struct {
	Default int // applied when limit is unset (0 = unbounded)
	Max     int // largest accepted limit (0 = no ceiling)
}

// The per-op limits. They were seven inline pairs of magic numbers at
// seven call sites: impossible to compare side by side, and invisible to
// the transports that have to document them.
var (
	SessionsLimit   = Limit{Default: 50, Max: 500}
	TranscriptLimit = Limit{Default: 200, Max: 1000}
	SearchLimit     = Limit{Default: 20, Max: 100}
	CommandsLimit   = Limit{Default: 100, Max: 1000}
	BlocksLimit     = Limit{Default: 24, Max: 200}
	ArtifactsLimit  = Limit{Default: 100}
	HistoryLimit    = Limit{Default: 100}
	EventsLimit     = Limit{Default: 100, Max: 1000}
	ToolStatsLimit  = Limit{Default: 100, Max: 1000}
	WorkflowsLimit  = Limit{Default: 50, Max: 500}
	// WorkflowRecordsLimit caps the records returned PER SOURCE of a
	// workflow detail: a journal can legitimately hold its 100k-line
	// parse ceiling, and the answer must stay pageable.
	WorkflowRecordsLimit = Limit{Default: 500, Max: 5000}
	// Tools, usage and event stats answer in FULL unless the caller bounds
	// them: a session's tool list and an aggregate are bounded by their own
	// cardinality, and a partial aggregate is a wrong total.
	ToolsLimit      = Limit{}
	UsageLimit      = Limit{}
	EventStatsLimit = Limit{}
	ChangesLimit    = Limit{}
)

// apply turns a caller's limit into the one the query runs, IN PLACE:
// every op holds its limit in a filter field it then passes to SQL, so
// the resolved value belongs back where it came from. The four-line
// resolve-check-assign dance this replaces was written out at nine call
// sites.
//
// Zero — how every transport spells "unset" — takes the default. A
// NEGATIVE limit is refused here rather than in a separate paging check:
// it is a property of the limit, and the op that forgot to make the
// second call (Blocks) accepted `--limit -5`, which reaches SQL as the
// unbounded `LIMIT -1`.
//
// A limit ABOVE the ceiling is REFUSED, not capped. Silently returning
// 1000 of the 2000 transcript entries an agent asked for, with a success
// status and nothing saying otherwise, tells it the session ends there;
// the error names the ceiling instead, so the caller can page.
func (l Limit) apply(limit *int) error {
	switch {
	case *limit < 0:
		return fmt.Errorf("%w: limit=%d (want a non-negative integer)", ErrBadRequest, *limit)
	case *limit == 0:
		*limit = l.Default
	case l.Max > 0 && *limit > l.Max:
		return fmt.Errorf("%w: limit=%d exceeds the maximum of %d (omit limit for the default of %d, then page for the rest)",
			ErrBadRequest, *limit, l.Max, l.Default)
	}
	return nil
}
