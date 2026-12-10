// Package ingest is the agent-agnostic v2 pipeline: resolve roots, discover
// sources through adapters, hash-compare for incremental re-indexing, parse
// changed sources into per-file write transactions, resolve pending links,
// and regenerate derived facets.
//
// The pipeline never sees agent-specific shapes — adapters emit canonical
// records; everything here is uniform across agents.
package ingest

import (
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
)

// Options configures one pipeline run.
type Options struct {
	// Rebuild reparses available sources and preserves retained archive records.
	Rebuild bool
	// Prune removes rows whose source files no longer exist on disk.
	// Default is retention (deleted sources keep their data — that history
	// may exist nowhere else).
	Prune bool
	// ConfigRoots are explicit --root overrides per agent; they take
	// precedence over the agent's own env overrides and defaults.
	ConfigRoots map[canon.AgentSlug][]string
	// Getenv defaults to os.Getenv; injectable for tests.
	Getenv agent.Getenv
	// Home is the user's home directory for ~-expansion; defaults to
	// os.UserHomeDir.
	Home string
	// Progress, when non-nil, receives pipeline progress: one event per
	// root after discovery (Root=true, Total set) and one per source after
	// it is hashed. Callbacks run on the ingest goroutine — keep them
	// cheap and throttle any output on the consumer side.
	Progress func(Progress)
	// OnPass, when non-nil, brackets each pass: true when Run starts, false
	// when it returns — including the passes Watch drives itself, which a
	// caller outside this package cannot otherwise see. Watch announces
	// only the END of a pass that CHANGED something, so a consumer wanting
	// "is a pass running" had to INFER it from progress events and a
	// timeout; this states it. Like Progress, it runs on the ingest
	// goroutine: keep it cheap.
	OnPass func(running bool)
	// WatchPass runs after each successful watch pass, including unchanged
	// passes, so interrupted downstream scans can retry without new files.
	WatchPass func()
	// RefreshPricing downloads LiteLLM's price list (pricing.Fetch). When
	// set, WatchShared compares it with the prices in use once a day while
	// this process holds the watch lease; nil turns that check off.
	RefreshPricing func(context.Context) ([]byte, error)
	// PricingChecked is told the outcome of each automatic check.
	PricingChecked func(PricingUpdate, error)
}

// Progress is one pipeline progress event.
type Progress struct {
	Agent canon.AgentSlug
	// Root is true for root-discovery events; Path is then the root
	// directory and Total the number of sources discovered under it.
	Root  bool
	Path  string
	Total int
	// Seen/Changed count sources across the whole run so far.
	Seen    int
	Changed int
}

// Report summarizes one pipeline run.
type Report struct {
	RunID        int64
	Status       string // ok | partial
	FilesSeen    int
	FilesChanged int
	Sessions     int
	Messages     int
	ToolCalls    int
	Artifacts    int
	History      int
	Issues       []canon.Issue
	LinksPending int
	Duration     time.Duration
}

// Runner executes the pipeline over a fixed adapter set.
type Runner struct {
	store    *db.Store
	pricer   db.Pricer
	adapters []agent.Adapter

	discoveredMu sync.Mutex
	discovered   []agent.SourceRef
}

func (r *Runner) setDiscovered(sources []agent.SourceRef) {
	r.discoveredMu.Lock()
	r.discovered = sources
	r.discoveredMu.Unlock()
}

func (r *Runner) takeDiscovered() []agent.SourceRef {
	r.discoveredMu.Lock()
	out := r.discovered
	r.discovered = nil
	r.discoveredMu.Unlock()
	return out
}

// New builds a Runner. pricer prices the usage rollups regenerated after
// each run that changed data.
func New(store *db.Store, pricer db.Pricer, adapters ...agent.Adapter) *Runner {
	return &Runner{store: store, pricer: pricer, adapters: adapters}
}

type resolvedRoot struct {
	adapter agent.Adapter
	root    agent.Root
}

