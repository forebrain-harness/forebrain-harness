package tool

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rc4"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/pdf"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// unixPermsObservable reports whether the platform exposes POSIX permission
// bits through os.FileInfo.Mode().Perm(). Windows does not implement them
// (Mode().Perm() reports 0666/0444 regardless of chmod), so permission
// assertions are skipped there; the underlying write is still exercised.
//
// This is a runtime check rather than a pair of build-tagged files because the
// difference is a value, not a compilation concern -- and two tag-split files
// for one boolean left pkg/tool with test files that had no production file to
// correspond to.
func unixPermsObservable() bool { return runtime.GOOS != "windows" }

func TestIsBlockedReadDevicePath(t *testing.T) {
	tests := []struct {
		name string
		path string
		want bool
	}{
		{name: "zero", path: "/dev/zero", want: true},
		{name: "stdin", path: "/dev/stdin", want: true},
		{name: "proc fd", path: "/proc/self/fd/0", want: true},
		{name: "regular", path: "/tmp/file.txt", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isBlockedReadDevicePath(tt.path); got != tt.want {
				t.Fatalf("isBlockedReadDevicePath(%q)=%v want %v", tt.path, got, tt.want)
			}
		})
	}
}

// WriteFullFileForRoots was a production function that only the tests in this
// package ever called: a thin composition of live code. It lives here, beside
// the one test that calls it, so the production files carry no unused code
// while the tests keep exercising the live functions underneath.
func WriteFullFileForRoots(filePath, content string, roots []string) (string, error) {
	if len(roots) == 0 {
		return "", fmt.Errorf("no roots")
	}
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		return "", fmt.Errorf("file_path required")
	}
	abs, err := ResolveWithinRoots(filePath, roots)
	if err != nil {
		return "", err
	}
	unlock := lockFileWrite(abs)
	defer unlock()
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	if err := atomicWrite(abs, []byte(content), 0o644); err != nil {
		return "", err
	}
	return abs, nil
}

func TestWriteFullFileForRootsPreservesExistingPermissions(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "script.sh")
	if err := os.WriteFile(path, []byte("old\n"), 0o755); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	if _, err := WriteFullFileForRoots(path, "new\n", []string{tmp}); err != nil {
		t.Fatalf("WriteFullFileForRoots: %v", err)
	}

	assertFilePerm(t, path, 0o755)
}

func assertFilePerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if !unixPermsObservable() {
		// Windows does not implement POSIX permission bits; the write itself
		// is still validated by the caller, only the perm comparison is skipped.
		return
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s perm=%#o want %#o", path, got, want)
	}
}

func TestWriteFileApprovalIncludesResolvedPath(t *testing.T) {
	workspace := t.TempDir()
	p := filepath.Join(workspace, "new.txt")
	st := NewState(workspace)
	st.SetPrimaryWorkspaceBoundary("", workspace, nil)
	var resolved string
	st.SetActionHook(func(ctx context.Context, kind string, payload any) (string, bool, error) {
		if kind != "write_file" {
			t.Fatalf("unexpected action kind %q", kind)
		}
		body, ok := payload.(map[string]any)
		if !ok {
			t.Fatalf("unexpected payload type %T", payload)
		}
		resolved, _ = body["resolved_file_path"].(string)
		return "", false, nil
	})
	tool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	if _, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","content":"new"}`); err != nil {
		t.Fatalf("write_file: %v", err)
	}
	if resolved != p {
		t.Fatalf("resolved path=%q want %q", resolved, p)
	}
}

func TestWriteFileAllowedProjectRootIncludesResolvedPath(t *testing.T) {
	workspace := t.TempDir()
	project := t.TempDir()
	p := filepath.Join(project, "new.txt")
	st := NewState(workspace, project)
	st.SetPrimaryWorkspaceBoundary("", workspace, nil)
	var resolved string
	st.SetActionHook(func(ctx context.Context, kind string, payload any) (string, bool, error) {
		if kind != "write_file" {
			t.Fatalf("unexpected action kind %q", kind)
		}
		body, ok := payload.(map[string]any)
		if !ok {
			t.Fatalf("unexpected payload type %T", payload)
		}
		resolved, _ = body["resolved_file_path"].(string)
		return "", false, nil
	})
	tool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	if _, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","content":"new"}`); err != nil {
		t.Fatalf("write_file: %v", err)
	}
	if resolved != p {
		t.Fatalf("resolved path=%q want %q", resolved, p)
	}
}

func TestWriteApprovalPayloadCarriesTheLineCountItReplaces(t *testing.T) {
	tests := []struct {
		name     string
		exists   bool
		existing string
		want     int
	}{
		{name: "absent file", exists: false, want: 0},
		{name: "trailing newline is not a line", exists: true, existing: "a\nb\n", want: 2},
		{name: "empty file", exists: true, existing: "", want: 0},
		{name: "single line without newline", exists: true, existing: "a", want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspace := t.TempDir()
			p := filepath.Join(workspace, "note.txt")
			if tt.exists {
				if err := os.WriteFile(p, []byte(tt.existing), 0o644); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
			}
			st := NewState(workspace)
			st.SetPrimaryWorkspaceBoundary("", workspace, nil)
			var payload map[string]any
			st.SetActionHook(func(ctx context.Context, kind string, body any) (string, bool, error) {
				if kind != "write_file" {
					t.Fatalf("unexpected action kind %q", kind)
				}
				payload, _ = body.(map[string]any)
				return "act-1", true, nil
			})
			tool, err := NewFileWriteTool(st, nil)
			if err != nil {
				t.Fatalf("NewFileWriteTool: %v", err)
			}
			if _, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","content":"new"}`); err == nil {
				t.Fatal("expected requires-action error from approval hook")
			}
			if payload == nil {
				t.Fatal("approval payload not captured")
			}
			if got := payload["existing_lines"]; got != tt.want {
				t.Fatalf("existing_lines=%#v want %d", got, tt.want)
			}
			if payload["content"] != "new" {
				t.Fatalf("payload content mismatch: %#v", payload)
			}
		})
	}
}

func TestWriteFileMarksReadStateAsWrite(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	st := NewState(tmp)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	if _, err := readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`); err != nil {
		t.Fatalf("read_file: %v", err)
	}
	writeTool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	if _, err := writeTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","content":"new"}`); err != nil {
		t.Fatalf("write_file: %v", err)
	}
	rs, ok := st.GetReadState(p)
	if !ok {
		t.Fatal("expected read state after write")
	}
	if rs.TouchKind != "write" {
		t.Fatalf("touch kind=%q want write", rs.TouchKind)
	}
}

func escapeJSONPath(p string) string {
	b, _ := json.Marshal(p)
	return string(b[1 : len(b)-1])
}

func TestFileReadRejectsBinaryExtensionBeforeCachingRead(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "archive.zip")
	if err := os.WriteFile(p, []byte("not actually zip text"), 0o644); err != nil {
		t.Fatalf("write binary extension file: %v", err)
	}
	st := NewState(tmp)
	var observed bool
	st.SetReadObserver(func(context.Context, string, []byte) {
		observed = true
	})
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	_, err = tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "binary") {
		t.Fatalf("err=%v want binary refusal", err)
	}
	if observed {
		t.Fatalf("binary file should not notify read observer")
	}
	if _, ok := st.GetReadState(p); ok {
		t.Fatalf("binary file should not be remembered as read")
	}
}

func TestFileReadRejectsBinaryContentBeforeCachingRead(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "payload.txt")
	if err := os.WriteFile(p, []byte{'h', 'i', 0, 'x'}, 0o644); err != nil {
		t.Fatalf("write binary content file: %v", err)
	}
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	_, err = tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "binary") {
		t.Fatalf("err=%v want binary refusal", err)
	}
	if _, ok := st.GetReadState(p); ok {
		t.Fatalf("binary content should not be remembered as read")
	}
}

func TestFileReadAcceptsNotebookJSONForReadBeforeEdit(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "analysis.ipynb")
	raw := []byte(`{"cells":[{"cell_type":"markdown","source":"old"}],"metadata":{},"nbformat":4,"nbformat_minor":5}`)
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatalf("write notebook: %v", err)
	}
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	if _, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`); err != nil {
		t.Fatalf("read notebook: %v", err)
	}
	if _, ok := st.GetReadState(p); !ok {
		t.Fatalf("notebook should be remembered as read")
	}
}

func TestFileReadStillReadsText(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","offset":1,"limit":1}`)
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	if got.(string) != "2|beta" {
		t.Fatalf("got %q want line-numbered text", got)
	}
}

func TestFileReadOffsetIsZeroBased(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","offset":0,"limit":2}`)
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	if got.(string) != "1|alpha\n2|beta" {
		t.Fatalf("got %q want first two lines", got)
	}
}

func TestFileReadLargeFileAutoPagesWhenLimitMissing(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "big.txt")
	var b strings.Builder
	for i := 0; i < 450; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", 80))
		b.WriteString("\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`"}`)
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	lines := strings.Split(got.(string), "\n")
	if len(lines) != DefaultPageLimit {
		t.Fatalf("lines=%d want %d", len(lines), DefaultPageLimit)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["auto_paged"] != true {
		t.Fatalf("expected auto_paged output, got %#v", completion.Output)
	}
	if completion.Output["limit"] != DefaultPageLimit {
		t.Fatalf("expected limit=%d, got %#v", DefaultPageLimit, completion.Output)
	}
	if completion.Output["next_offset"] != DefaultPageLimit {
		t.Fatalf("expected next_offset=%d, got %#v", DefaultPageLimit, completion.Output)
	}
	if _, ok := completion.Output["estimated_tokens"]; ok {
		t.Fatalf("estimated_tokens must not be exposed: %#v", completion.Output)
	}
}

// TestFileReadSchemaLeavesPathSelectionOptional keeps the schema aligned with
// the handler, which accepts either file_path for one file or paths for a
// list of images. Requiring file_path forced a placeholder path on `paths`
// calls; offset and limit stay optional because resolveReadFileRange treats a
// zero value as "not given".
func TestFileReadSchemaLeavesPathSelectionOptional(t *testing.T) {
	tool, err := NewFileReadTool(NewState(t.TempDir()))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	if required, ok := tool.InputSchema()["required"].([]any); ok && len(required) > 0 {
		t.Fatalf("read_file required = %v, want no required fields", required)
	}
}

// TestFileReadSchemaDocumentsClamping pins that the clamping contract lives in
// the schema the model sees, not only in the notes it gets afterwards: the cap,
// the end-clamped-to-last-page rule and the start-past-end empty read must all
// be knowable before the first call.
func TestFileReadSchemaDocumentsClamping(t *testing.T) {
	tool, err := NewFileReadTool(NewState(t.TempDir()))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	properties, _ := tool.InputSchema()["properties"].(map[string]any)
	if properties == nil {
		t.Fatalf("read_file schema has no properties: %#v", tool.InputSchema())
	}
	field := func(name string) string {
		t.Helper()
		prop, _ := properties[name].(map[string]any)
		desc, _ := prop["description"].(string)
		if desc == "" {
			t.Fatalf("schema property %q has no description: %#v", name, prop)
		}
		return desc
	}
	pages := field("pages")
	for _, want := range []string{"returns through the last page", "at most 5 pages", "returns no pages and names the document's page count"} {
		if !strings.Contains(pages, want) {
			t.Fatalf("pages description %q does not document %q", pages, want)
		}
	}
	if limit := field("limit"); !strings.Contains(limit, "returns through the last line") {
		t.Fatalf("limit description %q does not document the EOF clamp", limit)
	}
	if offset := field("offset"); !strings.Contains(offset, "names the file's line count") {
		t.Fatalf("offset description %q does not document the empty read", offset)
	}
}

func TestFileReadSmallFileWithoutLimitRemainsFullRead(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "small.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`"}`)
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	if got.(string) != "1|alpha\n2|beta" {
		t.Fatalf("got %q want full read", got)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	// Small file under 200 lines: limit is still set to DefaultPageLimit,
	// but clamped to totalLines (2), so auto_paged is false (no more content).
	if completion.Output["auto_paged"] != nil {
		t.Fatalf("small file under 200 lines must not auto page: %#v", completion.Output)
	}
	// Even though we got the full file, limit was applied (then clamped to EOF).
	if completion.Output["limit"] != 2 {
		t.Fatalf("expected limit=2 (clamped to totalLines), got %#v", completion.Output["limit"])
	}
}

func TestFileReadMarksOnlyLoadedSkillMainFile(t *testing.T) {
	root := t.TempDir()
	skillRoot := filepath.Join(root, ".forebrain", "skills", "review")
	skillFile := filepath.Join(skillRoot, "SKILL.md")
	referenceFile := filepath.Join(skillRoot, "references", "guide.md")
	if err := os.MkdirAll(filepath.Dir(referenceFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("# Review\n\nFollow the checklist.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(referenceFile, []byte("reference\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := NewState(root)
	st.ReplaceLoadedSkillCatalog([]LoadedSkill{{Name: "review", RootDir: skillRoot}})
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatal(err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	if _, err := readTool.Handle(ctx, `{"file_path":`+quoteJSON(skillFile)+`}`); err != nil {
		t.Fatal(err)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("skill read recorded no completion")
	}
	if completion.Output["preview_kind"] != "skill" || completion.Output["skill_name"] != "review" || completion.Output["skill_path"] != normalizeRootPath(skillFile) {
		t.Fatalf("skill metadata = %#v", completion.Output)
	}

	referenceCtx := WithToolCompletionCapture(context.Background())
	if _, err := readTool.Handle(referenceCtx, `{"file_path":`+quoteJSON(referenceFile)+`}`); err != nil {
		t.Fatal(err)
	}
	referenceCompletion, ok := ToolCompletionFromContext(referenceCtx)
	if !ok {
		t.Fatal("reference read recorded no completion")
	}
	if referenceCompletion.Output["preview_kind"] == "skill" {
		t.Fatalf("skill reference was mislabeled as a skill load: %#v", referenceCompletion.Output)
	}
}

func TestFileReadPreservesSkillIdentityWhenMainFileFails(t *testing.T) {
	root := t.TempDir()
	skillRoot := filepath.Join(root, ".forebrain", "skills", "missing")
	if err := os.MkdirAll(skillRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillRoot, "SKILL.md")
	st := NewState(root)
	st.ReplaceLoadedSkillCatalog([]LoadedSkill{{Name: "missing", RootDir: skillRoot}})
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithToolCompletionCapture(context.Background())
	if _, err := readTool.Handle(ctx, `{"file_path":`+quoteJSON(skillFile)+`}`); err == nil {
		t.Fatal("missing SKILL.md read unexpectedly succeeded")
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok || completion.Output["skill_name"] != "missing" || completion.Output["skill_path"] != normalizeRootPath(skillFile) {
		t.Fatalf("failed skill read lost identity: %#v, ok=%v", completion, ok)
	}
}

func TestFileReadSmallFileOver200LinesCappedAt200(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "small_but_long.txt")
	var b strings.Builder
	// Small file (each line is short) but with 250 lines.
	for i := 0; i < 250; i++ {
		b.WriteString("line\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`"}`)
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	lines := strings.Split(got.(string), "\n")
	if len(lines) != DefaultPageLimit {
		t.Fatalf("lines=%d want %d (DefaultPageLimit)", len(lines), DefaultPageLimit)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["limit"] != DefaultPageLimit {
		t.Fatalf("expected limit=%d, got %#v", DefaultPageLimit, completion.Output["limit"])
	}
	if completion.Output["auto_paged"] != true {
		t.Fatalf("expected auto_paged=true (250 lines > 200), got %#v", completion.Output["auto_paged"])
	}
	if completion.Output["next_offset"] != DefaultPageLimit {
		t.Fatalf("expected next_offset=%d, got %#v", DefaultPageLimit, completion.Output["next_offset"])
	}
}

func TestFileReadCompletionOutputJSONSafe(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "small.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	ctx := WithToolCompletionCapture(context.Background())
	if _, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`"}`); err != nil {
		t.Fatalf("read text: %v", err)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if _, err := json.Marshal(completion.Output); err != nil {
		t.Fatalf("completion output must marshal: %v", err)
	}
}

func TestFileReadOutsideAllowedRootsReadsWithoutApproval(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	p := filepath.Join(outsideDir, "note.txt")
	if err := os.WriteFile(p, []byte("alpha\n"), 0o644); err != nil {
		t.Fatalf("write outside text: %v", err)
	}
	st := NewState(root)
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		t.Error("reading outside the roots must not raise an approval action")
		return "", false, nil
	})
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolUseID(WithToolCompletionCapture(context.Background()), "read-call-1")
	out, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`"}`)
	if err != nil {
		t.Fatalf("read outside the roots: %v", err)
	}
	if !strings.Contains(fmt.Sprint(out), "alpha") {
		t.Fatalf("unexpected output %q", out)
	}
}

// deny_read is the boundary that survives: it is a policy refusal, not a
// question the operator can be asked.
func TestFileReadOutsideAllowedRootsStillHonorsDenyRead(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	p := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(p, []byte("alpha\n"), 0o644); err != nil {
		t.Fatalf("write outside text: %v", err)
	}
	st := NewState(root)
	st.SetReadPolicy([]string{outsideDir}, nil, nil, root)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	if _, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`); !errors.Is(err, ErrPathReadDenied) {
		t.Fatalf("expected ErrPathReadDenied, got %v", err)
	}
}

// authorizeRead is the shared authorization of every reading tool, so it must
// answer the same path the same way whatever tool name it is asked for: the
// only thing allowed to differ is the name carried by the approval request.
func TestAuthorizeReadMatchesReadFile(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "note.txt")
	if err := os.WriteFile(outside, []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write outside text: %v", err)
	}
	deniedDir := t.TempDir()
	denied := filepath.Join(deniedDir, "secret.txt")
	if err := os.WriteFile(denied, []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write denied text: %v", err)
	}
	inside := filepath.Join(root, "main.go")
	if err := os.WriteFile(inside, []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write inside text: %v", err)
	}

	confined := NewState(root)
	confined.ConfineToRoot(root)
	denying := NewState(root)
	denying.SetReadPolicy([]string{deniedDir}, nil, nil, root)

	for _, tc := range []struct {
		name  string
		state *State
		path  string
	}{
		{name: "inside root", state: confined, path: inside},
		{name: "outside confined root", state: confined, path: outside},
		{name: "deny_read", state: denying, path: denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, readErr := authorizeRead(context.Background(), tc.state, "read_file", tc.path)
			_, lspErr := authorizeRead(context.Background(), tc.state, "lsp", tc.path)
			if (readErr == nil) != (lspErr == nil) {
				t.Fatalf("authorizeRead disagrees with itself: read_file err=%v, lsp err=%v", readErr, lspErr)
			}
			if readErr == nil {
				return
			}
			if !errors.Is(readErr, ErrPathNotAllowed) && !errors.Is(readErr, ErrPathReadDenied) {
				t.Fatalf("read_file err = %v, want ErrPathNotAllowed or ErrPathReadDenied", readErr)
			}
			if errors.Is(lspErr, ErrPathNotAllowed) != errors.Is(readErr, ErrPathNotAllowed) {
				t.Fatalf("error classes differ: read_file=%v lsp=%v", readErr, lspErr)
			}
			if errors.Is(lspErr, ErrPathReadDenied) != errors.Is(readErr, ErrPathReadDenied) {
				t.Fatalf("error classes differ: read_file=%v lsp=%v", readErr, lspErr)
			}
		})
	}

	// A protected FOREBRAIN_HOME path asks through an action whose kind and
	// tool are the reading tool that triggered it, not always read_file.
	home := t.TempDir()
	active := t.TempDir()
	protected := filepath.Join(home, "settings.yaml")
	if err := os.WriteFile(protected, []byte("kind: spark\n"), 0o644); err != nil {
		t.Fatalf("write protected text: %v", err)
	}
	st := NewState(root)
	st.SetPrimaryWorkspaceBoundary(home, active, nil)
	var hookedKind string
	st.SetActionHook(func(_ context.Context, kind string, _ any) (string, bool, error) {
		hookedKind = kind
		return "act-1", true, nil
	})
	for _, toolName := range []string{"read_file", "lsp"} {
		hookedKind = ""
		_, err := authorizeRead(context.Background(), st, toolName, protected)
		var req *RequiresActionError
		if !errors.As(err, &req) {
			t.Fatalf("%s: err = %v, want RequiresActionError", toolName, err)
		}
		if req.ToolName != toolName || req.ActionKind != toolName {
			t.Fatalf("%s: RequiresActionError names %q/%q", toolName, req.ActionKind, req.ToolName)
		}
		if hookedKind != toolName {
			t.Fatalf("%s: action hook saw kind %q", toolName, hookedKind)
		}
	}
}

func TestFileReadOffsetBeyondEOFReturnsMessageNotError(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","offset":100,"limit":10}`)
	if err != nil {
		t.Fatalf("offset beyond EOF must not error: %v", err)
	}
	s := got.(string)
	if !strings.Contains(s, "No content at offset") {
		t.Fatalf("got %q want friendly no-content message", s)
	}

	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["result_lines"] != 0 {
		t.Fatalf("expected result_lines=0, got %#v", completion.Output["result_lines"])
	}
	if completion.Output["total_lines"] != 3 {
		t.Fatalf("expected total_lines=3, got %#v", completion.Output["total_lines"])
	}
	if completion.Output["offset"] != 3 {
		t.Fatalf("expected clamped offset=3, got %#v", completion.Output["offset"])
	}
}

func TestFileReadOffsetAtEOFReturnsMessageNotError(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	// offset == totalLines (3): exactly at EOF, no line to read.
	if _, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","offset":3}`); err != nil {
		t.Fatalf("offset at EOF must not error: %v", err)
	}
}

