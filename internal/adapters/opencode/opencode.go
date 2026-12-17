// Package opencode reads native OpenCode JSON storage and SQLite archives.
package opencode

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const Slug = canon.AgentSlug("opencode")

type cachedDB struct {
	sig string
	ids []string
}

type Adapter struct {
	mu      sync.Mutex
	dbCache map[string]cachedDB
}

func New() *Adapter                    { return &Adapter{dbCache: map[string]cachedDB{}} }
func (*Adapter) Slug() canon.AgentSlug { return Slug }
func (*Adapter) ParseVersion() int     { return 5 } // v5: session_v2, subagents and structured activity
func (*Adapter) RootSpec() agent.RootSpec {
	return agent.RootSpec{EnvVars: []string{"OPENCODE_DATA_DIR"}, EnvIsList: true, Defaults: []string{"~/.local/share/opencode"}}
}

// Databases with the required schema take precedence over leftover JSON from
// migration. Legacy sessions absent from those databases are still discovered
// and retained.
func (a *Adapter) Discover(ctx context.Context, root agent.Root) ([]agent.SourceRef, error) {
	var refs []agent.SourceRef
	var issues []canon.Issue
	warn := func(path string, err error) {
		issues = append(issues, canon.Issue{Agent: Slug, Severity: canon.SeverityWarn, Category: "discover", SourcePath: path, Detail: err.Error()})
	}
	finish := func() ([]agent.SourceRef, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(issues) != 0 {
			return refs, &agent.IncompleteDiscovery{Issues: issues}
		}
		return refs, nil
	}
	migrated := map[string]bool{}
	var databases []string
	if rootEntries, err := os.ReadDir(root.Path); err == nil {
		for _, e := range rootEntries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "opencode") && strings.HasSuffix(e.Name(), ".db") {
				databases = append(databases, filepath.Join(root.Path, e.Name()))
			}
		}
		sort.Strings(databases)
	}
	for _, path := range databases {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ids, err := a.cachedDatabaseSessionIDs(ctx, path)
		if err != nil {
			warn(path, err)
			continue
		}
		for _, id := range ids {
			migrated[id] = true
		}
		refs = append(refs, agent.SourceRef{Root: root, Path: path, Kind: agent.SourceDatabase, CompanionPaths: []string{path + "-wal"}})
	}
	sessionDir := filepath.Join(root.Path, "storage", "session")
	entries, err := os.ReadDir(sessionDir)
	if os.IsNotExist(err) {
		return finish()
	}
	if err != nil {
		warn(sessionDir, err)
		return finish()
	}
	for _, dir := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !dir.IsDir() {
			continue
		}
		projectDir := filepath.Join(sessionDir, dir.Name())
		files, err := os.ReadDir(projectDir)
		if err != nil {
			warn(projectDir, err)
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			id := strings.TrimSuffix(f.Name(), ".json")
			if !isSafeID(id) || migrated[id] {
				continue
			}
			msgDir := filepath.Join(root.Path, "storage", "message", id)
			companions := []string{msgDir}
			msgs, err := os.ReadDir(msgDir)
			if err != nil && !os.IsNotExist(err) {
				warn(msgDir, err)
				continue
			}
			for _, msg := range msgs {
				if !msg.IsDir() && strings.HasSuffix(msg.Name(), ".json") {
					msgID := strings.TrimSuffix(msg.Name(), ".json")
					if isSafeID(msgID) {
						companions = append(companions, filepath.Join(root.Path, "storage", "part", msgID))
					}
				}
			}
			refs = append(refs, agent.SourceRef{Root: root, Path: filepath.Join(sessionDir, dir.Name(), f.Name()), Kind: agent.SourceFile, CompanionPaths: companions})
		}
	}
	return finish()
}