// Run executes one ingest pass.
func (r *Runner) Run(ctx context.Context, opts Options) (*Report, error) {
	// The bracket wraps the WHOLE pass, every return included — which is
	// why it lives here rather than at the call sites: Watch runs passes
	// nobody outside this package calls.
	if opts.OnPass != nil {
		opts.OnPass(true)
		defer opts.OnPass(false)
	}
	ctx, unlock, err := r.store.LockMaintenance(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	started := time.Now()
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Home == "" {
		opts.Home, _ = os.UserHomeDir()
	}

	report := &Report{}

	roots, rootIssues := r.resolveRoots(opts)
	report.Issues = append(report.Issues, rootIssues...)

	// Back up the archive and invalidate parser fingerprints before the pass.
	if opts.Rebuild {
		if err := r.store.PrepareRebuild(ctx); err != nil {
			return nil, err
		}
	}

	rootsJSON, _ := json.Marshal(rootSummary(roots))
	runID, err := r.store.StartRun(ctx, runMode(opts.Rebuild), string(rootsJSON))
	if err != nil {
		return nil, err
	}
	report.RunID = runID

	known, err := r.store.SourceSigs(ctx)
	if err != nil {
		return nil, r.fail(ctx, report, started, err)
	}

	incompleteRoots := map[agent.Root]bool{}
	var allDiscovered []agent.SourceRef
	for _, rr := range roots {
		if err := ctx.Err(); err != nil {
			return nil, r.fail(ctx, report, started, err)
		}
		sources, err := rr.adapter.Discover(ctx, rr.root)
		if err != nil {
			incompleteRoots[rr.root] = true
			var partial *agent.IncompleteDiscovery
			if errors.As(err, &partial) {
				report.Issues = append(report.Issues, partial.Issues...)
			} else {
				report.Issues = append(report.Issues, canon.Issue{
					Agent: rr.adapter.Slug(), Severity: canon.SeverityError,
					Category: "discover", SourcePath: rr.root.Path,
					Detail: err.Error(),
				})
				continue
			}
		}
		sort.Slice(sources, func(i, j int) bool { return sources[i].Path < sources[j].Path })
		allDiscovered = append(allDiscovered, sources...)
		if opts.Progress != nil {
			opts.Progress(Progress{
				Agent: rr.adapter.Slug(), Root: true, Path: rr.root.Path,
				Total: len(sources), Seen: report.FilesSeen, Changed: report.FilesChanged,
			})
		}

		if err := r.ingestSources(ctx, rr.adapter, sources, known, opts.Progress, report); err != nil {
			return nil, r.fail(ctx, report, started, err)
		}
	}
	r.setDiscovered(allDiscovered)

	if opts.Prune {
		pruned, err := r.store.PruneMissingSources(ctx, func(path string) bool {
			// An unavailable root is not evidence that its archive was deleted.
			// Only prune sources under roots that are still accessible now.
			covered := false
			for _, rr := range roots {
				if rr.root.Agent != known[path].Agent || incompleteRoots[rr.root] {
					continue
				}
				rel, err := filepath.Rel(rr.root.Path, path)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					continue
				}
				if info, err := os.Stat(rr.root.Path); err == nil && info.IsDir() {
					covered = true
					break
				}
			}
			if !covered {
				return true
			}
			_, err := os.Stat(path)
			if err != nil && !os.IsNotExist(err) {
				report.Issues = append(report.Issues, canon.Issue{Severity: canon.SeverityError, Category: "prune", SourcePath: path, Detail: err.Error()})
			}
			return !os.IsNotExist(err)
		})
		if err != nil {
			return nil, r.fail(ctx, report, started, err)
		}
		report.FilesChanged += pruned
	}

	report.LinksPending, err = r.reconcile(ctx, report.FilesChanged > 0)
	if err != nil {
		return nil, r.fail(ctx, report, started, err)
	}

	report.Status = "ok"
	if len(incompleteRoots) != 0 {
		report.Status = "partial"
	}
	for _, is := range report.Issues {
		if is.Severity == canon.SeverityError {
			report.Status = "partial"
			break
		}
	}
	report.Duration = time.Since(started)

	if err := r.store.InsertIssues(ctx, runID, report.Issues); err != nil {
		return nil, err
	}
	if err := r.store.FinishRun(ctx, runID, report.Status, started, r.counts(report), ""); err != nil {
		return nil, err
	}
	// Watch mode opens a run row per debounce fire, and nothing outside
	// --rebuild removed them: an all-day `ccpeek --watch` alongside an
	// active coding session grew ingest_runs and its issues without bound.
	// Trimming is best-effort — losing old telemetry must never fail a run
	// that otherwise succeeded.
	if _, err := r.store.TrimRuns(ctx, RunHistoryLimit); err != nil {
		report.Issues = append(report.Issues, canon.Issue{
			Severity: canon.SeverityWarn, Category: "store",
			Detail: fmt.Sprintf("trimming ingest run history: %v", err),
		})
	}
	if _, err := r.store.TrimChanges(ctx, db.ChangeRetention); err != nil {
		report.Issues = append(report.Issues, canon.Issue{
			Severity: canon.SeverityWarn, Category: "store",
			Detail: fmt.Sprintf("trimming the change feed: %v", err),
		})
	}
	return report, nil
}

