package cmd

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"

	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/tui"
	"github.com/ahmedelgabri/ccpeek/internal/tui/charts"
	"github.com/ahmedelgabri/ccpeek/internal/tui/kitty"
)

var tuiCmd = &cobra.Command{
	Use:   "tui",
	Short: "Live terminal view of the web UI's pages (experimental)",
	Long: `Experimental: the keys, layout and graphics may change between
releases.

A live terminal view over the same archive as the web UI, with the same
pages: overview, sessions and their transcripts as they grow, usage,
insights, commands, artifacts, scan and compare. It indexes in the background unless another ccpeek process
(serve --watch, mcp, another tui) already does; then it follows that
process's changes.`,
	RunE: runTUI,
}

func runTUI(cmd *cobra.Command, _ []string) error {
	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()

	// The program owns the terminal: everything that would print goes to
	// the status line instead, through status.
	var program *tea.Program
	var programMu sync.Mutex
	status := func(format string, a ...any) {
		line := strings.TrimSpace(fmt.Sprintf(format, a...))
		programMu.Lock()
		p := program
		programMu.Unlock()
		if p != nil && line != "" {
			p.Send(tui.StatusMsg(line))
		}
	}
	var lastProgress time.Time
	eng, bootstrap, err := openEngineDeferred(ctx, cmd, indexNow(), io.Discard, func(o *ingest.Options) {
		o.Progress = func(p ingest.Progress) {
			if time.Since(lastProgress) < 500*time.Millisecond {
				return
			}
			lastProgress = time.Now()
			status("indexing %s: %d checked, %d changed", p.Agent, p.Seen, p.Changed)
		}
	})
	if err != nil {
		return err
	}
	// abandoned is set when quitting leaves background work running; the
	// store then stays open for the process exit to release (see below).
	abandoned := false
	defer func() {
		if !abandoned {
			eng.Close()
		}
	}()
	watchOpts, err := ingestOptions(cmd)
	if err != nil {
		return err
	}
	var index indexState
	watchOpts.OnPass = index.pass

	model := tui.New(ctx, eng.query)
	// Both questions go to the terminal BEFORE the program takes over its
	// input: the background picks the palette's light or dark values, and
	// Kitty support picks images or text charts.
	lipgloss.HasDarkBackground()
	if kitty.Detect(os.Stdin, os.Stdout) {
		cellW, cellH := kitty.CellSize(os.Stdout)
		canvas := charts.New(true, cellW, cellH)
		model = model.WithCanvas(canvas)
		defer func() {
			for _, id := range canvas.IDs() {
				os.Stdout.WriteString(kitty.Delete(id))
			}
		}()
	}
	program = tea.NewProgram(model, tea.WithAltScreen(), tea.WithContext(ctx))
	// fsnotify and the watch loop warn through the log package.
	log.SetOutput(statusWriter(status))
	defer log.SetOutput(cmd.ErrOrStderr())

	var indexing sync.WaitGroup
	defer func() {
		cancel()
		done := make(chan struct{})
		go func() {
			indexing.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(quitGrace):
			// Quitting must not wait for background work: a secret scan
			// notices cancellation only between messages, and one regex
			// pass over a large message runs for seconds. Every unit of
			// that work commits in its own transaction, and an
			// interrupted scan is redone on the next start, so exiting now
			// is a crash the archive is built to survive. Closing the
			// store under the work would only make it log errors.
			abandoned = true
		}
	}()
	indexing.Add(2)
	go func() {
		defer indexing.Done()
		liveIndex(ctx, eng, bootstrap, watchOpts, 0, &index, status)
	}()
	go func() {
		defer indexing.Done()
		if err := tui.Follow(ctx, eng.query, program.Send); err != nil && ctx.Err() == nil {
			status("WARNING: live updates stopped: %v", err)
		}
	}()

	_, err = program.Run()
	if ctx.Err() != nil && err != nil {
		return nil // interrupted
	}
	return err
}

// quitGrace is how long quitting waits for background work to stop
// cleanly before leaving it to the process exit.
const quitGrace = 200 * time.Millisecond

type statusWriter func(string, ...any)

func (w statusWriter) Write(p []byte) (int, error) {
	w("%s", p)
	return len(p), nil
}

func init() {
	rootCmd.AddCommand(tuiCmd)
}
