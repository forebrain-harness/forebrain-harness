package process

import (
	"os"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

// One agent wears one age: the number the peer roster shows for it, the number
// the /peers panel's background row shows, and the number the /peers panel's
// waiting row shows are the same number, measured from the same registration
// (owner 2026-12-12).
//
// The three surfaces read the same record, so the test writes one record and
// asks all three questions of it.

// TestTheRosterAndThePeersPanelAgreeOnOneAge is the process half of that
// promise: the age this process's own registration carries is the age the
// roster shows for this process's agents.
func TestTheRosterAndThePeersPanelAgreeOnOneAge(t *testing.T) {
	f := startPeerOutbound(t, "cli-one-age", nil)
	self := f.env.SelfActiveAgo()
	if self == "" {
		t.Fatal("this process's own registration says nothing about itself")
	}
	// The record another machine reads is the one this number came from.
	rec := ownRecord(t, f.dir)
	if rec == nil {
		t.Fatal("this process wrote no registration")
	}
	want := run.ActiveAgoWord(run.RecordActiveAgo(time.Now(), rec.StatusUpdatedAt, rec.StartedAt))
	if self != want {
		t.Fatalf("two ages for one registration: %q from the panel, %q from the record",
			self, want)
	}
}

// TestTheHeldMessagesSenderCarriesTheRosterAge is the other half: a message
// this process holds shows its sender's age, and that age is the one the
// sender's row carries in the roster.
func TestTheHeldMessagesSenderCarriesTheRosterAge(t *testing.T) {
	f := startPeerOutbound(t, "cli-held-age", nil)
	remote := startPeerRemote(t, f.env.dirs.fbSock, "900617")
	rec := terminalPeer(remote.socket, f.env.LaunchDir, "held-sender",
		peer.ExtAgent{ID: "held-sender", Name: "held-sender", Kind: "primary",
			Root: f.env.LaunchDir, Status: peer.StatusIdle})
	rec.StatusUpdatedAt = time.Now().Add(-7 * time.Minute).UnixMilli()
	writePeerRecord(t, f.env, f.dir, rec)

	in := f.env.peerInboxState()
	if in == nil {
		t.Fatal("this process has no peer inbox")
	}
	// The age the roster shows for that sender.
	listing, err := f.port.List(nil, run.PeerCaller{})
	if err != nil {
		t.Fatalf("the peer listing: %v", err)
	}
	if len(listing.Peers) != 1 {
		t.Fatalf("the machine-wide listing = %+v, want one agent", peerNames(listing))
	}
	want := run.ActiveAgoWord(listing.Peers[0].ActiveAgo)
	if want == "" {
		t.Fatal("the roster does not say when the sender last said anything")
	}
	// The age the waiting message carries for that sender.
	got := in.senderActiveAgo(peer.EncodeUDS(remote.socket))
	if got != want {
		t.Fatalf("two ages for one agent: %q on the waiting row, %q in the roster",
			got, want)
	}
}

// A sender whose registration cannot be read has no age to show: the row says
// nothing rather than inventing a number.
func TestAMissingSenderRegistrationHasNoAge(t *testing.T) {
	f := startPeerOutbound(t, "cli-no-sender-age", nil)
	in := f.env.peerInboxState()
	if in == nil {
		t.Fatal("this process has no peer inbox")
	}
	if age := in.senderActiveAgo(peer.EncodeUDS(os.DevNull)); age != "" {
		t.Fatalf("a sender with no registration wears an age: %q", age)
	}
}
