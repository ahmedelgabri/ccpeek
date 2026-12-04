// Command gen writes the TUI palette from the web UI's styles.css:
//
//	go run ./gen <styles.css> <output.go>
package main

import (
	"fmt"
	"os"

	"github.com/ahmedelgabri/ccpeek/internal/tui/theme/cssvars"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: gen <styles.css> <output.go>")
		os.Exit(2)
	}
	css, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tokens := cssvars.Parse(css)
	if len(tokens) == 0 {
		fmt.Fprintln(os.Stderr, "no --color-* light-dark() tokens found")
		os.Exit(1)
	}
	if err := os.WriteFile(os.Args[2], cssvars.Render("theme", "ui/src/styles.css", tokens), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
