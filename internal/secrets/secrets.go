// Package secrets scans indexed content for leaked credentials with
// gitleaks' default ruleset — across EVERY agent's transcripts and
// artifacts, not just Claude's: nothing else scans your Codex/OpenCode
// history for keys.
//
// Scanning is incremental: scan_state remembers the content hash each
// entity carried when it was last scanned, so a pass only re-runs the
// detector over sessions and artifacts whose hash moved (an active
// session, a fresh plan) and keeps stored findings for everything
// untouched. A session that only grew is scanned from its first changed
// message, read from the change feed: an append to a 100 MB session costs
// what the new messages cost, not the session. A full-corpus sweep on a
// large history costs minutes; the typical incremental pass, milliseconds.
//
// Findings are derived data (scan_findings); the user's ignore decisions
// live in user_annotations under agent-qualified natural keys
// ("message/<agent>/<session>" and "artifact/<agent>/<kind>/<name>",
// suffixed with "/<rule>/<line>"). Two agents can legitimately reuse an
// external session id or artifact name, so un-qualified keys would let
// one agent's scan delete or ignore the other's findings. A "/*" line
// suffix ignores every finding of a rule on an entity — the v1 importer
// writes those where v1's line numbering has no v2 equivalent.
package secrets

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zricethezav/gitleaks/v8/config"
	"github.com/zricethezav/gitleaks/v8/detect"
	"golang.org/x/sync/errgroup"

	"github.com/ahmedelgabri/ccpeek/internal/db"
)

// Finding is one detected secret.
type Finding struct {
	RuleID        string `json:"ruleId"`
	Description   string `json:"description"`
	EntityType    string `json:"entityType"` // message | artifact
	NaturalKey    string `json:"naturalKey"`
	MatchRedacted string `json:"matchRedacted"`
	Line          int    `json:"line"`
	Ignored       bool   `json:"ignored"`
}

// Report counts what a pass actually ran the detector over (entities
// whose stored scan state already matched were skipped).
type Report struct {
	SessionsScanned  int
	ArtifactsScanned int
	// SessionsFromTail counts the scanned sessions that only grew: just
	// their changed messages ran through the detector.
	SessionsFromTail int
	// SessionsRetried counts the sessions written to while they were
	// scanned. Their results were not saved; the next pass scans them
	// again.
	SessionsRetried int
}

// Scanner runs gitleaks over the store.
type Scanner struct {
	detector    *detect.Detector
	store       *db.Store
	fingerprint string
	workers     int
	// beforeSave runs between reading a session and saving its result,
	// so tests can write in that gap.
	beforeSave func(sessionKey string)
}

// New builds a Scanner with the default gitleaks ruleset. Detection is
// regex CPU work, so it runs on up to 8 cores; SetWorkers lowers that.
func New(store *db.Store) (*Scanner, error) {
	d, err := detect.NewDetectorDefaultConfig()
	if err != nil {
		return nil, fmt.Errorf("initializing secret detector: %w", err)
	}
	return &Scanner{detector: d, store: store, fingerprint: RulesFingerprint(), workers: min(runtime.GOMAXPROCS(0), 8)}, nil
}

// SetWorkers caps how many sessions or artifacts are scanned at once.
// Background scans use a low cap so they never take the whole machine.
func (sc *Scanner) SetWorkers(n int) { sc.workers = max(1, n) }

// RulesFingerprint identifies both the detector rules and stored-content scan algorithm.
func RulesFingerprint() string { return rulesFingerprint() }

var rulesFingerprint = sync.OnceValue(func() string {
	var deps []*debug.Module
	if info, ok := debug.ReadBuildInfo(); ok {
		deps = info.Deps
	}
	return fingerprintFor(deps)
})

