package query

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// TimelineEntry is an opt-in reading projection. Keep raw records and event
// payloads out of transcript windows, particularly base64 image data.
type TimelineEntry struct {
	// Summary describes non-tool activity on the group's first entry.
	Summary string `json:"summary,omitempty"`
	// Group is a page-local disclosure anchor, never a parent or a call ID.
	Group    int             `json:"group"`
	Alert    string          `json:"alert,omitempty"`
	Type     string          `json:"type"`
	Label    string          `json:"label,omitempty"`
	Context  string          `json:"context,omitempty"`
	Effort   string          `json:"effort,omitempty"`
	Events   []TimelineEvent `json:"events,omitempty"`
	Parts    []TimelinePart  `json:"parts,omitempty"`
	ResultOf *int            `json:"resultOf,omitempty"`
	resultID string
}

type TimelineEvent struct {
	Kind       string `json:"kind"`
	Label      string `json:"label,omitempty"`
	Status     string `json:"status,omitempty"`
	Detail     string `json:"detail,omitempty"`
	At         string `json:"at,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

type TimelinePart struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	HTML string `json:"html,omitempty"`
}

func previewText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// A page can begin inside a turn. Keep a bounded disclosure for standalone
// activity there, and start a fresh group on each speaker or branch change.
func groupTimeline(msgs []TranscriptMessage) {
	start := 0
	for i, m := range msgs {
		t := m.Timeline
		for _, e := range t.Events {
			switch e.Kind {
			case "aborted":
				t.Alert = "Interrupted"
			case "tool_denied":
				t.Alert = "Tool denied"
			case "api_error":
				t.Alert = "Request error"
			}
		}
		if i == 0 || i-start >= 24 || t.Type == "prompt" || t.Type == "reply" || t.Type == "branch_point" || t.Alert != "" || m.IsSidechain != msgs[i-1].IsSidechain {
			start = i
		}
		t.Group = msgs[start].Seq
	}
	for len(msgs) > 0 {
		n := 1
		for n < len(msgs) && msgs[n].Timeline.Group == msgs[0].Seq {
			n++
		}
		msgs[0].Timeline.Summary = activitySummary(msgs[:n])
		msgs = msgs[n:]
	}
}

func activitySummary(group []TranscriptMessage) string {
	var hooks, images, commands int
	var thinking, compact bool
	var label string
	for _, m := range group {
		t := m.Timeline
		thinking = thinking || strings.TrimSpace(m.Thinking) != ""
		compact = compact || t.Type == "compaction"
		if t.Type == "command" {
			commands++
		}
		for _, image := range m.Images {
			if t.Type != "prompt" || image.Result {
				images++
			}
		}
		if label == "" && t.Type != "result" {
			label = t.Label
		}
		if label == "" && t.Context != "" {
			label = "Context"
		}
		for _, e := range t.Events {
			if e.Kind == "hook" {
				hooks++
			} else if label == "" {
				label = strings.ReplaceAll(e.Kind, "_", " ")
			}
		}
	}
	var parts []string
	if compact {
		parts = append(parts, "Context compacted")
	}
	for _, item := range []struct {
		n    int
		name string
	}{{commands, "command"}, {images, "image"}, {hooks, "hook"}} {
		if item.n > 0 {
			name := item.name
			if item.n != 1 {
				name += "s"
			}
			parts = append(parts, fmt.Sprintf("%d %s", item.n, name))
		}
	}
	if thinking {
		parts = append(parts, "Thinking")
	}
	if len(parts) == 0 {
		return label
	}
	return strings.Join(parts, " · ")
}

var wrapper = regexp.MustCompile(`^<([a-z_-]+)(?: [^>]*)?>`)

func resultImage(agent, pointer string) bool {
	return agent == "claude-code" && strings.Count(pointer, "/content/") >= 2
}

// Only consume complete, known envelopes. A pasted tag, a path beginning
// with "/" or an unfamiliar extension must not swallow a user's request.
func userEntry(agent, text, images string) (kind, label, body, note string) {
	s := strings.TrimSpace(text)
	if s == "" {
		for _, ref := range imageRefs(images) {
			if !resultImage(agent, ref.Pointer) {
				return "prompt", "", "", ""
			}
		}
		return "result", "Tool result", text, ""
	}
	if agent != "claude-code" && agent != "codex" && agent != "pi" {
		return "prompt", "", text, ""
	}
	var name, args string
	var streams []string
	for strings.HasPrefix(s, "<") {
		match := wrapper.FindStringSubmatch(s)
		if match == nil {
			break
		}
		tag := match[1]
		value, rest, found := strings.Cut(s[len(match[0]):], "</"+tag+">")
		if !found {
			break
		}
		value, rest = strings.TrimSpace(value), strings.TrimSpace(rest)
		if (agent == "pi") != (tag == "skill") {
			break
		}

		switch tag {
		case "command-name", "command-args", "command-message":
			if len(streams) > 0 {
				return "prompt", "", text, ""
			}
			if tag == "command-name" {
				name = value
			}
			if tag == "command-args" {
				args = value
			}
		case "bash-stdout", "bash-stderr":
			if name != "" {
				return "prompt", "", text, ""
			}
			streams = append(streams, strings.TrimPrefix(tag, "bash-")+": "+value)
		default:
			if s != strings.TrimSpace(text) {
				return "prompt", "", text, ""
			}
			switch tag {
			case "skill", "system-reminder":
				title := "System reminder"
				if tag == "skill" {
					title = "Skill"
				}
				if rest != "" {
					return "prompt", "", rest, title + ": " + value
				}
				return "context", title, value, ""
			case "bash-input":
				if rest == "" {
					return "command", "User shell", value, ""
				}
			case "local-command-stdout", "local-command-stderr":
				if rest == "" {
					return "output", strings.TrimPrefix(tag, "local-command-"), value, ""
				}
			case "local-command-caveat", "environment_context", "recommended_plugins", "task-notification":
				if rest == "" {
					return "context", strings.NewReplacer("-", " ", "_", " ").Replace(tag), value, ""
				}
			}
			return "prompt", "", text, ""
		}
		s = rest
	}
	if s == "" && name != "" {
		return "command", "Slash command", strings.TrimSpace(name + " " + args), text
	}
	if s == "" && len(streams) > 0 {
		return "output", "Local output", strings.Join(streams, "\n"), ""
	}
	if agent == "claude-code" && s == strings.TrimSpace(text) && (s == "[Request interrupted by user]" || s == "[Request interrupted by user for tool use]") {
		return "interrupted", "Interrupted", text, ""
	}
	return "prompt", "", text, ""
}

func (m *TranscriptMessage) projectTimeline(agent, raw, images string) {
	m.projectTimelineWithMeta(agent, raw, images, "")
}

func (m *TranscriptMessage) projectTimelineWithMeta(agent, raw, images, timelineMeta string) {
	t := &TimelineEntry{Type: m.Kind}
	m.Timeline = t
	for i, ref := range imageRefs(images) {
		if i < len(m.Images) {
			m.Images[i].Result = m.Role == "tool" || (agent == "opencode" && m.Role == "assistant") || resultImage(agent, ref.Pointer)
		}
	}
	switch {
	case m.Kind == "compaction":
		t.Label = "Context compacted"
	case m.Kind == "branch_point":
		t.Label = "Branch summary"
	case m.Kind == "model_change":
		t.Label = "Model changed"
		if m.Seq == 0 {
			t.Label = "Initial model"
		}
	case m.Kind == "info" && m.Role == "assistant":
		t.Label = "Usage"
	case m.Kind == "info" && agent == "pi":
		t.Label = "Session note"
		var note string
		if json.Unmarshal([]byte(raw), &note) == nil && note != "" {
			t.Label = m.Text
			m.Text = previewText(note, 4096)
		} else if strings.HasPrefix(m.Text, "label ") {
			t.Label = "Label"
		}
	case m.Kind != "message":
		t.Label = m.Kind
	case m.Role == "user":
		t.Type, t.Label, m.Text, t.Context = userEntry(agent, m.Text, images)
	case m.Role == "assistant":
		t.Type = "activity"
		if strings.TrimSpace(m.Text) != "" {
			t.Type = "reply"
		}
	case m.Role == "tool":
		t.Type, t.Label = "result", "Tool result"
	case agent == "opencode" && m.Role == "bashExecution":
		t.Type, t.Label = "command", "User shell"
		var shell struct {
			Exit   *int
			Status string
			Output struct {
				Output    string
				Truncated bool
			}
		}
		if json.Unmarshal([]byte(raw), &shell) == nil {
			status := shell.Status
			if shell.Exit != nil {
				status = fmt.Sprintf("Exit %d", *shell.Exit)
			}
			if shell.Output.Truncated {
				status += " · truncated"
			}
			t.Context = strings.TrimSpace(status + "\n" + previewText(shell.Output.Output, 4096))
		}
	case agent == "pi" && m.Role == "bashExecution":
		t.Type, t.Label = "command", "User shell"
		var run struct {
			Command, Output                          string
			ExitCode                                 *int
			Cancelled, Truncated, ExcludeFromContext bool
		}
		if json.Unmarshal([]byte(raw), &run) == nil {
			m.Text = previewText(run.Command, 4096)
			var status []string
			if run.ExitCode != nil {
				status = append(status, fmt.Sprintf("Exit %d", *run.ExitCode))
			}
			if run.Cancelled {
				status = append(status, "cancelled")
			}
			if run.Truncated {
				status = append(status, "truncated")
			}
			if run.ExcludeFromContext {
				status = append(status, "excluded from context")
			}
			t.Context = strings.TrimSpace(strings.Join(status, " · ") + "\n" + previewText(run.Output, 4096))
		}
	default:
		t.Type, t.Label = "context", m.Role
	}
	if timelineMeta == "-" {
		return
	}
	if strings.HasPrefix(timelineMeta, "r:") {
		t.resultID = timelineMeta[2:]
		return
	}
	if raw == "" {
		return
	}
	type block struct {
		Type, Text, Thinking string
		ToolUseID            string `json:"tool_use_id"`
	}
	var payload struct {
		ToolCallID     string
		Content, Parts []block
		Files          []json.RawMessage
	}
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return
	}
	t.resultID = payload.ToolCallID
	var parts []TimelinePart
	results := 0
	available := 0
	if agent == "opencode" {
		payload.Content = payload.Parts
		// User files live in files (v2) or parts (legacy). Each archived
		// image already has a gallery entry, so only note the missing ones.
		for range payload.Files {
			payload.Content = append(payload.Content, block{Type: "file"})
		}
		available = len(m.Images)
	}
	for _, b := range payload.Content {
		switch b.Type {
		case "tool_result":
			results++
			t.resultID = b.ToolUseID
		case "document", "input_image", "input_file", "file":
			if b.Type == "file" && available > 0 {
				available--
				continue
			}
			t.Context = strings.TrimSpace(t.Context + "\n" + b.Type + " · preview unavailable")
			if m.Text == "" && len(m.Images) == 0 {
				t.Type, t.Label = "context", "Attachment"
			}
		case "text":
			if b.Text != "" {
				parts = append(parts, TimelinePart{Type: "text", Text: b.Text})
			}
		case "thinking", "reasoning":
			if b.Type == "reasoning" {
				b.Thinking = b.Text
			}
			if m.Thinking != "" && strings.TrimSpace(b.Thinking) != "" {
				parts = append(parts, TimelinePart{Type: "thinking", Text: b.Thinking})
			}
		case "tool_use", "toolCall", "tool":
			parts = append(parts, TimelinePart{Type: "call"})
		}
	}
	if results > 1 {
		t.resultID = ""
	}
	if t.Type == "reply" && len(parts) > 1 && len(parts) <= 64 {
		t.Parts = parts
	}
}

// compactTimelineRaw extracts only the small metadata fields projectTimeline
// needs from a message whose raw content exceeds 512 KiB (such as a base64
// screenshot or large shell output), keeping multi-megabyte blobs inside SQLite.
func (s *Service) compactTimelineRaw(ctx context.Context, sessionID int64, seq int, agent, role, kind string) (string, error) {
	rdb := s.store.ReadDB()
	var out string
	var err error
	switch {
	case kind == "info" && agent == "pi":
		err = rdb.QueryRowContext(ctx, `
			SELECT CASE WHEN json_valid(content) AND json_type(content) = 'text'
			            THEN json_quote(substr(json_extract(content, '$'), 1, 4097))
			            ELSE '' END
			FROM messages WHERE session_id = ? AND seq = ?`, sessionID, seq).Scan(&out)
	case agent == "opencode" && role == "bashExecution":
		err = rdb.QueryRowContext(ctx, `
			SELECT CASE WHEN json_valid(content) THEN json_object(
				'exit', json_extract(content, '$.exit'),
				'status', json_extract(content, '$.status'),
				'output', json_object(
					'output', substr(COALESCE(json_extract(content, '$.output.output'), ''), 1, 4097),
					'truncated', json_extract(content, '$.output.truncated')
				)
			) ELSE '' END
			FROM messages WHERE session_id = ? AND seq = ?`, sessionID, seq).Scan(&out)
	case agent == "pi" && role == "bashExecution":
		err = rdb.QueryRowContext(ctx, `
			SELECT CASE WHEN json_valid(content) THEN json_object(
				'command', substr(COALESCE(json_extract(content, '$.command'), ''), 1, 4097),
				'output', substr(COALESCE(json_extract(content, '$.output'), ''), 1, 4097),
				'exitCode', json_extract(content, '$.exitCode'),
				'cancelled', json_extract(content, '$.cancelled'),
				'truncated', json_extract(content, '$.truncated'),
				'excludeFromContext', json_extract(content, '$.excludeFromContext')
			) ELSE '' END
			FROM messages WHERE session_id = ? AND seq = ?`, sessionID, seq).Scan(&out)
	default:
		key, path := "content", "$.content"
		if agent == "opencode" {
			key, path = "parts", "$.parts"
		}
		err = rdb.QueryRowContext(ctx, `
			SELECT CASE WHEN json_valid(m.content) THEN json_object(
				'toolCallId', COALESCE(json_extract(m.content, '$.toolCallId'), ''),
				'files', CASE WHEN json_type(m.content, '$.files') = 'array' THEN json(COALESCE((
					SELECT json_group_array(json('{}')) FROM json_each(m.content, '$.files')
				), '[]')) ELSE json('[]') END,
				?, CASE WHEN json_type(m.content, ?) = 'array' THEN json(COALESCE((
					SELECT json_group_array(json_object(
						'type', COALESCE(json_extract(e.value, '$.type'), ''),
						'text', CASE WHEN json_extract(e.value, '$.type') IN ('text', 'reasoning') THEN COALESCE(json_extract(e.value, '$.text'), '') ELSE '' END,
						'thinking', CASE WHEN json_extract(e.value, '$.type') = 'thinking' THEN COALESCE(json_extract(e.value, '$.thinking'), '') ELSE '' END,
						'tool_use_id', COALESCE(json_extract(e.value, '$.tool_use_id'), '')
					)) FROM json_each(m.content, ?) e
				), '[]')) ELSE json('[]') END
			) ELSE '' END
			FROM messages m WHERE m.session_id = ? AND m.seq = ?`, key, path, path, sessionID, seq).Scan(&out)
	}
	return out, err
}

// Join only the requested sequence window. A hook can be anchored to a
// textless entry and multiple events can share the same sequence.
func (s *Service) timelineDetails(ctx context.Context, id int64, msgs []TranscriptMessage) error {
	if len(msgs) == 0 {
		return nil
	}
	bySeq := make(map[int]*TimelineEntry, len(msgs))
	links := map[string][]*TimelineEntry{}
	for _, m := range msgs {
		t := m.Timeline
		bySeq[m.Seq] = t
		if t.resultID != "" {
			links[t.resultID] = append(links[t.resultID], t)
		}
	}
	rows, err := s.store.ReadDB().QueryContext(ctx, `SELECT message_seq,kind,label,status,substr(detail,1,512),coalesce(at,''),duration_ms
 FROM session_events WHERE session_id=? AND message_seq BETWEEN ? AND ? ORDER BY id`, id, msgs[0].Seq, msgs[len(msgs)-1].Seq)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var e TimelineEvent
		if err := rows.Scan(&seq, &e.Kind, &e.Label, &e.Status, &e.Detail, &e.At, &e.DurationMs); err != nil {
			return err
		}
		if t := bySeq[seq]; t != nil {
			t.Events = append(t.Events, e)
		}
	}
	if err := rows.Err(); err != nil || len(links) == 0 {
		return err
	}
	args := []any{id}
	for key := range links {
		args = append(args, key)
	}
	calls, err := s.store.ReadDB().QueryContext(ctx, `SELECT external_id,min(seq) FROM tool_calls
 WHERE session_id=? AND external_id<>'' AND external_id IN (`+placeholders(len(links))+`) GROUP BY external_id HAVING count(*)=1`, args...)
	if err != nil {
		return err
	}
	defer calls.Close()
	for calls.Next() {
		var key string
		var seq int
		if err := calls.Scan(&key, &seq); err != nil {
			return err
		}
		for _, t := range links[key] {
			t.ResultOf = &seq
		}
	}
	return calls.Err()
}
