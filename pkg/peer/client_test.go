package peer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSendToAMissingSocket(t *testing.T) {
	dirs := isolate(t)
	missing := filepath.Join(dirs.sockets, "nobody.sock")
	frame := NewUserFrame(UserFrameOptions{From: "uds:/tmp/x.sock", Content: "hi"})
	if err := Send(context.Background(), missing, frame, SendOptions{}); !errors.Is(err, ErrPeerGone) {
		t.Fatalf("Send to a missing socket = %v, want ErrPeerGone", err)
	}
}

func TestSendRefusesASymlinkWhenAsked(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServer(t, peerSocketPath(t, dirs, "real"), "", collector)
	link := peerSocketPath(t, dirs, "link")
	if err := os.Symlink(server.Path, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	frame := NewUserFrame(UserFrameOptions{From: "uds:/tmp/x.sock", Content: "hi"})
	err := Send(context.Background(), link, frame, SendOptions{NoFollowSymlink: true})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("Send to a symlink = %v, want ErrRefused", err)
	}
	select {
	case in := <-collector.ch:
		t.Fatalf("a refused send still delivered: %#v", in)
	default:
	}
}

func TestSendChecksThePeerPID(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServer(t, peerSocketPath(t, dirs, "pid"), "", collector)

	frame := NewUserFrame(UserFrameOptions{From: "uds:/tmp/x.sock", Content: "hi"})
	if err := Send(context.Background(), server.Path, frame, SendOptions{ExpectPID: os.Getpid()}); err != nil {
		t.Fatalf("Send expecting our own pid: %v", err)
	}
	collector.next(t)

	wrong := NewUserFrame(UserFrameOptions{From: "uds:/tmp/x.sock", Content: "wrong pid"})
	if err := Send(context.Background(), server.Path, wrong, SendOptions{ExpectPID: os.Getpid() + 1}); !errors.Is(err, ErrRefused) {
		t.Fatalf("Send with a wrong expected pid = %v, want ErrRefused", err)
	}
	select {
	case in := <-collector.ch:
		t.Fatalf("a refused send was delivered: %#v", in)
	default:
	}
}

func TestSendRejectsAnUnencodableFrame(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServer(t, peerSocketPath(t, dirs, "shape"), "", collector)
	if err := Send(context.Background(), server.Path, Frame{Type: "nonsense"}, SendOptions{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("Send of an unknown frame type = %v, want ErrRefused", err)
	}
}

func TestVerifyPeerIdentity(t *testing.T) {
	self := selfIdentity()
	cases := []struct {
		name      string
		pid       int
		identity  string
		expectPID int
		want      error
	}{
		{"this user, no pid expected", 4242, self, 0, nil},
		{"this user, the pid expected", 4242, self, 4242, nil},
		{"this user, another pid", 4242, self, 4243, ErrRefused},
		{"another user, no pid expected", 4242, "someone-else", 0, ErrRefused},
		{"another user, the pid expected", 4242, "someone-else", 4242, ErrRefused},
	}
	for _, testCase := range cases {
		err := verifyPeerIdentity(testCase.pid, testCase.identity, testCase.expectPID)
		if !errors.Is(err, testCase.want) {
			t.Fatalf("%s: verifyPeerIdentity = %v, want %v", testCase.name, err, testCase.want)
		}
	}
}

// Every send checks who the kernel says the peer is, whether or not the caller
// named a pid: a same-user peer is still reached.
func TestSendWithoutExpectPIDStillReachesASameUserPeer(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServer(t, peerSocketPath(t, dirs, "noexpect"), "", collector)

	frame := NewUserFrame(UserFrameOptions{From: EncodeUDS(server.Path), Content: "no pid expected"})
	if err := Send(context.Background(), server.Path, frame, SendOptions{KeyDir: dirs.registry}); err != nil {
		t.Fatalf("Send without ExpectPID: %v", err)
	}
	if in := collector.next(t); in.Frame.Message.Content != "no pid expected" {
		t.Fatalf("the frame that arrived = %#v", in.Frame)
	}
}

func TestSendRefusesAPeerOfAnotherIdentity(t *testing.T) {
	dirs := isolate(t)
	collector := newCollector()
	server := startServer(t, peerSocketPath(t, dirs, "foreign"), "", collector)

	previous := peerIdentityOf
	peerIdentityOf = func(endpointConn) (int, string, bool) { return os.Getpid(), "someone-else", true }
	t.Cleanup(func() { peerIdentityOf = previous })

	frame := NewUserFrame(UserFrameOptions{From: EncodeUDS(server.Path), Content: "from another user"})
	if err := Send(context.Background(), server.Path, frame, SendOptions{}); !errors.Is(err, ErrRefused) {
		t.Fatalf("Send to a peer of another identity = %v, want ErrRefused", err)
	}
	select {
	case in := <-collector.ch:
		t.Fatalf("a refused send was delivered: %#v", in)
	default:
	}
}
