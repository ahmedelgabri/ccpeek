package tui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"

	"github.com/ahmedelgabri/ccpeek/internal/tui/kitty"
)

// ChartImageID is the Kitty image id of the cost chart. One id for the
// life of the TUI: re-uploading under it replaces the pixels in place.
const ChartImageID uint32 = 0xcc0001

var (
	barColor   = color.RGBA{0x4a, 0x9e, 0xff, 0xff}
	todayColor = color.RGBA{0x3f, 0xd0, 0x8a, 0xff}
)

// kittyCharts draws the chart as an image. Axis labels stay text: they
// stay sharp, and the image needs no font.
type kittyCharts struct {
	cellW, cellH int
	// The last chart: View runs on every update, but encoding a PNG only
	// makes sense when the data or the size changed.
	lastKey, lastOut string
}

// NewKittyCharts returns a chart renderer for a terminal with Kitty
// graphics, given one cell's size in pixels.
func NewKittyCharts(cellW, cellH int) chartRenderer {
	return &kittyCharts{cellW: cellW, cellH: cellH}
}

func (k *kittyCharts) Bars(values []float64, labels []string, w, h int) string {
	if len(values) == 0 || h < 2 {
		return ""
	}
	// The same column grid as the text bars, so labels line up the same.
	colW := max(1, min(w, kitty.MaxCells)/len(values))
	cols := colW * len(values)
	rows := min(h-1, kitty.MaxCells)
	key := fmt.Sprint(values, cols, rows)
	if key == k.lastKey {
		return k.lastOut
	}
	img, err := rasterBars(values, colW*k.cellW, cols*k.cellW, rows*k.cellH)
	if err != nil {
		return textCharts{}.Bars(values, labels, w, h)
	}
	lines := kitty.Placeholders(ChartImageID, cols, rows)
	// The upload rides at the start of the first line: zero-width, and
	// re-sent only when that line changes, which is exactly when the
	// pixels do.
	lines[0] = kitty.Upload(ChartImageID, img, cols, rows) + lines[0]
	out := strings.Join(lines, "\n") + "\n" + axisLabels(labels, colW, cols)
	k.lastKey, k.lastOut = key, out
	return out
}

// rasterBars draws one bar per value, scaled to the largest, on a
// transparent background; the newest (today's) bar gets its own colour.
func rasterBars(values []float64, colPx, width, height int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	top := 0.0
	for _, v := range values {
		top = max(top, v)
	}
	gap := max(1, colPx/5)
	for i, v := range values {
		if top <= 0 || v <= 0 {
			continue
		}
		barH := max(1, int(v/top*float64(height)))
		fill := barColor
		if i == len(values)-1 {
			fill = todayColor
		}
		for x := i * colPx; x < (i+1)*colPx-gap; x++ {
			for y := height - barH; y < height; y++ {
				img.SetRGBA(x, y, fill)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
