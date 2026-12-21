package browser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	hello := Hello{
		Type:     "hello",
		Protocol: ProtocolVersion,
		Extension: ExtensionInfo{
			Version: "0.1.0", Chrome: "Mozilla/5.0", Profile: "default", ID: "offdaengnilonmdlhojbjjcbnkgigaji",
		},
	}
	if err := Encode(&buf, hello); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	req := Request{
		Type: "request", ID: "abc", Session: "s1", SessionTitle: "标题", Tool: "snapshot",
		Args: json.RawMessage(`{"tabId":3}`), TimeoutMs: 15000, Profile: "default",
	}
	if err := Encode(&buf, req); err != nil {
		t.Fatalf("Encode request: %v", err)
	}

	r := bufio.NewReader(&buf)
	first, err := Decode(r)
	if err != nil {
		t.Fatalf("Decode first: %v", err)
	}
	if got := FrameType(first); got != "hello" {
		t.Fatalf("first frame type = %q, want hello", got)
	}
	gotHello, err := FrameInto[Hello](first)
	if err != nil {
		t.Fatalf("FrameInto hello: %v", err)
	}
	if gotHello.Protocol != ProtocolVersion || gotHello.Extension.Profile != "default" || gotHello.Extension.ID != hello.Extension.ID {
		t.Fatalf("hello round trip lost fields: %+v", gotHello)
	}

	second, err := Decode(r)
	if err != nil {
		t.Fatalf("Decode second: %v", err)
	}
	gotReq, err := FrameInto[Request](second)
	if err != nil {
		t.Fatalf("FrameInto request: %v", err)
	}
	if gotReq.Session != "s1" || gotReq.SessionTitle != "标题" || gotReq.TimeoutMs != 15000 || gotReq.Profile != "default" {
		t.Fatalf("request round trip lost fields: %+v", gotReq)
	}
	if string(gotReq.Args) != `{"tabId":3}` {
		t.Fatalf("args = %s, want tabId 3 verbatim", gotReq.Args)
	}
	if _, err := Decode(r); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after the last frame, got %v", err)
	}
}

func TestDecodeRejectsOversizedLine(t *testing.T) {
	big := strings.Repeat("a", MaxFrameBytes+8)
	r := bufio.NewReader(strings.NewReader(`{"type":"` + big + `"}` + "\n"))
	if _, err := Decode(r); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Decode oversized line: err = %v, want ErrTooLarge", err)
	}
}

func TestDecodeRejectsNonObjectFrame(t *testing.T) {
	for _, frame := range []string{"[1,2]\n", `"text"` + "\n", "null\n", "42\n"} {
		r := bufio.NewReader(strings.NewReader(frame))
		if _, err := Decode(r); err == nil {
			t.Fatalf("Decode(%q) accepted a frame that is not a JSON object", frame)
		}
	}
}

func TestProtocolErrorText(t *testing.T) {
	err := &Error{Code: ErrNotConnected, Message: "no extension", Hint: "run `forebrain browser install`"}
	if got := err.Error(); got != "NOT_CONNECTED: no extension" {
		t.Fatalf("Error() = %q", got)
	}
	data, jerr := json.Marshal(Response{Type: "response", ID: "x", OK: false, Error: err})
	if jerr != nil {
		t.Fatalf("marshal response: %v", jerr)
	}
	var back Response
	if jerr := json.Unmarshal(data, &back); jerr != nil || back.Error == nil {
		t.Fatalf("unmarshal response: %v %+v", jerr, back)
	}
	if back.Error.Code != ErrNotConnected || back.Error.Hint != err.Hint {
		t.Fatalf("error round trip lost fields: %+v", back.Error)
	}
}
