package event

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestQueueNeverDrops(t *testing.T) {
	q := New[int]()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := q.Start(ctx)

	const n = 50000 // far exceeds any bounded channel cap
	// Producer: push n items as fast as possible from one goroutine, while the
	// consumer drains. With a bounded-drop channel this lost items once full.
	go func() {
		for i := 0; i < n; i++ {
			q.Push(i)
		}
	}()

	seen := make(map[int]bool, n)
	deadline := time.After(30 * time.Second)
	for count := 0; count < n; count++ {
		select {
		case m, ok := <-out:
			if !ok {
				t.Fatalf("channel closed after %d/%d items", count, n)
			}
			if seen[m] {
				t.Fatalf("duplicate item %d", m)
			}
			seen[m] = true
		case <-deadline:
			t.Fatalf("timeout after receiving %d/%d items (lost in flight)", count, n)
		}
	}
	for i := 0; i < n; i++ {
		if !seen[i] {
			t.Fatalf("item %d was lost", i)
		}
	}
}

func TestQueuePreservesOrder(t *testing.T) {
	q := New[int]()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := q.Start(ctx)

	const n = 1000
	go func() {
		for i := 0; i < n; i++ {
			q.Push(i)
		}
	}()

	prev := -1
	deadline := time.After(10 * time.Second)
	for count := 0; count < n; count++ {
		select {
		case m := <-out:
			if m != prev+1 {
				t.Fatalf("out of order at index %d: got %d, want %d", count, m, prev+1)
			}
			prev = m
		case <-deadline:
			t.Fatalf("timeout after %d items", count)
		}
	}
}

func TestQueueConcurrentProducersNoLoss(t *testing.T) {
	q := New[int]()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := q.Start(ctx)

	const producers = 8
	const perProducer = 5000
	var wg sync.WaitGroup
	wg.Add(producers)
	for p := 0; p < producers; p++ {
		go func(p int) {
			defer wg.Done()
			for i := 0; i < perProducer; i++ {
				q.Push(p*perProducer + i)
			}
		}(p)
	}

	total := producers * perProducer
	seen := make(map[int]bool, total)
	deadline := time.After(30 * time.Second)
	for count := 0; count < total; count++ {
		select {
		case m, ok := <-out:
			if !ok {
				t.Fatalf("closed after %d/%d", count, total)
			}
			if seen[m] {
				t.Fatalf("duplicate %d", m)
			}
			seen[m] = true
		case <-deadline:
			t.Fatalf("timeout after %d/%d (lost in flight)", count, total)
		}
	}
	for i := 0; i < total; i++ {
		if !seen[i] {
			t.Fatalf("item %d lost", i)
		}
	}
}

func TestQueueShutdownDrainsBestEffort(t *testing.T) {
	q := New[int]()
	ctx, cancel := context.WithCancel(context.Background())
	out := q.Start(ctx)

	for i := 0; i < 10; i++ {
		q.Push(i)
	}
	cancel()

	// Drain whatever is available; the channel must close.
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-out:
			if !ok {
				return // closed cleanly
			}
		case <-deadline:
			t.Fatalf("output channel did not close after shutdown")
		}
	}
}

// Idle is closed on a fresh queue, stays open from the first Push until the
// pump has handed everything pushed to the output channel, closes again once
// it has, and a later Push reopens it — so a consumer that waits on it is
// told exactly when the queue went quiet, never while an item is still in
// the buffer or mid-delivery.
func TestQueueIdleTracksDelivery(t *testing.T) {
	q := New[int]()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := q.Start(ctx)

	if !chanClosed(q.Idle()) {
		t.Fatal("a fresh queue is not idle")
	}
	// The consumer does not read: the output channel takes one item, so the
	// pump hands over the first and blocks on the second — mid-delivery,
	// with nothing left buffered, and the queue is still not idle.
	q.Push(1)
	q.Push(2)
	if chanClosed(q.Idle()) {
		t.Fatal("idle stayed closed after a Push")
	}
	// Reading the first item frees the pump to hand over the second; from
	// then on the queue goes idle once that hand-over completes.
	if m := <-out; m != 1 {
		t.Fatalf("first item = %d, want 1", m)
	}
	if !waitForIdle(q, 5*time.Second) {
		t.Fatal("queue did not go idle after every item was handed over")
	}
	// Idle means "handed to the channel", not "read by the consumer": the
	// last item is still waiting on the channel.
	if m := <-out; m != 2 {
		t.Fatalf("second item = %d, want 2", m)
	}
	// A later Push reopens the signal rather than leaving it closed.
	q.Push(3)
	if chanClosed(q.Idle()) {
		t.Fatal("idle stayed closed after a new Push")
	}
	if m := <-out; m != 3 {
		t.Fatalf("third item = %d, want 3", m)
	}
	if !waitForIdle(q, 5*time.Second) {
		t.Fatal("queue did not go idle after the third item")
	}
}

// The idle signal and the output channel are readable together: when the
// pump's last hand-over and the idle close land at once, a consumer selecting
// on both must end up with the item either way — never told idle and left
// with the item still on the channel.
func TestQueueIdleNeverHidesTheLastItem(t *testing.T) {
	for i := 0; i < 200; i++ {
		q := New[int]()
		ctx, cancel := context.WithCancel(context.Background())
		out := q.Start(ctx)
		q.Push(1)
		idle := q.Idle()
		got := 0
		for got != 1 {
			select {
			case m := <-out:
				got = m
			case <-idle:
				// Idle says quiet; the last hand-over may still be on the
				// channel. One more look is what makes the two agree.
				select {
				case m := <-out:
					got = m
				default:
				}
				if got != 1 {
					cancel()
					t.Fatalf("round %d: told idle with the item still undelivered", i)
				}
			}
		}
		cancel()
	}
}

func chanClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func waitForIdle(q *Queue[int], d time.Duration) bool {
	deadline := time.After(d)
	for {
		if chanClosed(q.Idle()) {
			return true
		}
		select {
		case <-deadline:
			return false
		case <-time.After(time.Millisecond):
		}
	}
}