// RunHistoryLimit is how many ingest runs are retained. `ccpeek ingest`
// lists ten by default, so this keeps well more than any surface shows.
const RunHistoryLimit = 100

// preparedSource holds the read-only filesystem checks (stat, safety, SHA-256)
// for one source so hashing can run concurrently ahead of single-writer SQLite
// ingestion while preserving deterministic source ordering.
type preparedSource struct {
	src            agent.SourceRef
	prior          db.SourceSig
	parseVersion   int
	versionChanged bool
	unchangedStat  bool
	safetyErr      error
	statSig        string
	hash           string
	sidecarHash    string
	hashErr        error
	cursor         agent.TailState
	haveCursor     bool
	prefixOK       bool
	tp             agent.TailParser
}

func prepareSource(a agent.Adapter, src agent.SourceRef, prior db.SourceSig) preparedSource {
	p := preparedSource{src: src, prior: prior, parseVersion: 1}
	if v, ok := a.(agent.ParseVersioner); ok && v.ParseVersion() > 0 {
		p.parseVersion = v.ParseVersion()
	}
	p.versionChanged = prior.ContentHash != "" && prior.ParseVersion != p.parseVersion

	statSig, statErr := statFingerprint(src)
	if !p.versionChanged && statErr == nil && statSig != "" && prior.StatSig == statSig {
		p.unchangedStat = true
		return p
	}
	if err := checkSourceSafety(src); err != nil {
		p.safetyErr = err
		return p
	}
	if statErr == nil {
		p.statSig = statSig
	}

	tp, tailable := a.(agent.TailParser)
	p.tp = tp
	if !p.versionChanged && tailable && prior.ParseState != "" && src.Kind == agent.SourceFile {
		if err := json.Unmarshal([]byte(prior.ParseState), &p.cursor); err == nil && p.cursor.Offset > 0 {
			p.haveCursor = true
		}
	}

	var err error
	if p.haveCursor {
		var resume []byte
		p.hash, resume, err = hashFileWithPrefix(src.Path, p.cursor.Offset, p.cursor.PrefixHash)
		if err == nil {
			p.hash, err = foldCompanions(p.hash, src.CompanionPaths, hashPath)
			if err == nil {
				p.hash = foldMetadataDigest(p.hash, src.MetadataDigest)
			}
		}
		if err == nil {
			p.sidecarHash, err = sidecarHash(src)
		}
		if err == nil && resume != nil && p.sidecarHash == p.cursor.SidecarHash {
			p.cursor.ResumeHash = resume
			p.prefixOK = true
		}
	} else {
		p.hash, err = hashSource(src)
		if err == nil && tailable {
			p.sidecarHash, err = sidecarHash(src)
		}
	}
	p.hashErr = err
	return p
}

