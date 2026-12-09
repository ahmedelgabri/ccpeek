// Package model holds the shell-history export formats shared by
// `ccpeek export commands`. The v1 data model that used to live here was
// retired with the v1 engine; the canonical model is internal/canon.
package model

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// CommandEntry represents a shell command extracted from a session.
type CommandEntry struct {
	Command   string `json:"command"`
	Timestamp string `json:"timestamp"`
}

// ValidateCommandFormat validates a shell-history export format.
func ValidateCommandFormat(format string) error {
	switch format {
	case "plain", "bash", "zsh", "fish":
		return nil
	default:
		return fmt.Errorf("unsupported format %q: use plain, bash, zsh, or fish", format)
	}
}

// WriteCommand writes a single command in the given shell history format.
func WriteCommand(w io.Writer, cmd CommandEntry, format string) error {
	if err := ValidateCommandFormat(format); err != nil {
		return err
	}

	switch format {
	case "zsh":
		ts := parseTimestampUnix(cmd.Timestamp)
		_, err := fmt.Fprintf(w, ": %d:0;%s\n", ts, escapeZshMultiline(cmd.Command))
		return err
	case "fish":
		ts := parseTimestampUnix(cmd.Timestamp)
		_, err := fmt.Fprintf(w, "- cmd: %s\n  when: %s\n", escapeFishCommand(cmd.Command), strconv.FormatInt(ts, 10))
		return err
	default: // "plain" or "bash"
		_, err := fmt.Fprintf(w, "%s\n", cmd.Command)
		return err
	}
}

// escapeFishCommand renders a command the way fish's own history writer
// does: fish stores one entry as a two-line YAML-ish record, so a raw
// newline inside `- cmd: ` ends the entry and turns the rest of the
// command into a syntactically broken record — every later entry in the
// file is then dropped by fish's reader too, so one multiline command
// could cost a whole appended export.
//
// Fish escapes exactly two characters (history.cpp's YAML escaping):
// backslash doubles, and a newline becomes the two characters \n. The
// order matters — doubling backslashes first keeps a literal `\n` in the
// command (backslash + n) distinct from the escape a real newline
// produces.
func escapeFishCommand(s string) string {
	if !strings.ContainsAny(s, "\\\n") {
		return s
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, "\n", `\n`)
}

// escapeZshMultiline formats a command for zsh's EXTENDED_HISTORY file.
// Zsh's savehistfile/readhistline escapes embedded newlines with a single
// trailing backslash (`\<LF>`). A command ending with a literal backslash
// gets a trailing space so zsh does not treat the entry's terminating
// newline as a continuation into the next history record.
func escapeZshMultiline(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "")
	if strings.Contains(s, "\n") {
		s = strings.ReplaceAll(s, "\n", "\\\n")
	}
	if strings.HasSuffix(s, `\`) {
		s += " "
	}
	return s
}

func parseTimestampUnix(ts string) int64 {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z"} {
		if t, err := time.Parse(layout, ts); err == nil {
			return t.Unix()
		}
	}
	return 0
}
