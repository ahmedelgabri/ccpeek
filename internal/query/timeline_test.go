package query

import (
	"context"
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
