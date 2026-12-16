package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/claude"
	"github.com/ahmedelgabri/ccpeek/internal/adapters/pi"
	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/ops"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
	"github.com/ahmedelgabri/ccpeek/internal/query"
)

func newHandler(t *testing.T) http.Handler {
	t.Helper()
	fixture := func(dir string) []string {
		p, err := filepath.Abs(filepath.Join("../../testdata/agents", dir))
		if err != nil {
			t.Fatal(err)
		}
		return []string{p}
	}
	return handlerFor(t, map[canon.AgentSlug][]string{
		claude.Slug: fixture("claude-code"),
		pi.Slug:     fixture("pi"),
	}, claude.New(), pi.New())
}

// handlerFor ingests the given agent roots, and nothing from the
// developer's machine, into a fresh store and serves it.
func handlerFor(t *testing.T, roots map[canon.AgentSlug][]string, adapters ...agent.Adapter) http.Handler {
	t.Helper()
	store, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	table, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.New(store, table, adapters...).Run(context.Background(), ingest.Options{
		ConfigRoots: roots,
		Getenv:      func(string) string { return "" },
		Home:        "/nonexistent",
	}); err != nil {
		t.Fatal(err)
	}
	return Handler(query.New(store, table), Deps{})
}

func get(t *testing.T, h http.Handler, path string) (int, ops.Envelope) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var env ops.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("GET %s: bad JSON: %v\n%s", path, err, rec.Body.String())
	}
	if env.Schema != ops.PayloadSchema {
		t.Errorf("GET %s: schema = %q", path, env.Schema)
	}
	return rec.Code, env
}

// TestHealthV1Import proves a failed legacy import stays visible on the
// health surface — and that handlers without the hook omit the field.
func TestHealthV1Import(t *testing.T) {
	store, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	table, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}

	h := Handler(query.New(store, table), Deps{Outcomes: func() (V1ImportStatus, BootstrapStatus) {
		return V1ImportStatus{State: "failed", Error: "reading v1 database: file is not a database"}, BootstrapStatus{}
	}})
	code, env := get(t, h, "/api/v1/health")
	if code != 200 {
		t.Fatalf("health = %d", code)
	}
	data, _ := env.Data.(map[string]any)
	v1, _ := data["v1Import"].(map[string]any)
	if v1 == nil {
		t.Fatalf("health payload lacks v1Import: %v", env.Data)
	}
	if v1["state"] != "failed" || v1["error"] != "reading v1 database: file is not a database" {
		t.Errorf("v1Import = %v", v1)
	}

	// Readiness holds at 503 while the import is failed — partial history
	// must not read as ready — with a status distinct from "indexing".
	code, env = get(t, h, "/api/v1/ready")
	if code != http.StatusServiceUnavailable {
		t.Errorf("ready with failed import = %d, want 503", code)
	}
	if d, _ := env.Data.(map[string]any); d["status"] != "v1-import-failed" {
		t.Errorf("ready status = %v, want v1-import-failed", env.Data)
	}

	hOK := Handler(query.New(store, table), Deps{Outcomes: func() (V1ImportStatus, BootstrapStatus) {
		return V1ImportStatus{State: "success", ImportedAt: "2026-07-22T00:00:00Z"}, BootstrapStatus{}
	}})
	if code, _ := get(t, hOK, "/api/v1/ready"); code != 200 {
		t.Errorf("ready with successful import = %d, want 200", code)
	}

	// A failed bootstrap holds readiness with its own status — a client
	// waiting on "indexing" would otherwise wait on progress that is not
	// coming until a restart retries the pass. Health carries the detail.
	notReady := func() bool { return false }
	hBoot := Handler(query.New(store, table), Deps{
		Ready: notReady,
		Outcomes: func() (V1ImportStatus, BootstrapStatus) {
			return V1ImportStatus{}, BootstrapStatus{State: "failed", Error: "ingest: disk full"}
		},
	})
	code, env = get(t, hBoot, "/api/v1/ready")
	if code != http.StatusServiceUnavailable {
		t.Errorf("ready with failed bootstrap = %d, want 503", code)
	}
	if d, _ := env.Data.(map[string]any); d["status"] != "index-failed" || d["error"] != "ingest: disk full" {
		t.Errorf("ready status = %v, want index-failed with the recorded error", env.Data)
	}
	_, env = get(t, hBoot, "/api/v1/health")
	dataBoot, _ := env.Data.(map[string]any)
	boot, _ := dataBoot["bootstrap"].(map[string]any)
	if boot == nil || boot["state"] != "failed" {
		t.Errorf("health payload lacks the bootstrap failure: %v", env.Data)
	}

	// While a pass is genuinely running (no failure recorded), the
	// readiness detail stays "indexing".
	hRun := Handler(query.New(store, table), Deps{
		Ready: notReady,
		Outcomes: func() (V1ImportStatus, BootstrapStatus) {
			return V1ImportStatus{}, BootstrapStatus{}
		},
	})
	code, env = get(t, hRun, "/api/v1/ready")
	if code != http.StatusServiceUnavailable {
		t.Errorf("ready while indexing = %d, want 503", code)
	}
	if d, _ := env.Data.(map[string]any); d["status"] != "indexing" {
		t.Errorf("ready status = %v, want indexing", env.Data)
	}

	h2 := Handler(query.New(store, table), Deps{})
	_, env2 := get(t, h2, "/api/v1/health")
	data2, _ := env2.Data.(map[string]any)
	if _, ok := data2["v1Import"]; ok {
		t.Errorf("v1Import present without a hook: %v", env2.Data)
	}
	if code, _ := get(t, h2, "/api/v1/ready"); code != 200 {
		t.Errorf("ready without a hook = %d, want 200", code)
	}
}

