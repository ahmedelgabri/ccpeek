package secrets

import (
	"encoding/json"
	"io"
	"sort"
	"strings"
)

// unescapeJSONText extracts every string inside a JSON value as unescaped
// `key: value` lines, skipping signed/encrypted thinking blobs and binary
// image/document payloads. Returns ("", false) when raw is empty or not JSON.
func unescapeJSONText(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return "", false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return "", false
	}
	var b strings.Builder
	writeStrings(&b, "", v, "")
	return b.String(), true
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
	out, ok := unescapeJSONText(content)
	if !ok {
		// Not JSON: scan it as stored, without media.
		return joinText(stripMedia(content), text)
	}
	if text != "" && !textCoveredBy(out, text) {
		out = joinText(out, stripMedia(text))
	}
	return out
}

// textCoveredBy reports whether every non-empty line of extracted text is
// already present in the unescaped JSON output. Multi-block messages join
// blocks with "\n", while writeStrings prefixes each block with "text: ",
// so a single strings.Contains(out, text) fails whenever a message has two
// or more blocks.
func textCoveredBy(out, text string) bool {
	if strings.Contains(out, text) {
		return true
	}
	// Index every line of out (and its value after "key: ") once so checking
	// multi-block extracted text stays O(len(out) + len(text)).
	lines := make(map[string]struct{}, strings.Count(out, "\n")+1)
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		lines[line] = struct{}{}
		if _, val, ok := strings.Cut(line, ": "); ok {
			lines[val] = struct{}{}
		}
	}
	for line := range strings.SplitSeq(text, "\n") {
		if line == "" {
			continue
		}
		if _, ok := lines[line]; !ok {
			return false
		}
	}
	return true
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
// stable order. Array elements take the key of their array. blockType tracks
// the enclosing object's "type" so opaque-field skipping applies only to
// thinking/reasoning/media blocks rather than arbitrary tool arguments.
func writeStrings(b *strings.Builder, key string, v any, blockType string) {
	switch x := v.(type) {
	case map[string]any:
		bt, _ := x["type"].(string)
		if bt == "" {
			bt = blockType
		}
		isMediaObj := bt == "base64" || bt == "image" || bt == "document" ||
			x["media_type"] != nil || x["mimeType"] != nil
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if isOpaqueField(k, bt, isMediaObj, x[k]) {
				continue
			}
			writeStrings(b, k, x[k], bt)
		}
	case []any:
		for _, item := range x {
			writeStrings(b, key, item, blockType)
		}
	case string:
		if x == "" {
			return
		}
		if key != "" {
			b.WriteString(key)
			b.WriteString(": ")
		}
		b.WriteString(stripMedia(x))
		b.WriteByte('\n')
	}
}

func isOpaqueField(key, blockType string, isMediaObj bool, val any) bool {
	s, ok := val.(string)
	if !ok {
		return false
	}
	switch key {
	case "signature", "thinkingSignature":
		return blockType == "thinking" || blockType == "redacted_thinking" || key == "thinkingSignature"
	case "encrypted_content":
		return blockType == "reasoning" || blockType == ""
	case "data":
		return isMediaObj && len(s) >= 256 && isBase64(s)
	}
	return false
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