// ingestSources overlaps filesystem statting, symlink safety checks, and
// SHA-256 hashing across worker goroutines while applying SQLite writes in
// deterministic source order on the caller goroutine.
func (r *Runner) ingestSources(ctx context.Context, a agent.Adapter, sources []agent.SourceRef, known map[string]db.SourceSig, progress func(Progress), report *Report) error {
	workers := min(runtime.GOMAXPROCS(0), 4)
	if workers <= 1 || len(sources) < 8 {
		for _, src := range sources {
			if err := ctx.Err(); err != nil {
				return err
			}
			report.FilesSeen++
			if err := r.applyPrepared(ctx, a, prepareSource(a, src, known[src.Path]), report); err != nil {
				report.Issues = append(report.Issues, canon.Issue{
					Agent: a.Slug(), Severity: canon.SeverityError,
					Category: "parse", SourcePath: src.Path,
					Detail: err.Error(),
				})
			}
			if progress != nil {
				progress(Progress{
					Agent: a.Slug(), Path: src.Path,
					Seen: report.FilesSeen, Changed: report.FilesChanged,
				})
			}
		}
		return nil
	}

	pctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type slot struct {
		idx int
		src agent.SourceRef
		ch  chan preparedSource
	}
	window := workers * 2
	jobs := make(chan slot, window)
	pending := make(chan slot, window)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range jobs {
				if pctx.Err() != nil {
					close(s.ch)
					continue
				}
				s.ch <- prepareSource(a, s.src, known[s.src.Path])
				close(s.ch)
			}
		}()
	}

	go func() {
		defer close(jobs)
		defer close(pending)
		for i, src := range sources {
			if pctx.Err() != nil {
				return
			}
			s := slot{idx: i, src: src, ch: make(chan preparedSource, 1)}
			select {
			case jobs <- s:
			case <-pctx.Done():
				return
			}
			select {
			case pending <- s:
			case <-pctx.Done():
				return
			}
		}
	}()

	var runErr error
	for s := range pending {
		if err := ctx.Err(); err != nil {
			runErr = err
			break
		}
		p, ok := <-s.ch
		if !ok {
			if err := ctx.Err(); err != nil {
				runErr = err
				break
			}
			continue
		}
		report.FilesSeen++
		if err := r.applyPrepared(ctx, a, p, report); err != nil {
			report.Issues = append(report.Issues, canon.Issue{
				Agent: a.Slug(), Severity: canon.SeverityError,
				Category: "parse", SourcePath: p.src.Path,
				Detail: err.Error(),
			})
		}
		if progress != nil {
			progress(Progress{
				Agent: a.Slug(), Path: p.src.Path,
				Seen: report.FilesSeen, Changed: report.FilesChanged,
			})
		}
	}
	cancel()
	// Drain remaining pending channels so feeder/workers never block.
	for range pending {
	}
	wg.Wait()
	return runErr
}

// ingestIfChanged applies the two-tier change check for one source: a
// cheap size+mtime fingerprint first (no bytes read on match — this is
// what keeps warm startups over multi-GB histories fast), then the
// content hash as the source of truth. Hash-check failures are recorded
// as warnings here, parse failures as errors by the caller.
func (r *Runner) ingestIfChanged(ctx context.Context, a agent.Adapter, src agent.SourceRef, prior db.SourceSig, report *Report) error {
	return r.applyPrepared(ctx, a, prepareSource(a, src, prior), report)
}

