package gateway

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/stretchr/testify/require"
)

func TestReadListQueryClampsPageAndSize(t *testing.T) {
	read := func(rawURL string) listQuery {
		return readListQuery(httptest.NewRequest(http.MethodGet, rawURL, nil))
	}

	// A request that carries no "page" is not paged: the non-table callers
	// reading the same endpoints keep the answer they always got.
	q := read("/api/projects?page_size=0&order=up&q=%20%20needle%20")
	require.False(t, q.Paged)
	require.Equal(t, 1, q.Page)
	require.Equal(t, 10, q.PageSize)
	require.Equal(t, "", q.Order)
	require.Equal(t, "needle", q.Q)

	// "page" present: paged, and anything below 1 is the first page.
	for _, rawURL := range []string{"/api/projects?page=0", "/api/projects?page=1"} {
		q = read(rawURL)
		require.True(t, q.Paged, rawURL)
		require.Equal(t, 1, q.Page, rawURL)
	}

	q = read("/api/projects?page_size=1000")
	require.Equal(t, 100, q.PageSize)

	q = read("/api/projects?page=9&page_size=25&sort=created&order=desc")
	require.Equal(t, 9, q.Page)
	require.Equal(t, 25, q.PageSize)
	require.Equal(t, "created", q.Sort)
	require.Equal(t, "desc", q.Order)
}

func TestPageOfServesLastPageWhenPastTheEnd(t *testing.T) {
	items := make([]int, 25)
	for index := range items {
		items[index] = index
	}

	page, servedPage := pageOf(items, listQuery{Page: 9, PageSize: 10})
	require.Equal(t, 3, servedPage)
	require.Equal(t, items[20:25], page)

	// An empty list serves page 1 and stays a non-nil empty slice, so the
	// answer is [] rather than null.
	empty, emptyPage := pageOf([]string{}, listQuery{Page: 4, PageSize: 10})
	require.Equal(t, 1, emptyPage)
	require.NotNil(t, empty)
	require.Empty(t, empty)
}

func TestWriteListPageKeepsTheListKey(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeListPage(recorder, "rows", []string{"a", "b"}, 2, 1, listQuery{Page: 1, PageSize: 10}, map[string]any{"scope": "global"})

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	var body map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	rows, ok := body["rows"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 2)
	require.EqualValues(t, 2, body["total"])
	require.EqualValues(t, 1, body["page"])
	require.EqualValues(t, 10, body["page_size"])
	require.Equal(t, "global", body["scope"])
}

// ---- the log page (plan 287) ---------------------------------------------

// logFixture is a gateway on a temporary home that holds records, one project
// and one named conversation.
type logFixture struct {
	server  *Server
	project state.Project
	session string
	day     string
	dayDir  string
	// at is the instant every record in this fixture is written at. The day
	// and its directory are derived from this same instant, so a fixture made
	// just after midnight cannot disagree with the records it writes.
	at time.Time
}

func newLogFixture(t *testing.T) *logFixture {
	t.Helper()
	return newLogFixtureAt(t, time.Now().In(time.Local).Add(-5*time.Minute))
}

