package pricing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// SourceURL is LiteLLM's cross-provider price list, the upstream of every
// snapshot.
const SourceURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

// maxUpstreamBytes bounds a download. The file is about 5 MB today; the cap
// only stops a broken or hostile response from exhausting memory.
const maxUpstreamBytes = 64 << 20

// Fetch downloads LiteLLM's price list. The caller's context sets the
// deadline.
func Fetch(ctx context.Context, client *http.Client) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, SourceURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching prices: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching prices: %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBytes+1))
	if err != nil {
		return nil, fmt.Errorf("fetching prices: %w", err)
	}
	if len(data) > maxUpstreamBytes {
		return nil, fmt.Errorf("fetching prices: response is larger than %d MB", maxUpstreamBytes>>20)
	}
	return data, nil
}

// tierLabels are LiteLLM's request-size thresholds, as they appear in its
// field names ("input_cost_per_token_above_200k_tokens").
var tierLabels = []struct {
	label string
	above int64
}{
	{"128k", 128000}, {"200k", 200000}, {"256k", 256000}, {"272k", 272000}, {"512k", 512000},
}

type builtRate struct {
	Input        float64  `json:"input"`
	Output       float64  `json:"output"`
	CacheWrite   *float64 `json:"cache_write,omitempty"`
	CacheWrite1h *float64 `json:"cache_write_1h,omitempty"`
	CacheRead    *float64 `json:"cache_read,omitempty"`
	Tiers        []Tier   `json:"tiers,omitempty"`
}

type builtSnapshot struct {
	Source    string                     `json:"source"`
	FetchedAt string                     `json:"fetched_at"`
	History   json.RawMessage            `json:"history,omitempty"`
	Models    map[string]json.RawMessage `json:"models"`
}

// Build prunes LiteLLM's price list to the per-token rates ccpeek reads and
// returns snapshot JSON, with history (history.json) carried as is. Entries
// that cannot price a chat completion (no input or output rate) are dropped.
//
// LiteLLM deletes models once they retire, but the archive keeps their
// sessions, so a model missing upstream keeps its rate from base: earlier
// snapshots, lowest priority first. Upstream wins for every model it lists.
// listed counts the models upstream priced, for callers that refuse a list
// that lost most of its entries.
func Build(upstream, history []byte, fetchedAt time.Time, base ...[]byte) (data []byte, listed int, err error) {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(upstream, &entries); err != nil {
		return nil, 0, fmt.Errorf("parsing upstream prices: %w", err)
	}
	models := map[string]json.RawMessage{}
	for _, b := range base {
		var prev struct {
			Models map[string]json.RawMessage `json:"models"`
		}
		if err := json.Unmarshal(b, &prev); err != nil {
			return nil, 0, fmt.Errorf("parsing previous snapshot: %w", err)
		}
		for k, v := range prev.Models {
			models[k] = v
		}
	}
	for key, raw := range entries {
		if key == "sample_spec" {
			continue
		}
		rate, ok := pruneEntry(raw)
		if !ok {
			continue
		}
		encoded, err := json.Marshal(rate)
		if err != nil {
			return nil, 0, err
		}
		models[key] = encoded
		listed++
	}
	snap := builtSnapshot{
		Source:    SourceURL,
		FetchedAt: fetchedAt.UTC().Format(time.RFC3339),
		History:   bytes.TrimSpace(history),
		Models:    models,
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(snap); err != nil {
		return nil, 0, err
	}
	return out.Bytes(), listed, nil
}

// pruneEntry keeps one upstream entry's cost fields. A field that is not a
// number counts as absent; without both an input and an output rate the
// entry cannot price a completion.
func pruneEntry(raw json.RawMessage) (builtRate, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return builtRate{}, false
	}
	num := func(name string) *float64 {
		var v float64
		// Unmarshal leaves a float untouched for null, which would read as 0.
		if string(fields[name]) == "null" || json.Unmarshal(fields[name], &v) != nil {
			return nil
		}
		return &v
	}
	in, out := num("input_cost_per_token"), num("output_cost_per_token")
	if in == nil || out == nil {
		return builtRate{}, false
	}
	rate := builtRate{
		Input: *in, Output: *out,
		CacheWrite:   num("cache_creation_input_token_cost"),
		CacheWrite1h: num("cache_creation_input_token_cost_above_1hr"),
		CacheRead:    num("cache_read_input_token_cost"),
	}
	for _, t := range tierLabels {
		suffix := "_above_" + t.label + "_tokens"
		tier := Tier{
			AboveInputTokens: t.above,
			Input:            num("input_cost_per_token" + suffix),
			Output:           num("output_cost_per_token" + suffix),
			CacheWrite:       num("cache_creation_input_token_cost" + suffix),
			CacheWrite1h:     num("cache_creation_input_token_cost_above_1hr" + suffix),
			CacheRead:        num("cache_read_input_token_cost" + suffix),
		}
		if tier.Input != nil || tier.Output != nil || tier.CacheWrite != nil || tier.CacheWrite1h != nil || tier.CacheRead != nil {
			rate.Tiers = append(rate.Tiers, tier)
		}
	}
	return rate, true
}