func TestFileReadLimitBeyondEOFCappedToRemaining(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","offset":1,"limit":1000}`)
	if err != nil {
		t.Fatalf("limit beyond EOF must not error: %v", err)
	}
	// offset=1 (0-based) -> start at line 2; only lines 2-3 remain.
	if got.(string) != "2|beta\n3|gamma" {
		t.Fatalf("got %q want lines 2-3", got)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["limit"] != 2 {
		t.Fatalf("expected limit clamped to 2, got %#v", completion.Output["limit"])
	}
	if completion.Output["result_lines"] != 2 {
		t.Fatalf("expected result_lines=2, got %#v", completion.Output["result_lines"])
	}
}

func TestFileReadNegativeOffsetClampedToZero(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","offset":-5,"limit":2}`)
	if err != nil {
		t.Fatalf("negative offset must not error: %v", err)
	}
	// Clamped to offset=0, so read first two lines.
	if got.(string) != "1|alpha\n2|beta" {
		t.Fatalf("got %q want first two lines", got)
	}
}

func TestFileReadLargeFileLimitCappedToDefaultPageLimit(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "big.txt")
	var b strings.Builder
	for i := 0; i < 450; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", 80))
		b.WriteString("\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	// Request a limit far beyond DefaultPageLimit for a large file.
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","offset":0,"limit":1000}`)
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	lines := strings.Split(got.(string), "\n")
	if len(lines) != DefaultPageLimit {
		t.Fatalf("lines=%d want %d (capped to DefaultPageLimit)", len(lines), DefaultPageLimit)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["limit"] != DefaultPageLimit {
		t.Fatalf("expected limit=%d, got %#v", DefaultPageLimit, completion.Output["limit"])
	}
	if completion.Output["auto_paged"] != true {
		t.Fatalf("expected auto_paged=true for large file, got %#v", completion.Output["auto_paged"])
	}
	if completion.Output["next_offset"] != DefaultPageLimit {
		t.Fatalf("expected next_offset=%d, got %#v", DefaultPageLimit, completion.Output["next_offset"])
	}
}

func TestFileReadLargeFileExplicitLimitWithinDefaultNotCapped(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "big.txt")
	var b strings.Builder
	for i := 0; i < 450; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", 80))
		b.WriteString("\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	// Explicit limit within DefaultPageLimit should be honored as-is.
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","offset":0,"limit":50}`)
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	lines := strings.Split(got.(string), "\n")
	if len(lines) != 50 {
		t.Fatalf("lines=%d want 50", len(lines))
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["limit"] != 50 {
		t.Fatalf("expected limit=50, got %#v", completion.Output["limit"])
	}
	if completion.Output["auto_paged"] != true {
		t.Fatalf("expected auto_paged=true for large file, got %#v", completion.Output["auto_paged"])
	}
	if completion.Output["next_offset"] != 50 {
		t.Fatalf("expected next_offset=50, got %#v", completion.Output["next_offset"])
	}
}

func TestEditFileSerializesConcurrentWritesToSameFile(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "notes.md")
	var src strings.Builder
	for i := 0; i < 64; i++ {
		src.WriteString(fmt.Sprintf("line-%02d: old-%02d\n", i, i))
	}
	if err := os.WriteFile(path, []byte(src.String()), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat source: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	st := NewState(tmp)
	st.RememberRead(path, fi.ModTime(), fi.Size(), raw)
	tool, err := NewFileEditTool(st)
	if err != nil {
		t.Fatalf("NewFileEditTool: %v", err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 64; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			args, _ := json.Marshal(FileEditInput{
				FilePath:   path,
				OldString:  fmt.Sprintf("old-%02d", i),
				NewString:  fmt.Sprintf("new-%02d", i),
				ReplaceAll: false,
			})
			if _, err := tool.Handle(context.Background(), string(args)); err != nil {
				errs <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent edit failed: %v", err)
	}
	outRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	out := string(outRaw)
	for i := 0; i < 64; i++ {
		if strings.Contains(out, fmt.Sprintf("old-%02d", i)) {
			t.Fatalf("lost concurrent edit for old-%02d:\n%s", i, out)
		}
		if !strings.Contains(out, fmt.Sprintf("new-%02d", i)) {
			t.Fatalf("missing concurrent edit for new-%02d:\n%s", i, out)
		}
	}
}

func TestEditFileToleratesTabsVsSpaces(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "foo.go")
	src := "package foo\n\nfunc bar() {\n\tvalue := 1\n\treturn value\n}\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	fi, _ := os.Stat(path)
	raw, _ := os.ReadFile(path)
	st := NewState(tmp)
	st.RememberRead(path, fi.ModTime(), fi.Size(), raw)
	tool, err := NewFileEditTool(st)
	if err != nil {
		t.Fatalf("NewFileEditTool: %v", err)
	}
	// Caller retransmits with 4-space indentation instead of the file's tabs.
	args, _ := json.Marshal(FileEditInput{
		FilePath:  path,
		OldString: "    value := 1\n    return value\n",
		NewString: "    value := 2\n    return value\n",
	})
	if _, err := tool.Handle(context.Background(), string(args)); err != nil {
		t.Fatalf("edit failed (should tolerate tabs vs spaces): %v", err)
	}
	out, _ := os.ReadFile(path)
	if !strings.Contains(string(out), "value := 2") {
		t.Fatalf("edit not applied: %s", out)
	}
	// On-disk tab indentation must be preserved in the replacement.
	if !strings.Contains(string(out), "\tvalue := 2") {
		t.Fatalf("file indentation not preserved as tabs: %q", out)
	}
}

// editFileFixture writes content to a fresh file under dir, records the read a
// real read_file would have left behind, and returns the path plus an edit tool
// bound to that directory's state.
func editFileFixture(t *testing.T, dir, name, content string) (string, *llm.Tool) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path, editFileToolForExistingRead(t, NewState(dir), path)
}

// editFileToolForExistingRead records the file's current bytes as the state's
// read baseline and returns an edit tool bound to that state.
func editFileToolForExistingRead(t *testing.T, st *State, path string) *llm.Tool {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat fixture: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	st.RememberRead(path, fi.ModTime(), fi.Size(), raw)
	tool, err := NewFileEditTool(st)
	if err != nil {
		t.Fatalf("NewFileEditTool: %v", err)
	}
	return tool
}

// runEditFile invokes edit_file with the given texts.
func runEditFile(t *testing.T, ctx context.Context, tool *llm.Tool, path, oldString, newString string, replaceAll bool) (any, error) {
	t.Helper()
	args, err := json.Marshal(FileEditInput{FilePath: path, OldString: oldString, NewString: newString, ReplaceAll: replaceAll})
	if err != nil {
		t.Fatalf("marshal edit args: %v", err)
	}
	return tool.Handle(ctx, string(args))
}

// editFileNoBaseline writes the fixture and returns the path, the state, and an
// edit tool bound to that state — with no read baseline at all, the shape of a
// conversation whose first touch of the file is the edit itself.
func editFileNoBaseline(t *testing.T, dir, name, content string) (string, *State, *llm.Tool) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	st := NewState(dir)
	st.SetPrimaryWorkspaceBoundary("", dir, nil)
	tool, err := NewFileEditTool(st)
	if err != nil {
		t.Fatalf("NewFileEditTool: %v", err)
	}
	return path, st, tool
}

// writeToolNoBaseline returns a write tool over a state with no read baseline,
// for the overwrites a conversation never read first.
func writeToolNoBaseline(t *testing.T, dir string) (*State, *llm.Tool) {
	t.Helper()
	st := NewState(dir)
	st.SetPrimaryWorkspaceBoundary("", dir, nil)
	tool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	return st, tool
}

// TestEditFileWithoutPriorReadSucceedsAndRegistersBaseline pins read-on-edit:
// a conversation that never read the file edits it, and the edit reads the file
// itself — under the same lock, before any write — so the baseline it registers
// is the pre-write bytes. What survives afterwards splits as it does for a real
// read-then-edit: the persisted baseline holds the pre-write bytes, while the
// in-memory one was moved to the edit's own output by RememberWrite.
func TestEditFileWithoutPriorReadSucceedsAndRegistersBaseline(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(t.TempDir(), "history")
	store := resumeProofStore(t, "unread-editor")
	ctx := WithProjectRoot(WithProjectType(WithConversationSessionID(context.Background(), "unread-editor"), "coding"), dir)
	path, st, tool := editFileNoBaseline(t, dir, "notes.md", "alpha\nbeta\n")
	st.SetHistoryDir(hist)
	st.SetReadStateStore(store)
	rec := &recordingFileChanges{}
	st.SetFileChangeRecorder(rec)

	if _, err := runEditFile(t, ctx, tool, path, "beta", "gamma", false); err != nil {
		t.Fatalf("edit without a prior read: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "alpha\ngamma\n" {
		t.Fatalf("file after the unread edit = %q, want the replacement landed", got)
	}

	states := st.ReadStates()
	if len(states) != 1 {
		t.Fatalf("the edit left %d baselines, want the one file it touched", len(states))
	}
	abs := states[0].AbsPath
	persisted, ok, err := store.FileReadStateForSession(ctx, "unread-editor", abs)
	if err != nil || !ok {
		t.Fatalf("persisted baseline for the auto-read: ok=%v err=%v", ok, err)
	}
	if persisted.SHA256 != sha256Hex([]byte("alpha\nbeta\n")) {
		t.Fatalf("persisted baseline SHA = %s, want the pre-write bytes", persisted.SHA256)
	}
	rs, ok := st.GetReadState(abs)
	if !ok {
		t.Fatal("no in-memory baseline after the unread edit")
	}
	if rs.SHA256Hex != sha256Hex([]byte("alpha\ngamma\n")) {
		t.Fatalf("in-memory baseline SHA = %s, want the bytes the edit wrote", rs.SHA256Hex)
	}
	if n := countSnapshots(t, hist); n != 1 {
		t.Fatalf("snapshots = %d, want exactly 1 for the successful write", n)
	}
	if len(rec.got) != 1 {
		t.Fatalf("file changes = %d, want exactly 1", len(rec.got))
	}
}

// TestEditFileWithoutPriorReadBadOldStillNotFound pins that removing the
// must-read gate removes only the gate: an unread edit whose old_string is not
// in the file still fails as a not-found match, writes nothing, and leaves no
// snapshot behind.
func TestEditFileWithoutPriorReadBadOldStillNotFound(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(t.TempDir(), "history")
	path, st, tool := editFileNoBaseline(t, dir, "notes.md", "alpha\nbeta\n")
	st.SetHistoryDir(hist)
	rec := &recordingFileChanges{}
	st.SetFileChangeRecorder(rec)
	ctx := WithConversationSessionID(context.Background(), "unread-miss")

	_, err := runEditFile(t, ctx, tool, path, "delta", "DELTA", false)
	if !errors.Is(err, ErrOldStringNotFound) {
		t.Fatalf("unread edit with a missing old_string err=%v, want ErrOldStringNotFound", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != "alpha\nbeta\n" {
		t.Fatalf("file after the refused unread edit = %q, want it untouched", got)
	}
	if n := countSnapshots(t, hist); n != 0 {
		t.Fatalf("refused unread edit left %d snapshots, want 0", n)
	}
	if len(rec.got) != 0 {
		t.Fatalf("refused unread edit recorded %d file changes, want 0", len(rec.got))
	}
}

// TestEditFileAutoReadThenExternalChangeStillRejected pins the protection the
// gate used to stand in for: the baseline an unread edit takes itself is a real
// one, so a file rewritten behind the conversation's back afterwards — same
// size, same mtime, different bytes — is refused and the external content
// survives.
func TestEditFileAutoReadThenExternalChangeStillRejected(t *testing.T) {
	dir := t.TempDir()
	store := resumeProofStore(t, "auto-external")
	ctx := WithConversationSessionID(context.Background(), "auto-external")
	path, st, tool := editFileNoBaseline(t, dir, "notes.md", "alpha\nbeta\n")
	st.SetReadStateStore(store)

	if _, err := runEditFile(t, ctx, tool, path, "beta", "gamma", false); err != nil {
		t.Fatalf("edit without a prior read: %v", err)
	}
	rs, ok := st.GetReadState(path)
	if !ok {
		t.Fatal("no baseline after the unread edit")
	}
	external := []byte("alpha\nDELTA\n")
	if err := os.WriteFile(path, external, 0o644); err != nil {
		t.Fatal(err)
	}
	// Same size, and the mtime restored to what the edit's own write left: only
	// the content hash can tell the two apart, which is the check this rests on.
	mod := rs.ModTime
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}

	_, err := runEditFile(t, ctx, tool, path, "DELTA", "gamma", false)
	if err == nil || !strings.Contains(err.Error(), "file changed since last read") {
		t.Fatalf("edit after an external change err=%v, want file changed since last read", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(got, external) {
		t.Fatalf("file after the refused edit = %q, want the external content kept", got)
	}
}

// TestEditFileAutoReadConcurrentSameFile pins that the read the edit takes for
// an unread file cannot be raced into a lost edit: 64 concurrent edits, each
// with its own old_string, all land and none is lost.
func TestEditFileAutoReadConcurrentSameFile(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(t.TempDir(), "history")
	const n = 64
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "line %02d marker-%02d\n", i, i)
	}
	path, st, tool := editFileNoBaseline(t, dir, "shared.txt", b.String())
	st.SetHistoryDir(hist)
	ctx := WithConversationSessionID(context.Background(), "concurrent")

	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := runEditFile(t, ctx, tool, path,
				fmt.Sprintf("marker-%02d", i), fmt.Sprintf("MARKER-%02d", i), false)
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent unread edit: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if want, old := fmt.Sprintf("MARKER-%02d", i), fmt.Sprintf("marker-%02d", i); !strings.Contains(string(got), want) || strings.Contains(string(got), old) {
			t.Fatalf("marker %d lost or left unedited; file holds %q", i, got)
		}
	}
}

// TestEditFileToleratesCombinedQuoteAndWhitespaceDifference pins the root cause
// of the failure this plan opened on: the quote-only and whitespace-only
// matchers never composed, so a caller whose old_string differed from disk in
// both dimensions could not match text that was otherwise verbatim.
func TestEditFileToleratesCombinedQuoteAndWhitespaceDifference(t *testing.T) {
	dir := t.TempDir()
	content := "package p\n\nfunc f() {\n\tmsg := “hi”\n\treturn\n}\n"
	path, tool := editFileFixture(t, dir, "combined.go", content)
	_, err := runEditFile(t, context.Background(), tool, path,
		"    msg := \"hi\"\n    return\n",
		"    msg := \"bye\"\n    return\n", false)
	if err != nil {
		t.Fatalf("edit failed (should tolerate quotes and indentation together): %v", err)
	}
	want := "package p\n\nfunc f() {\n\tmsg := “bye”\n\treturn\n}\n"
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if string(got) != want {
		t.Fatalf("content after edit = %q, want %q", got, want)
	}
}

// TestEditFileRejectsAmbiguousNormalizedMatch pins the safety half: a
// normalized match that hits more than one place must be refused rather than
// silently editing whichever candidate the matcher happened to find first.
func TestEditFileRejectsAmbiguousNormalizedMatch(t *testing.T) {
	dir := t.TempDir()
	content := "alpha  beta\nalpha beta\n"
	path, tool := editFileFixture(t, dir, "ambiguous.txt", content)
	_, err := runEditFile(t, context.Background(), tool, path, "alpha\tbeta", "MATCHED", false)
	if err == nil {
		t.Fatal("ambiguous normalized match must be refused")
	}
	if !strings.Contains(err.Error(), "after normalization") || !strings.Contains(err.Error(), "not unique") {
		t.Fatalf("error %q must say the match is not unique after normalization", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("read result: %v", readErr)
	}
	if string(got) != content {
		t.Fatalf("file changed by a refused edit: %q", got)
	}
}

// TestEditFileReplaceAllNormalizedMatches pins the other half of the same
// contract: replace_all covers every candidate of the matching level, and the
// count it reports is what it actually wrote.
func TestEditFileReplaceAllNormalizedMatches(t *testing.T) {
	dir := t.TempDir()
	content := "alpha  beta\nalpha beta\n"
	path, tool := editFileFixture(t, dir, "replace-all.txt", content)
	ctx := WithToolCompletionCapture(context.Background())
	if _, err := runEditFile(t, ctx, tool, path, "alpha\tbeta", "ALPHA BETA", true); err != nil {
		t.Fatalf("replace_all edit failed: %v", err)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["replaced"] != 2 {
		t.Fatalf("replaced = %#v, want 2", completion.Output["replaced"])
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if want := "ALPHA BETA\nALPHA BETA\n"; string(got) != want {
		t.Fatalf("content after replace_all = %q, want %q", got, want)
	}
}

// TestEditFileExactMatchWinsOverNormalizedCandidates protects the compatibility
// contract: an exact match, even when a normalized candidate sits earlier in the
// file, is the one that is edited, so replace_all never widens a write the
// caller did not ask for.
func TestEditFileExactMatchWinsOverNormalizedCandidates(t *testing.T) {
	dir := t.TempDir()
	path, tool := editFileFixture(t, dir, "exact-wins.txt", "alpha  beta\nalpha beta\n")
	if _, err := runEditFile(t, context.Background(), tool, path, "alpha beta", "ALPHA", false); err != nil {
		t.Fatalf("exact edit failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if want := "alpha  beta\nALPHA\n"; string(got) != want {
		t.Fatalf("content = %q, want the exact line replaced only: %q", got, want)
	}
}

// TestEditFileReplaceAllMatchLevels pins what replace_all covers: every exact
// occurrence is one level, refused without the flag and all rewritten with it,
// and an exact match never takes a normalized candidate along with it.
func TestEditFileReplaceAllMatchLevels(t *testing.T) {
	t.Run("multiple exact matches", func(t *testing.T) {
		dir := t.TempDir()
		content := "x = 1\nx = 1\n"
		path, tool := editFileFixture(t, dir, "exact.txt", content)
		_, err := runEditFile(t, context.Background(), tool, path, "x = 1", "y = 1", false)
		if err == nil || !strings.Contains(err.Error(), "not unique") {
			t.Fatalf("replace_all=false must refuse repeated text, got err=%v", err)
		}
		if got, readErr := os.ReadFile(path); readErr != nil || string(got) != content {
			t.Fatalf("content = %q (%v), want the file untouched: %q", got, readErr, content)
		}
		ctx := WithToolCompletionCapture(context.Background())
		if _, err := runEditFile(t, ctx, tool, path, "x = 1", "y = 1", true); err != nil {
			t.Fatalf("replace_all edit failed: %v", err)
		}
		completion, ok := ToolCompletionFromContext(ctx)
		if !ok {
			t.Fatal("expected tool completion capture")
		}
		if completion.Output["replaced"] != 2 {
			t.Fatalf("replaced = %#v, want 2", completion.Output["replaced"])
		}
		if got, readErr := os.ReadFile(path); readErr != nil || string(got) != "y = 1\ny = 1\n" {
			t.Fatalf("content = %q (%v), want both lines replaced", got, readErr)
		}
	})

	t.Run("exact leaves the normalized candidate alone", func(t *testing.T) {
		dir := t.TempDir()
		path, tool := editFileFixture(t, dir, "mixed.txt", "alpha  beta\nalpha beta\n")
		ctx := WithToolCompletionCapture(context.Background())
		if _, err := runEditFile(t, ctx, tool, path, "alpha beta", "ALPHA", true); err != nil {
			t.Fatalf("replace_all edit failed: %v", err)
		}
		completion, ok := ToolCompletionFromContext(ctx)
		if !ok {
			t.Fatal("expected tool completion capture")
		}
		if completion.Output["replaced"] != 1 {
			t.Fatalf("replaced = %#v, want 1", completion.Output["replaced"])
		}
		if got, readErr := os.ReadFile(path); readErr != nil || string(got) != "alpha  beta\nALPHA\n" {
			t.Fatalf("content = %q (%v), want only the exact line replaced", got, readErr)
		}
	})
}

// TestEditFilePreservesLineEndings pins the write-back side of the same
// tolerance: a match that leaned on CRLF/LF normalization must produce the
// disk's own line endings, a span must not swallow the bytes after it, and a
// region whose own line endings are mixed may not be rewritten by a normalized
// match at all.
func TestEditFilePreservesLineEndings(t *testing.T) {
	tests := []struct {
		name       string
		content    string
		oldString  string
		newString  string
		want       string
		wantErrHas string
	}{
		{
			name:      "CRLF file with LF request and trailing spaces",
			content:   "alpha  \r\nbeta\t\r\n",
			oldString: "alpha\nbeta\n",
			newString: "ALPHA\nBETA\n",
			want:      "ALPHA\r\nBETA\r\n",
		},
		{
			name:      "LF file with CRLF request and trailing spaces",
			content:   "alpha  \nbeta\n",
			oldString: "alpha\r\nbeta\r\n",
			newString: "ALPHA\r\nBETA\r\n",
			want:      "ALPHA\nBETA\n",
		},
		{
			name:      "request without the final newline keeps the trailing CRLF",
			content:   "alpha  \r\nbeta\r\n",
			oldString: "alpha\nbeta",
			newString: "ALPHA\nBETA",
			want:      "ALPHA\r\nBETA\r\n",
		},
		{
			name:       "mixed line endings in the matched region are refused",
			content:    "alpha\r\nbeta\n",
			oldString:  "alpha\nbeta\n",
			newString:  "ALPHA\nBETA\n",
			want:       "alpha\r\nbeta\n",
			wantErrHas: "line endings",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path, tool := editFileFixture(t, dir, "eol.txt", test.content)
			_, err := runEditFile(t, context.Background(), tool, path, test.oldString, test.newString, false)
			if test.wantErrHas != "" {
				if err == nil {
					t.Fatal("edit must be refused")
				}
				if !strings.Contains(err.Error(), test.wantErrHas) {
					t.Fatalf("error %q must mention %q", err, test.wantErrHas)
				}
			} else if err != nil {
				t.Fatalf("edit failed: %v", err)
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatalf("read result: %v", readErr)
			}
			if string(got) != test.want {
				t.Fatalf("content = %q, want %q", got, test.want)
			}
		})
	}

	// A mixed-line-ending file stays editable through an exact match: the
	// tolerance is what is refused, not the file.
	t.Run("exact edit still handles mixed line endings", func(t *testing.T) {
		dir := t.TempDir()
		path, tool := editFileFixture(t, dir, "mixed.txt", "alpha\r\nbeta\n")
		if _, err := runEditFile(t, context.Background(), tool, path, "alpha\r\nbeta\n", "ALPHA\r\nBETA\n", false); err != nil {
			t.Fatalf("exact edit of a mixed-line-ending file failed: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read result: %v", err)
		}
		if want := "ALPHA\r\nBETA\n"; string(got) != want {
			t.Fatalf("content = %q, want %q", got, want)
		}
	})
}

// TestEditFileNormalizedSingleLineDoesNotConsumeFollowingBytes protects the
// quote-only matcher: a single-line match must end at the last byte it consumed,
// leaving the trailing whitespace and line ending that follow it alone.
func TestEditFileNormalizedSingleLineDoesNotConsumeFollowingBytes(t *testing.T) {
	dir := t.TempDir()
	path, tool := editFileFixture(t, dir, "quotes.txt", "“x”   \r\nnext\r\n")
	if _, err := runEditFile(t, context.Background(), tool, path, "\"x\"", "\"y\"", false); err != nil {
		t.Fatalf("quote-normalized edit failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if want := "“y”   \r\nnext\r\n"; string(got) != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
}

// TestEditFileWhitespaceSingleLineDoesNotConsumeFollowingBytes is the defect
// this plan fixes: the whitespace matcher ended a match at the start of the next
// normalized token, so it swallowed the following CR and rewrote the line
// ending as a lone LF.
func TestEditFileWhitespaceSingleLineDoesNotConsumeFollowingBytes(t *testing.T) {
	dir := t.TempDir()
	path, tool := editFileFixture(t, dir, "whitespace.txt", "a  b\r\nnext\r\n")
	if _, err := runEditFile(t, context.Background(), tool, path, "a b", "A B", false); err != nil {
		t.Fatalf("whitespace-normalized edit failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if want := "A B\r\nnext\r\n"; string(got) != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
}

// snapshotTestState builds the state a rewind-aware edit runs against: a
// history dir that records pre-write snapshots, a file-change ledger, and the
// conversation the snapshots are filed under.
func snapshotTestState(t *testing.T, dir, hist string) (*State, *recordingFileChanges, context.Context) {
	t.Helper()
	st := NewState(dir)
	st.SetPrimaryWorkspaceBoundary("", dir, nil)
	st.SetHistoryDir(hist)
	rec := &recordingFileChanges{}
	st.SetFileChangeRecorder(rec)
	return st, rec, WithProjectRoot(WithProjectType(WithConversationSessionID(context.Background(), "parent"), "coding"), dir)
}

// TestEditFileFailedMatchDoesNotWriteSnapshot pins the recovery half of the
// contract: a match, uniqueness or line-ending failure never writes the target
// and never leaves a rewind snapshot behind, because nothing was written.
func TestEditFileFailedMatchDoesNotWriteSnapshot(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		oldString string
		newString string
		wantErr   []string
	}{
		{
			name:      "no match",
			content:   "alpha\n",
			oldString: "delta",
			newString: "DELTA",
			wantErr:   []string{"old_string not found", "no changes were written", "Re-read"},
		},
		{
			name:      "ambiguous normalized match",
			content:   "alpha  beta\nalpha beta\n",
			oldString: "alpha\tbeta",
			newString: "MATCHED",
			wantErr:   []string{"after normalization"},
		},
		{
			name:      "mixed line endings refused",
			content:   "alpha\r\nbeta\n",
			oldString: "alpha\nbeta\n",
			newString: "ALPHA\nBETA\n",
			wantErr:   []string{"line endings"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			hist := filepath.Join(t.TempDir(), "history")
			st, rec, ctx := snapshotTestState(t, dir, hist)
			path := filepath.Join(dir, "target.txt")
			if err := os.WriteFile(path, []byte(test.content), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			tool := editFileToolForExistingRead(t, st, path)
			_, err := runEditFile(t, ctx, tool, path, test.oldString, test.newString, false)
			if err == nil {
				t.Fatal("edit must be refused")
			}
			for _, want := range test.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q must mention %q", err, want)
				}
			}
			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatalf("read result: %v", readErr)
			}
			if string(got) != test.content {
				t.Fatalf("file changed by a refused edit: %q", got)
			}
			if n := countSnapshots(t, hist); n != 0 {
				t.Fatalf("refused edit left %d snapshots, want 0", n)
			}
			if len(rec.got) != 0 {
				t.Fatalf("refused edit recorded %d file changes, want 0", len(rec.got))
			}
		})
	}

	t.Run("no match wraps the sentinel", func(t *testing.T) {
		dir := t.TempDir()
		st, _, _ := snapshotTestState(t, dir, "")
		path := filepath.Join(dir, "target.txt")
		if err := os.WriteFile(path, []byte("alpha\n"), 0o644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		tool := editFileToolForExistingRead(t, st, path)
		_, err := runEditFile(t, context.Background(), tool, path, "delta", "DELTA", false)
		if !errors.Is(err, ErrOldStringNotFound) {
			t.Fatalf("error %v must wrap ErrOldStringNotFound", err)
		}
	})
}

// TestEditFileNoMatchAfterOwnWriteDoesNotClaimUnchangedSinceRead pins the fact
// a no-match error may state. A successful edit moves the edit baseline to the
// bytes it wrote (RememberWrite), so the file on disk is no longer the one the
// last read_file returned: an error that says it is unchanged since that read
// would send the model looking for an external edit that never happened — the
// same false fact this tool no longer lets the run layer add.
func TestEditFileNoMatchAfterOwnWriteDoesNotClaimUnchangedSinceRead(t *testing.T) {
	dir := t.TempDir()
	path, tool := editFileFixture(t, dir, "target.txt", "alpha\n")
	if _, err := runEditFile(t, context.Background(), tool, path, "alpha", "beta", false); err != nil {
		t.Fatalf("first edit failed: %v", err)
	}
	_, err := runEditFile(t, context.Background(), tool, path, "delta", "DELTA", false)
	if err == nil {
		t.Fatal("second edit must be refused")
	}
	if !errors.Is(err, ErrOldStringNotFound) {
		t.Fatalf("error %v must wrap ErrOldStringNotFound", err)
	}
	if !strings.Contains(err.Error(), "no changes were written") {
		t.Fatalf("error %q must say nothing was written", err)
	}
	if strings.Contains(err.Error(), "unchanged since your last read_file") {
		t.Fatalf("error %q must not claim the file is unchanged since the last read: the successful edit changed it", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("read result: %v", readErr)
	}
	if string(got) != "beta\n" {
		t.Fatalf("content = %q, want the successful edit's bytes and the refused edit's nothing", got)
	}
}

// countSnapshots counts the .snapshot files a history dir holds.
func countSnapshots(t *testing.T, hist string) int {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(hist, "*", "*", "*.snapshot"))
	if err != nil {
		t.Fatalf("glob snapshots: %v", err)
	}
	return len(matches)
}

// TestEditFileSuccessfulMatchWritesOneSnapshot protects the other side: a write
// that does land keeps exactly one pre-write snapshot holding the bytes it
// replaced, and exactly one ledger row.
func TestEditFileSuccessfulMatchWritesOneSnapshot(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(t.TempDir(), "history")
	st, rec, ctx := snapshotTestState(t, dir, hist)
	content := "package foo\n\nfunc bar() {\n\tvalue := 1\n}\n"
	path := filepath.Join(dir, "foo.go")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	tool := editFileToolForExistingRead(t, st, path)
	if _, err := runEditFile(t, ctx, tool, path, "    value := 1\n", "    value := 2\n", false); err != nil {
		t.Fatalf("edit failed: %v", err)
	}
	snapshots, err := filepath.Glob(filepath.Join(hist, "*", "*", "*.snapshot"))
	if err != nil {
		t.Fatalf("glob snapshots: %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("snapshots = %d, want exactly 1", len(snapshots))
	}
	snapshot, err := os.ReadFile(snapshots[0])
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if string(snapshot) != content {
		t.Fatalf("snapshot = %q, want the pre-write bytes %q", snapshot, content)
	}
	if len(rec.got) != 1 {
		t.Fatalf("file changes = %d, want exactly 1", len(rec.got))
	}
	if rec.got[0].BeforeSnapshot != snapshots[0] {
		t.Fatalf("recorded snapshot %q, want %q", rec.got[0].BeforeSnapshot, snapshots[0])
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	if want := "package foo\n\nfunc bar() {\n\tvalue := 2\n}\n"; string(got) != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
}

// An edit approval carries the diff the engine computed, not the two texts a
// card would have to guess from: the line counts are the engine's, and the one
// hunk it ships is bounded so a stored payload stays small. The card that draws
// it (frontend/src/lib/approvalGates.ts) shows these rows verbatim.
func TestEditFileApprovalPayloadCarriesEngineDiff(t *testing.T) {
	tests := []struct {
		name        string
		fileContent string
		oldString   string
		newString   string
		wantAdded   int
		wantRemoved int
		// bodyRows is the number of hunk body lines the payload may carry.
		wantMaxBodyRows int
		wantDiffLines   []string
	}{
		{
			name:            "one line replaced, context around it",
			fileContent:     "a\nb\nc\n",
			oldString:       "a\nb\nc",
			newString:       "a\nB\nc",
			wantAdded:       1,
			wantRemoved:     1,
			wantMaxBodyRows: 40,
			wantDiffLines:   []string{"-b", "+B"},
		},
		{
			name:            "twenty new lines are twenty added lines",
			fileContent:     "x\n",
			oldString:       "x",
			newString:       strings.TrimSuffix(strings.Repeat("fresh-line\n", 20), "\n"),
			wantAdded:       20,
			wantRemoved:     1,
			wantMaxBodyRows: 40,
			wantDiffLines:   []string{"-x", "+fresh-line"},
		},
		{
			// The counts describe the whole edit even when the payload can only
			// carry the head of it: that is what the bound is for.
			name:            "a large replacement keeps full counts and a bounded hunk",
			fileContent:     "x\n",
			oldString:       "x",
			newString:       strings.TrimSuffix(strings.Repeat("wide-line\n", 100), "\n"),
			wantAdded:       100,
			wantRemoved:     1,
			wantMaxBodyRows: 40,
			wantDiffLines:   []string{"-x", "+wide-line"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workspace := t.TempDir()
			path := filepath.Join(workspace, "note.txt")
			if err := os.WriteFile(path, []byte(tt.fileContent), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatalf("stat fixture: %v", err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			st := NewState(workspace)
			st.RememberRead(path, fi.ModTime(), fi.Size(), raw)
			var payload map[string]any
			st.SetActionHook(func(_ context.Context, kind string, body any) (string, bool, error) {
				if kind != "edit_file" {
					t.Fatalf("unexpected action kind %q", kind)
				}
				payload, _ = body.(map[string]any)
				return "act-edit", true, nil
			})
			editTool, err := NewFileEditTool(st)
			if err != nil {
				t.Fatalf("NewFileEditTool: %v", err)
			}
			args, _ := json.Marshal(FileEditInput{FilePath: path, OldString: tt.oldString, NewString: tt.newString})
			_, err = editTool.Handle(context.Background(), string(args))
			var required *RequiresActionError
			if !errors.As(err, &required) {
				t.Fatalf("expected the gate to ask for this edit, got %v", err)
			}
			if payload == nil {
				t.Fatal("approval hook captured no payload")
			}
			if got := payload["added_lines"]; got != tt.wantAdded {
				t.Fatalf("added_lines = %v, want %d", got, tt.wantAdded)
			}
			if got := payload["removed_lines"]; got != tt.wantRemoved {
				t.Fatalf("removed_lines = %v, want %d", got, tt.wantRemoved)
			}
			// The tools' own inputs stay verbatim: they are what the edit runs.
			if payload["old_string"] != tt.oldString || payload["new_string"] != tt.newString {
				t.Fatalf("the edit's own inputs must not be rewritten: %#v", payload)
			}
			diff, _ := payload["unified_diff"].(string)
			if !strings.HasPrefix(diff, "@@") {
				t.Fatalf("unified_diff must start at a hunk header, got %q", diff)
			}
			for _, want := range tt.wantDiffLines {
				if !strings.Contains(diff, "\n"+want) {
					t.Fatalf("unified_diff missing %q:\n%s", want, diff)
				}
			}
			// The context line after the change stays a context line: the
			// card's rows are told apart by the sign in their own slot.
			if tt.name == "one line replaced, context around it" && !strings.Contains(diff, "\n c") {
				t.Fatalf("the trailing context line is missing:\n%s", diff)
			}
			rows := strings.Split(strings.TrimSuffix(diff, "\n"), "\n")
			if len(rows)-1 > tt.wantMaxBodyRows {
				t.Fatalf("hunk carries %d body rows, want at most %d", len(rows)-1, tt.wantMaxBodyRows)
			}
			if len(diff) > 6<<10 {
				t.Fatalf("the hunk is %d bytes; a stored payload must stay small", len(diff))
			}
		})
	}
}

// editDiagStub records the code-intelligence calls the edit tools make and
// answers DidWrite with a canned delta. It embeds nopCodeIntel for the rest of
// the port.
type editDiagStub struct {
	nopCodeIntel
	delta     DiagnosticsDelta
	calls     []editDiagCall
	runShells int
}

type editDiagCall struct {
	sid     string
	changes []FileChange
}

func (s *editDiagStub) DidWrite(ctx context.Context, agentSessionID string, changes []FileChange) DiagnosticsDelta {
	recorded := append([]FileChange(nil), changes...)
	for i := range recorded {
		recorded[i].Before = append([]byte(nil), recorded[i].Before...)
		recorded[i].After = append([]byte(nil), recorded[i].After...)
	}
	s.calls = append(s.calls, editDiagCall{sid: agentSessionID, changes: recorded})
	return s.delta
}

func (s *editDiagStub) DidRunShell(ctx context.Context) { s.runShells++ }

func TestWriteFileReportsDiagnostics(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "note.txt")
	st := NewState(tmp)
	stub := &editDiagStub{delta: DiagnosticsDelta{
		Text:    "<diagnostics>\n1 new problem after this edit (gopls)\n</diagnostics>",
		Summary: event.LSPDiagnosticsSummary{New: 1, Files: 1},
	}}
	tool, err := NewFileWriteTool(st, &AgentToolRuntime{CodeIntel: stub})
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	ctx := llm.WithAgentSessionID(WithToolCompletionCapture(context.Background()), "sess-diag")
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","content":"body\n"}`)
	if err != nil {
		t.Fatalf("write_file: %v", err)
	}
	want := "ok\n\n<diagnostics>\n1 new problem after this edit (gopls)\n</diagnostics>"
	if got.(string) != want {
		t.Fatalf("result=%q want %q", got, want)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if _, ok := completion.Output["lsp_diagnostics"]; !ok {
		t.Fatalf("expected lsp_diagnostics on output, got %#v", completion.Output)
	}
	if len(stub.calls) != 1 {
		t.Fatalf("DidWrite calls=%d want 1", len(stub.calls))
	}
	call := stub.calls[0]
	if call.sid != "sess-diag" {
		t.Fatalf("agent session id=%q want sess-diag", call.sid)
	}
	if len(call.changes) != 1 {
		t.Fatalf("changes=%d want 1", len(call.changes))
	}
	if call.changes[0].AbsPath != p {
		t.Fatalf("change path=%q want %q", call.changes[0].AbsPath, p)
	}
	if call.changes[0].Before != nil {
		t.Fatalf("new file Before=%q want nil", call.changes[0].Before)
	}
	if string(call.changes[0].After) != "body\n" {
		t.Fatalf("change After=%q want %q", call.changes[0].After, "body\n")
	}

	// Overwriting the same file reports the previous content as Before.
	stub.calls = nil
	got, err = tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","content":"replaced\n"}`)
	if err != nil {
		t.Fatalf("overwrite write_file: %v", err)
	}
	if got.(string) != want {
		t.Fatalf("overwrite result=%q want %q", got, want)
	}
	if len(stub.calls) != 1 || string(stub.calls[0].changes[0].Before) != "body\n" {
		t.Fatalf("overwrite Before: %+v", stub.calls)
	}
	if string(stub.calls[0].changes[0].After) != "replaced\n" {
		t.Fatalf("overwrite After=%q", stub.calls[0].changes[0].After)
	}
}

func TestWriteFileWithoutCodeIntelUnchanged(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "plain.txt")
	st := NewState(tmp)
	tool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	ctx := WithToolCompletionCapture(context.Background())
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","content":"plain\n"}`)
	if err != nil {
		t.Fatalf("write_file: %v", err)
	}
	if got.(string) != "ok" {
		t.Fatalf("result=%q want ok", got)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if _, ok := completion.Output["lsp_diagnostics"]; ok {
		t.Fatalf("lsp_diagnostics must stay absent: %#v", completion.Output)
	}
}

func TestEditFileReportsDiagnostics(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "edit.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	st := NewState(tmp)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	if _, err := readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`); err != nil {
		t.Fatalf("read_file: %v", err)
	}
	stub := &editDiagStub{delta: DiagnosticsDelta{
		Text:    "<diagnostics>\n1 new problem after this edit (gopls)\n</diagnostics>",
		Summary: event.LSPDiagnosticsSummary{New: 1, Files: 1},
	}}
	tool, err := NewFileEditToolWithOptions(st, FileEditOptions{CodeIntel: stub})
	if err != nil {
		t.Fatalf("NewFileEditToolWithOptions: %v", err)
	}
	ctx := llm.WithAgentSessionID(WithToolCompletionCapture(context.Background()), "sess-edit-diag")
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","old_string":"beta","new_string":"gamma"}`)
	if err != nil {
		t.Fatalf("edit_file: %v", err)
	}
	want := "ok\n\n<diagnostics>\n1 new problem after this edit (gopls)\n</diagnostics>"
	if got.(string) != want {
		t.Fatalf("result=%q want %q", got, want)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if _, ok := completion.Output["lsp_diagnostics"]; !ok {
		t.Fatalf("expected lsp_diagnostics on output, got %#v", completion.Output)
	}
	if len(stub.calls) != 1 {
		t.Fatalf("DidWrite calls=%d want 1", len(stub.calls))
	}
	call := stub.calls[0]
	if call.sid != "sess-edit-diag" {
		t.Fatalf("agent session id=%q", call.sid)
	}
	if string(call.changes[0].Before) != "alpha\nbeta\n" {
		t.Fatalf("Before=%q want pre-edit content", call.changes[0].Before)
	}
	if string(call.changes[0].After) != "alpha\ngamma\n" {
		t.Fatalf("After=%q want post-edit content", call.changes[0].After)
	}
}

func TestEditFileEmptyDeltaAddsNothing(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "clean.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	st := NewState(tmp)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	if _, err := readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`); err != nil {
		t.Fatalf("read_file: %v", err)
	}
	stub := &editDiagStub{}
	tool, err := NewFileEditToolWithOptions(st, FileEditOptions{CodeIntel: stub})
	if err != nil {
		t.Fatalf("NewFileEditToolWithOptions: %v", err)
	}
	ctx := WithToolCompletionCapture(context.Background())
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(p)+`","old_string":"beta","new_string":"gamma"}`)
	if err != nil {
		t.Fatalf("edit_file: %v", err)
	}
	if got.(string) != "ok" {
		t.Fatalf("result=%q want ok", got)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if _, ok := completion.Output["lsp_diagnostics"]; ok {
		t.Fatalf("lsp_diagnostics must stay absent: %#v", completion.Output)
	}
	if len(stub.calls) != 1 {
		t.Fatalf("DidWrite still runs once, calls=%d", len(stub.calls))
	}
}

func TestApplyPatchReportsDiagnosticsOnce(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	st := NewState(root)
	mustWriteFile(t, filepath.Join(root, "a.txt"), "a-one\n")
	mustWriteFile(t, filepath.Join(root, "b.txt"), "b-one\n")
	mustWriteFile(t, filepath.Join(root, "gone.txt"), "delete me\n")
	mustWriteFile(t, filepath.Join(root, "old.txt"), "old\n")
	stub := &editDiagStub{delta: DiagnosticsDelta{
		Text:    "<diagnostics>\n2 new problems after this edit (gopls)\n</diagnostics>",
		Summary: event.LSPDiagnosticsSummary{New: 2, Files: 2},
	}}
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg:       &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
		CodeIntel: stub,
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	cmd := `apply_patch <<'PATCH'
*** Begin Patch
*** Update File: a.txt
@@
-a-one
+a-two
*** Update File: b.txt
@@
-b-one
+b-two
*** Delete File: gone.txt
*** Update File: old.txt
*** Move to: nested/new.txt
@@
-old
+new
*** End Patch
PATCH`
	args, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		t.Fatalf("encode args: %v", err)
	}
	ctx := llm.WithAgentSessionID(WithToolCompletionCapture(context.Background()), "sess-patch-diag")
	got, err := tool.Handle(ctx, string(args))
	if err != nil {
		t.Fatalf("apply_patch: %v", err)
	}
	if len(stub.calls) != 1 {
		t.Fatalf("DidWrite calls=%d want 1 (one patch shares one wait window)", len(stub.calls))
	}
	byPath := map[string]FileChange{}
	for _, ch := range stub.calls[0].changes {
		byPath[ch.AbsPath] = ch
	}
	if len(byPath) != 5 {
		t.Fatalf("changes=%d want 5 (a, b, delete, move source, move target): %+v", len(byPath), stub.calls[0].changes)
	}
	if c := byPath[filepath.Join(root, "a.txt")]; string(c.Before) != "a-one\n" || string(c.After) != "a-two\n" {
		t.Fatalf("a.txt change: %+v", c)
	}
	if c := byPath[filepath.Join(root, "b.txt")]; string(c.Before) != "b-one\n" || string(c.After) != "b-two\n" {
		t.Fatalf("b.txt change: %+v", c)
	}
	if c := byPath[filepath.Join(root, "gone.txt")]; string(c.Before) != "delete me\n" || c.After != nil {
		t.Fatalf("deleted change: %+v", c)
	}
	if c := byPath[filepath.Join(root, "old.txt")]; string(c.Before) != "old\n" || c.After != nil {
		t.Fatalf("move source change: %+v", c)
	}
	if c := byPath[filepath.Join(root, "nested", "new.txt")]; c.Before != nil || string(c.After) != "new\n" {
		t.Fatalf("move target change: %+v", c)
	}
	if stub.calls[0].sid != "sess-patch-diag" {
		t.Fatalf("agent session id=%q", stub.calls[0].sid)
	}
	var payload struct {
		Stdout string `json:"stdout"`
	}
	if err := json.Unmarshal([]byte(got.(string)), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if !strings.HasSuffix(strings.TrimSpace(payload.Stdout), "</diagnostics>") {
		t.Fatalf("stdout must end with the diagnostics text: %q", payload.Stdout)
	}
	if !strings.Contains(payload.Stdout, "2 new problems after this edit") {
		t.Fatalf("stdout missing diagnostics text: %q", payload.Stdout)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if _, ok := completion.Output["lsp_diagnostics"]; !ok {
		t.Fatalf("expected lsp_diagnostics on completion output: %#v", completion.Output)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(got.(string)), &raw); err != nil {
		t.Fatalf("decode raw payload: %v", err)
	}
	if _, ok := raw["lsp_diagnostics"]; !ok {
		t.Fatalf("expected lsp_diagnostics on returned payload: %#v", raw)
	}
}

// recordingFileChanges captures the file-change rows the file tools report.
type recordingFileChanges struct {
	mu  sync.Mutex
	got []state.FileChange
}

func (r *recordingFileChanges) RecordFileChange(_ context.Context, c state.FileChange) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, c)
	return nil
}

// TestFileToolsRecordChangesForRewind pins Step 2: every file-tool write — an
// overwrite, a create — reports a ledger row stamped with the conversation,
// run and anchor the context carries, and the pre-write snapshot lands under
// the conversation's own directory. A subagent resolves to its parent
// conversation, so its writes are recorded there.
func TestFileToolsRecordChangesForRewind(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(t.TempDir(), "history")
	a := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(a, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := NewState(dir)
	st.SetPrimaryWorkspaceBoundary("", dir, nil)
	st.SetHistoryDir(hist)
	rec := &recordingFileChanges{}
	st.SetFileChangeRecorder(rec)

	ctx := WithConversationSessionID(context.Background(), "parent")
	ctx = llm.WithAgentSessionID(ctx, "worker")
	ctx = WithRunID(ctx, "run-1")
	ctx = WithTurnAnchorMessageID(ctx, 42)
	ctx = WithProjectRoot(WithProjectType(ctx, "coding"), dir)

	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(a)+`"}`); err != nil {
		t.Fatalf("read_file: %v", err)
	}
	writeTool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(a)+`","content":"new\n"}`); err != nil {
		t.Fatalf("write_file overwrite: %v", err)
	}
	b := filepath.Join(dir, "b.txt")
	if _, err := writeTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(b)+`","content":"b\n"}`); err != nil {
		t.Fatalf("write_file create: %v", err)
	}

	if len(rec.got) != 2 {
		t.Fatalf("recorded changes = %d, want 2", len(rec.got))
	}
	over := rec.got[0]
	if over.SessionID != "parent" || over.RunID != "run-1" || over.AnchorMessageID != 42 {
		t.Fatalf("overwrite change identity = %+v", over)
	}
	if !over.ExistedBefore || over.Deleted {
		t.Fatalf("overwrite change flags = %+v, want existed, not deleted", over)
	}
	if over.BeforeSnapshot == "" || !strings.Contains(over.BeforeSnapshot, string(filepath.Separator)+"parent"+string(filepath.Separator)) {
		t.Fatalf("overwrite snapshot %q is not under the conversation directory", over.BeforeSnapshot)
	}
	if raw, err := os.ReadFile(over.BeforeSnapshot); err != nil || string(raw) != "old\n" {
		t.Fatalf("overwrite snapshot content = %q, %v; want the pre-write bytes", raw, err)
	}
	created := rec.got[1]
	if created.ExistedBefore || created.BeforeSnapshot != "" {
		t.Fatalf("created-file change = %+v, want existed_before false and no snapshot", created)
	}
	if created.SessionID != "parent" {
		t.Fatalf("a subagent's write recorded under session %q, want the parent conversation", created.SessionID)
	}
}

// writeTestPNG writes a small, real PNG (the given size) to a temp file and
// returns its path and bytes.
func writeTestPNG(t *testing.T, dir string, w, h int) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 40), G: uint8(y * 40), B: 0x20, A: 0xff})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	path := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return path, buf.Bytes()
}

// writeNoiseTestPNG writes a deterministic incompressible PNG (random pixels
// barely compress, so the file is roughly w*h*4 bytes) — the fixture that
// forces the downscale path once a budget below the file size applies.
func writeNoiseTestPNG(t *testing.T, dir string, w, h int) (string, []byte) {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	buf := make([]byte, 4*w*h)
	if _, err := rng.Read(buf); err != nil {
		t.Fatalf("noise: %v", err)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := 4 * (y*w + x)
			img.Set(x, y, color.RGBA{R: buf[i], G: buf[i+1], B: buf[i+2], A: 0xff})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	path := filepath.Join(dir, "noise.png")
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return path, out.Bytes()
}

// TestAppendPDFPagePartDegradesUnsendablePage pins the read_file PDF sibling
// of the MCP image-block fix: a page whose part cannot be built (here 4 MiB of
// non-decodable bytes over the per-part budget) becomes a text line naming
// the stored PNG and the reason, so one bad page never costs the note or the
// pages that did encode.
func TestAppendPDFPagePartDegradesUnsendablePage(t *testing.T) {
	tmp := t.TempDir()
	_, goodPNG := writeTestPNG(t, tmp, 2, 2)

	var parts []llm.ContentPart
	parts = appendPDFPagePart(parts, filepath.Join(tmp, "page-1.png"), pdf.Page{Number: 1, PNG: goodPNG, Width: 2, Height: 2})
	if len(parts) != 1 || parts[0].Type != llm.ContentTypeImageBase64 {
		t.Fatalf("good page did not produce an image part: %#v", parts)
	}

	// Over the 3 MiB budget, so the downscale path runs and image.Decode
	// rejects the bytes — the decode-branch failure of ImagePartWithin.
	badPath := filepath.Join(tmp, "page-2.png")
	parts = appendPDFPagePart(parts, badPath, pdf.Page{Number: 2, PNG: bytes.Repeat([]byte{0x00}, 4<<20), Width: 64, Height: 64})
	if len(parts) != 2 {
		t.Fatalf("bad page dropped the good page's part: %#v", parts)
	}
	if parts[1].Type != llm.ContentTypeText {
		t.Fatalf("bad page did not degrade to a text part: %#v", parts)
	}
	if !strings.Contains(parts[1].Text, "was not sent as an image") || !strings.Contains(parts[1].Text, badPath) {
		t.Fatalf("degraded page line missing path/reason: %q", parts[1].Text)
	}
}

// TestFileReadReturnsImagePartsForImageFile pins that read_file hands the
// model a text note plus a real image part, and that the image part is the
// file's own bytes (base64, image/png).
func TestFileReadReturnsImagePartsForImageFile(t *testing.T) {
	tmp := t.TempDir()
	path, raw := writeTestPNG(t, tmp, 4, 4)
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(path)+`"}`)
	if err != nil {
		t.Fatalf("read image: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok {
		t.Fatalf("read_file returned %T, want []llm.ContentPart", got)
	}
	if len(parts) != 2 {
		t.Fatalf("parts=%d want 2 (note + image)", len(parts))
	}
	if parts[0].Type != llm.ContentTypeText || !strings.Contains(parts[0].Text, "image 4x4") {
		t.Fatalf("first part = %#v, want a note naming the 4x4 image", parts[0])
	}
	if parts[1].Type != llm.ContentTypeImageBase64 || parts[1].MIMEType != "image/png" {
		t.Fatalf("image part = %#v, want image/png image_base64", parts[1])
	}
	decoded, err := base64.StdEncoding.DecodeString(parts[1].ImageBase64)
	if err != nil {
		t.Fatalf("decode image base64: %v", err)
	}
	if !bytes.Equal(decoded, raw) {
		t.Fatal("image part bytes differ from the file")
	}
}

// testLossyWebpHex is a real 7×3 lossy WebP file, its dimensions read back from
// the encoded bytes with macOS `sips -g pixelWidth -g pixelHeight`.
const testLossyWebpHex = "52494646300000005745425056503820240000005001009d012a07000300" +
	"01402625004e802ea000fefb2e4bc5dd88e327875553d7dfa000"

// writeTestWebP writes the 7×3 lossy WebP fixture into dir.
func writeTestWebP(t *testing.T, dir string) (string, []byte) {
	t.Helper()
	raw, err := hex.DecodeString(testLossyWebpHex)
	if err != nil {
		t.Fatalf("fixture is not valid hex: %v", err)
	}
	path := filepath.Join(dir, "shot.webp")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write webp: %v", err)
	}
	return path, raw
}

// TestFileReadStatesTheRealSizeOfAWebp pins the fix for a WebP read reporting
// "image 0x0". Go has no WebP decoder, and a WebP is sent to a provider
// verbatim, so its dimensions have to come from the file's own header — both
// the model note and the surface event state a WebP's real size, because 0×0
// was a false fact on both.
func TestFileReadStatesTheRealSizeOfAWebp(t *testing.T) {
	tmp := t.TempDir()
	path, raw := writeTestWebP(t, tmp)
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(path)+`"}`)
	if err != nil {
		t.Fatalf("read webp: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok {
		t.Fatalf("read_file returned %T, want []llm.ContentPart", got)
	}
	if len(parts) != 2 {
		t.Fatalf("parts=%d want 2 (note + image)", len(parts))
	}
	if parts[0].Type != llm.ContentTypeText || !strings.Contains(parts[0].Text, "image 7x3") {
		t.Fatalf("first part = %#v, want a note naming the 7x3 webp", parts[0])
	}
	if parts[1].Type != llm.ContentTypeImageBase64 || parts[1].MIMEType != "image/webp" {
		t.Fatalf("image part = %#v, want image/webp image_base64", parts[1])
	}
	decoded, err := base64.StdEncoding.DecodeString(parts[1].ImageBase64)
	if err != nil {
		t.Fatalf("decode image base64: %v", err)
	}
	if !bytes.Equal(decoded, raw) {
		t.Fatal("image part bytes differ from the file")
	}

	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["image_width"] != 7 || completion.Output["image_height"] != 3 {
		t.Fatalf("dims = %vx%v want 7x3", completion.Output["image_width"], completion.Output["image_height"])
	}
}

// TestFileReadImageBudgetEnvVar pins that $FOREBRAIN_IMAGE_MAX_BYTES is live in
// read_file (it was a dead knob while the caller passed a positive constant):
// the same noise PNG — over a 1 MiB env budget, under the 3 MiB default — is
// downscaled when the env names 1 MiB and sent verbatim when it does not.
func TestFileReadImageBudgetEnvVar(t *testing.T) {
	tmp := t.TempDir()
	path, raw := writeNoiseTestPNG(t, tmp, 730, 730)
	if len(raw) <= 1<<20 || len(raw) > llm.DefaultMaxImageBytes {
		t.Fatalf("noise PNG is %d bytes; need it over the 1 MiB env budget and within the %d default",
			len(raw), llm.DefaultMaxImageBytes)
	}

	t.Run("env budget downscales", func(t *testing.T) {
		t.Setenv("FOREBRAIN_IMAGE_MAX_BYTES", strconv.Itoa(1<<20))
		st := NewState(tmp)
		readTool, err := NewFileReadTool(st)
		if err != nil {
			t.Fatalf("NewFileReadTool: %v", err)
		}
		ctx := WithToolCompletionCapture(context.Background())
		got, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(path)+`"}`)
		if err != nil {
			t.Fatalf("read image: %v", err)
		}
		parts, ok := got.([]llm.ContentPart)
		if !ok || len(parts) != 2 {
			t.Fatalf("read_file returned %#v, want note + image part", got)
		}
		completion, _ := ToolCompletionFromContext(ctx)
		if completion.Output["image_scaled"] != true {
			t.Fatalf("image_scaled=%#v want true under a 1 MiB env budget", completion.Output["image_scaled"])
		}
		if completion.Output["image_source_bytes"] != len(raw) {
			t.Fatalf("image_source_bytes=%#v want %d", completion.Output["image_source_bytes"], len(raw))
		}
	})

	t.Run("default budget sends verbatim", func(t *testing.T) {
		st := NewState(tmp)
		readTool, err := NewFileReadTool(st)
		if err != nil {
			t.Fatalf("NewFileReadTool: %v", err)
		}
		ctx := WithToolCompletionCapture(context.Background())
		got, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(path)+`"}`)
		if err != nil {
			t.Fatalf("read image: %v", err)
		}
		parts, ok := got.([]llm.ContentPart)
		if !ok || len(parts) != 2 {
			t.Fatalf("read_file returned %#v, want note + image part", got)
		}
		decoded, err := base64.StdEncoding.DecodeString(parts[1].ImageBase64)
		if err != nil {
			t.Fatalf("decode image base64: %v", err)
		}
		if !bytes.Equal(decoded, raw) {
			t.Fatal("within the default budget the image must be sent verbatim")
		}
		completion, _ := ToolCompletionFromContext(ctx)
		if completion.Output["image_scaled"] != false {
			t.Fatalf("image_scaled=%#v want false under the default budget", completion.Output["image_scaled"])
		}
	})
}

// TestFileReadImageDoesNotEnterReadLedger pins that an image read is not
// remembered as text (nothing may then edit it) and does not reach the read
// observers (the language-server index is for source files).
func TestFileReadImageDoesNotEnterReadLedger(t *testing.T) {
	tmp := t.TempDir()
	path, _ := writeTestPNG(t, tmp, 4, 4)
	st := NewState(tmp)
	observed := false
	st.SetReadObserver(func(context.Context, string, []byte) { observed = true })
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	if _, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(path)+`"}`); err != nil {
		t.Fatalf("read image: %v", err)
	}
	if _, ok := st.GetReadState(path); ok {
		t.Fatal("an image read must not be remembered as read")
	}
	if observed {
		t.Fatal("an image read must not notify the read observer")
	}
}

// TestFileReadImageCapturesSurfaceOutputWithoutPixels pins the surface map: it
// carries the marker, dimensions and byte counts, and never base64.
func TestFileReadImageCapturesSurfaceOutputWithoutPixels(t *testing.T) {
	tmp := t.TempDir()
	path, _ := writeTestPNG(t, tmp, 8, 6)
	st := NewState(tmp)
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	ctx := WithToolCompletionCapture(context.Background())
	if _, err := tool.Handle(ctx, `{"file_path":"`+escapeJSONPath(path)+`"}`); err != nil {
		t.Fatalf("read image: %v", err)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["preview_kind"] != "image" {
		t.Fatalf("preview_kind=%#v want image", completion.Output["preview_kind"])
	}
	if completion.Output["image_width"] != 8 || completion.Output["image_height"] != 6 {
		t.Fatalf("dims = %vx%v want 8x6", completion.Output["image_width"], completion.Output["image_height"])
	}
	if n, _ := completion.Output["image_bytes"].(int); n <= 0 {
		t.Fatalf("image_bytes=%#v want > 0", completion.Output["image_bytes"])
	}
	encoded, err := json.Marshal(completion.Output)
	if err != nil {
		t.Fatalf("marshal output: %v", err)
	}
	if bytes.Contains(encoded, []byte("iVBOR")) {
		t.Fatal("surface output must not carry image base64")
	}
}

// TestFileReadUndecodableImageExtensionIsActionable pins that an image
// extension we cannot decode gets a one-step "convert it" error rather than a
// blind binary refusal.
func TestFileReadUndecodableImageExtensionIsActionable(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "old.bmp")
	if err := os.WriteFile(path, []byte("BM\x00\x00\x00\x00binary-ish"), 0o644); err != nil {
		t.Fatalf("write bmp: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	_, err = tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(path)+`"}`)
	if err == nil {
		t.Fatal("expected an actionable error for a .bmp read")
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "png") || !strings.Contains(msg, "convert") {
		t.Fatalf("err=%q want a convert-to-png hint", err)
	}
}

// TestFileReadMisnamedImageBytesIsActionable pins the read side of the
// sniff-authoritative gate: text bytes named .png are refused with the error
// that names the real problem — the bytes are not the image the extension
// promises — not a "convert it" hint those bytes cannot take, and never an
// image part sent to the provider.
func TestFileReadMisnamedImageBytesIsActionable(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "fake.png")
	if err := os.WriteFile(path, []byte("this is not an image at all, just words"), 0o644); err != nil {
		t.Fatalf("write fake png: %v", err)
	}
	tool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	out, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(path)+`"}`)
	if err == nil {
		t.Fatalf("expected a misnamed-bytes error, got output %#v", out)
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "misnamed") || !strings.Contains(msg, "corrupted") {
		t.Fatalf("err=%q want a misnamed-or-corrupted refusal", err)
	}
	if strings.Contains(msg, "convert it to png") {
		t.Fatalf("err=%q must not offer a conversion the bytes cannot take", err)
	}
}

// TestFileReadRefusesImageWhenGateRefuses pins the image-input gate's effect
// on read_file: a session model that cannot take image input gets the
// actionable refusal sentence, not pixels, and a text read is untouched.
func TestFileReadRefusesImageWhenGateRefuses(t *testing.T) {
	tmp := t.TempDir()
	imgPath, _ := writeTestPNG(t, tmp, 4, 4)
	txtPath := filepath.Join(tmp, "note.txt")
	if err := os.WriteFile(txtPath, []byte("alpha\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	st := NewState(tmp)
	st.SetImageInputGate(func(context.Context) string {
		return "the session model text-only does not accept image input; switch model with /model, then read the image again"
	})
	tool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	_, err = tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(imgPath)+`"}`)
	if err == nil || !strings.Contains(err.Error(), "does not accept image input") {
		t.Fatalf("err=%v want the gate's refusal sentence", err)
	}

	if _, err := tool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(txtPath)+`"}`); err != nil {
		t.Fatalf("a text read must not be gated: %v", err)
	}
}

// listTestPNG writes one PNG into its own directory under root, so a single
// `paths` call can be given several distinct images (writeTestPNG always writes
// shot.png in the directory it is handed).
func listTestPNG(t *testing.T, root, name string, w, h int) (string, []byte) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	return writeTestPNG(t, dir, w, h)
}

// pathsInput renders a read_file call that names several images.
func pathsInput(paths ...string) string {
	quoted := make([]string, 0, len(paths))
	for _, p := range paths {
		quoted = append(quoted, `"`+escapeJSONPath(p)+`"`)
	}
	return `{"paths":[` + strings.Join(quoted, ",") + `]}`
}

// TestFileReadTakesAListOfImagePaths pins the list form itself: one text part
// carrying a note per image, then one pixel part per image in the model's
// order, each part being the file's own bytes. The surface capture is the first
// image's facts, because a card draws one thumbnail.
func TestFileReadTakesAListOfImagePaths(t *testing.T) {
	tmp := t.TempDir()
	first, firstRaw := listTestPNG(t, tmp, "one", 4, 4)
	second, secondRaw := listTestPNG(t, tmp, "two", 3, 2)
	readTool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := readTool.Handle(ctx, pathsInput(first, second))
	if err != nil {
		t.Fatalf("read image list: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok {
		t.Fatalf("read_file returned %T, want []llm.ContentPart", got)
	}
	if len(parts) != 3 {
		t.Fatalf("parts=%d want 3 (one note part + two images)", len(parts))
	}
	if parts[0].Type != llm.ContentTypeText {
		t.Fatalf("first part = %#v, want the notes as one text part", parts[0])
	}
	for _, want := range []string{first, "image 4x4", second, "image 3x2"} {
		if !strings.Contains(parts[0].Text, want) {
			t.Fatalf("note %q does not name %q", parts[0].Text, want)
		}
	}
	for i, want := range [][]byte{firstRaw, secondRaw} {
		part := parts[i+1]
		if part.Type != llm.ContentTypeImageBase64 || part.MIMEType != "image/png" {
			t.Fatalf("part %d = %#v, want image/png image_base64", i+1, part)
		}
		decoded, err := base64.StdEncoding.DecodeString(part.ImageBase64)
		if err != nil {
			t.Fatalf("decode part %d: %v", i+1, err)
		}
		if !bytes.Equal(decoded, want) {
			t.Fatalf("part %d bytes differ from its file", i+1)
		}
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok || completion.Output == nil {
		t.Fatal("expected the list read's surface output")
	}
	if completion.Output["image_width"] != 4 || completion.Output["image_height"] != 4 {
		t.Fatalf("surface dims = %vx%v want the first image's 4x4",
			completion.Output["image_width"], completion.Output["image_height"])
	}
}

// TestFileReadImageListDeduplicates pins that a repeated path costs one read
// and one image part, not two, and yields one note line.
func TestFileReadImageListDeduplicates(t *testing.T) {
	tmp := t.TempDir()
	path, _ := listTestPNG(t, tmp, "one", 4, 4)
	readTool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := readTool.Handle(context.Background(), pathsInput(path, path))
	if err != nil {
		t.Fatalf("read image list: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok || len(parts) != 2 {
		t.Fatalf("read_file returned %#v, want a note part + one image part", got)
	}
	if n := strings.Count(parts[0].Text, path); n != 1 {
		t.Fatalf("note %q names the path %d times, want 1", parts[0].Text, n)
	}
}

// TestFileReadImageListRefusesTextPaths pins that `paths` is images only: a
// text path comes back as a line pointing at file_path, and — the load-bearing
// half — it is NOT entered in the read ledger, so a later write_file/edit_file
// still reports the file as unread.
func TestFileReadImageListRefusesTextPaths(t *testing.T) {
	tmp := t.TempDir()
	imgPath, _ := listTestPNG(t, tmp, "one", 4, 4)
	srcPath := filepath.Join(tmp, "main.go")
	if err := os.WriteFile(srcPath, []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	st := NewState(tmp)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := readTool.Handle(context.Background(), pathsInput(imgPath, srcPath))
	if err != nil {
		t.Fatalf("read image list: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok || len(parts) != 2 {
		t.Fatalf("read_file returned %#v, want a note part + one image part", got)
	}
	if parts[1].Type != llm.ContentTypeImageBase64 {
		t.Fatalf("part 1 = %#v, want the image", parts[1])
	}
	if !strings.Contains(parts[0].Text, srcPath+": not an image; read it with file_path") {
		t.Fatalf("note %q does not send the text path to file_path", parts[0].Text)
	}
	if _, ok := st.GetReadState(srcPath); ok {
		t.Fatal("a text path in `paths` must not enter the read ledger")
	}
	if _, ok := st.GetReadState(imgPath); ok {
		t.Fatal("an image read must not enter the read ledger")
	}
}

// TestFileReadImageListIsBounded pins the count cap: over it the call is
// refused with the number and the way forward, never silently truncated.
func TestFileReadImageListIsBounded(t *testing.T) {
	tmp := t.TempDir()
	var paths []string
	for i := 0; i < maxReadImagePaths+1; i++ {
		p, _ := listTestPNG(t, tmp, fmt.Sprintf("img%d", i), 2, 2)
		paths = append(paths, p)
	}
	readTool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := readTool.Handle(context.Background(), pathsInput(paths...))
	if err == nil {
		t.Fatalf("expected a cap error, got output %#v", got)
	}
	if got != nil {
		t.Fatalf("a refused list must return no parts, got %#v", got)
	}
	for _, want := range []string{"at most 5", "call again with the rest"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("cap error %q does not say %q", err, want)
		}
	}
}

// TestFileReadImageListHonoursTheImageGate pins that a session model which
// cannot take pixels is refused for the whole list, before any file is opened —
// the same rule the single-path image read applies.
func TestFileReadImageListHonoursTheImageGate(t *testing.T) {
	tmp := t.TempDir()
	imgPath, _ := listTestPNG(t, tmp, "one", 4, 4)
	refusal := "the session model text-only does not accept image input; switch model with /model, then read the image again"
	st := NewState(tmp)
	st.SetImageInputGate(func(context.Context) string { return refusal })
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	// The second path cannot resolve, so a run that opened files would report
	// that instead: the gate's own sentence proves nothing was touched.
	missing := filepath.Join(tmp, "not-here.png")
	got, err := readTool.Handle(context.Background(), pathsInput(imgPath, missing))
	if err == nil {
		t.Fatalf("gate refusal expected, got output %#v", got)
	}
	if err.Error() != refusal {
		t.Fatalf("err = %q, want the gate's refusal sentence unchanged", err)
	}
}

// TestFileReadImageListDegradesOneBadImage pins the batch's resilience: a path
// whose bytes are not the image its extension promises becomes a line naming it
// and the reason, and the other images still arrive.
func TestFileReadImageListDegradesOneBadImage(t *testing.T) {
	tmp := t.TempDir()
	goodPath, _ := listTestPNG(t, tmp, "good", 4, 4)
	badPath := filepath.Join(tmp, "fake.png")
	if err := os.WriteFile(badPath, []byte("this is not an image at all, just words"), 0o644); err != nil {
		t.Fatalf("write fake png: %v", err)
	}
	readTool, err := NewFileReadTool(NewState(tmp))
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := readTool.Handle(context.Background(), pathsInput(goodPath, badPath))
	if err != nil {
		t.Fatalf("one bad image must not fail the batch: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok || len(parts) != 2 {
		t.Fatalf("read_file returned %#v, want a note part + the good image", got)
	}
	if parts[1].Type != llm.ContentTypeImageBase64 {
		t.Fatalf("part 1 = %#v, want the good image", parts[1])
	}
	note := parts[0].Text
	if !strings.Contains(note, badPath) {
		t.Fatalf("note %q does not name the degraded path", note)
	}
	if !strings.Contains(note, "misnamed") || !strings.Contains(note, "corrupted") {
		t.Fatalf("note %q does not carry the real reason", note)
	}
	if !strings.Contains(note, goodPath) {
		t.Fatalf("note %q does not name the image that did arrive", note)
	}
}

// TestFileReadImageListStillAsksInsideHome is the approval regression: a list
// that names a path inside FOREBRAIN_HOME but outside the workspace returns the
// *RequiresActionError unchanged — no parts, no text line. Degrading it instead
// would delete the approval the user has to answer.
func TestFileReadImageListStillAsksInsideHome(t *testing.T) {
	st, _, home := readMCPResultFixture(t, nil)
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})
	imgPath, _ := writeTestPNG(t, t.TempDir(), 4, 4)
	secretPath := filepath.Join(home, "auth.json")
	if err := os.WriteFile(secretPath, []byte("secret\n"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	got, err := readTool.Handle(context.Background(), pathsInput(imgPath, secretPath))
	var req *RequiresActionError
	if !errors.As(err, &req) {
		t.Fatalf("err = %v, want RequiresActionError for the path inside FOREBRAIN_HOME", err)
	}
	if got != nil {
		t.Fatalf("an approval must return no parts and no text line, got %#v", got)
	}
}

// readMCPResultFixture builds a State whose allowed roots are one project, with
// the primary agent workspace set as a distinct read-exempt boundary — the
// production shape of a project session (Step 5b). It writes one result file
// under the agent workspace's state/mcp-results and returns its path.
func readMCPResultFixture(t *testing.T, siblings []string) (st *State, resultsPath string, home string) {
	t.Helper()
	home = t.TempDir()
	agentWS := filepath.Join(home, "workspace")
	projectRoot := t.TempDir()
	resultsDir := filepath.Join(agentWS, "state", "mcp-results")
	if err := os.MkdirAll(resultsDir, 0o700); err != nil {
		t.Fatalf("mkdir results dir: %v", err)
	}
	resultsPath = filepath.Join(resultsDir, "mcp-shots-shot-1.json")
	if err := os.WriteFile(resultsPath, []byte("{\"ok\":true}\n"), 0o600); err != nil {
		t.Fatalf("write result file: %v", err)
	}
	st = NewState(projectRoot)
	st.SetPrimaryWorkspaceBoundary(home, agentWS, siblings)
	return st, resultsPath, home
}

// TestFileReadMCPResultsNeedsNoApproval pins Step 5b: an MCP tool's result file
// lives under the primary agent workspace's state/mcp-results, a read-exempt
// root, so the model reading back its own screenshot needs no approval — even
// though that directory sits outside the project's allowed roots. The approval
// hook is armed to fail the test if it is ever consulted.
func TestFileReadMCPResultsNeedsNoApproval(t *testing.T) {
	st, resultsPath, _ := readMCPResultFixture(t, nil)
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		t.Error("reading the agent workspace's own mcp-results must not ask for approval")
		return "", false, nil
	})
	fileRead, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	out, err := fileRead.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(resultsPath)+`"}`)
	if err != nil {
		t.Fatalf("read mcp-results: %v", err)
	}
	if !strings.Contains(fmt.Sprint(out), "ok") {
		t.Fatalf("unexpected output %q", out)
	}
}

// TestFileReadStillAsksInsideHomeOutsideWorkspace proves Step 5b did not widen
// the FOREBRAIN_HOME protection: a path in home but NOT under the primary
// workspace (the credentials and the state database) still raises the approval
// action.
func TestFileReadStillAsksInsideHomeOutsideWorkspace(t *testing.T) {
	st, _, home := readMCPResultFixture(t, nil)
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "act-1", true, nil
	})
	fileRead, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	for _, rel := range []string{"auth.json", filepath.Join("state", "forebrain.state.sqlite")} {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(p, []byte("secret\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
		_, err := fileRead.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`)
		var req *RequiresActionError
		if !errors.As(err, &req) {
			t.Fatalf("%s: err = %v, want RequiresActionError", rel, err)
		}
	}
}

// TestFileReadMCPResultsNeedsNoApprovalInProjectSession is the machine-checkable
// proof of the load-bearing claim in Step 5b: a PROJECT session's active
// workspace is still the primary agent workspace, so an mcp-results file there
// is read-exempt even when the session also has its own project root and the
// boundary carries sibling workspaces. All three MCP scopes share this one
// directory, so this is what makes "global / primary / project results need no
// approval" true.
func TestFileReadMCPResultsNeedsNoApprovalInProjectSession(t *testing.T) {
	sibling := filepath.Join(t.TempDir(), "review-agent-workspace")
	st, resultsPath, _ := readMCPResultFixture(t, []string{sibling})
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		t.Error("a project session's own mcp-results under the primary workspace must not ask for approval")
		return "", false, nil
	})
	fileRead, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	if _, err := fileRead.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(resultsPath)+`"}`); err != nil {
		t.Fatalf("read mcp-results in a project session: %v", err)
	}
}

// TestFileReadRendersPDFPages pins the PDF branch: a PDF is not read as text,
// it is rendered page by page and handed to the model the way an image is — a
// note naming the document and the pages shown, then one pixel part per page.
// The surface output reuses the image read's shape and its preview path points
// at a written PNG (never the PDF, which the image endpoint cannot serve).
func TestFileReadRendersPDFPages(t *testing.T) {
	tmp := t.TempDir()
	pdfPath := filepath.Join(tmp, "report.pdf")
	if err := os.WriteFile(pdfPath, newTestPDF(3), 0o644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	st := NewState(tmp)
	resultDir := filepath.Join(tmp, "state", "tool-outputs")
	st.SetToolResultDir(resultDir)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(pdfPath)+`"}`)
	if err != nil {
		t.Fatalf("read pdf: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok {
		t.Fatalf("read_file returned %T, want []llm.ContentPart", got)
	}
	if len(parts) != 4 {
		t.Fatalf("parts=%d want 4 (note + 3 pages)", len(parts))
	}
	note := parts[0]
	if note.Type != llm.ContentTypeText {
		t.Fatalf("first part = %#v, want a text note", note)
	}
	for _, want := range []string{pdfPath, "3 pages", "rendered pages 1-3"} {
		if !strings.Contains(note.Text, want) {
			t.Fatalf("note %q does not name %q", note.Text, want)
		}
	}
	for i := 1; i < len(parts); i++ {
		if parts[i].Type != llm.ContentTypeImageBase64 || parts[i].MIMEType != "image/png" {
			t.Fatalf("page part %d = %#v, want image/png image_base64", i, parts[i])
		}
	}

	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if completion.Output["preview_kind"] != "image" {
		t.Fatalf("preview_kind=%#v want image", completion.Output["preview_kind"])
	}
	if got, _ := completion.Output["pdf_page_count"].(int); got != 3 {
		t.Fatalf("pdf_page_count=%#v want 3", completion.Output["pdf_page_count"])
	}
	if got, _ := completion.Output["pdf_rendered"].(int); got != 3 {
		t.Fatalf("pdf_rendered=%#v want 3", completion.Output["pdf_rendered"])
	}
	preview, _ := completion.Output["abs_path"].(string)
	if !strings.HasSuffix(preview, ".png") || preview == pdfPath {
		t.Fatalf("preview path %q must be a written PNG, not the PDF", preview)
	}
	if _, err := os.Stat(preview); err != nil {
		t.Fatalf("preview PNG was not written: %v", err)
	}
	encoded, err := json.Marshal(completion.Output)
	if err != nil {
		t.Fatalf("marshal output: %v", err)
	}
	if bytes.Contains(encoded, []byte("iVBOR")) {
		t.Fatal("surface output must not carry image base64")
	}
}

// TestFileReadPDFNamesThePagesItDidNotRender pins that a document longer than
// the render cap still reports its true length and says how many pages the
// model has not seen.
func TestFileReadPDFNamesThePagesItDidNotRender(t *testing.T) {
	tmp := t.TempDir()
	pdfPath := filepath.Join(tmp, "long.pdf")
	if err := os.WriteFile(pdfPath, newTestPDF(12), 0o644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	st := NewState(tmp)
	st.SetToolResultDir(filepath.Join(tmp, "state", "tool-outputs"))
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(pdfPath)+`"}`)
	if err != nil {
		t.Fatalf("read pdf: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok {
		t.Fatalf("read_file returned %T, want []llm.ContentPart", got)
	}
	note := parts[0].Text
	for _, want := range []string{"12 pages", "rendered pages 1-5", "7 not rendered"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note %q does not name %q", note, want)
		}
	}
	completion, _ := ToolCompletionFromContext(ctx)
	if got, _ := completion.Output["pdf_rendered"].(int); got != 5 {
		t.Fatalf("pdf_rendered=%#v want 5", completion.Output["pdf_rendered"])
	}
}

// TestFileReadPDFActionableErrors pins that a PDF the renderer cannot turn into
// pages fails with a message the model can act on, not a bare error code.
func TestFileReadPDFActionableErrors(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{name: "damaged", data: []byte("%PDF-1.7\nthis is not a real pdf body\n"), want: "could not be"},
		{name: "password", data: newEncryptedTestPDF("hunter2"), want: "password-protected"},
		{name: "no pages", data: newTestPDF(0), want: "no pages"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			pdfPath := filepath.Join(tmp, "file.pdf")
			if err := os.WriteFile(pdfPath, tc.data, 0o644); err != nil {
				t.Fatalf("write pdf: %v", err)
			}
			st := NewState(tmp)
			st.SetToolResultDir(filepath.Join(tmp, "state", "tool-outputs"))
			readTool, err := NewFileReadTool(st)
			if err != nil {
				t.Fatalf("NewFileReadTool: %v", err)
			}
			_, err = readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(pdfPath)+`"}`)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v want it to mention %q", err, tc.want)
			}
		})
	}
}

