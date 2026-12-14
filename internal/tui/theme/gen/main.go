// Command gen writes the TUI palette from the web UI's styles.css:
//
//	go run ./gen <styles.css> <chartTokens.json> <output.go>
package main

import (
	"fmt"
	"os"

	"github.com/ahmedelgabri/ccpeek/internal/tui/theme/cssvars"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: gen <styles.css> <chartTokens.json> <output.go>")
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
	charts, err := os.ReadFile(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	out, err := cssvars.Render("theme", "ui/src/styles.css and chartTokens.json", tokens, charts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(os.Args[3], out, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
