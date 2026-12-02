package api

import (
	"testing"
	"time"
)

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
	// Fill the buffer (capacity 4), then notify again: the send must drop
	// rather than block ingest on a stalled consumer.
	for i := 0; i < cap(ch)+3; i++ {
		b.Notify()
	}
	if got := len(ch); got != cap(ch) {
		t.Fatalf("slow subscriber buffered %d messages, want cap %d", got, cap(ch))
	}
}