// TestFileReadPDFInputLimit pins the input cap on read_file's PDF branch: a
// document over pdf.MaxPDFInputBytes is refused with an actionable error
// before anything is parsed (PDFium keeps its own parse copy beside the
// caller's bytes, so an unbounded input costs multiples of the file size).
// The decision is a function of the size alone, so the boundary is exercised
// without building a 128 MiB document; exactly at the limit is accepted.
func TestFileReadPDFInputLimit(t *testing.T) {
	if err := pdfInputLimitError(pdf.MaxPDFInputBytes); err != nil {
		t.Fatalf("a document exactly at the limit must be accepted: %v", err)
	}
	err := pdfInputLimitError(pdf.MaxPDFInputBytes + 1)
	if err == nil {
		t.Fatal("a document over the input limit was accepted")
	}
	for _, want := range []string{"input limit", "split it"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err=%q want it to mention %q", err, want)
		}
	}
}

// TestFileReadRefusesPDFWhenGateRefuses pins that a session model which cannot
// take image input gets the gate's sentence for a PDF, and no page is rendered
// (the gate is consulted before the renderer runs).
func TestFileReadRefusesPDFWhenGateRefuses(t *testing.T) {
	tmp := t.TempDir()
	pdfPath := filepath.Join(tmp, "report.pdf")
	if err := os.WriteFile(pdfPath, newTestPDF(3), 0o644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	st := NewState(tmp)
	resultDir := filepath.Join(tmp, "state", "tool-outputs")
	st.SetToolResultDir(resultDir)
	st.SetImageInputGate(func(context.Context) string {
		return "the session model text-only does not accept image input; switch model with /model, then read the file again"
	})
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	_, err = readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(pdfPath)+`"}`)
	if err == nil || !strings.Contains(err.Error(), "does not accept image input") {
		t.Fatalf("err=%v want the gate's refusal sentence", err)
	}
	if pngs := countPNGs(t, resultDir); pngs != 0 {
		t.Fatalf("a gated PDF read must render nothing, but wrote %d PNG(s)", pngs)
	}
}

