package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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

func TestLockerWaiterCancelRollsBackRefs(t *testing.T) {
	l := NewLocker()
	const id = "cancel-refs"
	holder, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	registered := make(chan struct{})
	resume := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		release, err := l.lock(ctx, id, func() {
			close(registered)
			<-resume
		})
		if release != nil {
			t.Errorf("canceled waiter returned a release function")
			release()
		}
		result <- err
	}()
	<-registered
	l.mu.Lock()
	entry := l.locks[id]
	refsWhileWaiting := 0
	if entry != nil {
		refsWhileWaiting = entry.refs
	}
	l.mu.Unlock()
	if entry == nil || refsWhileWaiting != 2 {
		t.Fatalf("refs while waiter waits = %d (entry present=%v), want 2", refsWhileWaiting, entry != nil)
	}
	cancel()
	close(resume)
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter err = %v, want context.Canceled", err)
	}
	l.mu.Lock()
	entryAfterCancel := l.locks[id]
	refsAfterCancel := 0
	if entryAfterCancel != nil {
		refsAfterCancel = entryAfterCancel.refs
	}
	l.mu.Unlock()
	if entryAfterCancel == nil || refsAfterCancel != 1 {
		t.Fatalf("refs after waiter cancel = %d (entry present=%v), want 1 for the holder", refsAfterCancel, entryAfterCancel != nil)
	}
	holder()
	if n := len(l.locks); n != 0 {
		t.Fatalf("released session lock retained: entries=%d", n)
	}
}

func TestLockerHolderWaiterNewcomerInterleaving(t *testing.T) {
	l := NewLocker()
	const id = "hwn"
	h, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	entry := l.locks[id]
	l.mu.Unlock()
	if entry == nil {
		t.Fatal("lock entry missing while holder owns the token")
	}

	registered := make(chan struct{})
	resume := make(chan struct{})
	wEntered := make(chan struct{})
	wDone := make(chan struct{})
	var active, overlap int32
	go func() {
		defer close(wDone)
		w, err := l.lock(context.Background(), id, func() {
			close(registered)
			<-resume
		})
		if err != nil {
			t.Errorf("waiter lock: %v", err)
			return
		}
		if atomic.AddInt32(&active, 1) != 1 {
			atomic.StoreInt32(&overlap, 1)
		}
		close(wEntered)
		w()
		atomic.AddInt32(&active, -1)
	}()

	<-registered // W counted its reference on the entry, then beforeWait paused it

	// H releases while W still references the entry: it must not be evicted.
	h()
	l.mu.Lock()
	entryStillCurrent := l.locks[id] == entry
	refsAfterHolder := 0
	if entryStillCurrent {
		refsAfterHolder = entry.refs
	}
	l.mu.Unlock()
	if !entryStillCurrent {
		t.Errorf("holder release evicted the entry while a waiter was registered")
	} else if refsAfterHolder != 1 {
		t.Errorf("refs after holder release = %d, want 1 for the waiting waiter", refsAfterHolder)
	}

	// N arrives for the same id and takes the token while W is still paused.
	n, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	atomic.StoreInt32(&active, 1) // N is inside the critical section
	l.mu.Lock()
	entryAfterNewcomer := l.locks[id]
	refsWithNewcomer := 0
	if entryAfterNewcomer != nil {
		refsWithNewcomer = entryAfterNewcomer.refs
	}
	l.mu.Unlock()
	if entryAfterNewcomer != entry {
		t.Errorf("newcomer created a new entry while the waiter still referenced the old one")
	} else if refsWithNewcomer != 2 {
		t.Errorf("refs with waiter and newcomer = %d, want 2", refsWithNewcomer)
	}

	// Let W wait for the token: it must queue behind N, not overlap N.
	close(resume)
	enteredEarly := false
	select {
	case <-wEntered:
		enteredEarly = true
	case <-time.After(20 * time.Millisecond):
	}
	if enteredEarly {
		t.Errorf("waiter entered the critical section while the newcomer held the token")
	}
	atomic.StoreInt32(&active, 0)
	n()
	select {
	case <-wEntered:
	case <-time.After(time.Second):
		t.Fatal("waiter did not acquire after newcomer released")
	}
	<-wDone
	if atomic.LoadInt32(&overlap) != 0 {
		t.Errorf("waiter and newcomer held the session lock at the same time")
	}
	if n := len(l.locks); n != 0 {
		t.Fatalf("released session locks retained: entries=%d", n)
	}
}

