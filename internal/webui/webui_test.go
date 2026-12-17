package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// TestMissingUIServesExplanation: the API-only variant (plain go build,
// no withui tag) must say so instead of serving a blank page.
func TestMissingUIServesExplanation(t *testing.T) {
	h := handlerFrom(fstest.MapFS{
		".gitkeep": &fstest.MapFile{},
	}, "/")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 501 {
		t.Errorf("status = %d, want 501", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "API-only ccpeek build variant") {
		t.Errorf("body does not explain the missing UI: %q", rec.Body.String())
	}
}

// TestBuiltUIServesIndexWithFallback: with a built SPA, assets serve
// directly and client routes fall back to index.html.
func TestBuiltUIServesIndexWithFallback(t *testing.T) {
	h := handlerFrom(fstest.MapFS{
		"index.html":  &fstest.MapFile{Data: []byte("<html>app</html>")},
		"assets/x.js": &fstest.MapFile{Data: []byte("js")},
	}, "/")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/sessions/claude-code/abc", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "app") {
		t.Errorf("client route = %d %q, want index fallback", rec.Code, rec.Body.String())
	}
	// The SPA renders transcripts, tool output and HTML reports from
	// agents: the policy must keep scripts first-party and the page
	// unframeable, whatever else it allows.
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "object-src 'none'", "frame-ancestors 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy %q lacks %q", csp, want)
		}
	}
	if strings.Contains(csp, "'unsafe-eval'") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Errorf("Content-Security-Policy %q allows script eval or inline scripts", csp)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Error("nosniff or no-referrer header missing")
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/sessions/claude-code/abc", nil)
	h.ServeHTTP(rec, req)
	if req.URL.Path != "/sessions/claude-code/abc" {
		t.Errorf("handler mutated caller request path to %q", req.URL.Path)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/assets/x.js", nil))
	if rec.Code != 200 || rec.Body.String() != "js" {
		t.Errorf("asset = %d %q", rec.Code, rec.Body.String())
	}

	// Overall overview preloads its three API reads, while ?week=... (Hourly) skips them.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if links := rec.Header().Values("Link"); len(links) != 3 {
		t.Errorf("GET / Link headers = %v, want 3 preloads", links)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/?week=latest", nil))
	if links := rec.Header().Values("Link"); len(links) != 0 {
		t.Errorf("GET /?week=latest Link headers = %v, want none", links)
	}

	// Hashed assets receive immutable caching, ETag/304, and cached gzip when accepted.
	bigAsset := strings.Repeat("console.log('ccpeek');\n", 64)
	h2 := handlerFrom(fstest.MapFS{
		"index.html":        &fstest.MapFile{Data: []byte("<html>app</html>")},
		"assets/app-123.js": &fstest.MapFile{Data: []byte(bigAsset)},
	}, "/")
	req = httptest.NewRequest("GET", "/assets/app-123.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("gzipped asset = %d enc=%q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("Cache-Control = %q, want immutable", rec.Header().Get("Cache-Control"))
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag on hashed asset")
	}
	req304 := httptest.NewRequest("GET", "/assets/app-123.js", nil)
	req304.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, req304)
	if rec.Code != 304 {
		t.Errorf("If-None-Match status = %d, want 304", rec.Code)
	}
}