// fingerprintFor leaves out the module sum on purpose. Vendored builds
// (Nix buildGoModule) record no sum, but module-mode builds do. With the
// sum in the hash, the same gitleaks version got two fingerprints, and
// each switch between those binaries re-scanned the whole archive.
func fingerprintFor(deps []*debug.Module) string {
	h := sha256.New()
	fmt.Fprint(h, "scan-v5-unescaped-tools-and-artifacts-scoped-opaque\n", config.DefaultConfig)
	for _, dep := range deps {
		if dep.Path == "github.com/zricethezav/gitleaks/v8" {
			fmt.Fprint(h, dep.Version)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Run scans entities whose content changed since their last scan,
// replaces their findings, and returns the complete stored findings set
// with ignored state resolved from user_annotations.
//
// Scans exclude each other but run while ingest writes. A session written
// to while it is scanned is not saved and is scanned again on the next pass
// (see saveFindings); the coverage this pass records is the archive as it
// was when sessions were listed.
func (sc *Scanner) Run(ctx context.Context) ([]Finding, Report, error) {
	var report Report
	ctx, unlock, err := sc.store.LockScan(ctx)
	if err != nil {
		return nil, report, err
	}
	defer unlock()
	if err := sc.store.SetMeta(ctx, "scan_incomplete", "1"); err != nil {
		return nil, report, err
	}

	state, err := sc.loadState(ctx)
	if err != nil {
		return nil, report, err
	}
	listed, err := sc.scanSessions(ctx, state, &report)
	if err != nil {
		return nil, report, err
	}
	if err := sc.scanArtifacts(ctx, state, &report); err != nil {
		return nil, report, err
	}
	dropped, err := sc.dropVanished(ctx, state)
	if err != nil {
		return nil, report, err
	}

	findings, err := sc.allFindings(ctx)
	if err != nil {
		return nil, report, err
	}
	tx, err := sc.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, report, err
	}
	defer tx.Rollback()
	// scan_feed_id is where the next pass reads the change feed from, and
	// scan_generation is the archive generation this scan covers. Both are
	// the moment sessions were listed: writes after it are not covered.
	// They move only here, once every listed session is saved: a killed
	// pass, or one that left a session for the next pass, keeps the old
	// position (scan_incomplete stays 1), and the next one reads a wider
	// window.
	if report.SessionsRetried == 0 {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO meta(key,value) VALUES
			('scan_completed_at',?),('scan_rules_fingerprint',?),('scan_incomplete','0'),('scan_feed_id',?),('scan_generation',?)`,
			time.Now().UTC().Format(time.RFC3339Nano), sc.fingerprint, strconv.FormatInt(listed.feedHead, 10), strconv.FormatInt(listed.generation, 10)); err != nil {
			return nil, report, err
		}
	}
	// Watch mode scans after every pass; only a pass that touched findings
	// is news to followers.
	if report.SessionsScanned+report.ArtifactsScanned+dropped > 0 {
		if err := db.RecordChange(ctx, tx, db.ChangeScan); err != nil {
			return nil, report, err
		}
	}
	return findings, report, tx.Commit()
}

// RunFull forgets all scan state and findings first, forcing a complete
// re-scan (`ccpeek scan --full` — e.g. after a gitleaks ruleset update,
// which changes what a scan would find without changing any content
// hash).
func (sc *Scanner) RunFull(ctx context.Context) ([]Finding, Report, error) {
	ctx, unlock, err := sc.store.LockScan(ctx)
	if err != nil {
		return nil, Report{}, err
	}
	defer unlock()
	tx, err := sc.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, Report{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO meta(key,value) VALUES ('scan_incomplete','1')`); err != nil {
		return nil, Report{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM scan_state`); err != nil {
		return nil, Report{}, fmt.Errorf("clearing scan state: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM scan_findings`); err != nil {
		return nil, Report{}, fmt.Errorf("clearing findings: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, Report{}, err
	}
	return sc.Run(ctx)
}

// scanEntity is one scan_state row plus a liveness mark: entities still
// unseen after both scan passes have vanished from the index.
type scanEntity struct {
	hash string
	seen bool
}

// stateKey joins entity type and key with a separator no slug/id
// contains, so one map serves both entity types.
func stateKey(entityType, entityKey string) string {
	return entityType + "\x00" + entityKey
}

func (sc *Scanner) loadState(ctx context.Context) (map[string]*scanEntity, error) {
	rows, err := sc.store.ReadDB().QueryContext(ctx,
		`SELECT entity_type, entity_key, content_hash FROM scan_state`)
	if err != nil {
		return nil, fmt.Errorf("reading scan state: %w", err)
	}
	defer rows.Close()
	state := map[string]*scanEntity{}
	for rows.Next() {
		var typ, key, hash string
		if err := rows.Scan(&typ, &key, &hash); err != nil {
			return nil, err
		}
		state[stateKey(typ, key)] = &scanEntity{hash: hash}
	}
	return state, rows.Err()
}

// markChanged records that an entity exists and reports whether its
// content moved since the last scan (or was never scanned), with the hash
// it was last scanned at ("" when never).
func markChanged(state map[string]*scanEntity, entityType, entityKey, hash string) (changed bool, previous string) {
	if st, ok := state[stateKey(entityType, entityKey)]; ok {
		st.seen = true
		if st.hash == hash {
			return false, st.hash
		}
		previous, st.hash = st.hash, hash
		return true, previous
	}
	state[stateKey(entityType, entityKey)] = &scanEntity{hash: hash, seen: true}
	return true, ""
}

// scanSessions scans every session whose content moved and returns the
// change-feed position its listing is consistent with.
// listing is the moment scanSessions listed the sessions.
type listing struct {
	feedHead   int64 // the change feed's newest row
	generation int64 // the archive generation
}

func (sc *Scanner) scanSessions(ctx context.Context, state map[string]*scanEntity, report *Report) (listing, error) {
	type sessionRow struct {
		id             int64
		external, hash string
		key            string // agent-qualified: slug/external_id
		from           int    // first message seq to scan; 0 is all of them
		writes         int64  // session_writes when listed
	}
	var listed listing
	// One read transaction: the feed window, the generation and the
	// listing must describe the same moment, or a change landing between
	// them could be stored as scanned without its messages ever reaching
	// the detector.
	tx, err := sc.store.ReadDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return listed, err
	}
	defer tx.Rollback()
	window, err := readFeedWindow(ctx, tx)
	if err != nil {
		return listed, err
	}
	listed.feedHead = window.head
	if err := tx.QueryRowContext(ctx,
		`SELECT CAST(COALESCE((SELECT value FROM meta WHERE key = 'archive_generation'), '0') AS INTEGER)`).Scan(&listed.generation); err != nil {
		return listed, fmt.Errorf("reading the archive generation: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT se.id, a.slug, se.external_id, se.content_hash, COALESCE(sw.n, 0)
		FROM sessions se JOIN agents a ON a.id = se.agent_id
		LEFT JOIN session_writes sw ON sw.session_id = se.id`)
	if err != nil {
		return listed, fmt.Errorf("listing sessions: %w", err)
	}
	var changed []sessionRow
	for rows.Next() {
		var s sessionRow
		var slug string
		if err := rows.Scan(&s.id, &slug, &s.external, &s.hash, &s.writes); err != nil {
			rows.Close()
			return listed, err
		}
		s.hash = sc.fingerprint + ":" + s.hash
		s.key = slug + "/" + s.external
		moved, previous := markChanged(state, "session", s.key, s.hash)
		if !moved {
			continue
		}
		// A session scanned before, under these rules, whose every change
		// since was its tail: only messages from the first changed one
		// need the detector. Anything else is scanned whole.
		if strings.HasPrefix(previous, sc.fingerprint+":") {
			s.from = window.tailFrom(s.key)
		}
		changed = append(changed, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return listed, err
	}
	if err := tx.Commit(); err != nil {
		return listed, err
	}

	// Detection is regex CPU work and dominates the pass; a full sweep is
	// single-threaded minutes vs parallel tens of seconds. Stream sessions
	// through a continuous worker pool into batched SQLite commits so a slow
	// session never stalls other workers at a chunk barrier, and writes
	// overlap with ongoing detection.
	const sessionSaveBatch = 32
	var scanned, fromTail, retried int
	if len(changed) > 0 {
		pctx, cancel := context.WithCancel(ctx)
		defer cancel()

		workers := min(sc.workers, len(changed))
		jobs := make(chan sessionRow, workers*2)
		results := make(chan findingWrite, workers*2)

		var (
			wg      sync.WaitGroup
			errOnce sync.Once
			scanErr error
		)
		setErr := func(err error) {
			errOnce.Do(func() {
				scanErr = err
				cancel()
			})
		}

		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for s := range jobs {
					if pctx.Err() != nil {
						return
					}
					findings, err := sc.detectSessionMessages(pctx, s.id, "message/"+s.key, s.from)
					if err != nil {
						setErr(err)
						return
					}
					if sc.beforeSave != nil {
						sc.beforeSave(s.key)
					}
					fw := findingWrite{
						findingType:    "message",
						naturalKey:     "message/" + s.key,
						stateType:      "session",
						stateEntityKey: s.key,
						hash:           s.hash,
						fromLine:       s.from,
						findings:       findings,
						session:        &listedSession{s.id, s.writes},
						fromTail:       s.from > 0,
					}
					select {
					case results <- fw:
					case <-pctx.Done():
						return
					}
				}
			}()
		}

		go func() {
			defer close(jobs)
			for _, s := range changed {
				select {
				case jobs <- s:
				case <-pctx.Done():
					return
				}
			}
		}()

		go func() {
			wg.Wait()
			close(results)
		}()

		batch := make([]findingWrite, 0, sessionSaveBatch)
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			nSaved, nTail, nRetried, err := sc.saveFindingsBatch(ctx, batch)
			if err != nil {
				return err
			}
			scanned += nSaved
			fromTail += nTail
			retried += nRetried
			batch = batch[:0]
			return nil
		}

		var saveErr error
		for fw := range results {
			batch = append(batch, fw)
			if len(batch) >= sessionSaveBatch {
				if err := flush(); err != nil {
					saveErr = err
					cancel()
					break
				}
			}
		}
		// Drain results if we exited early so workers cannot block on send.
		for range results {
		}
		if saveErr != nil {
			return listed, saveErr
		}
		if scanErr != nil {
			return listed, scanErr
		}
		if err := flush(); err != nil {
			return listed, err
		}
	}
	report.SessionsScanned = scanned
	report.SessionsFromTail = fromTail
	report.SessionsRetried = retried
	return listed, nil
}

// feedWindow is what the change feed says happened to sessions since the
// last complete scan.
type feedWindow struct {
	head int64
	// complete: the last scan recorded its feed position and the feed
	// still holds every change after it.
	complete bool
	// tails maps a session key to the first message seq that changed, for
	// sessions whose every change in the window was a tail change.
	tails map[string]int
}

// tailFrom is the first message seq to scan for a changed session; 0
// (scan it whole) unless the window shows only tail changes for it.
func (w feedWindow) tailFrom(key string) int {
	if !w.complete {
		return 0
	}
	return w.tails[key]
}

func readFeedWindow(ctx context.Context, tx *sql.Tx) (feedWindow, error) {
	var w feedWindow
	var oldest, head sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MIN(id), MAX(id) FROM changes`).Scan(&oldest, &head); err != nil {
		return w, fmt.Errorf("reading the change feed: %w", err)
	}
	w.head = head.Int64
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'scan_feed_id'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return w, nil
	}
	if err != nil {
		return w, err
	}
	cursor, err := strconv.ParseInt(raw, 10, 64)
	// Past the head: the archive was restored or replaced. Before the
	// oldest retained row: changes were trimmed. Either way the window
	// cannot be trusted.
	if err != nil || cursor > w.head || (oldest.Valid && oldest.Int64 > cursor+1) {
		return w, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT agent, external_id, MIN(from_seq),
		       MAX(kind <> ? OR from_seq IS NULL)
		FROM changes
		WHERE id > ? AND id <= ? AND external_id <> ''
		GROUP BY agent, external_id`, db.ChangeSessionTail, cursor, w.head)
	if err != nil {
		return w, fmt.Errorf("reading the change feed: %w", err)
	}
	defer rows.Close()
	w.tails = map[string]int{}
	for rows.Next() {
		var agent, external string
		var from sql.NullInt64
		var whole bool
		if err := rows.Scan(&agent, &external, &from, &whole); err != nil {
			return w, err
		}
		if !whole && from.Valid {
			w.tails[agent+"/"+external] = int(from.Int64)
		}
	}
	w.complete = true
	return w, rows.Err()
}

// scanBatchSize bounds how many rows each paging query returns. Detection
// is regex work over every row — an open cursor for a big session's whole
// scan would pin a read-pool connection; paging releases it between
// batches.
const (
	scanBatchSize  = 500
	scanBatchBytes = 8 << 20
)

// detectSessionMessages runs the detector over one session's messages;
// naturalKey is the agent-qualified finding key ("message/<agent>/<id>").
func (sc *Scanner) detectSessionMessages(ctx context.Context, sessionID int64, naturalKey string, from int) ([]Finding, error) {
	type row struct {
		seq           int
		content, text string
	}
	var out []Finding
	// Every secret found in a message, so a tool row repeating it (a
	// Claude result excerpt) does not report it a second time.
	seen := map[string]bool{}
	covered := make(map[int]scannedMsg)
	coveredBytes := 0
	const maxCoveredBytes = 8 << 20
	lastSeq := from - 1
	for {
		batch := make([]row, 0, scanBatchSize)
		batchBytes := 0
		rows, err := sc.store.ReadDB().QueryContext(ctx, `
			SELECT m.seq, m.content, m.text_content
			FROM messages m
			WHERE m.session_id = ? AND m.seq > ?
			ORDER BY m.seq
			LIMIT ?`, sessionID, lastSeq, scanBatchSize)
		if err != nil {
			return nil, fmt.Errorf("reading messages: %w", err)
		}
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.seq, &r.content, &r.text); err != nil {
				rows.Close()
				return nil, err
			}
			batch = append(batch, r)
			batchBytes += len(r.content) + len(r.text)
			if batchBytes >= scanBatchBytes {
				break
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		if len(batch) == 0 {
			return sc.detectSessionTools(ctx, sessionID, naturalKey, from, out, seen, covered)
		}

		for _, r := range batch {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if len(r.content) < 8 && len(r.text) < 8 {
				continue
			}
			scanned, wasJSON := unescapeJSONText(r.content)
			if !wasJSON {
				scanned = joinText(stripMedia(r.content), r.text)
			} else if r.text != "" && !textCoveredBy(scanned, r.text) {
				scanned = joinText(scanned, stripMedia(r.text))
			}
			if coveredBytes+len(r.content)+len(scanned) <= maxCoveredBytes {
				covered[r.seq] = scannedMsg{rawJSON: r.content, wasJSON: wasJSON, scannedText: scanned}
				coveredBytes += len(r.content) + len(scanned)
			}
			for _, g := range sc.detector.DetectString(scanned) {
				seen[g.RuleID+"\x00"+g.Secret] = true
				out = append(out, Finding{
					RuleID:      g.RuleID,
					Description: g.Description,
					EntityType:  "message",
					// The message's seq rides in the line slot.
					NaturalKey:    naturalKey,
					MatchRedacted: redact(g.Secret),
					Line:          r.seq,
				})
			}
		}
		lastSeq = batch[len(batch)-1].seq
	}
}

// artifactRef is one changed artifact's identity — everything the scan
// needs about it except the content, which is fetched a page at a time.
type artifactRef struct {
	id   int64
	hash string
	key  string // agent-qualified: slug/kind/name
}

// artifactFetchPage bounds how many artifacts one content query covers.
// The listing pass deliberately selects identity only (see scanArtifacts),
// but fetching each row back with its own SELECT cost a query per changed
// artifact, and on a first scan every artifact is changed. Paging by id
// amortizes that over ~200 rows while keeping the parameter list far
// inside SQLite's bind limit.
const artifactFetchPage = 500

// scanArtifacts detects over every artifact whose content hash moved.
//
// The listing query selects IDENTITY ONLY. Artifact content is unbounded
// — a Claude usage report is a whole HTML document, a paste-cache entry is
// whatever the user pasted, and a file-history artifact packs every
// version of a file into its metadata — so selecting content up front held
// the entire changed set in memory at once, which on a first scan after a
// rebuild is the whole corpus.
func (sc *Scanner) scanArtifacts(ctx context.Context, state map[string]*scanEntity, report *Report) error {
	rows, err := sc.store.ReadDB().QueryContext(ctx, `
		SELECT ar.id, a.slug, ar.kind, ar.name, ar.content_hash
		FROM artifacts ar JOIN agents a ON a.id = ar.agent_id`)
	if err != nil {
		return fmt.Errorf("listing artifacts: %w", err)
	}
	var changed []artifactRef
	for rows.Next() {
		var r artifactRef
		var slug, kind, name string
		if err := rows.Scan(&r.id, &slug, &kind, &name, &r.hash); err != nil {
			rows.Close()
			return err
		}
		r.hash = sc.fingerprint + ":" + r.hash
		r.key = slug + "/" + kind + "/" + name
		if moved, _ := markChanged(state, "artifact", r.key, r.hash); moved {
			changed = append(changed, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	var scanned atomic.Int64
	for page := 0; page < len(changed); page += artifactFetchPage {
		end := min(page+artifactFetchPage, len(changed))
		if err := sc.scanArtifactPage(ctx, changed[page:end], &scanned); err != nil {
			return err
		}
	}
	report.ArtifactsScanned = int(scanned.Load())
	return nil
}

// scanArtifactPage fetches one page of artifact content in a single query
// and detects over the rows as they stream off the cursor.
//
// Detection is regex CPU work and dominates the pass; a full sweep is
// single-threaded minutes vs parallel tens of seconds. The gitleaks
// detector is safe to share across goroutines (gitleaks itself fans file
// scans out over one detector); writes serialize on the store's single
// writer connection.
func (sc *Scanner) scanArtifactPage(ctx context.Context, page []artifactRef, scanned *atomic.Int64) error {
	byID := make(map[int64]artifactRef, len(page))
	for _, r := range page {
		byID[r.id] = r
	}

	type loadedArtifact struct {
		ref      artifactRef
		content  string
		metadata string
	}

	// Fetch in byte-budgeted batches and close each cursor BEFORE calling
	// saveFindings (which writes on DB()). On :memory: stores ReadDB == DB
	// with MaxOpenConns(1), so holding rows open across worker writes deadlocks.
	for len(byID) > 0 {
		ids := make([]any, 0, len(byID))
		for id := range byID {
			ids = append(ids, id)
		}
		rows, err := sc.store.ReadDB().QueryContext(ctx,
			`SELECT id, content, metadata_json, content_hash FROM artifacts WHERE id IN (?`+
				strings.Repeat(",?", len(ids)-1)+`) ORDER BY id`, ids...)
		if err != nil {
			return fmt.Errorf("reading artifacts: %w", err)
		}

		var batch []loadedArtifact
		batchBytes := 0
		truncated := false
		for rows.Next() {
			var id int64
			var content, metadata, hash string
			if err := rows.Scan(&id, &content, &metadata, &hash); err != nil {
				rows.Close()
				return err
			}
			ref, ok := byID[id]
			if !ok { // deleted between listing and fetch
				continue
			}
			delete(byID, id)
			// The hash saved is the one read with the content, not the
			// listing's: ingest may have rewritten the artifact in between.
			ref.hash = sc.fingerprint + ":" + hash
			batch = append(batch, loadedArtifact{ref: ref, content: content, metadata: metadata})
			batchBytes += len(content) + len(metadata)
			if batchBytes >= scanBatchBytes {
				truncated = true
				break
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		if len(batch) == 0 {
			break
		}
		writes := make([]findingWrite, len(batch))
		g, _ := errgroup.WithContext(ctx)
		g.SetLimit(sc.workers)
		for i, item := range batch {
			g.Go(func() error {
				findings := sc.detectArtifact(item.content, item.metadata, "artifact/"+item.ref.key)
				writes[i] = findingWrite{
					findingType:    "artifact",
					naturalKey:     "artifact/" + item.ref.key,
					stateType:      "artifact",
					stateEntityKey: item.ref.key,
					hash:           item.ref.hash,
					findings:       findings,
				}
				return nil
			})
		}
		if err := g.Wait(); err != nil {
			return err
		}
		nSaved, _, _, err := sc.saveFindingsBatch(ctx, writes)
		if err != nil {
			return err
		}
		scanned.Add(int64(nSaved))
		if !truncated {
			break
		}
	}
	return nil
}

// detectArtifact runs the detector over one artifact's content and unescaped
// metadata_json. Structured artifacts (todos, tasks, usage facets) derive
// content from metadata_json, so secrets already found in content are not
// reported a second time from metadata.
func (sc *Scanner) detectArtifact(content, metadata, naturalKey string) []Finding {
	var findings []Finding
	seen := map[string]bool{}
	if len(content) >= 8 {
		for _, m := range sc.detector.DetectString(stripMedia(content)) {
			seen[m.RuleID+"\x00"+m.Secret] = true
			findings = append(findings, Finding{
				RuleID:        m.RuleID,
				Description:   m.Description,
				EntityType:    "artifact",
				NaturalKey:    naturalKey,
				MatchRedacted: redact(m.Secret),
				Line:          m.StartLine,
			})
		}
	}
	if len(metadata) > 2 {
		metaText := metadata
		if unescaped, ok := unescapeJSONText(metadata); ok {
			metaText = unescaped
		} else {
			metaText = stripMedia(metadata)
		}
		if len(metaText) >= 8 {
			lineOffset := strings.Count(content, "\n") + 1
			for _, m := range sc.detector.DetectString(metaText) {
				k := m.RuleID + "\x00" + m.Secret
				if seen[k] {
					continue
				}
				seen[k] = true
				findings = append(findings, Finding{
					RuleID:        m.RuleID,
					Description:   m.Description,
					EntityType:    "artifact",
					NaturalKey:    naturalKey,
					MatchRedacted: redact(m.Secret),
					Line:          lineOffset + m.StartLine,
				})
			}
		}
	}
	return findings
}

// listedSession is a session as scanSessions listed it.
type listedSession struct {
	id     int64
	writes int64 // session_writes when listed
}

// findingWrite describes one entity's findings and scan_state update to commit.
type findingWrite struct {
	findingType    string
	naturalKey     string
	stateType      string
	stateEntityKey string
	hash           string
	fromLine       int
	findings       []Finding
	session        *listedSession
	fromTail       bool
}

// saveFindingsBatch commits a batch of scanned entities in one transaction
// using prepared statements, avoiding per-entity lock contention on the single
// writer connection while preserving the per-session session_writes guard.
func (sc *Scanner) saveFindingsBatch(ctx context.Context, items []findingWrite) (saved, fromTail, retried int, err error) {
	if len(items) == 0 {
		return 0, 0, 0, nil
	}
	tx, err := sc.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	defer tx.Rollback()

	checkWrites, err := tx.PrepareContext(ctx,
		`SELECT COALESCE((SELECT n FROM session_writes WHERE session_id = ?), 0)`)
	if err != nil {
		return 0, 0, 0, err
	}
	defer checkWrites.Close()

	var hasFindings bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM scan_findings)`).Scan(&hasFindings); err != nil {
		return 0, 0, 0, err
	}

	var delFindings *sql.Stmt
	if hasFindings {
		delFindings, err = tx.PrepareContext(ctx,
			`DELETE FROM scan_findings WHERE entity_type = ? AND natural_key = ? AND line_number >= ?`)
		if err != nil {
			return 0, 0, 0, err
		}
		defer delFindings.Close()
	}

	insFinding, err := tx.PrepareContext(ctx, `
		INSERT INTO scan_findings
			(rule_id, description, entity_type, natural_key, match_redacted, line_number, scanned_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, 0, 0, err
	}
	defer insFinding.Close()

	upsertState, err := tx.PrepareContext(ctx, `
		INSERT INTO scan_state (entity_type, entity_key, content_hash)
		VALUES (?, ?, ?)
		ON CONFLICT(entity_type, entity_key) DO UPDATE SET content_hash = excluded.content_hash`)
	if err != nil {
		return 0, 0, 0, err
	}
	defer upsertState.Close()

	now := time.Now().UTC().Format(time.RFC3339)
	for _, it := range items {
		if it.session != nil {
			var writes int64
			if err := checkWrites.QueryRowContext(ctx, it.session.id).Scan(&writes); err != nil {
				return 0, 0, 0, fmt.Errorf("reading session writes: %w", err)
			}
			if writes != it.session.writes {
				retried++
				continue
			}
		}
		if hasFindings {
			if _, err := delFindings.ExecContext(ctx, it.findingType, it.naturalKey, it.fromLine); err != nil {
				return 0, 0, 0, fmt.Errorf("clearing findings: %w", err)
			}
		}
		for _, f := range it.findings {
			if _, err := insFinding.ExecContext(ctx,
				f.RuleID, f.Description, f.EntityType, f.NaturalKey,
				f.MatchRedacted, f.Line, now); err != nil {
				return 0, 0, 0, fmt.Errorf("inserting finding: %w", err)
			}
		}
		if _, err := upsertState.ExecContext(ctx, it.stateType, it.stateEntityKey, it.hash); err != nil {
			return 0, 0, 0, fmt.Errorf("recording scan state: %w", err)
		}
		saved++
		if it.fromTail {
			fromTail++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, 0, err
	}
	return saved, fromTail, retried, nil
}

// dropVanished forgets state and findings for entities the index no
// longer holds (pruned sessions, deleted artifacts), mirroring what the
// old full re-scan achieved by rebuilding findings from scratch.
func (sc *Scanner) dropVanished(ctx context.Context, state map[string]*scanEntity) (int, error) {
	type target struct {
		typ, entityKey, findingType, naturalKey string
	}
	var targets []target
	for key, st := range state {
		if st.seen {
			continue
		}
		typ, entityKey, _ := strings.Cut(key, "\x00")
		findingType, naturalKey := "artifact", "artifact/"+entityKey
		if typ == "session" {
			findingType, naturalKey = "message", "message/"+entityKey
		}
		targets = append(targets, target{typ, entityKey, findingType, naturalKey})
	}
	if len(targets) == 0 {
		return 0, nil
	}
	tx, err := sc.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	delFindings, err := tx.PrepareContext(ctx, `DELETE FROM scan_findings WHERE entity_type = ? AND natural_key = ?`)
	if err != nil {
		return 0, err
	}
	defer delFindings.Close()
	delState, err := tx.PrepareContext(ctx, `DELETE FROM scan_state WHERE entity_type = ? AND entity_key = ?`)
	if err != nil {
		return 0, err
	}
	defer delState.Close()
	for _, t := range targets {
		if _, err := delFindings.ExecContext(ctx, t.findingType, t.naturalKey); err != nil {
			return 0, err
		}
		if _, err := delState.ExecContext(ctx, t.typ, t.entityKey); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(targets), nil
}

// allFindings returns the stored findings with ignore flags resolved
// (user state survives rescans and rebuilds).
func (sc *Scanner) allFindings(ctx context.Context) ([]Finding, error) {
	rows, err := sc.store.ReadDB().QueryContext(ctx, `
		SELECT rule_id, description, entity_type, natural_key, match_redacted, line_number
		FROM scan_findings
		ORDER BY entity_type, natural_key, line_number`)
	if err != nil {
		return nil, fmt.Errorf("reading findings: %w", err)
	}
	defer rows.Close()
	var all []Finding
	for rows.Next() {
		var f Finding
		if err := rows.Scan(&f.RuleID, &f.Description, &f.EntityType,
			&f.NaturalKey, &f.MatchRedacted, &f.Line); err != nil {
			return nil, err
		}
		all = append(all, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	ignored := map[string]bool{}
	irows, err := sc.store.ReadDB().QueryContext(ctx, `
		SELECT natural_key FROM user_annotations
		WHERE entity_type = ? AND kind = ?`,
		db.ScanFindingEntity, db.ScanIgnoreKind)
	if err != nil {
		return nil, err
	}
	defer irows.Close()
	for irows.Next() {
		var key string
		if err := irows.Scan(&key); err != nil {
			return nil, err
		}
		ignored[key] = true
	}
	if err := irows.Err(); err != nil {
		return nil, err
	}
	for i := range all {
		all[i].Ignored = ignored[annotationKey(all[i])] || ignored[wildcardKey(all[i])]
	}
	return all, nil
}

// annotationKey is the exact ignore key for one finding; wildcardKey
// ignores every finding of the rule on the entity. Both forms are defined
// in internal/db, which every surface reading them shares.
func annotationKey(f Finding) string {
	return db.ScanIgnoreKey(f.NaturalKey, f.RuleID, f.Line)
}

func wildcardKey(f Finding) string {
	return db.ScanIgnoreWildcardKey(f.NaturalKey, f.RuleID)
}

// redact keeps just enough of a secret to recognize it. Both ends are cut
// on RUNE boundaries: a byte slice through a multi-byte character left
// invalid UTF-8 in the findings list, which the JSON encoder then rendered
// as U+FFFD.
func redact(secret string) string {
	runes := []rune(secret)
	switch {
	case len(runes) <= 12:
		return "****"
	case len(runes) <= 16:
		return string(runes[:2]) + "…" + string(runes[len(runes)-2:])
	default:
		return string(runes[:4]) + "…" + string(runes[len(runes)-2:])
	}
}
