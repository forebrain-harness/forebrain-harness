package gateway

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// writeGatewaySkill creates one skill directory with a valid SKILL.md under
// root and returns its directory.
func writeGatewaySkill(t *testing.T, root string, name string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(
		"---\nname: "+name+"\ndescription: "+name+" skill\n---\n\nbody\n"), 0o644))
	return dir
}

func skillDownloadURL(id string, name string) string {
	if strings.TrimSpace(id) != "" {
		return "/api/v1/projects/" + id + "/skills/" + name + "/download"
	}
	return "/api/skills/" + name + "/download"
}

func readZipNames(t *testing.T, body []byte) []string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	require.NoError(t, err)
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}

func TestSkillDownloadSingleIsZipWithSkillMd(t *testing.T) {
	s, home, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "demo")
	writeGatewaySkill(t, filepath.Join(home, "skills", ".system"), "builtin-demo")

	rr := httptest.NewRecorder()
	s.handleSkillDownload(rr, withNamedParam(httptest.NewRequest(http.MethodGet, skillDownloadURL("", "builtin-demo"), nil), "name", "builtin-demo"))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Equal(t, "application/zip", rr.Header().Get("Content-Type"))
	require.Contains(t, rr.Header().Get("Content-Disposition"), "builtin-demo.zip")
	names := readZipNames(t, rr.Body.Bytes())
	require.Contains(t, names, "SKILL.md")

	rr = httptest.NewRecorder()
	s.handleSkillDownload(rr, withNamedParam(httptest.NewRequest(http.MethodGet, skillDownloadURL("", "missing"), nil), "name", "missing"))
	require.Equal(t, http.StatusNotFound, rr.Code)
}

func TestSkillDownloadBatchHasOneTopDirPerSkill(t *testing.T) {
	s, _, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "one")
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "two")

	body := strings.NewReader(`{"names":["one","two"]}`)
	rr := httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download", body))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	names := readZipNames(t, rr.Body.Bytes())
	require.Contains(t, names, "one/SKILL.md")
	require.Contains(t, names, "two/SKILL.md")
	require.NotContains(t, names, "SKILL.md")
}

func TestSkillDownloadBatchMissingNamesFailsWholeRequest(t *testing.T) {
	s, _, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "one")

	body := strings.NewReader(`{"names":["one","gone"]}`)
	rr := httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download", body))
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "gone")
}

func TestSkillDownloadBatchCapsNames(t *testing.T) {
	s, _, _ := rulesServer(t)
	names := make([]string, 51)
	for i := range names {
		names[i] = "skill"
	}
	var buf bytes.Buffer
	buf.WriteString(`{"names":[`)
	buf.WriteString(strings.TrimSuffix(strings.Repeat(`"skill",`, len(names)), ","))
	buf.WriteString("]}")
	rr := httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download", &buf))
	require.Equal(t, http.StatusBadRequest, rr.Code)
}

// The batch download body is one JSON document within a 64 KiB wire budget:
// trailing content is refused instead of downloaded, and a body past the
// budget is too large rather than a parse failure.
func TestSkillDownloadBatchRefusesTrailingAndOversizeBody(t *testing.T) {
	s, _, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "one")

	// A second document does not silently become the list that is downloaded.
	rr := httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download",
		strings.NewReader(`{"names":["one"]}{"names":["two"]}`)))
	require.Equal(t, http.StatusBadRequest, rr.Code, rr.Body.String())
	require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()))

	rr = httptest.NewRecorder()
	s.handleSkillsDownloadBatch(rr, httptest.NewRequest(http.MethodPost, "/api/skills/download",
		strings.NewReader(`{"names":["`+strings.Repeat("x", 64<<10)+`"]}`)))
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Equal(t, "request body too large", strings.TrimSpace(rr.Body.String()))
}