func TestEndpoints(t *testing.T) {
	h := newHandler(t)

	if code, _ := get(t, h, "/api/v1/health"); code != 200 {
		t.Errorf("health = %d", code)
	}

	code, env := get(t, h, "/api/v1/sessions?agent=claude-code")
	if code != 200 {
		t.Fatalf("sessions = %d", code)
	}
	sessions, ok := env.Data.([]any)
	if !ok || len(sessions) != 3 {
		t.Fatalf("sessions data = %T len %d, want 3", env.Data, len(sessions))
	}

	code, env = get(t, h, "/api/v1/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111")
	if code != 200 {
		t.Fatalf("session = %d (%s)", code, env.Error)
	}
	detail, _ := env.Data.(map[string]any)
	if detail["title"] != "Add rate limiting to the login endpoint" {
		t.Errorf("session title = %v", detail["title"])
	}
	if detail["costUSD"] == nil {
		t.Error("session missing costUSD")
	}

	code, _ = get(t, h, "/api/v1/sessions/claude-code/nope")
	if code != 404 {
		t.Errorf("missing session = %d, want 404", code)
	}

	// Tool list rows never carry diff excerpts; the per-call detail does.
	code, env = get(t, h, "/api/v1/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111/tools")
	if code != 200 {
		t.Fatalf("tools = %d (%s)", code, env.Error)
	}
	toolRows, _ := env.Data.([]any)
	if len(toolRows) == 0 {
		t.Fatal("tools list empty")
	}
	for _, r := range toolRows {
		row := r.(map[string]any)
		if _, has := row["old"]; has {
			t.Errorf("list row carries old excerpt: %v", row)
		}
		if _, has := row["new"]; has {
			t.Errorf("list row carries new excerpt: %v", row)
		}
	}
	code, env = get(t, h, "/api/v1/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111/tools/1")
	if code != 200 {
		t.Fatalf("tool detail = %d (%s)", code, env.Error)
	}
	toolDetail, _ := env.Data.(map[string]any)
	if toolDetail["kind"] == "file_edit" && toolDetail["old"] == nil && toolDetail["new"] == nil {
		t.Errorf("edit detail lacks excerpts: %v", toolDetail)
	}
	if code, _ = get(t, h, "/api/v1/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111/tools/abc"); code != 400 {
		t.Errorf("malformed tool seq = %d, want 400", code)
	}
	if code, _ = get(t, h, "/api/v1/sessions/claude-code/11111111-aaaa-bbbb-cccc-111111111111/tools/999"); code != 404 {
		t.Errorf("unknown tool seq = %d, want 404", code)
	}

	code, env = get(t, h, "/api/v1/sessions/pi/9f8e7d6c-1111-2222-3333-444455556666/transcript?limit=3")
	if code != 200 {
		t.Fatalf("transcript = %d", code)
	}
	if msgs, _ := env.Data.([]any); len(msgs) != 3 {
		t.Errorf("transcript entries = %d, want 3 (limit)", len(msgs))
	}

	code, env = get(t, h, "/api/v1/usage?group=model")
	if code != 200 {
		t.Fatalf("usage = %d", code)
	}
	if rows, _ := env.Data.([]any); len(rows) == 0 {
		t.Error("usage empty")
	}

	code, _ = get(t, h, "/api/v1/usage?group=bogus")
	if code != 400 {
		t.Errorf("bogus group = %d, want 400", code)
	}

	code, env = get(t, h, "/api/v1/search?query=rate+limiting&limit=5")
	if code != 200 {
		t.Fatalf("search = %d", code)
	}
	if hits, _ := env.Data.([]any); len(hits) == 0 {
		t.Error("search empty")
	}
}

