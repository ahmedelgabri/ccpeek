package claude

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/agent/agenttest"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

const workflowParent = "11111111-aaaa-bbbb-cccc-111111111111"

type workflowCapture struct {
	agenttest.Sink
	workflows []canon.WorkflowSource
}

func (s *workflowCapture) Workflow(source canon.WorkflowSource) error {
	s.workflows = append(s.workflows, source)
	return nil
}

func writeWorkflowSource(t *testing.T, root agent.Root, relative string, content []byte) agent.SourceRef {
	t.Helper()
	path := filepath.Join(root.Path, "projects", "synthetic", workflowParent, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return agent.SourceRef{Root: root, Path: path, Kind: agent.SourceFile}
}

func TestWorkflowDiscoveryWithoutTranscripts(t *testing.T) {
	root := agent.Root{Agent: Slug, Path: t.TempDir()}
	paths := []string{
		"workflows/wf_synthetic-001.json",
		"subagents/workflows/wf_synthetic-001/journal.jsonl",
		"subagents/workflows/wf_synthetic-001/agent-a1.meta.json",
	}
	for _, path := range paths {
		src := writeWorkflowSource(t, root, path, []byte("{}"))
		old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(src.Path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	writeWorkflowSource(t, root, "workflows/scripts/never-execute.js", []byte("throw Error('inert');"))
	writeWorkflowSource(t, root, "subagents/workflows/wf_synthetic-001/other.json", []byte("{}"))
	refs, err := New().Discover(context.Background(), root)
	if err != nil || len(refs) != len(paths) {
		t.Fatalf("Discover() sources=%v, err=%v", refs, err)
	}
	seen := map[sourceKind]bool{}
	for _, ref := range refs {
		seen[classify(root, ref.Path)] = true
		if ref.Kind != agent.SourceFile || len(ref.CompanionPaths) != 0 {
			t.Errorf("unexpected source configuration: %+v", ref)
		}
	}
	for _, kind := range []sourceKind{srcWorkflowSnapshot, srcWorkflowJournal, srcWorkflowMetadata} {
		if !seen[kind] {
			t.Errorf("missing source kind %d", kind)
		}
	}
	writeWorkflowSource(t, root, "subagents/workflows/wf_synthetic-001/agent-a1.jsonl", nil)
	refs, err = New().Discover(context.Background(), root)
	if err != nil || len(refs) != 4 {
		t.Fatalf("late transcript sources=%d, err=%v", len(refs), err)
	}
}

func TestWorkflowSourceCoordinates(t *testing.T) {
	base := "projects/p/" + workflowParent + "/"
	for _, path := range []string{
		base + "workflows/scripts/a.json", base + "workflows/.json",
		base + "subagents/workflows/wf/agent-.meta.json", base + "subagents/workflows/wf/other.json",
		"projects/p/not-a-session/workflows/wf.json", "../" + base + "workflows/wf.json",
	} {
		if _, ok := workflowSourceCoordinates(strings.Split(path, "/")); ok {
			t.Errorf("accepted unsupported path %q", path)
		}
	}
}

func TestWorkflowSourceEmission(t *testing.T) {
	for _, tc := range []struct {
		name, path, fixture, kind string
		records                   int
	}{
		{"snapshot", "workflows/wf_synthetic-001.json", "run-completed.json", "snapshot", 16},
		{"journal", "subagents/workflows/wf_synthetic-001/journal.jsonl", "journal-replacement.jsonl", "journal", 17},
		{"metadata", "subagents/workflows/wf_synthetic-001/agent-a0000000000000008.meta.json", "agent-a0000000000000008.meta.json", "metadata", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := agent.Root{Agent: Slug, Path: t.TempDir()}
			raw := workflowFixture(t, tc.fixture)
			src := writeWorkflowSource(t, root, tc.path, raw)
			before, err := os.Stat(src.Path)
			if err != nil {
				t.Fatal(err)
			}
			sink := &workflowCapture{}
			state, err := New().ParseTail(context.Background(), src, agent.TailState{}, sink)
			if err != nil || state.Offset != 0 || len(sink.workflows) != 1 {
				t.Fatalf("ParseTail() state=%+v, batches=%d, err=%v", state, len(sink.workflows), err)
			}
			batch := sink.workflows[0]
			if batch.Kind != tc.kind || batch.RunID != "wf_synthetic-001" || batch.ParentSessionExternalID != workflowParent || batch.RootPath != root.Path || batch.SourcePath != src.Path || batch.Partial || len(batch.Records) != tc.records {
				t.Fatalf("unexpected source batch: %+v", batch)
			}
			if len(sink.Sessions) != 0 || len(sink.Messages) != 0 {
				t.Error("workflow source created transcript records")
			}
			for _, record := range batch.Records {
				if len(record.Raw) == 0 || (record.AttemptID != "" && record.TranscriptID != subagentPrefix+record.AttemptID) {
					t.Errorf("missing record evidence/link: %+v", record)
				}
			}
			if tc.kind == "snapshot" && (batch.Records[0].Label != "synthetic-workflow" || batch.Records[0].Status != "completed" || batch.Records[3].PhaseTitle != "Review") {
				t.Error("snapshot coordinates not retained")
			}
			if tc.kind == "journal" && (batch.Records[0].Line != 1 || batch.Records[16].Line != 17 || batch.Records[16].Offset == 0) {
				t.Error("journal locations not retained")
			}
			after, err := os.ReadFile(src.Path)
			if err != nil || !bytes.Equal(after, raw) {
				t.Fatalf("source bytes changed, err=%v", err)
			}
			afterInfo, err := os.Stat(src.Path)
			if err != nil || !afterInfo.ModTime().Equal(before.ModTime()) {
				t.Fatalf("source mtime changed, err=%v", err)
			}
		})
	}
}

func TestWorkflowSourceRejectsIncompleteOrMismatchedEvidence(t *testing.T) {
	for _, tc := range []struct{ path, content string }{
		{"workflows/wf.json", `{"runId":"different"}`},
		{"workflows/wf.json", `{"runId":"wf"`},
		{"subagents/workflows/wf/journal.jsonl", "{\"type\":\"launched\"}\n{\"type\":\"started\""},
		{"subagents/workflows/wf/journal.jsonl", ""},
		{"subagents/workflows/wf/journal.jsonl", " \n\t\n"},
		{"subagents/workflows/wf/agent-a1.meta.json", `{"model":`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			root := agent.Root{Agent: Slug, Path: t.TempDir()}
			src := writeWorkflowSource(t, root, tc.path, []byte(tc.content))
			sink := &workflowCapture{}
			if err := New().Parse(context.Background(), src, sink); err == nil || len(sink.workflows) != 0 {
				t.Fatalf("accepted incomplete evidence: batches=%d, err=%v", len(sink.workflows), err)
			}
		})
	}
}

func TestWorkflowSourceMarksPartialEvidence(t *testing.T) {
	root := agent.Root{Agent: Slug, Path: t.TempDir()}
	src := writeWorkflowSource(t, root, "subagents/workflows/wf/journal.jsonl", []byte("not-json\n{\"type\":\"future\"}\n{\"type\":\"launched\"}\n"))
	sink := &workflowCapture{}
	if err := New().Parse(context.Background(), src, sink); err != nil {
		t.Fatal(err)
	}
	if len(sink.workflows) != 1 || !sink.workflows[0].Partial || len(sink.workflows[0].Records) != 2 || len(sink.Issues) != 2 {
		t.Fatalf("partial observation lost: %+v", sink)
	}
	if sink.workflows[0].Records[0].Ordinal != 2 || sink.Issues[0].Line != 1 {
		t.Error("physical line provenance lost")
	}
}

func TestWorkflowSnapshotProgressOrdinalsDoNotDependOnPhaseCount(t *testing.T) {
	root := agent.Root{Agent: Slug, Path: t.TempDir()}
	var ordinal int
	for i, phases := range []string{`[]`, `[{"title":"Write"}]`} {
		src := writeWorkflowSource(t, root, "workflows/wf.json", []byte(`{"runId":"wf","phases":`+phases+`,"workflowProgress":[{"type":"future"}]}`))
		sink := &workflowCapture{}
		if err := New().Parse(context.Background(), src, sink); err != nil {
			t.Fatal(err)
		}
		batch := sink.workflows[0]
		if batch.Partial || len(sink.Issues) != 1 {
			t.Fatal("unknown progress should retain complete evidence with a diagnostic")
		}
		last := batch.Records[len(batch.Records)-1]
		if last.Kind != "progress" || last.Ordinal <= maxWorkflowRecords {
			t.Fatalf("unexpected progress record: %+v", last)
		}
		if i == 0 {
			ordinal = last.Ordinal
		} else if last.Ordinal != ordinal {
			t.Errorf("progress ordinal changed from %d to %d", ordinal, last.Ordinal)
		}
	}
}

func TestWorkflowDiscoveryReportsInaccessibleDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix permissions")
	}
	root := agent.Root{Agent: Slug, Path: t.TempDir()}
	src := writeWorkflowSource(t, root, "workflows/wf.json", []byte(`{"runId":"wf"}`))
	dir := filepath.Dir(src.Path)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	_, err := New().Discover(context.Background(), root)
	var incomplete *agent.IncompleteDiscovery
	if !errors.As(err, &incomplete) || len(incomplete.Issues) != 1 {
		t.Fatalf("Discover() err=%v, want incomplete discovery", err)
	}
}
