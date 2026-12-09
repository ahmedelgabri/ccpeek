package secrets

import (
	"regexp"
	"strings"
)

// Base64 media (images, PDFs) is pixels or binary: gitleaks cannot see a
// secret inside it, and running its rules over megabytes of random base64
// was most of a full scan's CPU (about 0.8 MB/s per core against 3 MB/s
// for text), for false positives only. The payload is cut out before
// detection. The text around it, line breaks included, stays, so finding
// line numbers do not move.
var (
	// Claude's image source and Pi's image block keep the payload under
	// "data".
	mediaData = regexp.MustCompile(`("data"\s*:\s*")[A-Za-z0-9+/=]{256,}"`)
	// Codex, OpenCode and tool results use data: URIs for binary media.
	// Restrict to binary media prefixes so text/plain data URIs are still scanned.
	mediaURI = regexp.MustCompile(`(data:(?:image|audio|video|font)/[\w.+-]+;base64,|data:application/(?:pdf|octet-stream);base64,)[A-Za-z0-9+/=]{64,}`)
)

// stripMedia returns s without base64 media payloads.
func stripMedia(s string) string {
	if strings.Contains(s, `"data"`) {
		s = mediaData.ReplaceAllString(s, `$1"`)
	}
	if strings.Contains(s, ";base64,") {
		s = mediaURI.ReplaceAllString(s, `$1`)
	}
	return s
}
