package secrets

import (
	"encoding/json"
	"sort"
	"strings"
)

// opaqueKeys hold signed or encrypted blobs (Claude and Pi thinking
// signatures, Codex encrypted reasoning), never text a person or a tool
// wrote. Scanning them only produced false positives.
var opaqueKeys = map[string]bool{
	"signature":         true,
	"thinkingSignature": true,
	"encrypted_content": true,
}

// messageText is the one text the detector reads for a message: every
// string in its stored JSON, unescaped, as `key: value` lines, plus its
// extracted text when the JSON does not already hold it.
//
// Scanning the raw JSON, the extracted text and the tool rows separately
// read each message about three times, and still missed and doubled
// findings. Escaped JSON hides line breaks and quotes that rules such as
// generic-api-key look for; only the raw JSON held full Claude tool
// results (tool rows keep a 400-byte excerpt); and a secret inside that
// excerpt was reported at two messages. One unescaped text per message
// fixes all three. Keeping the key next to each value keeps the
// `key: value` shape those rules match on.
func messageText(content, text string) string {
	var v any
	dec := json.NewDecoder(strings.NewReader(content))
	dec.UseNumber()
	if content == "" || dec.Decode(&v) != nil {
		// Not JSON: scan it as stored, without media.
		return joinText(stripMedia(content), text)
	}
	var b strings.Builder
	writeStrings(&b, "", v)
	out := b.String()
	if text != "" && !strings.Contains(out, text) {
		out = joinText(out, stripMedia(text))
	}
	return out
}

func joinText(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n" + b
}

// writeStrings writes every string under v as a `key: value` line, in a
// stable order. Array elements take the key of their array.
func writeStrings(b *strings.Builder, key string, v any) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			writeStrings(b, k, x[k])
		}
	case []any:
		for _, item := range x {
			writeStrings(b, key, item)
		}
	case string:
		if opaqueKeys[key] || x == "" {
			return
		}
		if key == "data" && len(x) >= 256 && isBase64(x) {
			return // an image or document payload
		}
		if key != "" {
			b.WriteString(key)
			b.WriteString(": ")
		}
		b.WriteString(stripMedia(x))
		b.WriteByte('\n')
	}
}

func isBase64(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '=') {
			return false
		}
	}
	return true
}