func isSafeID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`)
}

func statDBSig(path string) string {
	var b strings.Builder
	for _, p := range []string{path, path + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			fmt.Fprintf(&b, "%d:%d;", fi.Size(), fi.ModTime().UnixNano())
		} else {
			b.WriteString("absent;")
		}
	}
	return b.String()
}

func (a *Adapter) cachedDatabaseSessionIDs(ctx context.Context, path string) ([]string, error) {
	sig := statDBSig(path)
	a.mu.Lock()
	if c, ok := a.dbCache[path]; ok && c.sig == sig {
		a.mu.Unlock()
		return c.ids, nil
	}
	a.mu.Unlock()
	ids, err := databaseSessionIDs(ctx, path)
	a.mu.Lock()
	if a.dbCache == nil {
		a.dbCache = map[string]cachedDB{}
	}
	if err != nil {
		delete(a.dbCache, path)
	} else {
		a.dbCache[path] = cachedDB{sig: sig, ids: ids}
	}
	a.mu.Unlock()
	return ids, err
}

// Validate the parser's required schema and collect all IDs in one snapshot
// before publishing precedence. A partial schema or unreadable session table
// must not suppress usable legacy JSON.
func databaseSessionIDs(ctx context.Context, path string) ([]string, error) {
	database, err := openDatabase(ctx, path)
	if err != nil {
		return nil, err
	}
	defer database.Close()
	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	sessions, err := databaseSessions(ctx, tx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ids, nil
}

type sessionDoc struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	ParentID  string `json:"parentID"`
	ForkID    string `json:"-"`
	Directory string `json:"directory"`
	Time      struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
	} `json:"time"`
}
type messageDoc struct {
	Files                   []attachment
	Type, Text, ParentID    string
	Status, Reason, Outcome string
	Command                 string
	Summary                 json.RawMessage
	Model                   struct{ ID, ModelID, ProviderID string }
	Error                   *messageError
	ID                      string `json:"id"`
	SessionID               string `json:"sessionID"`
	Role                    string `json:"role"`
	Time                    struct {
		Created int64 `json:"created"`
	} `json:"time"`
	ProviderID string   `json:"providerID"`
	ModelID    string   `json:"modelID"`
	Cost       *float64 `json:"cost"`
	Tokens     *struct {
		Input     int64 `json:"input"`
		Output    int64 `json:"output"`
		Reasoning int64 `json:"reasoning"`
		Cache     struct {
			Read  int64 `json:"read"`
			Write int64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
	Parts []part `json:"parts"`
}
type part struct {
	attachment
	ID, Name  string
	Synthetic bool
	Time      struct{ Created, Ran, Completed int64 }
	Type      string     `json:"type"`
	Text      string     `json:"text"`
	Tool      string     `json:"tool"`
	CallID    string     `json:"callID"`
	State     *toolState `json:"state"`
}

func (a *Adapter) Parse(ctx context.Context, src agent.SourceRef, sink agent.RecordSink) error {
	if src.Kind == agent.SourceDatabase {
		return a.parseDatabase(ctx, src, sink)
	}
	data, err := os.ReadFile(src.Path)
	if err != nil {
		return err
	}
	var doc sessionDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("invalid session JSON %s: %w", src.Path, err)
	}
	if !isSafeID(doc.ID) || doc.ID != strings.TrimSuffix(filepath.Base(src.Path), ".json") {
		return fmt.Errorf("session id %q disagrees with filename %s", doc.ID, src.Path)
	}
	msgDir := filepath.Join(src.Root.Path, "storage", "message", doc.ID)
	names, err := os.ReadDir(msgDir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var msgs []parsedMessage
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if name.IsDir() || !strings.HasSuffix(name.Name(), ".json") {
			continue
		}
		path := filepath.Join(msgDir, name.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var md messageDoc
		if err := json.Unmarshal(raw, &md); err != nil {
			return fmt.Errorf("invalid message JSON %s: %w", path, err)
		}
		if md.ID == "" {
			md.ID = strings.TrimSuffix(name.Name(), ".json")
		}
		var rawParts []json.RawMessage
		// The filename, not an unchecked JSON id, selects a directory to read.
		msgFileID := strings.TrimSuffix(name.Name(), ".json")
		if isSafeID(msgFileID) {
			partDir := filepath.Join(src.Root.Path, "storage", "part", msgFileID)
			parts, err := os.ReadDir(partDir)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			var loadedRaw []json.RawMessage
			var loadedParts []part
			for _, p := range parts {
				if p.IsDir() || !strings.HasSuffix(p.Name(), ".json") {
					continue
				}
				data, err := os.ReadFile(filepath.Join(partDir, p.Name()))
				if err != nil {
					return err
				}
				var parsed part
				if err := json.Unmarshal(data, &parsed); err != nil {
					return err
				}
				loadedRaw = append(loadedRaw, json.RawMessage(data))
				loadedParts = append(loadedParts, parsed)
			}
			if len(loadedRaw) > 0 {
				rawParts = loadedRaw
				md.Parts = loadedParts
			}
		}
		msgs = append(msgs, parsedMessage{doc: md, raw: raw, rawParts: rawParts, replaceParts: len(rawParts) > 0})
	}
	return emitParsedSession(ctx, src.Path, doc, msgs, nil, sink)
}

type parsedMessage struct {
	doc          messageDoc
	raw          json.RawMessage
	rawParts     []json.RawMessage
	replaceParts bool
	preMerged    bool
}

func withParts(raw []byte, id, sessionID string, parts []json.RawMessage) ([]byte, error) {
	return mergeMessageContent(raw, id, sessionID, parts, true, nil)
}

func mergeMessageContent(raw []byte, id, sessionID string, parts []json.RawMessage, replaceParts bool, media [][]byte) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("message must be an object")
	}
	object["id"], _ = json.Marshal(id)
	object["sessionID"], _ = json.Marshal(sessionID)
	if replaceParts {
		encoded, err := json.Marshal(parts)
		if err != nil {
			return nil, err
		}
		object["parts"] = encoded
	} else if _, ok := object["parts"]; !ok {
		object["parts"] = json.RawMessage("null")
	}
	if len(media) > 0 {
		encoded, err := json.Marshal(media)
		if err != nil {
			return nil, err
		}
		object["ccpeekMedia"] = encoded
	}
	return json.Marshal(object)
}

func emitSession(ctx context.Context, source string, doc sessionDoc, raws []json.RawMessage, tx *sql.Tx, sink agent.RecordSink) error {
	msgs := make([]parsedMessage, 0, len(raws))
	for _, raw := range raws {
		var md messageDoc
		if err := json.Unmarshal(raw, &md); err != nil {
			return err
		}
		msgs = append(msgs, parsedMessage{doc: md, raw: raw, preMerged: true})
	}
	return emitParsedSession(ctx, source, doc, msgs, tx, sink)
}

func emitParsedSession(ctx context.Context, source string, doc sessionDoc, msgs []parsedMessage, tx *sql.Tx, sink agent.RecordSink) error {
	title := strings.TrimSpace(doc.Title)
	sess := canon.Session{Agent: Slug, ExternalID: doc.ID, Title: canon.TruncateBytes(title, canon.SessionTitleLimit), TitleOverride: title != "", CreatedAt: millis(doc.Time.Created), ModifiedAt: millis(doc.Time.Updated), CWD: doc.Directory, SourcePath: source}
	if err := sink.Session(sess); err != nil {
		return err
	}
	if doc.ParentID != "" {
		if err := sink.SessionRelation(canon.SessionRelation{Agent: Slug, FromExternalID: doc.ID, ToExternalID: doc.ParentID, Kind: canon.RelSubagentOf}); err != nil {
			return err
		}
	}
	if doc.ForkID != "" {
		if err := sink.SessionRelation(canon.SessionRelation{Agent: Slug, FromExternalID: doc.ID, ToExternalID: doc.ForkID, Kind: canon.RelForkOf}); err != nil {
			return err
		}
	}
	var stepError *messageError
	toolSeq := 0
	for seq, pm := range msgs {
		if err := ctx.Err(); err != nil {
			return err
		}
		md := pm.doc
		if md.SessionID != "" && md.SessionID != doc.ID {
			return fmt.Errorf("message %s belongs to session %s, not %s", md.ID, md.SessionID, doc.ID)
		}
		msg := canon.Message{SessionExternalID: doc.ID, Seq: seq, ExternalID: md.ID, ContentID: md.ID, Role: canon.Role(md.Role), Kind: canon.KindMessage, CreatedAt: millis(md.Time.Created), Provider: md.ProviderID, Model: md.ModelID, CWD: doc.Directory, Text: partsText(md.Parts), Thinking: partsThinking(md.Parts)}
		msg.ParentExternalID = md.ParentID
		msg.Model = cmp.Or(msg.Model, md.Model.ID, md.Model.ModelID)
		msg.Provider = cmp.Or(msg.Provider, md.Model.ProviderID)
		md.classify(&msg)
		if md.Tokens != nil || md.Cost != nil {
			msg.Usage = &canon.Usage{ReportedCostUSD: md.Cost, RequestID: md.ID}
			if md.Tokens != nil {
				msg.Usage.InputTokens = md.Tokens.Input
				// OpenCode reports reasoning additively to output. Codex reports
				// it as a subset, so its adapter must not perform this addition.
				msg.Usage.OutputTokens = md.Tokens.Output + md.Tokens.Reasoning
				msg.Usage.ReasoningTokens = md.Tokens.Reasoning
				msg.Usage.CacheReadTokens = md.Tokens.Cache.Read
				msg.Usage.CacheWriteTokens = md.Tokens.Cache.Write
			}
		}
		media, err := md.attachImages(ctx, tx, &msg)
		if err != nil {
			return err
		}
		// Preserve unknown message fields and merge native parts plus any
		// verified media blobs in one marshal pass.
		if pm.preMerged && len(media) == 0 {
			msg.Content = pm.raw
		} else {
			content, err := mergeMessageContent(pm.raw, md.ID, doc.ID, pm.rawParts, pm.replaceParts, media)
			if err != nil {
				return err
			}
			msg.Content = content
		}
		if err := sink.Message(msg); err != nil {
			return err
		}
		if ev, ok := md.event(msg, stepError); ok {
			if err := sink.SessionEvent(ev); err != nil {
				return err
			}
		}
		switch md.Type {
		case "assistant", "compaction":
			stepError = md.Error
		case "idle":
			stepError = nil
		}
		for _, p := range md.Parts {
			if md.Type == "assistant" {
				p.Tool, p.CallID = p.Name, p.ID
			}
			if p.Type != "tool" || p.Tool == "" {
				continue
			}
			st := p.toolState()
			start := cmp.Or(p.Time.Ran, st.Time.Start)
			end := cmp.Or(p.Time.Completed, st.Time.End)
			tc := canon.ToolCall{
				SessionExternalID: doc.ID, MessageSeq: seq, Seq: toolSeq, ExternalID: p.CallID,
				Name: p.Tool, Kind: normalizeTool(p.Tool), Input: st.rawInput(),
				ResultStatus: st.status(p.Tool), ResultExcerpt: canon.TruncateBytes(st.Output, canon.ToolResultExcerptLimit),
				FilePath: cmp.Or(st.Args.FilePath, st.Args.Path), Command: st.Args.Command, OldText: st.Args.OldString, NewText: cmp.Or(st.Args.NewString, st.Args.Content),
				StartedAt: millis(cmp.Or(start, p.Time.Created)),
			}
			if start > 0 && end > start {
				tc.DurationMs = end - start
			}
			if err := sink.ToolCall(tc); err != nil {
				return err
			}
			toolSeq++
		}
	}
	return nil
}

// partsThinking collects reasoning parts, which OpenCode stores as text.
func partsThinking(parts []part) string {
	var out []string
	for _, p := range parts {
		if p.Type == "reasoning" {
			out = append(out, p.Text)
		}
	}
	return canon.JoinThinking(out)
}

func partsText(parts []part) string {
	var out []string
	for _, p := range parts {
		if p.Type == "text" && p.Text != "" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

type (
	opencodeToolArgs struct {
		Path      string
		FilePath  string `json:"filePath"`
		Command   string `json:"command"`
		OldString string `json:"oldString"`
		NewString string `json:"newString"`
		Content   string `json:"content"`
	}
	toolState struct {
		Attachments []attachment
		Time        struct{ Start, End int64 }
		Error       json.RawMessage
		Content     []part
		Metadata    json.RawMessage
		Status      string           `json:"status"`
		Input       json.RawMessage  `json:"input"`
		Output      string           `json:"output"`
		Args        opencodeToolArgs `json:"-"`
	}
)

func (p part) toolState() toolState {
	if p.State == nil {
		return toolState{}
	}
	s := *p.State
	_ = json.Unmarshal(s.Input, &s.Args)
	if s.Output == "" {
		s.Output = partsText(s.Content)
	}
	if s.Status == "error" && len(s.Error) > 0 {
		var detail string
		if json.Unmarshal(s.Error, &detail) != nil {
			var e messageError
			_ = json.Unmarshal(s.Error, &e)
			detail = e.Message
		}
		if detail != "" && detail != s.Output {
			s.Output = strings.TrimSpace(detail + "\n" + s.Output)
		}
	}
	return s
}

func (s toolState) rawInput() json.RawMessage {
	if len(s.Input) > 0 {
		return s.Input
	}
	return json.RawMessage(`{}`)
}

func (s toolState) status(name string) string {
	switch s.Status {
	case "completed":
		// A completed shell tool can report a failed process or a background launch.
		if name == "shell" || name == "bash" {
			var meta struct {
				Exit           *int
				Status, Signal string
				Timeout        bool
			}
			_ = json.Unmarshal(s.Metadata, &meta)
			if meta.Timeout || meta.Signal != "" || meta.Exit != nil && *meta.Exit != 0 {
				return "error"
			}
			if meta.Status == "running" {
				return "running"
			}
		}
		return "ok"
	case "error":
		return "error"
	default:
		return s.Status
	}
}

func normalizeTool(name string) canon.ToolKind {
	switch name {
	case "bash", "shell":
		return canon.ToolShell
	case "read":
		return canon.ToolFileRead
	case "write":
		return canon.ToolFileWrite
	case "edit", "patch", "apply_patch":
		return canon.ToolFileEdit
	case "grep":
		return canon.ToolSearch
	case "glob", "list":
		return canon.ToolDiscovery
	case "task", "agent", "subagent":
		return canon.ToolSubagent
	case "webfetch", "websearch":
		return canon.ToolWeb
	default:
		return canon.ToolOther
	}
}

func millis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func openDatabase(ctx context.Context, path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", sqliteutil.URI(path, "mode=ro&_pragma=busy_timeout(5000)"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type (
	databaseLayout struct {
		name      string
		sessions  string
		messages  string
		parts     string
		msgStats  string
		partStats string
	}
	databaseSession struct {
		sessionDoc
		layout databaseLayout
	}
	opencodeDBCursor struct {
		BlobSig  string            `json:"b,omitempty"`
		Sessions map[string]string `json:"s"`
	}
	aggStat struct {
		count int64
		maxN  int64
		bytes int64
		maxID string
	}
)

// OpenCode can keep both generations of tables after migration. Use the
// projection for migrated IDs, without losing legacy-only sessions.
func databaseSessions(ctx context.Context, tx *sql.Tx) ([]databaseSession, error) {
	var legacy, modern bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='session'),EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='session_v2')`).Scan(&legacy, &modern); err != nil {
		return nil, err
	}
	var layouts []databaseLayout
	if modern {
		layouts = append(layouts, databaseLayout{
			name:      "v2",
			sessions:  `SELECT id,coalesce(title,''),directory,time_created,time_updated,coalesce(parent_id,''),coalesce(fork_session_id,'') FROM session_v2 ORDER BY id`,
			messages:  `SELECT id,json_set(data,'$.type',type) FROM session_message WHERE session_id=? ORDER BY seq`,
			parts:     `SELECT message_id,data FROM session_part WHERE session_id=? ORDER BY message_id,ordinal`,
			msgStats:  `SELECT session_id, COUNT(*), COALESCE(MAX(seq), -1), COALESCE(SUM(length(data)), 0), COALESCE(MAX(id), '') FROM session_message GROUP BY session_id`,
			partStats: `SELECT session_id, COUNT(*), COALESCE(MAX(ordinal), -1), COALESCE(SUM(length(data)), 0), '' FROM session_part GROUP BY session_id`,
		})
	}
	if legacy || !modern {
		layouts = append(layouts, databaseLayout{
			name:      "v1",
			sessions:  `SELECT id,coalesce(title,''),directory,time_created,time_updated,coalesce(parent_id,''),'' FROM session ORDER BY id`,
			messages:  `SELECT id,data FROM message WHERE session_id=? ORDER BY id`,
			parts:     `SELECT message_id,data FROM part WHERE session_id=? ORDER BY id`,
			msgStats:  `SELECT session_id, COUNT(*), 0, COALESCE(SUM(length(data)), 0), COALESCE(MAX(id), '') FROM message GROUP BY session_id`,
			partStats: `SELECT session_id, COUNT(*), 0, COALESCE(SUM(length(data)), 0), COALESCE(MAX(id), '') FROM part GROUP BY session_id`,
		})
	}
	var sessions []databaseSession
	seen := map[string]bool{}
	for _, layout := range layouts {
		// Probe even empty databases before letting SQLite suppress legacy JSON.
		for _, q := range []string{layout.messages, layout.parts} {
			if err := tx.QueryRowContext(ctx, q+" LIMIT 0", "").Scan(); !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("unsupported OpenCode database schema: %w", err)
			}
		}
		rows, err := tx.QueryContext(ctx, layout.sessions)
		if err != nil {
			return nil, fmt.Errorf("unsupported OpenCode session schema: %w", err)
		}
		for rows.Next() {
			d := databaseSession{layout: layout}
			if err := rows.Scan(&d.ID, &d.Title, &d.Directory, &d.Time.Created, &d.Time.Updated, &d.ParentID, &d.ForkID); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[d.ID] {
				sessions = append(sessions, d)
				seen[d.ID] = true
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return sessions, nil
}

func loadAggStats(ctx context.Context, tx *sql.Tx, query string) (map[string]aggStat, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]aggStat{}
	for rows.Next() {
		var sid string
		var st aggStat
		if err := rows.Scan(&sid, &st.count, &st.maxN, &st.bytes, &st.maxID); err != nil {
			return nil, err
		}
		out[sid] = st
	}
	return out, rows.Err()
}

