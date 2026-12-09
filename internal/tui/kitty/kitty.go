// Package kitty speaks the parts of the Kitty graphics protocol the TUI
// needs (https://sw.kovidgoyal.net/kitty/graphics-protocol/): detection,
// uploading an image as a virtual placement, and drawing it with Unicode
// placeholders.
//
// Placeholders are the point. A placeholder is an ordinary text cell
// (U+10EEEE plus two combining marks for row and column, coloured with the
// image id), so the image takes part in normal text layout: Bubble Tea
// diffs, scrolls and clips it like any other line. An image drawn at the
// cursor would fight the renderer instead.
package kitty

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
)

// placeholder is the protocol's placeholder character.
const placeholder = '\U0010EEEE'

// chunkSize is the protocol's limit on base64 bytes per escape.
const chunkSize = 4096

// MaxCells is the largest grid the diacritics table can address.
var MaxCells = len(diacritics)

// Upload returns the escapes that transmit a PNG as image id, placed
// virtually over cols×rows cells. Sending it again with the same id
// replaces the image in place: the placeholders on screen stay as they
// are and show the new pixels. q=2 suppresses the terminal's replies,
// which would otherwise arrive on stdin as keystrokes.
func Upload(id uint32, png []byte, cols, rows int) string {
	data := base64.StdEncoding.EncodeToString(png)
	var b strings.Builder
	first := true
	for len(data) > 0 {
		n := min(chunkSize, len(data))
		chunk := data[:n]
		data = data[n:]
		more := 0
		if len(data) > 0 {
			more = 1
		}
		var seq string
		if first {
			seq = fmt.Sprintf("\x1b_Ga=T,U=1,f=100,q=2,i=%d,c=%d,r=%d,m=%d;%s\x1b\\", id, cols, rows, more, chunk)
			first = false
		} else {
			seq = fmt.Sprintf("\x1b_Gm=%d;%s\x1b\\", more, chunk)
		}
		// Wrap each chunk individually so multi-chunk uploads stay within
		// tmux's per-DCS passthrough buffer limit.
		b.WriteString(wrap(seq))
	}
	return b.String()
}

// Delete returns the escape that frees image id and its placements.
func Delete(id uint32) string {
	return wrap(fmt.Sprintf("\x1b_Ga=d,d=I,q=2,i=%d\x1b\\", id))
}

// Placeholders returns rows lines of cols placeholder cells for image id.
// Every cell carries both its row and its column mark: terminals may infer
// a missing column from the previous cell, but not all of them do.
func Placeholders(id uint32, cols, rows int) []string {
	cols, rows = min(cols, MaxCells), min(rows, MaxCells)
	// The image id travels as the 24-bit foreground colour.
	fg := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", (id>>16)&0xff, (id>>8)&0xff, id&0xff)
	lines := make([]string, rows)
	for r := range rows {
		var b strings.Builder
		b.WriteString(fg)
		for c := range cols {
			b.WriteRune(placeholder)
			b.WriteRune(diacritics[r])
			b.WriteRune(diacritics[c])
		}
		b.WriteString("\x1b[39m")
		lines[r] = b.String()
	}
	return lines
}

// inTmux reports whether escapes must be wrapped for tmux to pass them on.
var inTmux = os.Getenv("TMUX") != ""

// wrap puts an escape in tmux's passthrough envelope when running under
// tmux (which also needs `set -g allow-passthrough on`). Placeholders need
// no wrapping: they are plain text, which tmux redraws itself.
func wrap(seq string) string {
	if !inTmux {
		return seq
	}
	var b bytes.Buffer
	b.WriteString("\x1bPtmux;")
	b.WriteString(strings.ReplaceAll(seq, "\x1b", "\x1b\x1b"))
	b.WriteString("\x1b\\")
	return b.String()
}
