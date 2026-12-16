package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestLockerSerializesOneSession(t *testing.T) {
	l := NewLocker()
	a, err := l.Lock(context.Background(), "same")
	if err != nil {
		t.Fatal(err)
	}
	defer a()

	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		b, err := l.Lock(context.Background(), "same")
		if err != nil {
			t.Errorf("lock: %v", err)
			close(done)
			return
		}
		close(started)
		b()
		close(done)
	}()
	select {
	case <-started:
		t.Fatal("same session acquired twice")
	case <-time.After(20 * time.Millisecond):
	}
	a()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("second lock did not proceed")
	}
}

func TestLockerAllowsDifferentSessionsConcurrently(t *testing.T) {
	l := NewLocker()
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			u, err := l.Lock(context.Background(), id)
			if err != nil {
				t.Errorf("lock %s: %v", id, err)
				return
			}
			u()
		}(id)
	}
	wg.Wait()
}

func TestLockerEvictsEntryAfterRelease(t *testing.T) {
	l := NewLocker()
	release, err := l.Lock(context.Background(), "solo")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := l.locks["solo"]; !ok {
		t.Fatal("lock entry missing while held")
	}
	release()
	if _, ok := l.locks["solo"]; ok || len(l.locks) != 0 {
		t.Fatalf("released session lock retained: present=%v entries=%d", ok, len(l.locks))
	}
}

func TestLockerEvictsTransientSessions(t *testing.T) {
	l := NewLocker()
	const sessions = 64
	for i := 0; i < sessions; i++ {
		id := fmt.Sprintf("transient-%d", i)
		release, err := l.Lock(context.Background(), id)
		if err != nil {
			t.Fatalf("lock %s: %v", id, err)
		}
		release()
	}
	if got := len(l.locks); got != 0 {
		t.Fatalf("released session locks retained: entries=%d", got)
	}
}

func TestLockerEvictsTransientSessionsConcurrently(t *testing.T) {
	l := NewLocker()
	const sessions = 32
	var wg sync.WaitGroup
	for i := 0; i < sessions; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("concurrent-%d", i)
			release, err := l.Lock(context.Background(), id)
			if err != nil {
				t.Errorf("lock %s: %v", id, err)
				return
			}
			release()
		}(i)
	}
	wg.Wait()
	if got := len(l.locks); got != 0 {
		t.Fatalf("released session locks retained: entries=%d", got)
	}
}

func TestLockerKeepsEntryWhileWaiterWaits(t *testing.T) {
	l := NewLocker()
	const id = "shared"
	a, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	acquired := make(chan struct{})
	lockErr := make(chan error, 1)
	allowRelease := make(chan struct{})
	released := make(chan struct{})
	go func() {
		b, err := l.Lock(context.Background(), id)
		if err != nil {
			lockErr <- err
			return
		}
		close(acquired)
		<-allowRelease
		b()
		close(released)
	}()
	select {
	case <-acquired:
		t.Fatal("same session acquired twice")
	case err := <-lockErr:
		t.Fatalf("waiter lock: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	a()
	select {
	case <-acquired:
	case err := <-lockErr:
		t.Fatalf("waiter lock: %v", err)
	case <-time.After(time.Second):
		t.Fatal("waiter did not acquire after holder released")
	}
	if _, ok := l.locks[id]; !ok {
		t.Fatal("lock entry evicted while waiter held the token")
	}
	close(allowRelease)
	select {
	case <-released:
	case err := <-lockErr:
		t.Fatalf("waiter lock: %v", err)
	case <-time.After(time.Second):
		t.Fatal("waiter did not release")
	}
	if _, ok := l.locks[id]; ok || len(l.locks) != 0 {
		t.Fatalf("released session lock retained after waiter left: present=%v entries=%d", ok, len(l.locks))
	}
}

func TestLockerCanceledWaiterDoesNotRetainEntry(t *testing.T) {
	l := NewLocker()
	const id = "cancel"
	holder, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the holder already owns the token; the waiter is canceled before it can take one
	release, err := l.Lock(ctx, id)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter: release=%v err=%v, want context.Canceled", release != nil, err)
	}
	if release != nil {
		t.Fatal("canceled waiter returned a release function")
	}
	if _, ok := l.locks[id]; !ok {
		t.Fatal("lock entry evicted while the holder still owned the token")
	}
	holder()
	if len(l.locks) != 0 {
		t.Fatalf("released session lock retained: entries=%d", len(l.locks))
	}
	// The canceled waiter must not have consumed the token.
	next, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatalf("lock after canceled waiter: %v", err)
	}
	next()
	if len(l.locks) != 0 {
		t.Fatalf("released session lock retained: entries=%d", len(l.locks))
	}
}
