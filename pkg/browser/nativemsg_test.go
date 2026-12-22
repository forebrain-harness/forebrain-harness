package browser

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestNativeRoundTrip(t *testing.T) {
	for _, payload := range [][]byte{
		[]byte(""),
		[]byte(`{"type":"hello"}`),
		[]byte(`{"type":"response","result":{"text":"你好，世界 🌍"}}`),
	} {
		var buf bytes.Buffer
		if err := WriteNative(&buf, payload); err != nil {
			t.Fatalf("WriteNative(%d bytes): %v", len(payload), err)
		}
		got, err := ReadNative(&buf)
		if err != nil {
			t.Fatalf("ReadNative(%d bytes): %v", len(payload), err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("round trip = %q, want %q", got, payload)
		}
	}
}

func TestNativeWriteRefusesOver1MiB(t *testing.T) {
	var buf bytes.Buffer
	payload := bytes.Repeat([]byte("x"), MaxChromeFrameBytes+1)
	if err := WriteNative(&buf, payload); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("WriteNative over 1 MiB: err = %v, want ErrTooLarge", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("WriteNative wrote %d bytes for a refused message", buf.Len())
	}
}

func TestNativeReadRefusesOver64MiB(t *testing.T) {
	// A header claiming more than the 64 MiB limit is refused before anything
	// is allocated: the reader holds four bytes and no payload.
	var header [4]byte
	binary.NativeEndian.PutUint32(header[:], MaxFrameBytes+1)
	r := bytes.NewReader(header[:])
	if _, err := ReadNative(r); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ReadNative over 64 MiB: err = %v, want ErrTooLarge", err)
	}
}

func TestNativeTruncatedFrame(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteNative(&buf, []byte(`{"type":"hello"}`)); err != nil {
		t.Fatalf("WriteNative: %v", err)
	}
	whole := buf.Bytes()
	if _, err := ReadNative(bytes.NewReader(whole[:len(whole)-3])); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("ReadNative truncated payload: err = %v, want io.ErrUnexpectedEOF", err)
	}
	if _, err := ReadNative(strings.NewReader("ab")); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("ReadNative truncated header: err = %v, want io.ErrUnexpectedEOF", err)
	}
}
