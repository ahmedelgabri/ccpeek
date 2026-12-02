package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

const (
	maxWorkflowSnapshotBytes = 32 << 20
	maxWorkflowJournalBytes  = 32 << 20
	maxWorkflowMetadataBytes = 1 << 20
	maxWorkflowRecordBytes   = 1 << 20
	maxWorkflowRecords       = 100_000
)

// Native workflow types retain source evidence, not inferred execution state.
// Raw keeps unsupported fields available without interpreting scripts or paths.
type workflowSnapshot struct {
	RunID            string               `json:"runId"`
	Timestamp        string               `json:"timestamp"`
	TaskID           string               `json:"taskId"`
	Script           string               `json:"script"`
	ScriptPath       string               `json:"scriptPath"`
	Result           json.RawMessage      `json:"result"`
	WorkflowName     string               `json:"workflowName"`
	Status           string               `json:"status"`
	StartTime        *int64               `json:"startTime"`
	Phases           []workflowPhase      `json:"-"`
	PhaseRecords     json.RawMessage      `json:"phases"`
	DefaultModel     string               `json:"defaultModel"`
	WorkflowProgress json.RawMessage      `json:"workflowProgress"`
	Progress         []workflowProgress   `json:"-"`
	Raw              json.RawMessage      `json:"-"`
	Diagnostics      []workflowDiagnostic `json:"-"`
}

type workflowPhase struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type workflowProgress struct {
	Type            string          `json:"type"`
	Index           *int            `json:"index"`
	Title           string          `json:"title"`
	Label           string          `json:"label"`
	PhaseIndex      *int            `json:"phaseIndex"`
	PhaseTitle      string          `json:"phaseTitle"`
	AgentID         string          `json:"agentId"`
	Model           string          `json:"model"`
	State           string          `json:"state"`
	StartedAt       *int64          `json:"startedAt"`
	LastProgressAt  *int64          `json:"lastProgressAt"`
	ResultPreview   string          `json:"resultPreview"`
	PromptPreview   string          `json:"promptPreview"`
	Cached          *bool           `json:"cached"`
	Attempt         *int            `json:"attempt"`
	QueuedAt        *int64          `json:"queuedAt"`
	LastToolName    string          `json:"lastToolName"`
	LastToolSummary string          `json:"lastToolSummary"`
	PromptFramed    *bool           `json:"promptFramed"`
	Tokens          *int64          `json:"tokens"`
	ToolCalls       *int64          `json:"toolCalls"`
	DurationMS      *int64          `json:"durationMs"`
	Raw             json.RawMessage `json:"-"`
}

type workflowMetadata struct {
	AgentType             string          `json:"agentType"`
	IsBuiltIn             *bool           `json:"isBuiltIn"`
	Description           string          `json:"description"`
	WorkflowPhase         string          `json:"workflowPhase"`
	SpawnDepth            *int            `json:"spawnDepth"`
	RequestShape          string          `json:"requestShape"`
	RequestNonInteractive *bool           `json:"requestNonInteractive"`
	Model                 string          `json:"model"`
	PickedEffortModel     string          `json:"pickedEffortModel"`
	InWorkflowRun         *bool           `json:"inWorkflowRun"`
	Raw                   json.RawMessage `json:"-"`
}

type workflowEvent struct {
	Type                      string          `json:"type"`
	Key                       string          `json:"key"`
	AgentID                   string          `json:"agentId"`
	Label                     string          `json:"label"`
	Phase                     string          `json:"phase"`
	Result                    json.RawMessage `json:"result"`
	SessionID                 string          `json:"sessionId"`
	ToolsUsed                 []string        `json:"toolsUsed"`
	RemoteControlDeviceReport *bool           `json:"remoteControlDeviceReport"`
	Line                      int             `json:"-"` // One-based physical source line.
	Offset                    int64           `json:"-"` // Zero-based byte offset of that line.
	Raw                       json.RawMessage `json:"-"`
}

type workflowDiagnostic struct {
	Code   string
	Line   int // Journal line; zero for snapshots.
	Offset int64
	Index  int // Progress array index for snapshot diagnostics.
}

type workflowJournal struct {
	Events      []workflowEvent
	Diagnostics []workflowDiagnostic
	// Consumed is the byte boundary after the last newline, including malformed
	// and oversized complete records. Resume from here to retry an incomplete tail.
	Consumed    int64
	PendingTail bool
}

