package claude

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

func workflowFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/workflows/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWorkflowSnapshotFixture(t *testing.T) {
	raw := workflowFixture(t, "run-completed.json")
	snapshot, err := parseWorkflowSnapshot(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.RunID != "wf_synthetic-001" || snapshot.Status != "completed" || snapshot.WorkflowName != "synthetic-workflow" {
		t.Fatalf("unexpected snapshot identity: %+v", snapshot)
	}
	if len(snapshot.Phases) != 4 || snapshot.Phases[2].Title != "Review" || len(snapshot.Progress) != 11 || len(snapshot.Diagnostics) != 0 {
		t.Fatalf("unexpected phases/progress: %d/%d diagnostics=%v", len(snapshot.Phases), len(snapshot.Progress), snapshot.Diagnostics)
	}
	cached, attempted := 0, 0
	for _, progress := range snapshot.Progress {
		if progress.Type != "workflow_agent" {
			continue
		}
		if progress.Cached != nil {
			cached++
			if !*progress.Cached || progress.Attempt != nil || progress.Tokens != nil {
				t.Errorf("cached field presence lost: %+v", progress)
			}
		} else {
			attempted++
			if progress.Attempt == nil || *progress.Attempt != 1 || progress.Tokens == nil || *progress.Tokens != 100 {
				t.Errorf("attempt field presence lost: %+v", progress)
			}
		}
	}
	if cached != 4 || attempted != 3 {
		t.Errorf("cached=%d attempted=%d", cached, attempted)
	}
	if !bytes.Equal(snapshot.Raw, raw) || !strings.Contains(string(snapshot.Result), "Synthetic example") {
		t.Error("raw evidence not retained")
	}
}

func TestWorkflowSnapshotVariants(t *testing.T) {
	snapshot, err := parseWorkflowSnapshot(strings.NewReader(`{"runId":"run","status":"future-state","result":null,"workflowProgress":[{"type":"workflow_agent","index":0,"phaseIndex":0,"cached":false,"attempt":0,"tokens":0},{"type":"future","tokens":"new-shape"},{"type":"workflow_agent","tokens":"invalid"},null]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := snapshot.Progress[0]
	if p.Index == nil || *p.Index != 0 || p.PhaseIndex == nil || *p.PhaseIndex != 0 || p.Cached == nil || *p.Cached || p.Attempt == nil || *p.Attempt != 0 || p.Tokens == nil || *p.Tokens != 0 {
		t.Fatalf("explicit zero lost: %+v", p)
	}
	if snapshot.Status != "future-state" || string(snapshot.Result) != "null" {
		t.Error("native status/result altered")
	}
	if len(snapshot.Diagnostics) != 3 || snapshot.Diagnostics[0].Code != "unsupported_progress" || snapshot.Diagnostics[0].Index != 1 || snapshot.Diagnostics[1].Code != "malformed_progress" {
		t.Fatalf("diagnostics=%+v", snapshot.Diagnostics)
	}
	if !strings.Contains(string(snapshot.Progress[1].Raw), "new-shape") || string(snapshot.Progress[3].Raw) != "null" {
		t.Error("unsupported evidence lost")
	}
}

func TestWorkflowSnapshotRejectsInvalid(t *testing.T) {
	for _, input := range []string{"", "null", "[]", "{}", `{"runId":"r"`, `{"runId":1}`, `{"runId":"r"} {}`, `{"runId":"r","phases":"bad"}`} {
		t.Run(input, func(t *testing.T) {
			got, err := parseWorkflowSnapshot(strings.NewReader(input))
			if err == nil || got.RunID != "" || got.Raw != nil {
				t.Fatalf("got %+v, err %v", got, err)
			}
		})
	}
}

func TestWorkflowMetadata(t *testing.T) {
	raw := workflowFixture(t, "agent-a0000000000000008.meta.json")
	meta, err := parseWorkflowMetadata(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if meta.WorkflowPhase != "Review" || meta.Model != "synthetic-model" || meta.InWorkflowRun == nil || !*meta.InWorkflowRun || !bytes.Equal(meta.Raw, raw) {
		t.Fatalf("metadata=%+v", meta)
	}
	for _, input := range []string{`{}`, `{"inWorkflowRun":false,"spawnDepth":0,"future":"retained"}`} {
		meta, err := parseWorkflowMetadata(strings.NewReader(input))
		if err != nil || string(meta.Raw) != input {
			t.Fatalf("metadata(%s)=%+v, %v", input, meta, err)
		}
	}
	for _, input := range []string{"null", "[]", "", `{"model":`, `{"inWorkflowRun":"yes"}`} {
		if _, err := parseWorkflowMetadata(strings.NewReader(input)); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestWorkflowJournalFixture(t *testing.T) {
	raw := workflowFixture(t, "journal-replacement.jsonl")
	journal, err := parseWorkflowJournal(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(journal.Events) != 17 || len(journal.Diagnostics) != 0 || journal.Consumed != int64(len(raw)) || journal.PendingTail {
		t.Fatalf("unexpected journal: %+v", journal)
	}
	counts := map[string]int{}
	starts := map[string][]string{}
	for i, event := range journal.Events {
		counts[event.Type]++
		if event.Line != i+1 || !bytes.HasPrefix(raw[event.Offset:], event.Raw) {
			t.Errorf("bad location: %+v", event)
		}
		if event.Type == "started" {
			starts[event.Key] = append(starts[event.Key], event.AgentID)
		}
		if event.Type == "result" && (event.SessionID != "synthetic-parent-session" || len(event.Result) == 0) {
			t.Errorf("result evidence lost: %+v", event)
		}
	}
	if counts["launched"] != 1 || counts["started"] != 9 || counts["result"] != 7 {
		t.Fatalf("counts=%v", counts)
	}
	replacements := 0
	for _, agents := range starts {
		if len(agents) == 2 {
			replacements++
			if agents[0] == agents[1] {
				t.Error("attempt IDs merged")
			}
		}
	}
	if replacements != 2 {
		t.Errorf("replacement keys=%d", replacements)
	}
}

func TestWorkflowJournalRecovery(t *testing.T) {
	prefix := "{\"type\":\"launched\"}\r\n\nnot-json\n{\"type\":\"future\",\"key\":17}\n"
	start := `{"type":"started","key":"same","agentId":"agent"}` + "\n"
	input := prefix + start + start + `{"type":"result"`
	journal, err := parseWorkflowJournal(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(journal.Events) != 4 || !journal.PendingTail || journal.Consumed != int64(len(prefix)+2*len(start)) {
		t.Fatalf("journal=%+v", journal)
	}
	if journal.Events[1].Type != "future" || !strings.Contains(string(journal.Events[1].Raw), `"key":17`) {
		t.Error("unknown evidence lost")
	}
	if journal.Events[2].Line != 5 || journal.Events[3].Line != 6 || journal.Events[2].Key != journal.Events[3].Key {
		t.Error("occurrences lost")
	}
	if len(journal.Diagnostics) != 2 || journal.Diagnostics[0].Code != "malformed_record" || journal.Diagnostics[0].Line != 3 || journal.Diagnostics[1].Code != "unsupported_event" {
		t.Fatalf("diagnostics=%+v", journal.Diagnostics)
	}
	// A valid unterminated record is retried too; appending newline commits it once.
	tail := `{"type":"launched"}`
	pending, err := parseWorkflowJournal(strings.NewReader(tail))
	if err != nil || !pending.PendingTail || pending.Consumed != 0 || len(pending.Events) != 0 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	complete, err := parseWorkflowJournal(strings.NewReader(tail + "\n"))
	if err != nil || complete.PendingTail || len(complete.Events) != 1 {
		t.Fatalf("complete=%+v err=%v", complete, err)
	}
}

func TestWorkflowJournalResultVariants(t *testing.T) {
	for _, result := range []string{"null", "false", "0", `"text"`, "[]", "{}"} {
		input := `{"type":"result","key":"opaque","agentId":"a","result":` + result + "}\n"
		journal, err := parseWorkflowJournal(strings.NewReader(input))
		if err != nil || len(journal.Events) != 1 || string(journal.Events[0].Result) != result {
			t.Fatalf("result %s: %+v, %v", result, journal, err)
		}
	}
	for _, input := range []string{"null", "[]", "{}", `{"type":"started"}`, `{"type":"result","key":"k","agentId":"a"}`, `{"type":"result","key":"k","agentId":"a","result":0,"toolsUsed":1}`} {
		journal, err := parseWorkflowJournal(strings.NewReader(input + "\n"))
		if err != nil || len(journal.Events) != 0 || len(journal.Diagnostics) != 1 || journal.Diagnostics[0].Code != "malformed_record" {
			t.Fatalf("input %s: %+v, %v", input, journal, err)
		}
	}
}

func TestWorkflowBounds(t *testing.T) {
	// Oversized complete records do not swallow the following event.
	oversized := strings.Repeat("x", maxWorkflowRecordBytes+1)
	journal, err := parseWorkflowJournal(strings.NewReader(oversized + "\n{\"type\":\"launched\"}\n"))
	if err != nil || len(journal.Events) != 1 || journal.Events[0].Line != 2 || len(journal.Diagnostics) != 1 || journal.Diagnostics[0].Code != "oversized_record" {
		t.Fatalf("oversized record: %+v, %v", journal, err)
	}
	pending, err := parseWorkflowJournal(strings.NewReader(oversized))
	if err != nil || !pending.PendingTail || pending.Consumed != 0 {
		t.Fatalf("oversized tail: %+v, %v", pending, err)
	}
	for _, tc := range []struct {
		name  string
		limit int
		parse func(io.Reader) error
	}{
		{"snapshot", maxWorkflowSnapshotBytes, func(r io.Reader) error { _, err := parseWorkflowSnapshot(r); return err }},
		{"journal", maxWorkflowJournalBytes, func(r io.Reader) error { _, err := parseWorkflowJournal(r); return err }},
		{"metadata", maxWorkflowMetadataBytes, func(r io.Reader) error { _, err := parseWorkflowMetadata(r); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.parse(strings.NewReader(strings.Repeat(" ", tc.limit+1))); err == nil || !strings.Contains(err.Error(), "byte limit") {
				t.Fatalf("size error=%v", err)
			}
		})
	}
	journal, err = parseWorkflowJournal(strings.NewReader(strings.Repeat("\n", maxWorkflowRecords+1)))
	if err == nil || journal.Consumed != 0 {
		t.Fatalf("line limit: %+v, %v", journal, err)
	}
	_, err = parseWorkflowSnapshot(strings.NewReader(`{"runId":"r","workflowProgress":[` + strings.Repeat("null,", maxWorkflowRecords) + "null]}"))
	if err == nil || !strings.Contains(err.Error(), "record limit") {
		t.Fatalf("progress limit: %v", err)
	}
	_, err = parseWorkflowSnapshot(strings.NewReader(`{"runId":"r","phases":[` + strings.Repeat("{},", maxWorkflowRecords) + "{}]}"))
	if err == nil || !strings.Contains(err.Error(), "record limit") {
		t.Fatalf("phase limit: %v", err)
	}
	// A line exactly at the byte limit remains eligible for interpretation.
	exact := `{"type":"launched"}`
	exact += strings.Repeat(" ", maxWorkflowRecordBytes-len(exact))
	journal, err = parseWorkflowJournal(strings.NewReader(exact + "\n"))
	if err != nil || len(journal.Events) != 1 || len(journal.Diagnostics) != 0 {
		t.Fatalf("exact record limit: %+v, %v", journal, err)
	}

}

type workflowErrorReader struct{ err error }

func (r workflowErrorReader) Read(p []byte) (int, error) {
	return copy(p, "{\"type\":\"launched\"}\n"), r.err
}

func TestWorkflowReaderErrors(t *testing.T) {
	want := errors.New("synthetic read error")
	for _, parse := range []func(io.Reader) error{
		func(r io.Reader) error { _, err := parseWorkflowSnapshot(r); return err },
		func(r io.Reader) error { _, err := parseWorkflowMetadata(r); return err },
		func(r io.Reader) error {
			got, err := parseWorkflowJournal(r)
			if got.Consumed != 0 || len(got.Events) != 0 {
				t.Error("failed read returned batch")
			}
			return err
		},
	} {
		if err := parse(workflowErrorReader{want}); !errors.Is(err, want) {
			t.Errorf("reader error=%v, want %v", err, want)
		}
	}
}