func (r *Runner) applyPrepared(ctx context.Context, a agent.Adapter, p preparedSource, report *Report) error {
	if p.unchangedStat {
		return nil // unchanged by stat and parser — skip without reading content
	}
	if p.safetyErr != nil {
		report.Issues = append(report.Issues, canon.Issue{
			Agent: a.Slug(), Severity: canon.SeverityWarn,
			Category: "io", SourcePath: p.src.Path,
			Detail: p.safetyErr.Error(),
		})
		return nil
	}
	if p.hashErr != nil {
		report.Issues = append(report.Issues, canon.Issue{
			Agent: a.Slug(), Severity: canon.SeverityWarn,
			Category: "io", SourcePath: p.src.Path,
			Detail: fmt.Sprintf("hashing failed: %v", p.hashErr),
		})
		return nil
	}

	if !p.versionChanged && p.prior.ContentHash == p.hash {
		// Identical bytes behind a new stat (e.g. rewritten in place):
		// refresh the fingerprint so the fast path works next run.
		return r.store.TouchSourceStat(ctx, p.src.Path, p.statSig)
	}

	report.FilesChanged++

	// Cursor-capable sources try an append parse first: only the bytes
	// added since the stored cursor are decoded and only new records are
	// written. A cursor the source can't resume from (rewritten prefix,
	// missing session row) falls back to a full parse, which records a
	// fresh cursor.
	if p.haveCursor && p.prefixOK {
		err := r.ingestTail(ctx, a, p.tp, p.src, p.cursor, p.hash, p.statSig, report)
		if err == nil {
			return nil
		}
		if !errors.Is(err, agent.ErrTailInvalid) && !errors.Is(err, db.ErrUnknownSession) {
			return err
		}
	}
	return r.ingestSource(ctx, a, p.src, p.hash, p.statSig, p.sidecarHash, p.parseVersion, report)
}

// hashFileWithPrefix hashes a whole file in one pass, additionally
// checking whether its first offset bytes still match wantPrefix. On a
// match it returns the marshaled state of a hasher that has consumed
// exactly those bytes, for the tail parser to resume; on a mismatch (or
// a file shorter than offset) resume is nil and only the full hash is
// meaningful.
func hashFileWithPrefix(path string, offset int64, wantPrefix string) (full string, resume []byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", nil, err
	}
	if !fi.Mode().IsRegular() {
		return "", nil, fmt.Errorf("skipping non-regular file %s", path)
	}

	prefixHasher := sha256.New()
	n, err := io.CopyN(prefixHasher, f, offset)
	if err != nil && err != io.EOF {
		return "", nil, err
	}
	prefixMatches := n == offset &&
		hex.EncodeToString(prefixHasher.Sum(nil)) == wantPrefix
	if prefixMatches {
		if m, ok := prefixHasher.(encoding.BinaryMarshaler); ok {
			resume, _ = m.MarshalBinary()
		}
	}

	// The prefix hasher continues into the full hash: Sum above did not
	// disturb its running state.
	if _, err := io.Copy(prefixHasher, f); err != nil {
		return "", nil, err
	}
	return hex.EncodeToString(prefixHasher.Sum(nil)), resume, nil
}

// ingestSource fully parses one changed source inside its own transaction.
func (r *Runner) ingestSource(ctx context.Context, a agent.Adapter, src agent.SourceRef, hash, statSig, sidecar string, parseVersion int, report *Report) error {
	w, err := r.store.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer w.Rollback()

	w.UsageSource(src.Path, parseVersion)
	// History sources reparse whole. Clear their prior rows in this same
	// transaction to keep re-ingest idempotent, including when a source was
	// emptied. A failed parse rolls the clear back with its other writes.
	// The explicit source signal is essential: unrelated sources must never
	// trigger the same-agent cleanup of legacy history without provenance.
	if src.HistorySnapshot {
		if err := w.ClearHistorySource(a.Slug(), src.Path); err != nil {
			return err
		}
	}
	sink := newSink(w, a.Slug(), src.Path, hash, false)
	parseState := ""
	if tp, ok := a.(agent.TailParser); ok {
		state, err := tp.ParseTail(ctx, src, agent.TailState{}, sink)
		if err != nil {
			sink.publishIssues(report) // terminal: keep the line-level detail
			return err
		}
		if state.Offset > 0 {
			state.SidecarHash = sidecar
		}
		parseState = marshalTailState(state)
	} else if err := a.Parse(ctx, src, sink); err != nil {
		sink.publishIssues(report)
		return err
	}
	if err := sink.reconcile(); err != nil {
		return err
	}
	if err := w.RecordSourceFile(src.Path, a.Slug(), hash, statSig, parseState, parseVersion); err != nil {
		return err
	}
	if err := w.Commit(); err != nil {
		return err
	}
	sink.commitTo(report)
	return nil
}

