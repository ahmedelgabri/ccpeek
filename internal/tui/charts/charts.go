// Package charts draws the TUI's charts in the web UI's colours: as Kitty
// graphics images where the terminal supports them, as text elsewhere.
//
// Every image is shown with Unicode placeholders, which are plain text
// cells. The uploads that give them pixels are collected here and written
// by the shell into the first screen line (Uploads), which is always on
// screen: a chart whose first row is scrolled away still gets its image,
// and the line only changes when an image does.
package charts

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/tui/kitty"
	"github.com/ahmedelgabri/ccpeek/internal/tui/theme"
	"github.com/ahmedelgabri/ccpeek/internal/tui/ui"
)

// Canvas draws charts and remembers their uploads.
type Canvas struct {
	kitty        bool
	cellW, cellH int
	uploads      map[uint32]string
	dirty        map[uint32]bool
	keys         map[uint32]string
}

// New returns a canvas. With kitty false every chart is text.
func New(kitty bool, cellW, cellH int) *Canvas {
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 8, 16
	}
	return &Canvas{
		kitty:   kitty,
		cellW:   cellW,
		cellH:   cellH,
		uploads: map[uint32]string{},
		dirty:   map[uint32]bool{},
		keys:    map[uint32]string{},
	}
}

// Images reports whether charts draw as images.
func (c *Canvas) Images() bool { return c.kitty }

// Uploads is every current image upload, for the first screen line.
func (c *Canvas) Uploads() string {
	ids := make([]uint32, 0, len(c.uploads))
	for id := range c.uploads {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(c.uploads[id])
	}
	return b.String()
}

// FlushUploads returns only the uploads created or updated since the last
// flush and clears the dirty set, preventing unchanged PNGs from being
// re-transmitted on every line-0 redraw.
func (c *Canvas) FlushUploads() string {
	if len(c.dirty) == 0 {
		return ""
	}
	ids := make([]uint32, 0, len(c.dirty))
	for id := range c.dirty {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(c.uploads[id])
	}
	clear(c.dirty)
	return b.String()
}

// IDs lists the images this canvas uploaded, to delete them on exit.
func (c *Canvas) IDs() []uint32 {
	ids := make([]uint32, 0, len(c.uploads))
	for id := range c.uploads {
		ids = append(ids, id)
	}
	return ids
}

// place returns the placeholder lines for image id, drawing it with draw
// only when key (the data and size it depends on) changed.
func (c *Canvas) place(id uint32, key string, cols, rows int, draw func(w, h int) *image.RGBA) []string {
	cols, rows = max(1, min(cols, kitty.MaxCells)), max(1, min(rows, kitty.MaxCells))
	if c.keys[id] != key {
		var buf bytes.Buffer
		if err := png.Encode(&buf, draw(cols*c.cellW, rows*c.cellH)); err == nil {
			c.uploads[id] = kitty.Upload(id, buf.Bytes(), cols, rows)
			c.dirty[id] = true
			c.keys[id] = key
		}
	}
	return kitty.Placeholders(id, cols, rows)
}

var (
	sparkLevels = []rune("▁▂▃▄▅▆▇█")
	areaLevels  = []rune(" ▁▂▃▄▅▆▇█")
)

// Sparkline draws values as a one-row line chart cols cells wide.
func (c *Canvas) Sparkline(id uint32, values []float64, cols int) string {
	if len(values) == 0 || cols <= 0 {
		return ""
	}
	top := 0.0
	for _, v := range values {
		top = max(top, v)
	}
	if c.kitty {
		key := fmt.Sprint("spark", values, cols, theme.RGB("accent"))
		return c.place(id, key, cols, 1, func(w, h int) *image.RGBA {
			return drawSparkline(values, top, w, h, theme.RGB("accent"))
		})[0]
	}
	var b strings.Builder
	for i := range cols {
		v := values[i*len(values)/cols]
		level := 0
		if top > 0 && v > 0 {
			level = max(0, min(len(sparkLevels)-1, int(v/top*float64(len(sparkLevels)-1)+0.5)))
		}
		b.WriteRune(sparkLevels[level])
	}
	return ui.Fg("accent").Render(b.String())
}

func drawSparkline(values []float64, top float64, w, h int, stroke color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	y := func(v float64) int {
		if top <= 0 {
			return h - 2
		}
		return 1 + int((1-v/top)*float64(h-3))
	}
	x := func(i int) int { return i * (w - 1) / max(1, len(values)-1) }
	for i := 1; i < len(values); i++ {
		line(img, x(i-1), y(values[i-1]), x(i), y(values[i]), stroke)
	}
	return img
}

