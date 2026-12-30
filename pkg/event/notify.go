package event

import (
	"sync"
)

type NotifyHandler func(event TaskEvent)

// notifySub is one subscription. A handler cannot identify its own slot —
// Go func values are not comparable — and removing a slot by index would
// invalidate the index every later subscription's closure captured. So the
// slot is a pointer: comparable, unique per Subscribe call, and stable when
// a neighbour goes away.
type notifySub struct {
	h NotifyHandler
}

type Notifier struct {
	mu      sync.RWMutex
	subs    map[string][]*notifySub
	pending map[string][]TaskEvent
}

func NewNotifier() *Notifier {
	return &Notifier{
		subs:    make(map[string][]*notifySub),
		pending: make(map[string][]TaskEvent),
	}
}

func (n *Notifier) Subscribe(sessionID string, h NotifyHandler) func() {
	if n == nil || sessionID == "" || h == nil {
		return func() {}
	}
	sub := &notifySub{h: h}
	n.mu.Lock()
	n.subs[sessionID] = append(n.subs[sessionID], sub)
	n.mu.Unlock()
	// Once short-circuits repeat calls before taking n.mu or scanning list, and
	// keeps the closure idempotent even if a caller both defers it and invokes
	// it explicitly on a teardown path.
	var once sync.Once
	return func() {
		once.Do(func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			list := n.subs[sessionID]
			for i, s := range list {
				if s == sub {
					copy(list[i:], list[i+1:])
					list[len(list)-1] = nil
					list = list[:len(list)-1]
					break
				}
			}
			if len(list) == 0 {
				// The session is not a thing the Notifier owns; a key with no
				// subscriptions left would keep the session's name — and an
				// empty slice — alive for the life of the process, and
				// PublishAll walks every key.
				delete(n.subs, sessionID)
				return
			}
			n.subs[sessionID] = list
		})
	}
}

func (n *Notifier) Publish(sessionID string, event TaskEvent) {
	if n == nil {
		return
	}
	n.mu.Lock()
	var handlers []NotifyHandler
	if sessionID != "" {
		for _, s := range n.subs[sessionID] {
			handlers = append(handlers, s.h)
		}
	}
	if len(handlers) == 0 && sessionID != "" {
		n.pending[sessionID] = append(n.pending[sessionID], event)
	}
	n.mu.Unlock()

	for _, h := range handlers {
		h(event)
	}
}

func (n *Notifier) Drain(sessionID string) []TaskEvent {
	if n == nil || sessionID == "" {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	evts := n.pending[sessionID]
	delete(n.pending, sessionID)
	return evts
}

func (n *Notifier) PublishAll(event TaskEvent) {
	if n == nil {
		return
	}
	n.mu.RLock()
	var all []NotifyHandler
	for _, list := range n.subs {
		for _, s := range list {
			all = append(all, s.h)
		}
	}
	n.mu.RUnlock()
	for _, h := range all {
		h(event)
	}
}
