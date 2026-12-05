// Command gen refreshes the built-in pricing snapshot from LiteLLM:
//
//	go run ./internal/pricing/gen [-from upstream.json] <snapshot.json> <history.json>
//
// The previous snapshot is the merge base, so models LiteLLM retired keep
// their last rate (pricing.Build).
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

func main() {
	from := flag.String("from", "", "read LiteLLM's price list from this file instead of downloading it")
	flag.Parse()
	if flag.NArg() != 2 {
		fmt.Fprintln(os.Stderr, "usage: gen [-from upstream.json] <snapshot.json> <history.json>")
		os.Exit(2)
	}
	if err := run(*from, flag.Arg(0), flag.Arg(1)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(from, snapshotPath, historyPath string) error {
	var upstream []byte
	var err error
	if from != "" {
		upstream, err = os.ReadFile(from)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		upstream, err = pricing.Fetch(ctx, http.DefaultClient)
	}
	if err != nil {
		return err
	}
	previous, err := os.ReadFile(snapshotPath)
	if err != nil {
		return err
	}
	history, err := os.ReadFile(historyPath)
	if err != nil {
		return err
	}
	data, _, err := pricing.Build(upstream, history, time.Now(), previous)
	if err != nil {
		return err
	}
	table, err := pricing.Parse(data)
	if err != nil {
		return err
	}
	if err := os.WriteFile(snapshotPath, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s: %d models, %d bytes\n", snapshotPath, table.Len(), len(data))
	return nil
}
