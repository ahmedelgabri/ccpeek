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
func (*Adapter) ParseVersion() int     { return 4 } // v4: reasoning parts as thinking text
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
	// Resolve the actual parser queries without loading message or part data.
	// Checking only session IDs misses absent tables and required columns.
	for _, probe := range []struct {
		query string
		args  []any
	}{
		{databaseSessionsQuery, nil},
		{databaseMessagesQuery, []any{""}},
		{databasePartsQuery, []any{""}},
	} {
		if err := tx.QueryRowContext(ctx, probe.query+" LIMIT 0", probe.args...).Scan(); !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("unsupported OpenCode database schema: %w", err)
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM session`)
	if err != nil {
		return nil, fmt.Errorf("reading OpenCode sessions: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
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
	Directory string `json:"directory"`
	Time      struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
	} `json:"time"`
}
type messageDoc struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionID"`
	Role      string `json:"role"`
	Time      struct {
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
	Type   string          `json:"type"`
	Text   string          `json:"text"`
	Tool   string          `json:"tool"`
	CallID string          `json:"callID"`
	State  json.RawMessage `json:"state"`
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
	var msgs []json.RawMessage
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
		// Keep parts as raw JSON until emitSession decodes the merged message.
		// Unknown fields survive without custom part marshal methods.
		var md struct {
			ID    string            `json:"id"`
			Parts []json.RawMessage `json:"parts"`
		}
		if err := json.Unmarshal(raw, &md); err != nil {
			return fmt.Errorf("invalid message JSON %s: %w", path, err)
		}
		if md.ID == "" {
			md.ID = strings.TrimSuffix(name.Name(), ".json")
		}
		// The filename, not an unchecked JSON id, selects a directory to read.
		msgFileID := strings.TrimSuffix(name.Name(), ".json")
		if isSafeID(msgFileID) {
			partDir := filepath.Join(src.Root.Path, "storage", "part", msgFileID)
			parts, err := os.ReadDir(partDir)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			var loadedParts []json.RawMessage
			for _, p := range parts {
				if p.IsDir() || !strings.HasSuffix(p.Name(), ".json") {
					continue
				}
				data, err := os.ReadFile(filepath.Join(partDir, p.Name()))
				if err != nil {
					return err
				}
				loadedParts = append(loadedParts, json.RawMessage(data))
			}
			if len(loadedParts) > 0 {
				md.Parts = loadedParts
			}
		}
		// Preserve unknown message fields; merge the native parts without losing
		// raw provenance that a newer parser or the secret scanner may need.
		raw, err = withParts(raw, md.ID, doc.ID, md.Parts)
		if err != nil {
			return err
		}
		msgs = append(msgs, raw)
	}
	return emitSession(ctx, src.Path, doc, msgs, sink)
}

func withParts(raw []byte, id, sessionID string, parts []json.RawMessage) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("message must be an object")
	}
	object["id"], _ = json.Marshal(id)
	object["sessionID"], _ = json.Marshal(sessionID)
	encoded, err := json.Marshal(parts)
	if err != nil {
		return nil, err
	}
	object["parts"] = encoded
	return json.Marshal(object)
}

