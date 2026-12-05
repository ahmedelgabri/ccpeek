package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/query"
)

// Broadcaster fans THIS process's status changes (readiness, bootstrap
// outcome, index progress) out to SSE subscribers. Archive data changes
// do not go through it: they come from the change feed, which also sees
// writes from other ccpeek processes (docs/design.md, Live updates).
type Broadcaster struct {
	mu   sync.Mutex
	subs map[chan struct{}]bool
}

// NewBroadcaster builds an empty broadcaster.
func NewBroadcaster() *Broadcaster {
	return &Broadcaster{subs: make(map[chan struct{}]bool)}
}

// Notify tells every subscriber that the server status changed.
func (b *Broadcaster) Notify() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- struct{}{}:
		default: // already pending: status events carry no payload to lose
		}
	}
}

func (b *Broadcaster) subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	b.subs[ch] = true
	b.mu.Unlock()
	return ch
}

func (b *Broadcaster) unsubscribe(ch chan struct{}) {
	b.mu.Lock()
	delete(b.subs, ch)
	b.mu.Unlock()
}

// sseRetryMs is the reconnect delay the stream asks EventSource to use.
// A stream ends on purpose when the archive opens (below), so the
// reconnect should be quick.
const sseRetryMs = 1000

// events serves /api/v1/events as Server-Sent Events:
//
//	hello    {"last":N}             stream is live; N is the starting cursor
//	changes  {"changes":[…],"last":N}  the change feed, id: N
//	reset    {"last":N}             changes were missed: refetch everything
//	status   {}                     server status changed: refetch health
//
// Every feed event carries `id: N`, so EventSource resumes with
// Last-Event-ID after a reconnect and misses nothing.
func (h *handlers) events(w http.ResponseWriter, r *http.Request) {
	if h.svc == nil && h.deps.Events == nil {
		http.Error(w, "live updates unavailable", http.StatusNotImplemented)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var status chan struct{}
	if h.deps.Events != nil {
		status = h.deps.Events.subscribe()
		defer h.deps.Events.unsubscribe(status)
	}

	var batches chan query.Feed
	followErr := make(chan error, 1)
	var cursor int64
	if h.svc != nil {
		head, err := h.svc.FeedHead(ctx)
		if err != nil {
			writeError(w, err)
			return
		}
		cursor = head
		if id, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); err == nil && id >= 0 {
			cursor = id
		}
		batches = make(chan query.Feed)
		go func() {
			followErr <- h.svc.Follow(ctx, cursor, func(f query.Feed) error {
				select {
				case batches <- f:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
		}()
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	fmt.Fprintf(w, "event: hello\nretry: %d\ndata: {\"last\":%d}\n\n", sseRetryMs, cursor)
	flusher.Flush()

	keepalive := time.NewTicker(30 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-followErr:
			// Following failed (or the archive closed): end the stream. The
			// client reconnects with Last-Event-ID and resumes.
			return
		case f := <-batches:
			writeFeedEvent(w, f)
			flusher.Flush()
		case <-status:
			fmt.Fprint(w, "event: status\ndata: {}\n\n")
			flusher.Flush()
			if h.svc == nil {
				// This stream started before the archive opened, so it has no
				// feed to follow. Status changes are when the archive becomes
				// usable: end the stream, and the reconnect lands on the
				// handler that has it. The reset makes the client refetch what
				// it showed while the archive was opening.
				fmt.Fprint(w, "event: reset\ndata: {}\n\n")
				flusher.Flush()
				return
			}
		case <-keepalive.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func writeFeedEvent(w http.ResponseWriter, f query.Feed) {
	if f.Reset {
		fmt.Fprintf(w, "id: %d\nevent: reset\ndata: {\"last\":%d}\n\n", f.Last, f.Last)
		return
	}
	body, err := json.Marshal(struct {
		Changes []query.FeedChange `json:"changes"`
		Last    int64              `json:"last"`
	}{f.Changes, f.Last})
	if err != nil {
		return
	}
	fmt.Fprintf(w, "id: %d\nevent: changes\ndata: %s\n\n", f.Last, body)
}
