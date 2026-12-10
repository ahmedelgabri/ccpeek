// Package antigravity is the Google Antigravity (CLI / Desktop / IDE) adapter.
//
// Antigravity stores each conversation under
// <root>/brain/<conversation-id>/.system_generated/logs/transcript_full.jsonl
// (with a compact transcript.jsonl fallback), session metadata and subagent
// links in <root>/conversation_summaries.db, prompt history in
// <root>/history.jsonl, and generated markdown artifacts under
// <root>/brain/<conversation-id>/*.md.
package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/jsonl"
	"github.com/ahmedelgabri/ccpeek/internal/sqliteutil"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Slug identifies this adapter.
const Slug = canon.AgentSlug("antigravity")

const maxLineBytes = 10 * 1024 * 1024

type convSummary struct {
	Title     string
	CWD       string
	ParentID  string
	AgentName string
}

// Adapter implements agent.Adapter, agent.TailParser, and agent.ParseVersioner
// for Google Antigravity. Discover snapshots conversation_summaries.db once per
// root so concurrent transcript parses never contend on the live database.
type Adapter struct {
	mu        sync.RWMutex
	summaries map[string]map[string]convSummary
}

// New returns the Antigravity adapter.
func New() *Adapter {
	return &Adapter{summaries: make(map[string]map[string]convSummary)}
}

// Slug implements agent.Adapter.
func (*Adapter) Slug() canon.AgentSlug { return Slug }

// ParseVersion implements agent.ParseVersioner.
func (*Adapter) ParseVersion() int { return 1 }

// RootSpec implements agent.Adapter. ANTIGRAVITY_DATA_DIR accepts one or more
// comma-separated directories; by default both CLI and Desktop/IDE roots are
// checked and absent ones are ignored.
func (*Adapter) RootSpec() agent.RootSpec {
	return agent.RootSpec{
		EnvVars:   []string{"ANTIGRAVITY_DATA_DIR"},
		EnvIsList: true,
		Defaults:  []string{"~/.gemini/antigravity-cli", "~/.gemini/antigravity"},
	}
}

// Discover enumerates transcripts, top-level brain markdown artifacts, and
// prompt history under root.
func (a *Adapter) Discover(ctx context.Context, root agent.Root) ([]agent.SourceRef, error) {
	summaries, err := loadSummaries(ctx, filepath.Join(root.Path, "conversation_summaries.db"))
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.summaries[root.Path] = summaries
	a.mu.Unlock()

	var refs []agent.SourceRef

	brainDir := filepath.Join(root.Path, "brain")
	entries, err := os.ReadDir(brainDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, ent := range entries {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		convID := ent.Name()
		convDir := filepath.Join(brainDir, convID)

		// Prefer transcript_full.jsonl (untruncated tool outputs); fall back
		// to compact transcript.jsonl when full logs are absent.
		logsDir := filepath.Join(convDir, ".system_generated", "logs")
		transcriptPath := ""
		for _, name := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
			candidate := filepath.Join(logsDir, name)
			if fi, err := os.Stat(candidate); err == nil && fi.Mode().IsRegular() {
				transcriptPath = candidate
				break
			}
		}
		if transcriptPath != "" {
			refs = append(refs, agent.SourceRef{
				Root:           root,
				Path:           transcriptPath,
				Kind:           agent.SourceFile,
				MetadataDigest: summaryDigest(summaries[convID]),
			})
		}

		// Top-level markdown artifacts produced by this conversation.
		convEntries, err := os.ReadDir(convDir)
		if err != nil {
			continue
		}
		for _, ce := range convEntries {
			if ce.IsDir() || strings.HasPrefix(ce.Name(), ".") {
				continue
			}
			if strings.HasSuffix(strings.ToLower(ce.Name()), ".md") {
				refs = append(refs, agent.SourceRef{
					Root: root,
					Path: filepath.Join(convDir, ce.Name()),
					Kind: agent.SourceFile,
				})
			}
		}
	}

	histPath := filepath.Join(root.Path, "history.jsonl")
	if fi, err := os.Stat(histPath); err == nil && fi.Mode().IsRegular() {
		refs = append(refs, agent.SourceRef{
			Root:            root,
			Path:            histPath,
			Kind:            agent.SourceFile,
			HistorySnapshot: true,
		})
	}

	return refs, nil
}

