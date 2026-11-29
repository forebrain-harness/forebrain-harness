package lsp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// largeAttachmentFrame is one JSON-RPC request carrying a base64 50 MiB
// attachment — about 67 MiB of body, above the package MaxMessageBytes, which
// is the B1 case a raised per-connection limit has to accept.
func largeAttachmentFrame(t *testing.T) []byte {
	t.Helper()
	raw := make([]byte, 50<<20)
	for i := range raw {
		raw[i] = byte(i)
	}
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "http",
		"params":  map[string]string{"body": base64.StdEncoding.EncodeToString(raw)},
	})
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	return body
}

// TestConnOptionsKeepThePackageDefaults pins the lsp contract: an option left
// zero still reads the package MaxMessageBytes and the package write-stall
// variable, so a test that shortens the latter keeps working.
func TestConnOptionsKeepThePackageDefaults(t *testing.T) {
	setWriteStallTimeout(t, 123*time.Millisecond)
	c := NewConn(strings.NewReader(""), io.Discard, ConnOptions{})
	t.Cleanup(func() { c.Close() })
	if c.maxMessageBytes != MaxMessageBytes {
		t.Fatalf("maxMessageBytes = %d, want the package MaxMessageBytes %d", c.maxMessageBytes, MaxMessageBytes)
	}
	if c.stall != 123*time.Millisecond {
		t.Fatalf("stall = %s, want the shortened package value", c.stall)
	}
	if c.maxOutboxBytes != maxOutboxBytes {
		t.Fatalf("maxOutboxBytes = %d, want the package maxOutboxBytes %d", c.maxOutboxBytes, maxOutboxBytes)
	}
}

// TestConnReadsFrameAbovePackageLimitWhenRaised proves the option: the same
// frame that the default limit refuses is read whole when the app server raises
// it.
func TestConnReadsFrameAbovePackageLimitWhenRaised(t *testing.T) {
	serverRead, serverWrite := io.Pipe()
	clientRead, clientWrite := io.Pipe()
	server := NewConn(serverRead, clientWrite, ConnOptions{
		MaxMessageBytes: 128 << 20,
		OnRequest: func(_ context.Context, _ string, params json.RawMessage) (any, error) {
			var p struct {
				Body string `json:"body"`
			}
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, err
			}
			return len(p.Body), nil
		},
	})
	t.Cleanup(func() { server.Close() })
	go func() { _ = WriteMessage(serverWrite, largeAttachmentFrame(t)) }()

	reply, err := ReadMessage(bufio.NewReader(clientRead))
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	var resp struct {
		Result int `json:"result"`
	}
	if err := json.Unmarshal(reply, &resp); err != nil {
		t.Fatalf("decode reply %s: %v", reply, err)
	}
	want := base64.StdEncoding.EncodedLen(50 << 20)
	if resp.Result != want {
		t.Fatalf("result = %d, want %d (a 50 MiB attachment base64-encoded)", resp.Result, want)
	}
}

// TestConnDefaultLimitStillRefusesTheLargeFrame is the other half: the default
// limit must not have moved, or every existing language-server connection
// silently grew.
func TestConnDefaultLimitStillRefusesTheLargeFrame(t *testing.T) {
	serverRead, serverWrite := io.Pipe()
	_, clientWrite := io.Pipe()
	server := NewConn(serverRead, clientWrite, ConnOptions{})
	t.Cleanup(func() { server.Close() })
	go func() { _ = WriteMessage(serverWrite, largeAttachmentFrame(t)) }()

	select {
	case <-server.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the default-limit connection stayed open on an oversized frame")
	}
	if !errors.Is(server.Err(), ErrMessageTooLarge) {
		t.Fatalf("Err = %v, want ErrMessageTooLarge", server.Err())
	}
}
