// Package cursor is the Cursor CLI adapter — the launch set's only
// non-file source: one SQLite database per session at
// chats/{workspace-hash}/{session-uuid}/store.db, with hex-encoded (not
// encrypted) JSON in `meta` and `blobs` tables. The SourceRef is the
// per-session store.db file; change detection hashes it like any other
// file, and Parse queries it as a database — the SourceDatabase path the
// adapter framework was designed around.
//
// CAPABILITY NOTE: field mapping is fixture-based — no real cursor-agent
// corpus has been available to spike against, so transcripts/usage
// follow the documented store.db shape while tool calls are NOT yet
// extracted (their real blob shape is unknown). Unknown blob shapes are
// tolerated silently; revisit when a real store.db exists.
package cursor

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

// Slug identifies this adapter.
const Slug = canon.AgentSlug("cursor")

// Adapter implements agent.Adapter for Cursor.
type Adapter struct{}

// New returns the Cursor adapter.
func New() *Adapter { return &Adapter{} }

// Slug implements agent.Adapter.
func (*Adapter) Slug() canon.AgentSlug { return Slug }

// RootSpec implements agent.Adapter. Cursor documents no relocation env
// var of its own, so ccpeek provides one — needed anywhere the real
// ~/.cursor must not be scanned (tests, sandboxes).
func (*Adapter) RootSpec() agent.RootSpec {
	return agent.RootSpec{
		EnvVars:  []string{"CCPEEK_CURSOR_DIR"},
		Defaults: []string{"~/.cursor"},
	}
}

// Discover walks chats/{workspace-hash}/{session-uuid}/store.db. The
// workspace-hash directory is opaque; identity is the session uuid and
// context comes from the database itself.
func (*Adapter) Discover(ctx context.Context, root agent.Root) ([]agent.SourceRef, error) {
	chatsDir := filepath.Join(root.Path, "chats")
	wsDirs, err := os.ReadDir(chatsDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", chatsDir, err)
	}
	var refs []agent.SourceRef
	for _, ws := range wsDirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !ws.IsDir() {
			continue
		}
		sessions, err := os.ReadDir(filepath.Join(chatsDir, ws.Name()))
		if err != nil {
			continue
		}
		for _, sess := range sessions {
			if !sess.IsDir() {
				continue
			}
			dbPath := filepath.Join(chatsDir, ws.Name(), sess.Name(), "store.db")
			if fi, err := os.Stat(dbPath); err == nil && !fi.IsDir() {
				refs = append(refs, agent.SourceRef{
					Root: root, Path: dbPath, Kind: agent.SourceDatabase,
					// A live cursor-agent runs the store in WAL mode, so a
					// committed message can sit entirely in store.db-wal
					// while store.db's size, mtime, and bytes are unmoved:
					// without the companion, new messages stayed invisible
					// until something checkpointed. Parse reads THROUGH the
					// wal, so the recorded content hash has to describe the
					// wal too or it does not describe what was parsed. An
					// absent wal (checkpointed, or a store never opened
					// since) folds in as the "absent" marker, so it costs
					// nothing when the file is not there.
					CompanionPaths: []string{dbPath + "-wal"},
				})
			}
		}
	}
	return refs, nil
}

type metaDoc struct {
	Name          string `json:"name"`
	AgentID       string `json:"agentId"`
	CreatedAt     int64  `json:"createdAt"`
	WorkspaceRoot string `json:"workspaceRoot"`
}

type blobMessage struct {
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	Timestamp int64           `json:"timestamp"`
	Model     string          `json:"model"`
	Usage     *blobUsage      `json:"usage"`
}

type blobUsage struct {
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens"`
	CacheWriteTokens int64 `json:"cacheWriteTokens"`
}