// ingestTail parses only the bytes appended since state, in its own
// transaction. Errors roll everything back, so a failed tail attempt
// leaves the source exactly as the last successful parse recorded it.
func (r *Runner) ingestTail(ctx context.Context, a agent.Adapter, tp agent.TailParser, src agent.SourceRef, state agent.TailState, hash, statSig string, report *Report) error {
	w, err := r.store.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer w.Rollback()

	parseVersion := 1
	if v, ok := a.(agent.ParseVersioner); ok && v.ParseVersion() > 0 {
		parseVersion = v.ParseVersion()
	}
	w.UsageSource(src.Path, parseVersion)
	sink := newSink(w, a.Slug(), src.Path, hash, true)
	newState, err := tp.ParseTail(ctx, src, state, sink)
	if err != nil {
		// Deliberately publishes nothing: the caller either re-parses the
		// source in full (which re-emits these diagnostics) or surfaces
		// the error itself.
		return err
	}
	if newState.Offset > 0 {
		newState.SidecarHash = state.SidecarHash
	}
	if err := w.RecordSourceFile(src.Path, a.Slug(), hash, statSig,
		marshalTailState(newState), parseVersion); err != nil {
		return err
	}
	if err := w.Commit(); err != nil {
		return err
	}
	sink.commitTo(report)
	return nil
}

// marshalTailState serializes a cursor for source_files.parse_state; a
// zero state (the source has no cursor semantics) stores as "".
func marshalTailState(state agent.TailState) string {
	if state.Offset == 0 {
		return ""
	}
	buf, err := json.Marshal(state)
	if err != nil {
		return ""
	}
	return string(buf)
}

func (r *Runner) resolveRoots(opts Options) ([]resolvedRoot, []canon.Issue) {
	var roots []resolvedRoot
	var issues []canon.Issue
	for _, a := range r.adapters {
		resolved := agent.ResolveRoots(a.Slug(), a.RootSpec(),
			opts.ConfigRoots[a.Slug()], opts.Getenv, opts.Home)
		for _, root := range resolved {
			if _, err := os.Stat(root.Path); err != nil {
				// A missing default root just means the agent isn't
				// installed; a missing explicit root is a user mistake that
				// must surface.
				if root.Origin != agent.RootFromDefault || !os.IsNotExist(err) {
					severity := canon.SeverityWarn
					if !os.IsNotExist(err) {
						severity = canon.SeverityError
					}
					issues = append(issues, canon.Issue{
						Agent: a.Slug(), Severity: severity,
						Category: "root", SourcePath: root.Path,
						Detail: fmt.Sprintf("root (%s) unavailable: %v", root.Origin, err),
					})
				}
				continue
			}
			roots = append(roots, resolvedRoot{adapter: a, root: root})
		}
	}
	return roots, issues
}

// linkRules collects the provenance rules from every adapter that
// declares them (agent.LinkRuler is optional — most agents keep no
// content-linked artifacts).
func (r *Runner) linkRules() []canon.LinkRule {
	var rules []canon.LinkRule
	for _, a := range r.adapters {
		if lr, ok := a.(agent.LinkRuler); ok {
			rules = append(rules, lr.LinkRules()...)
		}
	}
	return rules
}

func (r *Runner) counts(report *Report) db.RunCounts {
	var warns, errs int
	for _, is := range report.Issues {
		if is.Severity == canon.SeverityError {
			errs++
		} else {
			warns++
		}
	}
	return db.RunCounts{
		FilesSeen:       report.FilesSeen,
		FilesChanged:    report.FilesChanged,
		RecordsIndexed:  report.Sessions + report.Messages + report.ToolCalls + report.Artifacts + report.History,
		ParseFailures:   errs,
		UnresolvedLinks: report.LinksPending,
		WarningCount:    warns,
	}
}

