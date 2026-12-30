package memory

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// TestMain puts the segmentation dictionary beside the test binary, which is
// where a search looks for it, and pins the forebrain home to a throwaway
// directory. The home is overwritten on purpose: a developer running `go test`
// with the variable already pointing at their real install must still be
// isolated here, or the tests would seed and search inside it.
func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "forebrain-memory-test-home-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create test home:", err)
		os.Exit(1)
	}
	if err := os.Setenv("FOREBRAIN_HOME", root); err != nil {
		fmt.Fprintln(os.Stderr, "point the home at the test directory:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	executable, err := os.Executable()
	if err == nil {
		err = InstallDictionary(filepath.Dir(executable))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "install segmentation dictionary:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(root)
	os.Exit(code)
}

// filler is text sharing no term with any test query. An index is only able to
// tell a relevant line from an irrelevant one when the query's terms are rare
// in it — that is what BM25's IDF measures — so a store of two lines that both
// answer the query is a store where every score is zero and nothing can be
// ranked or filtered. Real memory folders are hundreds of lines; these fill to
// the same shape.
const filler = "部署 流水线 构建 缓存 产物 校验 回滚 发布 灰度 观测\n" +
	"日志 追踪 采样 告警 阈值 容量 扩缩 降级 熔断 限流\n" +
	"账号 权限 角色 策略 审计 密钥 轮换 证书 网关 路由\n"

// testSearchIndexDB is a state database for a test that needs to search. Every
// search goes through the index now, so a backend built without one refuses to
// answer — which is what the tests below would hit if they skipped this.
// padded surrounds body with lines sharing none of its words. A term is only
// discriminating when it is rare, which is what BM25 scores and what the
// relevance floor filters on, so a fixture of a few lines that all answer the
// query is a fixture where nothing can be ranked and everything is noise.
func padded(body string) string {
	return body + strings.Repeat(filler, 25)
}

func testSearchIndexDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// indexedBackendWithDB is indexedBackend for a test that has to name the engine
// its index runs on.
func indexedBackendWithDB(t *testing.T, files map[string]string) (Backend, *sql.DB) {
	t.Helper()
	db := testSearchIndexDB(t)
	return indexPathBackend(t, db, files), db
}

func indexedBackend(t *testing.T, files map[string]string) Backend {
	t.Helper()
	return indexPathBackend(t, testSearchIndexDB(t), files)
}

// indexPathBackend seeds files under a fresh root and binds them to db. The
// filler file pads the corpus so a term shared by one memory is still rare
// enough for the relevance floor; it lives under rollout_summaries/ because
// only memory files are indexed.
func indexPathBackend(t *testing.T, db *sql.DB, files map[string]string) Backend {
	t.Helper()
	root := filepath.Join(t.TempDir(), "memories")
	if _, seeded := files["rollout_summaries/filler.md"]; !seeded {
		files["rollout_summaries/filler.md"] = strings.Repeat(filler, 30)
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return New(root).WithSearchIndex(db)
}

func searchAll(t *testing.T, b Backend, queries ...string) SearchResponse {
	t.Helper()
	response, err := b.Search(SearchRequest{Queries: queries, TopK: MaxSearchResults})
	if err != nil {
		t.Fatalf("search %v: %v", queries, err)
	}
	return response
}

// A Chinese query recalls a memory it shares a word with, even though no
// substring of the query occurs in it.
//
// This is the case exact matching cannot serve: Chinese is written without
// spaces, so the same idea comes out with different word boundaries every time
// and one differing character reduces a substring search to nothing. The index
// segments both sides into words, so the shared word is found — and the match
// reports that word, not the query, because the word is what the reader has to
// be shown in the text.
func TestSearchRecallsAChineseMemoryThroughASharedWord(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"MEMORY.md": "审批浮层必须完整展示待批准内容\n无关的一行\n",
	})
	response := searchAll(t, b, "审批覆盖层")
	if len(response.Matches) != 1 {
		t.Fatalf("matches=%d, want the line sharing 审批: %+v", len(response.Matches), response.Matches)
	}
	match := response.Matches[0]
	if match.MatchLineNumber != 1 {
		t.Fatalf("match line=%d want 1", match.MatchLineNumber)
	}
	if len(match.MatchedTerms) == 0 || !strings.Contains(match.Content, match.MatchedTerms[0]) {
		t.Fatalf("matched terms %v must occur in the matched text %q", match.MatchedTerms, match.Content)
	}
	// Recall is entirely the index's, so a backend without one refuses rather
	// than reporting an empty memory it never actually searched.
	if _, err := New(b.Root).Search(SearchRequest{Queries: []string{"审批覆盖层"},
		TopK: MaxSearchResults}); err == nil {
		t.Fatal("a backend with no index must refuse to search, not answer empty")
	}
}

// An exact substring hit is never pushed below a memory that only shares a
// word. Recall grows; precision keeps its place at the top, which is what a
// small max_results depends on.
func TestSearchRanksExactHitsAboveSharedWordRecall(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"rollout_summaries/a-shared.md": "审批流程的说明\n",
		"rollout_summaries/b-exact.md":  "审批流程记录\n",
	})
	response := searchAll(t, b, "审批流程记录")
	if len(response.Matches) < 2 {
		t.Fatalf("want both files recalled, got %+v", response.Matches)
	}
	if response.Matches[0].Path != "rollout_summaries/b-exact.md" {
		t.Fatalf("exact hit must rank first, got %q", response.Matches[0].Path)
	}
}