// The PDF page-range tests below pin the pages argument end to end: parse,
// cap-before-everything, renderer clamping, empty reads and the note wording
// the model navigates by. They all build their PDFs with newTestPDF so the
// rendered pages are distinguishable by their captions.

// readPDFWithPages is the shared driver: write pages PDF, read it with the
// given raw arguments, and return the parts, the note text and the completion.
func readPDFWithPages(t *testing.T, pageCount int, args string) ([]llm.ContentPart, string, ToolCompletionPayload) {
	t.Helper()
	tmp := t.TempDir()
	pdfPath := filepath.Join(tmp, "doc.pdf")
	if err := os.WriteFile(pdfPath, newTestPDF(pageCount), 0o644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	st := NewState(tmp)
	st.SetToolResultDir(filepath.Join(tmp, "state", "tool-outputs"))
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	ctx := WithToolCompletionCapture(context.Background())
	got, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(pdfPath)+`"`+args+`}`)
	if err != nil {
		t.Fatalf("read pdf: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok {
		t.Fatalf("read_file returned %T, want []llm.ContentPart", got)
	}
	if len(parts) == 0 || parts[0].Type != llm.ContentTypeText {
		t.Fatalf("first part = %#v, want the text note", parts[0])
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	return parts, parts[0].Text, completion
}

// TestFileReadPDFPagesRange pins an in-bounds range read: only the requested
// pages are rendered, the note names them, the surface output lists their real
// numbers, and the written PNGs are named after them.
func TestFileReadPDFPagesRange(t *testing.T) {
	parts, note, completion := readPDFWithPages(t, 12, `, "pages":"9-11"`)
	if !strings.Contains(note, "rendered pages 9-11") {
		t.Fatalf("note %q does not name rendered pages 9-11", note)
	}
	if len(parts) != 4 {
		t.Fatalf("parts=%d want 4 (note + 3 pages)", len(parts))
	}
	for i := 1; i < len(parts); i++ {
		if parts[i].Type != llm.ContentTypeImageBase64 || parts[i].MIMEType != "image/png" {
			t.Fatalf("page part %d = %#v, want image/png image_base64", i, parts[i])
		}
	}
	if got, _ := completion.Output["pdf_pages"].([]int); len(got) != 3 || got[0] != 9 || got[2] != 11 {
		t.Fatalf("pdf_pages=%v want [9 10 11]", got)
	}
	preview, _ := completion.Output["abs_path"].(string)
	dir := filepath.Dir(preview)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read result dir: %v", err)
	}
	foundP9 := false
	for _, e := range entries {
		if strings.Contains(e.Name(), "-p9.png") {
			foundP9 = true
		}
	}
	if !foundP9 {
		t.Fatalf("no PNG named -p9 was written under %s", dir)
	}
}

// TestFileReadPDFPagesSinglePage pins the one-page syntax: pages="7" renders
// exactly page 7.
func TestFileReadPDFPagesSinglePage(t *testing.T) {
	parts, note, _ := readPDFWithPages(t, 12, `, "pages":"7"`)
	if !strings.Contains(note, "rendered pages 7-7") {
		t.Fatalf("note %q does not name rendered pages 7-7", note)
	}
	if len(parts) != 2 {
		t.Fatalf("parts=%d want 2 (note + 1 page)", len(parts))
	}
}

// TestFileReadPDFPagesCapsAtFiveAndPointsToNext pins the iron rule: the cap
// applies before anything else — a whole-document request renders the first 5
// pages, and the note points at the range that continues the read.
func TestFileReadPDFPagesCapsAtFiveAndPointsToNext(t *testing.T) {
	t.Run("whole document", func(t *testing.T) {
		parts, note, completion := readPDFWithPages(t, 50, `, "pages":"1-50"`)
		if len(parts) != 6 {
			t.Fatalf("parts=%d want 6 (note + 5 pages)", len(parts))
		}
		if !strings.Contains(note, "rendered pages 1-5") || !strings.Contains(note, `pass pages="6-10"`) {
			t.Fatalf("note %q must name rendered pages 1-5 and the continuation range", note)
		}
		if got, _ := completion.Output["pdf_rendered"].(int); got != 5 {
			t.Fatalf("pdf_rendered=%d want 5", got)
		}
	})
	t.Run("range window", func(t *testing.T) {
		_, note, _ := readPDFWithPages(t, 12, `, "pages":"2-9"`)
		if !strings.Contains(note, "rendered pages 2-6") || !strings.Contains(note, `pass pages="7-11"`) {
			t.Fatalf("note %q must name rendered pages 2-6 and the continuation range", note)
		}
	})
}

// TestFileReadPDFPagesClampsEndToLastPage pins that an end past the last page
// is clamped silently — the model asked for pages that exist and got them, so
// the note carries no explanation suffix at all.
func TestFileReadPDFPagesClampsEndToLastPage(t *testing.T) {
	parts, note, _ := readPDFWithPages(t, 12, `, "pages":"10-20"`)
	if !strings.Contains(note, "rendered pages 10-12") {
		t.Fatalf("note %q does not name rendered pages 10-12", note)
	}
	for _, banned := range []string{"ends at", "do not exist", "not rendered", "capped"} {
		if strings.Contains(note, banned) {
			t.Fatalf("note %q must not carry a suffix about %q", note, banned)
		}
	}
	if len(parts) != 4 {
		t.Fatalf("parts=%d want 4 (note + 3 pages)", len(parts))
	}
}

// TestFileReadPDFPagesBeyondEndIsEmptyRead pins the empty read: a start past
// the last page renders nothing, writes nothing, and hands back the note plus
// a completion map with no image preview keys — the pixel dereferences happen
// only on the has-pages path. This mirrors the text path's "No content at
// offset N: file has M line(s).".
func TestFileReadPDFPagesBeyondEndIsEmptyRead(t *testing.T) {
	tmp := t.TempDir()
	pdfPath := filepath.Join(tmp, "doc.pdf")
	if err := os.WriteFile(pdfPath, newTestPDF(12), 0o644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	st := NewState(tmp)
	resultDir := filepath.Join(tmp, "state", "tool-outputs")
	st.SetToolResultDir(resultDir)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}

	ctx := WithToolCompletionCapture(context.Background())
	got, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(pdfPath)+`", "pages":"20-24"}`)
	if err != nil {
		t.Fatalf("read pdf: %v", err)
	}
	parts, ok := got.([]llm.ContentPart)
	if !ok {
		t.Fatalf("read_file returned %T, want []llm.ContentPart", got)
	}
	if len(parts) != 1 {
		t.Fatalf("parts=%d want exactly 1 (the note, no images)", len(parts))
	}
	note := parts[0].Text
	for _, want := range []string{"no pages at 20-24", "the document has 12 pages"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note %q does not name %q", note, want)
		}
	}
	if pngs := countPNGs(t, resultDir); pngs != 0 {
		t.Fatalf("an empty read must write no PNG, but wrote %d", pngs)
	}
	completion, _ := ToolCompletionFromContext(ctx)
	if got, _ := completion.Output["pdf_rendered"].(int); got != 0 {
		t.Fatalf("pdf_rendered=%d want 0", got)
	}
	if pages, _ := completion.Output["pdf_pages"].([]int); len(pages) != 0 {
		t.Fatalf("pdf_pages=%v want empty", pages)
	}
	preview, _ := completion.Output["preview_text"].(string)
	if preview != note {
		t.Fatalf("preview_text=%q must exactly match returned note %q", preview, note)
	}
	for _, banned := range []string{"preview_kind", "abs_path"} {
		if _, ok := completion.Output[banned]; ok {
			t.Fatalf("empty read output must not carry %q", banned)
		}
	}
	for key := range completion.Output {
		if strings.HasPrefix(key, "image_") {
			t.Fatalf("empty read output must not carry image key %q", key)
		}
	}
}