// fail closes the run row and records what was collected before the
// failure.
//
// The bookkeeping deliberately runs on a DETACHED context. The most
// common way a run fails is cancellation — Ctrl-C or SIGTERM during the
// first pass over a large history — and writing the "failed" status with
// the very context that was just cancelled makes both statements fail
// instantly, leaving the row StartRun opened stuck at 'running' forever.
// A short deadline keeps a genuinely wedged database from hanging
// shutdown.
func (r *Runner) fail(ctx context.Context, report *Report, started time.Time, cause error) error {
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = r.store.InsertIssues(closeCtx, report.RunID, report.Issues)
	_ = r.store.FinishRun(closeCtx, report.RunID, "failed", started, r.counts(report), cause.Error())
	return cause
}

func runMode(rebuild bool) string {
	if rebuild {
		return "rebuild"
	}
	return "incremental"
}

func rootSummary(roots []resolvedRoot) []map[string]string {
	out := make([]map[string]string, 0, len(roots))
	for _, rr := range roots {
		out = append(out, map[string]string{
			"agent":  string(rr.root.Agent),
			"path":   rr.root.Path,
			"origin": string(rr.root.Origin),
		})
	}
	return out
}

// statFingerprint builds the cheap first-tier change signal: size+mtime
// for files, and a digest of sorted child (name, size, mtime) for
// directories. No content is read. An equal fingerprint means "assume
// unchanged"; anything else falls through to the content hash.
//
// A source's CompanionPaths are folded in, so a session split across two
// trees still re-indexes when either side moves.
func statFingerprint(src agent.SourceRef) (string, error) {
	sig, err := statSignature(src.Path, src.Kind == agent.SourceDir)
	if err != nil {
		return "", err
	}
	folded, err := foldCompanions(sig, src.CompanionPaths, statSignature)
	if err != nil {
		return "", err
	}
	if len(src.CompanionPaths) > 0 {
		folded = "c:" + folded
	}
	return foldMetadataDigest(folded, src.MetadataDigest), nil
}

func foldMetadataDigest(base, digest string) string {
	if digest == "" {
		return base
	}
	h := sha256.New()
	io.WriteString(h, base)
	h.Write([]byte{0, 'm', 0})
	io.WriteString(h, digest)
	return "m:" + hex.EncodeToString(h.Sum(nil))
}

