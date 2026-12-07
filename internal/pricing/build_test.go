package pricing

import (
	"encoding/json"
	"testing"
	"time"
)

func TestBuildPrunesUpstreamAndKeepsRetiredModels(t *testing.T) {
	upstream := []byte(`{
		"sample_spec": {"input_cost_per_token": 1, "output_cost_per_token": 1},
		"chat": {
			"input_cost_per_token": 3e-06,
			"output_cost_per_token": 1.5e-05,
			"cache_read_input_token_cost": 3e-07,
			"cache_creation_input_token_cost": null,
			"input_cost_per_token_above_200k_tokens": 6e-06,
			"max_tokens": 8192
		},
		"embedding": {"input_cost_per_token": 1e-07},
		"broken": {"input_cost_per_token": "free", "output_cost_per_token": 1},
		"changed": {"input_cost_per_token": 2, "output_cost_per_token": 2}
	}`)
	previous := []byte(`{"models": {
		"retired": {"input": 1, "output": 1},
		"changed": {"input": 9, "output": 9}
	}}`)
	history := []byte(`{"chat": [{"effective_from": "2026-01-01", "rate": {"input": 1, "output": 1}}]}`)

	data, listed, err := Build(upstream, history, time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC), previous)
	if err != nil {
		t.Fatal(err)
	}
	if listed != 2 {
		t.Fatalf("listed = %d, want 2 (chat and changed)", listed)
	}
	var snap struct {
		Source    string                     `json:"source"`
		FetchedAt string                     `json:"fetched_at"`
		History   map[string]json.RawMessage `json:"history"`
		Models    map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.FetchedAt != "2026-12-05T10:00:00Z" || snap.Source != SourceURL || snap.History["chat"] == nil {
		t.Fatalf("provenance or history lost: %+v", snap)
	}
	want := map[string]string{
		"chat":    `{"input":0.000003,"output":0.000015,"cache_read":3e-7,"tiers":[{"above_input_tokens":200000,"input":0.000006}]}`,
		"retired": `{"input":1,"output":1}`,
		"changed": `{"input":2,"output":2}`,
	}
	if len(snap.Models) != len(want) {
		t.Fatalf("models = %v, want only %v", keys(snap.Models), keys(want))
	}
	for model, rate := range want {
		got, err := json.Marshal(snap.Models[model])
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != rate {
			t.Errorf("%s = %s, want %s", model, got, rate)
		}
	}

	table, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	rate, _ := table.Lookup("chat")
	if _, ok := rate.CacheWriteRate(); ok {
		t.Error("a null upstream cache-write rate became a known rate")
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