func TestSkillListCarriesOriginEditableAndDownloadURL(t *testing.T) {
	s, home, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "agent-skill")
	writeGatewaySkill(t, filepath.Join(home, "skills"), "shared-skill")
	writeGatewaySkill(t, filepath.Join(home, "skills", ".system"), "system-skill")

	rr := httptest.NewRecorder()
	s.handleSkillsList(rr, httptest.NewRequest(http.MethodGet, "/api/skills/", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, `"origin":"agent"`)
	require.Contains(t, body, `"origin":"shared"`)
	require.Contains(t, body, `"origin":"builtin"`)
	require.Contains(t, body, `"download_url":"/api/skills/agent-skill/download"`)
	// The global listing belongs to the primary agent: its rows are the
	// editable ones, everything else is inherited and read-only.
	require.Contains(t, body, `"name":"agent-skill","description":"agent-skill skill","root_path":"`+testkit.JSONPath(t, filepath.Join(workspace, "skills", "agent-skill"))+`","origin":"agent","enabled":true,"editable":true`)
	require.NotContains(t, body, `"source":`)
	require.NotContains(t, body, `"trust":`)
	require.Contains(t, body, `"origin":"builtin","enabled":true,"editable":false`)
}

// Two roots offering the same name are one row in the listing — the unshadowed
// one — so that is the copy downloads, edits and deletes must act on.
func TestLocateSkillPicksTheLoadedCopy(t *testing.T) {
	_, home, workspace := rulesServer(t)
	sharedDir := writeGatewaySkill(t, filepath.Join(home, "skills"), "demo")
	writeGatewaySkill(t, filepath.Join(home, "skills", ".system"), "demo")

	svc := skill.NewServiceForWorkspace(home, workspace)
	entry, ok := locateSkill(svc, "demo")
	require.True(t, ok)
	require.Equal(t, skill.CanonicalSkillPath(sharedDir), skill.CanonicalSkillPath(entry.Path))
	require.Equal(t, skill.OriginShared, entry.Origin)
}