// foldCompanions combines a source's own signature with its companions'
// into one. Both tiers of the change check fold companions identically —
// they have to, or the cheap stat tier would report "unchanged" for a
// source whose content the hash tier considers changed, and the file would
// stop re-indexing. per computes one path's signature.
//
// A companion that does not exist contributes an "absent" marker rather
// than an error: a session whose message directory has not been created
// yet is normal, and the directory appearing later has to register as a
// change.
func foldCompanions(base string, paths []string, per func(path string, isDir bool) (string, error)) (string, error) {
	if len(paths) == 0 {
		return base, nil
	}
	h := sha256.New()
	io.WriteString(h, base)
	for _, p := range paths {
		fi, err := os.Stat(p)
		switch {
		case os.IsNotExist(err):
			fmt.Fprintf(h, "\x01%s\x00absent", p)
			continue
		case err != nil:
			return "", err
		}
		sig, err := per(p, fi.IsDir())
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "\x01%s\x00%s", p, sig)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkSourceSafety rejects non-regular files (FIFOs, devices, sockets) and
// symlinks that escape the source's canonical agent root, preventing both
// arbitrary local file ingestion and infinite hangs while hashing special files.
func checkSourceSafety(src agent.SourceRef) error {
	canonRoot := ""
	if src.Root.Path != "" {
		r, err := filepath.EvalSymlinks(src.Root.Path)
		if err != nil {
			r = filepath.Clean(src.Root.Path)
		}
		canonRoot = r
	}
	checkOne := func(p string, allowDir, allowMissing bool) error {
		fi, err := os.Stat(p)
		if err != nil {
			if allowMissing && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if fi.IsDir() {
			if !allowDir {
				return fmt.Errorf("expected regular file, got directory: %s", p)
			}
		} else if !fi.Mode().IsRegular() {
			return fmt.Errorf("refusing non-regular file: %s", p)
		}
		if canonRoot != "" {
			resolved, err := filepath.EvalSymlinks(p)
			if err != nil {
				return err
			}
			if !isSubpath(canonRoot, resolved) {
				return fmt.Errorf("refusing symlink outside agent root %s: %s", src.Root.Path, p)
			}
		}
		if fi.IsDir() && canonRoot != "" {
			entries, err := os.ReadDir(p)
			if err != nil {
				return err
			}
			for _, e := range entries {
				child := filepath.Join(p, e.Name())
				cfi, err := os.Stat(child)
				if err != nil {
					if os.IsNotExist(err) {
						continue
					}
					return err
				}
				if cfi.IsDir() {
					continue
				}
				if !cfi.Mode().IsRegular() {
					return fmt.Errorf("refusing non-regular file: %s", child)
				}
				resolved, err := filepath.EvalSymlinks(child)
				if err != nil {
					return err
				}
				if !isSubpath(canonRoot, resolved) {
					return fmt.Errorf("refusing symlink outside agent root %s: %s", src.Root.Path, child)
				}
			}
		}
		return nil
	}
	if err := checkOne(src.Path, src.Kind == agent.SourceDir, false); err != nil {
		return err
	}
	for _, cp := range src.CompanionPaths {
		if err := checkOne(cp, true, true); err != nil {
			return err
		}
	}
	return nil
}

func isSubpath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func statSignature(path string, isDir bool) (string, error) {
	if !isDir {
		fi, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		if !fi.Mode().IsRegular() {
			return "", fmt.Errorf("refusing non-regular file: %s", path)
		}
		return fmt.Sprintf("f:%d:%d", fi.Size(), fi.ModTime().UnixNano()), nil
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(entries))
	infos := make(map[string]os.FileInfo, len(entries))
	for _, e := range entries {
		fi, err := os.Stat(filepath.Join(path, e.Name()))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		if fi.IsDir() || !fi.Mode().IsRegular() {
			continue
		}
		names = append(names, e.Name())
		infos[e.Name()] = fi
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		fi := infos[name]
		fmt.Fprintf(h, "%s\x00%d\x00%d\x01", name, fi.Size(), fi.ModTime().UnixNano())
	}
	return "d:" + hex.EncodeToString(h.Sum(nil)), nil
}

// sidecarHash fingerprints a source's external companions and MetadataDigest
// independently of its primary file bytes so tail-resume can detect when
// sidecar metadata moved and fall back to a full re-parse.
func sidecarHash(src agent.SourceRef) (string, error) {
	if len(src.CompanionPaths) == 0 && src.MetadataDigest == "" {
		return "", nil
	}
	folded, err := foldCompanions("", src.CompanionPaths, hashPath)
	if err != nil {
		return "", err
	}
	return foldMetadataDigest(folded, src.MetadataDigest), nil
}

// hashSource fingerprints a source: files (including per-session SQLite
// databases) by content, directories by sorted child names + contents, and
// any CompanionPaths folded in after the primary.
func hashSource(src agent.SourceRef) (string, error) {
	hash, err := hashPath(src.Path, src.Kind == agent.SourceDir)
	if err != nil {
		return "", err
	}
	folded, err := foldCompanions(hash, src.CompanionPaths, hashPath)
	if err != nil {
		return "", err
	}
	return foldMetadataDigest(folded, src.MetadataDigest), nil
}

func hashPath(path string, isDir bool) (string, error) {
	if isDir {
		return hashDir(path)
	}
	return hashFile(path)
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("refusing non-regular file: %s", path)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashDir(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		fi, err := os.Stat(filepath.Join(dir, e.Name()))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		if fi.Mode().IsRegular() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		io.WriteString(h, name)
		h.Write([]byte{0})
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return "", err // unreadable children must change the verdict, not vanish (v1 bug)
		}
		if _, err := io.Copy(h, f); err != nil {
			f.Close()
			return "", err
		}
		f.Close()
		h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
