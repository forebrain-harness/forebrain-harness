package agentws

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
)

func setupFSHandler(t *testing.T) (*Handler, map[string]string, *int32) {
	t.Helper()
	wsA := t.TempDir()
	wsB := t.TempDir()
	dirs := map[string]string{"sa-a": wsA, "sa-b": wsB}
	agents := map[string]bool{"sa-a": true, "sa-b": true}
	var syncCalls int32
	h := &Handler{
		Config: func() *appcfg.Root {
			return &appcfg.Root{Gateway: appcfg.Gateway{
				AgentWSEnabled: boolPtr(true),
				Auth:           appcfg.GatewayAuth{Token: "fs-token"},
				AgentWSPath:    "/ws/agent",
			}}
		},
	}
	h.Deps.SyncConfig = func(ctx context.Context) error { atomic.AddInt32(&syncCalls, 1); return nil }
	h.Deps.AgentExists = func(agentID string) bool { return agents[agentID] }
	h.Deps.TenantWorkspace = func(agentID string) string { return dirs[agentID] }
	return h, dirs, &syncCalls
}

func callFS(t *testing.T, h *Handler, method string, params any) (map[string]any, *ErrorBody) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	payload, rpcErr := fsDispatch(h, method, raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	b, _ := json.Marshal(payload)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func TestFSLsMkdirRmdirMvCpRenameAndHideHidden(t *testing.T) {
	h, dirs, _ := setupFSHandler(t)
	wsA := dirs["sa-a"]
	if err := os.MkdirAll(filepath.Join(wsA, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wsA, ".hidden"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(wsA, "sub", "a.txt"), []byte("hello"), 0o644)

	// Root "." ls
	m, rerr := callFS(t, h, "workspace.fs.ls", map[string]any{"agentId": "sa-a", "path": ".", "hideHidden": false})
	if rerr != nil || m["path"] != "." {
		t.Fatalf("ls root failed: %v %v", m, rerr)
	}
	files := m["files"].([]any)
	if len(files) != 2 {
		t.Fatalf("expected 2 visible entries incl dotfile, got %d", len(files))
	}

	// hideHidden filters dotfiles.
	m2, _ := callFS(t, h, "workspace.fs.ls", map[string]any{"agentId": "sa-a", "path": ".", "hideHidden": true})
	if len(m2["files"].([]any)) != 1 {
		t.Fatalf("hideHidden did not filter dotfile: %v", m2)
	}

	// Missing directory -> INVALID_REQUEST + details.reason=not_found.
	_, rerr = callFS(t, h, "workspace.fs.ls", map[string]any{"agentId": "sa-a", "path": "no-such-dir"})
	if rerr == nil || rerr.Code != CodeInvalidRequest || rerr.Details["reason"] != ReasonNotFound {
		t.Fatalf("missing dir error = %+v, want INVALID_REQUEST not_found", rerr)
	}

	// mkdir created + idempotent directory already exists.
	mk, rerr := callFS(t, h, "workspace.fs.mkdir", map[string]any{"agentId": "sa-a", "path": "new/dir"})
	if rerr != nil || mk["message"] != "created" {
		t.Fatalf("mkdir failed: %v %v", mk, rerr)
	}
	mk2, _ := callFS(t, h, "workspace.fs.mkdir", map[string]any{"agentId": "sa-a", "path": "new/dir"})
	if mk2["message"] != "directory already exists" {
		t.Fatalf("idempotent mkdir message = %v", mk2["message"])
	}
	// mkdir on existing file -> already_exists reason.
	_, rerr = callFS(t, h, "workspace.fs.mkdir", map[string]any{"agentId": "sa-a", "path": "sub/a.txt"})
	if rerr == nil || rerr.Details["reason"] != ReasonAlreadyExists {
		t.Fatalf("mkdir on file = %+v", rerr)
	}

	// cp from/to -> path=to & message; file content equal.
	cpRes, rerr := callFS(t, h, "workspace.fs.cp", map[string]any{"agentId": "sa-a", "from": "sub/a.txt", "to": "new/dir/b.txt"})
	if rerr != nil || cpRes["message"] != "copied" || cpRes["path"] != "new/dir/b.txt" {
		t.Fatalf("cp result wrong: %v %v", cpRes, rerr)
	}
	// mv from/to.
	mvRes, rerr := callFS(t, h, "workspace.fs.mv", map[string]any{"agentId": "sa-a", "from": "new/dir/b.txt", "to": "new/moved.txt"})
	if rerr != nil || mvRes["message"] != "moved" || mvRes["path"] != "new/moved.txt" {
		t.Fatalf("mv result wrong: %v %v", mvRes, rerr)
	}
	// rename path/newName.
	rnRes, rerr := callFS(t, h, "workspace.fs.rename", map[string]any{"agentId": "sa-a", "path": "new/moved.txt", "newName": "renamed.txt"})
	if rerr != nil || rnRes["message"] != "renamed" || rnRes["path"] != "new/renamed.txt" {
		t.Fatalf("rename result wrong: %v %v", rnRes, rerr)
	}
	// rename bad newName ../x -> outside_workspace.
	_, rerr = callFS(t, h, "workspace.fs.rename", map[string]any{"agentId": "sa-a", "path": "new/renamed.txt", "newName": "../bad"})
	if rerr == nil || rerr.Details["reason"] != ReasonOutsideWorkspace {
		t.Fatalf("rename traversal = %+v", rerr)
	}

	// rmdir non-empty fails; after rmfile removes content rmdir removes empty dir.
	if _, rerr := callFS(t, h, "workspace.fs.rmdir", map[string]any{"agentId": "sa-a", "path": "sub"}); rerr == nil {
		t.Fatal("rmdir removed non-empty dir")
	}
	if _, rerr := callFS(t, h, "workspace.fs.rmfile", map[string]any{"agentId": "sa-a", "path": "new/renamed.txt"}); rerr != nil {
		t.Fatal(rerr)
	}
	if _, rerr := callFS(t, h, "workspace.fs.rmdir", map[string]any{"agentId": "sa-a", "path": "new/dir"}); rerr != nil {
		t.Fatalf("rmdir empty nested dir failed: %v", rerr)
	}
	if _, rerr := callFS(t, h, "workspace.fs.rmdir", map[string]any{"agentId": "sa-a", "path": "new"}); rerr != nil {
		t.Fatalf("rmdir empty dir failed: %v", rerr)
	}
	if _, rerr := callFS(t, h, "workspace.fs.rmdir", map[string]any{"agentId": "sa-a", "path": "absent-dir"}); rerr == nil || rerr.Details["reason"] != ReasonNotFound {
		t.Fatalf("rmdir missing dir = %+v", rerr)
	}
}

func TestFSContainmentAndSymlinkEscapeAndCrossTenant(t *testing.T) {
	h, dirs, _ := setupFSHandler(t)
	wsA, wsB := dirs["sa-a"], dirs["sa-b"]
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	_ = os.WriteFile(secret, []byte("OUTSIDE_SECRET"), 0o644)
	_ = os.WriteFile(filepath.Join(wsB, "b-only.txt"), []byte("B_TENANT_DATA"), 0o644)

	for _, p := range []string{"../outside", "../../etc/passwd", secret} {
		_, rerr := callFS(t, h, "workspace.fs.ls", map[string]any{"agentId": "sa-a", "path": p})
		if rerr == nil || rerr.Details["reason"] != ReasonOutsideWorkspace {
			t.Fatalf("path %q not refused outside_workspace: %+v", p, rerr)
		}
	}
	// Symlink inside A pointing outside must fail realpath containment on ls and HTTP download.
	linkPath := filepath.Join(wsA, "escape-link.txt")
	if err := os.Symlink(secret, linkPath); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(wsA, "escape-dir")
	if err := os.Symlink(outside, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, rerr := callFS(t, h, "workspace.fs.ls", map[string]any{"agentId": "sa-a", "path": "escape-dir"}); rerr == nil || rerr.Details["reason"] != ReasonOutsideWorkspace {
		t.Fatalf("symlink dir escape not refused: %+v", rerr)
	}

	// Cross-tenant: A cannot read B's file via its own path resolution (different root).
	m, rerr := callFS(t, h, "workspace.fs.ls", map[string]any{"agentId": "sa-a", "path": "b-only.txt"})
	if rerr == nil {
		// If ls on file path succeeded it must not be B's data; ls on file fails as non-dir anyway.
		if files, ok := m["files"].([]any); ok && len(files) > 0 {
			t.Fatalf("cross-tenant data visible: %v", m)
		}
	}
	// Agent missing fs signature message for Java rebuild path.
	_, rerr = callFS(t, h, "workspace.fs.ls", map[string]any{"agentId": "ghost-agent", "path": "."})
	if rerr == nil || !strings.Contains(rerr.Message, `agent "ghost-agent" not found`) {
		t.Fatalf("fs missing agent signature wrong: %+v", rerr)
	}

	// HTTP download of symlink escaping workspace refused with 4xx and no secret leak.
	req := httptest.NewRequest(http.MethodGet, "/ws/agent/api/workspace/fs/download?agentId=sa-a&path=escape-link.txt", nil)
	req.Header.Set("Authorization", "Bearer fs-token")
	rec := httptest.NewRecorder()
	h.ServeDownload(rec, req)
	if rec.Code < 400 || strings.Contains(rec.Body.String(), "OUTSIDE_SECRET") {
		t.Fatalf("symlink download leaked secret: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// B's file downloaded under A's agentId path b-only.txt -> 404 not found (A has no such file).
	reqB := httptest.NewRequest(http.MethodGet, "/ws/agent/api/workspace/fs/download?agentId=sa-a&path=b-only.txt", nil)
	reqB.Header.Set("Authorization", "Bearer fs-token")
	recB := httptest.NewRecorder()
	h.ServeDownload(recB, reqB)
	if recB.Code != http.StatusNotFound || strings.Contains(recB.Body.String(), "B_TENANT_DATA") {
		t.Fatalf("cross-tenant file downloaded: %d %s", recB.Code, recB.Body.String())
	}
}

func TestHTTPUploadDownloadRoundTripSha256AuthLimits(t *testing.T) {
	h, dirs, _ := setupFSHandler(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/agent/api/workspace/fs/upload", h.ServeUpload)
	mux.HandleFunc("/ws/agent/api/workspace/fs/download", h.ServeDownload)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	content := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	sum := sha256.Sum256(content)
	wantSHA := hex.EncodeToString(sum[:])

	// 401 without Bearer and with wrong Bearer for both endpoints.
	for _, tc := range []struct{ method, url string }{
		{http.MethodPost, srv.URL + "/ws/agent/api/workspace/fs/upload?agentId=sa-a&path=sub/data.bin"},
		{http.MethodGet, srv.URL + "/ws/agent/api/workspace/fs/download?agentId=sa-a&path=sub/data.bin"},
	} {
		req, _ := http.NewRequest(tc.method, tc.url, strings.NewReader("x"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anonymous %s status = %d, want 401", tc.method, resp.StatusCode)
		}
	}

	// Upload raw bytes.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/ws/agent/api/workspace/fs/upload?agentId=sa-a&path=sub/data.bin", bytes.NewReader(content))
	req.Header.Set("Authorization", "Bearer fs-token")
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload status = %d body=%s", resp.StatusCode, body)
	}
	var upRes struct {
		OK      bool `json:"ok"`
		Payload struct {
			DestinationPath string `json:"destinationPath"`
			Size            int64  `json:"size"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &upRes); err != nil || !upRes.OK || upRes.Payload.Size != int64(len(content)) || upRes.Payload.DestinationPath != "sub/data.bin" {
		t.Fatalf("upload response wrong: %s", body)
	}
	// No leftover temp files in destination dir (same-dir rename cleaned up).
	entries, _ := os.ReadDir(filepath.Join(dirs["sa-a"], "sub"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".agentws-upload-") {
			t.Fatalf("temp upload file left behind: %s", e.Name())
		}
	}

	// Download raw bytes and compare sha256.
	dlReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/ws/agent/api/workspace/fs/download?agentId=sa-a&path=sub/data.bin", nil)
	dlReq.Header.Set("Authorization", "Bearer fs-token")
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		t.Fatal(err)
	}
	dlBody, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	gotSum := sha256.Sum256(dlBody)
	if dlResp.StatusCode != http.StatusOK || hex.EncodeToString(gotSum[:]) != wantSHA {
		t.Fatalf("download round trip sha mismatch: status=%d got=%x want=%s", dlResp.StatusCode, gotSum, wantSHA)
	}

	// Limit boundary: shrink limit to 4096 and test exact-limit pass, oversize 413 + reason too_large
	// with atomic non-corruption of existing file.
	oldLim := uploadByteLimit
	uploadByteLimit = 4096
	defer func() { uploadByteLimit = oldLim }()

	// Exact limit overwrite works.
	exact := bytes.Repeat([]byte("q"), 4096)
	req2, _ := http.NewRequest(http.MethodPost, srv.URL+"/ws/agent/api/workspace/fs/upload?agentId=sa-a&path=sub/data.bin", bytes.NewReader(exact))
	req2.Header.Set("Authorization", "Bearer fs-token")
	r2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, r2.Body)
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("exact limit upload failed: %d", r2.StatusCode)
	}

	// Content-Length header over limit rejected immediately with 413 + reason too_large.
	bigReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/ws/agent/api/workspace/fs/upload?agentId=sa-a&path=sub/data.bin", bytes.NewReader(bytes.Repeat([]byte("z"), 5000)))
	bigReq.Header.Set("Authorization", "Bearer fs-token")
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil {
		t.Fatal(err)
	}
	bigBody, _ := io.ReadAll(bigResp.Body)
	bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status = %d, want 413", bigResp.StatusCode)
	}
	var errEnv struct {
		OK    bool `json:"ok"`
		Error struct {
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(bigBody, &errEnv)
	if errEnv.OK || errEnv.Error.Details["reason"] != ReasonTooLarge {
		t.Fatalf("413 body missing reason too_large: %s", bigBody)
	}
	// Existing destination intact (failed oversize upload did not clobber target).
	st, _ := os.Stat(filepath.Join(dirs["sa-a"], "sub/data.bin"))
	if st.Size() != 4096 {
		t.Fatalf("oversize upload clobbered existing file: size=%d", st.Size())
	}

	// Download oversize file (under limit now restore? file is 4096 == limit OK; bump size on disk then 413).
	_ = os.WriteFile(filepath.Join(dirs["sa-a"], "sub/big.bin"), make([]byte, 5000), 0o644)
	dlBigReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/ws/agent/api/workspace/fs/download?agentId=sa-a&path=sub/big.bin", nil)
	dlBigReq.Header.Set("Authorization", "Bearer fs-token")
	dlBig, _ := http.DefaultClient.Do(dlBigReq)
	_, _ = io.Copy(io.Discard, dlBig.Body)
	dlBig.Body.Close()
	if dlBig.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize download status = %d, want 413", dlBig.StatusCode)
	}
}
