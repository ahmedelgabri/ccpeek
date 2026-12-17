package secrets

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// unescapeJSONText extracts every string inside a JSON value as unescaped
// `key: value` lines, skipping signed/encrypted thinking blobs and binary
// image/document payloads. Returns ("", false) when raw is empty or not JSON.
//
// This uses a direct single-pass JSON scanner writing straight into a
// strings.Builder rather than decoding into map[string]any trees, avoiding
// reflection, map allocations, and key sorting on every message and artifact.
func unescapeJSONText(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	sc := jsonTextScanner{s: raw}
	sc.b.Grow(min(len(raw), 4096))
	sc.skipWS()
	if sc.pos >= len(sc.s) {
		return "", false
	}
	if !sc.parseValue("", "", 0) {
		return "", false
	}
	sc.skipWS()
	if sc.pos != len(sc.s) {
		return "", false
	}
	return sc.b.String(), true
}

const maxJSONScanDepth = 512

type jsonTextScanner struct {
	s       string
	pos     int
	b       strings.Builder
	scratch []byte
}

func (sc *jsonTextScanner) skipWS() {
	for sc.pos < len(sc.s) {
		switch sc.s[sc.pos] {
		case ' ', '\t', '\n', '\r':
			sc.pos++
		default:
			return
		}
	}
}

func (sc *jsonTextScanner) writeLine(key, val string) {
	if val == "" {
		return
	}
	if key != "" {
		sc.b.WriteString(key)
		sc.b.WriteString(": ")
	}
	sc.b.WriteString(stripMedia(val))
	sc.b.WriteByte('\n')
}

func (sc *jsonTextScanner) parseValue(key, blockType string, depth int) bool {
	if depth > maxJSONScanDepth || sc.pos >= len(sc.s) {
		return false
	}
	switch sc.s[sc.pos] {
	case '{':
		return sc.parseObject(blockType, depth+1)
	case '[':
		return sc.parseArray(key, blockType, depth+1)
	case '"':
		s, ok := sc.parseString()
		if !ok {
			return false
		}
		sc.writeLine(key, s)
		return true
	case 't':
		if strings.HasPrefix(sc.s[sc.pos:], "true") {
			sc.pos += 4
			return true
		}
		return false
	case 'f':
		if strings.HasPrefix(sc.s[sc.pos:], "false") {
			sc.pos += 5
			return true
		}
		return false
	case 'n':
		if strings.HasPrefix(sc.s[sc.pos:], "null") {
			sc.pos += 4
			return true
		}
		return false
	default:
		return sc.parseNumber()
	}
}

func (sc *jsonTextScanner) parseObject(parentBlockType string, depth int) bool {
	sc.pos++ // skip '{'
	sc.skipWS()
	if sc.pos >= len(sc.s) {
		return false
	}
	if sc.s[sc.pos] == '}' {
		sc.pos++
		return true
	}

	bt := parentBlockType
	isMediaObj := bt == "base64" || bt == "image" || bt == "document"

	type deferredField struct {
		key, val string
	}
	var deferred []deferredField

	for {
		sc.skipWS()
		if sc.pos >= len(sc.s) || sc.s[sc.pos] != '"' {
			return false
		}
		k, ok := sc.parseString()
		if !ok {
			return false
		}
		sc.skipWS()
		if sc.pos >= len(sc.s) || sc.s[sc.pos] != ':' {
			return false
		}
		sc.pos++
		sc.skipWS()
		if sc.pos >= len(sc.s) {
			return false
		}

		if (k == "media_type" || k == "mimeType") && !strings.HasPrefix(sc.s[sc.pos:], "null") {
			isMediaObj = true
		}

		if sc.s[sc.pos] == '"' {
			val, ok := sc.parseString()
			if !ok {
				return false
			}
			if k == "type" && val != "" {
				bt = val
				if bt == "base64" || bt == "image" || bt == "document" {
					isMediaObj = true
				}
			}
			switch k {
			case "signature", "thinkingSignature", "encrypted_content":
				deferred = append(deferred, deferredField{key: k, val: val})
			case "data":
				if len(val) >= 256 {
					deferred = append(deferred, deferredField{key: k, val: val})
				} else {
					sc.writeLine(k, val)
				}
			default:
				sc.writeLine(k, val)
			}
		} else {
			if !sc.parseValue(k, bt, depth) {
				return false
			}
		}

		sc.skipWS()
		if sc.pos >= len(sc.s) {
			return false
		}
		if sc.s[sc.pos] == ',' {
			sc.pos++
			continue
		}
		if sc.s[sc.pos] == '}' {
			sc.pos++
			for _, df := range deferred {
				if isOpaqueFieldStr(df.key, bt, isMediaObj, df.val) {
					continue
				}
				sc.writeLine(df.key, df.val)
			}
			return true
		}
		return false
	}
}

func (sc *jsonTextScanner) parseArray(key, blockType string, depth int) bool {
	sc.pos++ // skip '['
	sc.skipWS()
	if sc.pos >= len(sc.s) {
		return false
	}
	if sc.s[sc.pos] == ']' {
		sc.pos++
		return true
	}
	for {
		sc.skipWS()
		if !sc.parseValue(key, blockType, depth) {
			return false
		}
		sc.skipWS()
		if sc.pos >= len(sc.s) {
			return false
		}
		if sc.s[sc.pos] == ',' {
			sc.pos++
			continue
		}
		if sc.s[sc.pos] == ']' {
			sc.pos++
			return true
		}
		return false
	}
}

