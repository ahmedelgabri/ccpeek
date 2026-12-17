package db

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

// computeTimelineMeta classifies a message at ingest time so
// query.Transcript(timeline=true) can skip reading and unmarshaling m.content
// for the vast majority of rows:
//
//   - "-"        : simple entry (no tool_result, no attachments, no multi-part reply)
//   - "r:<id>"   : single tool_result entry referencing call external id <id>
//   - "+"        : must read m.content (multi-part reply, attachments, opencode,
//     pi info/bashExecution, or ambiguous payload)
func computeTimelineMeta(agent canon.AgentSlug, msg canon.Message) string {
	if agent == "opencode" || msg.Role == "bashExecution" || (msg.Kind == canon.KindInfo && agent == "pi") {
		return "+"
	}
	raw := msg.Content
	if len(raw) == 0 {
		return "-"
	}
	// If the payload mentions any attachment block type, fall back to full content.
	if bytes.Contains(raw, []byte(`"document"`)) ||
		bytes.Contains(raw, []byte(`"input_image"`)) ||
		bytes.Contains(raw, []byte(`"input_file"`)) ||
		bytes.Contains(raw, []byte(`"file"`)) {
		return "+"
	}
	// Replies with multiple blocks (text + tool_use/thinking or multiple text blocks)
	// populate Timeline.Parts.
	if msg.Role == canon.RoleAssistant && strings.TrimSpace(msg.Text) != "" {
		if bytes.Contains(raw, []byte(`"tool_use"`)) ||
			bytes.Contains(raw, []byte(`"toolCall"`)) ||
			bytes.Contains(raw, []byte(`"tool"`)) ||
			bytes.Contains(raw, []byte(`"thinking"`)) ||
			bytes.Contains(raw, []byte(`"reasoning"`)) ||
			bytes.Count(raw, []byte(`"type"`)) > 1 {
			return "+"
		}
	}
	hasToolResult := bytes.Contains(raw, []byte(`"tool_result"`))
	hasToolCallID := bytes.Contains(raw, []byte(`"toolCallId"`))
	if !hasToolResult && !hasToolCallID {
		return "-"
	}
	// Extract a single unambiguous tool result id when possible.
	var payload struct {
		ToolCallID string `json:"toolCallId"`
		Content    []struct {
			Type      string `json:"type"`
			ToolUseID string `json:"tool_use_id"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return "+"
	}
	resultID := payload.ToolCallID
	results := 0
	for _, b := range payload.Content {
		if b.Type == "tool_result" {
			results++
			resultID = b.ToolUseID
		}
	}
	if results > 1 {
		resultID = ""
	}
	if resultID == "" {
		return "-"
	}
	return "r:" + resultID
}
