package theme

import (
	"bytes"
	"image/color"
	"os"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/tui/theme/cssvars"
)

// TestPaletteMatchesTheWebUI fails when ui/src/styles.css changed and
// palette_gen.go was not regenerated (go generate ./internal/tui/theme).
func TestPaletteMatchesTheWebUI(t *testing.T) {
	css, err := os.ReadFile("../../../ui/src/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	want := cssvars.Render("theme", "ui/src/styles.css", cssvars.Parse(css))
	got, err := os.ReadFile("palette_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("palette_gen.go is stale: run go generate ./internal/tui/theme")
	}
	for _, name := range []string{"surface-1", "edge", "ink", "ink-faint", "accent", "agent-claude", "tool-shell"} {
		if _, ok := tokens[name]; !ok {
			t.Errorf("token %q missing from the generated palette", name)
		}
	}
}

func TestMixMatchesItsEndpoints(t *testing.T) {
	a, b := color.RGBA{0x7a, 0xa2, 0xf7, 0xff}, color.RGBA{0x1a, 0x20, 0x30, 0xff}
	if got := Mix(a, b, 1); got != a {
		t.Errorf("Mix(a, b, 1) = %v, want a %v", got, a)
	}
	if got := Mix(a, b, 0); got != b {
		t.Errorf("Mix(a, b, 0) = %v, want b %v", got, b)
	}
}
