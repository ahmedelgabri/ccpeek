package cmd

import (
	"context"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/tui"
)

var tuiCmd = &cobra.Command{
	Use:   "tui",
	Short: "Live terminal view of agent sessions, transcripts and cost",
	Long: `A live terminal view over the same archive as the web UI: active
sessions, the selected session's transcript as it grows, and a cost
meter. It indexes in the background unless another ccpeek process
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
	defer eng.Close()
	watchOpts, err := ingestOptions(cmd)
	if err != nil {
		return err
	}
	var index indexState
	watchOpts.OnPass = index.pass

	program = tea.NewProgram(tui.New(ctx, eng.query), tea.WithAltScreen(), tea.WithContext(ctx))
	// fsnotify and the watch loop warn through the log package.
	log.SetOutput(statusWriter(status))
	defer log.SetOutput(cmd.ErrOrStderr())

	var indexing sync.WaitGroup
	defer func() {
		cancel()
		indexing.Wait()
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

type statusWriter func(string, ...any)

func (w statusWriter) Write(p []byte) (int, error) {
	w("%s", p)
	return len(p), nil
}

func init() {
	rootCmd.AddCommand(tuiCmd)
}
