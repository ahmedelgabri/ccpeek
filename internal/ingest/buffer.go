package ingest

import (
	"fmt"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

type bufOpKind uint8

const (
	opSession bufOpKind = iota
	opSessionRelation
	opMessage
	opToolCall
	opToolResult
	opSessionEvent
	opArtifact
	opArtifactLink
	opHistory
	opIssue
)

type bufOp struct {
	kind bufOpKind
	idx  int
}

type toolCallKey struct {
	sessionExtID string
	callExtID    string
}

// bufferedSink collects one source's canonical records in memory so parsing
// can run concurrently across worker goroutines ahead of single-writer SQLite
// replay. ToolResult records whose issuing ToolCall is already in the buffer
// are paired directly onto the ToolCall in memory, avoiding a separate SQLite
// UPDATE per tool result during full/cold parses.
type bufferedSink struct {
	agent canon.AgentSlug

	ops           []bufOp
	sessions      []canon.Session
	relations     []canon.SessionRelation
	messages      []canon.Message
	toolCalls     []canon.ToolCall
	toolResults   []canon.ToolResult
	events        []canon.SessionEvent
	artifacts     []canon.Artifact
	artifactLinks []canon.ArtifactLink
	histories     []canon.HistoryEntry
	issues        []canon.Issue

	seenSessions  map[string]struct{}
	seenArtifacts map[artifactKey]struct{}
	toolCallIdx   map[toolCallKey][]int
}

func newBufferedSink(slug canon.AgentSlug) *bufferedSink {
	return &bufferedSink{agent: slug}
}

func (b *bufferedSink) recordCount() int {
	return len(b.sessions) + len(b.messages) + len(b.toolCalls) + len(b.artifacts) + len(b.histories)
}

func (b *bufferedSink) publishIssues(report *Report) {
	report.Issues = append(report.Issues, b.issues...)
}

func (b *bufferedSink) Session(sess canon.Session) error {
	if sess.Agent == "" {
		sess.Agent = b.agent
	}
	if b.seenSessions == nil {
		b.seenSessions = make(map[string]struct{})
	}
	b.seenSessions[sess.ExternalID] = struct{}{}
	b.ops = append(b.ops, bufOp{kind: opSession, idx: len(b.sessions)})
	b.sessions = append(b.sessions, sess)
	return nil
}

func (b *bufferedSink) SessionRelation(rel canon.SessionRelation) error {
	if rel.Agent == "" {
		rel.Agent = b.agent
	}
	b.ops = append(b.ops, bufOp{kind: opSessionRelation, idx: len(b.relations)})
	b.relations = append(b.relations, rel)
	return nil
}

func (b *bufferedSink) Message(msg canon.Message) error {
	if _, ok := b.seenSessions[msg.SessionExternalID]; !ok {
		return fmt.Errorf("adapter emitted message before session %q", msg.SessionExternalID)
	}
	b.ops = append(b.ops, bufOp{kind: opMessage, idx: len(b.messages)})
	b.messages = append(b.messages, msg)
	return nil
}

func (b *bufferedSink) ToolCall(tc canon.ToolCall) error {
	if _, ok := b.seenSessions[tc.SessionExternalID]; !ok {
		return fmt.Errorf("adapter emitted tool call before session %q", tc.SessionExternalID)
	}
	idx := len(b.toolCalls)
	b.ops = append(b.ops, bufOp{kind: opToolCall, idx: idx})
	b.toolCalls = append(b.toolCalls, tc)
	if tc.ExternalID != "" {
		if b.toolCallIdx == nil {
			b.toolCallIdx = make(map[toolCallKey][]int)
		}
		key := toolCallKey{sessionExtID: tc.SessionExternalID, callExtID: tc.ExternalID}
		b.toolCallIdx[key] = append(b.toolCallIdx[key], idx)
	}
	return nil
}

func (b *bufferedSink) ToolResult(res canon.ToolResult) error {
	if _, ok := b.seenSessions[res.SessionExternalID]; !ok {
		return fmt.Errorf("adapter emitted tool result before session %q", res.SessionExternalID)
	}
	if res.CallExternalID == "" {
		return nil
	}
	key := toolCallKey{sessionExtID: res.SessionExternalID, callExtID: res.CallExternalID}
	if idxs := b.toolCallIdx[key]; len(idxs) > 0 {
		for _, idx := range idxs {
			tc := &b.toolCalls[idx]
			tc.ResultStatus = res.Status
			tc.ResultExcerpt = res.Excerpt
			tc.ResultContent = res.Content
			if !res.At.IsZero() && !tc.StartedAt.IsZero() {
				resMs := res.At.UnixMilli()
				startMs := tc.StartedAt.UnixMilli()
				if resMs >= startMs {
					tc.DurationMs = resMs - startMs
					tc.HasDuration = true
				}
			}
			if res.Lines != nil {
				l := *res.Lines
				tc.Lines = &l
			}
		}
		return nil
	}
	b.ops = append(b.ops, bufOp{kind: opToolResult, idx: len(b.toolResults)})
	b.toolResults = append(b.toolResults, res)
	return nil
}

func (b *bufferedSink) SessionEvent(ev canon.SessionEvent) error {
	if _, ok := b.seenSessions[ev.SessionExternalID]; !ok {
		return fmt.Errorf("adapter emitted session event before session %q", ev.SessionExternalID)
	}
	b.ops = append(b.ops, bufOp{kind: opSessionEvent, idx: len(b.events)})
	b.events = append(b.events, ev)
	return nil
}

func (b *bufferedSink) Artifact(a canon.Artifact) error {
	if a.Agent == "" {
		a.Agent = b.agent
	}
	if b.seenArtifacts == nil {
		b.seenArtifacts = make(map[artifactKey]struct{})
	}
	b.seenArtifacts[artifactKey{a.Kind, a.Name}] = struct{}{}
	b.ops = append(b.ops, bufOp{kind: opArtifact, idx: len(b.artifacts)})
	b.artifacts = append(b.artifacts, a)
	return nil
}

func (b *bufferedSink) ArtifactLink(link canon.ArtifactLink) error {
	if link.Agent == "" {
		link.Agent = b.agent
	}
	if _, ok := b.seenArtifacts[artifactKey{link.ArtifactKind, link.ArtifactName}]; !ok {
		return fmt.Errorf("adapter emitted link before artifact %s/%s", link.ArtifactKind, link.ArtifactName)
	}
	b.ops = append(b.ops, bufOp{kind: opArtifactLink, idx: len(b.artifactLinks)})
	b.artifactLinks = append(b.artifactLinks, link)
	return nil
}

func (b *bufferedSink) History(h canon.HistoryEntry) error {
	if h.Agent == "" {
		h.Agent = b.agent
	}
	b.ops = append(b.ops, bufOp{kind: opHistory, idx: len(b.histories)})
	b.histories = append(b.histories, h)
	return nil
}

func (b *bufferedSink) Issue(is canon.Issue) error {
	if is.Agent == "" {
		is.Agent = b.agent
	}
	b.ops = append(b.ops, bufOp{kind: opIssue, idx: len(b.issues)})
	b.issues = append(b.issues, is)
	return nil
}

func (b *bufferedSink) replayTo(sink *dbSink) error {
	for _, op := range b.ops {
		var err error
		switch op.kind {
		case opSession:
			err = sink.Session(b.sessions[op.idx])
		case opSessionRelation:
			err = sink.SessionRelation(b.relations[op.idx])
		case opMessage:
			err = sink.Message(b.messages[op.idx])
		case opToolCall:
			err = sink.ToolCall(b.toolCalls[op.idx])
		case opToolResult:
			err = sink.ToolResult(b.toolResults[op.idx])
		case opSessionEvent:
			err = sink.SessionEvent(b.events[op.idx])
		case opArtifact:
			err = sink.Artifact(b.artifacts[op.idx])
		case opArtifactLink:
			err = sink.ArtifactLink(b.artifactLinks[op.idx])
		case opHistory:
			err = sink.History(b.histories[op.idx])
		case opIssue:
			err = sink.Issue(b.issues[op.idx])
		}
		if err != nil {
			return err
		}
	}
	return nil
}
