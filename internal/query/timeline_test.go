package query

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestTimelineAuthorship(t *testing.T) {
	for _, tc := range []struct{ agent, text, kind, body string }{
		{"claude-code", "<command-message>review</command-message>\n<command-name>/review</command-name><command-args>map</command-args>", "command", "/review map"},
		{"claude-code", "<bash-stdout>ok</bash-stdout>\n<bash-stderr>warning</bash-stderr>", "output", "stdout: ok\nstderr: warning"},
		{"claude-code", "<task-notification><status>done</status></task-notification>", "context", "<status>done</status>"},
		{"codex", "<task-notification>finished</task-notification>", "context", "finished"},
		{"pi", "<skill name=\"review\">Keep labels</skill>\nReview the map", "prompt", "Review the map"},
		{"claude-code", "<system-reminder>Note</system-reminder>\nContinue", "prompt", "Continue"},
		{"claude-code", "<bash-input>ls</bash-input> and more", "prompt", "<bash-input>ls</bash-input> and more"},
		{"pi", "/not-a-command", "prompt", "/not-a-command"},
		{"pi", "<bash-input>ls</bash-input>", "prompt", "<bash-input>ls</bash-input>"},
	} {
		m := TranscriptMessage{Role: "user", Kind: "message", Text: tc.text}
		m.projectTimeline(tc.agent, "", "")
		if m.Timeline.Type != tc.kind || m.Text != tc.body {
			t.Errorf("%q => %+v %q", tc.text, m.Timeline, m.Text)
		}
	}
}

func TestTimelineMixedImages(t *testing.T) {
	m := TranscriptMessage{Kind: "message", Role: "user", Text: "Another view", Images: []TranscriptImage{{Index: 0}, {Index: 1}}}
	m.projectTimeline("claude-code", "", `[{"pointer":"/content/0/content/0/source/data","mediaType":"image/png"},{"pointer":"/content/1/source/data","mediaType":"image/png"}]`)
	if m.Timeline.Type != "prompt" || activitySummary([]TranscriptMessage{m}) != "1 image" {
		t.Fatalf("tool image leaked into conversation: %+v", m)
	}
}

func TestTimelineNativeParts(t *testing.T) {
	m := TranscriptMessage{Kind: "message", Role: "assistant", Text: "Finished", Thinking: "Look"}
	m.projectTimeline("opencode", `{"parts":[{"type":"reasoning","text":"Look"},{"type":"tool"},{"type":"text","text":"Finished"}]}`, "")
	if len(m.Timeline.Parts) != 3 || m.Timeline.Parts[0].Type != "thinking" {
		t.Fatalf("missing OpenCode parts: %+v", m.Timeline)
	}
}

func TestTimelinePartsAndBoundaries(t *testing.T) {
	msgs := []TranscriptMessage{
		{Seq: 999, Kind: "message", Role: "tool"},
		{Seq: 1000, Kind: "message", Role: "assistant", Thinking: "Plan", Text: "Done"},
		{Seq: 1001, Kind: "compaction", Role: "system"},
		{Seq: 1002, Kind: "message", Role: "bashExecution"},
	}
	for i := range msgs {
		msgs[i].projectTimeline("pi", `{"content":[{"type":"thinking","thinking":"Plan"},{"type":"toolCall"},{"type":"text","text":"Done"}],"command":"pwd","output":"demo","exitCode":0}`, "")
	}
	msgs[3].Timeline.Events = []TimelineEvent{{Kind: "hook"}, {Kind: "api_error"}}
	groupTimeline(msgs)
	if parts := msgs[1].Timeline.Parts; len(parts) != 3 || parts[1].Type != "call" || parts[2].Text != "Done" {
		t.Fatalf("lost mixed content: %+v", parts)
	}
	if msgs[0].Timeline.Group != 999 || msgs[2].Timeline.Group != 1000 || msgs[2].Timeline.Type != "compaction" || msgs[3].Timeline.Group != 1002 || msgs[3].Timeline.Alert != "Request error" || msgs[3].Timeline.Context != "Exit 0\ndemo" {
		t.Fatalf("bad timeline grouping: %+v", msgs)
	}
}