// ParseDatabaseIncremental implements agent.IncrementalDBParser so edits to one
// session in opencode.db do not re-parse and re-index every unchanged session.
func (a *Adapter) ParseDatabaseIncremental(ctx context.Context, src agent.SourceRef, stateJSON string, sink agent.RecordSink) (string, []string, error) {
	return a.parseDatabaseIncremental(ctx, src, stateJSON, sink)
}

func (a *Adapter) parseDatabase(ctx context.Context, src agent.SourceRef, sink agent.RecordSink) error {
	_, _, err := a.parseDatabaseIncremental(ctx, src, "", sink)
	return err
}

func (a *Adapter) parseDatabaseIncremental(ctx context.Context, src agent.SourceRef, stateJSON string, sink agent.RecordSink) (string, []string, error) {
	db, err := openDatabase(ctx, src.Path)
	if err != nil {
		return "", nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	sessions, err := databaseSessions(ctx, tx)
	if err != nil {
		return "", nil, err
	}

	var prev opencodeDBCursor
	if stateJSON != "" {
		_ = json.Unmarshal([]byte(stateJSON), &prev)
	}

	var blobSig string
	var hasBlob bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='blob')`).Scan(&hasBlob); err == nil && hasBlob {
		var cnt, total int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(length(data)), 0) FROM blob`).Scan(&cnt, &total); err == nil {
			blobSig = fmt.Sprintf("%d:%d", cnt, total)
		}
	}
	if prev.BlobSig != blobSig {
		prev.Sessions = nil
	}

	// Collect per-session message & part aggregates in one pass per layout so
	// unchanged sessions are skipped without touching their JSON blobs.
	msgStatsByLayout := map[string]map[string]aggStat{}
	partStatsByLayout := map[string]map[string]aggStat{}
	for _, doc := range sessions {
		if _, ok := msgStatsByLayout[doc.layout.name]; ok {
			continue
		}
		ms, err := loadAggStats(ctx, tx, doc.layout.msgStats)
		if err != nil {
			return "", nil, err
		}
		ps, err := loadAggStats(ctx, tx, doc.layout.partStats)
		if err != nil {
			return "", nil, err
		}
		msgStatsByLayout[doc.layout.name] = ms
		partStatsByLayout[doc.layout.name] = ps
	}

	next := opencodeDBCursor{
		BlobSig:  blobSig,
		Sessions: make(map[string]string, len(sessions)),
	}
	keepIDs := make([]string, 0, len(sessions))

	for _, doc := range sessions {
		keepIDs = append(keepIDs, doc.ID)
		ms := msgStatsByLayout[doc.layout.name][doc.ID]
		ps := partStatsByLayout[doc.layout.name][doc.ID]
		fp := fmt.Sprintf("%s|%d|%d|%s|%s|%s|%s|%d:%d:%d:%s|%d:%d:%d:%s",
			doc.layout.name, doc.Time.Created, doc.Time.Updated,
			doc.Title, doc.Directory, doc.ParentID, doc.ForkID,
			ms.count, ms.maxN, ms.bytes, ms.maxID,
			ps.count, ps.maxN, ps.bytes, ps.maxID)
		next.Sessions[doc.ID] = fp
		if prev.Sessions != nil && prev.Sessions[doc.ID] == fp {
			continue
		}

		rows, err := tx.QueryContext(ctx, doc.layout.messages, doc.ID)
		if err != nil {
			return "", nil, err
		}
		rawByID := map[string]json.RawMessage{}
		var ids []string
		for rows.Next() {
			var id string
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return "", nil, err
			}
			ids = append(ids, id)
			rawByID[id] = raw
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return "", nil, err
		}
		rows, err = tx.QueryContext(ctx, doc.layout.parts, doc.ID)
		if err != nil {
			return "", nil, fmt.Errorf("unsupported OpenCode part schema: %w", err)
		}
		byMessage := map[string][]json.RawMessage{}
		partsByMessage := map[string][]part{}
		for rows.Next() {
			var id string
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return "", nil, err
			}
			// Decode and validate once here (even for orphan parts without a
			// matching message) so emitSession doesn't unmarshal parts again.
			var p part
			if err := json.Unmarshal(raw, &p); err != nil {
				rows.Close()
				return "", nil, err
			}
			byMessage[id] = append(byMessage[id], json.RawMessage(raw))
			partsByMessage[id] = append(partsByMessage[id], p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return "", nil, err
		}
		messages := make([]parsedMessage, 0, len(ids))
		for _, id := range ids {
			var md messageDoc
			if err := json.Unmarshal(rawByID[id], &md); err != nil {
				return "", nil, err
			}
			md.ID = id
			md.SessionID = doc.ID
			md.Parts = partsByMessage[id]
			messages = append(messages, parsedMessage{
				doc:          md,
				raw:          rawByID[id],
				rawParts:     byMessage[id],
				replaceParts: true,
			})
		}
		if err := emitParsedSession(ctx, src.Path, doc.sessionDoc, messages, tx, sink); err != nil {
			return "", nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	stateBytes, err := json.Marshal(next)
	if err != nil {
		return "", nil, err
	}
	return string(stateBytes), keepIDs, nil
}
