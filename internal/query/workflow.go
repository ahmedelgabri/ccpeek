package query

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"strings"
)

// Workflow evidence is queried by its own coordinates — agent slug and the
// parent session's EXTERNAL id — never by joining sessions. A run's sources
// can be indexed before its parent transcript exists (or when it never
// will), and cp3 deliberately stored no placeholder session rows; a join
// here would hide exactly the evidence cp3 preserved.
//
// Raw record payloads are opt-in (full): they are the agent's native JSON,
// retained verbatim, and are not covered by the stored-content secret scan.

// WorkflowRun is one row of the `workflows` op: the runs observed for a
// parent session, summarized from whatever sources exist so far. Fields
// stay empty when no snapshot evidences them — an absent name is recorded
// absence, not an inferred state.
type WorkflowRun struct {
	RunID string `json:"runId"`
	Name  string `json:"name,omitempty"`
	// Summary is the run's recorded human description (the snapshot's
	// summary field), extracted from retained raw JSON — never parsed
	// out of the workflow script.
	Summary  string   `json:"summary,omitempty"`
	Status   string   `json:"status,omitempty"`
	Model    string   `json:"model,omitempty"`
	Phases   []string `json:"phases,omitempty"`
	Attempts []string `json:"attempts,omitempty"`
	// Kinds lists the source kinds present (snapshot, journal, metadata);
	// a run can legitimately hold a subset.
	Kinds []string `json:"kinds"`
	// Partial marks runs where at least one source's last observation was
	// incomplete: records may grow, and earlier retained rows still stand.
	Partial bool `json:"partial,omitempty"`
	// IndexedAt is the freshest observation time across the run's sources
	// — indexing freshness, never a native event time.
	IndexedAt string `json:"indexedAt"`
}

// WorkflowsFilter bounds the workflows op.
type WorkflowsFilter struct {
	Limit  int
	Offset int
}

// workflowSourceRow is one workflow_sources row as read internally.
type workflowSourceRow struct {
	id         int64
	kind       string
	attemptID  string
	partial    bool
	indexedAt  string
	sourcePath string
}