// TestFileReadPDFPagesRejectsBadSpec pins that a malformed pages value is an
// actionable error naming the syntax, never a silent default.
func TestFileReadPDFPagesRejectsBadSpec(t *testing.T) {
	for _, spec := range []string{"5-2", "abc", "0", "+7", "7-", "-3", "0-3"} {
		t.Run(spec, func(t *testing.T) {
			tmp := t.TempDir()
			pdfPath := filepath.Join(tmp, "doc.pdf")
			if err := os.WriteFile(pdfPath, newTestPDF(12), 0o644); err != nil {
				t.Fatalf("write pdf: %v", err)
			}
			st := NewState(tmp)
			st.SetToolResultDir(filepath.Join(tmp, "state", "tool-outputs"))
			readTool, err := NewFileReadTool(st)
			if err != nil {
				t.Fatalf("NewFileReadTool: %v", err)
			}
			_, err = readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(pdfPath)+`", "pages":"`+spec+`"}`)
			if err == nil || !strings.Contains(err.Error(), "pages must be") {
				t.Fatalf("pages=%q err=%v, want an error naming the pages syntax", spec, err)
			}
		})
	}
}

// TestFileReadTextIgnoresPages pins that the text path never looks at pages:
// passing it alongside a text read changes nothing.
func TestFileReadTextIgnoresPages(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "a.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatalf("write text: %v", err)
	}
	st := NewState(tmp)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	plainCtx := WithToolCompletionCapture(context.Background())
	plain, err := readTool.Handle(plainCtx, `{"file_path":"`+escapeJSONPath(p)+`"}`)
	if err != nil {
		t.Fatalf("read without pages: %v", err)
	}
	pagesCtx := WithToolCompletionCapture(context.Background())
	withPages, err := readTool.Handle(pagesCtx, `{"file_path":"`+escapeJSONPath(p)+`", "pages":"3-5"}`)
	if err != nil {
		t.Fatalf("read with pages: %v", err)
	}
	if plain != withPages {
		t.Fatalf("text read changed by pages:\nplain=%v\nwithPages=%v", plain, withPages)
	}
	plainDone, _ := ToolCompletionFromContext(plainCtx)
	pagesDone, _ := ToolCompletionFromContext(pagesCtx)
	if !reflect.DeepEqual(plainDone.Output, pagesDone.Output) {
		t.Fatalf("text output map changed by pages:\nplain=%v\nwithPages=%v", plainDone.Output, pagesDone.Output)
	}
}