func summaryDigest(s convSummary) string {
	if s == (convSummary{}) {
		return ""
	}
	return s.Title + "\x00" + s.CWD + "\x00" + s.ParentID + "\x00" + s.AgentName
}

func (a *Adapter) summaryFor(rootPath, convID string) convSummary {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.summaries[rootPath][convID]
}

// loadSummaries reads conversation metadata from conversation_summaries.db in
// read-only mode so Antigravity's live daemon is never blocked. Missing DBs or
// missing tables return an empty map without error.
func loadSummaries(ctx context.Context, dbPath string) (map[string]convSummary, error) {
	out := make(map[string]convSummary)
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	dsn := sqliteutil.URI(dbPath, "mode=ro&_pragma=busy_timeout(2000)&_pragma=query_only(1)")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return out, nil
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, `
		SELECT conversation_id, title, workspace_uris, parent_conversation_id, agent_name
		FROM conversation_summaries`)
	if err != nil {
		// Uninitialized or incompatible schema: transcripts still parse standalone.
		return out, nil
	}
	for rows.Next() {
		var id, title, workspacesJSON, parentID, agentName string
		if err := rows.Scan(&id, &title, &workspacesJSON, &parentID, &agentName); err != nil {
			continue
		}
		if id == "" {
			continue
		}
		out[id] = convSummary{
			Title:     strings.TrimSpace(title),
			CWD:       firstWorkspacePath(workspacesJSON),
			ParentID:  strings.TrimSpace(parentID),
			AgentName: strings.TrimSpace(agentName),
		}
	}
	rows.Close()

	// Backfill parent links from conversation_parents when present.
	prows, err := db.QueryContext(ctx, `SELECT conversation_id, parent_id FROM conversation_parents`)
	if err == nil {
		for prows.Next() {
			var id, parent string
			if err := prows.Scan(&id, &parent); err != nil || id == "" || parent == "" {
				continue
			}
			s := out[id]
			if s.ParentID == "" {
				s.ParentID = strings.TrimSpace(parent)
				out[id] = s
			}
		}
		prows.Close()
	}
	return out, nil
}

func firstWorkspacePath(workspacesJSON string) string {
	var uris []string
	if err := json.Unmarshal([]byte(workspacesJSON), &uris); err != nil || len(uris) == 0 {
		return ""
	}
	for _, raw := range uris {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.HasPrefix(raw, "file://") {
			if u, err := url.Parse(raw); err == nil && u.Path != "" {
				return u.Path
			}
			return strings.TrimPrefix(raw, "file://")
		}
		return raw
	}
	return ""
}

// Parse implements agent.Adapter.
func (a *Adapter) Parse(ctx context.Context, src agent.SourceRef, sink agent.RecordSink) error {
	_, err := a.ParseTail(ctx, src, agent.TailState{}, sink)
	return err
}

// ParseTail implements agent.TailParser. Only transcript JSONL files carry
// append-cursor state; history and markdown artifacts return a zero state.
func (a *Adapter) ParseTail(ctx context.Context, src agent.SourceRef, state agent.TailState, sink agent.RecordSink) (agent.TailState, error) {
	if src.HistorySnapshot || filepath.Base(src.Path) == "history.jsonl" {
		return agent.TailState{}, parseHistory(ctx, src, sink)
	}
	if strings.HasSuffix(strings.ToLower(src.Path), ".md") {
		return agent.TailState{}, parseArtifact(src, sink)
	}
	return a.parseTranscript(ctx, src, state, sink)
}

type historyLine struct {
	Display        string `json:"display"`
	Timestamp      int64  `json:"timestamp"`
	Workspace      string `json:"workspace"`
	ConversationID string `json:"conversationId"`
}