// line draws a 2px-thick segment with Bresenham.
func line(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	dx, dy := abs(x1-x0), -abs(y1-y0)
	sx, sy := sign(x1-x0), sign(y1-y0)
	err := dx + dy
	for {
		img.SetRGBA(x0, y0, c)
		img.SetRGBA(x0, y0+1, c)
		if x0 == x1 && y0 == y1 {
			return
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func sign(v int) int {
	switch {
	case v < 0:
		return -1
	case v > 0:
		return 1
	}
	return 0
}

// Day is one day of activity, keyed by its UTC date.
type Day struct {
	Day      string // YYYY-MM-DD
	Sessions int
}

const weeks = 52

var months = []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// heatGrid lays the last 52 weeks out like the web UI's Heatmap: weeks
// as columns ending with this week, Sunday on top, future days empty
// (-1), and each day's level 0–4 on a square-root scale of the busiest.
func heatGrid(days []Day, today time.Time) (levels [weeks][7]int, monthAt map[int]string) {
	by := map[string]int{}
	top := 1
	for _, d := range days {
		by[d.Day] = d.Sessions
		top = max(top, d.Sessions)
	}
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	end := today.AddDate(0, 0, 6-int(today.Weekday()))
	monthAt = map[int]string{}
	lastMonth, lastLabel := -1, -10
	for w := range weeks {
		weekStart := end.AddDate(0, 0, -((weeks-1-w)*7 + 6))
		if m := int(weekStart.Month()); m != lastMonth {
			lastMonth = m
			if w-lastLabel >= 3 {
				monthAt[w] = months[m-1]
				lastLabel = w
			}
		}
		for dow := range 7 {
			t := weekStart.AddDate(0, 0, dow)
			if t.After(today) {
				levels[w][dow] = -1
				continue
			}
			n := by[t.Format("2006-01-02")]
			if n > 0 {
				levels[w][dow] = min(4, int(ceil(sqrt(float64(n)/float64(top))*4)))
			}
		}
	}
	return levels, monthAt
}

// heatFill is the web heatmap's FILL: surface-2 mixed toward accent.
func heatFill(level int) color.RGBA {
	return theme.Mix(theme.RGB("accent"), theme.RGB("surface-2"), float64(level)/4)
}

// Heatmap draws daily sessions for the last 52 weeks, width cells wide,
// with month labels above and Mon/Wed/Fri beside the rows.
func (c *Canvas) Heatmap(id uint32, days []Day, width int, today time.Time) string {
	levels, monthAt := heatGrid(days, today)
	const gutter = 4
	cellCols := 1
	if width-gutter >= weeks*2 {
		cellCols = 2 // a gap between weeks, like the web grid
	}
	gridW := weeks * cellCols
	header := []rune(strings.Repeat(" ", gutter+gridW))
	for w, label := range monthAt {
		copy(header[gutter+w*cellCols:], []rune(label))
	}
	lines := []string{ui.Faint(strings.TrimRight(string(header), " "))}
	dayLabel := map[int]string{1: "Mon", 3: "Wed", 5: "Fri"}
	if !c.kitty {
		for dow := range 7 {
			var b strings.Builder
			b.WriteString(ui.Faint(fmt.Sprintf("%-*s", gutter, dayLabel[dow])))
			for w := range weeks {
				cell := " "
				if l := levels[w][dow]; l >= 0 {
					cell = theme.FgHex(heatFill(l)).Render("■")
				}
				b.WriteString(cell)
				if cellCols == 2 {
					b.WriteByte(' ')
				}
			}
			lines = append(lines, b.String())
		}
		return strings.Join(lines, "\n")
	}
	// Image: 7 square cells per column, the rows the squares need.
	sq := float64(gridW*c.cellW) / weeks
	rows := int(ceil(7 * sq / float64(c.cellH)))
	key := fmt.Sprint("heat", levels, gridW, rows, theme.RGB("accent"))
	placeholders := c.place(id, key, gridW, rows, func(w, h int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		step := float64(w) / weeks
		gap := max(1, int(step/5))
		for wk := range weeks {
			for dow := range 7 {
				l := levels[wk][dow]
				if l < 0 {
					continue
				}
				x0, y0 := int(float64(wk)*step), int(float64(dow)*step)
				fill := heatFill(l)
				for x := x0; x < x0+int(step)-gap; x++ {
					for y := y0; y < y0+int(step)-gap && y < h; y++ {
						img.SetRGBA(x, y, fill)
					}
				}
			}
		}
		return img
	})
	for r, p := range placeholders {
		label := ""
		for dow, name := range dayLabel {
			if int((float64(dow)+0.5)*sq/float64(c.cellH)) == r {
				label = name
			}
		}
		lines = append(lines, ui.Faint(fmt.Sprintf("%-*s", gutter, label))+p)
	}
	return strings.Join(lines, "\n")
}

func sqrt(v float64) float64 { return math.Sqrt(v) }
func ceil(v float64) float64 { return math.Ceil(v) }

// Area draws values as a filled area chart cols×rows cells, scaled to the
// largest value, with marks (indexes into values) drawn as vertical lines
// in the warn colour — the context chart's compactions.
func (c *Canvas) Area(id uint32, values []float64, marks []int, cols, rows int) string {
	if len(values) == 0 || cols <= 0 || rows <= 0 {
		return ""
	}
	top := 0.0
	for _, v := range values {
		top = max(top, v)
	}
	// One value per column: the largest in its bucket, so peaks survive.
	col := make([]float64, cols)
	marked := make([]bool, cols)
	for i, v := range values {
		x := min(cols-1, i*cols/len(values))
		col[x] = max(col[x], v)
	}
	for _, i := range marks {
		if i >= 0 && i < len(values) {
			marked[min(cols-1, i*cols/len(values))] = true
		}
	}
	if c.kitty {
		accent, warn := theme.RGB("accent"), theme.RGB("warn")
		key := fmt.Sprint("area", values, marks, cols, rows, accent)
		return strings.Join(c.place(id, key, cols, rows, func(w, h int) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			fill := color.RGBA{accent.R, accent.G, accent.B, 0x55}
			y := func(v float64) int {
				if top <= 0 {
					return h - 1
				}
				return int((1 - v/top) * float64(h-2))
			}
			for x := range w {
				i := min(len(values)-1, x*len(values)/w)
				for yy := y(values[i]); yy < h; yy++ {
					img.SetRGBA(x, yy, fill)
				}
				if x > 0 {
					p := min(len(values)-1, (x-1)*len(values)/w)
					line(img, x-1, y(values[p]), x, y(values[i]), accent)
				}
			}
			for _, i := range marks {
				if i < 0 || i >= len(values) {
					continue
				}
				x := i * w / len(values)
				for yy := 0; yy < h; yy += 3 { // dashed, as on the web chart
					img.SetRGBA(x, yy, warn)
					img.SetRGBA(x, yy+1, warn)
				}
			}
			return img
		}), "\n")
	}
	var lines []string
	for r := rows - 1; r >= 0; r-- {
		var b strings.Builder
		for x := range cols {
			level := 0
			if top > 0 {
				level = min(8, max(0, int(col[x]/top*float64(rows*8))-r*8))
			}
			cell := string(areaLevels[level])
			token := "accent"
			if marked[x] {
				token = "warn"
				if level == 0 {
					cell = "┊"
				}
			}
			b.WriteString(ui.Fg(token).Render(cell))
		}
		lines = append(lines, b.String())
	}
	return strings.Join(lines, "\n")
}

// Series is one stacked layer of a StackedBars chart.
type Series struct {
	Name   string
	Token  string     // colour token; empty to use Color
	Color  color.RGBA // a computed colour, such as an effort level's shade
	Values []float64  // one per x position
}

func (s Series) rgb() color.RGBA {
	if s.Token != "" {
		return theme.RGB(s.Token)
	}
	return s.Color
}

// StackedBars draws one stacked bar per x position (summed into columns
// when there are more positions than columns), cols×rows cells.
func (c *Canvas) StackedBars(id uint32, series []Series, n, cols, rows int) string {
	if n <= 0 || cols <= 0 || rows <= 0 {
		return ""
	}
	cols = min(cols, max(n, 1)*4) // a bar is at most four cells wide
	// col[x][s] sums series s over the positions in column x.
	col := make([][]float64, cols)
	top := 0.0
	for x := range cols {
		col[x] = make([]float64, len(series))
		lo, hi := x*n/cols, max(x*n/cols+1, (x+1)*n/cols)
		total := 0.0
		for s, sr := range series {
			for i := lo; i < hi && i < len(sr.Values); i++ {
				col[x][s] += sr.Values[i]
			}
			total += col[x][s]
		}
		top = max(top, total)
	}
	if c.kitty {
		colors := make([]color.RGBA, len(series))
		for s, sr := range series {
			colors[s] = sr.rgb()
		}
		key := fmt.Sprint("stack", col, cols, rows, colors)
		return strings.Join(c.place(id, key, cols, rows, func(w, h int) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			step := float64(w) / float64(cols)
			gap := 0
			if step >= 4 {
				gap = max(1, int(step/6))
			}
			for x := range cols {
				y := h
				for s := range series {
					if top <= 0 || col[x][s] <= 0 {
						continue
					}
					bh := max(1, int(col[x][s]/top*float64(h)))
					for px := int(float64(x) * step); px < int(float64(x+1)*step)-gap; px++ {
						for py := max(0, y-bh); py < y; py++ {
							img.SetRGBA(px, py, colors[s])
						}
					}
					y -= bh
				}
			}
			return img
		}), "\n")
	}
	// Text: each cell takes the colour of the layer covering its middle.
	var lines []string
	for r := rows - 1; r >= 0; r-- {
		var b strings.Builder
		for x := range cols {
			mid := (float64(r) + 0.5) / float64(rows) * top
			acc, cell := 0.0, " "
			for s := range series {
				if top > 0 && col[x][s] > 0 && mid < acc+col[x][s] {
					cell = theme.FgHex(series[s].rgb()).Render("█")
					break
				}
				acc += col[x][s]
			}
			b.WriteString(cell)
		}
		lines = append(lines, b.String())
	}
	return strings.Join(lines, "\n")
}
