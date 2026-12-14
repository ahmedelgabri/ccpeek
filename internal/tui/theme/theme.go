// Package theme is the web UI's palette for the TUI. The colours are
// generated from ui/src/styles.css (palette_gen.go), so both front ends
// draw with the same tokens.
package theme

//go:generate go run ./gen ../../../ui/src/styles.css palette_gen.go

import (
	"fmt"
	"image/color"
	"math"

	"github.com/charmbracelet/lipgloss"
)

// C returns a token as a lipgloss colour that follows the terminal's
// background, the way the web UI follows the system theme.
func C(name string) lipgloss.TerminalColor {
	v, ok := tokens[name]
	if !ok {
		return lipgloss.NoColor{}
	}
	return lipgloss.AdaptiveColor{Light: v[0], Dark: v[1]}
}

// RGB returns a token's value for the terminal's background, for drawing
// images.
func RGB(name string) color.RGBA {
	v, ok := tokens[name]
	if !ok {
		return color.RGBA{0x80, 0x80, 0x80, 0xff}
	}
	if lipgloss.HasDarkBackground() {
		return hex(v[1])
	}
	return hex(v[0])
}

// Agent is the token name of an agent's colour.
func Agent(slug string) string {
	switch slug {
	case "claude-code":
		return "agent-claude"
	case "pi", "codex", "opencode", "cursor", "antigravity":
		return "agent-" + slug
	}
	return "ink-faint"
}

// toolTokens is ui/src/ui.tsx's TOOL_COLOR: canonical tool kind → token.
var toolTokens = map[string]string{
	"prompt": "assistant", "reply": "accent",
	"shell":      "tool-shell",
	"file_edit":  "tool-edit",
	"file_write": "tool-write",
	"file_read":  "tool-read",
	"search":     "tool-search",
	"discovery":  "tool-discovery",
	"web":        "tool-web",
	"subagent":   "tool-subagent",
	"script":     "tool-script",
}

// Tool is the token name of a canonical tool kind's colour.
func Tool(kind string) string {
	if t, ok := toolTokens[kind]; ok {
		return t
	}
	return "ink-faint"
}

// Mix blends a into b by t (0..1) in OKLab, as CSS color-mix(in oklab)
// does for the web heatmap's levels.
func Mix(a, b color.RGBA, t float64) color.RGBA {
	la, aa, ba := oklab(a)
	lb, ab, bb := oklab(b)
	return fromOklab(la*t+lb*(1-t), aa*t+ab*(1-t), ba*t+bb*(1-t))
}

// Hex formats a colour for lipgloss.
func Hex(c color.RGBA) lipgloss.Color {
	return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B))
}

func hex(s string) color.RGBA {
	var r, g, b uint8
	fmt.Sscanf(s, "#%02x%02x%02x", &r, &g, &b)
	return color.RGBA{r, g, b, 0xff}
}

func toLinear(c uint8) float64 {
	v := float64(c) / 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func fromLinear(v float64) uint8 {
	if v <= 0.0031308 {
		v *= 12.92
	} else {
		v = 1.055*math.Pow(v, 1/2.4) - 0.055
	}
	return uint8(math.Round(math.Max(0, math.Min(1, v)) * 255))
}

// oklab and fromOklab are Björn Ottosson's sRGB↔OKLab conversion.
func oklab(c color.RGBA) (float64, float64, float64) {
	r, g, b := toLinear(c.R), toLinear(c.G), toLinear(c.B)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s
}

func fromOklab(L, a, b float64) color.RGBA {
	l := math.Pow(L+0.3963377774*a+0.2158037573*b, 3)
	m := math.Pow(L-0.1055613458*a-0.0638541728*b, 3)
	s := math.Pow(L-0.0894841775*a-1.2914855480*b, 3)
	return color.RGBA{
		fromLinear(4.0767416621*l - 3.3077115913*m + 0.2309699292*s),
		fromLinear(-1.2684380046*l + 2.6097574011*m - 0.3413193965*s),
		fromLinear(-0.0041960863*l - 0.7034186147*m + 1.7076147010*s),
		0xff,
	}
}

// FgHex is a style whose foreground is a computed colour, such as a
// heatmap level.
func FgHex(c color.RGBA) lipgloss.Style { return lipgloss.NewStyle().Foreground(Hex(c)) }
