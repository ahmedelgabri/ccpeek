package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

type workflowCoordinates struct {
	kind          sourceKind
	parentSession string
	runID         string
	agentID       string
}

func workflowSourceCoordinates(parts []string) (workflowCoordinates, bool) {
	if len(parts) < 5 || parts[0] != "projects" || !sessionUUIDRe.MatchString(parts[2]) {
		return workflowCoordinates{}, false
	}
	coordinates := workflowCoordinates{parentSession: parts[2]}
	if len(parts) == 5 && parts[3] == "workflows" && strings.HasSuffix(parts[4], ".json") {
		coordinates.kind = srcWorkflowSnapshot
		coordinates.runID = strings.TrimSuffix(parts[4], ".json")
		return coordinates, coordinates.runID != ""
	}
	if len(parts) != 7 || parts[3] != "subagents" || parts[4] != "workflows" || parts[5] == "" {
		return workflowCoordinates{}, false
	}
	coordinates.runID = parts[5]
	if parts[6] == "journal.jsonl" {
		coordinates.kind = srcWorkflowJournal
		return coordinates, true
	}
	if strings.HasPrefix(parts[6], subagentPrefix) && strings.HasSuffix(parts[6], ".meta.json") {
		coordinates.kind = srcWorkflowMetadata
		coordinates.agentID = strings.TrimSuffix(strings.TrimPrefix(parts[6], subagentPrefix), ".meta.json")
		return coordinates, coordinates.agentID != ""
	}
	return workflowCoordinates{}, false
}

func workflowDiscoveryIssue(path string, err error) canon.Issue {
	return canon.Issue{
		Agent: Slug, Severity: canon.SeverityWarn, Category: "discover",
		SourcePath: path, Detail: err.Error(),
	}
}

// Each native evidence file is its own source, so metadata and journals can
// arrive or change without an accompanying transcript or snapshot write.
func discoverWorkflowSources(ctx context.Context, root agent.Root, sessionDir string) ([]agent.SourceRef, []canon.Issue) {
	var refs []agent.SourceRef
	var issues []canon.Issue
	read := func(path string) []os.DirEntry {
		entries, err := os.ReadDir(path)
		if err != nil && !os.IsNotExist(err) {
			issues = append(issues, workflowDiscoveryIssue(path, err))
		}
		return entries
	}
	add := func(path string) {
		refs = append(refs, agent.SourceRef{Root: root, Path: path, Kind: agent.SourceFile})
	}
	snapshotsDir := filepath.Join(sessionDir, "workflows")
	for _, entry := range read(snapshotsDir) {
		if ctx.Err() != nil {
			return refs, issues
		}
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".json") && entry.Name() != ".json" {
			add(filepath.Join(snapshotsDir, entry.Name()))
		}
	}
	workflowsDir := filepath.Join(sessionDir, "subagents", "workflows")
	for _, run := range read(workflowsDir) {
		if ctx.Err() != nil {
			return refs, issues
		}
		if !run.IsDir() {
			continue
		}
		runDir := filepath.Join(workflowsDir, run.Name())
		for _, entry := range read(runDir) {
			if !entry.Type().IsRegular() {
				continue
			}
			name := entry.Name()
			if name == "journal.jsonl" || (strings.HasPrefix(name, subagentPrefix) && strings.HasSuffix(name, ".meta.json") && name != "agent-.meta.json") {
				add(filepath.Join(runDir, name))
			}
		}
	}
	return refs, issues
}

