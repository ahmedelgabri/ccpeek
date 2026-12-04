package kitty

import (
	"bytes"
	"os"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/muesli/cancelreader"
)

// detectTimeout bounds the wait for the terminal's answer. Every terminal
// answers the DA1 request that follows the query, so this only matters
// for one that answers nothing at all.
const detectTimeout = time.Second

// Detect asks the terminal whether it supports Kitty graphics, before the
// TUI takes over stdin. CCPEEK_GRAPHICS=kitty or =text skips the question.
//
// The query is followed by a DA1 request: a terminal that supports the
// protocol answers the query first, and one that does not answers only
// DA1, so no timeout is needed to say no.
func Detect(in, out *os.File) bool {
	switch os.Getenv("CCPEEK_GRAPHICS") {
	case "kitty":
		return true
	case "text":
		return false
	}
	if !term.IsTerminal(in.Fd()) || !term.IsTerminal(out.Fd()) {
		return false
	}
	state, err := term.MakeRaw(in.Fd())
	if err != nil {
		return false
	}
	defer term.Restore(in.Fd(), state)
	// A cancellable reader: a plain read left blocked after the timeout
	// would steal the TUI's first keystroke.
	r, err := cancelreader.NewReader(in)
	if err != nil {
		return false
	}
	defer r.Close()
	if _, err := out.WriteString(wrap("\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\") + "\x1b[c"); err != nil {
		return false
	}
	replies := make(chan []byte, 1)
	go func() {
		var got []byte
		buf := make([]byte, 256)
		for {
			n, err := r.Read(buf)
			got = append(got, buf[:n]...)
			if err != nil || answeredDA1(got) {
				replies <- got
				return
			}
		}
	}()
	select {
	case got := <-replies:
		return supported(got)
	case <-time.After(detectTimeout):
		r.Cancel()
		return supported(<-replies)
	}
}

// answeredDA1 reports whether the reply holds the DA1 answer, ESC [ ? … c.
func answeredDA1(b []byte) bool {
	i := bytes.Index(b, []byte("\x1b[?"))
	return i >= 0 && bytes.IndexByte(b[i:], 'c') >= 0
}

// supported reports whether the graphics query was answered OK before DA1.
func supported(b []byte) bool {
	ok := bytes.Index(b, []byte("\x1b_Gi=31;OK"))
	da := bytes.Index(b, []byte("\x1b[?"))
	return ok >= 0 && (da < 0 || ok < da)
}