// A gateway started inside a checkout carries that checkout as its launch
// project; the primary-agent listing it serves is still the agent's page, so
// agent rows stay the editable ones.
func TestSkillListOwnerFollowsTheRouteNotTheLaunchProject(t *testing.T) {
	s, _, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "agent-skill")
	s.Env.LaunchProject = safety.ProjectContext{Project: safety.Project{Root: t.TempDir(), VersionControlled: true}}

	rr := httptest.NewRecorder()
	s.handleSkillsList(rr, httptest.NewRequest(http.MethodGet, "/api/skills/", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"origin":"agent","enabled":true,"editable":true`)
}

func TestSkillDeleteOnlyInTheOwningLayer(t *testing.T) {
	s, home, workspace := rulesServer(t)
	agentSkill := writeGatewaySkill(t, filepath.Join(workspace, "skills"), "demo")
	writeGatewaySkill(t, filepath.Join(home, "skills"), "shared-demo")
	writeGatewaySkill(t, filepath.Join(home, "skills", ".system"), "builtin-demo")

	// Not the owning layer: the shared row cannot be deleted through the
	// agent scope, and a builtin is never deletable.
	rr := httptest.NewRecorder()
	req := withNamedParam(httptest.NewRequest(http.MethodDelete, "/api/skills/shared-demo?scope=agent", nil), "name", "shared-demo")
	s.handleSkillDelete(rr, req)
	require.Equal(t, http.StatusForbidden, rr.Code)

	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodDelete, "/api/skills/builtin-demo?scope=shared", nil), "name", "builtin-demo")
	s.handleSkillDelete(rr, req)
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.DirExists(t, filepath.Join(home, "skills", ".system", "builtin-demo"))

	// Owning layer: the agent row goes away and the listing follows.
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodDelete, "/api/skills/demo?scope=agent", nil), "name", "demo")
	s.handleSkillDelete(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoDirExists(t, agentSkill)

	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodDelete, "/api/skills/x?scope=agent", nil), "name", "../../etc")
	s.handleSkillDelete(rr, req)
	require.Equal(t, http.StatusBadRequest, rr.Code)
}

func TestSkillInstallUploadInstallsAndRejects(t *testing.T) {
	s, home, workspace := rulesServer(t)
	zipBodyFor := func(dest string) func(t *testing.T, entries map[string]string) (*bytes.Buffer, string) {
		return func(t *testing.T, entries map[string]string) (*bytes.Buffer, string) {
			t.Helper()
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			require.NoError(t, form.WriteField("dest_scope", dest))
			part, err := form.CreateFormFile("file", "demo.zip")
			require.NoError(t, err)
			zw := zip.NewWriter(part)
			for name, content := range entries {
				w, err := zw.Create(name)
				require.NoError(t, err)
				_, err = w.Write([]byte(content))
				require.NoError(t, err)
			}
			require.NoError(t, zw.Close())
			require.NoError(t, form.Close())
			return &body, form.FormDataContentType()
		}
	}
	zipBody := zipBodyFor("workspace")
	zipBodyShared := zipBodyFor("global")

	body, contentType := zipBody(t, map[string]string{
		"demo/SKILL.md": "---\nname: demo\ndescription: uploaded\n---\n\nbody\n",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/skills/install/upload", body)
	req.Header.Set("Content-Type", contentType)
	rr := httptest.NewRecorder()
	s.handleSkillsInstallUpload(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"installed":["demo"]`)
	require.FileExists(t, filepath.Join(workspace, "skills", "demo", "SKILL.md"))

	// Same name again: conflict, and the first install is untouched.
	body, contentType = zipBody(t, map[string]string{
		"demo/SKILL.md": "---\nname: demo\ndescription: overwritten\n---\n\nbody\n",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/skills/install/upload", body)
	req.Header.Set("Content-Type", contentType)
	rr = httptest.NewRecorder()
	s.handleSkillsInstallUpload(rr, req)
	require.Equal(t, http.StatusConflict, rr.Code)

	// rar is stated as unsupported, with the media-type status saying so.
	var body2 bytes.Buffer
	form := multipart.NewWriter(&body2)
	require.NoError(t, form.WriteField("dest_scope", "workspace"))
	part, err := form.CreateFormFile("file", "demo.rar")
	require.NoError(t, err)
	_, err = part.Write([]byte("Rar!\x1a\x07\x00"))
	require.NoError(t, err)
	require.NoError(t, form.Close())
	req = httptest.NewRequest(http.MethodPost, "/api/skills/install/upload", &body2)
	req.Header.Set("Content-Type", form.FormDataContentType())
	rr = httptest.NewRecorder()
	s.handleSkillsInstallUpload(rr, req)
	require.Equal(t, http.StatusUnsupportedMediaType, rr.Code)

	// dest_scope must name a real destination; anything else is refused.
	var body3 bytes.Buffer
	form = multipart.NewWriter(&body3)
	require.NoError(t, form.WriteField("dest_scope", "bogus"))
	part, err = form.CreateFormFile("file", "demo.zip")
	require.NoError(t, err)
	_, err = part.Write([]byte("PK\x03\x04not-really"))
	require.NoError(t, err)
	require.NoError(t, form.Close())
	req = httptest.NewRequest(http.MethodPost, "/api/skills/install/upload", &body3)
	req.Header.Set("Content-Type", form.FormDataContentType())
	rr = httptest.NewRecorder()
	s.handleSkillsInstallUpload(rr, req)
	require.Equal(t, http.StatusBadRequest, rr.Code)

	// The shared scope installs into <home>/skills.
	body4, contentType := zipBodyShared(t, map[string]string{
		"shared-demo/SKILL.md": "---\nname: shared-demo\ndescription: shared\n---\n\nbody\n",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/skills/install/upload", body4)
	req.Header.Set("Content-Type", contentType)
	rr = httptest.NewRecorder()
	s.handleSkillsInstallUpload(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.FileExists(t, filepath.Join(home, "skills", "shared-demo", "SKILL.md"))
}

// A registered project inside a larger checkout is its own project: the
// skills route must not walk up to the enclosing .git and relocate the
// project onto the checkout.
func TestProjectSkillLaunchKeepsRegisteredRoot(t *testing.T) {
	s, _, _ := rulesServer(t)
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	s.Projects = state.NewProjectStore(db, "main")

	checkout := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(checkout, ".git"), 0o755))
	inner := filepath.Join(checkout, "services", "api")
	writeGatewaySkill(t, filepath.Join(inner, ".forebrain", "skills"), "inner-skill")

	ctx := context.Background()
	created, err := s.Projects.Create(ctx, state.CreateProjectInput{Name: "inner", Root: inner})
	require.NoError(t, err)

	rr := httptest.NewRecorder()
	s.handleProjectSkillsList(rr, withNamedParam(httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+created.ID+"/skills", nil), "id", created.ID))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"name":"inner-skill"`)
}

// The project routes must see project rows as editable and inherited rows as
// read-only, and download URLs must point at the project routes.
func TestProjectSkillListScopesRowsToTheProjectLayer(t *testing.T) {
	s, home, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "agent-skill")
	projectRoot := t.TempDir()
	writeGatewaySkill(t, filepath.Join(projectRoot, ".forebrain", "skills"), "project-skill")
	project, err := safety.Resolve(projectRoot)
	require.NoError(t, err)
	require.NoError(t, safety.MarkTrusted(home, project))

	launch, err := safety.ResolveProjectContext(s.Home, projectRoot)
	require.NoError(t, err)
	rr := httptest.NewRecorder()
	s.handleSkillsListWith(launch, "proj-1", rr, httptest.NewRequest(http.MethodGet, "/api/v1/projects/proj-1/skills", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	body := rr.Body.String()
	require.Contains(t, body, `"origin":"project","enabled":true,"editable":true`)
	require.Contains(t, body, `"download_url":"/api/v1/projects/proj-1/skills/project-skill/download"`)
	require.Contains(t, body, `"origin":"agent","enabled":true,"editable":false`)
}

// workshopServer builds a server with one agent-scope skill (writable) and
// one built-in (read-only), plus a project store for session sources.
func workshopServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	s, home, workspace := rulesServer(t)
	// rulesServer already opened home's state database (s.Env.SQL holds the
	// pool); opening the same path again would drop and recreate the scratch
	// database under the live pool — on PostgreSQL that DROP is refused with
	// SQLSTATE 55006. One pool is also what the server itself runs on.
	s.RunRT = &state.RunStore{DB: s.Env.SQL}
	agentSkill := writeGatewaySkill(t, filepath.Join(workspace, "skills"), "workshop-skill")
	require.NoError(t, os.MkdirAll(filepath.Join(agentSkill, "evals"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(agentSkill, "evals", "evals.json"), []byte(`{"cases":[]}`), 0o644))
	builtin := writeGatewaySkill(t, filepath.Join(home, "skills", ".system"), "builtin-skill")
	return s, agentSkill, builtin
}

func TestWorkshopSkillFilesListReadAndWrite(t *testing.T) {
	s, agentSkill, _ := workshopServer(t)

	rr := httptest.NewRecorder()
	s.handleSkillFilesList(rr, withNamedParam(httptest.NewRequest(http.MethodGet, "/api/skills/workshop-skill/files", nil), "name", "workshop-skill"))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"path":"SKILL.md"`)
	require.Contains(t, rr.Body.String(), `"path":"evals/evals.json"`)
	require.Contains(t, rr.Body.String(), `"read_only":false`)

	rr = httptest.NewRecorder()
	s.handleSkillFileRead(rr, withNamedParam(httptest.NewRequest(http.MethodGet, "/api/skills/workshop-skill/file?path=SKILL.md", nil), "name", "workshop-skill"))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "workshop-skill skill")

	rr = httptest.NewRecorder()
	req := withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=evals/evals.json", strings.NewReader(`{"content":"{\"cases\":[{\"id\":\"one\"}]}"}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	// A versioned skill's workshop write lands in its draft, seeded from the
	// current files; the formal directory is the published copy and does not
	// move until a publish.
	// The draft lives beside the formal skills of its own layer: the skill root
	// is the agent workspace's skills directory, so the draft is
	// <root>/.drafts/<name> — one level up from the skill directory itself,
	// not two.
	draft := filepath.Join(filepath.Dir(agentSkill), ".drafts", "workshop-skill")
	raw, err := os.ReadFile(filepath.Join(draft, "evals", "evals.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"cases":[{"id":"one"}]}`, string(raw))
	formalRaw, err := os.ReadFile(filepath.Join(agentSkill, "evals", "evals.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"cases":[]}`, string(formalRaw))

	// The workshop read answers from the same draft the write went to. The
	// response carries the file's text as a JSON string, so the content is
	// compared decoded — a substring match on the raw body would only ever
	// see the escaped form.
	rr = httptest.NewRecorder()
	s.handleSkillFileRead(rr, withNamedParam(httptest.NewRequest(http.MethodGet, "/api/skills/workshop-skill/file?path=evals/evals.json", nil), "name", "workshop-skill"))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var readBack struct {
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &readBack))
	require.JSONEq(t, `{"cases":[{"id":"one"}]}`, readBack.Content)
}

func TestWorkshopSkillFileGuards(t *testing.T) {
	s, _, _ := workshopServer(t)

	// Escape attempts are refused, not resolved.
	rr := httptest.NewRecorder()
	s.handleSkillFileRead(rr, withNamedParam(httptest.NewRequest(http.MethodGet, "/api/skills/workshop-skill/file?path=../../x", nil), "name", "workshop-skill"))
	require.Equal(t, http.StatusBadRequest, rr.Code)

	rr = httptest.NewRecorder()
	req := withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=../escape.md", strings.NewReader(`{"content":"x"}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusBadRequest, rr.Code)

	// The built-in layer is read-only.
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/builtin-skill/file?path=SKILL.md", strings.NewReader(`{"content":"edited"}`)), "name", "builtin-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusForbidden, rr.Code)
	require.Contains(t, rr.Body.String(), "read-only")

	// Unknown skill names do not resolve to anything.
	rr = httptest.NewRecorder()
	s.handleSkillFilesList(rr, withNamedParam(httptest.NewRequest(http.MethodGet, "/api/skills/missing/files", nil), "name", "missing"))
	require.Equal(t, http.StatusNotFound, rr.Code)
}

// F15 (plan 638): the 1 MiB ceiling is the decoded content size, so a skill
// file that fits it is written however its JSON spelled the text — one escaped
// rune costs 6 wire bytes where the rune itself is 3.
func TestWorkshopSkillFileWriteAcceptsEscapedNonASCIIContent(t *testing.T) {
	s, agentSkill, _ := workshopServer(t)
	// The workshop write of a versioned skill lands in its draft.
	draft := filepath.Join(filepath.Dir(agentSkill), ".drafts", "workshop-skill")
	const runes = 300000
	escaped := `{"content":"` + strings.Repeat(`\u4e2d`, runes) + `"}`
	// The 900 KB of UTF-8 the escapes spell fits the 1 MiB ceiling; the 1.8 MB
	// of JSON that spells it is what the old wire limit refused.
	require.Less(t, 3*runes, workshopFileMaxBytes)
	require.Greater(t, len(escaped), workshopFileMaxBytes+(1<<16))

	rr := httptest.NewRecorder()
	req := withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=notes/zh.md", strings.NewReader(escaped)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(draft, "notes", "zh.md"))
	require.NoError(t, err)
	require.Len(t, raw, 3*runes)
	require.Equal(t, runes, strings.Count(string(raw), "中"))

	// A small Chinese file still round-trips as itself.
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=notes/small.md", strings.NewReader(`{"content":"你好，技能"}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err = os.ReadFile(filepath.Join(draft, "notes", "small.md"))
	require.NoError(t, err)
	require.Equal(t, "你好，技能", string(raw))

	// The content ceiling itself is unchanged: decoded content over 1 MiB gets
	// the answer it has always got, and nothing lands in the draft.
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=big.md", strings.NewReader(`{"content":"`+strings.Repeat("x", workshopFileMaxBytes+1)+`"}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "content exceeds the 1 MiB write limit")
	require.NoFileExists(t, filepath.Join(draft, "big.md"))

	// A wire body past the escaped budget is refused as too large rather than
	// as malformed JSON.
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=huge.md", strings.NewReader(`{"content":"`+strings.Repeat(`\u4e2d`, 1100000)+`"}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "request body too large")
	require.NoFileExists(t, filepath.Join(draft, "huge.md"))
}

// F16 (plan 638): the skill file write reads one JSON document and nothing
// after it, the rule the memories write endpoint keeps; trailing content is
// refused instead of silently dropped.
func TestWorkshopSkillFileWriteRefusesTrailingJSON(t *testing.T) {
	s, agentSkill, _ := workshopServer(t)
	draft := filepath.Join(filepath.Dir(agentSkill), ".drafts", "workshop-skill")
	for _, body := range []string{
		`{"content":"first"}{"content":"second"}`,
		`{"content":"first"} {}`,
		`{"content":"first"} tail`,
	} {
		rr := httptest.NewRecorder()
		req := withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=trail.md", strings.NewReader(body)), "name", "workshop-skill")
		s.handleSkillFileWrite(rr, req)
		require.Equal(t, http.StatusBadRequest, rr.Code, body)
		require.Equal(t, "trailing JSON content", strings.TrimSpace(rr.Body.String()), body)
		require.NoFileExists(t, filepath.Join(draft, "trail.md"), body)
	}

	// Trailing whitespace is not a second document.
	rr := httptest.NewRecorder()
	req := withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=trail.md", strings.NewReader(`{"content":"kept"}`+"\n")), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw, err := os.ReadFile(filepath.Join(draft, "trail.md"))
	require.NoError(t, err)
	require.Equal(t, "kept", string(raw))

	// A trailing document past the wire budget is answered as too large, not
	// as trailing content: the budget is what the reader hits first.
	require.NoError(t, os.Remove(filepath.Join(draft, "trail.md")))
	rr = httptest.NewRecorder()
	req = withNamedParam(httptest.NewRequest(http.MethodPut, "/api/skills/workshop-skill/file?path=trail.md", strings.NewReader(`{"content":"kept"}`+strings.Repeat(" ", 7200000)+`{}`)), "name", "workshop-skill")
	s.handleSkillFileWrite(rr, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "request body too large")
	require.NoFileExists(t, filepath.Join(draft, "trail.md"))
}

func TestWorkshopExplicitSkillSelectionValidation(t *testing.T) {
	s, agentSkill, builtin := workshopServer(t)

	// A live skill directory with its discovered name resolves to what the
	// run's explicit load reads: that skill's SKILL.md, which must parse as
	// the very skill named.
	name, path, err := s.resolveExplicitSkillSelection("WORKSHOP-SKILL", agentSkill+string(filepath.Separator))
	require.NoError(t, err)
	require.Equal(t, "workshop-skill", name)
	require.Equal(t, filepath.Join(skill.CanonicalSkillPath(agentSkill), "SKILL.md"), path)
	activation, err := skill.LoadActivation(path)
	require.NoError(t, err)
	require.Equal(t, "workshop-skill", activation.Name)
	// Naming the SKILL.md itself — the slash handoff's spelling — is the
	// same selection.
	_, samePath, err := s.resolveExplicitSkillSelection("workshop-skill", filepath.Join(agentSkill, "SKILL.md"))
	require.NoError(t, err)
	require.Equal(t, path, samePath)
	// The built-in skill is part of the set too.
	_, _, err = s.resolveExplicitSkillSelection("builtin-skill", builtin)
	require.NoError(t, err)

	// An arbitrary path — or a name that disagrees with the path — is
	// refused: the model's instruction source is not client-chosen.
	_, _, err = s.resolveExplicitSkillSelection("not-the-name", agentSkill)
	require.Error(t, err)
	_, _, err = s.resolveExplicitSkillSelection("workshop-skill", "/tmp")
	require.Error(t, err)
	// Half a selection activates nothing in the run, so it is refused rather
	// than starting a turn that silently ignores it.
	_, _, err = s.resolveExplicitSkillSelection("", agentSkill)
	require.ErrorIs(t, err, errSkillSelectionIncomplete)
	_, _, err = s.resolveExplicitSkillSelection("workshop-skill", "")
	require.ErrorIs(t, err, errSkillSelectionIncomplete)
}

func TestChatSessionSourceWhitelistAndEcho(t *testing.T) {
	s, _, _ := workshopServer(t)
	s.Sessions = state.NewSessionStore(s.RunRT.DB, "main")

	create := func(body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.handleChatSessionCreate(rr, httptest.NewRequest(http.MethodPost, "/api/chat/sessions", strings.NewReader(body)))
		return rr
	}
	rr := create(`{"title":"w","source":"workshop"}`)
	require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	var created struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &created))
	// The created session is listed below only once it holds a message: a row
	// with no message is not a conversation.
	_, err := s.Sessions.Append(context.Background(), created.ID, "user", "hello")
	require.NoError(t, err)

	rr = create(`{"source":"secret"}`)
	require.Equal(t, http.StatusBadRequest, rr.Code)

	// The workshop listing is the one that carries the source; the drawer
	// asks for ordinary conversations only, both filtered in the query.
	listRR := httptest.NewRecorder()
	s.handleChatSessions(listRR, httptest.NewRequest(http.MethodGet, "/api/chat/sessions?source=workshop", nil))
	require.Equal(t, http.StatusOK, listRR.Code)
	require.Contains(t, listRR.Body.String(), `"source":"workshop"`)
}

