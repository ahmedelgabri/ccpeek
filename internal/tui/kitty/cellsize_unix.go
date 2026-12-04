//go:build !windows

package kitty

import (
	"os"

	"golang.org/x/sys/unix"
)

// CellSize returns one cell's size in pixels, or 0,0 when the terminal
// does not report it.
func CellSize(out *os.File) (w, h int) {
	ws, err := unix.IoctlGetWinsize(int(out.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 {
		return 0, 0
	}
	return int(ws.Xpixel) / int(ws.Col), int(ws.Ypixel) / int(ws.Row)
}