func parseHistory(ctx context.Context, src agent.SourceRef, sink agent.RecordSink) error {
	f, err := os.Open(src.Path)
	if err != nil {
		return fmt.Errorf("opening %s: %w", src.Path, err)
	}
	defer f.Close()

	return jsonl.Scan(f, maxLineBytes, func(lineNo int, raw []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var h historyLine
		if err := json.Unmarshal(raw, &h); err != nil {
			return sink.Issue(canon.Issue{
				Agent: Slug, Severity: canon.SeverityWarn, Category: "parse",
				SourcePath: src.Path, Line: lineNo,
				Detail: fmt.Sprintf("skipping unparseable history line: %v", err),
			})
		}
		display := strings.TrimSpace(h.Display)
		if display == "" {
			return nil
		}
		var ts time.Time
		if h.Timestamp > 0 {
			ts = time.UnixMilli(h.Timestamp).UTC()
		}
		return sink.History(canon.HistoryEntry{
			Agent:             Slug,
			Display:           display,
			Timestamp:         ts,
			SessionExternalID: h.ConversationID,
		})
	}, func(lineNo int, size int64) error {
		return sink.Issue(canon.Issue{
			Agent: Slug, Severity: canon.SeverityWarn, Category: "parse",
			SourcePath: src.Path, Line: lineNo,
			Detail: fmt.Sprintf("skipping oversized history line (%d bytes > %d limit)", size, maxLineBytes),
		})
	})
}

func parseArtifact(src agent.SourceRef, sink agent.RecordSink) error {
	body, err := os.ReadFile(src.Path)
	if err != nil {
		return fmt.Errorf("reading artifact %s: %w", src.Path, err)
	}
	convID := filepath.Base(filepath.Dir(src.Path))
	fileName := filepath.Base(src.Path)
	kind := artifactKindFor(fileName)
	name := convID + "/" + fileName
	if err := sink.Artifact(canon.Artifact{
		Agent:      Slug,
		Kind:       kind,
		Name:       name,
		Content:    string(body),
		SourcePath: src.Path,
	}); err != nil {
		return err
	}
	if convID != "" && convID != "." && convID != string(filepath.Separator) {
		return sink.ArtifactLink(canon.ArtifactLink{
			Agent:             Slug,
			ArtifactKind:      kind,
			ArtifactName:      name,
			SessionExternalID: convID,
			Relation:          canon.LinkProducedBy,
			Evidence:          canon.EvidenceIDMatch,
		})
	}
	return nil
}

func artifactKindFor(fileName string) canon.ArtifactKind {
	lower := strings.ToLower(fileName)
	switch {
	case strings.Contains(lower, "task"):
		return canon.ArtifactTaskGroup
	case strings.Contains(lower, "memory"):
		return canon.ArtifactMemory
	default:
		return canon.ArtifactPlan
	}
}