// workflowSources reads every source of one parent session for an agent,
// grouped by run id in stable order.
func (s *Service) workflowSources(ctx context.Context, agentSlug, sessionExternalID string) (map[string][]*workflowSourceRow, []string, error) {
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT ws.id, ws.run_id, ws.kind, ws.attempt_id, ws.partial, ws.indexed_at, ws.source_path
		FROM workflow_sources ws
		JOIN agents a ON a.id = ws.agent_id
		WHERE a.slug = ? AND ws.parent_session_external_id = ?
		ORDER BY ws.run_id, CASE ws.kind WHEN 'snapshot' THEN 0 WHEN 'journal' THEN 1 ELSE 2 END, ws.id`, agentSlug, sessionExternalID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	byRun := map[string][]*workflowSourceRow{}
	var order []string
	for rows.Next() {
		var src workflowSourceRow
		var runID string
		if err := rows.Scan(&src.id, &runID, &src.kind, &src.attemptID, &src.partial, &src.indexedAt, &src.sourcePath); err != nil {
			return nil, nil, err
		}
		if _, ok := byRun[runID]; !ok {
			order = append(order, runID)
		}
		byRun[runID] = append(byRun[runID], &src)
	}
	return byRun, order, rows.Err()
}

// runFacts extracts the snapshot-evidenced fields and attempt ids for one
// run's sources. Reading records rather than trusting source columns keeps
// the summary honest when a snapshot is absent or partial.
func (s *Service) runFacts(ctx context.Context, sources []*workflowSourceRow, run *WorkflowRun) error {
	ids := make([]any, len(sources))
	for i, src := range sources {
		ids[i] = src.id
	}
	attempts := map[string]bool{}
	for _, src := range sources {
		if src.attemptID != "" {
			attempts[src.attemptID] = true
		}
	}
	// The first snapshot source (lowest id) owns the run's summary and
	// declared phases — the same source the detail read uses.
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT kind, source_id, phase_title, label, status, model, attempt_id
		FROM workflow_records
		WHERE source_id IN (`+placeholders(len(sources))+`)
		ORDER BY CASE kind WHEN 'snapshot' THEN 0 ELSE 1 END, source_id, ordinal`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	snapshotSource := int64(-1)
	for rows.Next() {
		var kind, phaseTitle, label, status, model, attemptID string
		var sourceID int64
		if err := rows.Scan(&kind, &sourceID, &phaseTitle, &label, &status, &model, &attemptID); err != nil {
			return err
		}
		if kind == "snapshot" || kind == "phase" {
			if snapshotSource < 0 {
				snapshotSource = sourceID
			}
			if sourceID == snapshotSource {
				if kind == "snapshot" {
					run.Name, run.Status, run.Model = label, status, model
				} else {
					run.Phases = append(run.Phases, phaseTitle)
				}
			}
		}
		if attemptID != "" {
			attempts[attemptID] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if snapshotSource >= 0 {
		var err error
		if run.Summary, _, err = s.snapshotExtras(ctx, snapshotSource); err != nil {
			return err
		}
	}
	run.Attempts = sortedKeys(attempts)
	return nil
}

// snapshotExtras reads descriptive text that lives only in the retained
// raw snapshot — the run summary and each phase's detail — so the UI can
// name runs and phases without parsing the workflow script. A missing
// record or unparseable raw is absent evidence, not a read error.
func (s *Service) snapshotExtras(ctx context.Context, sourceID int64) (string, map[string]string, error) {
	var raw string
	err := s.store.ReadDB().QueryRowContext(ctx,
		`SELECT raw_json FROM workflow_records WHERE source_id = ? AND kind = 'snapshot' ORDER BY ordinal LIMIT 1`,
		sourceID).Scan(&raw)
	if err == sql.ErrNoRows {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	var snap struct {
		Summary string `json:"summary"`
		Phases  []struct {
			Title  string `json:"title"`
			Detail string `json:"detail"`
		} `json:"phases"`
	}
	if json.Unmarshal([]byte(raw), &snap) != nil {
		return "", nil, nil
	}
	var details map[string]string
	for _, p := range snap.Phases {
		if p.Detail != "" {
			if details == nil {
				details = map[string]string{}
			}
			details[p.Title] = p.Detail
		}
	}
	return snap.Summary, details, nil
}

// progressTiming fills StartedAt/DurationMs on a snapshot source's
// progress records from their retained raw JSON. The fields have no
// record column, and full=true stays opt-in for the whole payload.
func (s *Service) progressTiming(ctx context.Context, sourceID int64, view *WorkflowSourceView) error {
	byOrdinal := map[int]*WorkflowRecord{}
	for i := range view.Records {
		if view.Records[i].Kind == "progress" {
			byOrdinal[view.Records[i].Ordinal] = &view.Records[i]
		}
	}
	if len(byOrdinal) == 0 {
		return nil
	}
	rows, err := s.store.ReadDB().QueryContext(ctx,
		`SELECT ordinal, raw_json FROM workflow_records WHERE source_id = ? AND kind = 'progress'`, sourceID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ordinal int
		var raw string
		if err := rows.Scan(&ordinal, &raw); err != nil {
			return err
		}
		rec, ok := byOrdinal[ordinal]
		if !ok {
			continue
		}
		var p struct {
			StartedAt      *int64 `json:"startedAt"`
			LastProgressAt *int64 `json:"lastProgressAt"`
			DurationMs     *int64 `json:"durationMs"`
		}
		if json.Unmarshal([]byte(raw), &p) != nil {
			continue
		}
		rec.StartedAt, rec.LastProgressAt, rec.DurationMs = p.StartedAt, p.LastProgressAt, p.DurationMs
	}
	return rows.Err()
}

// filterResolvableTranscripts clears TranscriptID on records whose
// transcript session is not indexed for this agent. This is a display
// link check, not an identity join: workflow evidence stays keyed on
// agent + parent session external id and survives transcript absence.
func (s *Service) filterResolvableTranscripts(ctx context.Context, agentSlug string, detail *WorkflowDetail) error {
	set := map[string]bool{}
	for _, view := range detail.Sources {
		for _, rec := range view.Records {
			if rec.TranscriptID != "" {
				set[rec.TranscriptID] = true
			}
		}
	}
	for _, a := range detail.Attempts {
		if a.TranscriptID != "" {
			set[a.TranscriptID] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	ids := make([]any, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	found := map[string]bool{}
	// Attempts are uncapped. Bound each lookup below SQLite's variable
	// limit, leaving room for the agent parameter.
	const batchSize = 900
	for start := 0; start < len(ids); start += batchSize {
		batch := ids[start:min(start+batchSize, len(ids))]
		rows, err := s.store.ReadDB().QueryContext(ctx,
			`SELECT external_id FROM sessions WHERE agent_id = (SELECT id FROM agents WHERE slug = ?) AND external_id IN (`+placeholders(len(batch))+`)`,
			append([]any{agentSlug}, batch...)...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			found[id] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	for si := range detail.Sources {
		for ri := range detail.Sources[si].Records {
			rec := &detail.Sources[si].Records[ri]
			if rec.TranscriptID != "" && !found[rec.TranscriptID] {
				rec.TranscriptID = ""
			}
		}
	}
	for i := range detail.Attempts {
		if !found[detail.Attempts[i].TranscriptID] {
			detail.Attempts[i].TranscriptID = ""
		}
	}
	return nil
}

// workflowAttempts aggregates every stored record of a run by attempt id,
// uncapped. Descriptive fields take the first non-empty value in source
// order (snapshot, journal, metadata), matching the record view. Attempts
// are ordered by first journal occurrence, then snapshot progress order.
func (s *Service) workflowAttempts(ctx context.Context, sources []*workflowSourceRow) ([]WorkflowAttempt, error) {
	ids := make([]any, len(sources))
	for i, src := range sources {
		ids[i] = src.id
	}
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT ws.kind, COALESCE(NULLIF(r.attempt_id, ''), ws.attempt_id), r.kind, r.ordinal,
		       r.phase_title, r.label, r.status, r.model, r.transcript_external_id,
		       CASE r.kind WHEN 'progress' THEN r.raw_json ELSE '' END
		FROM workflow_records r JOIN workflow_sources ws ON ws.id = r.source_id
		WHERE r.source_id IN (`+placeholders(len(ids))+`)
		ORDER BY CASE ws.kind WHEN 'snapshot' THEN 0 WHEN 'journal' THEN 1 ELSE 2 END, ws.id, r.ordinal`, ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type order struct{ journal, progress int }
	byID := map[string]*WorkflowAttempt{}
	rank := map[string]*order{}
	var list []*WorkflowAttempt
	for rows.Next() {
		var srcKind, id, kind, phase, label, status, model, transcript, raw string
		var ordinal int
		if err := rows.Scan(&srcKind, &id, &kind, &ordinal, &phase, &label, &status, &model, &transcript, &raw); err != nil {
			return nil, err
		}
		if id == "" {
			continue
		}
		a, ok := byID[id]
		if !ok {
			a = &WorkflowAttempt{ID: id}
			byID[id], rank[id] = a, &order{math.MaxInt, math.MaxInt}
			list = append(list, a)
		}
		a.PhaseTitle = cmp.Or(a.PhaseTitle, phase)
		a.Label = cmp.Or(a.Label, label)
		a.Model = cmp.Or(a.Model, model)
		a.TranscriptID = cmp.Or(a.TranscriptID, transcript)
		switch {
		case srcKind == "journal":
			a.Events++
			if kind == "result" {
				a.Results++
			}
			rank[id].journal = min(rank[id].journal, ordinal)
		case kind == "progress":
			a.Status = cmp.Or(a.Status, status)
			rank[id].progress = min(rank[id].progress, ordinal)
			var p struct {
				StartedAt      *int64 `json:"startedAt"`
				LastProgressAt *int64 `json:"lastProgressAt"`
				DurationMs     *int64 `json:"durationMs"`
			}
			if a.StartedAt == nil && json.Unmarshal([]byte(raw), &p) == nil {
				a.StartedAt, a.LastProgressAt, a.DurationMs = p.StartedAt, p.LastProgressAt, p.DurationMs
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(list, func(x, y *WorkflowAttempt) int {
		rx, ry := rank[x.ID], rank[y.ID]
		return cmp.Or(cmp.Compare(rx.journal, ry.journal), cmp.Compare(rx.progress, ry.progress), strings.Compare(x.ID, y.ID))
	})
	out := make([]WorkflowAttempt, len(list))
	for i, a := range list {
		out[i] = *a
	}
	return out, nil
}

// SessionWorkflows is the `workflows` op: every observed run of one parent
// session, freshest observation first.
func (s *Service) SessionWorkflows(ctx context.Context, agentSlug, sessionExternalID string, f WorkflowsFilter) ([]WorkflowRun, error) {
	if agentSlug == "" || sessionExternalID == "" {
		return nil, badRequest("agent and session id are required")
	}
	if err := checkOffset(f.Offset); err != nil {
		return nil, err
	}
	if err := WorkflowsLimit.apply(&f.Limit); err != nil {
		return nil, err
	}
	byRun, order, err := s.workflowSources(ctx, agentSlug, sessionExternalID)
	if err != nil {
		return nil, err
	}
	// Page over runs ordered by freshest observation; the ORDER BY above
	// only stabilizes ids.
	runs := make([]WorkflowRun, 0, len(order))
	for _, runID := range order {
		sources := byRun[runID]
		run := WorkflowRun{RunID: runID}
		seen := map[string]bool{}
		for _, src := range sources {
			if !seen[src.kind] {
				run.Kinds = append(run.Kinds, src.kind)
				seen[src.kind] = true
			}
			run.Partial = run.Partial || src.partial
			if src.indexedAt > run.IndexedAt {
				run.IndexedAt = src.indexedAt
			}
		}
		runs = append(runs, run)
	}
	sortRuns(runs)
	// Bound the page without adding offset+limit: any non-negative int is
	// a valid offset, and the sum overflows near MaxInt.
	start := min(f.Offset, len(runs))
	page := runs[start : start+min(f.Limit, len(runs)-start)]
	for i := range page {
		if err := s.runFacts(ctx, byRun[page[i].RunID], &page[i]); err != nil {
			return nil, err
		}
	}
	return page, nil
}

// WorkflowPhase is one declared phase of a run, in declared order.
type WorkflowPhase struct {
	Index int    `json:"index"`
	Title string `json:"title"`
	// Detail is the declared description of the phase, kept in the raw
	// snapshot rather than a record column.
	Detail string `json:"detail,omitempty"`
}

// WorkflowRecord is one retained occurrence in the `workflow` op. Ordinal,
// Line and Offset are source coordinates; equal CallKeys are occurrences of
// a key, not proof of one logical call.
type WorkflowRecord struct {
	Ordinal      int    `json:"ordinal"`
	Kind         string `json:"kind"`
	Line         int    `json:"line,omitempty"`
	Offset       int64  `json:"offset,omitempty"`
	AttemptID    string `json:"attemptId,omitempty"`
	CallKey      string `json:"callKey,omitempty"`
	PhaseTitle   string `json:"phaseTitle,omitempty"`
	PhaseIndex   *int   `json:"phaseIndex,omitempty"`
	Label        string `json:"label,omitempty"`
	Status       string `json:"status,omitempty"`
	Model        string `json:"model,omitempty"`
	TranscriptID string `json:"transcriptId,omitempty"`
	// StartedAt, LastProgressAt and DurationMs are the snapshot's
	// recorded timing for progress records (epoch milliseconds),
	// extracted from retained raw JSON. Journals record no times;
	// these are evidence, not inferred durations.
	StartedAt      *int64 `json:"startedAt,omitempty"`
	LastProgressAt *int64 `json:"lastProgressAt,omitempty"`
	DurationMs     *int64 `json:"durationMs,omitempty"`
	// Raw is the native JSON, present only when the caller passes full.
	// It is verbatim retained evidence, not secret-scanned content.
	Raw json.RawMessage `json:"raw,omitempty"`
}

// WorkflowSourceView is one source of a run in the `workflow` op, with its
// records paged at the op's record limit.
type WorkflowSourceView struct {
	// SourceID is the archive's stable id for the source: the cursor key
	// for paging its records and the identity raw disclosure must use,
	// since ordinals repeat across sources.
	SourceID   int64  `json:"sourceId"`
	Kind       string `json:"kind"`
	AttemptID  string `json:"attemptId,omitempty"`
	Partial    bool   `json:"partial,omitempty"`
	IndexedAt  string `json:"indexedAt"`
	SourcePath string `json:"sourcePath"`
	// Total is the source's stored record count under the request's
	// attempt filter. Records holds one page in ordinal order from the
	// requested cursor; when more follow, Truncated is set and NextFrom
	// is the ordinal to pass as from for the next page.
	Total     int              `json:"total"`
	Truncated bool             `json:"truncated,omitempty"`
	NextFrom  *int             `json:"nextFrom,omitempty"`
	Records   []WorkflowRecord `json:"records"`
}

// WorkflowAttempt summarizes one attempt id from ALL its stored records,
// independent of any record page: status words derive from these counts,
// so a capped page can never turn a recorded result into "no result".
type WorkflowAttempt struct {
	ID           string `json:"id"`
	PhaseTitle   string `json:"phaseTitle,omitempty"`
	Label        string `json:"label,omitempty"`
	Model        string `json:"model,omitempty"`
	TranscriptID string `json:"transcriptId,omitempty"`
	// Status is the snapshot progress state recorded for the attempt.
	Status string `json:"status,omitempty"`
	// Events counts the attempt's journal occurrences; Results counts
	// those of kind result.
	Events  int `json:"events"`
	Results int `json:"results"`
	// Recorded snapshot timing (epoch ms), when the snapshot carries it.
	StartedAt      *int64 `json:"startedAt,omitempty"`
	LastProgressAt *int64 `json:"lastProgressAt,omitempty"`
	DurationMs     *int64 `json:"durationMs,omitempty"`
}

// WorkflowDetail is the `workflow` op: one run with its declared phases,
// uncapped attempt summaries, and every source's paged records.
type WorkflowDetail struct {
	RunID           string               `json:"runId"`
	ParentSessionID string               `json:"parentSessionId"`
	Name            string               `json:"name,omitempty"`
	Summary         string               `json:"summary,omitempty"`
	Status          string               `json:"status,omitempty"`
	Model           string               `json:"model,omitempty"`
	Phases          []WorkflowPhase      `json:"phases,omitempty"`
	Attempts        []WorkflowAttempt    `json:"attempts,omitempty"`
	Sources         []WorkflowSourceView `json:"sources"`
}

// WorkflowOptions bound the workflow op.
type WorkflowOptions struct {
	Full  bool // include native raw JSON per record
	Limit int  // max records returned per source
	// SourceID restricts the read to one source of the run (0 = all).
	SourceID int64
	// AttemptID restricts records to one attempt; sources owned by
	// another attempt are omitted, as are sources with no matching
	// records. Attempt summaries are only computed for unfiltered reads.
	AttemptID string
	// From is the inclusive ordinal cursor; ordinals are non-negative,
	// so 0 starts at the beginning.
	From int
}

// Workflow returns one observed run. ErrNotFound when no source evidences
// the run under this agent and parent session — including the common case
// where the parent session itself is not indexed.
func (s *Service) Workflow(ctx context.Context, agentSlug, sessionExternalID, runID string, opts WorkflowOptions) (*WorkflowDetail, error) {
	if agentSlug == "" || sessionExternalID == "" || runID == "" {
		return nil, badRequest("agent, session id and run id are required")
	}
	if err := WorkflowRecordsLimit.apply(&opts.Limit); err != nil {
		return nil, err
	}
	if opts.From < 0 || opts.SourceID < 0 {
		return nil, badRequest("from and source must be non-negative")
	}
	byRun, _, err := s.workflowSources(ctx, agentSlug, sessionExternalID)
	if err != nil {
		return nil, err
	}
	sources, ok := byRun[runID]
	if !ok {
		return nil, ErrNotFound
	}
	detail := &WorkflowDetail{RunID: runID, ParentSessionID: sessionExternalID, Sources: []WorkflowSourceView{}}
	snapshotSeen, sourceSeen := false, false
	for _, src := range sources {
		if opts.SourceID != 0 && src.id != opts.SourceID {
			continue
		}
		sourceSeen = true
		// An attempt filter skips sources another attempt owns and, in
		// shared sources (journal, snapshot), keeps that attempt's rows.
		where, args := `source_id = ?`, []any{src.id}
		if opts.AttemptID != "" {
			if src.attemptID != "" && src.attemptID != opts.AttemptID {
				continue
			}
			if src.attemptID == "" {
				where += ` AND attempt_id = ?`
				args = append(args, opts.AttemptID)
			}
		}
		view := WorkflowSourceView{
			SourceID: src.id, Kind: src.kind, AttemptID: src.attemptID, Partial: src.partial,
			IndexedAt: src.indexedAt, SourcePath: src.sourcePath, Records: []WorkflowRecord{},
		}
		if err := s.store.ReadDB().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM workflow_records WHERE `+where, args...).Scan(&view.Total); err != nil {
			return nil, err
		}
		if opts.AttemptID != "" && view.Total == 0 {
			continue
		}
		cols := `ordinal,kind,line,byte_offset,attempt_id,call_key,phase_title,phase_index,label,status,model,transcript_external_id`
		if opts.Full {
			cols += `,raw_json`
		}
		// One extra row tells whether another page follows and where.
		rows, err := s.store.ReadDB().QueryContext(ctx,
			`SELECT `+cols+` FROM workflow_records WHERE `+where+` AND ordinal >= ? ORDER BY ordinal LIMIT ?`,
			append(args, opts.From, opts.Limit+1)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var rec WorkflowRecord
			var phaseIndex sql.NullInt64
			dest := []any{&rec.Ordinal, &rec.Kind, &rec.Line, &rec.Offset, &rec.AttemptID,
				&rec.CallKey, &rec.PhaseTitle, &phaseIndex, &rec.Label, &rec.Status,
				&rec.Model, &rec.TranscriptID}
			var raw string
			if opts.Full {
				dest = append(dest, &raw)
			}
			if err := rows.Scan(dest...); err != nil {
				rows.Close()
				return nil, err
			}
			if phaseIndex.Valid {
				i := int(phaseIndex.Int64)
				rec.PhaseIndex = &i
			}
			if opts.Full {
				rec.Raw = json.RawMessage(raw)
			}
			view.Records = append(view.Records, rec)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		if len(view.Records) > opts.Limit {
			next := view.Records[opts.Limit].Ordinal
			view.NextFrom, view.Truncated = &next, true
			view.Records = view.Records[:opts.Limit]
		}
		if src.kind == "snapshot" {
			if err := s.progressTiming(ctx, src.id, &view); err != nil {
				return nil, err
			}
		}
		detail.Sources = append(detail.Sources, view)
	}
	if opts.SourceID != 0 && !sourceSeen {
		return nil, ErrNotFound
	}
	if opts.SourceID == 0 && opts.AttemptID == "" {
		if detail.Attempts, err = s.workflowAttempts(ctx, sources); err != nil {
			return nil, err
		}
	}
	// transcriptId means "a transcript session exists at this link", not
	// merely "the agent-<id> naming convention applies". Journal evidence
	// regularly outlives or precedes transcripts; surfacing a dead id as
	// a link would 404 the reader.
	if err := s.filterResolvableTranscripts(ctx, agentSlug, detail); err != nil {
		return nil, err
	}
	// Declared phases come from the snapshot source's phase records —
	// read in full regardless of the record cap, since a truncated record
	// page must not silently truncate the declared order. The FIRST
	// snapshot source (lowest id) supplies the run's summary, matching
	// the list read in runFacts.
	for _, src := range sources {
		if src.kind != "snapshot" || snapshotSeen {
			continue
		}
		snapshotSeen = true
		if err := s.store.ReadDB().QueryRowContext(ctx,
			`SELECT label, status, model FROM workflow_records WHERE source_id = ? AND kind = 'snapshot' ORDER BY ordinal LIMIT 1`,
			src.id).Scan(&detail.Name, &detail.Status, &detail.Model); err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		summary, details, err := s.snapshotExtras(ctx, src.id)
		if err != nil {
			return nil, err
		}
		detail.Summary = summary
		defer func() {
			for i := range detail.Phases {
				detail.Phases[i].Detail = details[detail.Phases[i].Title]
			}
		}()
		prows, err := s.store.ReadDB().QueryContext(ctx,
			`SELECT phase_index, phase_title FROM workflow_records WHERE source_id = ? AND kind = 'phase' ORDER BY ordinal`, src.id)
		if err != nil {
			return nil, err
		}
		for prows.Next() {
			var p WorkflowPhase
			var idx sql.NullInt64
			if err := prows.Scan(&idx, &p.Title); err != nil {
				prows.Close()
				return nil, err
			}
			if idx.Valid {
				p.Index = int(idx.Int64)
			}
			detail.Phases = append(detail.Phases, p)
		}
		if err := prows.Err(); err != nil {
			prows.Close()
			return nil, err
		}
		prows.Close()
	}
	return detail, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// sortRuns orders runs freshest-observation-first, run id ascending as
// the stable tiebreak.
func sortRuns(runs []WorkflowRun) {
	slices.SortFunc(runs, func(a, b WorkflowRun) int {
		if a.IndexedAt != b.IndexedAt {
			return strings.Compare(b.IndexedAt, a.IndexedAt)
		}
		return strings.Compare(a.RunID, b.RunID)
	})
}