func (sc *jsonTextScanner) parseString() (string, bool) {
	if sc.pos >= len(sc.s) || sc.s[sc.pos] != '"' {
		return "", false
	}
	sc.pos++
	start := sc.pos
	// Fast path: scan for closing quote without escapes.
	for sc.pos < len(sc.s) {
		c := sc.s[sc.pos]
		if c == '"' {
			val := sc.s[start:sc.pos]
			sc.pos++
			return val, true
		}
		if c == '\\' {
			break
		}
		if c < 0x20 {
			return "", false
		}
		sc.pos++
	}
	if sc.pos >= len(sc.s) {
		return "", false
	}

	// Slow path: string contains escape sequences.
	buf := sc.scratch[:0]
	buf = append(buf, sc.s[start:sc.pos]...)
	for sc.pos < len(sc.s) {
		c := sc.s[sc.pos]
		if c == '"' {
			sc.pos++
			sc.scratch = buf[:0]
			return string(buf), true
		}
		if c < 0x20 {
			return "", false
		}
		if c != '\\' {
			segStart := sc.pos
			sc.pos++
			for sc.pos < len(sc.s) {
				b := sc.s[sc.pos]
				if b == '"' || b == '\\' || b < 0x20 {
					break
				}
				sc.pos++
			}
			buf = append(buf, sc.s[segStart:sc.pos]...)
			continue
		}
		sc.pos++ // skip '\'
		if sc.pos >= len(sc.s) {
			return "", false
		}
		switch sc.s[sc.pos] {
		case '"', '\\', '/':
			buf = append(buf, sc.s[sc.pos])
			sc.pos++
		case 'b':
			buf = append(buf, '\b')
			sc.pos++
		case 'f':
			buf = append(buf, '\f')
			sc.pos++
		case 'n':
			buf = append(buf, '\n')
			sc.pos++
		case 'r':
			buf = append(buf, '\r')
			sc.pos++
		case 't':
			buf = append(buf, '\t')
			sc.pos++
		case 'u':
			sc.pos++
			r1, ok := sc.parseHex4()
			if !ok {
				return "", false
			}
			if utf16.IsSurrogate(r1) && sc.pos+6 <= len(sc.s) && sc.s[sc.pos] == '\\' && sc.s[sc.pos+1] == 'u' {
				saved := sc.pos
				sc.pos += 2
				r2, ok2 := sc.parseHex4()
				if ok2 {
					dec := utf16.DecodeRune(r1, r2)
					if dec != utf8.RuneError {
						buf = utf8.AppendRune(buf, dec)
						continue
					}
				}
				sc.pos = saved
			}
			buf = utf8.AppendRune(buf, r1)
		default:
			return "", false
		}
	}
	return "", false
}

func (sc *jsonTextScanner) parseHex4() (rune, bool) {
	if sc.pos+4 > len(sc.s) {
		return 0, false
	}
	var r rune
	for i := 0; i < 4; i++ {
		c := sc.s[sc.pos+i]
		r <<= 4
		switch {
		case c >= '0' && c <= '9':
			r |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			r |= rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			r |= rune(c-'A') + 10
		default:
			return 0, false
		}
	}
	sc.pos += 4
	return r, true
}

func (sc *jsonTextScanner) parseNumber() bool {
	if sc.pos >= len(sc.s) {
		return false
	}
	if sc.s[sc.pos] == '-' {
		sc.pos++
		if sc.pos >= len(sc.s) {
			return false
		}
	}
	if sc.s[sc.pos] == '0' {
		sc.pos++
	} else if sc.s[sc.pos] >= '1' && sc.s[sc.pos] <= '9' {
		sc.pos++
		for sc.pos < len(sc.s) && sc.s[sc.pos] >= '0' && sc.s[sc.pos] <= '9' {
			sc.pos++
		}
	} else {
		return false
	}
	if sc.pos < len(sc.s) && sc.s[sc.pos] == '.' {
		sc.pos++
		if sc.pos >= len(sc.s) || sc.s[sc.pos] < '0' || sc.s[sc.pos] > '9' {
			return false
		}
		for sc.pos < len(sc.s) && sc.s[sc.pos] >= '0' && sc.s[sc.pos] <= '9' {
			sc.pos++
		}
	}
	if sc.pos < len(sc.s) && (sc.s[sc.pos] == 'e' || sc.s[sc.pos] == 'E') {
		sc.pos++
		if sc.pos < len(sc.s) && (sc.s[sc.pos] == '+' || sc.s[sc.pos] == '-') {
			sc.pos++
		}
		if sc.pos >= len(sc.s) || sc.s[sc.pos] < '0' || sc.s[sc.pos] > '9' {
			return false
		}
		for sc.pos < len(sc.s) && sc.s[sc.pos] >= '0' && sc.s[sc.pos] <= '9' {
			sc.pos++
		}
	}
	return true
}

// messageText is the one text the detector reads for a message: every
// string in its stored JSON, unescaped, as `key: value` lines, plus its
// extracted text when the JSON does not already hold it.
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
// blocks with "\n", while unescapeJSONText prefixes each block with "text: ",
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

func isOpaqueFieldStr(key, blockType string, isMediaObj bool, s string) bool {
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