// Parse opens the per-session database read-only and emits its records.
func (a *Adapter) Parse(ctx context.Context, src agent.SourceRef, sink agent.RecordSink) error {
	sdb, err := sql.Open("sqlite", sqliteutil.URI(src.Path, "mode=ro&_pragma=busy_timeout(5000)"))
	if err != nil {
		return fmt.Errorf("opening %s: %w", src.Path, err)
	}
	defer sdb.Close()

	// Session identity: directory name (uuid); meta enriches it.
	sessionID := filepath.Base(filepath.Dir(src.Path))
	sess := canon.Session{
		Agent:      Slug,
		ExternalID: sessionID,
		SourcePath: src.Path,
	}

	// The meta table may hold several rows; scan them in stable order and
	// take the first that decodes into a session document (one with a name
	// or workspace), instead of whatever row the engine returns first.
	metaRows, err := sdb.QueryContext(ctx, `SELECT value FROM meta ORDER BY rowid`)
	if err == nil {
		for metaRows.Next() {
			var metaHex string
			if metaRows.Scan(&metaHex) != nil {
				continue
			}
			var meta metaDoc
			if decodeHexJSON(metaHex, &meta) != nil ||
				(meta.Name == "" && meta.WorkspaceRoot == "" && meta.CreatedAt == 0) {
				continue
			}
			name := strings.TrimSpace(meta.Name)
			sess.Title = canon.TruncateBytes(name, canon.SessionTitleLimit)
			sess.TitleOverride = name != ""
			sess.CWD = meta.WorkspaceRoot
			if meta.CreatedAt > 0 {
				sess.CreatedAt = time.UnixMilli(meta.CreatedAt).UTC()
			}
			break
		}
		metaRows.Close()
		if err := metaRows.Err(); err != nil {
			return err
		}
	} else if !isMissingTable(err) {
		return fmt.Errorf("reading meta from %s: %w", src.Path, err)
	}

	rows, err := sdb.QueryContext(ctx, `SELECT id, data FROM blobs ORDER BY id`)
	if err != nil {
		if isMissingTable(err) {
			return sink.Issue(canon.Issue{
				Agent: Slug, Severity: canon.SeverityWarn, Category: "format",
				SourcePath: src.Path, Detail: "store.db without a blobs table",
			})
		}
		return fmt.Errorf("reading blobs from %s: %w", src.Path, err)
	}
	defer rows.Close()

	type blobRow struct {
		id  string
		msg blobMessage
		raw []byte
	}
	var msgs []blobRow
	for rows.Next() {
		var id, dataHex string
		if err := rows.Scan(&id, &dataHex); err != nil {
			return err
		}
		raw, err := hex.DecodeString(strings.TrimSpace(dataHex))
		if err != nil {
			if serr := sink.Issue(canon.Issue{
				Agent: Slug, Severity: canon.SeverityWarn, Category: "parse",
				SourcePath: src.Path,
				Detail:     fmt.Sprintf("blob %s is not hex-encoded", id),
			}); serr != nil {
				return serr
			}
			continue
		}
		var msg blobMessage
		if json.Unmarshal(raw, &msg) != nil || msg.Role == "" {
			continue // non-message blob (checkpoints, internal state): tolerated
		}
		msgs = append(msgs, blobRow{id: id, msg: msg, raw: raw})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(msgs) == 0 {
		return nil
	}
	sort.Slice(msgs, func(i, j int) bool { return lessBlobID(msgs[i].id, msgs[j].id) })

	for _, b := range msgs {
		if b.msg.Timestamp <= 0 {
			continue
		}
		ts := time.UnixMilli(b.msg.Timestamp).UTC()
		if sess.CreatedAt.IsZero() {
			sess.CreatedAt = ts
		}
		if ts.After(sess.ModifiedAt) {
			sess.ModifiedAt = ts
		}
	}
	if sess.Title == "" {
		for _, b := range msgs {
			if b.msg.Role == "user" {
				if t := contentText(b.msg.Content); t != "" {
					sess.Title = canon.TruncateBytes(strings.TrimSpace(t), canon.SessionTitleLimit)
					break
				}
			}
		}
	}

	if err := sink.Session(sess); err != nil {
		return err
	}
	for seq, b := range msgs {
		var createdAt time.Time
		if b.msg.Timestamp > 0 {
			createdAt = time.UnixMilli(b.msg.Timestamp).UTC()
		}
		msg := canon.Message{
			SessionExternalID: sessionID,
			Seq:               seq,
			ExternalID:        b.id,
			Role:              canon.Role(b.msg.Role),
			Kind:              canon.KindMessage,
			CreatedAt:         createdAt,
			Model:             b.msg.Model,
			CWD:               sess.CWD,
			Content:           json.RawMessage(b.raw),
			Text:              contentText(b.msg.Content),
		}
		if b.msg.Usage != nil {
			msg.Usage = &canon.Usage{
				InputTokens:      b.msg.Usage.InputTokens,
				OutputTokens:     b.msg.Usage.OutputTokens,
				CacheReadTokens:  b.msg.Usage.CacheReadTokens,
				CacheWriteTokens: b.msg.Usage.CacheWriteTokens,
			}
		}
		if err := sink.Message(msg); err != nil {
			return err
		}
	}
	return nil
}

// lessBlobID orders blob ids the way the store means them, not the way Go
// compares strings. `SELECT ... ORDER BY id` already sorts numerically when
// the column has INTEGER affinity, but the ids are scanned as strings and
// re-sorted here — and a plain string compare puts 10 and 11 before 2, so a
// store with more than nine blobs got its seq, title, and created_at from a
// shuffled transcript. Numeric when BOTH sides are integers, lexicographic
// otherwise (uuid-shaped ids, mixed stores), which keeps the order total.
func lessBlobID(a, b string) bool {
	na, erra := strconv.ParseInt(a, 10, 64)
	nb, errb := strconv.ParseInt(b, 10, 64)
	if (erra == nil) != (errb == nil) {
		return erra == nil
	}
	if erra == nil && errb == nil {
		if na != nb {
			return na < nb
		}
		return a < b // same value, different spelling ("07" vs "7")
	}
	return a < b
}

func decodeHexJSON(hexStr string, v any) error {
	raw, err := hex.DecodeString(strings.TrimSpace(hexStr))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func contentText(content json.RawMessage) string {
	if len(content) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func isMissingTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}