func parseWorkflowSnapshot(r io.Reader) (workflowSnapshot, error) {
	var snapshot workflowSnapshot
	raw, err := readWorkflowSource(r, maxWorkflowSnapshotBytes)
	if err != nil {
		return snapshot, fmt.Errorf("read workflow snapshot: %w", err)
	}
	if err := decodeWorkflowObject(raw, &snapshot); err != nil {
		return workflowSnapshot{}, fmt.Errorf("decode workflow snapshot: %w", err)
	}
	if snapshot.RunID == "" {
		return workflowSnapshot{}, fmt.Errorf("workflow snapshot missing runId")
	}
	snapshot.Phases, err = decodeWorkflowArray[workflowPhase](snapshot.PhaseRecords)
	if err != nil {
		return workflowSnapshot{}, fmt.Errorf("decode workflow phases: %w", err)
	}
	progressRecords, err := decodeWorkflowArray[json.RawMessage](snapshot.WorkflowProgress)
	if err != nil {
		return workflowSnapshot{}, fmt.Errorf("decode workflow progress: %w", err)
	}
	snapshot.Raw = raw
	for i, item := range progressRecords {
		var header struct {
			Type string `json:"type"`
		}
		if err := decodeWorkflowObject(item, &header); err != nil || header.Type == "" {
			snapshot.Diagnostics = append(snapshot.Diagnostics, workflowDiagnostic{Code: "malformed_progress", Index: i})
			snapshot.Progress = append(snapshot.Progress, workflowProgress{Raw: item})
			continue
		}
		progress := workflowProgress{Type: header.Type, Raw: item}
		if header.Type != "workflow_phase" && header.Type != "workflow_agent" {
			snapshot.Diagnostics = append(snapshot.Diagnostics, workflowDiagnostic{Code: "unsupported_progress", Index: i})
		} else if err := json.Unmarshal(item, &progress); err != nil {
			progress = workflowProgress{Type: header.Type, Raw: item}
			snapshot.Diagnostics = append(snapshot.Diagnostics, workflowDiagnostic{Code: "malformed_progress", Index: i})
		}
		snapshot.Progress = append(snapshot.Progress, progress)
	}
	return snapshot, nil
}

func parseWorkflowMetadata(r io.Reader) (workflowMetadata, error) {
	var metadata workflowMetadata
	raw, err := readWorkflowSource(r, maxWorkflowMetadataBytes)
	if err != nil {
		return metadata, fmt.Errorf("read workflow metadata: %w", err)
	}
	if err := decodeWorkflowObject(raw, &metadata); err != nil {
		return workflowMetadata{}, fmt.Errorf("decode workflow metadata: %w", err)
	}
	metadata.Raw = raw
	return metadata, nil
}

// parseWorkflowJournal preserves occurrences rather than grouping by key. Only
// newline-terminated records are committed, even if the final JSON is valid.
// Source read/size errors return no batch, so callers must keep prior state.
func parseWorkflowJournal(r io.Reader) (workflowJournal, error) {
	raw, err := readWorkflowSource(r, maxWorkflowJournalBytes)
	if err != nil {
		return workflowJournal{}, fmt.Errorf("read workflow journal: %w", err)
	}
	var journal workflowJournal
	for line, offset := 1, 0; offset < len(raw); line++ {
		if line > maxWorkflowRecords {
			return workflowJournal{}, fmt.Errorf("workflow journal exceeds %d line limit", maxWorkflowRecords)
		}
		end := bytes.IndexByte(raw[offset:], '\n')
		if end < 0 {
			journal.PendingTail = true
			break
		}
		end += offset
		record := raw[offset:end]
		diagnostic := workflowDiagnostic{Line: line, Offset: int64(offset)}
		switch {
		case len(record) > maxWorkflowRecordBytes:
			diagnostic.Code = "oversized_record"
		case len(bytes.TrimSpace(record)) == 0:
			// Empty lines still advance the byte boundary and physical line count.
		default:
			var header struct {
				Type string `json:"type"`
			}
			if err := decodeWorkflowObject(record, &header); err != nil || header.Type == "" {
				diagnostic.Code = "malformed_record"
				break
			}
			event := workflowEvent{Type: header.Type, Line: line, Offset: int64(offset), Raw: record}
			switch header.Type {
			case "launched", "started", "result":
				if err := json.Unmarshal(record, &event); err != nil ||
					(header.Type != "launched" && (event.Key == "" || event.AgentID == "")) ||
					(header.Type == "result" && len(event.Result) == 0) {
					diagnostic.Code = "malformed_record"
					break
				}
			default:
				diagnostic.Code = "unsupported_event"
			}
			if diagnostic.Code != "malformed_record" {
				journal.Events = append(journal.Events, event)
			}
		}
		if diagnostic.Code != "" {
			journal.Diagnostics = append(journal.Diagnostics, diagnostic)
		}
		offset = end + 1
		journal.Consumed = int64(offset)
	}
	return journal, nil
}

func readWorkflowSource(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("source exceeds %d byte limit", limit)
	}
	return data, nil
}

func decodeWorkflowObject(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("expected JSON object")
	}
	return json.Unmarshal(trimmed, dst)
}

// Decode one item at a time so a tiny JSON array cannot allocate millions of
// structs before the record bound is checked. Missing/null optional arrays are
// retained in Raw and have no interpreted entries.
func decodeWorkflowArray[T any](raw json.RawMessage) ([]T, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('[') {
		return nil, fmt.Errorf("expected JSON array")
	}
	var items []T
	for dec.More() {
		if len(items) == maxWorkflowRecords {
			return nil, fmt.Errorf("array exceeds %d record limit", maxWorkflowRecords)
		}
		var item T
		if err := dec.Decode(&item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return items, nil
}
