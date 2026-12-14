package theme

import (
	"bytes"
	"image/color"
	"os"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme/cssvars"
)

// TestPaletteMatchesTheWebUI fails when ui/src/styles.css changed and
// palette_gen.go was not regenerated (go generate ./internal/tui/theme).
func TestPaletteMatchesTheWebUI(t *testing.T) {
	css, err := os.ReadFile("../../../ui/src/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	charts, err := os.ReadFile("../../../ui/src/chartTokens.json")
	if err != nil {
		t.Fatal(err)
	}
	want, err := cssvars.Render("theme", "ui/src/styles.css and chartTokens.json", cssvars.Parse(css), charts)
	if err != nil {
		t.Fatal(err)
	}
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

// TestToolColoursCoverEveryKind: every canonical tool kind but "other"
// has its own colour token in the palette, as on the web UI. The kinds
// are canon's names; the web UI's chart token keys are the same.
func TestToolColoursCoverEveryKind(t *testing.T) {
	kinds := []canon.ToolKind{
		canon.ToolShell, canon.ToolFileRead, canon.ToolFileWrite, canon.ToolFileEdit,
		canon.ToolSearch, canon.ToolDiscovery, canon.ToolSubagent, canon.ToolWeb, canon.ToolScript,
	}
	for _, kind := range kinds {
		token := Tool(string(kind))
		if token == "ink-faint" {
			t.Errorf("tool kind %q has no colour", kind)
		} else if _, ok := tokens[token]; !ok {
			t.Errorf("tool kind %q maps to %q, which the palette lacks", kind, token)
		}
	}
}