func newLogFixtureAt(t *testing.T, at time.Time) *logFixture {
	t.Helper()
	at = at.In(time.Local).Truncate(time.Millisecond)
	root := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(root, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctx := context.Background()
	projects := state.NewProjectStore(db, "main")
	projectRoot := filepath.Join(root, "repo")
	require.NoError(t, os.MkdirAll(projectRoot, 0o755))
	project, err := projects.Create(ctx, state.CreateProjectInput{
		Name:       "forebrain-harness",
		Root:       projectRoot,
		ProjectKey: state.ProjectKeyForRoot(projectRoot),
	})
	require.NoError(t, err)

	sessions := state.NewSessionStore(db, "main")
	session := "cli-0001"
	require.NoError(t, sessions.Ensure(ctx, session, session))
	require.NoError(t, sessions.SetTitle(ctx, session, "Gemini 工具循环 400 排查"))

	fixture := &logFixture{
		server:  &Server{Home: root, Projects: projects, Sessions: sessions},
		project: project,
		session: session,
		day:     at.Format("2006-01-02"),
		dayDir:  filepath.Join(root, "logs", at.Format("2006-01-02")),
		at:      at,
	}
	require.NoError(t, os.MkdirAll(fixture.dayDir, 0o755))
	return fixture
}

// writeRecords appends records the way a process does.
func (f *logFixture) writeRecords(t *testing.T, records ...telemetry.Record) {
	t.Helper()
	log := telemetry.OpenEventLog(f.server.Home, "gateway")
	t.Cleanup(func() { _ = log.Close() })
	for _, record := range records {
		log.Write(record)
	}
}

// writePayload writes one gzip payload under the day's x/.
func (f *logFixture) writePayload(t *testing.T, name string, body []byte) {
	t.Helper()
	dir := filepath.Join(f.dayDir, "x")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	file, err := os.Create(filepath.Join(dir, name))
	require.NoError(t, err)
	writer := gzip.NewWriter(file)
	_, err = writer.Write(body)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	require.NoError(t, file.Close())
}

// get calls one handler and returns its recorder.
func (f *logFixture) get(t *testing.T, target string, handler http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	return cronRequest(t, f.server, http.MethodGet, target, nil, handler)
}

func TestLogsListsRecordsWithNames(t *testing.T) {
	fixture := newLogFixture(t)
	at := fixture.at
	fixture.writeRecords(t,
		telemetry.Record{Time: at, Level: "INFO", Kind: "log", Msg: "a record with a project", Project: fixture.project.ProjectKey, Session: fixture.session},
		telemetry.Record{Time: at.Add(time.Second), Level: "WARN", Kind: "llm", Msg: "a record without one"},
	)

	recorder := fixture.get(t, "/api/logs", fixture.server.handleLogs)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Records []struct {
			ID           string         `json:"id"`
			T            string         `json:"t"`
			Level        string         `json:"lvl"`
			Kind         string         `json:"kind"`
			Msg          string         `json:"msg"`
			Source       string         `json:"source"`
			Day          string         `json:"day"`
			Project      string         `json:"project"`
			ProjectID    string         `json:"project_id"`
			ProjectName  string         `json:"project_name"`
			Session      string         `json:"session"`
			SessionTitle string         `json:"session_title"`
			Attrs        map[string]any `json:"attrs"`
		} `json:"records"`
		Total       int            `json:"total"`
		Page        int            `json:"page"`
		PageSize    int            `json:"page_size"`
		LevelCounts map[string]int `json:"level_counts"`
		Buckets     []struct {
			Debug int `json:"debug"`
			Info  int `json:"info"`
			Warn  int `json:"warn"`
			Error int `json:"error"`
		} `json:"buckets"`
		Truncated bool `json:"truncated"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, 2, body.Total)
	require.Len(t, body.Records, 2)
	require.Equal(t, 1, body.Page)
	// The log table's own default page, not the list-wide ten.
	require.Equal(t, 50, body.PageSize)
	require.Equal(t, map[string]int{"DEBUG": 0, "INFO": 1, "WARN": 1, "ERROR": 0}, body.LevelCounts)
	require.Len(t, body.Buckets, 60)
	require.False(t, body.Truncated)

	second := body.Records[0]
	require.Equal(t, "a record without one", second.Msg)
	require.Equal(t, "gateway", second.Source)
	require.Equal(t, fixture.day, second.Day)
	require.NotEmpty(t, second.ID)
	require.NotEmpty(t, second.T)
	require.Equal(t, "WARN", second.Level)
	require.Equal(t, "llm", second.Kind)

	first := body.Records[1]
	require.Equal(t, fixture.project.ProjectKey, first.Project)
	require.Equal(t, fixture.project.ID, first.ProjectID)
	require.Equal(t, "forebrain-harness", first.ProjectName)
	require.Equal(t, fixture.session, first.Session)
	require.Equal(t, "Gemini 工具循环 400 排查", first.SessionTitle)

	// A session the store never saw keeps an empty title, not an error.
	fixture.writeRecords(t, telemetry.Record{Time: at.Add(2 * time.Second), Level: "INFO", Kind: "log", Msg: "orphan", Session: "cli-gone"})
	recorder = fixture.get(t, "/api/logs", fixture.server.handleLogs)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, 3, body.Total)
	require.Equal(t, "orphan", body.Records[0].Msg)
	require.Equal(t, "cli-gone", body.Records[0].Session)
	require.Empty(t, body.Records[0].SessionTitle)
}

// TestLogsNamesEveryDistinctSessionOnThePage pins that a page mentioning several
// conversations names each of them (including two rows naming the same session),
// and that a conversation reads as unnamed both when its stored title is its own
// id and when the store has no row for it: no session_title in the JSON either way.
// The titles arrive in one batched read now; this is the page-level proof that
// the batch answers what the per-id loop did on healthy stores.
func TestLogsNamesEveryDistinctSessionOnThePage(t *testing.T) {
	fixture := newLogFixture(t)
	at := fixture.at
	ctx := context.Background()
	// Ensure stores the title it is given, so passing the id back is how a
	// session ends up unnamed: SessionTitle reads a title equal to the id as
	// none.
	require.NoError(t, fixture.server.Sessions.Ensure(ctx, "cli-0002", "cli-0002"))
	require.NoError(t, fixture.server.Sessions.Ensure(ctx, "cli-0003", "第三个会话"))
	fixture.writeRecords(t,
		telemetry.Record{Time: at, Level: "INFO", Kind: "log", Msg: "fixture", Project: fixture.project.ProjectKey, Session: fixture.session},
		telemetry.Record{Time: at.Add(time.Second), Level: "INFO", Kind: "log", Msg: "named", Session: "cli-0003"},
		telemetry.Record{Time: at.Add(2 * time.Second), Level: "INFO", Kind: "log", Msg: "named-again", Session: "cli-0003"},
		telemetry.Record{Time: at.Add(3 * time.Second), Level: "INFO", Kind: "log", Msg: "unnamed", Session: "cli-0002"},
		telemetry.Record{Time: at.Add(4 * time.Second), Level: "INFO", Kind: "log", Msg: "gone", Session: "cli-9999"},
	)

	recorder := fixture.get(t, "/api/logs", fixture.server.handleLogs)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Records []struct {
			Msg          string `json:"msg"`
			SessionTitle string `json:"session_title"`
		} `json:"records"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Len(t, body.Records, 5)

	// Keyed by message, not by position: the page serves newest first, and
	// pinning an order here would pin telemetry's sort instead of the naming.
	titles := map[string]string{}
	for _, row := range body.Records {
		titles[row.Msg] = row.SessionTitle
	}
	require.Equal(t, map[string]string{
		"fixture":     "Gemini 工具循环 400 排查",
		"named":       "第三个会话",
		"named-again": "第三个会话",
		"unnamed":     "",
		"gone":        "",
	}, titles)
}

// TestLogsTitlesAreNilWhenSessionStoreFails pins the store-error contract of
// logSessionTitles: a failing session store yields a nil map (not a partial or
// non-nil empty map), and the log handler still serves HTTP 200 with empty
// session_title rather than panicking or returning 500. A separate closed DB
// backs Sessions here so Projects (and logProjectsByKey) stay healthy.
func TestLogsTitlesAreNilWhenSessionStoreFails(t *testing.T) {
	fixture := newLogFixture(t)
	ctx := context.Background()
	closedDB, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "closed.db"))
	require.NoError(t, err)
	require.NoError(t, closedDB.Close())
	fixture.server.Sessions = state.NewSessionStore(closedDB, "main")

	titles := fixture.server.logSessionTitles(ctx, []string{fixture.session, "cli-0003"})
	require.Nil(t, titles)

	fixture.writeRecords(t,
		telemetry.Record{Time: fixture.at, Level: "INFO", Kind: "log", Msg: "still served", Session: fixture.session},
	)
	recorder := fixture.get(t, "/api/logs", fixture.server.handleLogs)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Records []struct {
			Msg          string `json:"msg"`
			SessionTitle string `json:"session_title"`
		} `json:"records"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Len(t, body.Records, 1)
	require.Equal(t, "still served", body.Records[0].Msg)
	require.Empty(t, body.Records[0].SessionTitle)
}

func TestLogsProjectFilterTakesTheProjectID(t *testing.T) {
	fixture := newLogFixture(t)
	at := fixture.at
	fixture.writeRecords(t,
		telemetry.Record{Time: at, Level: "INFO", Kind: "log", Msg: "ours", Project: fixture.project.ProjectKey},
		telemetry.Record{Time: at.Add(time.Second), Level: "INFO", Kind: "log", Msg: "somebody else's", Project: "prj_some_other_root"},
	)

	recorder := fixture.get(t, "/api/logs?project="+fixture.project.ID, fixture.server.handleLogs)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Records []struct {
			Msg     string `json:"msg"`
			Project string `json:"project"`
		} `json:"records"`
		Total int `json:"total"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, 1, body.Total)
	require.Equal(t, "ours", body.Records[0].Msg)
	require.Equal(t, fixture.project.ProjectKey, body.Records[0].Project)

	// A project id this install does not have is an empty page, not a refusal.
	recorder = fixture.get(t, "/api/logs?project=prj_does_not_exist", fixture.server.handleLogs)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), `"total":0`)
	require.Contains(t, recorder.Body.String(), `"records":[]`)
}