func emitSession(ctx context.Context, source string, doc sessionDoc, raws []json.RawMessage, sink agent.RecordSink) error {
	title := strings.TrimSpace(doc.Title)
	sess := canon.Session{Agent: Slug, ExternalID: doc.ID, Title: canon.TruncateBytes(title, canon.SessionTitleLimit), TitleOverride: title != "", CreatedAt: millis(doc.Time.Created), ModifiedAt: millis(doc.Time.Updated), CWD: doc.Directory, SourcePath: source}
	if err := sink.Session(sess); err != nil {
		return err
	}
	if doc.ParentID != "" {
		if err := sink.SessionRelation(canon.SessionRelation{Agent: Slug, FromExternalID: doc.ID, ToExternalID: doc.ParentID, Kind: canon.RelForkOf}); err != nil {
			return err
		}
	}
	toolSeq := 0
	for seq, raw := range raws {
		if err := ctx.Err(); err != nil {
			return err
		}
		var md messageDoc
		if err := json.Unmarshal(raw, &md); err != nil {
			return err
		}
		if md.SessionID != "" && md.SessionID != doc.ID {
			return fmt.Errorf("message %s belongs to session %s, not %s", md.ID, md.SessionID, doc.ID)
		}
		msg := canon.Message{SessionExternalID: doc.ID, Seq: seq, ExternalID: md.ID, ContentID: md.ID, Role: canon.Role(md.Role), Kind: canon.KindMessage, CreatedAt: millis(md.Time.Created), Provider: md.ProviderID, Model: md.ModelID, CWD: doc.Directory, Content: raw, Text: partsText(md.Parts), Thinking: partsThinking(md.Parts)}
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
		if err := sink.Message(msg); err != nil {
			return err
		}
		for _, p := range md.Parts {
			if p.Type != "tool" || p.Tool == "" {
				continue
			}
			st := decodeToolState(p.State)
			tc := canon.ToolCall{SessionExternalID: doc.ID, MessageSeq: seq, Seq: toolSeq, ExternalID: p.CallID, Name: p.Tool, Kind: normalizeTool(p.Tool), Input: st.rawInput(), ResultStatus: st.status(), ResultExcerpt: canon.TruncateBytes(st.Output, canon.ToolResultExcerptLimit), FilePath: st.Args.FilePath, Command: st.Args.Command, OldText: st.Args.OldString, NewText: cmp.Or(st.Args.NewString, st.Args.Content), StartedAt: millis(md.Time.Created)}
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
		FilePath  string `json:"filePath"`
		Command   string `json:"command"`
		OldString string `json:"oldString"`
		NewString string `json:"newString"`
		Content   string `json:"content"`
	}
	toolState struct {
		Status string           `json:"status"`
		Input  json.RawMessage  `json:"input"`
		Output string           `json:"output"`
		Args   opencodeToolArgs `json:"-"`
	}
)

func decodeToolState(raw json.RawMessage) toolState {
	var s toolState
	if json.Unmarshal(raw, &s) != nil {
		return toolState{}
	}
	_ = json.Unmarshal(s.Input, &s.Args)
	return s
}

func (s toolState) rawInput() json.RawMessage {
	if len(s.Input) > 0 {
		return s.Input
	}
	return json.RawMessage(`{}`)
}

func (s toolState) status() string {
	switch s.Status {
	case "completed":
		return "ok"
	case "error":
		return "error"
	default:
		return s.Status
	}
}

func normalizeTool(name string) canon.ToolKind {
	switch name {
	case "bash":
		return canon.ToolShell
	case "read":
		return canon.ToolFileRead
	case "write":
		return canon.ToolFileWrite
	case "edit", "patch":
		return canon.ToolFileEdit
	case "grep":
		return canon.ToolSearch
	case "glob", "list":
		return canon.ToolDiscovery
	case "task", "agent":
		return canon.ToolSubagent
	case "webfetch":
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

// Discovery probes these same queries so native precedence requires every
// table and column that parsing reads, including filter and ordering columns.
const (
	databaseSessionsQuery = `SELECT id,title,directory,time_created,time_updated,COALESCE(parent_id,'') FROM session ORDER BY id`
	databaseMessagesQuery = `SELECT id,data FROM message WHERE session_id=? ORDER BY id`
	databasePartsQuery    = `SELECT message_id,data FROM part WHERE session_id=? ORDER BY id`
)

func (a *Adapter) parseDatabase(ctx context.Context, src agent.SourceRef, sink agent.RecordSink) error {
	db, err := openDatabase(ctx, src.Path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, databaseSessionsQuery)
	if err != nil {
		return fmt.Errorf("unsupported OpenCode session schema: %w", err)
	}
	var sessions []sessionDoc
	for rows.Next() {
		var d sessionDoc
		if err := rows.Scan(&d.ID, &d.Title, &d.Directory, &d.Time.Created, &d.Time.Updated, &d.ParentID); err != nil {
			rows.Close()
			return err
		}
		sessions = append(sessions, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, doc := range sessions {
		rows, err := tx.QueryContext(ctx, databaseMessagesQuery, doc.ID)
		if err != nil {
			return err
		}
		rawByID := map[string]json.RawMessage{}
		var ids []string
		for rows.Next() {
			var id string
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
			rawByID[id] = raw
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.QueryContext(ctx, databasePartsQuery, doc.ID)
		if err != nil {
			return fmt.Errorf("unsupported OpenCode part schema: %w", err)
		}
		byMessage := map[string][]json.RawMessage{}
		for rows.Next() {
			var id string
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			// Validate even parts without a matching message.
			var p part
			if err := json.Unmarshal(raw, &p); err != nil {
				rows.Close()
				return err
			}
			byMessage[id] = append(byMessage[id], json.RawMessage(raw))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var messages []json.RawMessage
		for _, id := range ids {
			raw, err := withParts(rawByID[id], id, doc.ID, byMessage[id])
			if err != nil {
				return err
			}
			messages = append(messages, raw)
		}
		if err := emitSession(ctx, src.Path, doc, messages, sink); err != nil {
			return err
		}
	}
	return tx.Commit()
}
