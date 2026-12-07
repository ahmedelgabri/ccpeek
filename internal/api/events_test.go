package api

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/query"
)

// sseEvent reads lines up to the next blank line and returns the event
// name and its data.
func sseEvent(t *testing.T, r *bufio.Scanner) (name, data string) {
	t.Helper()
	for r.Scan() {
		line := r.Text()
		switch {
		case line == "":
			if name != "" {
				return name, data
			}
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		}
	}
	t.Fatalf("stream ended: %v", r.Err())
	return "", ""
}

func TestEventsResumeFromLastEventID(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() }) // after the server: cleanups run last-in first-out
	for range 3 {
		if err := db.RecordChange(ctx, store.DB(), db.ChangeAggregates); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(Handler(query.New(store, nil), Deps{}))
	// A cleanup, not a defer: cleanups run last-in first-out, so every
	// stream's cancel (registered later) ends its handler before Close
	// waits for them.
	t.Cleanup(srv.Close)

	open := func(lastEventID string) *bufio.Scanner {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		t.Cleanup(cancel)
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/v1/events", nil)
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return bufio.NewScanner(res.Body)
	}

	// A reconnect replays what it missed.
	r := open("1")
	if name, data := sseEvent(t, r); name != "hello" || data != `{"last":1}` {
		t.Fatalf("first event = %s %s, want hello at the resumed cursor", name, data)
	}
	if name, data := sseEvent(t, r); name != "changes" || !strings.Contains(data, `"last":3`) || strings.Count(data, `"kind"`) != 2 {
		t.Fatalf("resumed event = %s %s, want the two missed changes", name, data)
	}

	// A new stream starts at the head and then carries new commits.
	r = open("")
	if name, data := sseEvent(t, r); name != "hello" || data != `{"last":3}` {
		t.Fatalf("first event = %s %s, want hello at the head", name, data)
	}
	if err := db.RecordChange(ctx, store.DB(), db.ChangeScan); err != nil {
		t.Fatal(err)
	}
	if name, data := sseEvent(t, r); name != "changes" || !strings.Contains(data, `"kind":"scan"`) {
		t.Fatalf("live event = %s %s, want the scan change", name, data)
	}

	// A cursor the feed no longer covers gets a reset, not a silent gap.
	if _, err := store.TrimChanges(ctx, 1); err != nil {
		t.Fatal(err)
	}
	r = open("1")
	sseEvent(t, r) // hello
	if name, data := sseEvent(t, r); name != "reset" || data != `{"last":4}` {
		t.Fatalf("event for a trimmed cursor = %s %s, want reset to 4", name, data)
	}
}

func TestBroadcasterNotifyReachesSubscribers(t *testing.T) {
	b := NewBroadcaster()
	ch := b.subscribe()
	defer b.unsubscribe(ch)
	b.Notify()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive notification")
	}
}

func TestBroadcasterDropsSlowSubscriber(t *testing.T) {
	b := NewBroadcaster()
	ch := b.subscribe()
	defer b.unsubscribe(ch)
	// Fill the status buffer, then notify again: the send must coalesce
	// rather than block ingest on a stalled consumer.
	for i := 0; i < cap(ch)+3; i++ {
		b.Notify()
	}
	if got := len(ch); got != cap(ch) {
		t.Fatalf("slow subscriber buffered %d messages, want cap %d", got, cap(ch))
	}
}