// countPNGs counts the .png files under dir, treating a missing dir as zero.
func countPNGs(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".png") {
			count++
		}
	}
	return count
}

// The PDF builders below are this package's own: pkg/pdf writes its fixtures in
// its own tests, and a committed binary fixture is reserved for pkg/pdf/testdata
// (the only exception in the repository). They produce small, valid PDFs so the
// tool-layer tests can render real pages without depending on those fixtures.

// newTestPDF builds an unencrypted PDF with the given number of pages, each
// carrying a short Helvetica caption.
func newTestPDF(pages int) []byte {
	var objects []string
	add := func(body string) int {
		objects = append(objects, body)
		return len(objects)
	}
	catalog := add("")
	pagesNum := add("")
	font := add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	var kids []string
	for i := 1; i <= pages; i++ {
		content := fmt.Sprintf("BT /F1 24 Tf 72 700 Td (Page %d) Tj ET", i)
		contentNum := add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
		pageNum := add(fmt.Sprintf(
			"<< /Type /Page /Parent %d 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>",
			pagesNum, font, contentNum))
		kids = append(kids, fmt.Sprintf("%d 0 R", pageNum))
	}
	objects[catalog-1] = fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesNum)
	objects[pagesNum-1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), pages)
	return assembleTestPDF(objects, fmt.Sprintf("%d 0 R", catalog), "")
}

// assembleTestPDF serialises objects (1-based) into a PDF, with extra appended
// to the trailer dictionary.
func assembleTestPDF(objects []string, root, extra string) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(objects)+1)
	for i, body := range objects {
		offsets[i+1] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objects)+1)
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objects); i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root %s%s >>\nstartxref\n%d\n%%%%EOF\n",
		len(objects)+1, root, extra, xref)
	return buf.Bytes()
}

// testPasswordPad is the fixed 32-byte string the standard security handler
// appends to a password (PDF 1.7, algorithm 2).
var testPasswordPad = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56, 0xFF, 0xFA, 0x01, 0x08,
	0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80, 0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

