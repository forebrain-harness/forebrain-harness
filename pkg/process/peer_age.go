// The age every surface shows an agent by: one registration's own heartbeat,
// read the same way everywhere (owner 2026-12-12).
//
// A registration says two things about itself — when it started, and when its
// status last changed — and the age of an agent is how long ago that record
// last said anything. The arithmetic lives in run.RecordActiveAgo, so the peer
// roster, the panel the footer opens, the /peers panel and the model's own
// listing cannot disagree about the same agent.
//
// This file only answers two questions about the records this process can
// read: how old is this process's own registration, and how old is the
// registration of the peer that sent a message this process is holding.
package process

import (
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

// SelfActiveAgo is how long ago this process's own registration last said
// anything about itself, in the words the roster uses ("just now", "45m").
//
// It is the same number another machine's peer roster shows for this
// process's agents, because it is read from the same record: the peer roster
// measures a record's heartbeat, and so does this.
//
// Empty when this process is not registered right now — no peer service, or a
// registration that has not been entered yet. A surface with no registration
// has no age to show, and says nothing rather than inventing one.
func (env *Environment) SelfActiveAgo() string {
	if env == nil {
		return ""
	}
	env.reloadMu.Lock()
	svc := env.peers
	env.reloadMu.Unlock()
	if svc == nil {
		return ""
	}
	svc.mu.Lock()
	statusAt := svc.statusAt
	startedAt := svc.startedAt
	svc.mu.Unlock()
	return run.ActiveAgoWord(run.RecordActiveAgo(time.Now(), statusAt, startedAt))
}

// senderActiveAgo is how long ago the registration of the process that sent a
// message last said anything about itself, in the words the roster uses.
//
// The sender's record is the same one the peer roster reads for that agent,
// so the age a waiting message shows is the age that agent's row shows
// elsewhere. A sender whose record cannot be found — a process that has
// already left, or one whose record this process cannot see — has no age to
// show, and the message says nothing rather than inventing one.
func (in *peerInbox) senderActiveAgo(addr string) string {
	if in == nil || in.svc == nil {
		return ""
	}
	rec := in.svc.recordByAddress(addr)
	if rec == nil {
		return ""
	}
	return run.ActiveAgoWord(run.RecordActiveAgo(time.Now(), rec.StatusUpdatedAt, rec.StartedAt))
}

// recordByAddress finds the registration that speaks on addr: the process's
// own socket address, spelled the way a record spells it.
func (svc *peerService) recordByAddress(addr string) *peer.Record {
	if svc == nil || addr == "" {
		return nil
	}
	svc.mu.Lock()
	dir := svc.layout.Dir
	svc.mu.Unlock()
	if dir == "" {
		return nil
	}
	records := peer.ReadRecords(dir)
	for i := range records {
		rec := records[i]
		if peer.EncodeUDS(rec.MessagingSocketPath) == addr {
			return &rec
		}
	}
	return nil
}
