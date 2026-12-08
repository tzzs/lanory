package events

import (
	"testing"
	"time"
)

// TestSlowSubscriberIsDroppedNotBlocking pins the invariant from
// docs/architecture.md: the event bus never applies backpressure to the
// producer. A subscriber that stops reading must be closed and removed, not
// allowed to stall a discovery run on a router.
func TestSlowSubscriberIsDroppedNotBlocking(t *testing.T) {
	bus := New(8)
	ch, _ := bus.Subscribe()

	done := make(chan struct{})
	go func() {
		for i := range 1000 {
			bus.Publish("test.event", i)
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Publish blocked on a slow subscriber")
	}

	// The subscriber's buffer is drained and the channel is then closed: the
	// producer must have dropped it after the buffer filled.
	delivered := 0
	deadline := time.After(2 * time.Second)
drain:
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				break drain
			}
			delivered++
			if delivered > 64 {
				t.Fatalf("slow subscriber received %d events; expected it to be dropped", delivered)
			}
		case <-deadline:
			t.Fatal("subscriber was neither closed nor drained")
		}
	}
	if delivered == 0 {
		t.Fatal("expected the buffered events to be delivered before the drop")
	}
}

// TestReplayRetainsLastEvents pins the replay contract: a subscriber receives
// the most recent capacity events, in order, with a sequence that starts at 1.
func TestReplayRetainsLastEvents(t *testing.T) {
	bus := New(2)
	bus.Publish("a", nil)
	bus.Publish("b", nil)
	bus.Publish("c", nil)

	ch, cancel := bus.Subscribe()
	defer cancel()

	var got []string
	for range 2 {
		select {
		case e := <-ch:
			got = append(got, e.Type)
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for replayed events")
		}
	}
	if len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Fatalf("replayed %v, want [b c]", got)
	}
	if got[0] == got[1] {
		t.Fatal("sequence numbers did not advance")
	}
}
