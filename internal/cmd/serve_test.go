package cmd

import (
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func stubAPI() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("api payload"))
	})
}

// The Host guard has to sit in front of the assembled layout, not inside
// the API mux — the SPA and the legacy redirects are reachable from a
// rebound host too, and a redirect leaks the URL structure of the archive.
func TestServeHandlerRejectsNonLoopbackHost(t *testing.T) {
	h := buildServeHandler(stubAPI())

	paths := []string{
		"/api/v1/sessions",
		"/",
		"/sessions/claude-code/abc",
		"/projects/dir/11111111-aaaa-bbbb-cccc-111111111111/",
		"/v2/usage",
	}
	for _, p := range paths {
		req := httptest.NewRequest("GET", "http://evil.example"+p, nil)
		req.Host = "evil.example:3000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s from a rebound host = %d, want 403", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "api payload") {
			t.Errorf("%s reached the API from a rebound host", p)
		}
	}
}

// …and it must not get in the way of the real thing.
func TestServeHandlerAllowsLoopback(t *testing.T) {
	h := buildServeHandler(stubAPI())

	for _, host := range []string{"127.0.0.1:3000", "localhost:3000", "[::1]:3000"} {
		req := httptest.NewRequest("GET", "http://x/api/v1/sessions", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "api payload" {
			t.Errorf("Host %q = %d %q, want 200 api payload", host, rec.Code, rec.Body.String())
		}
	}

	// Legacy redirects still work from loopback.
	req := httptest.NewRequest("GET", "http://x/projects/dir/session-id/", nil)
	req.Host = "127.0.0.1:3000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("legacy redirect = %d, want 301", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/sessions/claude-code/session-id" {
		t.Errorf("Location = %q", got)
	}
}

func TestLegacyRedirectsBlockOpenRedirect(t *testing.T) {
	h := buildServeHandler(stubAPI())
	for _, p := range []string{"/v2/%5cevil.com", `/v2/\evil.com`, "/v2//evil.com"} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:3000"+p, nil)
		req.Host = "127.0.0.1:3000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		loc := rec.Header().Get("Location")
		if strings.HasPrefix(loc, "//") || strings.HasPrefix(loc, `/\`) || strings.Contains(loc, "://") {
			t.Errorf("%s redirected to %q", p, loc)
		}
	}
}

func TestGzipMiddlewareCompressesJSONAndSkipsSSE(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: ping\ndata: {}\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hello":"world"}`))
	})
	h := gzipMiddleware(inner)

	req := httptest.NewRequest("GET", "http://127.0.0.1:3000/api/v1/stats", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	body, err := io.ReadAll(gr)
	gr.Close()
	if err != nil || string(body) != `{"hello":"world"}` {
		t.Fatalf("decoded = %q err=%v", string(body), err)
	}

	sseReq := httptest.NewRequest("GET", "http://127.0.0.1:3000/api/v1/events", nil)
	sseReq.Header.Set("Accept-Encoding", "gzip")
	sseRec := httptest.NewRecorder()
	h.ServeHTTP(sseRec, sseReq)
	if got := sseRec.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("SSE Content-Encoding = %q, want empty", got)
	}

	// Empty-body status must not emit a 20-byte gzip stream or Content-Encoding.
	emptyH := gzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/sessions")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	emptyReq := httptest.NewRequest("POST", "http://127.0.0.1:3000/legacy", nil)
	emptyReq.Header.Set("Accept-Encoding", "gzip")
	emptyRec := httptest.NewRecorder()
	emptyH.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusMovedPermanently {
		t.Errorf("empty status = %d, want 301", emptyRec.Code)
	}
	if got := emptyRec.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("empty Content-Encoding = %q, want empty", got)
	}
	if emptyRec.Body.Len() != 0 {
		t.Errorf("empty body len = %d, want 0", emptyRec.Body.Len())
	}

	// 1xx informational status must pass through without suppressing final status.
	var codes []int
	hintRec := &codeCaptureWriter{ResponseWriter: httptest.NewRecorder(), codes: &codes}
	hintH := gzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	hintReq := httptest.NewRequest("GET", "http://127.0.0.1:3000/api/v1/stats", nil)
	hintReq.Header.Set("Accept-Encoding", "gzip")
	hintH.ServeHTTP(hintRec, hintReq)
	if len(codes) != 2 || codes[0] != http.StatusEarlyHints || codes[1] != http.StatusCreated {
		t.Errorf("1xx+final codes = %v, want [103 201]", codes)
	}
	if got := hintRec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Errorf("1xx+final Content-Encoding = %q, want gzip", got)
	}

	// gzip;q=0 explicitly declines gzip encoding.
	q0Req := httptest.NewRequest("GET", "http://127.0.0.1:3000/api/v1/stats", nil)
	q0Req.Header.Set("Accept-Encoding", "gzip;q=0, identity")
	q0Rec := httptest.NewRecorder()
	h.ServeHTTP(q0Rec, q0Req)
	if got := q0Rec.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("q=0 Content-Encoding = %q, want empty", got)
	}
}

type codeCaptureWriter struct {
	http.ResponseWriter
	codes *[]int
}

func (c *codeCaptureWriter) WriteHeader(code int) {
	*c.codes = append(*c.codes, code)
	if code >= 200 {
		c.ResponseWriter.WriteHeader(code)
	}
}

// The listener is bound before anything observable depends on the server
// being up. --open used to launch the browser on the line before
// ListenAndServe, so a fast browser could hit connection refused on the
// tab ccpeek had just opened; binding first also surfaces "address
// already in use" before a window appears.
func TestListenBindsBeforeServing(t *testing.T) {
	ctx := context.Background()

	ln, err := listen(ctx, "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// The port is reachable the moment listen returns, before serve runs:
	// a connection is accepted by the kernel backlog.
	conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("the bound port refused a connection before serve: %v", err)
	}
	conn.Close()

	// A second bind of the same address fails — the error a user gets
	// before, not after, a browser window opens.
	if dup, err := listen(ctx, ln.Addr().String()); err == nil {
		dup.Close()
		t.Error("binding an in-use address succeeded; the conflict would surface later")
	}
}

// serve takes the already-bound listener and shuts down with the context.
func TestServeUsesTheGivenListenerAndShutsDown(t *testing.T) {
	ln, err := listen(context.Background(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, stubAPI()) }()

	// The handler answers on the address we bound.
	var res *http.Response
	for range 50 {
		res, err = http.Get("http://" + addr + "/api/v1/sessions")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		cancel()
		t.Fatalf("serve never answered on %s: %v", addr, err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "api payload" {
		t.Errorf("body = %q", body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve returned %v, want nil on graceful shutdown", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("serve did not shut down with the context")
	}
}