type transcriptStep struct {
	StepIndex       int             `json:"step_index"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Status          string          `json:"status"`
	CreatedAt       string          `json:"created_at"`
	Content         string          `json:"content"`
	Thinking        string          `json:"thinking"`
	Model           string          `json:"model"`
	Error           string          `json:"error"`
	InputTokens     int64           `json:"input_tokens"`
	OutputTokens    int64           `json:"output_tokens"`
	CacheReadTokens int64           `json:"cache_read_tokens"`
	ToolCalls       []rawToolCall   `json:"tool_calls"`
	Raw             json.RawMessage `json:"-"`
}

type rawToolCall struct {
	Name string                     `json:"name"`
	Args map[string]json.RawMessage `json:"args"`
}

func convIDFromTranscriptPath(path string) string {
	// Expected layout: <root>/brain/<convID>/.system_generated/logs/<file>.jsonl
	logsDir := filepath.Dir(path)
	sysDir := filepath.Dir(logsDir)
	convDir := filepath.Dir(sysDir)
	id := filepath.Base(convDir)
	if id == "" || id == "." || id == string(filepath.Separator) {
		return strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	return id
}

var errLineTooLong = errors.New("line exceeds size limit")

func readLine(r *bufio.Reader, scratch []byte) ([]byte, []byte, error) {
	frag, err := r.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		if err == nil && len(frag) > maxLineBytes {
			return frag, scratch, errLineTooLong
		}
		return frag, scratch, err
	}
	line := append(scratch[:0], frag...)
	for {
		frag, err = r.ReadSlice('\n')
		line = append(line, frag...)
		if err == bufio.ErrBufferFull {
			if len(line) > maxLineBytes {
				return line, line, errLineTooLong
			}
			continue
		}
		if err == nil && len(line) > maxLineBytes {
			return line, line, errLineTooLong
		}
		return line, line, err
	}
}

func drainLine(r *bufio.Reader, w io.Writer) (n int64, terminated bool, err error) {
	for {
		frag, rerr := r.ReadSlice('\n')
		if _, werr := w.Write(frag); werr != nil {
			return n, false, werr
		}
		n += int64(len(frag))
		switch rerr {
		case bufio.ErrBufferFull:
			continue
		case nil:
			return n, true, nil
		default:
			return n, false, rerr
		}
	}
}

func (a *Adapter) parseTranscript(ctx context.Context, src agent.SourceRef, state agent.TailState, sink agent.RecordSink) (agent.TailState, error) {
	f, err := os.Open(src.Path)
	if err != nil {
		return agent.TailState{}, fmt.Errorf("opening %s: %w", src.Path, err)
	}
	defer f.Close()

	hasher := sha256.New()
	resuming := state.Offset > 0
	switch {
	case resuming && len(state.ResumeHash) > 0:
		if err := hasher.(encoding.BinaryUnmarshaler).UnmarshalBinary(state.ResumeHash); err != nil {
			return agent.TailState{}, agent.ErrTailInvalid
		}
		if _, err := f.Seek(state.Offset, io.SeekStart); err != nil {
			return agent.TailState{}, agent.ErrTailInvalid
		}
	case resuming:
		if n, err := io.CopyN(hasher, f, state.Offset); err != nil || n < state.Offset {
			return agent.TailState{}, agent.ErrTailInvalid
		}
		if hex.EncodeToString(hasher.Sum(nil)) != state.PrefixHash {
			return agent.TailState{}, agent.ErrTailInvalid
		}
	default:
		state = agent.TailState{}
	}

	r := bufio.NewReaderSize(f, 64*1024)
	convID := convIDFromTranscriptPath(src.Path)
	summary := a.summaryFor(src.Root.Path, convID)

	sess := canon.Session{
		Agent:      Slug,
		ExternalID: convID,
		SourcePath: src.Path,
		CWD:        summary.CWD,
	}
	hasSummaryTitle := summary.Title != ""
	if hasSummaryTitle {
		sess.Title = canon.TruncateBytes(summary.Title, canon.SessionTitleLimit)
		sess.TitleOverride = true
	}

	emittedSession := false
	emitSession := func() error {
		if emittedSession {
			return nil
		}
		emittedSession = true
		if err := sink.Session(sess); err != nil {
			return err
		}
		if !resuming && summary.ParentID != "" && summary.ParentID != convID {
			var ev json.RawMessage
			if summary.AgentName != "" {
				ev, _ = json.Marshal(map[string]string{"agentType": summary.AgentName})
			}
			if err := sink.SessionRelation(canon.SessionRelation{
				Agent:          Slug,
				FromExternalID: convID,
				ToExternalID:   summary.ParentID,
				Kind:           canon.RelSubagentOf,
				Evidence:       ev,
			}); err != nil {
				return err
			}
		}
		return nil
	}

	var (
		lineBuf      []byte
		offset       = state.Offset
		lineNo       = state.LineNo
		messageCount = 0
		toolCount    = 0
		pendingCalls []string
		lastModel    string
		lastProvider string
	)

	for {
		if err := ctx.Err(); err != nil {
			return state, err
		}
		var raw []byte
		var rerr error
		raw, lineBuf, rerr = readLine(r, lineBuf)
		if rerr == errLineTooLong {
			var rest int64
			terminated := len(raw) > 0 && raw[len(raw)-1] == '\n'
			if terminated {
				hasher.Write(raw)
			} else {
				snap, serr := hasher.(encoding.BinaryMarshaler).MarshalBinary()
				if serr != nil {
					return state, serr
				}
				hasher.Write(raw)
				var derr error
				rest, terminated, derr = drainLine(r, hasher)
				if derr != nil && derr != io.EOF {
					return state, fmt.Errorf("reading %s: %w", src.Path, derr)
				}
				if !terminated {
					if err := hasher.(encoding.BinaryUnmarshaler).UnmarshalBinary(snap); err != nil {
						return state, err
					}
					break
				}
			}
			offset += int64(len(raw)) + rest
			lineNo++
			if serr := sink.Issue(canon.Issue{
				Agent: Slug, Severity: canon.SeverityWarn, Category: "parse",
				SourcePath: src.Path, Line: lineNo,
				Detail: fmt.Sprintf("skipping oversized line (%d bytes > %d limit)", int64(len(raw))+rest, maxLineBytes),
			}); serr != nil {
				return state, serr
			}
			continue
		}
		if rerr != nil && rerr != io.EOF {
			return state, fmt.Errorf("reading %s: %w", src.Path, rerr)
		}
		if len(raw) == 0 || raw[len(raw)-1] != '\n' {
			// Partial trailing line mid-write: leave for the next pass.
			break
		}
		hasher.Write(raw)
		offset += int64(len(raw))
		lineNo++

		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			continue
		}
		var step transcriptStep
		if err := json.Unmarshal(trimmed, &step); err != nil {
			if serr := sink.Issue(canon.Issue{
				Agent: Slug, Severity: canon.SeverityWarn, Category: "parse",
				SourcePath: src.Path, Line: lineNo,
				Detail: fmt.Sprintf("skipping unparseable line: %v", err),
			}); serr != nil {
				return state, serr
			}
			continue
		}

		ts := parseTimestamp(step.CreatedAt)
		if !ts.IsZero() {
			if sess.CreatedAt.IsZero() || ts.Before(sess.CreatedAt) {
				sess.CreatedAt = ts
			}
			if ts.After(sess.ModifiedAt) {
				sess.ModifiedAt = ts
			}
		}

		switch step.Type {
		case "USER_INPUT":
			pendingCalls = nil
			text := extractUserRequest(step.Content)
			if !hasSummaryTitle && sess.Title == "" && text != "" {
				sess.Title = canon.TruncateBytes(firstLine(text), canon.SessionTitleLimit)
			}
			if err := emitSession(); err != nil {
				return state, err
			}
			msgSeq := state.MessageSeq + messageCount
			messageCount++
			if err := sink.Message(canon.Message{
				SessionExternalID: convID,
				Seq:               msgSeq,
				ExternalID:        fmt.Sprintf("step:%d", step.StepIndex),
				Role:              canon.RoleUser,
				Kind:              canon.KindMessage,
				CreatedAt:         ts,
				CWD:               sess.CWD,
				Content:           copyRaw(trimmed),
				Text:              text,
			}); err != nil {
				return state, err
			}

		case "PLANNER_RESPONSE":
			pendingCalls = nil
			model, effort := splitModelEffort(strings.TrimSpace(step.Model))
			if model != "" {
				lastModel = model
				lastProvider = inferProvider(model)
			}
			var usage *canon.Usage
			if step.InputTokens > 0 || step.OutputTokens > 0 || step.CacheReadTokens > 0 {
				usage = &canon.Usage{
					InputTokens:     step.InputTokens,
					OutputTokens:    step.OutputTokens,
					CacheReadTokens: step.CacheReadTokens,
					RequestID:       fmt.Sprintf("step:%d", step.StepIndex),
				}
			}
			if err := emitSession(); err != nil {
				return state, err
			}
			msgSeq := state.MessageSeq + messageCount
			messageCount++
			if err := sink.Message(canon.Message{
				SessionExternalID: convID,
				Seq:               msgSeq,
				ExternalID:        fmt.Sprintf("step:%d", step.StepIndex),
				ContentID:         fmt.Sprintf("%s:%d", convID, step.StepIndex),
				Role:              canon.RoleAssistant,
				Kind:              canon.KindMessage,
				CreatedAt:         ts,
				Provider:          lastProvider,
				Model:             model,
				CWD:               sess.CWD,
				Content:           copyRaw(trimmed),
				Text:              step.Content,
				Thinking:          strings.TrimSpace(step.Thinking),
				Effort:            effort,
				Usage:             usage,
			}); err != nil {
				return state, err
			}

			for idx, tc := range step.ToolCalls {
				callID := fmt.Sprintf("step:%d:%d", step.StepIndex, idx)
				call := buildToolCall(convID, msgSeq, state.ToolSeq+toolCount, callID, ts, tc)
				toolCount++
				if err := sink.ToolCall(call); err != nil {
					return state, err
				}
				pendingCalls = append(pendingCalls, callID)
			}

		case "GENERIC":
			if step.Source != "MODEL" {
				continue
			}
			if len(pendingCalls) == 0 {
				if resuming {
					// Tool result arrived across a tail boundary whose issuing
					// PLANNER_RESPONSE was indexed on an earlier pass; fall back
					// to a full re-parse so the result pairs with its call.
					return agent.TailState{}, agent.ErrTailInvalid
				}
				continue
			}
			callID := pendingCalls[0]
			pendingCalls = pendingCalls[1:]
			completedAt, body := stripResultTimestamps(step.Content, ts)
			status := "ok"
			if step.Error != "" || step.Status == "ERROR" || step.Status == "CANCELED" || isErrorOutput(body) {
				status = "error"
			}
			if body == "" && step.Error != "" {
				body = step.Error
			}
			if !completedAt.IsZero() && completedAt.After(sess.ModifiedAt) {
				sess.ModifiedAt = completedAt
			}
			if err := emitSession(); err != nil {
				return state, err
			}
			if err := sink.ToolResult(canon.ToolResult{
				SessionExternalID: convID,
				CallExternalID:    callID,
				Status:            status,
				Excerpt:           canon.TruncateBytes(body, canon.ToolResultExcerptLimit),
				Content:           body,
				At:                completedAt,
			}); err != nil {
				return state, err
			}

		case "CHECKPOINT":
			pendingCalls = nil
			if err := emitSession(); err != nil {
				return state, err
			}
			msgSeq := state.MessageSeq + messageCount
			messageCount++
			var usage *canon.Usage
			if step.InputTokens > 0 || step.OutputTokens > 0 || step.CacheReadTokens > 0 {
				usage = &canon.Usage{
					InputTokens:     step.InputTokens,
					OutputTokens:    step.OutputTokens,
					CacheReadTokens: step.CacheReadTokens,
					RequestID:       fmt.Sprintf("step:%d", step.StepIndex),
				}
			}
			if err := sink.Message(canon.Message{
				SessionExternalID: convID,
				Seq:               msgSeq,
				ExternalID:        fmt.Sprintf("step:%d", step.StepIndex),
				ContentID:         fmt.Sprintf("%s:%d", convID, step.StepIndex),
				Role:              canon.RoleSystem,
				Kind:              canon.KindCompaction,
				CreatedAt:         ts,
				Provider:          lastProvider,
				Model:             lastModel,
				Content:           copyRaw(trimmed),
				Text:              step.Content,
				Usage:             usage,
			}); err != nil {
				return state, err
			}
			before := step.InputTokens + step.CacheReadTokens
			if err := sink.SessionEvent(canon.SessionEvent{
				SessionExternalID: convID,
				MessageSeq:        msgSeq,
				Kind:              canon.EventCompaction,
				At:                ts,
				Label:             "auto",
				Detail:            canon.CompactionDetail(before, step.OutputTokens),
			}); err != nil {
				return state, err
			}

		case "ERROR_MESSAGE":
			if err := emitSession(); err != nil {
				return state, err
			}
			detail := strings.TrimSpace(step.Error)
			if detail == "" {
				detail = strings.TrimSpace(step.Content)
			}
			if err := sink.SessionEvent(canon.SessionEvent{
				SessionExternalID: convID,
				MessageSeq:        max(state.MessageSeq+messageCount-1, 0),
				Kind:              canon.EventAPIError,
				At:                ts,
				Label:             "error",
				Detail:            canon.TruncateBytes(detail, canon.EventDetailLimit),
			}); err != nil {
				return state, err
			}
		}
	}

	if emittedSession {
		if err := sink.Session(sess); err != nil {
			return state, err
		}
	}

	return agent.TailState{
		Offset:     offset,
		PrefixHash: hex.EncodeToString(hasher.Sum(nil)),
		MessageSeq: state.MessageSeq + messageCount,
		ToolSeq:    state.ToolSeq + toolCount,
		LineNo:     lineNo,
	}, nil
}

func copyRaw(b []byte) json.RawMessage {
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func parseTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func extractUserRequest(content string) string {
	const openTag = "<USER_REQUEST>"
	const closeTag = "</USER_REQUEST>"
	if start := strings.Index(content, openTag); start >= 0 {
		rest := content[start+len(openTag):]
		if end := strings.Index(rest, closeTag); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(content)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func inferProvider(model string) string {
	lower := strings.ToLower(model)
	switch {
	case strings.HasPrefix(lower, "gemini"):
		return "google"
	case strings.HasPrefix(lower, "claude"):
		return "anthropic"
	case strings.HasPrefix(lower, "gpt"), strings.HasPrefix(lower, "o1"), strings.HasPrefix(lower, "o3"), strings.HasPrefix(lower, "o4"):
		return "openai"
	default:
		return ""
	}
}

func splitModelEffort(model string) (base, effort string) {
	lower := strings.ToLower(model)
	for _, level := range []string{"minimal", "low", "medium", "high", "max"} {
		suffix := "-" + level
		if strings.HasSuffix(lower, suffix) && len(model) > len(suffix) {
			return model[:len(model)-len(suffix)], level
		}
	}
	return model, ""
}

func classifyTool(name string) canon.ToolKind {
	switch name {
	case "run_command", "command_status", "send_command_input":
		return canon.ToolShell
	case "read_file", "view_file", "view_file_outline", "view_code_item":
		return canon.ToolFileRead
	case "edit_file", "replace_file_content", "multi_replace_file_content":
		return canon.ToolFileEdit
	case "write_file", "write_to_file":
		return canon.ToolFileWrite
	case "grep_search", "find_by_name":
		return canon.ToolSearch
	case "list_dir":
		return canon.ToolDiscovery
	case "search_web", "read_url_content":
		return canon.ToolWeb
	case "invoke_subagent", "swarm", "run_workflow":
		return canon.ToolSubagent
	default:
		return canon.ToolOther
	}
}

func buildToolCall(convID string, msgSeq, toolSeq int, callID string, startedAt time.Time, tc rawToolCall) canon.ToolCall {
	input, _ := json.Marshal(tc.Args)
	if len(input) == 0 || string(input) == "null" {
		input = json.RawMessage("{}")
	}
	kind := classifyTool(tc.Name)
	call := canon.ToolCall{
		SessionExternalID: convID,
		MessageSeq:        msgSeq,
		Seq:               toolSeq,
		ExternalID:        callID,
		Name:              tc.Name,
		Kind:              kind,
		Input:             input,
		StartedAt:         startedAt,
	}
	switch kind {
	case canon.ToolShell:
		call.Command = argString(tc.Args, "CommandLine", "command", "Input")
	case canon.ToolFileRead:
		call.FilePath = argString(tc.Args, "Path", "AbsolutePath", "File", "path")
	case canon.ToolFileWrite:
		call.FilePath = argString(tc.Args, "Path", "TargetFile", "path")
		content := argString(tc.Args, "Content", "CodeContent", "content")
		call.NewText = content
		if content != "" {
			call.Lines = &canon.LineCounts{Added: canon.CountTextLines(content)}
		}
	case canon.ToolFileEdit:
		call.FilePath = argString(tc.Args, "Path", "TargetFile", "path")
		call.OldText, call.NewText, call.Lines = extractEditDiff(tc.Args)
	case canon.ToolSearch, canon.ToolDiscovery:
		call.FilePath = argString(tc.Args, "SearchPath", "SearchDirectory", "DirectoryPath", "Path")
	}
	return call
}

func argString(args map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		raw, ok := args[k]
		if !ok || len(raw) == 0 {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			// Compact transcript.jsonl double-quotes string arg values.
			if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
				if unq, err := strconv.Unquote(s); err == nil {
					s = unq
				}
			}
			if s != "" {
				return s
			}
		}
	}
	return ""
}

func extractEditDiff(args map[string]json.RawMessage) (oldText, newText string, lines *canon.LineCounts) {
	if target := argString(args, "Target", "TargetContent"); target != "" || argString(args, "Replacement", "ReplacementContent") != "" {
		repl := argString(args, "Replacement", "ReplacementContent")
		return target, repl, diffCounts(target, repl)
	}
	// Multi-edit forms: edit_file(Edits) or multi_replace_file_content(ReplacementChunks).
	for _, key := range []string{"Edits", "ReplacementChunks"} {
		raw, ok := args[key]
		if !ok || len(raw) == 0 {
			continue
		}
		var edits []struct {
			Target             string `json:"Target"`
			Replacement        string `json:"Replacement"`
			TargetContent      string `json:"TargetContent"`
			ReplacementContent string `json:"ReplacementContent"`
		}
		if err := json.Unmarshal(raw, &edits); err != nil || len(edits) == 0 {
			continue
		}
		var olds, news []string
		var added, removed int
		for _, e := range edits {
			o := e.Target
			if o == "" {
				o = e.TargetContent
			}
			n := e.Replacement
			if n == "" {
				n = e.ReplacementContent
			}
			if o != "" {
				olds = append(olds, o)
			}
			if n != "" {
				news = append(news, n)
			}
			if c := diffCounts(o, n); c != nil {
				added += c.Added
				removed += c.Removed
			}
		}
		var lc *canon.LineCounts
		if added > 0 || removed > 0 {
			lc = &canon.LineCounts{Added: added, Removed: removed}
		}
		return strings.Join(olds, "\n---\n"), strings.Join(news, "\n---\n"), lc
	}
	return "", "", nil
}

func diffCounts(oldText, newText string) *canon.LineCounts {
	if oldText == "" && newText == "" {
		return nil
	}
	return &canon.LineCounts{
		Added:   canon.CountTextLines(newText),
		Removed: canon.CountTextLines(oldText),
	}
}

func stripResultTimestamps(content string, fallback time.Time) (time.Time, string) {
	completed := fallback
	rest := content
	for range 2 {
		line, after, hasNL := strings.Cut(rest, "\n")
		switch {
		case strings.HasPrefix(line, "Created At: "):
			if hasNL {
				rest = after
			} else {
				rest = ""
			}
		case strings.HasPrefix(line, "Completed At: "):
			if t := parseTimestamp(strings.TrimPrefix(line, "Completed At: ")); !t.IsZero() {
				completed = t
			}
			if hasNL {
				rest = after
			} else {
				rest = ""
			}
		default:
			return completed, strings.TrimSpace(rest)
		}
	}
	return completed, strings.TrimSpace(rest)
}

func isErrorOutput(body string) bool {
	if strings.HasPrefix(body, "Encountered error") {
		return true
	}
	if strings.HasPrefix(body, "Command exited with code ") {
		rest := strings.TrimPrefix(body, "Command exited with code ")
		end := strings.IndexAny(rest, ".\n\r ")
		if end > 0 {
			rest = rest[:end]
		}
		if code, err := strconv.Atoi(rest); err == nil && code != 0 {
			return true
		}
	}
	return false
}
