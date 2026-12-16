package session

import (
	"context"
	"errors"
	"strings"
	"sync"
)

var ErrID = errors.New("session: empty session ID")

// lockEntry holds one session's capacity-1 token and counts the holders and
// registered waiters that still reference it. refs is only read or written
// while Locker.mu is held. Locker.locks drops the entry the moment refs
// reaches zero, so an idle session leaves no map entry behind.
type lockEntry struct {
	ch   chan struct{} // capacity 1
	refs int           // holders + registered waiters; guarded by Locker.mu
}

// Locker serializes foreground work per session. Different sessions never
// share a lock and can proceed concurrently.
type Locker struct {
	mu    sync.Mutex
	locks map[string]*lockEntry
}

// NewLocker creates an empty per-session lock set.
func NewLocker() *Locker {
	return &Locker{locks: make(map[string]*lockEntry)}
}

// Lock waits for a session slot and returns an idempotent release function.
func (l *Locker) Lock(ctx context.Context, id string) (func(), error) {
	return l.lock(ctx, id, nil)
}

// lock is Lock with a test-only hook that runs after the caller's reference is
// counted and before it waits for the token. Production callers go through
// Lock, which passes nil.
func (l *Locker) lock(ctx context.Context, id string, beforeWait func()) (func(), error) {
	if l == nil {
		return nil, errors.New("session: nil locker")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrID
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.mu.Lock()
	entry := l.locks[id]
	if entry == nil {
		entry = &lockEntry{ch: make(chan struct{}, 1)}
		entry.ch <- struct{}{}
		l.locks[id] = entry
	}
	entry.refs++
	l.mu.Unlock()
	if beforeWait != nil {
		beforeWait()
	}
	select {
	case <-ctx.Done():
		l.releaseRef(id, entry)
		return nil, context.Cause(ctx)
	case <-entry.ch:
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.ch <- struct{}{}
			l.releaseRef(id, entry)
		})
	}, nil
}

// releaseRef drops one holder or waiter reference and evicts the entry when
// the last reference leaves. Comparing the map slot against the entry keeps a
// delayed cleanup of an old entry from deleting a newer entry for the same id.
func (l *Locker) releaseRef(id string, entry *lockEntry) {
	l.mu.Lock()
	entry.refs--
	if entry.refs == 0 && l.locks[id] == entry {
		delete(l.locks, id)
	}
	l.mu.Unlock()
}
