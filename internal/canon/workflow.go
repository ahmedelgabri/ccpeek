package canon

import "encoding/json"

// WorkflowSource is one source-owned observation of a native workflow. Session
// identifiers remain external so evidence can arrive before any transcript.
// Partial observations may add evidence but must not delete previously retained
// records. Records retain occurrences; equal call keys do not imply identity.
type WorkflowSource struct {
	Agent                   AgentSlug
	RootPath                string
	SourcePath              string
	ParentSessionExternalID string
	RunID                   string
	Kind                    string // snapshot, journal, metadata
	AttemptID               string // metadata's native agent ID, when present
	Partial                 bool
	Records                 []WorkflowRecord
}

// WorkflowRecord holds typed coordinates and bounded native evidence. Ordinal
// identifies an occurrence within its owning source, never a logical call.
// No workflow record contributes to transcript usage or cost rollups.
type WorkflowRecord struct {
	Ordinal      int
	Kind         string // snapshot, phase, progress, journal event type, metadata
	Line         int
	Offset       int64
	AttemptID    string
	CallKey      string
	PhaseTitle   string
	PhaseIndex   *int
	Label        string
	Status       string
	Model        string
	TranscriptID string // existing transcript session external ID, when evidenced
	Raw          json.RawMessage
}
