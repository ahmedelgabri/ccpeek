package query

import (
	"context"
	"database/sql"
	"encoding/json"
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
	RunID    string   `json:"runId"`
	Name     string   `json:"name,omitempty"`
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
	if len(set) == 0 {
		return nil
	}
	ids := make([]any, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	rows, err := s.store.ReadDB().QueryContext(ctx,
		`SELECT external_id FROM sessions WHERE agent_id = (SELECT id FROM agents WHERE slug = ?) AND external_id IN (`+placeholders(len(ids))+`)`,
		append([]any{agentSlug}, ids...)...)
	if err != nil {
		return err
	}
	found := map[string]bool{}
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
	rows.Close()
	for si := range detail.Sources {
		for ri := range detail.Sources[si].Records {
			rec := &detail.Sources[si].Records[ri]
			if rec.TranscriptID != "" && !found[rec.TranscriptID] {
				rec.TranscriptID = ""
			}
		}
	}
	return nil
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
	end := len(runs)
	if f.Offset+f.Limit < end {
		end = f.Offset + f.Limit
	}
	page := runs[min(f.Offset, len(runs)):end]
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
// records capped at the op's record limit.
type WorkflowSourceView struct {
	Kind       string `json:"kind"`
	AttemptID  string `json:"attemptId,omitempty"`
	Partial    bool   `json:"partial,omitempty"`
	IndexedAt  string `json:"indexedAt"`
	SourcePath string `json:"sourcePath"`
	// Total is the source's stored record count; Records holds at most the
	// op limit, in ordinal order, and Truncated marks the difference.
	Total     int              `json:"total"`
	Truncated bool             `json:"truncated,omitempty"`
	Records   []WorkflowRecord `json:"records"`
}

// WorkflowDetail is the `workflow` op: one run with its declared phases and
// every source's bounded records.
type WorkflowDetail struct {
	RunID           string               `json:"runId"`
	ParentSessionID string               `json:"parentSessionId"`
	Name            string               `json:"name,omitempty"`
	Summary         string               `json:"summary,omitempty"`
	Status          string               `json:"status,omitempty"`
	Model           string               `json:"model,omitempty"`
	Phases          []WorkflowPhase      `json:"phases,omitempty"`
	Sources         []WorkflowSourceView `json:"sources"`
}

// WorkflowOptions bound the workflow op.
type WorkflowOptions struct {
	Full  bool // include native raw JSON per record
	Limit int  // max records returned per source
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
	byRun, _, err := s.workflowSources(ctx, agentSlug, sessionExternalID)
	if err != nil {
		return nil, err
	}
	sources, ok := byRun[runID]
	if !ok {
		return nil, ErrNotFound
	}
	detail := &WorkflowDetail{RunID: runID, ParentSessionID: sessionExternalID}
	snapshotSeen := false
	for _, src := range sources {
		view := WorkflowSourceView{
			Kind: src.kind, AttemptID: src.attemptID, Partial: src.partial,
			IndexedAt: src.indexedAt, SourcePath: src.sourcePath,
		}
		if err := s.store.ReadDB().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM workflow_records WHERE source_id = ?`, src.id).Scan(&view.Total); err != nil {
			return nil, err
		}
		cols := `ordinal,kind,line,byte_offset,attempt_id,call_key,phase_title,phase_index,label,status,model,transcript_external_id`
		if opts.Full {
			cols += `,raw_json`
		}
		rows, err := s.store.ReadDB().QueryContext(ctx,
			`SELECT `+cols+` FROM workflow_records WHERE source_id = ? ORDER BY ordinal LIMIT ?`, src.id, opts.Limit)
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
		if src.kind == "snapshot" {
			if err := s.progressTiming(ctx, src.id, &view); err != nil {
				return nil, err
			}
		}
		view.Truncated = len(view.Records) < view.Total
		detail.Sources = append(detail.Sources, view)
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
