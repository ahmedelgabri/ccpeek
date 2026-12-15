package opencode

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ahmedelgabri/ccpeek/internal/agent/agenttest"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

func assertChildRelation(t *testing.T, sink *agenttest.Sink) {
	t.Helper()
	if len(sink.Relations) != 1 {
		t.Fatalf("relations=%+v", sink.Relations)
	}
	rel := sink.Relations[0]
	if rel.Agent != Slug || rel.Kind != canon.RelSubagentOf || rel.FromExternalID != "ses_1" || rel.ToExternalID != "ses_parent" {
		t.Fatalf("subagent direction/kind: %+v", rel)
	}
}

func TestLegacyImages(t *testing.T) {
	sink := &agenttest.Sink{}
	err := emitSession(t.Context(), "synthetic", sessionDoc{ID: "ses_1"}, []json.RawMessage{
		json.RawMessage(`{"role":"user","parts":[{"type":"text","synthetic":true,"text":"Injected"},{"type":"file","mime":"image/png","url":"data:image/png;base64,QUJD"},{"type":"file","mime":"image/png","url":"https://example.invalid/img"}]}`),
	}, nil, sink)
	if err != nil {
		t.Fatal(err)
	}
	if images := sink.Messages[0].Images; len(images) != 1 || images[0].Pointer != "/parts/1/url" || sink.Messages[0].Text != "" || sink.Messages[0].Role != canon.RoleUser {
		t.Errorf("images: %+v", images)
	}
}

func TestIdleFailureWithoutAssistantStep(t *testing.T) {
	sink := &agenttest.Sink{}
	err := emitSession(t.Context(), "synthetic", sessionDoc{ID: "ses_1"}, []json.RawMessage{
		json.RawMessage(`{"type":"user","text":"Check the labels"}`),
		json.RawMessage(`{"type":"idle","outcome":"failed","error":{"type":"provider.no-route","message":"No model is available"}}`),
	}, nil, sink)
	if err != nil {
		t.Fatal(err)
	}
	if len(sink.Events) != 1 || sink.Events[0].MessageSeq != 1 || sink.Events[0].Label != "provider.no-route" || sink.Events[0].Detail != "No model is available" {
		t.Fatalf("missing idle failure: %+v", sink.Events)
	}
}

func TestLegacyActivity(t *testing.T) {
	sink := &agenttest.Sink{}
	err := emitSession(t.Context(), "synthetic", sessionDoc{ID: "ses_1"}, []json.RawMessage{
		json.RawMessage(`{"role":"user","id":"msg_a","parts":[{"type":"compaction","auto":true}]}`),
		json.RawMessage(`{"role":"assistant","parentID":"msg_a","summary":true,"parts":[{"type":"text","text":"Summary"}]}`),
		json.RawMessage(`{"role":"user","parts":[{"type":"text","text":"Continue","synthetic":true}]}`),
		json.RawMessage(`{"role":"assistant","error":{"name":"MessageAbortedError","data":{"message":"Stopped"}},"parts":[{"type":"tool","tool":"apply_patch","callID":"c","state":{"status":"error","input":{},"error":"Patch failed","time":{"start":1000,"end":1200}}}]}`),
	}, nil, sink)
	if err != nil {
		t.Fatal(err)
	}
	if sink.Messages[0].Role == canon.RoleUser || sink.Messages[1].Kind != canon.KindCompaction || sink.Messages[1].ParentExternalID != "msg_a" || sink.Messages[2].Role == canon.RoleUser {
		t.Errorf("boundaries: %+v", sink.Messages)
	}
	if len(sink.Events) != 2 || sink.Events[0].Kind != canon.EventCompaction || sink.Events[1].Kind != canon.EventAborted || sink.Events[1].Detail != "Stopped" {
		t.Errorf("events: %+v", sink.Events)
	}
	if c := sink.ToolCalls[0]; c.DurationMs != 200 || c.Kind != canon.ToolFileEdit || c.ResultExcerpt != "Patch failed" {
		t.Errorf("failed edit: %+v", c)
	}
}

func TestToolResultExcerptKeepsCallIDAndFullRawOutput(t *testing.T) {
	output := strings.Repeat("result 🧪\n", canon.ToolResultExcerptLimit)
	raw, err := json.Marshal(map[string]any{"role": "assistant", "parts": []any{map[string]any{
		"type": "tool", "tool": "bash", "callID": "call_long", "state": map[string]any{"status": "completed", "input": map[string]string{"command": "synthetic"}, "output": output},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	sink := &agenttest.Sink{}
	if err := emitSession(context.Background(), "synthetic", sessionDoc{ID: "ses_1"}, []json.RawMessage{raw}, nil, sink); err != nil {
		t.Fatal(err)
	}
	if len(sink.ToolCalls) != 1 || len(sink.Messages) != 1 {
		t.Fatalf("calls/messages: %+v", sink)
	}
	call := sink.ToolCalls[0]
	if call.ExternalID != "call_long" || call.SessionExternalID != "ses_1" || call.MessageSeq != sink.Messages[0].Seq {
		t.Fatalf("call linkage: %+v", call)
	}
	if len(call.ResultExcerpt) == 0 || len(call.ResultExcerpt) > canon.ToolResultExcerptLimit || !utf8.ValidString(call.ResultExcerpt) || !strings.HasPrefix(output, call.ResultExcerpt) {
		t.Fatalf("invalid excerpt: %q", call.ResultExcerpt)
	}
	var saved struct {
		Parts []struct {
			State struct {
				Output string `json:"output"`
			} `json:"state"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(sink.Messages[0].Content, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Parts) != 1 || saved.Parts[0].State.Output != output {
		t.Fatal("full raw output was truncated")
	}
}
