package kitty

import "os"

// CellSize is unknown on Windows; callers fall back to a typical size.
func CellSize(*os.File) (w, h int) { return 0, 0 }