// newEncryptedTestPDF builds a one-page PDF protected by the standard security
// handler, revision 2 (40-bit RC4), with the given user password, so opening it
// without a password fails.
func newEncryptedTestPDF(userPassword string) []byte {
	const ownerPassword = "forebrain-owner"
	permissions := int32(-3904)
	id0 := []byte("0123456789abcdef")

	paddedUser := testPadPassword(userPassword)
	paddedOwner := testPadPassword(ownerPassword)

	ownerKey := testMD5Sum(paddedOwner)[:5]
	o := testRC4Crypt(ownerKey, paddedUser)

	h := md5.New()
	h.Write(paddedUser)
	h.Write(o)
	var pbuf [4]byte
	binary.LittleEndian.PutUint32(pbuf[:], uint32(permissions))
	h.Write(pbuf[:])
	h.Write(id0)
	fileKey := h.Sum(nil)[:5]

	u := testRC4Crypt(fileKey, testPasswordPad)

	var objects []string
	add := func(body string) int {
		objects = append(objects, body)
		return len(objects)
	}
	catalog := add("")
	pagesNum := add("")
	font := add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	content := "BT /F1 24 Tf 72 700 Td (Secret) Tj ET"
	// The content stream is encrypted with this object's key.
	contentNum := len(objects) + 1
	encrypted := testRC4Crypt(testObjectKey(fileKey, contentNum, 0), []byte(content))
	add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(encrypted), encrypted))
	pageNum := add(fmt.Sprintf(
		"<< /Type /Page /Parent %d 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>",
		pagesNum, font, contentNum))
	objects[catalog-1] = fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesNum)
	objects[pagesNum-1] = fmt.Sprintf("<< /Type /Pages /Kids [%d 0 R] /Count 1 >>", pageNum)

	encrypt := add(fmt.Sprintf(
		"<< /Filter /Standard /V 1 /R 2 /Length 40 /O <%s> /U <%s> /P %d >>",
		hex.EncodeToString(o), hex.EncodeToString(u), permissions))

	extra := fmt.Sprintf(" /Encrypt %d 0 R /ID [<%s> <%s>]",
		encrypt, hex.EncodeToString(id0), hex.EncodeToString(id0))
	return assembleTestPDF(objects, fmt.Sprintf("%d 0 R", catalog), extra)
}

func testPadPassword(password string) []byte {
	out := make([]byte, 32)
	n := copy(out, password)
	copy(out[n:], testPasswordPad)
	return out
}

func testObjectKey(fileKey []byte, num, gen int) []byte {
	h := md5.New()
	h.Write(fileKey)
	h.Write([]byte{byte(num), byte(num >> 8), byte(num >> 16), byte(gen), byte(gen >> 8)})
	limit := len(fileKey) + 5
	if limit > 16 {
		limit = 16
	}
	return h.Sum(nil)[:limit]
}

func testMD5Sum(data []byte) []byte {
	sum := md5.Sum(data)
	return sum[:]
}

func testRC4Crypt(key, data []byte) []byte {
	cipher, err := rc4.NewCipher(key)
	if err != nil {
		panic(err)
	}
	out := make([]byte, len(data))
	cipher.XORKeyStream(out, data)
	return out
}

// resumeProofStore ensures a session on a real state file and returns the store,
// which is what a resumed process installs as its read-baseline store.
func resumeProofStore(t *testing.T, sessionID string) *state.SessionStore {
	t.Helper()
	store := newStateSessionStoreForTest(t)
	if err := store.Ensure(context.Background(), sessionID, sessionID); err != nil {
		t.Fatal(err)
	}
	return store
}

// resumeProofState builds a tool state the way a fresh process does: no read
// baselines of its own, the conversation's durable store installed.
func resumeProofState(t *testing.T, root string, store ReadStateStore) *State {
	t.Helper()
	st := NewState(root)
	if store != nil {
		st.SetReadStateStore(store)
	}
	return st
}

// readForTest runs read_file for path under ctx and returns the absolute path it
// read, which is the key the baseline is filed under.
func readForTest(t *testing.T, ctx context.Context, st *State, path string) string {
	t.Helper()
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	if _, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(path)+`"}`); err != nil {
		t.Fatalf("read_file %s: %v", path, err)
	}
	// The tool resolves the path it was given, so the baseline's own key is the
	// honest answer to "which path did it read".
	states := st.ReadStates()
	if len(states) != 1 {
		t.Fatalf("read_file %s recorded %d baselines, want one", path, len(states))
	}
	return states[0].AbsPath
}

func editForTest(st *State) func(context.Context, string, string, string) error {
	return func(ctx context.Context, path, oldString, newString string) error {
		editTool, err := NewFileEditTool(st)
		if err != nil {
			return err
		}
		args, err := json.Marshal(FileEditInput{FilePath: path, OldString: oldString, NewString: newString})
		if err != nil {
			return err
		}
		_, err = editTool.Handle(ctx, string(args))
		return err
	}
}