func TestLogsRejectsBadParameters(t *testing.T) {
	fixture := newLogFixture(t)
	for _, target := range []string{
		"/api/logs?from=2026-11-11T12:00:00Z&to=2026-11-11T11:00:00Z",
		"/api/logs?level=LOUD",
		"/api/logs?from=abc",
		"/api/logs?to=yesterday",
		"/api/logs?source=carrier-pigeon",
	} {
		recorder := fixture.get(t, target, fixture.server.handleLogs)
		require.Equal(t, http.StatusBadRequest, recorder.Code, target)
		require.NotEmpty(t, strings.TrimSpace(recorder.Body.String()), target)
	}
}

func TestLogsRejectsNonGet(t *testing.T) {
	fixture := newLogFixture(t)
	handlers := map[string]http.HandlerFunc{
		"/api/logs":          fixture.server.handleLogs,
		"/api/logs/exchange": fixture.server.handleLogExchange,
		"/api/logs/blob":     fixture.server.handleLogBlob,
	}
	for target, handler := range handlers {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			recorder := cronRequest(t, fixture.server, method, target, nil, handler)
			require.Equal(t, http.StatusMethodNotAllowed, recorder.Code, "%s %s", method, target)
		}
	}
}

func TestLogExchangeAndBlob(t *testing.T) {
	fixture := newLogFixture(t)
	at := fixture.at
	id := "ab12cd-000004"
	requestBody := "POST https://api.example.com/v1/chat/completions HTTP/1.1\ncontent-type: application/json\n\n{\"model\":\"gpt\"}\n"
	responseBody := "HTTP/1.1 200 OK\ncontent-type: text/event-stream\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"shell\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n"
	fixture.writePayload(t, id+".req.gz", []byte(requestBody))
	fixture.writePayload(t, id+".resp.gz", []byte(responseBody))
	fixture.writeRecords(t,
		telemetry.Record{Time: at, Level: "DEBUG", Kind: "llm", Msg: "llm request",
			Project: fixture.project.ProjectKey, Session: fixture.session, Agent: "main",
			Attrs: map[string]any{"x": id, "method": "POST", "url": "https://api.example.com/v1/chat/completions",
				"model": "gpt", "req_bytes": len(requestBody)},
			Blobs: map[string]telemetry.BlobRef{"req": {Name: id + ".req.gz", Bytes: int64(len(requestBody)), Whole: true}}},
		telemetry.Record{Time: at.Add(2 * time.Second), Level: "INFO", Kind: "llm", Msg: "llm response",
			Project: fixture.project.ProjectKey, Session: fixture.session, Agent: "main",
			Attrs: map[string]any{"x": id, "status": 200, "outcome": "ok", "dur_ms": 2000,
				"ttfb_ms": 100, "max_gap_ms": 50, "resp_bytes": len(responseBody)},
			Blobs: map[string]telemetry.BlobRef{"resp": {Name: id + ".resp.gz", Bytes: int64(len(responseBody)), Whole: true}}},
	)

	recorder := fixture.get(t, "/api/logs/exchange?day="+fixture.day+"&id="+id, fixture.server.handleLogExchange)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var answer struct {
		ID      string `json:"id"`
		Day     string `json:"day"`
		Request *struct {
			Model  string `json:"model"`
			Method string `json:"method"`
			Bytes  int64  `json:"bytes"`
			Whole  bool   `json:"whole"`
			Blob   string `json:"blob"`
		} `json:"request"`
		Response *struct {
			Status int    `json:"status"`
			DurMs  int64  `json:"dur_ms"`
			Blob   string `json:"blob"`
		} `json:"response"`
		Scope struct {
			Source       string `json:"source"`
			Project      string `json:"project"`
			ProjectName  string `json:"project_name"`
			Session      string `json:"session"`
			SessionTitle string `json:"session_title"`
			Agent        string `json:"agent"`
		} `json:"scope"`
		Summary *struct {
			Text         string `json:"text"`
			FinishReason string `json:"finish_reason"`
			ToolCalls    []struct {
				Name string `json:"name"`
			} `json:"tool_calls"`
		} `json:"summary"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))
	require.Equal(t, id, answer.ID)
	require.Equal(t, fixture.day, answer.Day)
	require.NotNil(t, answer.Request)
	require.Equal(t, "gpt", answer.Request.Model)
	require.Equal(t, "POST", answer.Request.Method)
	require.True(t, answer.Request.Whole)
	require.Equal(t, id+".req.gz", answer.Request.Blob)
	require.NotNil(t, answer.Response)
	require.Equal(t, 200, answer.Response.Status)
	require.EqualValues(t, 2000, answer.Response.DurMs)
	require.Equal(t, fixture.project.ProjectKey, answer.Scope.Project)
	require.Equal(t, "forebrain-harness", answer.Scope.ProjectName)
	require.Equal(t, "Gemini 工具循环 400 排查", answer.Scope.SessionTitle)
	require.Equal(t, "gateway", answer.Scope.Source)
	require.Equal(t, "main", answer.Scope.Agent)
	require.NotNil(t, answer.Summary)
	require.Equal(t, "Hi", answer.Summary.Text)
	require.Equal(t, "tool_calls", answer.Summary.FinishReason)
	require.Len(t, answer.Summary.ToolCalls, 1)
	require.Equal(t, "shell", answer.Summary.ToolCalls[0].Name)

	// A window of the payload: exactly the bytes asked for, and the whole
	// payload's size in the header.
	recorder = fixture.get(t, "/api/logs/blob?day="+fixture.day+"&name="+id+".resp.gz&offset=10&limit=20", fixture.server.handleLogBlob)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t, "text/plain; charset=utf-8", recorder.Header().Get("Content-Type"))
	require.Equal(t, strconv.Itoa(len(responseBody)), recorder.Header().Get("X-Log-Blob-Bytes"))
	require.Equal(t, responseBody[10:30], recorder.Body.String())
	require.Empty(t, recorder.Header().Get("Content-Disposition"))

	// download=1: the whole payload as an attachment, named after the file
	// without its .gz.
	recorder = fixture.get(t, "/api/logs/blob?day="+fixture.day+"&name="+id+".resp.gz&download=1", fixture.server.handleLogBlob)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, `attachment; filename="`+id+`.resp.txt"`, recorder.Header().Get("Content-Disposition"))
	require.Equal(t, responseBody, recorder.Body.String())

	// A call the day does not hold is a 404, and a day that is not a day is a 400.
	recorder = fixture.get(t, "/api/logs/exchange?day="+fixture.day+"&id=nope-000001", fixture.server.handleLogExchange)
	require.Equal(t, http.StatusNotFound, recorder.Code)
	recorder = fixture.get(t, "/api/logs/exchange?day=..&id="+id, fixture.server.handleLogExchange)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	recorder = fixture.get(t, "/api/logs/blob?day="+fixture.day+"&name=absent.req.gz", fixture.server.handleLogBlob)
	require.Equal(t, http.StatusNotFound, recorder.Code)
}

// TestLogFixtureDayFollowsItsRecordInstant pins the fixture's premise at the
// case that broke it: an instant just after local midnight. The fixture's day
// and directory derive from the very instant its records are written at, so a
// record cannot land on a different day than the fixture claims. Previously the
// day came from time.Now() while records were written at now-5m, which disagreed
// inside the first five minutes after midnight.
func TestLogFixtureDayFollowsItsRecordInstant(t *testing.T) {
	now := time.Now().In(time.Local)
	at := time.Date(now.Year(), now.Month(), now.Day(), 0, 4, 0, 0, time.Local)
	if at.After(now) {
		at = at.AddDate(0, 0, -1)
	}
	fixture := newLogFixtureAt(t, at)
	today := at.Format("2006-01-02")
	yesterday := at.Add(-5 * time.Minute).Format("2006-01-02")
	require.Equal(t, today, fixture.day)
	fixture.writeRecords(t,
		telemetry.Record{Time: fixture.at.Add(-5 * time.Minute), Level: "INFO", Kind: "log", Msg: "before midnight"},
		telemetry.Record{Time: fixture.at, Level: "WARN", Kind: "llm", Msg: "after midnight"},
	)

	from := at.Add(-6 * time.Minute).UTC().Format(time.RFC3339)
	to := at.Add(6 * time.Minute).UTC().Format(time.RFC3339)
	recorder := fixture.get(t, "/api/logs?from="+url.QueryEscape(from)+"&to="+url.QueryEscape(to), fixture.server.handleLogs)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var body struct {
		Records []struct {
			Msg string `json:"msg"`
			Day string `json:"day"`
		} `json:"records"`
		Total int `json:"total"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, 2, body.Total)
	require.Equal(t, "after midnight", body.Records[0].Msg)
	require.Equal(t, fixture.day, body.Records[0].Day)
	require.Equal(t, today, body.Records[0].Day)
	require.Equal(t, yesterday, body.Records[1].Day)
	require.NotEqual(t, today, yesterday)
}

func TestLogBlobRejectsTraversal(t *testing.T) {
	fixture := newLogFixture(t)
	for _, target := range []string{
		"/api/logs/blob?day=" + fixture.day + "&name=../../forebrain.yaml.gz",
		"/api/logs/blob?day=" + fixture.day + "&name=..%2Fx.gz",
		"/api/logs/blob?day=" + fixture.day + "&name=sub/x.gz",
		"/api/logs/blob?day=" + fixture.day + "&name=x.txt",
		"/api/logs/blob?day=..&name=x.gz",
		"/api/logs/blob?name=x.gz",
	} {
		recorder := fixture.get(t, target, fixture.server.handleLogBlob)
		require.Equal(t, http.StatusBadRequest, recorder.Code, target)
	}
}