func TestLockerReleaseIsIdempotent(t *testing.T) {
	l := NewLocker()
	const id = "once"
	release, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release() // second call must not return a second token or touch refs
	if n := len(l.locks); n != 0 {
		t.Fatalf("released session lock retained: entries=%d", n)
	}
	next, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		waiting, err := l.Lock(context.Background(), id)
		if err != nil {
			t.Errorf("waiting lock: %v", err)
			close(done)
			return
		}
		close(started)
		waiting()
		close(done)
	}()
	select {
	case <-started:
		t.Fatal("double release left an extra token")
	case <-time.After(20 * time.Millisecond):
	}
	next()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("second holder did not run after release")
	}
	<-done
	if n := len(l.locks); n != 0 {
		t.Fatalf("released session lock retained: entries=%d", n)
	}

	concurrent, err := l.Lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			concurrent()
		}()
	}
	wg.Wait()
	if n := len(l.locks); n != 0 {
		t.Fatalf("released session lock retained after concurrent releases: entries=%d", n)
	}
}

func TestLockerStaleEntryCleanupKeepsCurrentEntry(t *testing.T) {
	l := NewLocker()
	const id = "guard"
	stale := &lockEntry{ch: make(chan struct{}, 1), refs: 1}
	current := &lockEntry{ch: make(chan struct{}, 1), refs: 1}
	l.mu.Lock()
	l.locks[id] = current
	l.mu.Unlock()

	l.releaseRef(id, stale)
	if stale.refs != 0 {
		t.Fatalf("stale refs = %d, want 0", stale.refs)
	}
	l.mu.Lock()
	got := l.locks[id]
	gotRefs := 0
	if got != nil {
		gotRefs = got.refs
	}
	l.mu.Unlock()
	if got != current {
		t.Fatal("stale entry cleanup deleted the current entry for the same id")
	}
	if gotRefs != 1 {
		t.Fatalf("current refs = %d, want 1", gotRefs)
	}
	l.releaseRef(id, current)
	if n := len(l.locks); n != 0 {
		t.Fatalf("released session lock retained: entries=%d", n)
	}
}

func TestLockerConcurrentStressEvictsEverything(t *testing.T) {
	l := NewLocker()
	const (
		sessions = 16
		workers  = 8
		rounds   = 20
	)
	var wg sync.WaitGroup
	for s := 0; s < sessions; s++ {
		id := fmt.Sprintf("stress-%d", s)
		var active int32
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for iter := 0; iter < rounds; iter++ {
					if (w+iter)%5 == 0 {
						ctx, cancel := context.WithCancel(context.Background())
						cancel()
						release, err := l.Lock(ctx, id)
						if err == nil {
							if release == nil {
								t.Errorf("lock %s: nil release with nil error", id)
								return
							}
							release()
						} else if release != nil {
							t.Errorf("lock %s: release returned with error %v", id, err)
						}
						continue
					}
					release, err := l.Lock(context.Background(), id)
					if err != nil {
						t.Errorf("lock %s: %v", id, err)
						return
					}
					if n := atomic.AddInt32(&active, 1); n != 1 {
						t.Errorf("session %s held by %d goroutines at once", id, n)
					}
					time.Sleep(time.Millisecond)
					atomic.AddInt32(&active, -1)
					release()
				}
			}(w)
		}
	}
	wg.Wait()
	if n := len(l.locks); n != 0 {
		t.Fatalf("released session locks retained: entries=%d", n)
	}
}