// The primary agent's skill routes work in no project: a gateway launched in
// a trusted checkout neither lists that checkout's skills on the agent's page
// nor lets the agent's toggles answer for them.
func TestAgentSkillRoutesLeaveTheLaunchProjectOut(t *testing.T) {
	s, home, workspace := rulesServer(t)
	writeGatewaySkill(t, filepath.Join(workspace, "skills"), "agent-skill")
	launchRoot := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(launchRoot, ".git"), 0o755))
	writeGatewaySkill(t, filepath.Join(launchRoot, ".forebrain", "skills"), "launch-skill")
	require.NoError(t, safety.MarkTrusted(home, safety.Project{Root: launchRoot}))
	launch, err := safety.ResolveProjectContext(home, launchRoot)
	require.NoError(t, err)
	s.Env.LaunchProject = launch

	rr := httptest.NewRecorder()
	s.handleSkillsList(rr, httptest.NewRequest(http.MethodGet, "/api/skills/", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), `"name":"agent-skill"`)
	require.NotContains(t, rr.Body.String(), "launch-skill")

	// Turning every agent-page row off leaves the launch project's skill on.
	rr = httptest.NewRecorder()
	s.handleSkillsToggle(rr, httptest.NewRequest(http.MethodPost, "/api/skills/toggle", strings.NewReader(`{"enabled_paths":[]}`)))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	entries, err := skill.DiscoverForWorkspace(home, workspace, launchRoot)
	require.NoError(t, err)
	states := map[string]bool{}
	for _, entry := range entries {
		states[entry.Name] = entry.Enabled
	}
	require.Contains(t, states, "launch-skill")
	require.True(t, states["launch-skill"], "the agent page must not switch off a project's skill")
	require.False(t, states["agent-skill"])
}
