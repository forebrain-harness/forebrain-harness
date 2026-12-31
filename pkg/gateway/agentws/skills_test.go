package agentws

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

func makeSkillZip(t *testing.T, description, bodyExtra string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(w, "---\nname: demo-skill\ndescription: %s\n---\n# demo\n%s\n", description, bodyExtra)
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uploadSkillVia(t *testing.T, h *Handler, slug string, zipBytes []byte) (string, *ErrorBody) {
	t.Helper()
	sum := sha256.Sum256(zipBytes)
	sha := hex.EncodeToString(sum[:])
	begin, berr := h.skillOrCompactDispatch(nil, "skills.market.upload.begin", rawJSON(map[string]any{
		"kind": "skill-archive", "slug": slug, "sizeBytes": len(zipBytes), "sha256": sha, "force": true,
	}))
	if berr != nil {
		return "", berr
	}
	bm := begin.(map[string]any)
	uploadID := bm["uploadId"].(string)

	// Send in 2 chunks (or 1 if tiny) to exercise chunk append.
	mid := len(zipBytes) / 2
	offset := 0
	for _, part := range [][]byte{zipBytes[:mid], zipBytes[mid:]} {
		if len(part) == 0 {
			continue
		}
		_, cerr := h.skillOrCompactDispatch(nil, "skills.market.upload.chunk", rawJSON(map[string]any{
			"uploadId": uploadID, "offset": offset, "dataBase64": base64.StdEncoding.EncodeToString(part),
		}))
		if cerr != nil {
			return uploadID, cerr
		}
		offset += len(part)
	}
	_, c2err := h.skillOrCompactDispatch(nil, "skills.market.upload.commit", rawJSON(map[string]any{
		"uploadId": uploadID, "sha256": sha,
	}))
	return uploadID, c2err
}

func rawJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func statusSkills(t *testing.T, h *Handler) []map[string]any {
	t.Helper()
	out := h.skillsStatus()
	arr, _ := out["skills"].([]map[string]any)
	return arr
}

func findSkillKey(skills []map[string]any, key string) map[string]any {
	for _, s := range skills {
		if s["skillKey"] == key || s["name"] == key {
			return s
		}
	}
	return nil
}

func TestSkillsUploadVisibilityOverwriteUninstallAndCleanup(t *testing.T) {
	home := t.TempDir()
	newSkillHandler := func() *Handler {
		h := &Handler{Home: home, Config: func() *appcfg.Root {
			return &appcfg.Root{Gateway: appcfg.Gateway{AgentWSEnabled: boolPtr(true), Auth: appcfg.GatewayAuth{Token: "t"}}}
		}}
		return h
	}
	hA := newSkillHandler() // replica A writes
	hB := newSkillHandler() // replica B reads status live from shared directory

	start := time.Now()
	uploadID, rerr := uploadSkillVia(t, hA, "my-skill", makeSkillZip(t, "v1-desc", "v1 body"))
	if rerr != nil {
		t.Fatalf("upload failed: %+v", rerr)
	}
	// Other replica status sees skill immediately (well inside <=5s Java window).
	row := findSkillKey(statusSkills(t, hB), "my-skill")
	if row == nil || row["bundled"] != true || row["description"] != "v1-desc" {
		t.Fatalf("skill not visible on other replica in time: %v", row)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("status visibility took >5s: %v", time.Since(start))
	}

	// Overwrite same slug from other replica with force=true semantics.
	_, rerr = uploadSkillVia(t, hB, "my-skill", makeSkillZip(t, "v2-desc", "v2 body"))
	if rerr != nil {
		t.Fatalf("overwrite upload failed: %+v", rerr)
	}
	if row := findSkillKey(statusSkills(t, hA), "my-skill"); row == nil || row["description"] != "v2-desc" {
		t.Fatalf("overwrite not visible on hA: %v", row)
	}

	// Uninstall removes from status on both.
	un, rerr := hA.skillOrCompactDispatch(nil, "skills.uninstall", rawJSON(map[string]any{"slug": "my-skill"}))
	if rerr != nil || un.(map[string]any)["removed"] != true {
		t.Fatalf("uninstall failed: %v %v", un, rerr)
	}
	if findSkillKey(statusSkills(t, hB), "my-skill") != nil {
		t.Fatal("uninstalled skill still in status")
	}

	// Spool directory cleaned of uploadId entries.
	spoolRoot := filepath.Join(home, "state", "agentws-uploads")
	if entries, err := os.ReadDir(spoolRoot); err == nil {
		if len(entries) != 0 {
			t.Fatalf("spool upload dirs leaked: %d (first %s, expected upload %s cleaned)", len(entries), entries[0].Name(), uploadID)
		}
	}
}

func TestSkillsShaMismatchChunkOrderAndCorruptZipRejected(t *testing.T) {
	h := &Handler{Home: t.TempDir()}
	zip1 := makeSkillZip(t, "desc", "body")
	sum := sha256.Sum256(zip1)

	// Out-of-order chunk rejected (offset 10 when file is empty).
	b, berr := h.skillOrCompactDispatch(nil, "skills.market.upload.begin", rawJSON(map[string]any{
		"slug": "order-test", "sizeBytes": len(zip1), "sha256": hex.EncodeToString(sum[:]), "force": true,
	}))
	if berr != nil {
		t.Fatal(berr)
	}
	uid := b.(map[string]any)["uploadId"].(string)
	_, cerr := h.skillOrCompactDispatch(nil, "skills.market.upload.chunk", rawJSON(map[string]any{
		"uploadId": uid, "offset": 10, "dataBase64": base64.StdEncoding.EncodeToString(zip1[:100]),
	}))
	if cerr == nil || cerr.Code != CodeInvalidRequest {
		t.Fatalf("out-of-order chunk accepted: %+v", cerr)
	}
	// Commit before any chunks (size mismatch with sizeBytes) rejected and no skill dir.
	_, cErr := h.skillOrCompactDispatch(nil, "skills.market.upload.commit", rawJSON(map[string]any{
		"uploadId": uid, "sha256": hex.EncodeToString(sum[:]),
	}))
	if cErr == nil {
		t.Fatal("size mismatch commit accepted")
	}

	// Wrong sha256 rejected and skill not installed.
	b2, _ := h.skillOrCompactDispatch(nil, "skills.market.upload.begin", rawJSON(map[string]any{
		"slug": "sha-bad", "sizeBytes": len(zip1), "sha256": hex.EncodeToString(sum[:]), "force": true,
	}))
	uid2 := b2.(map[string]any)["uploadId"].(string)
	_, cerr = h.skillOrCompactDispatch(nil, "skills.market.upload.chunk", rawJSON(map[string]any{
		"uploadId": uid2, "offset": 0, "dataBase64": base64.StdEncoding.EncodeToString(zip1),
	}))
	if cerr != nil {
		t.Fatal(cerr)
	}
	_, cErr = h.skillOrCompactDispatch(nil, "skills.market.upload.commit", rawJSON(map[string]any{
		"uploadId": uid2, "sha256": strings.Repeat("0", 64),
	}))
	if cErr == nil || cErr.Code != CodeInvalidRequest {
		t.Fatalf("bad sha commit accepted: %+v", cErr)
	}
	if findSkillKey(statusSkills(t, h), "sha-bad") != nil {
		t.Fatal("bad sha archive installed skill")
	}

	// Valid sha of non-zip bytes rejected without creating partial skill dir.
	notZip := []byte("this is not a zip archive at all")
	sumNZ := sha256.Sum256(notZip)
	uploadID, rerr := uploadSkillVia(t, h, "corrupt-skill", notZip)
	_ = uploadID
	if rerr == nil {
		t.Fatal("non-zip archive commit succeeded")
	}
	_ = sumNZ
	if findSkillKey(statusSkills(t, h), "corrupt-skill") != nil {
		t.Fatal("corrupt archive left partial skill directory")
	}
}

func TestSkillsConcurrentSameSlugCommitConvergesAtomically(t *testing.T) {
	home := t.TempDir()
	const n = 6
	zips := make([][]byte, n)
	wantBodies := make(map[string]bool)
	for i := 0; i < n; i++ {
		body := fmt.Sprintf("VERSION-%d-END-MARKER", i)
		zips[i] = makeSkillZip(t, fmt.Sprintf("desc-%d", i), body)
		wantBodies[fmt.Sprintf("VERSION-%d-END-MARKER", i)] = true
	}

	h1 := &Handler{Home: home}
	h2 := &Handler{Home: home}
	var wg sync.WaitGroup
	errs := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h := h1
			if i%2 == 1 {
				h = h2
			}
			_, rerr := uploadSkillVia(t, h, "race-skill", zips[i])
			if rerr != nil {
				errs[i] = rerr.Message
			}
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != "" {
			t.Fatalf("commit %d failed: %s", i, e)
		}
	}

	// Final SKILL.md holds exactly ONE complete version's body (never torn).
	raw, err := os.ReadFile(filepath.Join(home, "skills", "race-skill", "SKILL.md"))
	if err != nil {
		t.Fatalf("final SKILL.md missing: %v", err)
	}
	matched := false
	for want := range wantBodies {
		if strings.Contains(string(raw), want+"\n") {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("final SKILL.md not one complete version (torn or wrong content): %s", string(raw))
	}
	// Status has exactly one race-skill entry.
	count := 0
	for _, s := range statusSkills(t, h2) {
		if s["skillKey"] == "race-skill" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("status count for race-skill = %d, want 1", count)
	}
	// No leftover .incoming- unpack dirs in home.
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".incoming-") {
			t.Fatalf("leftover unpack temp dir: %s", e.Name())
		}
	}
}