// TestArtifactRawIsSandboxed: the raw endpoint serves agent-produced
// (untrusted) bytes — HTML must carry a CSP sandbox so a DIRECT
// navigation cannot run scripts with the app origin, and nothing may be
// MIME-sniffed into something executable.
func TestArtifactRawIsSandboxed(t *testing.T) {
	h := newHandler(t)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/artifacts/claude-code/plan/rate-limit-plan.md/raw", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("raw plan = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("plan content-type = %q, want text/plain", ct)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("raw response missing nosniff")
	}

	// The HTML kind must be sandboxed. The fixture corpus ships a usage
	// report; assert the header contract on it.
	req = httptest.NewRequest(http.MethodGet,
		"/api/v1/artifacts/claude-code/usage_report/report.html/raw", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("raw usage report = %d", rec.Code)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'" {
		t.Errorf("usage report CSP = %q, want network-restricted static sandbox", csp)
	}
	if corp := rec.Header().Get("Cross-Origin-Resource-Policy"); corp != "same-origin" {
		t.Errorf("usage report CORP = %q, want same-origin", corp)
	}
}

// Thinking and images were in every stored payload but never reached a
// reader. Thinking is opt-in (token budget); images are listed on the entry
// and served as bytes with a fixed raster type — an SVG an agent saw must
// never be served as a document from the app's own origin.
func TestTranscriptThinkingAndImages(t *testing.T) {
	const (
		sessionID = "44444444-aaaa-bbbb-cccc-444444444444"
		png       = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	)
	root := t.TempDir()
	dir := filepath.Join(root, "projects", "-w")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"user","sessionId":"` + sessionID + `","uuid":"u1","timestamp":"2026-10-01T10:00:00Z","message":{"role":"user","content":[` +
		`{"type":"text","text":"what is this?"},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + png + `"}},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/svg+xml","data":"PHN2Zy8+"}}]}}` + "\n" +
		`{"type":"assistant","sessionId":"` + sessionID + `","uuid":"a1","timestamp":"2026-10-01T10:00:01Z","message":{"id":"m1","role":"assistant","content":[` +
		`{"type":"thinking","thinking":"It is a single pixel.","signature":"s"},{"type":"text","text":"A pixel."}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, sessionID+".jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	h := handlerFor(t, map[canon.AgentSlug][]string{claude.Slug: {root}}, claude.New())
	base := "/api/v1/sessions/claude-code/" + sessionID + "/transcript"

	transcript := func(path string) []query.TranscriptMessage {
		t.Helper()
		code, env := get(t, h, path)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, code, env.Error)
		}
		raw, _ := json.Marshal(env.Data)
		var msgs []query.TranscriptMessage
		if err := json.Unmarshal(raw, &msgs); err != nil {
			t.Fatal(err)
		}
		return msgs
	}
	if msgs := transcript(base); msgs[1].Thinking != "" || len(msgs[0].Images) != 2 {
		t.Errorf("default transcript: thinking=%q images=%v, want no thinking and both images listed", msgs[1].Thinking, msgs[0].Images)
	}
	if msgs := transcript(base + "?thinking=true"); msgs[1].Thinking != "It is a single pixel." {
		t.Errorf("thinking = %q", msgs[1].Thinking)
	}

	fetch := func(index string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, base+"/0/images/"+index, nil))
		return rec
	}
	rec := fetch("0")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.HasPrefix(rec.Body.Bytes(), []byte("\x89PNG")) {
		t.Errorf("png: code=%d type=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Bytes()[:min(8, rec.Body.Len())])
	}
	if rec := fetch("1"); rec.Code != http.StatusNotFound {
		t.Errorf("svg served with %d, want 404", rec.Code)
	}

	// Mixed assistant reply (thinking + text): timeline.parts text items must carry rendered HTML.
	msgs := transcript(base + "?thinking=true&timeline=true")
	if len(msgs) < 2 || msgs[1].Timeline == nil || len(msgs[1].Timeline.Parts) != 2 {
		t.Fatalf("expected 2 timeline parts on mixed reply: %+v", msgs)
	}
	textPart := msgs[1].Timeline.Parts[1]
	if textPart.Type != "text" || !strings.Contains(textPart.HTML, "<p>A pixel.</p>") {
		t.Errorf("timeline text part missing rendered HTML: %+v", textPart)
	}
}