func TestTimelineResultAndImageStops(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	id, err := s.sessionRowID(ctx, "claude-code", claudeSession1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.store.DB().ExecContext(ctx, `UPDATE messages SET role='user',kind='message',text_content='',images_json=CASE seq WHEN 0 THEN '[{"pointer":"/content/0/content/0/source/data","mediaType":"image/png"}]' ELSE '[{"pointer":"/content/0/source/data","mediaType":"image/png"}]' END WHERE session_id=? AND seq IN (0,1)`, id)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Transcript(ctx, "claude-code", claudeSession1, TranscriptOptions{Timeline: true, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if msgs[0].Timeline.Type != "result" || msgs[1].Timeline.Type != "prompt" || msgs[0].Content != "" {
		t.Fatalf("image origins: %+v %+v", msgs[0].Timeline, msgs[1].Timeline)
	}
	rows, err := s.Replay(ctx, "claude-code", claudeSession1)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.Kind == "prompt" {
			if r.Seq == 0 {
				t.Fatal("screenshot is not a prompt")
			}
			found = found || r.Seq == 1
		}
	}
	if !found {
		t.Fatal("missing image-only prompt")
	}
}

func TestTimelineOversizedMessagePreservesMetadata(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	id, err := s.sessionRowID(ctx, "claude-code", claudeSession1)
	if err != nil {
		t.Fatal(err)
	}
	var callExtID string
	var callSeq int
	if err := s.store.ReadDB().QueryRowContext(ctx,
		`SELECT seq, external_id FROM tool_calls WHERE session_id = ? AND external_id <> '' ORDER BY seq LIMIT 1`, id).
		Scan(&callSeq, &callExtID); err != nil {
		t.Fatal(err)
	}
	bigBlob := strings.Repeat("A", 600*1024)

	// 1. Oversized tool_result with embedded screenshot must still link ResultOf.
	toolResultPayload, _ := json.Marshal(map[string]any{
		"role": "user",
		"content": []any{
			map[string]any{
				"type":        "tool_result",
				"tool_use_id": callExtID,
				"content": []any{
					map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": bigBlob}},
				},
			},
		},
	})
	// 2. Oversized mixed assistant reply must still keep ordered Parts.
	replyPayload, _ := json.Marshal(map[string]any{
		"role": "assistant",
		"content": []any{
			map[string]any{"type": "text", "text": "Look at **this**"},
			map[string]any{"type": "tool_use", "id": "tu-big", "name": "Bash", "input": map[string]any{"data": bigBlob}},
			map[string]any{"type": "text", "text": "All done."},
		},
	})
	if _, err := s.store.DB().ExecContext(ctx,
		`UPDATE messages SET role='user', kind='message', text_content='', content=? WHERE session_id=? AND seq=0`,
		string(toolResultPayload), id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.DB().ExecContext(ctx,
		`UPDATE messages SET role='assistant', kind='message', text_content='Look at **this** All done.', content=? WHERE session_id=? AND seq=1`,
		string(replyPayload), id); err != nil {
		t.Fatal(err)
	}

	msgs, err := s.Transcript(ctx, "claude-code", claudeSession1, TranscriptOptions{Timeline: true, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if msgs[0].Content != "" || msgs[1].Content != "" {
		t.Fatalf("oversized raw content should not leak into non-full transcript")
	}
	if msgs[0].Timeline.ResultOf == nil || *msgs[0].Timeline.ResultOf != callSeq {
		t.Fatalf("oversized tool_result lost ResultOf: got %v, want %d", msgs[0].Timeline.ResultOf, callSeq)
	}
	if len(msgs[1].Timeline.Parts) != 3 || msgs[1].Timeline.Parts[0].Type != "text" || msgs[1].Timeline.Parts[1].Type != "call" || msgs[1].Timeline.Parts[2].Text != "All done." {
		t.Fatalf("oversized reply lost ordered Parts: %+v", msgs[1].Timeline.Parts)
	}
}