func parseWorkflowSource(ctx context.Context, src agent.SourceRef, sink agent.RecordSink) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rel, err := filepath.Rel(src.Root.Path, src.Path)
	if err != nil {
		return fmt.Errorf("locating workflow source: %w", err)
	}
	coordinates, ok := workflowSourceCoordinates(strings.Split(filepath.ToSlash(rel), "/"))
	if !ok {
		return fmt.Errorf("unsupported workflow source path")
	}
	f, err := os.Open(src.Path)
	if err != nil {
		return fmt.Errorf("opening workflow source: %w", err)
	}
	defer f.Close()
	batch := canon.WorkflowSource{
		Agent: Slug, RootPath: src.Root.Path, SourcePath: src.Path,
		ParentSessionExternalID: coordinates.parentSession,
		RunID:                   coordinates.runID, AttemptID: coordinates.agentID,
	}
	var diagnostics []workflowDiagnostic
	switch coordinates.kind {
	case srcWorkflowSnapshot:
		snapshot, err := parseWorkflowSnapshot(f)
		if err != nil {
			return err
		}
		if snapshot.RunID != coordinates.runID {
			return fmt.Errorf("workflow snapshot runId does not match source filename")
		}
		batch.Kind = "snapshot"
		batch.Records = append(batch.Records, canon.WorkflowRecord{
			Kind: "snapshot", Label: snapshot.WorkflowName, Status: snapshot.Status,
			Model: snapshot.DefaultModel, Raw: snapshot.Raw,
		})
		for i, phase := range snapshot.Phases {
			raw, err := json.Marshal(phase)
			if err != nil {
				return fmt.Errorf("encoding workflow phase: %w", err)
			}
			batch.Records = append(batch.Records, canon.WorkflowRecord{
				Ordinal: len(batch.Records), Kind: "phase", PhaseTitle: phase.Title,
				PhaseIndex: &i, Raw: raw,
			})
		}
		for i, progress := range snapshot.Progress {
			record := canon.WorkflowRecord{
				Ordinal: maxWorkflowRecords + 1 + i, Kind: "progress", AttemptID: progress.AgentID,
				PhaseTitle: progress.PhaseTitle, PhaseIndex: progress.PhaseIndex,
				Label: progress.Label, Status: progress.State, Model: progress.Model,
				Raw: progress.Raw,
			}
			if progress.Type == "workflow_phase" {
				record.PhaseTitle, record.PhaseIndex = progress.Title, progress.Index
			}
			if progress.AgentID != "" {
				record.TranscriptID = subagentPrefix + progress.AgentID
			}
			batch.Records = append(batch.Records, record)
		}
		diagnostics = snapshot.Diagnostics
	case srcWorkflowJournal:
		journal, err := parseWorkflowJournal(f)
		if err != nil {
			return err
		}
		// Whole-source replacement cannot safely distinguish a partial append
		// from an in-progress rewrite. Retain the last complete observation.
		if journal.PendingTail {
			return fmt.Errorf("workflow journal has an incomplete trailing record")
		}
		if len(journal.Events) == 0 && len(journal.Diagnostics) == 0 {
			return fmt.Errorf("workflow journal has no complete records")
		}
		batch.Kind = "journal"
		for _, event := range journal.Events {
			record := canon.WorkflowRecord{
				Ordinal: event.Line, Kind: event.Type, Line: event.Line, Offset: event.Offset,
				AttemptID: event.AgentID, CallKey: event.Key, PhaseTitle: event.Phase,
				Label: event.Label, Raw: event.Raw,
			}
			if event.AgentID != "" {
				record.TranscriptID = subagentPrefix + event.AgentID
			}
			batch.Records = append(batch.Records, record)
		}
		diagnostics = journal.Diagnostics
	case srcWorkflowMetadata:
		metadata, err := parseWorkflowMetadata(f)
		if err != nil {
			return err
		}
		batch.Kind = "metadata"
		batch.Records = []canon.WorkflowRecord{{
			Kind: "metadata", AttemptID: coordinates.agentID, PhaseTitle: metadata.WorkflowPhase,
			Label: metadata.Description, Model: metadata.Model,
			TranscriptID: subagentPrefix + coordinates.agentID, Raw: metadata.Raw,
		}}
	}
	for _, diagnostic := range diagnostics {
		// Unsupported variants retain their complete native evidence. Only
		// malformed/skipped records make replacement potentially destructive.
		if diagnostic.Code == "malformed_record" || diagnostic.Code == "oversized_record" || diagnostic.Code == "malformed_progress" {
			batch.Partial = true
		}
		if err := sink.Issue(canon.Issue{
			Agent: Slug, Severity: canon.SeverityWarn, Category: "workflow",
			SourcePath: src.Path, Line: diagnostic.Line,
			Detail: fmt.Sprintf("%s (offset %d, progress index %d)", diagnostic.Code, diagnostic.Offset, diagnostic.Index),
		}); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return sink.Workflow(batch)
}