// Relevance, not path order, decides among results the index recalled: the line
// that answers more of the query comes first even though its path sorts later.
func TestSearchOrdersSharedWordRecallByRelevance(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"rollout_summaries/a-one.md":  "浮层说明\n",
		"rollout_summaries/b-both.md": "审批浮层说明\n",
	})
	response := searchAll(t, b, "审批", "浮层")
	if len(response.Matches) < 2 {
		t.Fatalf("want both files recalled, got %+v", response.Matches)
	}
	if response.Matches[0].Path != "rollout_summaries/b-both.md" {
		t.Fatalf("the line answering both queries must rank first, got %q (%+v)", response.Matches[0].Path, response.Matches)
	}
}

// The index is refreshed from the same bytes the search reads, so an edit — or
// a deletion — can never leave a stale row answering for a file.
func TestSearchIndexNeverAnswersForContentNoLongerOnDisk(t *testing.T) {
	b := indexedBackend(t, map[string]string{"MEMORY.md": "审批浮层说明\n"})
	if got := len(searchAll(t, b, "审批覆盖层").Matches); got != 1 {
		t.Fatalf("matches=%d want 1 before the edit", got)
	}
	path := filepath.Join(b.Root, "MEMORY.md")
	if err := os.WriteFile(path, []byte("完全不同的内容\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Size differs, so the change is visible whatever the filesystem's mtime
	// granularity happens to be.
	if got := len(searchAll(t, b, "审批覆盖层").Matches); got != 0 {
		t.Fatalf("matches=%d want 0 after the line was rewritten", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := len(searchAll(t, b, "完全不同").Matches); got != 0 {
		t.Fatalf("matches=%d want 0 after the file was deleted", got)
	}
}

// The index only holds memory files: a row left behind for a path the search
// no longer walks — a context-save checkpoint indexed before the boundary —
// answers nothing and is dropped on the next sync.
func TestSearchDropsRowsTheWalkNoLongerCovers(t *testing.T) {
	db := testSearchIndexDB(t)
	root := filepath.Join(t.TempDir(), "memories")
	for _, dir := range []string{filepath.Join(root, "context"), filepath.Join(root, "rollout_summaries")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "MEMORY.md"), []byte("visible needle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "rollout_summaries", "filler.md"), []byte(strings.Repeat(filler, 30)), 0o600); err != nil {
		t.Fatal(err)
	}
	// Seed the checkpoint row the way an index written before the boundary
	// would have carried it.
	idx := newSearchIndex(db)
	stale := indexedFile{path: "context/checkpoint.md", content: "needle from the checkpoint\n", size: 28, modTime: time.Unix(1, 0)}
	if err := idx.sync(context.Background(), root, []indexedFile{stale}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	b := New(root).WithSearchIndex(db)
	response := searchAll(t, b, "needle")
	if len(response.Matches) != 1 || response.Matches[0].Path != "MEMORY.md" {
		t.Fatalf("matches = %+v, want only the memory file", response.Matches)
	}
	var rows int
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT count(*) FROM fb_memory_index_files WHERE path = ?`), stale.path).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("stale index rows for a non-memory path survived: %d", rows)
	}
}

// A search narrowed to one directory must not prune the index for the files it
// never walked: it has no evidence about them, and throwing their rows away
// would make the next full search re-read everything.
func TestScopedSearchKeepsTheIndexOutsideItsSubtree(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"MEMORY.md":              "审批浮层说明\n",
		"rollout_summaries/a.md": "部署流程说明\n",
	})
	searchAll(t, b, "审批")
	scope := "rollout_summaries"
	if _, err := b.Search(SearchRequest{Queries: []string{"部署"}, Path: &scope, TopK: MaxSearchResults}); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := b.index.db.QueryRow(dbx.Rebind(dbx.DialectOf(b.index.db), `SELECT count(*) FROM fb_memory_index_files WHERE root = ? AND path = 'MEMORY.md'`), b.Root).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("a scoped search dropped the index for MEMORY.md, which it never walked")
	}
}

// The relevance floor drops what the index recalled but cannot justify.
//
// Recall is deliberately wide: a line sharing one term with the query becomes a
// candidate, and for a query carrying any common word that is most of the
// store. Ranking alone does not fix it — with nothing better to offer, the
// least bad noise still comes back looking like recalled memory.
func TestSearchDropsIndexRecallBelowTheRelevanceFloor(t *testing.T) {
	// One line answers the query on a rare term; the rest only share a common
	// one, which is what BM25 scores as uninformative.
	body := "审批浮层必须完整展示待批准内容\n"
	for index := 0; index < 60; index++ {
		body += "部署 流水线 构建 产物 校验 内容\n"
	}
	b := indexedBackend(t, map[string]string{"MEMORY.md": body})

	response := searchAll(t, b, "审批的内容")
	if len(response.Matches) == 0 {
		t.Fatal("the line sharing the rare term must survive the floor")
	}
	floor := minIndexRelevance(dbx.DialectOf(b.index.db))
	for _, match := range response.Matches {
		if match.score > floor {
			t.Fatalf("a match below the floor was returned: score=%f %q", match.score, match.Content)
		}
	}
	if !strings.Contains(response.Matches[0].Content, "审批") {
		t.Fatalf("the rare-term line must rank first, got %q", response.Matches[0].Content)
	}
	// The common term alone recalls dozens of lines; the floor is what keeps
	// them from filling the page.
	if len(response.Matches) > 5 {
		t.Fatalf("the floor let %d lines through; the common term alone should not qualify", len(response.Matches))
	}
}

// An identifier is one term, not the words it is spelled out of.
//
// The segmenter reads an underscore as punctuation, so "chatibs_claw_client"
// used to reach both the index and the query as "chatibs", "claw" and "client".
// A store is full of lines that merely say "client", and every one of them came
// back as an answer to a request for that identifier, with the bare word marked
// as the reason it did.
func TestSearchKeepsAnIdentifierWhole(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"rollout_summaries/paths.md": padded("cwd: /srv/guangfa/chatibsagent/chatibs_claw_client\n"),
		"rollout_summaries/other.md": padded("the AgentEngineCompatClient is the client for this service\n"),
	})
	response := searchAll(t, b, "chatibs_claw_client")
	if len(response.Matches) != 1 {
		t.Fatalf("matches = %d, want 1: %+v", len(response.Matches), response.Matches)
	}
	match := response.Matches[0]
	if match.Path != "rollout_summaries/paths.md" {
		t.Fatalf("path = %q, want rollout_summaries/paths.md", match.Path)
	}
	if len(match.MatchedTerms) != 1 || match.MatchedTerms[0] != "chatibs_claw_client" {
		t.Fatalf("matched terms = %q, want the identifier whole", match.MatchedTerms)
	}
}

// A hyphenated word is one term too, and a bare part of it answers nothing.
//
// "read-only" is one adjective, not the two words "read" and "only". Cut at the
// hyphen, the query asked for "read" — a word so common that a memory about a
// filename called "read_file" came back as the answer to a question about
// mount permissions, with that "read" marked as the reason it did.
func TestSearchKeepsAHyphenatedWordWhole(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"rollout_summaries/mounts.md": padded("the module cache is mounted read-only\n"),
		"rollout_summaries/naming.md": padded("do not invent a filename: read_file does not exist\n"),
	})
	response := searchAll(t, b, "isolated module cache read-only permission denied")
	if len(response.Matches) != 1 {
		t.Fatalf("matches = %d, want only the read-only line: %+v", len(response.Matches), response.Matches)
	}
	match := response.Matches[0]
	if match.Path != "rollout_summaries/mounts.md" {
		t.Fatalf("path = %q, want rollout_summaries/mounts.md", match.Path)
	}
	for _, term := range match.MatchedTerms {
		if term == "read" || term == "only" {
			t.Fatalf("matched terms = %q, want the hyphenated word whole", match.MatchedTerms)
		}
	}
	if len(MatchRanges("read_file does not exist", match.MatchedTerms)) != 0 {
		t.Fatalf("matched terms %q mark a word inside read_file", match.MatchedTerms)
	}
}

// A compound word answers to itself and not to its parts. A store is full of
// lines that merely say "task" or "outcome", and a reader asking for one of
// those is not asking about every line that names "task_outcome".
func TestSearchDoesNotAnswerAWordWithACompoundThatContainsIt(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"rollout_summaries/run.md": padded("task_outcome: success\n"),
	})
	if response := searchAll(t, b, "task outcome"); len(response.Matches) != 0 {
		t.Fatalf("matches = %+v, want none: a part is not the compound", response.Matches)
	}
	response := searchAll(t, b, "task_outcome")
	if len(response.Matches) != 1 {
		t.Fatalf("matches = %d, want the line naming it: %+v", len(response.Matches), response.Matches)
	}
	if got := response.Matches[0].MatchedTerms; len(got) != 1 || got[0] != "task_outcome" {
		t.Fatalf("matched terms = %q, want the compound whole", got)
	}
}

// A dotted word is one term: "8.4.5" is a version, not the numbers 8, 4 and 5.
//
// The dot used to split the query and every indexed line, so a search for one
// release answered with every line that merely held an 8, a 4 or a 5.
func TestSearchKeepsADottedWordWhole(t *testing.T) {
	b, db := indexedBackendWithDB(t, map[string]string{
		"rollout_summaries/release.md": padded("the fix shipped in 8.4.5.\n"),
		"rollout_summaries/counts.md":  padded("8 retries, 4 workers and 5 shards\n"),
		"rollout_summaries/later.md":   padded("upgrade to 18.4.5 or 8.4.50\n"),
	})
	response := searchAll(t, b, "8.4.5")
	// Precision holds on every engine: no line that merely holds an 8, a 4 or
	// a 5 may come back.
	for _, match := range response.Matches {
		if match.Path != "rollout_summaries/release.md" {
			t.Fatalf("matches = %d, want only the line naming 8.4.5: %+v", len(response.Matches), response.Matches)
		}
	}
	if dbx.DialectOf(db) == dbx.MySQL {
		// MySQL's ngram parser indexes two-character pieces, so the digits of
		// a version never reach its index and there is no candidate to return:
		// the precision half above is all this engine can be held to.
		if len(response.Matches) != 0 {
			t.Fatalf("matches = %d, want none: MySQL cannot index the pieces of 8.4.5", len(response.Matches))
		}
		return
	}
	if len(response.Matches) != 1 {
		t.Fatalf("matches = %d, want only the line naming 8.4.5: %+v", len(response.Matches), response.Matches)
	}
	match := response.Matches[0]
	if match.Path != "rollout_summaries/release.md" {
		t.Fatalf("path = %q, want rollout_summaries/release.md", match.Path)
	}
	if len(match.MatchedTerms) != 1 || match.MatchedTerms[0] != "8.4.5" {
		t.Fatalf("matched terms = %q, want the version whole", match.MatchedTerms)
	}
}

// The mark is drawn by the same rule: a part of a dotted word is not marked,
// and the dot that ends a sentence is not part of the word before it.
func TestMatchRangesKeepsADottedWordWhole(t *testing.T) {
	text := "8.4.5 replaced 8."
	if got := MatchRanges(text, []string{"8"}); len(got) != 1 || text[got[0][0]:got[0][1]] != "8" || got[0][0] != 15 {
		t.Fatalf("ranges = %v, want only the lone 8", got)
	}
	if got := MatchRanges(text, []string{"8.4.5"}); len(got) != 1 || got[0] != [2]int{0, 5} {
		t.Fatalf("ranges = %v, want the version", got)
	}
	if got := MatchRanges(text, []string{"4"}); len(got) != 0 {
		t.Fatalf("ranges = %v, want none inside the version", got)
	}
}

// Japanese is cut into its words by the Japanese dictionary, so a word finds
// the line it is written in, whatever it is written against: "デプロイ" is a
// word of "確認してからデプロイします", not of some longer blob.
func TestSearchFindsAJapaneseWordInsideASentence(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"rollout_summaries/deploy.md": padded("東京都の天気予報を確認してからデプロイします。\n"),
		"rollout_summaries/review.md": padded("承認プロセスは自動リファクタリングの前に必要です\n"),
	})
	response := searchAll(t, b, "デプロイ")
	if len(response.Matches) != 1 || response.Matches[0].Path != "rollout_summaries/deploy.md" {
		t.Fatalf("matches = %+v, want the line that deploys", response.Matches)
	}
	if got := response.Matches[0].MatchedTerms; len(got) != 1 || got[0] != "デプロイ" {
		t.Fatalf("matched terms = %q, want デプロイ", got)
	}
	response = searchAll(t, b, "リファクタリングの承認")
	if len(response.Matches) != 1 || response.Matches[0].Path != "rollout_summaries/review.md" {
		t.Fatalf("matches = %+v, want the line about approval, and no line for a bare particle", response.Matches)
	}
}

// Korean finds a word inside the longer word its particle is attached to:
// "검색" is what a reader asks for, and "검색에서" is how a line says it.
func TestSearchFindsAKoreanWordUnderItsParticle(t *testing.T) {
	b := indexedBackend(t, map[string]string{
		"rollout_summaries/search.md": padded("메모리 검색에서 한국어 문장을 찾을 수 없는 문제를 수정했습니다\n"),
		"rollout_summaries/other.md":  padded("배포 전에 승인 절차가 필요합니다\n"),
	})
	response := searchAll(t, b, "검색")
	if len(response.Matches) != 1 || response.Matches[0].Path != "rollout_summaries/search.md" {
		t.Fatalf("matches = %+v, want the line that searches", response.Matches)
	}
}

// Rows written under older term-splitting rules are rebuilt, not trusted.
//
// The index is derived from the files and from the rules that cut a line into
// terms. A file nobody has touched since the rules changed still holds rows
// spelling terms the query no longer asks for, and leaving them there answers
// "your memory holds nothing about this" for a memory that plainly does.
func TestSearchRebuildsRowsFromAnOlderTermsRevision(t *testing.T) {
	db := testSearchIndexDB(t)
	root := filepath.Join(t.TempDir(), "memories")
	if err := os.MkdirAll(filepath.Join(root, "rollout_summaries"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "rollout_summaries", "paths.md"), []byte(padded("cwd: /srv/chatibs_claw_client\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(root).WithSearchIndex(db)
	searchAll(t, b, "chatibs_claw_client")

	// Put the store back the way an older revision left it: the identifier
	// shattered into words, recorded as current.
	if _, err := db.Exec(`UPDATE fb_memory_fts SET terms = 'cwd srv chatibs claw client' WHERE path = 'rollout_summaries/paths.md' AND line_no = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `UPDATE fb_memory_index_files SET terms_revision = ? WHERE path = 'rollout_summaries/paths.md'`), TermsRevision-1); err != nil {
		t.Fatal(err)
	}
	response := searchAll(t, b, "chatibs_claw_client")
	if len(response.Matches) != 1 || response.Matches[0].MatchLineNumber != 1 {
		t.Fatalf("stale rows were not rebuilt: %+v", response.Matches)
	}
}

// A file rewritten to the same length inside the same second keeps its size
// and its second, and only the finer clock tells the two versions apart.
//
// Measured in seconds, the index took the file for unchanged and went on
// answering for the version that was gone: the line came back under the word
// it no longer said, and the word it now says recalled nothing. Both mtimes
// are pinned, so the rewrite lands inside one second on every run instead of
// depending on how fast the test runs.
func TestSearchRebuildsAFileRewrittenToTheSameSizeInTheSameSecond(t *testing.T) {
	b := indexedBackend(t, map[string]string{"MEMORY.md": padded("stale alpha token\n")})
	path := filepath.Join(b.Root, "MEMORY.md")
	before := time.Unix(1_700_000_000, 100_000_000)
	if err := os.Chtimes(path, before, before); err != nil {
		t.Fatal(err)
	}
	if got := len(searchAll(t, b, "stale").Matches); got != 1 {
		t.Fatalf("matches=%d, want the line before the rewrite", got)
	}
	if err := os.WriteFile(path, []byte(padded("fresh omega token\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	after := time.Unix(1_700_000_000, 900_000_000)
	if err := os.Chtimes(path, after, after); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Unix() != before.Unix() {
		t.Fatalf("the fixture left the second: modTime=%v, want the second of %v", info.ModTime(), before)
	}
	response := searchAll(t, b, "fresh")
	if len(response.Matches) != 1 {
		t.Fatalf("matches=%d, want the rewritten line recalled by the word it now says", len(response.Matches))
	}
	match := response.Matches[0]
	if match.MatchLineNumber != 1 || len(match.MatchedTerms) != 1 || match.MatchedTerms[0] != "fresh" {
		t.Fatalf("match = %+v, want line 1 recalled by fresh", match)
	}
	if got := len(searchAll(t, b, "stale").Matches); got != 0 {
		t.Fatalf("matches=%d, want the word the line no longer says to recall nothing", got)
	}
}

// A row written before the index kept nanoseconds carries the file's whole
// second in mtime_unix. Whole seconds equal no file's nanoseconds, so the next
// search re-indexes that file once and records the value it now compares by —
// the store migrates itself, with no schema change and no migration step.
func TestSearchRebuildsARowStoredWithSecondPrecision(t *testing.T) {
	db := testSearchIndexDB(t)
	root := filepath.Join(t.TempDir(), "memories")
	if err := os.MkdirAll(filepath.Join(root, "rollout_summaries"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "rollout_summaries", "paths.md")
	if err := os.WriteFile(path, []byte(padded("cwd: /srv/chatibs_claw_client\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	modTime := time.Unix(1_700_000_000, 500_000_000)
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
	b := New(root).WithSearchIndex(db)
	searchAll(t, b, "chatibs_claw_client")

	// Put the row back the way an older version left it: the whole second.
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db),
		`UPDATE fb_memory_index_files SET mtime_unix = ? WHERE path = 'rollout_summaries/paths.md'`), modTime.Unix()); err != nil {
		t.Fatal(err)
	}
	searchAll(t, b, "chatibs_claw_client")
	var stored int64
	if err := db.QueryRow(`SELECT mtime_unix FROM fb_memory_index_files WHERE path = 'rollout_summaries/paths.md'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != modTime.UnixNano() {
		t.Fatalf("mtime_unix = %d, want the nanoseconds %d: a row carrying whole seconds was not rebuilt", stored, modTime.UnixNano())
	}
}

// Rows cut with the dictionaries are rebuilt by a process that has none.
//
// The two modes spell a Chinese term differently — a word against the pairs of
// characters it is made of — so an index left as it was would answer a Chinese
// query with nothing rather than with coarser matches. The rows therefore carry
// the revision of the mode that wrote them (plans/208).
func TestSearchRebuildsDictionaryRowsWhenTheProcessHasNoDictionaries(t *testing.T) {
	originalVersion, originalURL := home.Version, releaseDownloadURL
	originalHomeDir, originalShippedDir := dictionaryHomeDir, dictionaryShippedDir
	t.Cleanup(func() {
		home.Version, releaseDownloadURL = originalVersion, originalURL
		dictionaryHomeDir, dictionaryShippedDir = originalHomeDir, originalShippedDir
		resetSegmentation()
	})

	b := indexedBackend(t, map[string]string{"MEMORY.md": "行李托运前先确认航班\n"})
	searchAll(t, b, "行李")
	if got := termsRevisionOf(t, b, "MEMORY.md"); got != TermsRevision {
		t.Fatalf("rows written with the dictionaries record revision %d, want %d", got, TermsRevision)
	}

	// The same home and the same index, read by a process with no dictionaries
	// anywhere and no release to download them from.
	home.Version = "(devel)"
	dictionaryHomeDir = func() (string, error) { return filepath.Join(t.TempDir(), DictionaryDir), nil }
	dictionaryShippedDir = func() (string, error) { return filepath.Join(t.TempDir(), DictionaryDir), nil }
	resetSegmentation()

	response := searchAll(t, b, "行李")
	if len(response.Matches) == 0 {
		t.Fatal("the unsegmented search found nothing; the dictionary rows were not rebuilt")
	}
	if got := termsRevisionOf(t, b, "MEMORY.md"); got != unsegmentedTermsRevision {
		t.Fatalf("rows written without the dictionaries record revision %d, want %d", got, unsegmentedTermsRevision)
	}
}

// termsRevisionOf reports the revision the index row for path records.
func termsRevisionOf(t *testing.T, b Backend, path string) int64 {
	t.Helper()
	var revision int64
	if err := b.index.db.QueryRow(dbx.Rebind(dbx.DialectOf(b.index.db), `SELECT terms_revision FROM fb_memory_index_files WHERE path = ?`), path).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	return revision
}

// Re-indexing one file drops only that file's rows. The file row records the
// rowid range its lines occupy, so a refresh deletes that range instead of
// scanning the whole FTS table for its (root, path) — which for a real folder
// meant one table scan per file on every search. The lines of every other file
// must be exactly where they were.
func TestReindexingOneFileDropsOnlyItsOwnRows(t *testing.T) {
	ctx := context.Background()
	db := testSearchIndexDB(t)
	idx := newSearchIndex(db)
	const root = "/root"

	a := indexedFile{path: "a.md", content: padded("审批浮层说明"), size: 100, modTime: time.Unix(1, 0)}
	b := indexedFile{path: "b.md", content: padded("部署流水线说明"), size: 100, modTime: time.Unix(1, 0)}
	if err := idx.sync(ctx, root, []indexedFile{a, b}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	rangeOf := func(path string) (first, count int64) {
		t.Helper()
		if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT first_rowid, line_count FROM fb_memory_index_files WHERE root = ? AND path = ?`), root, path).Scan(&first, &count); err != nil {
			t.Fatalf("range of %s: %v", path, err)
		}
		return first, count
	}
	_, bCount := rangeOf("b.md")
	if bCount == 0 {
		t.Fatal("fixture indexed no lines of b.md")
	}

	// Rewrite one file and re-index the whole root.
	a.content, a.size, a.modTime = padded("完全不同的内容"), 200, time.Unix(2, 0)
	if err := idx.sync(ctx, root, []indexedFile{a, b}); err != nil {
		t.Fatalf("re-sync: %v", err)
	}

	bFirst, bCountAfter := rangeOf("b.md")
	// SQLite's index is a virtual table addressed by its implicit rowid; the
	// other engines carry the same number as the explicit row_id column.
	rowColumn := "row_id"
	if dbx.DialectOf(db) == dbx.SQLite {
		rowColumn = "rowid"
	}
	var inRange int
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db),
		`SELECT COUNT(*) FROM fb_memory_fts WHERE `+rowColumn+` >= ? AND `+rowColumn+` < ?`),
		bFirst, bFirst+bCountAfter).Scan(&inRange); err != nil {
		t.Fatal(err)
	}
	if int64(inRange) != bCountAfter {
		t.Fatalf("b.md's range holds %d of its %d rows after a.md was re-indexed", inRange, bCountAfter)
	}
	// The row count is exactly the sum of the files' ranges, so no row of the
	// rewritten file was left behind and none of another file's moved.
	var total, sum int
	if err := db.QueryRow(`SELECT COUNT(*) FROM fb_memory_fts`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(dbx.Rebind(dbx.DialectOf(db), `SELECT line_count FROM fb_memory_index_files WHERE root = ?`), root)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		sum += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if total != sum {
		t.Fatalf("FTS holds %d rows but files claim %d; a refresh leaked rows", total, sum)
	}
	// The rewritten file answers for its new content, and b.md still for its own.
	if _, err := idx.signals(ctx, root, []string{"完全不同的内容"}); err != nil {
		t.Fatal(err)
	}
	if sigs, err := idx.signals(ctx, root, []string{"部署流水线说明"}); err != nil {
		t.Fatal(err)
	} else if _, ok := sigs["b.md"]; !ok {
		t.Fatal("b.md stopped being recalled after another file was re-indexed")
	}
}

// TestConcurrentReindexesOfOneRootLeaveNoOrphanRows pins that two searches of
// the same root — the terminal and the gateway share the index — re-index a
// changed file once between them. Each plans from what the index holds inside
// its own write transaction; planning from a read taken before it let the
// second re-index over the first's fresh rows without deleting them, rows no
// file record points at that every later search would return.
func TestConcurrentReindexesOfOneRootLeaveNoOrphanRows(t *testing.T) {
	ctx := context.Background()
	db := testSearchIndexDB(t)
	const root = "/root"
	a := indexedFile{path: "a.md", content: padded("审批浮层说明"), size: 100, modTime: time.Unix(1, 0)}
	if err := newSearchIndex(db).sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	// Enough lines that one re-index is still writing while the others plan.
	a.content, a.size, a.modTime = strings.Repeat("完全不同的内容 部署流水线说明\n", 2000), 200, time.Unix(2, 0)
	const writers = 8
	start := make(chan struct{})
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		go func() {
			<-start
			errs <- newSearchIndex(db).sync(ctx, root, []indexedFile{a})
		}()
	}
	close(start)
	for i := 0; i < writers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent sync: %v", err)
		}
	}
	var total, claimed int
	if err := db.QueryRow(`SELECT COUNT(*) FROM fb_memory_fts`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT line_count FROM fb_memory_index_files WHERE root = ? AND path = ?`), root, a.path).Scan(&claimed); err != nil {
		t.Fatal(err)
	}
	if total != claimed {
		t.Fatalf("FTS holds %d rows but a.md claims %d; a concurrent re-index leaked rows", total, claimed)
	}
}

// TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock pins that a sync of a
// memory tree nothing has touched does not queue behind another writer's lock
// on the state database. On SQLite every state transaction is a BEGIN IMMEDIATE
// (_txlock=immediate in pkg/state/db.go), so a sync that opens one to change no
// rows still takes the whole database's write lock — and memory searches run on
// turns, with the terminal and the gateway sharing the database.
//
// Without a read-only pre-check this test fails after busy_timeout (5s) with
// "database is locked". Once a pre-check exists, an unchanged tree must be
// answered without opening a write transaction at all, and a tree that HAS
// changed after the lock is released must still be indexed.
func TestSyncOfAnUnchangedTreeDoesNotWaitForTheWriteLock(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := state.OpenStateForTest(ctx, dbPath)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if dbx.DialectOf(db) != dbx.SQLite {
		t.Skip("the lock this pins is SQLite's _txlock=immediate")
	}

	const root = "/root"
	idx := newSearchIndex(db)
	a := indexedFile{path: "a.md", content: padded("审批浮层说明"), size: 100, modTime: time.Unix(1, 0)}
	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("index the tree: %v", err)
	}

	// A second pool on the same SQLite file holding a BEGIN IMMEDIATE write
	// transaction, the way another process's write turn holds it. Registered
	// cleanups run LIFO (rollback before close); the inner closure also rolls
	// back on return so the lock is held for exactly the duration of the sync
	// call and never leaks into the assertions that follow.
	lockDB, err := state.Open(ctx, dbPath, nil)
	if err != nil {
		t.Fatalf("open second sqlite handle: %v", err)
	}
	t.Cleanup(func() { _ = lockDB.Close() })
	lockTx, err := dbx.BeginTx(ctx, lockDB, nil)
	if err != nil {
		t.Fatalf("take the write lock: %v", err)
	}
	t.Cleanup(func() { _ = lockTx.Rollback() })

	start := time.Now()
	syncErr := func() error {
		defer func() { _ = lockTx.Rollback() }()
		return idx.sync(ctx, root, []indexedFile{a})
	}()
	elapsed := time.Since(start)
	if syncErr != nil {
		t.Fatalf("sync of an unchanged tree waited for the write lock: %v", syncErr)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("sync of an unchanged tree took %v while lock was held; pre-check did not skip the write lock", elapsed)
	}

	// Once the lock is released, a changed file must still go through the write
	// path: assert the stored size and nanosecond mtime moved, without calling
	// any production pre-check helper from the test.
	moved := indexedFile{path: "a.md", content: padded("完全不同的内容"), size: 200, modTime: time.Unix(2, 0)}
	if err := idx.sync(ctx, root, []indexedFile{moved}); err != nil {
		t.Fatalf("sync of a changed tree: %v", err)
	}
	var sz, mt int64
	q := dbx.Rebind(dbx.DialectOf(db), `SELECT size, mtime_unix FROM fb_memory_index_files WHERE root = ? AND path = ?`)
	if err := db.QueryRow(q, root, moved.path).Scan(&sz, &mt); err != nil {
		t.Fatal(err)
	}
	wantMt := indexMtime(moved.modTime)
	if sz != moved.size || mt != wantMt {
		t.Fatalf("stored size/mtime (%d, %d), want (%d, %d)", sz, mt, moved.size, wantMt)
	}
}

// TestSyncReindexesWhenTheTermsRevisionFlips pins the input a pre-check cannot
// read off a file's stat: the terms revision rows were cut under. When this
// process loses its segmentation dictionaries, unsegmentedSearching flips and
// termsRevisionInForce() moves from TermsRevision to unsegmentedTermsRevision.
// A file whose bytes never changed still has to be re-indexed, because its rows
// spell terms by rules the query no longer uses. A pre-check comparing against
// the TermsRevision constant instead of termsRevisionInForce() would announce
// "nothing to do" at exactly that moment.
func TestSyncReindexesWhenTheTermsRevisionFlips(t *testing.T) {
	ctx := context.Background()
	db := testSearchIndexDB(t)
	const root = "/root"
	idx := newSearchIndex(db)
	a := indexedFile{path: "a.md", content: padded("部署流水线说明"), size: 100, modTime: time.Unix(1, 0)}

	// Start from a known flag state regardless of earlier tests and restore the
	// process-global flag afterwards so later tests are unaffected.
	prevFlag := unsegmentedSearching.Load()
	t.Cleanup(func() { unsegmentedSearching.Store(prevFlag) })
	unsegmentedSearching.Store(false)

	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("index the tree: %v", err)
	}
	q := dbx.Rebind(dbx.DialectOf(db), `SELECT terms_revision FROM fb_memory_index_files WHERE root = ? AND path = ?`)
	var before int64
	if err := db.QueryRow(q, root, a.path).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before != TermsRevision || before != termsRevisionInForce() {
		t.Fatalf("initial rows record revision %d, want %d", before, termsRevisionInForce())
	}

	unsegmentedSearching.Store(true)
	afterFlip := termsRevisionInForce()
	if afterFlip == before || afterFlip != unsegmentedTermsRevision {
		t.Fatalf("terms revision in force is %d after flip, want %d (was %d)", afterFlip, unsegmentedTermsRevision, before)
	}

	// Only sync and the database are consulted here — never the pre-check helper
	// itself — so this test compiles and passes on code before the pre-check exists.
	if err := idx.sync(ctx, root, []indexedFile{a}); err != nil {
		t.Fatalf("sync under the flipped revision: %v", err)
	}
	var after int64
	if err := db.QueryRow(q, root, a.path).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != afterFlip || after == before {
		t.Fatalf("rows record revision %d after flip to %d (was %d): revision change skipped reindex", after, afterFlip, before)
	}

	// The rebuilt FTS rows and bookkeeping agree (no stale or orphaned rows left).
	var ftsCount, claimed int
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT COUNT(*) FROM fb_memory_fts WHERE root = ?`), root).Scan(&ftsCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT line_count FROM fb_memory_index_files WHERE root = ? AND path = ?`), root, a.path).Scan(&claimed); err != nil {
		t.Fatal(err)
	}
	if claimed == 0 || ftsCount != claimed {
		t.Fatalf("FTS holds %d rows for root but bookkeeping claims %d lines", ftsCount, claimed)
	}
}

// calibrationCorpora are the stores the relevance floor is calibrated on: the
// fixtures the tests above already use, so a floor that keeps the right rows
// for them is a floor that keeps the right rows for the searches this package
// is tested on.
var calibrationCorpora = []struct {
	name  string
	files func() map[string]string
	query string
}{
	{
		name: "one rare term among a common one",
		files: func() map[string]string {
			body := "审批浮层必须完整展示待批准内容\n"
			for index := 0; index < 60; index++ {
				body += "部署 流水线 构建 产物 校验 内容\n"
			}
			return map[string]string{"MEMORY.md": body}
		},
		query: "审批的内容",
	},
	{
		name: "an identifier",
		files: func() map[string]string {
			return map[string]string{
				"rollout_summaries/paths.md": padded("cwd: /srv/guangfa/chatibsagent/chatibs_claw_client\n"),
				"rollout_summaries/other.md": padded("the AgentEngineCompatClient is the client for this service\n"),
			}
		},
		query: "chatibs_claw_client",
	},
	{
		name: "a hyphenated word",
		files: func() map[string]string {
			return map[string]string{
				"rollout_summaries/mounts.md": padded("the module cache is mounted read-only\n"),
				"rollout_summaries/naming.md": padded("do not invent a filename: read_file does not exist\n"),
			}
		},
		query: "read-only",
	},
	{
		name: "a term every note shares",
		files: func() map[string]string {
			files := map[string]string{}
			for index := 0; index < 20; index++ {
				files[fmt.Sprintf("note-%02d.md", index)] = padded("note about the release checklist\n")
			}
			files["MEMORY.md"] = padded("审批浮层必须完整展示待批准内容\n")
			return files
		},
		query: "审批 release",
	},
	{
		// The store memories_search's top-k test seeds: thirty equally good
		// answers and nothing else, which is the case a floor must keep rather
		// than drop.
		name: "thirty notes that all say the same word",
		files: func() map[string]string {
			var lines []string
			for index := 0; index < 30; index++ {
				lines = append(lines, fmt.Sprintf("- deploy note %d", index))
			}
			body := strings.Join(lines, "\n") + "\n" +
				strings.Repeat("the quick brown fox jumps over the lazy dog while nothing happens\n", 200)
			return map[string]string{"MEMORY.md": body}
		},
		query: "deploy",
	},
	{
		name: "a term most of the store shares",
		files: func() map[string]string {
			files := map[string]string{}
			for index := 0; index < 40; index++ {
				files[fmt.Sprintf("rollout/entry-%02d.md", index)] = strings.Repeat(filler, 12) +
					"failover drill: the standby replica took over within four seconds\n" +
					strings.Repeat(filler, 12)
			}
			files["MEMORY.md"] = "the standby replica promotion was rehearsed\n"
			return files
		},
		query: "standby replica promotion",
	},
}

// scoredRows is every candidate line the index recalls for query under root,
// with the score the engine gave it — the floor's input, before the floor.
func scoredRows(t *testing.T, b Backend, query string) map[string]float64 {
	t.Helper()
	ctx := context.Background()
	var files []indexedFile
	err := filepath.WalkDir(b.Root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		files = append(files, indexedFile{
			path: displayPath(b.Root, path), content: string(data),
			size: info.Size(), modTime: info.ModTime(),
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk the corpus: %v", err)
	}
	if err := b.index.sync(ctx, b.Root, files); err != nil {
		t.Fatalf("index the corpus: %v", err)
	}
	signals, err := b.index.signals(ctx, b.Root, []string{query})
	if err != nil {
		t.Fatalf("query the index: %v", err)
	}
	rows := map[string]float64{}
	for path, lines := range signals {
		for line, signal := range lines {
			rows[fmt.Sprintf("%s:%d", path, line)] = signal.score
		}
	}
	return rows
}

// rowsAtOrBelow is the set the floor keeps, as a sorted list so two dialects'
// answers compare as one.
func rowsAtOrBelow(rows map[string]float64, floor float64) []string {
	var kept []string
	for row, score := range rows {
		if score <= floor {
			kept = append(kept, row)
		}
	}
	sort.Strings(kept)
	return kept
}

// The relevance floor is per dialect, because the three scores are not on one
// scale: SQLite reports bm25, MySQL InnoDB's MATCH relevance and PostgreSQL an
// IDF sum built on bm25's scale (plan 212 §2.4). What must not differ is the
// rows they keep. This measures exactly that on the corpora above: the set
// SQLite's bm25 floor keeps, and the set each server's own floor keeps, on the
// same store.
func TestRelevanceFloorKeepsTheSameRowsOnEveryDialect(t *testing.T) {
	ctx := context.Background()
	sqliteDB, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), nil)
	if err != nil {
		t.Fatalf("open sqlite state: %v", err)
	}
	t.Cleanup(func() { _ = sqliteDB.Close() })
	if dialect := dbx.DialectOf(sqliteDB); dialect != dbx.SQLite {
		t.Fatalf("the reference floor needs SQLite, got %s", dialect)
	}
	// OpenStateForTest hands back a database on FOREBRAIN_TEST_DATABASE_URL
	// when it is set, and a SQLite file when it is not — which is the dialect
	// this test then finds nothing new to compare against.
	serverDB := testSearchIndexDB(t)
	serverDialect := dbx.DialectOf(serverDB)

	filtered := false
	for _, corpus := range calibrationCorpora {
		reference := rowsAtOrBelow(scoredRows(t, indexPathBackend(t, sqliteDB, corpus.files()), corpus.query), MinIndexRelevance)
		if len(reference) == 0 {
			t.Fatalf("%s: SQLite's floor keeps nothing, so this corpus proves nothing", corpus.name)
		}
		if serverDialect == dbx.SQLite {
			continue
		}
		floor := minIndexRelevance(serverDialect)
		got := rowsAtOrBelow(scoredRows(t, indexPathBackend(t, serverDB, corpus.files()), corpus.query), floor)
		if !reflect.DeepEqual(reference, got) {
			only, extra := diffRows(reference, got)
			t.Fatalf("%s: %s at floor %.4f keeps a different set than SQLite at %.4f\nmissing: %v\nextra:   %v",
				corpus.name, serverDialect, floor, MinIndexRelevance, only, extra)
		}
		all := scoredRows(t, indexPathBackend(t, sqliteDB, corpus.files()), corpus.query)
		if len(reference) < len(all) {
			filtered = true
		}
	}
	if serverDialect == dbx.SQLite {
		t.Skip("no FOREBRAIN_TEST_DATABASE_URL configured; the servers' floors are unmeasured here")
	}
	if !filtered {
		t.Fatal("no corpus had a row the floor drops, so the floors were never compared on a boundary")
	}
}

// diffRows reports the rows in want but not got, and in got but not want.
func diffRows(want, got []string) (missing, extra []string) {
	inWant, inGot := map[string]bool{}, map[string]bool{}
	for _, row := range want {
		inWant[row] = true
	}
	for _, row := range got {
		inGot[row] = true
	}
	for _, row := range want {
		if !inGot[row] {
			missing = append(missing, row)
		}
	}
	for _, row := range got {
		if !inWant[row] {
			extra = append(extra, row)
		}
	}
	return missing, extra
}
