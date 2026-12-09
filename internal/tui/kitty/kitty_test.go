package kitty

import (
	"bytes"
	"encoding/base64"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func TestUploadChunksAndRoundTrips(t *testing.T) {
	png := bytes.Repeat([]byte{0xAB, 0xCD, 0xEF}, 4000) // 16000 base64 bytes: 4 chunks
	out := Upload(7, png, 10, 3)
	chunks := regexp.MustCompile("\x1b_G([^;]*);([^\x1b]*)\x1b\\\\").FindAllStringSubmatch(out, -1)
	if len(chunks) != 4 {
		t.Fatalf("chunks = %d, want 4", len(chunks))
	}
	if chunks[0][1] != "a=T,U=1,f=100,q=2,i=7,c=10,r=3,m=1" {
		t.Errorf("first chunk keys = %q", chunks[0][1])
	}
	if chunks[1][1] != "m=1" || chunks[3][1] != "m=0" {
		t.Errorf("continuation keys = %q … %q, want m=1 … m=0", chunks[1][1], chunks[3][1])
	}
	var data strings.Builder
	for _, c := range chunks {
		if len(c[2]) > chunkSize {
			t.Errorf("chunk of %d bytes exceeds %d", len(c[2]), chunkSize)
		}
		data.WriteString(c[2])
	}
	got, err := base64.StdEncoding.DecodeString(data.String())
	if err != nil || !bytes.Equal(got, png) {
		t.Fatalf("payload does not round-trip (err %v)", err)
	}
}

// TestPlaceholdersAreOneCellEach: layout code (lipgloss, Bubble Tea)
// must see a placeholder line as exactly cols cells wide, and each cell
// must name its own row and column.
func TestPlaceholdersAreOneCellEach(t *testing.T) {
	lines := Placeholders(0x0a0b0c, 12, 3)
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 12 {
			t.Errorf("line %d is %d cells wide, want 12", i, w)
		}
	}
	if !strings.HasPrefix(lines[0], "\x1b[38;2;10;11;12m") {
		t.Errorf("image id is not the foreground colour: %q", lines[0][:20])
	}
	cell := string([]rune{placeholder, diacritics[2], diacritics[5]})
	if !strings.Contains(lines[2], cell) {
		t.Error("row 2 has no cell marked (row 2, column 5)")
	}
}

func TestSupportedNeedsOKBeforeDA1(t *testing.T) {
	cases := map[string]bool{
		"\x1b_Gi=31;OK\x1b\\\x1b[?62;22c":            true,
		"\x1b[?62;22c":                               false,
		"\x1b_Gi=31;ENOTSUPPORTED:no\x1b\\\x1b[?62c": false,
		"": false,
	}
	for reply, want := range cases {
		if got := supported([]byte(reply)); got != want {
			t.Errorf("supported(%q) = %v, want %v", reply, got, want)
		}
	}
}

func TestTmuxPassthroughDoublesEscapes(t *testing.T) {
	inTmux = true
	defer func() { inTmux = false }()
	got := Delete(9)
	want := "\x1bPtmux;\x1b\x1b_Ga=d,d=I,q=2,i=9\x1b\x1b\\\x1b\\"
	if got != want {
		t.Errorf("Delete under tmux = %q, want %q", got, want)
	}
	// Each 4096-byte APC chunk must get its own tmux DCS envelope so large
	// multi-chunk images stay within tmux's per-DCS buffer limit.
	png := bytes.Repeat([]byte{0xAB, 0xCD, 0xEF}, 4000) // 4 chunks
	up := Upload(7, png, 10, 3)
	if n := strings.Count(up, "\x1bPtmux;"); n != 4 {
		t.Errorf("tmux DCS envelopes = %d, want 4 (one per chunk)", n)
	}
}
