// Package webui embeds and serves the SPA (built from ui/ by
// `just ui`). The build output ships inside the binary via go:embed, so
// distribution stays a single binary. Since the
// v2.0 cutover the SPA mounts at /; /v2/ bookmarks redirect there.
//
// Two build variants exist, chosen by the `withui` build tag (see
// embed_withui.go / embed_apionly.go): the full product embeds the SPA
// and enforces its presence at COMPILE time; a plain `go build` /
// `go install` produces the explicitly API-only variant.
package webui

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Embedded reports whether this binary carries the built SPA — true
// only for the withui variant, whose compile-time embed guarantees the
// files exist.
func Embedded() bool {
	if !hasUI {
		return false
	}
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return false
	}
	_, err = fs.Stat(sub, "index.html")
	return err == nil
}

// Handler serves the SPA under the given URL prefix with history-routing
// fallback: paths that aren't embedded assets (client routes like
// /sessions/…) serve index.html and let the router take over. The
// API-only variant serves an explanation instead of a blank page.
func Handler(prefix string) http.Handler {
	if !Embedded() {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(missingUINotice))
		})
	}
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic("webui: dist not embedded: " + err.Error())
	}
	return handlerFrom(sub, prefix)
}

type cachedGzip struct {
	data        []byte
	contentType string
}

func isCompressibleAsset(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".js", ".mjs", ".css", ".html", ".svg", ".json", ".wasm", ".txt":
		return true
	default:
		return false
	}
}

func handlerFrom(sub fs.FS, prefix string) http.Handler {
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(missingUINotice))
		})
	}
	fileServer := http.FileServer(http.FS(sub))
	var gzCache sync.Map // asset path -> *cachedGzip

	serveGzip := func(w http.ResponseWriter, r *http.Request, name string) bool {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return false
		}
		if r.Header.Get("Range") != "" || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			return false
		}
		if !isCompressibleAsset(name) {
			return false
		}
		var entry *cachedGzip
		if v, ok := gzCache.Load(name); ok {
			entry = v.(*cachedGzip)
		} else {
			raw, err := fs.ReadFile(sub, name)
			if err != nil {
				return false
			}
			if len(raw) < 512 {
				gzCache.Store(name, (*cachedGzip)(nil))
				return false
			}
			var buf bytes.Buffer
			gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
			if err != nil {
				return false
			}
			_, _ = gz.Write(raw)
			if err := gz.Close(); err != nil {
				return false
			}
			ct := mime.TypeByExtension(filepath.Ext(name))
			if ct == "" {
				ct = http.DetectContentType(raw)
			}
			entry = &cachedGzip{data: buf.Bytes(), contentType: ct}
			gzCache.Store(name, entry)
		}
		if entry == nil {
			return false
		}
		w.Header().Set("Content-Type", entry.contentType)
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		w.Header().Set("Content-Length", strconv.Itoa(len(entry.data)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(entry.data)
		}
		return true
	}

	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 'wasm-unsafe-eval' lets the syntax highlighter (@pierre/highlights)
		// compile its bundled WebAssembly lexers; it permits no JS eval.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		path := strings.TrimPrefix(r.URL.Path, "/")
		// Start Overview's independent reads while the browser downloads the
		// app. The URLs must match OverviewPage's fetches, including query order.
		// Skip when ?week= is set because Overview switches to the Hourly view.
		if path == "" {
			if r.URL.Query().Get("week") == "" {
				w.Header().Add("Link", "</api/v1/stats>; rel=preload; as=fetch; crossorigin")
				w.Header().Add("Link", "</api/v1/sessions?limit=18&activity=true>; rel=preload; as=fetch; crossorigin")
				w.Header().Add("Link", "</api/v1/usage?group=project&limit=9>; rel=preload; as=fetch; crossorigin")
			}
		} else {
			if info, err := fs.Stat(sub, path); err == nil && !info.IsDir() {
				if strings.HasPrefix(path, "assets/") {
					// Vite embeds a content hash in every filename under assets/,
					// so browsers can cache them indefinitely and revalidate cleanly.
					etag := `"` + path + `"`
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					w.Header().Set("ETag", etag)
					if r.Header.Get("If-None-Match") == etag {
						w.WriteHeader(http.StatusNotModified)
						return
					}
				}
				if serveGzip(w, r, path) {
					return
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		if serveGzip(w, r, "index.html") {
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		fileServer.ServeHTTP(w, r2)
	})

	return http.StripPrefix(strings.TrimSuffix(prefix, "/"), fallback)
}

const missingUINotice = `This is the API-only ccpeek build variant (no embedded web UI).

The API under /api/v1 works normally; only the browser UI is missing.
Plain "go build" and "go install" produce this variant because they
cannot run the SPA build; the full product is compiled with the
"withui" build tag after building the UI.

To get the full UI, either:
  - install a released binary (Homebrew, Nix, or a GitHub release), or
  - build from a checkout with the UI included:  just build
`