// TestEditFileAfterResumeRestoresReadBaseline is plan 183's defect, end to end:
// a conversation reads a file in one process, and the process that resumes it
// edits that file without reading it again. The baseline comes back from the
// state file, the file is unchanged, and the edit lands.
func TestEditFileAfterResumeRestoresReadBaseline(t *testing.T) {
	ctx := WithConversationSessionID(context.Background(), "resume-reader")
	store := resumeProofStore(t, "resume-reader")
	tmp := t.TempDir()
	path := filepath.Join(tmp, "notes.md")
	if err := os.WriteFile(path, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := resumeProofState(t, tmp, store)
	abs := readForTest(t, ctx, before, path)

	after := resumeProofState(t, tmp, store)
	if _, ok := after.GetReadState(abs); ok {
		t.Fatal("the second state must start with no in-memory baseline")
	}
	if err := editForTest(after)(ctx, path, "beta", "gamma"); err != nil {
		t.Fatalf("edit after resume: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "alpha\ngamma\n" {
		t.Fatalf("file after the resumed edit = %q, want only the target replacement", got)
	}
}

// TestEditFileAfterResumeStillRejectsExternalChange pins that the restored
// baseline is a version to compare against, not permission: a file rewritten
// outside the conversation — same size, same mtime, different bytes — is still
// refused, and the external content survives.
func TestEditFileAfterResumeStillRejectsExternalChange(t *testing.T) {
	ctx := WithConversationSessionID(context.Background(), "resume-external")
	store := resumeProofStore(t, "resume-external")
	tmp := t.TempDir()
	path := filepath.Join(tmp, "notes.md")
	if err := os.WriteFile(path, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := resumeProofState(t, tmp, store)
	abs := readForTest(t, ctx, before, path)

	persisted, ok, err := store.FileReadStateForSession(ctx, "resume-external", abs)
	if err != nil || !ok {
		t.Fatalf("baseline in the state file: ok=%v err=%v", ok, err)
	}
	external := []byte("alpha\nBETA\n")
	if err := os.WriteFile(path, external, 0o644); err != nil {
		t.Fatal(err)
	}
	// Same clock as the read: only the content hash can tell the two versions
	// apart, which is the check the overwrite guard rests on.
	mod := time.Unix(0, persisted.ModTimeNS)
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}

	after := resumeProofState(t, tmp, store)
	err = editForTest(after)(ctx, path, "beta", "gamma")
	if err == nil || !strings.Contains(err.Error(), "file changed since last read") {
		t.Fatalf("edit after an external change err=%v, want file changed since last read", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, external) {
		t.Fatalf("file after the refused edit = %q, want the external content kept", got)
	}
}

// TestReadBaselineDoesNotCrossSessions pins the boundary: a baseline belongs to
// the conversation that took it. The must-read refusal that used to enforce it
// is gone (read-on-edit), so the boundary is pinned by what a second
// conversation's own baseline holds: an unread bystander edit takes its own
// baseline from the bytes on disk, files it under its own session, and never
// inherits the reader's — which a fresh conversation proves when the file
// changed outside after the reader's read and its edit still lands.
func TestReadBaselineDoesNotCrossSessions(t *testing.T) {
	readCtx := WithConversationSessionID(context.Background(), "reader")
	store := resumeProofStore(t, "reader")
	for _, session := range []string{"bystander", "bystander2"} {
		if err := store.Ensure(context.Background(), session, session); err != nil {
			t.Fatal(err)
		}
	}
	tmp := t.TempDir()
	path := filepath.Join(tmp, "notes.md")
	if err := os.WriteFile(path, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	abs := readForTest(t, readCtx, resumeProofState(t, tmp, store), path)

	// The bystander never read the file; read-on-edit succeeds and registers a
	// baseline of its own, holding the pre-write bytes, under its own session.
	other := resumeProofState(t, tmp, store)
	editCtx := WithConversationSessionID(context.Background(), "bystander")
	if err := editForTest(other)(editCtx, path, "beta", "gamma"); err != nil {
		t.Fatalf("edit from a conversation that read nothing: %v", err)
	}
	bystander, ok, err := store.FileReadStateForSession(editCtx, "bystander", abs)
	if err != nil || !ok {
		t.Fatalf("bystander baseline: ok=%v err=%v", ok, err)
	}
	if bystander.SHA256 != sha256Hex([]byte("alpha\nbeta\n")) {
		t.Fatalf("bystander baseline SHA = %s, want the bytes its auto-read saw", bystander.SHA256)
	}
	reader, ok, err := store.FileReadStateForSession(readCtx, "reader", abs)
	if err != nil || !ok {
		t.Fatalf("reader baseline: ok=%v err=%v", ok, err)
	}
	if reader.SessionID != "reader" || reader.SHA256 != sha256Hex([]byte("alpha\nbeta\n")) {
		t.Fatalf("reader baseline = %+v, want the reader's own row unchanged", reader)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "alpha\ngamma\n" {
		t.Fatalf("file after the bystander edit = %q, want the replacement landed", got)
	}

	// The other direction: the reader reads a file, the file then changes
	// outside, and a brand-new conversation edits text only the new bytes hold.
	// It must not inherit the reader's stale baseline — its own auto-read is of
	// the current bytes, so the edit lands rather than being refused as changed
	// since a read it never took.
	fresh := filepath.Join(tmp, "second.md")
	if err := os.WriteFile(fresh, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	readForTest(t, readCtx, resumeProofState(t, tmp, store), fresh)
	if err := os.WriteFile(fresh, []byte("one\nTWO\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	freshState := resumeProofState(t, tmp, store)
	freshCtx := WithConversationSessionID(context.Background(), "bystander2")
	if err := editForTest(freshState)(freshCtx, fresh, "TWO", "three"); err != nil {
		t.Fatalf("fresh conversation edit over an externally changed file: %v", err)
	}
	second, err := os.ReadFile(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != "one\nthree\n" {
		t.Fatalf("file after the fresh conversation's edit = %q, want the replacement landed", second)
	}
}

// failingReadStateStore answers every baseline lookup with one error, which is
// the shape of a state file that cannot be opened rather than of a file the
// model never read.
type failingReadStateStore struct{ err error }

func (f failingReadStateStore) SaveFileReadState(context.Context, state.FileReadState) error {
	return nil
}

func (f failingReadStateStore) FileReadStateForSession(context.Context, string, string) (state.FileReadState, bool, error) {
	return state.FileReadState{}, false, f.err
}

// TestReadBaselinePersistenceErrorDoesNotMasqueradeAsUnread pins the difference
// between "this conversation has no baseline" and "the baselines could not be
// read": a store failure surfaces as itself, and never as an instruction to
// re-read — nor as a write.
func TestReadBaselinePersistenceErrorDoesNotMasqueradeAsUnread(t *testing.T) {
	sentinel := errors.New("state database is locked")
	ctx := WithConversationSessionID(context.Background(), "reader")
	tmp := t.TempDir()
	path := filepath.Join(tmp, "notes.md")
	if err := os.WriteFile(path, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := resumeProofState(t, tmp, failingReadStateStore{err: sentinel})
	err := editForTest(st)(ctx, path, "beta", "gamma")
	if !errors.Is(err, sentinel) {
		t.Fatalf("edit error = %v, want the store's own failure", err)
	}
	if strings.Contains(err.Error(), "must read_file") {
		t.Fatalf("a store failure was reported as an unread file: %v", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != "alpha\nbeta\n" {
		t.Fatalf("file after the failed lookup = %q, want it untouched", got)
	}
}

// TestWriteFileAfterResumeRestoresReadBaseline pins the same recovery for the
// other tool that guards an existing file: an overwriting write_file resumes
// from the persisted baseline, and still refuses a file that changed outside the
// conversation.
func TestWriteFileAfterResumeRestoresReadBaseline(t *testing.T) {
	ctx := WithConversationSessionID(context.Background(), "resume-writer")
	store := resumeProofStore(t, "resume-writer")
	tmp := t.TempDir()
	path := filepath.Join(tmp, "notes.md")
	if err := os.WriteFile(path, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	readForTest(t, ctx, resumeProofState(t, tmp, store), path)

	write := func(st *State, content string) error {
		writeTool, err := NewFileWriteTool(st, nil)
		if err != nil {
			return err
		}
		args, err := json.Marshal(FileWriteInput{FilePath: path, Content: content})
		if err != nil {
			return err
		}
		_, err = writeTool.Handle(ctx, string(args))
		return err
	}
	after := resumeProofState(t, tmp, store)
	if err := write(after, "rewritten after resume\n"); err != nil {
		t.Fatalf("write after resume: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "rewritten after resume\n" {
		t.Fatalf("file after the resumed write = %q", got)
	}

	// The external-change half: a file rewritten behind the conversation's back
	// is refused even though a baseline exists.
	other := filepath.Join(tmp, "other.md")
	if err := os.WriteFile(other, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	readForTest(t, ctx, resumeProofState(t, tmp, store), other)
	if err := os.WriteFile(other, []byte("one\nTWO\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refusing := resumeProofState(t, tmp, store)
	writeTool, err := NewFileWriteTool(refusing, nil)
	if err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(FileWriteInput{FilePath: other, Content: "clobbered\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeTool.Handle(ctx, string(args)); err == nil || !strings.Contains(err.Error(), "file changed since last read") {
		t.Fatalf("write over an externally changed file err=%v, want file changed since last read", err)
	}
	kept, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	if string(kept) != "one\nTWO\n" {
		t.Fatalf("file after the refused write = %q, want the external content kept", kept)
	}
}

// TestWriteFileOverwriteWithoutPriorReadSucceedsAndRegistersBaseline pins
// read-on-write: an overwrite of a file the conversation never read reads it
// first — under the same lock — so the baseline it registers holds the
// pre-write bytes and the pre-write snapshot keeps them for rewind.
func TestWriteFileOverwriteWithoutPriorReadSucceedsAndRegistersBaseline(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(t.TempDir(), "history")
	store := resumeProofStore(t, "unread-writer")
	ctx := WithProjectRoot(WithProjectType(WithConversationSessionID(context.Background(), "unread-writer"), "coding"), dir)
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, tool := writeToolNoBaseline(t, dir)
	st.SetHistoryDir(hist)
	st.SetReadStateStore(store)
	rec := &recordingFileChanges{}
	st.SetFileChangeRecorder(rec)

	args, err := json.Marshal(FileWriteInput{FilePath: path, Content: "new\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Handle(ctx, string(args)); err != nil {
		t.Fatalf("overwrite without a prior read: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new\n" {
		t.Fatalf("file after the unread overwrite = %q, want the new content", got)
	}

	states := st.ReadStates()
	if len(states) != 1 {
		t.Fatalf("the overwrite left %d baselines, want the one file it touched", len(states))
	}
	persisted, ok, err := store.FileReadStateForSession(ctx, "unread-writer", states[0].AbsPath)
	if err != nil || !ok {
		t.Fatalf("persisted baseline for the auto-read: ok=%v err=%v", ok, err)
	}
	if persisted.SHA256 != sha256Hex([]byte("old\n")) {
		t.Fatalf("persisted baseline SHA = %s, want the pre-write bytes", persisted.SHA256)
	}
	snapshots, err := filepath.Glob(filepath.Join(hist, "*", "*", "*.snapshot"))
	if err != nil {
		t.Fatalf("glob snapshots: %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("snapshots = %d, want exactly 1 for the overwrite", len(snapshots))
	}
	snapshot, err := os.ReadFile(snapshots[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(snapshot) != "old\n" {
		t.Fatalf("snapshot = %q, want the pre-write bytes", snapshot)
	}
	if len(rec.got) != 1 || !rec.got[0].ExistedBefore {
		t.Fatalf("file changes = %+v, want one change over the existing file", rec.got)
	}
}

// TestWriteFileOverwriteAutoReadThenExternalChangeStillRejected pins that the
// baseline an unread overwrite takes itself guards what follows: a file
// rewritten behind the conversation's back afterwards — same size, same mtime,
// different bytes — refuses the next overwrite and the external content
// survives.
func TestWriteFileOverwriteAutoReadThenExternalChangeStillRejected(t *testing.T) {
	dir := t.TempDir()
	ctx := WithConversationSessionID(context.Background(), "unread-external")
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, tool := writeToolNoBaseline(t, dir)

	write := func(content string) error {
		args, err := json.Marshal(FileWriteInput{FilePath: path, Content: content})
		if err != nil {
			t.Fatal(err)
		}
		_, err = tool.Handle(ctx, string(args))
		return err
	}
	if err := write("first\n"); err != nil {
		t.Fatalf("unread overwrite: %v", err)
	}
	rs, ok := st.GetReadState(path)
	if !ok {
		t.Fatal("no baseline after the unread overwrite")
	}
	external := []byte("third\n")
	if err := os.WriteFile(path, external, 0o644); err != nil {
		t.Fatal(err)
	}
	// Same size, and the mtime restored to what the overwrite itself left: only
	// the content hash can tell the two apart, which is the check this rests on.
	mod := rs.ModTime
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}

	if err := write("zzz\n"); err == nil || !strings.Contains(err.Error(), "file changed since last read") {
		t.Fatalf("overwrite after an external change err=%v, want file changed since last read", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, external) {
		t.Fatalf("file after the refused overwrite = %q, want the external content kept", got)
	}
}

// writeOverBudgetFile writes a text file whose lines are long enough that a
// 200-line window lands beyond ReadFileMaxResultTokens, and returns its path.
func writeOverBudgetFile(t *testing.T, tmp string) string {
	t.Helper()
	var b strings.Builder
	for i := 0; i < 1700; i++ {
		fmt.Fprintf(&b, "line %04d %s\n", i, strings.Repeat("x", 590))
	}
	p := filepath.Join(tmp, "big.txt")
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write big file: %v", err)
	}
	return p
}

// TestReadFileOverBudgetWindowIsShortenedNotRefused pins the read contract for
// a window the one-read budget cannot hold: the read is cut to what fits and
// says so, never refused. A refusal loses the whole file, and the default
// window (200 lines) is already over the budget on a dense file, so a read
// that names no offset and no limit would fail on exactly the files it is
// needed for.
func TestReadFileOverBudgetWindowIsShortenedNotRefused(t *testing.T) {
	tmp := t.TempDir()
	p := writeOverBudgetFile(t, tmp)
	st := NewState(tmp)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	for _, tc := range []struct {
		name string
		args string
	}{
		{"explicit window over budget", `{"file_path":"` + escapeJSONPath(p) + `","offset":0,"limit":200}`},
		{"default window over budget", `{"file_path":"` + escapeJSONPath(p) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithToolCompletionCapture(context.Background())
			result, err := readTool.Handle(ctx, tc.args)
			if err != nil {
				t.Fatalf("an over-budget window must be shortened, not refused: %v", err)
			}
			out, ok := result.(string)
			if !ok {
				t.Fatalf("result type %T, want string", result)
			}
			if tokens := llm.EstimateText(out); tokens > ReadFileMaxResultTokens {
				t.Fatalf("returned %d tokens, want at most %d", tokens, ReadFileMaxResultTokens)
			}
			if !strings.Contains(out, "note: this read was shortened") {
				t.Fatalf("a shortened read must say so: %.160q", out)
			}
			if !strings.Contains(out, fmt.Sprintf("%d", ReadFileMaxResultTokens)) {
				t.Fatalf("the note must name the budget: %.160q", out)
			}
			if !strings.Contains(out, "1|line 0000 ") {
				t.Fatalf("the head of the file must still be there: %.160q", out)
			}
			completion, ok := ToolCompletionFromContext(ctx)
			if !ok {
				t.Fatal("expected tool completion capture")
			}
			shown, _ := completion.Output["result_lines"].(int)
			if shown <= 0 || shown >= DefaultPageLimit {
				t.Fatalf("result_lines=%d, want a window shorter than the %d asked for", shown, DefaultPageLimit)
			}
			if completion.Output["budget_truncated"] != true {
				t.Fatalf("expected budget_truncated output, got %#v", completion.Output)
			}
			if completion.Output["auto_paged"] != true {
				t.Fatalf("expected auto_paged output, got %#v", completion.Output)
			}
			nextOffset, _ := completion.Output["next_offset"].(int)
			if nextOffset != shown {
				t.Fatalf("next_offset=%d, want %d (the first line not shown)", nextOffset, shown)
			}
			if !strings.Contains(out, fmt.Sprintf("offset %d", nextOffset)) {
				t.Fatalf("the note must name the offset the rest starts at: %.240q", out)
			}
		})
	}
}

func TestReadFileNarrowWindowFits(t *testing.T) {
	tmp := t.TempDir()
	p := writeOverBudgetFile(t, tmp)
	st := NewState(tmp)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	result, err := readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`","offset":0,"limit":20}`)
	if err != nil {
		t.Fatalf("narrow window must fit: %v", err)
	}
	out, ok := result.(string)
	if !ok {
		t.Fatalf("result type %T, want string", result)
	}
	if strings.Count(out, "\n")+1 != 20 {
		t.Fatalf("got %d lines, want 20: %.120q", strings.Count(out, "\n")+1, out)
	}
	if !strings.HasPrefix(out, "1|line 0000 ") {
		t.Fatalf("expected line-number prefix on first line: %.80q", out)
	}
}

func TestReadFileTruncatesOneLongLine(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "one-line.txt")
	if err := os.WriteFile(p, []byte(strings.Repeat("y", 50000)), 0o644); err != nil {
		t.Fatalf("write one-line file: %v", err)
	}
	st := NewState(tmp)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	result, err := readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(p)+`"}`)
	if err != nil {
		t.Fatalf("a single long line must still be readable: %v", err)
	}
	out, ok := result.(string)
	if !ok {
		t.Fatalf("result type %T, want string", result)
	}
	if !strings.Contains(out, "48000 chars omitted from this line") {
		t.Fatalf("expected the omitted marker naming 48000 chars: %.120q", out)
	}
	if !strings.HasPrefix(out, "1|"+strings.Repeat("y", 2000)) {
		t.Fatalf("expected the first 2000 chars of the line kept: %.120q", out)
	}
	if strings.Contains(out, strings.Repeat("y", 2100)) {
		t.Fatalf("line must be cut at ReadFileMaxLineChars: %d bytes", len(out))
	}
}

func TestReadFileResultIsNotSpilled(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "paged.txt")
	var b strings.Builder
	for i := 0; i < 60000; i++ {
		b.WriteString("rows\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write paged file: %v", err)
	}
	st := NewState(tmp)
	spillDir := t.TempDir()
	st.SetToolResultDir(spillDir)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	for _, args := range []string{
		`{"file_path":"` + escapeJSONPath(p) + `","offset":0}`,
		`{"file_path":"` + escapeJSONPath(p) + `","offset":200}`,
	} {
		if _, err := readTool.Handle(context.Background(), args); err != nil {
			t.Fatalf("paged read %s: %v", args, err)
		}
	}
	entries, err := os.ReadDir(spillDir)
	if err != nil {
		if os.IsNotExist(err) {
			return // the directory itself never came to be: nothing was spilled
		}
		t.Fatalf("read spill dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("read_file must not spill files, found %d: %v", len(entries), entries)
	}
}

// TestDraftWritesCarryTheDraftDirectory pins the fact a "Draft … saved" hint
// needs (plan 425 D8): a write redirected into a draft reports the draft's own
// directory, not only the file it wrote. A SKILL.md write's path happens to name
// a file inside that directory, but a sub-file write's does not, so the
// directory is the only fact the turn's end can re-check the draft against.
func TestDraftWritesCarryTheDraftDirectory(t *testing.T) {
	st, root, writeTool := draftTestWorkspace(t)
	formal := filepath.Join(root, "gateway-ops", "SKILL.md")
	// The resolver canonicalizes the root, so a temporary directory behind a
	// symlinked /var spells the draft's own path the long way.
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	draftDir := filepath.Join(canonicalRoot, ".drafts", "gateway-ops")
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readTool.Handle(context.Background(), `{"file_path":"`+escapeJSONPath(formal)+`"}`); err != nil {
		t.Fatalf("read_file: %v", err)
	}

	draftFacts := func(t *testing.T, ctx context.Context) map[string]any {
		t.Helper()
		completion, ok := ToolCompletionFromContext(ctx)
		if !ok {
			t.Fatal("expected tool completion capture")
		}
		facts, _ := completion.Output["skill_draft"].(map[string]any)
		if facts == nil {
			t.Fatalf("the write reported no skill_draft: %#v", completion.Output)
		}
		return facts
	}

	// write_file
	ctx := WithToolCompletionCapture(context.Background())
	if _, err := writeTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(formal)+`","content":"---\nname: gateway-ops\ndescription: runbook\n---\n\nv2 draft body\n"}`); err != nil {
		t.Fatalf("write_file: %v", err)
	}
	facts := draftFacts(t, ctx)
	if facts["skill"] != "gateway-ops" {
		t.Fatalf("skill_draft.skill = %#v", facts["skill"])
	}
	if facts["draft_path"] != filepath.Join(draftDir, "SKILL.md") {
		t.Fatalf("skill_draft.draft_path = %#v, want the written file", facts["draft_path"])
	}
	if facts["draft_dir"] != draftDir {
		t.Fatalf("skill_draft.draft_dir = %#v, want %q", facts["draft_dir"], draftDir)
	}

	// edit_file — the same draft, a different emitter.
	editTool, err := NewFileEditTool(st)
	if err != nil {
		t.Fatal(err)
	}
	ctx = WithToolCompletionCapture(context.Background())
	if _, err := editTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(formal)+`","old_string":"v2 draft body","new_string":"v3 draft body"}`); err != nil {
		t.Fatalf("edit_file: %v", err)
	}
	facts = draftFacts(t, ctx)
	if facts["draft_dir"] != draftDir {
		t.Fatalf("edit_file skill_draft.draft_dir = %#v, want %q", facts["draft_dir"], draftDir)
	}
}

func planProvenanceToolCtx(sid, planDir, mode string) context.Context {
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	ctx = WithConversationSessionID(ctx, sid)
	ctx = WithAllowedPlanPath(ctx, planDir)
	if mode != "" {
		ctx = WithMode(ctx, mode)
	}
	return ctx
}

// The audit skill writes plans directly with the file tools in agent mode,
// with no exit_plan_mode delivery: the write hooks the harness's provenance
// record straight into the plan file, and the conversation's read baseline is
// refreshed so the next edit is not refused as an external change.
func TestAgentModePlanWriteIsStampedAndStaysEditable(t *testing.T) {
	workspace := t.TempDir()
	planDir := state.PlanDir("", workspace)
	st := NewState(workspace)
	var stamped []string
	st.SetPlanProvenanceHook(func(ctx context.Context, absPath string) {
		stamped = append(stamped, absPath)
		if err := state.WritePlanProvenance(absPath, state.PlanProvenance{
			Model:             "openai/gpt-5.1@high",
			ReviewRounds:      2,
			LastReviewVerdict: "Verdict: approve — sound.",
		}); err != nil {
			t.Fatalf("WritePlanProvenance: %v", err)
		}
	})
	writeTool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	editTool, err := NewFileEditTool(st)
	if err != nil {
		t.Fatalf("NewFileEditTool: %v", err)
	}
	ctx := planProvenanceToolCtx("session-1", planDir, "agent")
	planFile := filepath.Join(planDir, "527-plan.md")

	writeArgs, _ := json.Marshal(FileWriteInput{FilePath: planFile, Content: "# Plan 527\n\n## Steps\n\n1. Do it.\n"})
	if _, err := writeTool.Handle(ctx, string(writeArgs)); err != nil {
		t.Fatalf("write_file: %v", err)
	}
	if len(stamped) != 1 || stamped[0] != planFile {
		t.Fatalf("plan provenance hook calls = %v, want [%s]", stamped, planFile)
	}
	got, err := os.ReadFile(planFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# Plan 527\n\n- **Generated and delivered by**: openai/gpt-5.1@high\n",
		"- **Review rounds**: 2\n",
		"- **Last review conclusion**: Verdict: approve — sound.\n\n## Steps\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("stamped plan file lacks %q:\n%s", want, got)
		}
	}

	editArgs, _ := json.Marshal(FileEditInput{FilePath: planFile, OldString: "1. Do it.", NewString: "1. Do it well."})
	if _, err := editTool.Handle(ctx, string(editArgs)); err != nil {
		t.Fatalf("edit_file after the stamp: %v", err)
	}
	got, err = os.ReadFile(planFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "1. Do it well.") {
		t.Fatalf("edit did not land:\n%s", got)
	}
	if strings.Count(string(got), "- **Generated and delivered by**: ") != 1 {
		t.Fatalf("provenance block duplicated or lost:\n%s", got)
	}
	if len(stamped) != 2 {
		t.Fatalf("hook calls after edit = %d, want 2", len(stamped))
	}
}

// Plan mode's own writes wait for exit_plan_mode's delivery stamp, so the
// file the model is still writing carries no provenance block yet.
func TestPlanModePlanWriteWaitsForTheDeliveryStamp(t *testing.T) {
	workspace := t.TempDir()
	planDir := state.PlanDir("", workspace)
	st := NewState(workspace)
	calls := 0
	st.SetPlanProvenanceHook(func(ctx context.Context, absPath string) { calls++ })
	writeTool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	ctx := planProvenanceToolCtx("session-1", planDir, "plan")
	planFile := filepath.Join(planDir, "001-plan.md")
	writeArgs, _ := json.Marshal(FileWriteInput{FilePath: planFile, Content: "# Plan 001\n\nBody.\n"})
	if _, err := writeTool.Handle(ctx, string(writeArgs)); err != nil {
		t.Fatalf("write_file: %v", err)
	}
	if calls != 0 {
		t.Fatalf("plan-mode write stamped %d times, want 0", calls)
	}
	got, err := os.ReadFile(planFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "Generated and delivered by") {
		t.Fatalf("plan-mode write was stamped early:\n%s", got)
	}
}

// Only plan documents in the plan directory are stamped: the shared README
// index, non-markdown files and hidden files stay untouched.
func TestPlanProvenanceSkipsIndexAndNonPlanFiles(t *testing.T) {
	workspace := t.TempDir()
	planDir := state.PlanDir("", workspace)
	st := NewState(workspace)
	var stamped []string
	st.SetPlanProvenanceHook(func(ctx context.Context, absPath string) { stamped = append(stamped, absPath) })
	writeTool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	ctx := planProvenanceToolCtx("session-1", planDir, "agent")
	for _, name := range []string{"README.md", "notes.txt", ".hidden.md"} {
		path := filepath.Join(planDir, name)
		args, _ := json.Marshal(FileWriteInput{FilePath: path, Content: "# x\n"})
		if _, err := writeTool.Handle(ctx, string(args)); err != nil {
			t.Fatalf("write_file %s: %v", name, err)
		}
	}
	if len(stamped) != 0 {
		t.Fatalf("stamped non-plan files: %v", stamped)
	}
}

// TestFileToolsBeforeModePreserved pins the file-tool mode rows: an edit over
// an executable script records the savepoint's 0100755 (the edit restores the
// executable bit later), and a write through a symlink records the regular
// file mode the atomic write actually replaces the link with — never 0120000.
func TestFileToolsBeforeModePreserved(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(t.TempDir(), "history")
	st, rec, ctx := snapshotTestState(t, dir, hist)
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatal(err)
	}
	writeTool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	editTool, err := NewFileEditTool(st)
	if err != nil {
		t.Fatal(err)
	}

	script := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(script, []byte("echo one\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := readTool.Handle(ctx, `{"file_path":"`+escapeJSONPath(script)+`"}`); err != nil {
		t.Fatal(err)
	}
	editArgs, err := json.Marshal(FileEditInput{FilePath: script, OldString: "one", NewString: "two"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := editTool.Handle(ctx, string(editArgs)); err != nil {
		t.Fatal(err)
	}
	if len(rec.got) != 1 {
		t.Fatalf("rows = %d, want 1", len(rec.got))
	}
	row := rec.got[0]
	if row.BeforeMode != 0o100755 {
		t.Fatalf("BeforeMode = %o, want 0100755 (%d)", row.BeforeMode, 0o100755)
	}
	if row.Origin != "file_tool" {
		t.Fatalf("Origin = %q, want file_tool", row.Origin)
	}
	if row.Path != resolveForLedger(script) {
		t.Fatalf("Path = %q, want the canonical %q", row.Path, resolveForLedger(script))
	}

	// A symlink whose target is a regular file: os.Stat reads the target's
	// mode; the write replaces the link with a regular file.
	rec.got = nil
	target := filepath.Join(dir, "target.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.WriteFile(target, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	writeArgs, err := json.Marshal(FileWriteInput{FilePath: link, Content: "new\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeTool.Handle(ctx, string(writeArgs)); err != nil {
		t.Fatal(err)
	}
	if len(rec.got) != 1 {
		t.Fatalf("symlink rows = %d, want 1", len(rec.got))
	}
	sym := rec.got[0]
	if sym.BeforeMode&0o170000 == 0o120000 {
		t.Fatalf("symlink row BeforeMode = %o, want a regular-file mode", sym.BeforeMode)
	}
	if sym.BeforeMode&0o777 != 0o640 {
		t.Fatalf("symlink row BeforeMode = %o, want the target's 0640", sym.BeforeMode)
	}
}

// TestFileToolLedgerSkipsNonGated pins the gate on the tool side: a batch
// conversation and a rootless one record no ledger rows and leave no
// pre-write snapshots behind.
func TestFileToolLedgerSkipsNonGated(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"batch":     WithProjectRoot(WithProjectType(WithConversationSessionID(context.Background(), "batch-sess"), "batch"), t.TempDir()),
		"no-root":   WithProjectType(WithConversationSessionID(context.Background(), "rootless"), "coding"),
		"no-record": context.Background(),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			hist := filepath.Join(t.TempDir(), "history")
			st := NewState(dir)
			st.SetHistoryDir(hist)
			rec := &recordingFileChanges{}
			st.SetFileChangeRecorder(rec)
			writeTool, err := NewFileWriteTool(st, nil)
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "made.txt")
			args, err := json.Marshal(FileWriteInput{FilePath: target, Content: "x\n"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := writeTool.Handle(ctx, string(args)); err != nil {
				t.Fatal(err)
			}
			if len(rec.got) != 0 {
				t.Fatalf("non-gated write recorded %+v, want nothing", rec.got)
			}
			snapshots, err := filepath.Glob(filepath.Join(hist, "*", "*", "*.snapshot"))
			if err != nil {
				t.Fatal(err)
			}
			if len(snapshots) != 0 {
				t.Fatalf("non-gated write left snapshots %v, want none", snapshots)
			}
		})
	}
}

// TestSnapshotBeforeWriteContentAddressed pins the content-addressed
// snapshots: the same bytes snapshot once (same path for every caller,
// including concurrent ones), different bytes get their own file, and the
// file holds the bytes exactly.
func TestSnapshotBeforeWriteContentAddressed(t *testing.T) {
	dir := t.TempDir()
	st := NewState(dir)
	st.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	ctx := WithConversationSessionID(context.Background(), "sess-snap")

	first, err := st.SnapshotBeforeWrite(ctx, "/repo/a.txt", []byte("same\n"), true)
	if err != nil || first == "" {
		t.Fatalf("first snapshot: %q %v", first, err)
	}
	second, err := st.SnapshotBeforeWrite(ctx, "/repo/a.txt", []byte("same\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("same content snapshotted to %q and %q, want one file", first, second)
	}
	other, err := st.SnapshotBeforeWrite(ctx, "/repo/a.txt", []byte("different\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	if other == first {
		t.Fatal("different content reused the same snapshot file")
	}
	got, err := os.ReadFile(first)
	if err != nil || string(got) != "same\n" {
		t.Fatalf("snapshot content = %q err=%v", got, err)
	}

	var wg sync.WaitGroup
	paths := make([]string, 8)
	errs := make([]error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p, err := st.SnapshotBeforeWrite(ctx, "/repo/concurrent.txt", []byte("race\n"), true)
			paths[i], errs[i] = p, err
		}(i)
	}
	wg.Wait()
	for i := 0; i < 8; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent snapshot %d: %v", i, errs[i])
		}
		if paths[i] != paths[0] {
			t.Fatalf("concurrent snapshot %d = %q, want %q", i, paths[i], paths[0])
		}
	}
}

// TestLedgerPathNormalizationSameFile pins that the file-tool ledger and the
// shell ledger spell one file the same way: a conversation whose project root
// is reached through a symlink records the canonical path both ways.
func TestLedgerPathNormalizationSameFile(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	realDir := t.TempDir()
	linkRoot := filepath.Join(t.TempDir(), "link-root")
	if err := os.Symlink(realDir, linkRoot); err != nil {
		t.Fatal(err)
	}
	st := NewState(linkRoot)
	st.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	rec := &recordingShellLedger{}
	st.SetFileChangeRecorder(rec)
	shellTool, err := NewShellTool(st, &AgentToolRuntime{
		Home: t.TempDir(),
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(linkRoot, "a.txt")
	ctx := WithProjectRoot(WithProjectType(WithConversationSessionID(context.Background(), "sess-link"), "coding"), linkRoot)
	ctx = WithTurnAnchorMessageID(ctx, 5)
	if err := os.WriteFile(target, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(FileWriteInput{FilePath: target, Content: "v2\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeTool.Handle(ctx, string(args)); err != nil {
		t.Fatal(err)
	}
	if _, err := shellTool.Handle(ctx, `{"command":"printf 'v3\\n' > a.txt"}`); err != nil {
		t.Fatal(err)
	}
	rows, _ := rec.snapshot()
	if len(rows) < 2 {
		t.Fatalf("rows = %+v, want the file-tool row and the shell row", rows)
	}
	paths := map[string]int{}
	for _, row := range rows {
		if filepath.Base(row.Path) == "a.txt" {
			paths[row.Path]++
		}
	}
	if len(paths) != 1 {
		t.Fatalf("a.txt recorded under %v, want one canonical spelling", paths)
	}
	resolvedDir, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	canonical := filepath.Join(resolvedDir, "a.txt")
	for p := range paths {
		if p != canonical {
			t.Fatalf("recorded path = %q, want the symlink-resolved %q", p, canonical)
		}
	}
}
