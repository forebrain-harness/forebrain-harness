package openclawrpc

import (
	"encoding/json"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
)

func TestCodecErrorClosedSetAndReasons(t *testing.T) {
	codes := []string{
		CodeInvalidRequest, CodeForbidden, CodeUnavailable, CodeNotLinked,
		CodeNotPaired, CodeAgentTimeout, CodeApprovalNotFound,
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if seen[c] || c == "" {
			t.Fatalf("bad error code %q", c)
		}
		seen[c] = true
	}
	if seen["NOT_FOUND"] || seen["TOO_LARGE"] {
		t.Fatal("NOT_FOUND / TOO_LARGE must not exist in error codes")
	}
	err := ReasonErr(CodeInvalidRequest, ReasonTooLarge, "too big")
	b, jerr := json.Marshal(ErrorResponseFrame(json.RawMessage(`"x1"`), err))
	if jerr != nil {
		t.Fatal(jerr)
	}
	var decoded struct {
		Type  string     `json:"type"`
		ID    string     `json:"id"`
		OK    bool       `json:"ok"`
		Error *ErrorBody `json:"error"`
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Type != "res" || decoded.ID != "x1" || decoded.OK || decoded.Error == nil {
		t.Fatalf("bad error frame: %s", b)
	}
	if decoded.Error.Code != CodeInvalidRequest || decoded.Error.Details["reason"] != ReasonTooLarge {
		t.Fatalf("bad code/details: %s", b)
	}
	for _, r := range []string{ReasonNotFound, ReasonOutsideWorkspace, ReasonTooLarge, ReasonAlreadyExists, ReasonInvalidContent} {
		if r == "" {
			t.Fatal("empty reason constant")
		}
	}
}

func TestCodecEchoesRawIDShapes(t *testing.T) {
	for _, rawID := range []string{`"gateway-ws-round-abc"`, `42`, `"c1"`} {
		f := ResponseFrame(json.RawMessage(rawID), map[string]any{"a": 1})
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if string(m["id"]) != rawID || string(m["type"]) != `"res"` {
			t.Fatalf("id not echoed verbatim: got %s want %s (%s)", m["id"], rawID, b)
		}
	}
	if _, err := parseRequest([]byte(`{"type":"event","event":"x"}`)); err == nil {
		t.Fatal("non-req frame accepted")
	}
	if _, err := parseRequest([]byte(`not json`)); err == nil {
		t.Fatal("malformed JSON accepted")
	}
}

func TestOpenclawPathAndPrefixDerivation(t *testing.T) {
	cases := []struct {
		name      string
		gw        appcfg.Gateway
		wantWS    string
		wantFS    string
		wantFSUp  string
		wantRateX bool
	}{
		{
			name:      "default without trailing slash",
			gw:        appcfg.Gateway{OpenclawCompat: boolPtr(true)},
			wantWS:    "/ws/openclaw",
			wantFS:    "/ws/openclaw",
			wantFSUp:  "/ws/openclaw/api/workspace/fs/upload",
			wantRateX: true,
		},
		{
			name:      "customer mount prefix with trailing slash",
			gw:        appcfg.Gateway{OpenclawCompat: boolPtr(true), OpenclawPath: "/chatibsharness2/"},
			wantWS:    "/chatibsharness2/",
			wantFS:    "/chatibsharness2",
			wantFSUp:  "/chatibsharness2/api/workspace/fs/upload",
			wantRateX: true,
		},
		{
			name:      "switch off disables rate limit exemption",
			gw:        appcfg.Gateway{OpenclawPath: "/chatibsharness2/"},
			wantWS:    "/chatibsharness2/",
			wantFS:    "/chatibsharness2",
			wantFSUp:  "/chatibsharness2/api/workspace/fs/upload",
			wantRateX: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.gw.EffectiveOpenclawPath(); got != tc.wantWS {
				t.Fatalf("EffectiveOpenclawPath = %q, want %q", got, tc.wantWS)
			}
			if got := tc.gw.OpenclawFSPathPrefix(); got != tc.wantFS {
				t.Fatalf("OpenclawFSPathPrefix = %q, want %q", got, tc.wantFS)
			}
			up := tc.gw.OpenclawFSPathPrefix() + "/api/workspace/fs/upload"
			if up != tc.wantFSUp {
				t.Fatalf("upload path = %q, want %q", up, tc.wantFSUp)
			}
			if got := appcfg.GatewayRateLimitExemptPath(tc.gw, tc.wantWS); got != tc.wantRateX {
				t.Fatalf("rate exempt = %v, want %v", got, tc.wantRateX)
			}
			if appcfg.GatewayRateLimitExemptPath(tc.gw, "/other") {
				t.Fatal("non-openclaw path exempted from rate limit")
			}
		})
	}
	// Reserved & anonymous checks
	if !appcfg.GatewayOpenclawOwnsPath(appcfg.Gateway{}, "/ws/openclaw") {
		t.Fatal("default openclaw path not owned")
	}
	if appcfg.GatewayAllowsAnonymousGET("/ws/openclaw") {
		t.Fatal("openclaw WS path allowed anonymous GET")
	}
	if appcfg.GatewayAllowsAnonymousGET("/ws/openclaw/api/workspace/fs/download") {
		t.Fatal("default fs download allowed anonymous GET")
	}
}

func boolPtr(b bool) *bool { return &b }