func TestSessionsCompactBoundaryNextRoundTenantGateAndSessionForward(t *testing.T) {
	ctx := context.Background()
	// Fake OpenAI server returns a compact summary string.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "c1", "object": "chat.completion", "created": 1, "model": "gpt-test",
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "COMPACTED_SUMMARY_TEXT"}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	defer srv.Close()

	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "compact.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ssMain := state.NewSessionStore(db, "main")
	ssB := state.NewSessionStore(db, "sa-b")
	sid := "agent:main:app:20261231-210000"
	if err := ssMain.Ensure(ctx, sid, sid); err != nil {
		t.Fatal(err)
	}
	// Seed enough alternating rows for compaction split.
	for i := 0; i < 12; i++ {
		_, _ = ssMain.Append(ctx, sid, llm.RoleUser, fmt.Sprintf("user turn %d question with enough words to summarize", i))
		_, _ = ssMain.Append(ctx, sid, llm.RoleAssistant, fmt.Sprintf("assistant answer %d detailed explanation text", i))
	}
	cfg := &appcfg.Root{LLMModels: []appcfg.LLMModelConfig{{
		ID: "m1", Provider: "openai", Model: "gpt-test", APIKey: "k",
		BaseURL: srv.URL + "/v1", APIPath: "/chat/completions", Params: appcfg.LLMRequestParams(`{"stream":false}`),
	}}}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"main": {Primary: true, DefaultModel: "m1"}}
	r := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", WorkspaceRoot: home, SessionStore: ssMain}).WithConfig(cfg)}
	if err := r.Load(); err != nil {
		t.Fatalf("runner load: %v", err)
	}

	h := &Handler{Home: home}
	h.Deps.CompactLocalSession = func(ctx context.Context, sessionID string) (bool, string, error) {
		res, err := run.CompactionService(r, ssMain).ManualCompactSession(ctx, sessionID, "agentws")
		if err != nil {
			return false, err.Error(), err
		}
		return res.BoundaryID != "" || res.ReplacedTurns > 0, res.Reason, nil
	}
	h.Deps.SessionAgentID = func(ctx context.Context, s string) (string, error) {
		return ssMain.SessionAgentID(ctx, s)
	}

	out := h.handleSessionsCompactDirect(t, rawJSON(map[string]any{"key": sid}))
	if out["ok"] != true || out["compacted"] != true {
		t.Fatalf("compact failed: %v", out)
	}
	rowID, _, err := ssMain.LatestCompactBoundary(ctx, sid)
	if err != nil || rowID <= 0 {
		t.Fatalf("compact boundary row not present: id=%d err=%v", rowID, err)
	}

	// Next round advances after compact (append a new user message and read back).
	if _, err := ssMain.Append(ctx, sid, llm.RoleUser, "next round after compact"); err != nil {
		t.Fatalf("next round append after compact failed: %v", err)
	}
	newRowID, err := ssMain.LastTranscriptRowID(ctx, sid)
	if err != nil || newRowID <= rowID {
		t.Fatalf("transcript did not advance after compact: before=%d after=%d err=%v", rowID, newRowID, err)
	}

	// Explicit agentId param mismatch and session owner vs key segment gate:
	bSid := "agent:sa-b:app:20261231-220000"
	ssB.Ensure(ctx, bSid, bSid)
	_, bErr := h.skillOrCompactDispatch(nil, "sessions.compact", rawJSON(map[string]any{"key": bSid, "agentId": "main"}))
	if bErr == nil || bErr.Code != CodeInvalidRequest {
		t.Fatalf("agentId vs key mismatch not rejected: %+v", bErr)
	}
	// session row agent_id sa-b but key agent segment main -> ownership mismatch.
	sidCross := "agent:main:app:20261231-owned-cross"
	ssB.Ensure(ctx, sidCross, sidCross)
	_, bErr2 := h.skillOrCompactDispatch(nil, "sessions.compact", rawJSON(map[string]any{"key": sidCross}))
	if bErr2 == nil || bErr2.Code != CodeInvalidRequest || bErr2.Details["reason"] != "tenant_mismatch" {
		t.Fatalf("session ownership mismatch not rejected: %+v", bErr2)
	}

	// Cross-replica session-based forward: runID must be "" (session route, not runId route).
	var fwdRunID, fwdSessionID string
	localCalled := false
	hF := &Handler{Home: home}
	hF.Deps.SessionAgentID = h.Deps.SessionAgentID
	hF.Deps.ForwardInternalOp = func(ctx context.Context, runID, sessionID, op string, body any) (bool, int, []byte, error) {
		fwdRunID, fwdSessionID = runID, sessionID
		return true, 200, []byte(`{"ok":true,"compacted":true,"reason":"remote-owner"}`), nil
	}
	hF.Deps.CompactLocalSession = func(ctx context.Context, sessionID string) (bool, string, error) {
		localCalled = true
		return true, "local", nil
	}
	fout := hF.handleSessionsCompactDirect(t, rawJSON(map[string]any{"key": sid}))
	if fout["ok"] != true || fout["reason"] != "remote-owner" {
		t.Fatalf("forwarded compact response wrong: %v", fout)
	}
	if fwdRunID != "" || fwdSessionID != sid || localCalled {
		t.Fatalf("compact forwarding wrong: runID=%q sessionID=%q localCalled=%v (want runID empty, session routed)", fwdRunID, fwdSessionID, localCalled)
	}
}

func (h *Handler) handleSessionsCompactDirect(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	res, rerr := h.skillOrCompactDispatch(nil, "sessions.compact", raw)
	if rerr != nil {
		t.Fatalf("compact rpc error: %+v", rerr)
	}
	m, _ := res.(map[string]any)
	return m
}
