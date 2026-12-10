package antigravity_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/antigravity"
	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/agent/agenttest"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"

	_ "modernc.org/sqlite"
)

func fixtureRoot(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("../../../testdata/agents/antigravity")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDiscoverAndParseFixture(t *testing.T) {
	ctx := context.Background()
	a := antigravity.New()
	root := agent.Root{Agent: antigravity.Slug, Path: fixtureRoot(t), Origin: agent.RootFromConfig}
	refs, err := a.Discover(ctx, root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("Discover returned %d sources, want 2 (transcript + history): %+v", len(refs), refs)
	}

	sink := &agenttest.Sink{}
	for _, src := range refs {
		if err := a.Parse(ctx, src, sink); err != nil {
			t.Fatalf("Parse %s: %v", src.Path, err)
		}
	}
	if len(sink.Sessions) == 0 {
		t.Fatalf("expected session record")
	}
	sess := sink.Sessions[len(sink.Sessions)-1]
	if sess.ExternalID != "agy-conv-0001" {
		t.Errorf("ExternalID = %q, want agy-conv-0001", sess.ExternalID)
	}
	if sess.Title != "Summarize the test suite layout" {
		t.Errorf("Title = %q, want extracted USER_REQUEST", sess.Title)
	}
	if len(sink.Messages) != 3 {
		t.Fatalf("Messages = %d, want 3", len(sink.Messages))
	}
	if sink.Messages[0].Role != canon.RoleUser || sink.Messages[0].Text != "Summarize the test suite layout" {
		t.Errorf("msg[0] = %+v", sink.Messages[0])
	}
	if sink.Messages[1].Thinking != "I will inspect the repo files first." {
		t.Errorf("msg[1].Thinking = %q", sink.Messages[1].Thinking)
	}
	if sink.Messages[1].Model != "gemini-2.5-pro" || sink.Messages[1].Effort != "high" || sink.Messages[1].Provider != "google" {
		t.Errorf("msg[1] model=%q effort=%q provider=%q, want gemini-2.5-pro/high/google", sink.Messages[1].Model, sink.Messages[1].Effort, sink.Messages[1].Provider)
	}
	table, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	rate, ok := table.Lookup(sink.Messages[1].Model)
	if !ok || rate.Cost(*sink.Messages[1].Usage) <= 0 {
		t.Errorf("expected priced rate for %q, ok=%v", sink.Messages[1].Model, ok)
	}
	if sink.Messages[1].Usage == nil || sink.Messages[1].Usage.InputTokens != 1200 || sink.Messages[1].Usage.CacheReadTokens != 400 || sink.Messages[1].Usage.OutputTokens != 85 {
		t.Errorf("msg[1].Usage = %+v", sink.Messages[1].Usage)
	}
	if len(sink.ToolCalls) != 2 {
		t.Fatalf("ToolCalls = %d, want 2", len(sink.ToolCalls))
	}
	if sink.ToolCalls[0].Kind != canon.ToolShell || sink.ToolCalls[0].Command != "ls -la" {
		t.Errorf("tool[0] = %+v", sink.ToolCalls[0])
	}
	if sink.ToolCalls[1].Kind != canon.ToolFileRead || sink.ToolCalls[1].FilePath != "/tmp/demo/README.md" {
		t.Errorf("tool[1] = %+v", sink.ToolCalls[1])
	}
	if len(sink.ToolResults) != 2 {
		t.Fatalf("ToolResults = %d, want 2", len(sink.ToolResults))
	}
	if sink.ToolResults[0].Status != "ok" || !strings.Contains(sink.ToolResults[0].Content, "README.md") {
		t.Errorf("result[0] = %+v", sink.ToolResults[0])
	}
	if len(sink.HistoryItems) != 1 || sink.HistoryItems[0].SessionExternalID != "agy-conv-0001" {
		t.Errorf("History = %+v", sink.HistoryItems)
	}
}

func seedSummariesDB(t *testing.T, dbPath string) {
	t.Helper()
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = conn.Exec(`
		CREATE TABLE conversation_summaries (
			conversation_id TEXT PRIMARY KEY,
			title TEXT NOT NULL DEFAULT '',
			workspace_uris TEXT NOT NULL DEFAULT '[]',
			parent_conversation_id TEXT NOT NULL DEFAULT '',
			agent_name TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO conversation_summaries VALUES
			('parent-1', 'Parent Task', '["file:///tmp/my%20repo"]', '', ''),
			('child-1', 'Subagent Research', '["file:///tmp/my%20repo"]', 'parent-1', 'Codebase Researcher');
	`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestSummariesMetadataSubagentsArtifactsAndEvents(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	seedSummariesDB(t, filepath.Join(rootDir, "conversation_summaries.db"))

	write := func(rel, body string) string {
		p := filepath.Join(rootDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	write("brain/parent-1/.system_generated/logs/transcript_full.jsonl", strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-07-02T10:00:00Z","content":"<USER_REQUEST>\nRefactor parser\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-07-02T10:00:01Z","model":"gemini-4-neon-high","input_tokens":500,"output_tokens":50,"tool_calls":[{"name":"edit_file","args":{"Path":"/tmp/my repo/main.go","Target":"old\nline","Replacement":"new\nline\nextra"}},{"name":"run_command","args":{"CommandLine":"go test ./..."}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-07-02T10:00:02Z","content":"Created At: 2026-07-02T10:00:02Z\nCompleted At: 2026-07-02T10:00:02Z\nMade 1 replacement"}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-07-02T10:00:03Z","content":"Created At: 2026-07-02T10:00:03Z\nCompleted At: 2026-07-02T10:00:05Z\nCommand exited with code 1.\nFAIL"}`,
		`{"step_index":4,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-07-02T10:00:06Z","input_tokens":100,"cache_read_tokens":9000,"output_tokens":300,"content":"Compacted summary"}`,
		`{"step_index":5,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"DONE","created_at":"2026-07-02T10:00:07Z","error":"API error: HTTP 503"}`,
	}, "\n")+"\n")
	write("brain/parent-1/implementation_plan.md", "# Plan\nRefactor everything.\n")
	write("brain/child-1/.system_generated/logs/transcript.jsonl", `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-07-02T10:01:00Z","content":"Inspect files"}`+"\n")

	a := antigravity.New()
	root := agent.Root{Agent: antigravity.Slug, Path: rootDir, Origin: agent.RootFromConfig}
	refs, err := a.Discover(ctx, root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(refs) != 3 {
		t.Fatalf("Discover = %d sources, want 3 (2 transcripts + 1 artifact)", len(refs))
	}

	sink := &agenttest.Sink{}
	for _, src := range refs {
		if err := a.Parse(ctx, src, sink); err != nil {
			t.Fatalf("Parse %s: %v", src.Path, err)
		}
	}

	// Verify summary title + URL-decoded CWD + subagent relation.
	var parentSess *canon.Session
	for i := range sink.Sessions {
		if sink.Sessions[i].ExternalID == "parent-1" {
			s := sink.Sessions[i]
			parentSess = &s
		}
	}
	if parentSess == nil || parentSess.Title != "Parent Task" || parentSess.CWD != "/tmp/my repo" {
		t.Fatalf("parent session = %+v", parentSess)
	}
	if len(sink.Relations) != 1 || sink.Relations[0].FromExternalID != "child-1" || sink.Relations[0].ToExternalID != "parent-1" || sink.Relations[0].Kind != canon.RelSubagentOf {
		t.Fatalf("relations = %+v", sink.Relations)
	}

	// Verify edit_file diff counts + non-zero exit code mapped to error.
	if len(sink.ToolCalls) != 2 {
		t.Fatalf("ToolCalls = %d, want 2", len(sink.ToolCalls))
	}
	if sink.ToolCalls[0].Kind != canon.ToolFileEdit || sink.ToolCalls[0].Lines == nil || sink.ToolCalls[0].Lines.Added != 3 || sink.ToolCalls[0].Lines.Removed != 2 {
		t.Errorf("edit tool = %+v lines=%+v", sink.ToolCalls[0], sink.ToolCalls[0].Lines)
	}
	if len(sink.ToolResults) != 2 || sink.ToolResults[1].Status != "error" {
		t.Errorf("tool results = %+v", sink.ToolResults)
	}

	// Verify compaction + API error events + linked artifact.
	if len(sink.Events) != 2 || sink.Events[0].Kind != canon.EventCompaction || sink.Events[1].Kind != canon.EventAPIError {
		t.Errorf("events = %+v", sink.Events)
	}
	if len(sink.Artifacts) != 1 || sink.Artifacts[0].Kind != canon.ArtifactPlan {
		t.Errorf("artifacts = %+v", sink.Artifacts)
	}
	if len(sink.ArtifactLinks) != 1 || sink.ArtifactLinks[0].SessionExternalID != "parent-1" {
		t.Errorf("artifact links = %+v", sink.ArtifactLinks)
	}
}

func TestTailIngestIncrementalAppend(t *testing.T) {
	ctx := context.Background()
	rootDir := t.TempDir()
	logPath := filepath.Join(rootDir, "brain", "tail-1", ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	initial := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-07-02T10:00:00Z","content":"<USER_REQUEST>\nFirst turn\n</USER_REQUEST>"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-07-02T10:00:01Z","model":"gemini-2.5-pro","content":"First reply","input_tokens":100,"output_tokens":20}` + "\n"
	if err := os.WriteFile(logPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	table, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	runner := ingest.New(store, table, antigravity.New())
	opts := ingest.Options{
		ConfigRoots: map[canon.AgentSlug][]string{antigravity.Slug: {rootDir}},
		Getenv:      func(string) string { return "" },
		Home:        "/nonexistent",
	}

	rep1, err := runner.Run(ctx, opts)
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if rep1.Sessions != 1 || rep1.Messages != 2 {
		t.Fatalf("first Run = %+v", rep1)
	}

	// Append a second turn and verify incremental tail ingestion appends without duplicating.
	appended := `{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-07-02T10:01:00Z","content":"<USER_REQUEST>\nSecond turn\n</USER_REQUEST>"}` + "\n" +
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-07-02T10:01:01Z","model":"gemini-2.5-pro","content":"Second reply","input_tokens":150,"output_tokens":30}` + "\n"
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(appended); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	rep2, err := runner.Run(ctx, opts)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if rep2.FilesChanged != 1 || rep2.Messages != 2 {
		t.Fatalf("second Run = %+v, want 1 changed file and 2 newly appended messages", rep2)
	}

	var totalMsgs int
	if err := store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&totalMsgs); err != nil {
		t.Fatal(err)
	}
	if totalMsgs != 4 {
		t.Fatalf("total messages in DB = %d, want 4", totalMsgs)
	}
}
