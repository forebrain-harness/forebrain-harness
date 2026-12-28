package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/migrate"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

func TestSessionOutputRateReplaySeeding(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	sessions := state.NewSessionStore(db, "main")
	runs := &state.RunStore{DB: db}
	session := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: runs}.session()

	require.NoError(t, sessions.Ensure(ctx, "s-rate-a", "s-rate-a"))
	require.NoError(t, sessions.Ensure(ctx, "s-rate-b", "s-rate-b"))
	_, err = sessions.Append(ctx, "s-rate-a", "assistant", "answer in A")
	require.NoError(t, err)
	_, err = sessions.Append(ctx, "s-rate-b", "assistant", "answer in B")
	require.NoError(t, err)

	runA, err := runs.CreateRun(ctx, "s-rate-a", "turn A")
	require.NoError(t, err)
	out := int64(184)
	require.NoError(t, runs.InsertLLMAttempt(ctx, state.LLMAttempt{
		RunID: runA.ID, Call: 1, Attempt: 1, ElapsedMs: 10000, OutputTokens: &out, Outcome: state.LLMAttemptSuccess,
	}))
	require.Equal(t, 18.4, state.OutputTokensPerSecond(184, 10000))

	var outBuf bytes.Buffer
	renderer := NewRenderer(&outBuf, &outBuf)
	renderer.viewportMode = true
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")

	// Session A re-seeds a stale reading from the projection.
	renderer.SetSessionOutputRate("", 77.7)
	cmds.replaySession("s-rate-a", nil)
	require.Equal(t, 18.4, renderer.SessionOutputRate(""))

	// A session with no measured reading clears the stale one.
	renderer.SetSessionOutputRate("", 77.7)
	cmds.replaySession("s-rate-b", nil)
	require.Zero(t, renderer.SessionOutputRate(""))

	// Switching back to A restores its reading even if composer stats are absent.
	renderer.SetSessionOutputRate("", 0)
	cmds.replaySession("s-rate-a", nil)
	require.Equal(t, 18.4, renderer.SessionOutputRate(""))
}

func TestSubagentOutputRateReplaySeeding(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	defer db.Close()
	sessions := state.NewSessionStore(db, "main")
	runs := &state.RunStore{DB: db}
	session := sessionEnv{Home: home, SQL: db, SessStore: sessions, RunSvc: runs}.session()

	require.NoError(t, sessions.Ensure(ctx, "s-rate-sub", "s-rate-sub"))
	childRun, err := runs.CreateRun(ctx, "s-rate-sub", "turn")
	require.NoError(t, err)
	payload, err := json.Marshal(event.SubagentRatePayload{
		AgentID: "subagent-x", CompletionTokens: 100, LLMMs: 2000, OutputTokensPerSecond: 50,
	})
	require.NoError(t, err)
	_, err = runs.AppendSessionEvent(ctx, state.SessionEvent{
		ID: "evt-sub-rate-1", RunID: childRun.ID, SessionID: "s-rate-sub",
		Type: event.RunEventSubagentRate, Payload: payload, CreatedAt: time.Now().UTC(),
	})
	require.NoError(t, err)

	var outBuf bytes.Buffer
	renderer := NewRenderer(&outBuf, &outBuf)
	renderer.viewportMode = true
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")

	cmds.replaySession("s-rate-sub", nil)
	require.Equal(t, 50.0, renderer.SessionOutputRate("subagent-x"))
	require.Zero(t, renderer.SessionOutputRate(""))
}

type stubSelector struct {
	selectValue   string
	selectOK      bool
	selectErr     error
	selectRichIdx int
	selectRichOK  bool
	selectRichErr error

	// Captured from the last SelectRich call so a test can assert on what the
	// picker was actually shown, not just what it returned.
	selectRichItems      []SelectItem
	selectRichDefaultIdx int
}

func (s *stubSelector) Select(string, []string, string) (string, bool, error) {
	return s.selectValue, s.selectOK, s.selectErr
}

func (s *stubSelector) MultiSelect(string, []string, []string) ([]string, bool, error) {
	return nil, false, nil
}

func (s *stubSelector) Input(string, string) (string, bool, error) { return "", false, nil }
func (s *stubSelector) Confirm(string, bool) (bool, bool, error)   { return false, false, nil }
func (s *stubSelector) SelectRich(_ string, items []SelectItem, defaultIdx int) (int, bool, error) {
	s.selectRichItems = items
	s.selectRichDefaultIdx = defaultIdx
	return s.selectRichIdx, s.selectRichOK, s.selectRichErr
}

func (s *stubSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return s.Input(label, defaultValue)
}

func (s *stubSelector) Review(string, []turn.StatusFact, []string, int) (int, bool, error) {
	return -1, false, nil
}

// scriptedSelector plays back a scripted answer per selector primitive, so a
// test can walk the /skills picker the way a user does.
type scriptedSelector struct {
	richSteps    []richStep
	richIdx      int
	inputs       []selectorInput
	inputIdx     int
	multi        []string
	multiOK      bool
	multiOptions []string
	richLabels   []string
	richItems    [][]SelectItem
	// inputHeads are the editor pages' head lines, in the order they were
	// asked for: pageLabels reads them beside richLabels.
	inputHeads []string
	// reviewSteps scripts Review, one per call; the recordings let a test see
	// the facts, actions and default the panel showed.
	reviewSteps    []richStep
	reviewIdx      int
	reviewLabels   []string
	reviewFacts    [][]turn.StatusFact
	reviewActions  [][]string
	reviewDefaults []int
	// SelectRichSearch recordings: the initial page, scripted filter queries
	// and how many rows/pages the query drained.
	searchSteps   []searchStep
	searchIdx     int
	searchLabels  []string
	searchInitial [][]SelectItem
	searchFetches int
	searchTotal   int
}

type searchStep struct {
	query string
	drain bool
	idx   int
	ok    bool
	label string
}

// A step answers by label when set — the row a user meant, wherever the menu
// puts it — and by idx otherwise.
type richStep struct {
	idx   int
	ok    bool
	err   error
	label string
}

func (s *scriptedSelector) Select(string, []string, string) (string, bool, error) {
	return "", false, nil
}

func (s *scriptedSelector) MultiSelect(_ string, options []string, _ []string) ([]string, bool, error) {
	s.multiOptions = append(s.multiOptions, options...)
	return s.multi, s.multiOK, nil
}

// Input records the page head it was handed: an editor is one of the panel's
// pages (plan 350), and its head line carries the field's help sentence, so a
// test asserting a field's hint is on the page has to be able to read it. It is
// kept apart from richLabels, whose order is the row pages' own — a test that
// indexes it must not have an editor slip into the sequence.
func (s *scriptedSelector) Input(label, _ string) (string, bool, error) {
	s.inputHeads = append(s.inputHeads, label)
	if s.inputIdx >= len(s.inputs) {
		return "", false, nil
	}
	step := s.inputs[s.inputIdx]
	s.inputIdx++
	return step.value, step.ok, step.err
}

func (s *scriptedSelector) Confirm(string, bool) (bool, bool, error) { return false, false, nil }

func (s *scriptedSelector) SelectRich(label string, items []SelectItem, _ int) (int, bool, error) {
	s.richLabels = append(s.richLabels, label)
	s.richItems = append(s.richItems, items)
	if s.richIdx >= len(s.richSteps) {
		return -1, false, nil
	}
	step := s.richSteps[s.richIdx]
	s.richIdx++
	if step.label != "" {
		for i, item := range items {
			if item.Label == step.label {
				return i, step.ok, step.err
			}
		}
		return -1, false, nil
	}
	return step.idx, step.ok, step.err
}

func (s *scriptedSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return s.Input(label, defaultValue)
}

func (s *scriptedSelector) Review(label string, facts []turn.StatusFact, actions []string, defaultIdx int) (int, bool, error) {
	s.reviewLabels = append(s.reviewLabels, label)
	s.reviewFacts = append(s.reviewFacts, append([]turn.StatusFact(nil), facts...))
	s.reviewActions = append(s.reviewActions, append([]string(nil), actions...))
	s.reviewDefaults = append(s.reviewDefaults, defaultIdx)
	if s.reviewIdx >= len(s.reviewSteps) {
		return -1, false, nil
	}
	step := s.reviewSteps[s.reviewIdx]
	s.reviewIdx++
	if step.label != "" {
		for i, action := range actions {
			if action == step.label {
				return i, step.ok, step.err
			}
		}
		return -1, false, nil
	}
	return step.idx, step.ok, step.err
}

// SelectRichSearch answers one scripted query per history page opened and, when
// drain is set, pulls every page of that query's matches through search.
func (s *scriptedSelector) SelectRichSearch(label string, initial []SelectItem, _ bool, _ int, search func(string, int) ([]SelectItem, bool, error)) (int, bool, error) {
	s.searchLabels = append(s.searchLabels, label)
	s.searchInitial = append(s.searchInitial, append([]SelectItem(nil), initial...))
	if s.searchIdx >= len(s.searchSteps) {
		return -1, false, nil
	}
	step := s.searchSteps[s.searchIdx]
	s.searchIdx++
	first, hasMore, err := search(step.query, 0)
	if err != nil {
		return -1, false, err
	}
	rows := append([]SelectItem(nil), first...)
	if step.drain {
		s.searchTotal = len(first)
		s.searchFetches = 0
		for hasMore {
			next, more, err := search(step.query, len(rows))
			if err != nil {
				return -1, false, err
			}
			if len(next) == 0 {
				break
			}
			rows = append(rows, next...)
			s.searchFetches++
			s.searchTotal += len(next)
			hasMore = more
		}
	}
	if step.label != "" {
		for i, item := range rows {
			if item.Label == step.label {
				return i, step.ok, nil
			}
		}
		return -1, false, nil
	}
	return step.idx, step.ok, nil
}

func skillsTestSession() *fakeSession {
	return &fakeSession{
		skillToggleOpts: []skill.Entry{
			{Name: "repo", Description: "inspect repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true},
			{Name: "skill-workshop", Description: "work on skills", Origin: skill.OriginBuiltin, Path: "/skills/.system/skill-workshop", Enabled: true},
		},
	}
}

// The whole point of the merge is that one command carries every skill
// affordance, so the top-level picker must offer the manage actions and list
// the installed skills in the same view.
func TestSkillsMenuOffersManageActionsAndInstalledSkills(t *testing.T) {
	session := skillsTestSession()
	selector := &scriptedSelector{}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	if _, submitted := ctrl.handleSkills(context.Background()); submitted {
		t.Fatalf("cancelling the picker must not submit a turn")
	}
	if len(selector.richItems) != 1 {
		t.Fatalf("expected one picker, got %d", len(selector.richItems))
	}
	labels := make([]string, 0, len(selector.richItems[0]))
	for _, item := range selector.richItems[0] {
		labels = append(labels, item.Label)
	}
	joined := strings.Join(labels, "|")
	for _, want := range []string{"Add a skill", "Create a skill", "Improve a skill", "Enable / disable skills", "repo"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in skills menu, got %q", want, joined)
		}
	}
	if strings.Contains(out.String(), "inspect repo") {
		t.Fatalf("expected no fallback rendering on cancel, got %q", out.String())
	}
	// Skills sit in their layer's tab, actions in the Manage tab at the end,
	// so the labels are exactly the names and no skill row trails a Manage row.
	firstManage := -1
	skills := map[string]string{}
	for i, item := range selector.richItems[0] {
		if item.Category == "Manage" {
			if firstManage < 0 {
				firstManage = i
			}
			continue
		}
		skills[item.Label] = item.Category
	}
	if skills["repo"] != "Project" {
		t.Fatalf("repo tab = %q, want Project", skills["repo"])
	}
	if skills["skill-workshop"] != "Built-in" {
		t.Fatalf("skill-workshop tab = %q, want Built-in", skills["skill-workshop"])
	}
	manageCount := 0
	for _, item := range selector.richItems[0] {
		if item.Category == "Manage" {
			manageCount++
		}
	}
	if manageCount != 4 || firstManage != len(selector.richItems[0])-manageCount {
		t.Fatalf("manage rows = %d, first at %d of %d", manageCount, firstManage, len(selector.richItems[0]))
	}
}

func TestSkillsRunNowSubmitsSkillSelection(t *testing.T) {
	session := skillsTestSession()
	selector := &scriptedSelector{
		richSteps: []richStep{{label: "repo", ok: true}, {idx: 0, ok: true}},
		inputs:    []selectorInput{{value: "summarize the repo", ok: true}},
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	sub, submitted := ctrl.handleSkills(context.Background())
	if !submitted {
		t.Fatal("expected running a skill to submit a turn")
	}
	if session.skillActivationName != "repo" {
		t.Fatalf("selection resolved for %q, want repo", session.skillActivationName)
	}
	if sub.SkillName != "repo" || sub.SkillPath != "/skills/repo/SKILL.md" {
		t.Fatalf("submission missing trusted skill selection: %+v", sub)
	}
	if !strings.Contains(sub.Text, "summarize the repo") {
		t.Fatalf("submission text = %q, want the typed request", sub.Text)
	}
}

// Creating and improving skills is the workshop's job now; the command must
// hand off rather than ask the user to paste SKILL.md into a one-line prompt.
func TestSkillsCreateHandsOffToWorkshop(t *testing.T) {
	session := skillsTestSession()
	selector := &scriptedSelector{
		richSteps: []richStep{{label: "Create a skill", ok: true}},
		inputs:    []selectorInput{{value: "write release notes", ok: true}},
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	sub, submitted := ctrl.handleSkills(context.Background())
	if !submitted {
		t.Fatal("expected create to submit a turn")
	}
	if session.skillActivationName != skillWorkshopSkillName {
		t.Fatalf("activation loaded for %q, want %s", session.skillActivationName, skillWorkshopSkillName)
	}
	if !strings.Contains(sub.Text, "write release notes") {
		t.Fatalf("submission text = %q, want the described intent", sub.Text)
	}
}

// The old install flow asked for five free-text values with no hint of what a
// valid answer looked like. Installing from a source now takes the reference
// and the scope, and nothing else.
func TestSkillsInstallFromSourceAsksOnlyForSourceAndScope(t *testing.T) {
	session := skillsTestSession()
	selector := &scriptedSelector{
		richSteps: []richStep{
			{label: "Add a skill", ok: true},
			{idx: 2, ok: true}, // From a GitHub repo or URL
			{idx: 0, ok: true}, // global
		},
		inputs: []selectorInput{{value: "openai/skills", ok: true}},
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	if _, submitted := ctrl.handleSkills(context.Background()); submitted {
		t.Fatal("a local install must not submit a turn")
	}
	if session.installedSkill != "openai/skills:global" {
		t.Fatalf("install called with %q", session.installedSkill)
	}
	if selector.inputIdx != 1 {
		t.Fatalf("expected exactly one prompt, got %d", selector.inputIdx)
	}
	if !strings.Contains(strings.Join(selector.richLabels, "|"), "Where should it come from?") {
		t.Fatalf("expected a source picker, got %q", selector.richLabels)
	}
}

func TestSkillsSubmenuCancelReturnsToTopLevel(t *testing.T) {
	session := skillsTestSession()
	selector := &scriptedSelector{
		richSteps: []richStep{
			{label: "Add a skill", ok: true},    // into the source picker
			{idx: -1, ok: false},                // cancel the source picker
			{label: "Create a skill", ok: true}, // back on the top menu
		},
		inputs: []selectorInput{{value: "write release notes", ok: true}},
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	if _, submitted := ctrl.handleSkills(context.Background()); !submitted {
		t.Fatal("expected the top-level menu to stay active after a submenu cancel")
	}
}

// tabbedRecordingSelector records every tabbed picker call so a test can
// assert the shape the /skills lists were opened with. The tabbed steps
// answer by label when set (the row the user meant, wherever the menu puts
// it) and by idx otherwise; an exhausted queue cancels, as scriptedSelector
// does for SelectRich. Sub-flows keep going through the embedded
// scriptedSelector.
type tabbedRecordingSelector struct {
	*scriptedSelector
	tabbedSteps []richStep

	selectCalls int
	selectItems [][]SelectItem
	selectOpts  []TabbedSelectOptions

	multiCalls int
	multiItems [][]SelectItem
	multiOpts  []TabbedSelectOptions
	multiIdx   []int
	multiOK    bool
}

func (s *tabbedRecordingSelector) SelectRichTabbed(_ string, items []SelectItem, opts TabbedSelectOptions) (int, bool, error) {
	s.selectCalls++
	s.selectItems = append(s.selectItems, items)
	s.selectOpts = append(s.selectOpts, opts)
	if len(s.tabbedSteps) == 0 {
		return -1, false, nil
	}
	step := s.tabbedSteps[0]
	s.tabbedSteps = s.tabbedSteps[1:]
	if step.label != "" {
		for i, item := range items {
			if item.Label == step.label {
				return i, step.ok, step.err
			}
		}
		return -1, false, nil
	}
	return step.idx, step.ok, step.err
}

func (s *tabbedRecordingSelector) MultiSelectRichTabbed(_ string, items []SelectItem, opts TabbedSelectOptions) ([]int, bool, error) {
	s.multiCalls++
	s.multiItems = append(s.multiItems, items)
	s.multiOpts = append(s.multiOpts, opts)
	return s.multiIdx, s.multiOK, nil
}

// The menu opens as a tabbed picker: skills in their layers' tabs, the
// actions in an uncounted Manage tab, and every skill row's label exactly the
// skill's name.
func TestSkillsMenuUsesTabsWithManageLast(t *testing.T) {
	session := skillsTestSession()
	selector := &tabbedRecordingSelector{scriptedSelector: &scriptedSelector{}}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	if _, submitted := ctrl.handleSkills(context.Background()); submitted {
		t.Fatalf("cancelling the picker must not submit a turn")
	}
	if selector.selectCalls != 1 {
		t.Fatalf("expected one tabbed open, got %d", selector.selectCalls)
	}
	opts := selector.selectOpts[0]
	if len(opts.Uncounted) != 1 || opts.Uncounted[0] != "Manage" {
		t.Fatalf("uncounted tabs = %v, want [Manage]", opts.Uncounted)
	}
	if opts.DefaultIdx != 0 {
		t.Fatalf("default row = %d, want the first", opts.DefaultIdx)
	}
	items := selector.selectItems[0]
	if items[0].Label != "repo" {
		t.Fatalf("first row = %q, want repo", items[0].Label)
	}
	skills := map[string]bool{"repo": false, "skill-workshop": false}
	for _, item := range items {
		if _, isSkill := skills[item.Label]; isSkill {
			skills[item.Label] = true
		}
	}
	for name, found := range skills {
		if !found {
			t.Fatalf("skill %q absent or its label carries more than the name: %v", name, items)
		}
	}
}

// A cancelled sub-flow returns to the menu on the row the user left, so
// browsing skills never resets to the first tab's first row.
func TestSkillsMenuReopensOnTheRowItLeft(t *testing.T) {
	session := skillsTestSession()
	selector := &tabbedRecordingSelector{
		scriptedSelector: &scriptedSelector{},
		tabbedSteps: []richStep{
			{idx: 0, ok: true}, // repo's detail page
			{label: "Add a skill", ok: true},
		},
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	if _, submitted := ctrl.handleSkills(context.Background()); submitted {
		t.Fatalf("walking out of the menu must not submit a turn")
	}
	if selector.selectCalls != 3 {
		t.Fatalf("expected three tabbed opens, got %d", selector.selectCalls)
	}
	if got := selector.selectOpts[1].DefaultIdx; got != 0 {
		t.Fatalf("reopen after repo defaulted to %d, want 0", got)
	}
	addIdx := -1
	for i, item := range selector.selectItems[0] {
		if item.Label == "Add a skill" {
			addIdx = i
			break
		}
	}
	if addIdx < 0 {
		t.Fatalf("no Add a skill row: %v", selector.selectItems[0])
	}
	if got := selector.selectOpts[2].DefaultIdx; got != addIdx {
		t.Fatalf("reopen after Add a skill defaulted to %d, want %d", got, addIdx)
	}
}

// The toggle is a tabbed multi-select whose checks are item indices, and the
// confirmed set goes to the store as paths.
func TestSkillsToggleUsesTabbedMultiSelect(t *testing.T) {
	session := skillsTestSession()
	selector := &tabbedRecordingSelector{
		scriptedSelector: &scriptedSelector{},
		tabbedSteps:      []richStep{{label: "Enable / disable skills", ok: true}},
		multiIdx:         []int{0},
		multiOK:          true,
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	ctrl.handleSkills(context.Background())

	if selector.multiCalls != 1 {
		t.Fatalf("expected one tabbed multi-select, got %d", selector.multiCalls)
	}
	require.Equal(t, []int{0, 1}, selector.multiOpts[0].Checked, "checked rows must be every enabled skill")
	require.Equal(t, []string{"/skills/repo"}, session.appliedEnabledPaths)
}

// Without the tabbed capability the toggle falls back to a plain MultiSelect
// whose options name each row's tab, so no two rows share an option.
func TestSkillsToggleFallbackShowsUniqueLabels(t *testing.T) {
	session := skillsTestSession()
	selector := &scriptedSelector{
		richSteps: []richStep{{label: "Enable / disable skills", ok: true}},
		multiOK:   false,
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	ctrl.handleSkills(context.Background())
	require.Equal(t, []string{"repo (Project)", "skill-workshop (Built-in)"}, selector.multiOptions)
}

// The shadowing note names the winning layer, so a row says which copy the
// user is really looking at.
func TestSkillRowDescriptionNamesTheShadowingLayer(t *testing.T) {
	project := skill.Entry{
		Name:        "improve",
		Description: "Work on skills",
		Enabled:     true,
		Origin:      skill.OriginProject,
		Path:        "/proj/.forebrain/skills/improve",
		Shadows:     []string{"/home/u/.claude/skills/improve"},
	}
	cross := skill.Entry{
		Name:       "improve",
		Enabled:    false,
		Origin:     skill.OriginCrossTool,
		Path:       "/home/u/.claude/skills/improve",
		ShadowedBy: []string{"/proj/.forebrain/skills/improve"},
	}
	origins := skillOriginsByPath([]skill.Entry{project, cross})
	if got := skillRowDescription(project, origins, true); !strings.HasSuffix(got, "shadows the Cross-tool copy") {
		t.Fatalf("winning copy description = %q", got)
	}
	got := skillRowDescription(cross, origins, true)
	if !strings.HasPrefix(got, "(off) ") || !strings.HasSuffix(got, "shadowed by the Project copy") {
		t.Fatalf("shadowed copy description = %q", got)
	}
	if plain := skillRowDescription(cross, origins, false); strings.Contains(plain, "(off)") {
		t.Fatalf("toggle row carries the state twice: %q", plain)
	}
}

// The import picker's rows split the decision across two columns: the name,
// and everything else in the description; blocked proposals are explained,
// not offered.
func TestMemoryImportRowsUseTwoColumns(t *testing.T) {
	rows, names, blocked := memoryImportRows([]MemorySkillOption{
		{Name: "release-check", Description: "Verify a release", Status: "new", SlashCommand: "/release-check"},
		{Name: "compact", Description: "Squeeze things", Blocked: "name collides with the built-in /compact command"},
	})
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Label != "release-check" || rows[0].Category != "Memory" {
		t.Fatalf("row = %+v", rows[0])
	}
	if rows[0].Description != "Verify a release new adds /release-check" {
		t.Fatalf("description = %q", rows[0].Description)
	}
	require.Equal(t, []string{"release-check"}, names)
	require.Equal(t, []string{"compact (name collides with the built-in /compact command)"}, blocked)
}

// A slash command's picker is shown in the terminal and a pick goes back to
// the engine; a cancelled one applies nothing and prints nothing.
func TestSlashPickerCancelAppliesNothing(t *testing.T) {
	session := &fakeSession{}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	ctrl := newCommandController(session, renderer, &stubSelector{selectRichOK: false}, nil, "")
	picker := &turn.Picker{Command: "model", Title: "Model", Items: []turn.PickerItem{{Value: "a", Label: "a", Current: true}, {Value: "b", Label: "b"}}}
	handled, _, _, _ := runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, picker)
	if !handled || len(session.choices) != 0 || len(renderer.vm.blocks) != 0 {
		t.Fatalf("cancel: handled=%v choices=%v blocks=%d", handled, session.choices, len(renderer.vm.blocks))
	}
	if !ctrl.handlePermissions("s1") {
		t.Fatalf("expected permissions command handled on cancel")
	}
	if len(session.appliedPresets) != 0 {
		t.Fatalf("expected no preset applied on cancel, got %#v", session.appliedPresets)
	}
}

// A pick that names a model reaches the engine: the model list's rows are the
// configured models, each handed the end of its endpoint a narrow column must
// keep (plan 267). A list of one row is still a picker.
func TestSlashPickerModelRowStillReachesTheEngine(t *testing.T) {
	session := &fakeSession{chooseFn: func(turn.SlashChoice) SlashOutcome {
		return SlashOutcome{Handled: true, Reply: "Switched to deepseek/deepseek-v4-flash."}
	}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	selector := &stubSelector{selectRichIdx: 0, selectRichOK: true}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	picker := &turn.Picker{Command: "model", Title: "Model", Items: []turn.PickerItem{
		{Value: "llm-1", Label: "deepseek/deepseek-v4-flash", Description: "https://api.deepseek.com/chat/completions",
			EndpointTail: "/chat/completions", Current: true},
	}}
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, picker)
	if len(session.choices) != 1 || session.choices[0] != (turn.SlashChoice{Command: "model", Value: "llm-1"}) {
		t.Fatalf("choices = %+v", session.choices)
	}
	if len(selector.selectRichItems) != 1 {
		t.Fatalf("picker rows = %+v", selector.selectRichItems)
	}
	// The api path is what a shortened endpoint column keeps: the row's path,
	// so two rows of one provider still tell their protocols apart.
	if got := selector.selectRichItems[0].ElideTail; got != "/chat/completions" {
		t.Fatalf("endpoint tail = %q, want the row's api path", got)
	}
}

// A slash command's picker — /model, its reasoning effort, /agent — opens on
// the item in force.
func TestSlashPickerOpensOnTheItemInForce(t *testing.T) {
	session := &fakeSession{}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	selector := &stubSelector{selectRichOK: false}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	picker := &turn.Picker{Command: "model-effort", Title: "Reasoning effort", Items: []turn.PickerItem{
		{Value: "low", Label: "low"}, {Value: "medium", Label: "medium"}, {Value: "high", Label: "high", Current: true},
	}}
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, picker)
	if got := selector.selectRichDefaultIdx; got != 2 {
		t.Fatalf("picker opened on %d, want the item in force (2)", got)
	}
	for _, item := range selector.selectRichItems {
		if strings.Contains(item.Label, "current") {
			t.Fatalf("an item is labelled current: %q", item.Label)
		}
	}
}

// A pick is applied through the engine, its reply is said, and a picker the
// choice offers in turn is shown next.
func TestSlashPickerFollowsTheNextPicker(t *testing.T) {
	session := &fakeSession{chooseFn: func(choice turn.SlashChoice) SlashOutcome {
		if choice.Command == "model" {
			return SlashOutcome{Handled: true, Reply: "Switched to b.", Picker: &turn.Picker{Command: "model-effort", Title: "Reasoning effort", Items: []turn.PickerItem{{Value: "b high", Label: "high"}}}}
		}
		return SlashOutcome{Handled: true, Reply: "Reasoning effort set to high."}
	}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	selector := &stubSelector{selectRichIdx: 0, selectRichOK: true}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	picker := &turn.Picker{Command: "model", Title: "Model", Items: []turn.PickerItem{{Value: "b", Label: "b"}}}
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, picker)
	if len(session.choices) != 2 || session.choices[0] != (turn.SlashChoice{Command: "model", Value: "b"}) || session.choices[1] != (turn.SlashChoice{Command: "model-effort", Value: "b high"}) {
		t.Fatalf("choices = %+v", session.choices)
	}
	var replies []string
	for _, block := range renderer.vm.blocks {
		replies = append(replies, block.frame.Content)
	}
	if strings.Join(replies, "|") != "Switched to b.|Reasoning effort set to high." {
		t.Fatalf("replies = %q", replies)
	}
}

type selectorStep struct {
	value string
	ok    bool
	err   error
}

type selectorInput struct {
	value string
	ok    bool
	err   error
}

type sequenceSelector struct {
	steps []selectorStep
	idx   int
}

func (s *sequenceSelector) Select(string, []string, string) (string, bool, error) {
	if s.idx >= len(s.steps) {
		return "", false, nil
	}
	step := s.steps[s.idx]
	s.idx++
	return step.value, step.ok, step.err
}

func (s *sequenceSelector) MultiSelect(string, []string, []string) ([]string, bool, error) {
	return nil, false, nil
}

func (s *sequenceSelector) Input(string, string) (string, bool, error) { return "", false, nil }
func (s *sequenceSelector) Confirm(string, bool) (bool, bool, error)   { return false, false, nil }
func (s *sequenceSelector) SelectRich(label string, items []SelectItem, _ int) (int, bool, error) {
	labels := make([]string, len(items))
	for i, item := range items {
		labels[i] = item.Label
	}
	chosen, ok, err := s.Select(label, labels, "")
	if err != nil || !ok {
		return -1, ok, err
	}
	for i, l := range labels {
		if l == chosen {
			return i, true, nil
		}
	}
	return -1, false, nil
}

func (s *sequenceSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return s.Input(label, defaultValue)
}

func (s *sequenceSelector) Review(string, []turn.StatusFact, []string, int) (int, bool, error) {
	return -1, false, nil
}

func TestCommandControllerHandleResumeReturnsSelection(t *testing.T) {
	session := &fakeSession{
		recent: []SessionSummary{
			{ID: "s2", Title: "two", UpdatedAt: time.Now().Unix() - 300},
		},
	}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), &stubSelector{
		selectRichIdx: 0,
		selectRichOK:  true,
	}, func(context.Context) (string, error) { return "", nil }, "")
	got, ok := ctrl.handleResume(context.Background(), "")
	if !ok || got != "s2" {
		t.Fatalf("unexpected resume selection ok=%v id=%q", ok, got)
	}
}

func TestCommandControllerHandlePermissionsAppliesSelectedPreset(t *testing.T) {
	session := &fakeSession{activePreset: safety.PresetWorkspaceWrite}
	var out bytes.Buffer
	// Index 1 is Full Access; the picker opens on Default because that is the
	// preset the session reports running under.
	selector := &stubSelector{selectRichIdx: 1, selectRichOK: true}
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")

	if !ctrl.handlePermissions("s1") {
		t.Fatalf("expected permissions command handled")
	}
	if got := selector.selectRichDefaultIdx; got != 0 || selector.selectRichItems[0].Label != "Workspace write" {
		t.Fatalf("expected the picker to open on the preset in force, got default idx %d", got)
	}
	if len(session.appliedPresets) != 1 || session.appliedPresets[0] != safety.PresetFullAccess {
		t.Fatalf("unexpected applied presets: %#v", session.appliedPresets)
	}
	if session.activePreset != safety.PresetFullAccess {
		t.Fatalf("expected the session to report the new preset, got %q", session.activePreset)
	}
}

func TestCommandControllerHandlePermissionsShowsEveryPreset(t *testing.T) {
	session := &fakeSession{}
	var out bytes.Buffer
	selector := &stubSelector{}
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")

	if !ctrl.handlePermissions("s1") {
		t.Fatalf("expected permissions command handled")
	}
	want := []string{"Workspace write", "Full Access"}
	if len(selector.selectRichItems) != len(want) {
		t.Fatalf("unexpected picker items: %#v", selector.selectRichItems)
	}
	for i, label := range want {
		if selector.selectRichItems[i].Label != label {
			t.Fatalf("item %d = %q, want %q", i, selector.selectRichItems[i].Label, label)
		}
		if strings.TrimSpace(selector.selectRichItems[i].Description) == "" {
			t.Fatalf("preset %q has no description", label)
		}
	}
}

// --yolo leaves no preset to pick, so /permissions says so and opens nothing.
func TestCommandControllerHandlePermissionsUnderYOLORefusesWithoutAPicker(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	session := &fakeSession{activePreset: safety.PresetFullAccess}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	selector := &stubSelector{selectRichIdx: 0, selectRichOK: true}
	ctrl := newCommandController(session, renderer, selector, nil, "")

	if !ctrl.handlePermissions("s1") {
		t.Fatalf("expected permissions command handled")
	}
	if selector.selectRichItems != nil {
		t.Fatalf("a picker opened under --yolo: %#v", selector.selectRichItems)
	}
	if len(session.appliedPresets) != 0 {
		t.Fatalf("a preset was applied under --yolo: %#v", session.appliedPresets)
	}
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameSystem && block.frame.Content == yoloPresetFixedNote {
			return
		}
	}
	t.Fatalf("no --yolo note on screen: %#v", renderer.vm.blocks)
}

func TestCommandControllerHandlePermissionsCancelAppliesNothing(t *testing.T) {
	session := &fakeSession{}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), &stubSelector{selectRichOK: false}, nil, "")
	if !ctrl.handlePermissions("s1") {
		t.Fatalf("expected permissions command handled on cancel")
	}
	if len(session.appliedPresets) != 0 {
		t.Fatalf("expected no preset applied on cancel, got %#v", session.appliedPresets)
	}
}

func TestMsgKindFromRoleMapping(t *testing.T) {
	cases := []struct {
		role string
		want string
	}{
		{"user", "user"},
		{"USER", "user"},
		{"assistant", "assistant"},
		{"reasoning", "reasoning"},
		{" Tool ", "tool"},
		{"system", "system"},
		{"plan", "plan"},
		{"error", "error"},
		{"", "system"},
		{"unknown", "system"},
	}
	for _, tc := range cases {
		got := string(msgKindFromRole(tc.role))
		if got != tc.want {
			t.Fatalf("msgKindFromRole(%q) = %q, want %q", tc.role, got, tc.want)
		}
	}
}

// Phase 3a redesign: replayTurnsToRenderer feeds every Turn through a fresh
// Reducer and emits structured frames (assistant + user + tool) — not a single
// FrameSystem card. Empty content turns are skipped.
func TestPrintSessionResumeContextEmptyDoesNothing(t *testing.T) {
	session := &fakeSession{}
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), &stubSelector{}, nil, "")
	ctrl.printSessionResumeContext("s1")
	got := stripANSI(out.String())
	if strings.TrimSpace(got) != "" {
		t.Fatalf("expected no output for empty transcript, got %q", got)
	}
}

func TestPrintSessionResumeContextReplaysEventOnlySession(t *testing.T) {
	now := time.Unix(100, 0).UTC()
	session := &fakeSession{sessionEvents: []event.RunEvent{
		event.NewRunEvent("spawn-only", "child-only", "s1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: "agent-only", AgentType: "explore", Task: "recover event-only child", ExecutionID: "exec-only",
		}, now),
	}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	ctrl := newCommandController(session, renderer, &stubSelector{}, nil, "")
	ctrl.printSessionResumeContext("s1")

	if renderer.perAgentVM["agent-only"] == nil {
		t.Fatal("event-only resume did not restore the child VM")
	}
	if len(renderer.vm.blocks) == 0 || renderer.vm.blocks[0].frame.Kind != FrameFanout {
		t.Fatalf("event-only resume did not restore its primary card: %#v", renderer.vm.blocks)
	}
	if got := renderer.vm.blocks[0].frame.FanoutLineAgents[0]; got != "agent-only" {
		t.Fatalf("event-only card row opens %q, want agent-only", got)
	}
}

func TestPrintSessionResumeContextRestoresSavedSubagentView(t *testing.T) {
	session := &fakeSession{
		browseFound: true,
		browseState: RendererBrowseState{
			ActiveView: "agent-only",
			Views: map[string]RendererViewBrowseState{
				"":           {Follow: true},
				"agent-only": {Follow: false, ScrollOffset: 2},
			},
		},
		sessionEvents: []event.RunEvent{
			event.NewRunEvent("spawn-only", "child-only", "s1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
				AgentID: "agent-only", AgentType: "explore", Task: "recover child", ExecutionID: "exec-only",
			}, time.Unix(100, 0).UTC()),
			event.NewRunEvent("answer-only", "child-only", "s1", event.RunEventAssistantDelta, event.AssistantDeltaPayload{
				AgentID: "agent-only", Text: "historical answer",
			}, time.Unix(101, 0).UTC()),
		},
	}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	ctrl := newCommandController(session, renderer, &stubSelector{}, nil, "")
	ctrl.printSessionResumeContext("s1")

	if renderer.ActiveView() != "agent-only" {
		t.Fatalf("active view = %q, want restored agent-only", renderer.ActiveView())
	}
	if renderer.perAgentVM["agent-only"] == nil {
		t.Fatal("saved subagent view was restored without its historical VM")
	}
}

// A resume of a conversation with a subagent still running restores that
// agent's own window, not only its card. The replay's tracker saw it start;
// the live tracker adopts the window, so the agent's view has its Working line,
// the roster lists the row the reader opens that view by, and the end that
// finally arrives draws the "Worked for" line closing it. A window the live
// tracker already counts, and one the log closed, are left alone.
func TestReplayAdoptsRunningSubagentWindows(t *testing.T) {
	base := time.Unix(100, 0).UTC()
	liveTracker := NewTracker()
	var live Reducer
	live.WithTracker(liveTracker)
	// This process is already counting an agent of its own, the way /rewind
	// replays a conversation this surface is still running.
	liveTracker.ObserveAgent("agent-live", "exec-live", base.Add(-time.Minute))

	spawn := func(id, child, execution string) event.RunEvent {
		return event.NewRunEvent(id+"-spawn", child, "s1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: id, AgentType: "general-purpose", Task: "probe", ExecutionID: execution,
		}, base)
	}
	session := &fakeSession{sessionEvents: []event.RunEvent{
		spawn("agent-running", "child-running", "exec-running"),
		spawn("agent-paused", "child-paused", "exec-paused"),
		event.NewRunEvent("paused", "child-paused", "s1", event.RunEventSubagentPaused, event.SubagentPausedPayload{
			AgentID: "agent-paused", ExecutionID: "exec-paused",
		}, base.Add(time.Second)),
		spawn("agent-live", "child-live", "exec-replayed"),
		spawn("agent-done", "child-done", "exec-done"),
		event.NewRunEvent("done", "child-done", "s1", event.RunEventSubagentEnded, event.SubagentEndedPayload{
			AgentID: "agent-done", AgentType: "general-purpose", Status: "ok", ExecutionID: "exec-done",
		}, base.Add(2*time.Second)),
	}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	ctrl := newCommandController(session, renderer, &stubSelector{}, nil, "")
	ctrl.replayCardsTo = &live
	ctrl.printSessionResumeContext("s1")

	snap, ok := liveTracker.SnapshotAgentRun("agent-running")
	if !ok || snap.Ended || snap.Paused {
		t.Fatalf("the resumed conversation's running subagent = (%+v, %t), want a live window", snap, ok)
	}
	if paused, ok := liveTracker.SnapshotAgentRun("agent-paused"); !ok || !paused.Paused || paused.Ended {
		t.Fatalf("the resumed conversation's paused subagent = (%+v, %t), want a paused live window", paused, ok)
	}
	if _, ok := liveTracker.SnapshotAgentRun("agent-done"); ok {
		t.Fatal("a window the replay closed was adopted as running")
	}
	if window, _ := liveTracker.SnapshotAgentRun("agent-live"); window.Elapsed < 59*time.Second {
		t.Fatalf("the live window was overwritten by the replay's: elapsed = %v", window.Elapsed)
	}
	if !liveTracker.HasActiveAgentRun() {
		t.Fatal("the adopted windows do not keep the subagents' line live")
	}
	listed := map[string]bool{}
	for _, row := range live.AgentRosterSnapshot().Rows {
		listed[row.ID] = true
	}
	for _, id := range []string{"agent-running", "agent-paused"} {
		if !listed[id] {
			t.Fatalf("roster = %v, want a row for %s to open its view by", live.AgentRosterSnapshot().Rows, id)
		}
	}

	// The end that arrives after the resume closes that agent's view the way it
	// would have without one: its own "Worked for" line, from the start the
	// adopted window kept.
	var worked *Frame
	for _, frame := range live.Reduce(SubagentEndedMsg{
		AgentID: "agent-running", AgentType: "general-purpose", TaskID: "agent-running",
		Status: "ok", ExecutionID: "exec-running", Timestamp: base.Add(3 * time.Minute),
	}).Frames {
		if frame.AgentID == "agent-running" && frame.Kind == FrameStatus && strings.HasPrefix(frame.Title, "Worked for ") {
			closing := frame
			worked = &closing
		}
	}
	if worked == nil {
		t.Fatal("the resumed subagent's end drew no Worked for line in its view")
	}
}

// A resumed subagent's view is titled and its footer names the model, because
// the replay hands over the facts the spawn announced the way the live loop
// does. Without that handover a resumed view's footer read only
// "viewing <shortid> esc to return": the spawn was long over, and the roster row
// that had once carried the name was gone.
func TestReplayFeedsSubagentFooterFacts(t *testing.T) {
	const agentID = "agent-facts"
	base := time.Unix(100, 0).UTC()
	session := &fakeSession{sessionEvents: []event.RunEvent{
		event.NewRunEvent("spawn-facts", "child-facts", "s1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: agentID, AgentType: "general-purpose", Task: "probe", ExecutionID: "exec-facts",
			ModelProvider: "deepseek", Model: "deepseek-chat", ReasoningEffort: "high",
		}, base),
	}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	ctrl := newCommandController(session, renderer, &stubSelector{}, nil, "")
	var live Reducer
	live.WithTracker(NewTracker())
	ctrl.replayCardsTo = &live
	ctrl.printSessionResumeContext("s1")

	left := renderer.subagentFooterLeftLocked(agentID)
	// The level is the one label table's name lowercased (owner 2026-11-18):
	// the recorded "high" reaches the footer as high.
	for _, want := range []string{"general-purpose", "deepseek-chat", "high"} {
		if !strings.Contains(left, want) {
			t.Fatalf("resumed subagent footer = %q, want %q in it", left, want)
		}
	}
	// The live spawn's facts are the same ones: replaying must not change what
	// a spawn announced, so a re-delivery writes the same entries again.
	noteSubagentSpawnedFacts(renderer, SubagentSpawnedMsg{
		AgentID: agentID, AgentType: "general-purpose",
		ModelProvider: "deepseek", Model: "deepseek-chat", ReasoningEffort: "high",
	})
	if again := renderer.subagentFooterLeftLocked(agentID); again != left {
		t.Fatalf("re-recording the spawn changed the footer: %q -> %q", left, again)
	}
}

func TestPrintSessionResumeContextInterleavesPrimaryAndSubagentHistory(t *testing.T) {
	session := &fakeSession{
		transcriptTurns: []state.Message{
			{RowID: 1, Role: "user", Content: "parent prompt", CreatedAt: 100},
			{RowID: 2, Role: "assistant", Content: "parent answer", CreatedAt: 102},
		},
		sessionEvents: []event.RunEvent{
			event.NewRunEvent("spawn-between", "child-1", "s1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
				AgentID: "agent-between", AgentType: "explore", Task: "child prompt", ExecutionID: "exec-between",
			}, time.Unix(101, 0).UTC()),
		},
	}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	ctrl := newCommandController(session, renderer, &stubSelector{}, nil, "")
	ctrl.printSessionResumeContext("s1")

	userIndex, cardIndex, answerIndex := -1, -1, -1
	for i, block := range renderer.vm.blocks {
		switch {
		case block.frame.Kind == FrameUser && block.frame.Content == "parent prompt":
			userIndex = i
		case block.frame.Kind == FrameFanout:
			cardIndex = i
		case block.frame.Kind == FrameAssistant && block.frame.Content == "parent answer":
			answerIndex = i
		}
	}
	if !(userIndex >= 0 && userIndex < cardIndex && cardIndex < answerIndex) {
		t.Fatalf("resume order user=%d child-card=%d answer=%d, blocks=%#v", userIndex, cardIndex, answerIndex, renderer.vm.blocks)
	}
}

func TestPrintSessionResumeContextUsesActiveContextForFooterWhileReplayingFullHistory(t *testing.T) {
	fullUsage := `{"input_tokens":500000,"output_tokens":100}`
	session := &fakeSession{
		model: "deepseek/deepseek-v4-flash",
		transcriptTurns: []state.Message{
			{Role: "user", Content: "old question"},
			{Role: "assistant", Content: "old answer", RunID: "run-1", UsageJSON: fullUsage},
		},
		// Non-nil empty slice means the active model context was cleared even
		// though the full transcript remains available for visual replay.
		activeContextTurns: []state.Message{},
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	ctrl := newCommandController(session, renderer, &stubSelector{}, nil, "")
	ctrl.printSessionResumeContext("s1")

	// Full visual replay is independently covered by replayTurnsToRenderer tests;
	// here the fake's full transcript (non-empty) exercises that path while the
	// footer assertion proves it is NOT used for budget accounting.
	stats := renderer.ComposerTokenStats("")
	if !stats.Active || stats.PercentLeft != 100 || stats.ContextWindow <= 0 {
		t.Fatalf("resume footer used full history instead of cleared active context: %+v", stats)
	}
}

func TestReplayTurnsToRendererUsesPersistedToolTimingAndStructuredMetadata(t *testing.T) {
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-shell-1", ToolName: "shell",
		Input:  map[string]any{"command": "printf TODO"},
		Output: map[string]any{"stdout": "TODO", "exit_code": float64(0)},
	}
	toolMetaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		t.Fatalf("marshal tool meta: %v", err)
	}
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-shell-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "shell",
			Arguments: `{"command":"printf TODO"}`,
		},
	}), "")
	toolBody := `{"stdout":"TODO","exit_code":0}`
	toolParts := factsToolParts("call-shell-1", toolBody, string(toolMetaJSON), evt)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{
			Role:             "tool",
			Content:          toolBody,
			PartsJSON:        toolParts,
			ToolMetaJSON:     string(toolMetaJSON),
			ExecStartedAtMs:  1780308000000,
			ExecFinishedAtMs: 1780308001500,
			ExecDurationMs:   1500,
		},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	frame := renderer.vm.blocks[0].frame
	if frame.Kind != FrameTool {
		t.Fatalf("frame kind=%s want tool", frame.Kind)
	}
	header := ToolDisplayHeader(frame, "")
	if !strings.Contains(header, `Ran printf TODO`) {
		t.Fatalf("header=%q", header)
	}
	if strings.Contains(header, "1 line") {
		t.Fatalf("header leaked result-derived detail: %q", header)
	}
	if !strings.Contains(header, "1.5s") {
		t.Fatalf("header missing persisted duration: %q", header)
	}
	if frame.Duration != 1500*time.Millisecond {
		t.Fatalf("duration=%s want 1.5s", frame.Duration)
	}
	if frame.Content == toolBody || strings.Contains(frame.Content, `{"stdout"`) {
		t.Fatalf("replay exposed raw shell result JSON: %q", frame.Content)
	}
	wantBody, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	if frame.Content != strings.TrimSpace(wantBody) {
		t.Fatalf("replay body differs from live formatter\ngot:  %q\nwant: %q", frame.Content, strings.TrimSpace(wantBody))
	}
	painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 120, 20, 0, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "TODO") || strings.Contains(painted, `{"stdout"`) {
		t.Fatalf("replayed shell viewport did not match live UX:\n%s", painted)
	}
}

// A denied approval's stored row carries the display half of its refusal: the
// model-facing instruction text stays in the row's content, and the replayed
// card shows the sentence the live card showed — never the instruction text,
// and never a review the refusal once carried.
func TestReplayDeniedToolRowShowsItsDisplayHalf(t *testing.T) {
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-exit-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "exit_plan_mode",
			Arguments: `{}`,
		},
	}), "")
	denialText := "Tool approval denied by user: the user rejected this exit_plan_mode tool call. Try a different approach or ask the user for guidance.\n\nUser feedback: 改成先写测试"
	denial := llm.ToolResultMessage("call-exit-1", llm.Text(denialText))
	denial.ToolDisplay = &llm.ToolDisplayState{
		ToolMetaJSON: `{"tool_name":"exit_plan_mode","status":"denied","deny_feedback":"改成先写测试"}`,
		FactsJSON:    string(tool.CardFactsJSON(tool.DeniedToolStep("call-exit-1", "exit_plan_mode", nil, "改成先写测试"))),
	}
	toolParts := state.MessagePartsJSON(denial, denialText)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{Role: "tool", Content: denialText, PartsJSON: toolParts},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	frame := renderer.vm.blocks[0].frame
	if frame.Kind != FrameTool {
		t.Fatalf("frame kind=%s want tool", frame.Kind)
	}
	if frame.Content != "改成先写测试" {
		t.Fatalf("replayed denial body = %q, want the user's words", frame.Content)
	}
	if strings.Contains(frame.Content, "Tool approval denied by user") || strings.Contains(frame.Content, "<review") {
		t.Fatalf("replayed denial body leaked model-facing text: %q", frame.Content)
	}
	if got := frame.ToolMeta.Status; got != "denied" {
		t.Fatalf("replayed denial status = %q, want denied", got)
	}
}

// A heartbeat's prompt is not the person's words: replay draws it as what it
// is — a system card titled with its origin — while the person's own rows
// keep replaying as theirs.
func TestReplayDrawsAHeartbeatPromptAsItsOriginCard(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	beats := state.WithMessageOrigin(state.MessagePartsJSON(llm.UserMessage(llm.Text("anything new?")), "anything new?"), state.MessageOriginHeartbeat)
	typed := state.MessagePartsJSON(llm.UserMessage(llm.Text("typed by hand")), "typed by hand")

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "user", Content: "anything new?", PartsJSON: beats},
		{Role: "user", Content: "typed by hand", PartsJSON: typed},
	})

	if len(renderer.vm.blocks) != 2 {
		t.Fatalf("blocks=%d want 2", len(renderer.vm.blocks))
	}
	beat := renderer.vm.blocks[0].frame
	if beat.Kind != FrameSystem {
		t.Fatalf("heartbeat frame kind=%s want system", beat.Kind)
	}
	if beat.Title != "heartbeat" {
		t.Fatalf("heartbeat frame title=%q want heartbeat", beat.Title)
	}
	if beat.Content != "anything new?" {
		t.Fatalf("heartbeat frame content=%q", beat.Content)
	}
	own := renderer.vm.blocks[1].frame
	if own.Kind != FrameUser {
		t.Fatalf("the person's own row kind=%s want user", own.Kind)
	}
	if own.Content != "typed by hand" {
		t.Fatalf("the person's own row content=%q", own.Content)
	}
}

// A scheduled task's prompt is the heartbeat's case again with its own
// origin: replay draws it as a system card titled cron, so a fire's
// conversation reads as what it is — the task talking, not the person.
func TestReplayDrawsACronPromptAsItsOriginCard(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	fired := state.WithMessageOrigin(state.MessagePartsJSON(llm.UserMessage(llm.Text("nightly summary")), "nightly summary"), state.MessageOriginCron)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "user", Content: "nightly summary", PartsJSON: fired},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Kind != FrameSystem {
		t.Fatalf("cron frame kind=%s want system", card.Kind)
	}
	if card.Title != "cron" {
		t.Fatalf("cron frame title=%q want cron", card.Title)
	}
	if card.Content != "nightly summary" {
		t.Fatalf("cron frame content=%q", card.Content)
	}
}

// A peer message is another session talking, not the person typing: replay
// draws the envelope as the sender's card, and the live line draws the same one
// (plan 199 §3.1).
func TestReplayDrawsAPeerMessageAsTheSendersCard(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	// The wire form exactly as another process writes it: the surfaces never
	// import pkg/peer, so the shape is spelled out here.
	envelope := "<cross-session-message from=\"uds:/tmp/a.sock\" from-session=\"conv-peer-a\" from-name=\"builder\">\n" +
		"please review line 12\n</cross-session-message>"
	received := state.WithMessageOrigin(
		state.MessagePartsJSON(llm.UserMessage(llm.Text(envelope)), envelope), state.MessageOriginPeer)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "user", Content: envelope, PartsJSON: received},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Kind != FrameSystem {
		t.Fatalf("peer frame kind=%s want system", card.Kind)
	}
	if card.Title != "Received a message from builder" {
		t.Fatalf("peer frame title=%q want the sender named in a sentence", card.Title)
	}
	if card.Content != "please review line 12" {
		t.Fatalf("peer frame content=%q want the envelope body", card.Content)
	}
}

// A peer message whose envelope carries an attribute this build does not know
// is still that sender's letter: the card shows the words inside it and names
// the sender, never the transport markup. The strict parser stays as it is —
// it decides what the model reads — so the display reader unwraps the element
// for the screen (plan 246 §3.1).
func TestReplayPeerCardUnwrapsAnEnvelopeThisBuildCannotParse(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	// from-lease is an attribute a newer build writes and this one does not
	// know, which is exactly how the raw markup reached a card on screen.
	envelope := "<cross-session-message from=\"uds:/tmp/a.sock\" from-session=\"conv-peer-a\"" +
		" hop-chain=\"0123456789abcdef01234567\" from-name=\"builder\" from-mode=\"bypass\"" +
		" from-lease=\"l-42\">\nplease **review** line 12\n</cross-session-message>"
	received := state.WithMessageOrigin(
		state.MessagePartsJSON(llm.UserMessage(llm.Text(envelope)), envelope), state.MessageOriginPeer)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "user", Content: envelope, PartsJSON: received},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Title != "Received a message from builder" {
		t.Fatalf("peer frame title=%q want the sender named in a sentence", card.Title)
	}
	if want := "please **review** line 12"; card.Content != want {
		t.Fatalf("peer frame content=%q want %q", card.Content, want)
	}
	if !card.MarkdownBody {
		t.Fatalf("peer frame = %+v want a Markdown body", card)
	}
}

// What the receiver actually stores for the case above: the envelope it could
// not authenticate, wrapped in one of its own and with its closing tag escaped.
// Both elements are transport, so the card shows the sender and the words.
func TestReplayPeerCardUnwrapsTheReceiversOwnWrapper(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	stored := "<cross-session-message from=\"uds:/tmp/a.sock\">\n" +
		"<cross-session-message from=\"uds:/tmp/a.sock\" from-name=\"builder\" from-lease=\"l-42\">\n" +
		"please **review** line 12\n" +
		"<\\/cross-session-message>\n" +
		"</cross-session-message>"
	received := state.WithMessageOrigin(
		state.MessagePartsJSON(llm.UserMessage(llm.Text(stored)), stored), state.MessageOriginPeer)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "user", Content: stored, PartsJSON: received},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Title != "Received a message from builder" {
		t.Fatalf("peer frame title=%q want the sender named in a sentence", card.Title)
	}
	if want := "please **review** line 12"; card.Content != want {
		t.Fatalf("peer frame content=%q want %q", card.Content, want)
	}
}

// A row that is not exactly one envelope is still somebody else's message: the
// reader sees the text as it arrived, under a card that names no sender rather
// than under the person's own user card.
func TestReplayPeerRowWithoutAnEnvelopeKeepsItsText(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	text := "plain words, no envelope"
	row := state.WithMessageOrigin(state.MessagePartsJSON(llm.UserMessage(llm.Text(text)), text), state.MessageOriginPeer)
	replayTurnsToRenderer(renderer, []state.Message{{Role: "user", Content: text, PartsJSON: row}})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Kind != FrameSystem || card.Title != "Received a message from another agent" {
		t.Fatalf("unparsed peer row kind=%s title=%q want a system card naming no sender", card.Kind, card.Title)
	}
	if card.Content != text {
		t.Fatalf("unparsed peer row content=%q want the row text", card.Content)
	}
}

// A delivery note is the sending conversation's receipt summary: its card says
// Delivery and carries the list, not the system-reminder wrapper the model
// reads.
func TestReplayDrawsAPeerDeliveryNoteAsItsCard(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	note := "<system-reminder>\nPeer message delivery update:\n- to builder: released after approval and delivered.\n</system-reminder>"
	row := state.WithMessageOrigin(state.MessagePartsJSON(llm.UserMessage(llm.Text(note)), note), state.MessageOriginPeerStatus)
	replayTurnsToRenderer(renderer, []state.Message{{Role: "user", Content: note, PartsJSON: row}})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Kind != FrameSystem || card.Title != "Delivery" {
		t.Fatalf("delivery card kind=%s title=%q want a system card titled Delivery", card.Kind, card.Title)
	}
	if card.Content != "- builder: Delivered (Released by the other side's user)" {
		t.Fatalf("delivery card content=%q want the receipt list alone", card.Content)
	}
	if strings.Contains(card.Content, "system-reminder") || strings.Contains(card.Content, "delivery update") {
		t.Fatalf("delivery card kept the model-facing wrapper: %q", card.Content)
	}
}

// A subagent's read_file card is rebuilt from the durable event stream, so
// the engine's paging facts must ride the canonical ToolMeta. The call below
// passed no offset/limit — without the facts there is nothing to derive a
// range from and the replayed header lost its "lines 1-200".
func TestReplaySubagentReadFileHeaderKeepsEnginePagingFacts(t *testing.T) {
	agentID := "task-replay-read"
	events := []event.RunEvent{
		event.NewRunEvent("read-done", "child-1", "session-1", event.RunEventToolCompleted, event.ToolCallCompletedPayload{
			Kind: event.RunEventToolCompleted, StepID: "read-1", ToolName: "read_file",
			DisplayFacts: tool.CardFactsJSON(tool.StepEvent{
				Kind: tool.StepKindToolCompleted, ToolName: "read_file",
				Input:  map[string]any{"file_path": "pkg/tui/render.go"},
				Output: map[string]any{"preview_text": "source body", "result_lines": 200, "offset": 0},
			}),
			ToolMeta: event.ToolCallMeta{
				ToolName: "read_file", Status: "completed", AgentID: agentID,
				Input:        map[string]any{"file_path": "pkg/tui/render.go"},
				ResultLines:  200,
				ResultOffset: 0,
			},
		}, time.Unix(100, 0)),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	if got := replaySubagentRunEvents(renderer, events); got != 1 {
		t.Fatalf("replayed events=%d want 1", got)
	}
	vm := renderer.perAgentVM[agentID]
	if vm == nil {
		t.Fatal("resume did not restore the subagent VM")
	}
	for _, block := range vm.blocks {
		if block.frame.Kind != FrameTool {
			continue
		}
		header := ToolDisplayHeader(block.frame, "")
		if !strings.Contains(header, "lines 1-200") {
			t.Fatalf("replayed read_file header lost the returned page: %q", header)
		}
		return
	}
	t.Fatal("replayed subagent view has no tool frame")
}

func TestReplaySubagentEventsRestoreClickableCompleteAgentView(t *testing.T) {
	now := time.Unix(100, 0)
	agentID := "task-replay-1"
	events := []event.RunEvent{
		event.NewRunEvent("spawn", "child-1", "session-1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Task: "inspect approval history",
			ParentRunID: "parent-1", ParentToolCallID: "fanout-1", TaskIndex: 0, ExecutionID: "exec-1",
		}, now),
		event.NewRunEvent("reason", "child-1", "session-1", event.RunEventReasoningDelta, event.ReasoningDeltaPayload{AgentID: agentID, Text: "checking the runtime"}, now.Add(time.Second)),
		event.NewRunEvent("reason-done", "child-1", "session-1", event.RunEventReasoningDone, event.ReasoningDonePayload{AgentID: agentID}, now.Add(2*time.Second)),
		event.NewRunEvent("tool-done", "child-1", "session-1", event.RunEventToolCompleted, event.ToolCallCompletedPayload{
			Kind: event.RunEventToolCompleted, StepID: "read-1", ToolName: "read_file",
			DisplayFacts: tool.CardFactsJSON(tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "read_file", Output: map[string]any{"preview_text": "source body"}}),
			ToolMeta:     event.ToolCallMeta{ToolName: "read_file", Status: "completed", AgentID: agentID},
		}, now.Add(3*time.Second)),
		event.NewRunEvent("approval-request", "child-1", "session-1", event.RunEventApprovalReq, event.ApprovalRequestedPayload{
			ActionID: "action-1", ActionKind: "shell", AgentID: agentID, Message: "run tests",
		}, now.Add(4*time.Second)),
		event.NewRunEvent("approval-resolved", "child-1", "session-1", event.RunEventApprovalResolved, event.ApprovalResolvedPayload{
			ActionID: "action-1", ActionKind: "shell", AgentID: agentID, Decision: "approved",
		}, now.Add(5*time.Second)),
		event.NewRunEvent("answer", "child-1", "session-1", event.RunEventAssistantDelta, event.AssistantDeltaPayload{AgentID: agentID, Text: "all checks passed"}, now.Add(6*time.Second)),
		event.NewRunEvent("ended", "child-1", "session-1", event.RunEventSubagentEnded, event.SubagentEndedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok",
			ParentRunID: "parent-1", ParentToolCallID: "fanout-1", TaskIndex: 0, ExecutionID: "exec-1",
		}, now.Add(7*time.Second)),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	if got := replaySubagentRunEvents(renderer, events); got != len(events) {
		t.Fatalf("replayed events=%d want %d", got, len(events))
	}
	vm := renderer.perAgentVM[agentID]
	if vm == nil {
		t.Fatal("resume did not restore the subagent VM")
	}
	var transcript strings.Builder
	for _, block := range vm.blocks {
		transcript.WriteString(block.frame.Title)
		transcript.WriteByte('\n')
		transcript.WriteString(block.frame.Summary)
		transcript.WriteByte('\n')
		transcript.WriteString(block.frame.Content)
		transcript.WriteByte('\n')
	}
	for _, want := range []string{"inspect approval history", "checking the runtime", "source body", "all checks passed"} {
		if !strings.Contains(transcript.String(), want) {
			t.Fatalf("restored subagent transcript missing %q:\n%s", want, transcript.String())
		}
	}
	// An approval is the gate on a call, not a call of its own. Replaying it as
	// a tool card painted a nameless "Ran" block that named neither the command
	// nor what was approved, beside the very call it was gating.
	for _, block := range vm.blocks {
		if strings.EqualFold(strings.TrimSpace(block.frame.ToolMeta.Category), "approval") {
			t.Fatalf("replayed subagent view painted an approval as a tool card: %#v", block.frame)
		}
	}
	foundThinking := false
	for _, block := range vm.blocks {
		if block.frame.Kind == FrameThinking && block.frame.Final {
			foundThinking = true
			if block.frame.Duration != time.Second {
				t.Fatalf("replayed thinking duration=%s want 1s", block.frame.Duration)
			}
		}
	}
	if !foundThinking {
		t.Fatal("replayed subagent view has no final thinking block")
	}
	renderer.vpBodyHeight = 30
	renderer.vpHeight = 30
	renderer.vpLastRender = renderViewport(&renderer.vm, 100, 30, 0, DiffThemeDark)
	// The card's task row is the way back into the agent's view.
	row := rowOfPrimaryText(t, renderer, "inspect approval history")
	if !renderer.ViewportClickToggle(0, row) || renderer.ActiveView() != agentID {
		t.Fatalf("replayed card row did not open %q; active=%q", agentID, renderer.ActiveView())
	}
}

// Plan 017: a resumed subagent reads its words from its own worker session's
// transcript. The rows the runtime wrote there are the same blocks its events
// carry, so the replayed frames are identical whether the words come from the
// worker rows or - a worker session that is gone - from the events.
func TestReplaySubagentFromWorkerTranscriptMatchesEventReplay(t *testing.T) {
	now := time.Unix(100, 0)
	agentID := "task-worker-1"
	runID := "exec-worker-1"
	events := []event.RunEvent{
		event.NewRunEvent("spawn", runID, "session-1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Task: "inspect history",
			ParentRunID: "parent-1", ParentToolCallID: "fanout-1", TaskIndex: 0, ExecutionID: runID,
			WorkerSessionID: "worker-1",
		}, now),
		event.NewRunEvent("reason", runID, "session-1", event.RunEventReasoningDelta, event.ReasoningDeltaPayload{AgentID: agentID, Text: "checking"}, now.Add(time.Second)),
		event.NewRunEvent("reason-done", runID, "session-1", event.RunEventReasoningDone, event.ReasoningDonePayload{AgentID: agentID}, now.Add(2*time.Second)),
		event.NewRunEvent("tool-done", runID, "session-1", event.RunEventToolCompleted, event.ToolCallCompletedPayload{
			Kind: event.RunEventToolCompleted, StepID: "read-1", ToolName: "read_file",
			DisplayFacts: tool.CardFactsJSON(tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "read_file", Output: map[string]any{"preview_text": "source body"}}),
			ToolMeta:     event.ToolCallMeta{ToolName: "read_file", Status: "completed", AgentID: agentID},
		}, now.Add(3*time.Second)),
		event.NewRunEvent("answer", runID, "session-1", event.RunEventAssistantDelta, event.AssistantDeltaPayload{AgentID: agentID, Text: "all checks passed"}, now.Add(4*time.Second)),
		event.NewRunEvent("ended", runID, "session-1", event.RunEventSubagentEnded, event.SubagentEndedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok",
			ParentRunID: "parent-1", ParentToolCallID: "fanout-1", TaskIndex: 0, ExecutionID: runID,
		}, now.Add(5*time.Second)),
	}
	// The same execution as the runtime wrote it into its own worker session:
	// the dispatching prompt, one thinking block, one answered tool call and the
	// answer. The prompt is a user row and the worked line closes the run, so
	// neither adds a block the worker path draws.
	workerRows := []state.Message{
		{RunID: runID, Role: "user", Content: "inspect history"},
		{RunID: runID, Role: "reasoning", Content: "checking", PartsJSON: `[{"type":"reasoning_timing","duration_ms":1000}]`},
		{RunID: runID, Role: "assistant", PartsJSON: state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
			ID: "read-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: "{}"},
		}), "")},
		{RunID: runID, Role: "tool", ToolStepID: "read-1", Content: "source body", PartsJSON: factsToolParts("read-1", "source body", `{"tool_name":"read_file","status":"completed"}`, tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "read_file", Output: map[string]any{"preview_text": "source body"}})},
		{RunID: runID, Role: "assistant", Content: "all checks passed"},
	}
	workerTranscripts := map[string][]state.Message{"worker-1": workerRows}

	frames := func(transcripts map[string][]state.Message) []string {
		renderer := NewRenderer(nil, nil)
		renderer.viewportMode = true
		renderer.composerSuppressed = true
		replayTimelineWithWorkers(renderer, nil, events, &Reducer{}, nil, transcripts, testStepCards)
		vm := renderer.perAgentVM[agentID]
		if vm == nil {
			t.Fatal("replayed subagent view is empty")
		}
		out := make([]string, 0, len(vm.blocks))
		for _, block := range vm.blocks {
			out = append(out, strings.Join([]string{
				string(block.frame.Kind), block.frame.Title, block.frame.Summary, block.frame.Content,
			}, "|"))
		}
		return out
	}

	fromWorker := frames(workerTranscripts)
	fromEvents := frames(nil)
	require.Equal(t, fromEvents, fromWorker, "worker-transcript replay must match the event replay")
	// The words really are in the view, in order: the prompt it was given, what
	// it thought, the call it made and its answer.
	joined := strings.Join(fromWorker, "\n")
	for _, want := range []string{"inspect history", "checking", "source body", "all checks passed"} {
		require.Contains(t, joined, want)
	}
	// The worker rows really are the source: change them and the replayed words
	// change with them, rather than falling back to the events.
	distinct := make([]state.Message, len(workerRows))
	copy(distinct, workerRows)
	distinct[4] = state.Message{RunID: runID, Role: "assistant", Content: "answer from the worker transcript"}
	distinctView := strings.Join(frames(map[string][]state.Message{"worker-1": distinct}), "\n")
	require.Contains(t, distinctView, "answer from the worker transcript")
	require.NotContains(t, distinctView, "all checks passed")
}

// A subagent stopped while it waited for an approval ends with only its stop
// line: the card that wait drew names no call and carries no output, so its own
// ending settles it away — exactly what the live loop's ending does
// (Renderer.FinalizeAgentPendingTools). Replay has no dispatch loop of its own,
// so this is where that ending is applied; without it the reload drew a
// subagent that had been stopped as still waiting for the reader.
func TestReplaySettlesAStoppedSubagentsWaitingCardAway(t *testing.T) {
	const agentID = "subagent-ask-1"
	parent := state.Message{RowID: 1, Role: "user", Content: "dispatch a probe", CreatedAt: 99}
	issued := assistantToolCallRow("delegating the probe", "call-spawn", "subagent_run",
		`{"task":"probe","subagent_type":"general-purpose"}`)
	at := time.Unix(100, 0).UTC()
	spawn := event.NewRunEvent("spawn-1", "exec-1", "s1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
		AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Task: "probe",
		ParentRunID: "run-1", ParentToolCallID: "call-spawn", TaskIndex: 0, ExecutionID: "exec-1",
	}, at)
	started := event.NewRunEvent("ask-start", "exec-1", "s1", event.RunEventToolStarted, event.ToolCallStartedPayload{
		Kind: event.RunEventToolStarted, StepID: "call-ask", ToolName: "user_interaction",
		DisplayFacts: tool.CardFactsJSON(tool.StepEvent{Kind: tool.StepKindToolStarted, StepID: "call-ask", ToolName: "user_interaction"}),
		ToolMeta:     event.ToolCallMeta{ToolName: "user_interaction", AgentID: agentID, Status: "running"},
	}, at.Add(time.Second))
	completed := event.NewRunEvent("ask-done", "exec-1", "s1", event.RunEventToolCompleted, event.ToolCallCompletedPayload{
		Kind: event.RunEventToolCompleted, StepID: "call-ask", ToolName: "user_interaction",
		DisplayFacts: tool.CardFactsJSON(tool.StepEvent{Kind: tool.StepKindToolCompleted, StepID: "call-ask", ToolName: "user_interaction", ActionID: "act-ask"}),
		ToolMeta:     event.ToolCallMeta{ToolName: "user_interaction", AgentID: agentID, Status: "awaiting approval"},
	}, at.Add(2*time.Second))
	ended := event.NewRunEvent("ended", "exec-1", "s1", event.RunEventSubagentEnded, event.SubagentEndedPayload{
		AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Status: "cancelled", Error: "cancelled",
		ParentRunID: "run-1", ParentToolCallID: "call-spawn", TaskIndex: 0, ExecutionID: "exec-1",
	}, at.Add(3*time.Second))

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, []state.Message{parent, issued},
		[]event.RunEvent{spawn, started, completed, ended}, &Reducer{}, nil, testStepCards)

	vm := renderer.perAgentVM[agentID]
	if vm == nil {
		t.Fatalf("the subagent's view was never rebuilt: %#v", renderer.perAgentVM)
	}
	for _, b := range vm.blocks {
		if b.frame.Kind == FrameTool {
			t.Fatalf("a stopped subagent replays still waiting for the reader: %#v", b.frame)
		}
	}
	stops := 0
	for _, b := range vm.blocks {
		if b.frame.Kind == FrameStatus && b.frame.Title == subagentStoppedLine {
			stops++
			if b.frame.Content != "" {
				t.Fatalf("the stop line says its status word twice: %q", b.frame.Content)
			}
		}
	}
	if stops != 1 {
		t.Fatalf("stop lines = %d, want the one the ending draws: %#v", stops, vm.blocks)
	}
}

// A block's words live once: in the worker transcript, written as each block
// ended — never in the durable event log, which keeps only the block boundaries
// (event.IsPushOnlyStreamEvent). A reload therefore has to draw the execution's
// rows in order and let a tool event say only where a card falls. The logs below
// are the shapes real executions record: two calls with thinking and an answer
// between them, a text-only execution, and a call whose row is missing because
// the run was stopped before it wrote one.
func TestReplaySubagentWorkerBodyDrawsEveryBlock(t *testing.T) {
	const (
		agentID  = "task-worker-blocks"
		runID    = "exec-worker-blocks"
		workerID = "worker-blocks"
	)
	now := time.Unix(100, 0)

	spawn := event.NewRunEvent("spawn", runID, "session-1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
		AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Task: "read two files",
		ParentRunID: "parent-1", ParentToolCallID: "call-spawn", TaskIndex: 0, ExecutionID: runID,
		WorkerSessionID: workerID,
	}, now)
	usage := func(id string, at time.Time) event.RunEvent {
		return event.NewRunEvent(id, runID, "session-1", event.RunEventUsageDelta,
			event.UsageDeltaPayload{AgentID: agentID, InputTokens: 120, OutputTokens: 8}, at)
	}
	budget := func(id string, at time.Time) event.RunEvent {
		return event.NewRunEvent(id, runID, "session-1", event.CompactEventBudgetUpdated,
			event.TokenBudgetUpdatedPayload{AgentID: agentID, TokenUsage: 128, PercentLeft: 99}, at)
	}
	started := func(id, step, path string, at time.Time) event.RunEvent {
		return event.NewRunEvent(id, runID, "session-1", event.RunEventToolStarted, event.ToolCallStartedPayload{
			Kind: event.RunEventToolStarted, StepID: step, ToolName: "read_file",
			ToolMeta: event.ToolCallMeta{ToolName: "read_file", AgentID: agentID, Status: "running",
				Input: map[string]any{"file_path": path}},
		}, at)
	}
	completed := func(id, step, path, body string, at time.Time) event.RunEvent {
		return event.NewRunEvent(id, runID, "session-1", event.RunEventToolCompleted, event.ToolCallCompletedPayload{
			Kind: event.RunEventToolCompleted, StepID: step, ToolName: "read_file",
			DisplayFacts: tool.CardFactsJSON(tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "read_file",
				Input: map[string]any{"file_path": path}, Output: map[string]any{"preview_text": body}}),
			ToolMeta: event.ToolCallMeta{ToolName: "read_file", AgentID: agentID, Status: "completed",
				Input: map[string]any{"file_path": path}},
		}, at)
	}
	ended := func(output string) event.RunEvent {
		return event.NewRunEvent("ended", runID, "session-1", event.RunEventSubagentEnded, event.SubagentEndedPayload{
			AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Status: "ok", Output: output,
			ParentRunID: "parent-1", ParentToolCallID: "call-spawn", TaskIndex: 0, ExecutionID: runID,
		}, now.Add(30*time.Second))
	}
	promptRow := state.Message{RunID: runID, Role: "user", Content: "read two files"}
	// callRow is the assistant row that issued a call, with the words it said
	// before the call — the runtime writes them as one row, and the call's own
	// name and arguments are recoverable only from its tool_calls part.
	callRow := func(callID, path, content string) state.Message {
		return state.Message{RunID: runID, Role: "assistant", Content: content,
			PartsJSON: state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
				ID: callID, Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "read_file", Arguments: fmt.Sprintf(`{"file_path":%q}`, path)},
			}), content)}
	}
	toolRow := func(callID, path, body string) state.Message {
		metaJSON := `{"tool_name":"read_file","status":"completed","agent_id":"` + agentID + `","input":{"file_path":"` + path + `"}}`
		return state.Message{RunID: runID, Role: "tool", ToolStepID: callID, Content: body,
			PartsJSON: factsToolParts(callID, body, metaJSON, tool.StepEvent{
				Kind: tool.StepKindToolCompleted, ToolName: "read_file",
				Input: map[string]any{"file_path": path}, Output: map[string]any{"preview_text": body},
			})}
	}
	reasoningRow := func(text string, spent time.Duration) state.Message {
		return state.Message{RunID: runID, Role: "reasoning", Content: text,
			PartsJSON: fmt.Sprintf(`[{"text":%q,"type":"text"},{"duration_ms":%d,"type":"reasoning_timing"}]`,
				text, spent.Milliseconds())}
	}
	answerRow := func(text string) state.Message {
		return state.Message{RunID: runID, Role: "assistant", Content: text}
	}

	cases := []struct {
		name   string
		events []event.RunEvent
		rows   []state.Message
		want   []struct {
			kind     FrameKind
			content  string
			stepID   string
			duration time.Duration
		}
		once []string
	}{
		{
			name: "two-tool-calls-with-tail",
			events: []event.RunEvent{
				spawn,
				usage("usage-1", now.Add(time.Second)), budget("budget-1", now.Add(time.Second)),
				started("tool-start-readme", "call-readme", "README.md", now.Add(2*time.Second)),
				completed("tool-done-readme", "call-readme", "README.md", "1|scratch project", now.Add(2*time.Second)),
				usage("usage-2", now.Add(3*time.Second)), budget("budget-2", now.Add(3*time.Second)),
				started("tool-start-gomod", "call-gomod", "go.mod", now.Add(4*time.Second)),
				completed("tool-done-gomod", "call-gomod", "go.mod", "1|module example.com/scratch", now.Add(4*time.Second)),
				usage("usage-3", now.Add(5*time.Second)), budget("budget-3", now.Add(5*time.Second)),
				ended("final answer"),
				// The execution's last event is a budget update, not its ending:
				// the tail still closes the run, and the ending paints nothing
				// twice.
				budget("budget-4", now.Add(6*time.Second)),
			},
			rows: []state.Message{
				promptRow,
				callRow("call-readme", "README.md", ""),
				reasoningRow("thinking one", 10*time.Second),
				toolRow("call-readme", "README.md", "1|scratch project"),
				reasoningRow("thinking two", 0),
				callRow("call-gomod", "go.mod", "answer between calls"),
				toolRow("call-gomod", "go.mod", "1|module example.com/scratch"),
				reasoningRow("thinking three", 281*time.Millisecond),
				answerRow("final answer"),
			},
			want: []struct {
				kind     FrameKind
				content  string
				stepID   string
				duration time.Duration
			}{
				// The dispatching prompt opens the subagent's own view.
				{kind: FrameUser, content: "read two files"},
				{kind: FrameThinking, content: "thinking one", duration: 10 * time.Second},
				{kind: FrameTool, stepID: "call-readme"},
				{kind: FrameThinking, content: "thinking two"},
				{kind: FrameAssistant, content: "answer between calls"},
				{kind: FrameTool, stepID: "call-gomod"},
				{kind: FrameThinking, content: "thinking three", duration: 281 * time.Millisecond},
				{kind: FrameAssistant, content: "final answer"},
			},
			once: []string{"final answer", "thinking one"},
		},
		{
			name: "text-only",
			events: []event.RunEvent{
				spawn,
				usage("usage-1", now.Add(time.Second)),
				ended("just the answer"),
			},
			rows: []state.Message{
				promptRow,
				reasoningRow("pondering", 2*time.Second),
				answerRow("just the answer"),
			},
			want: []struct {
				kind     FrameKind
				content  string
				stepID   string
				duration time.Duration
			}{
				{kind: FrameUser, content: "read two files"},
				{kind: FrameThinking, content: "pondering", duration: 2 * time.Second},
				{kind: FrameAssistant, content: "just the answer"},
			},
			once: []string{"just the answer"},
		},
		{
			name: "tool-step-without-row",
			events: []event.RunEvent{
				spawn,
				started("tool-start-notes", "call-notes", "notes.md", now.Add(time.Second)),
				completed("tool-done-notes", "call-notes", "notes.md", "1|notes", now.Add(time.Second)),
				ended("the answer"),
			},
			rows: []state.Message{
				promptRow,
				reasoningRow("quick look", 2*time.Second),
				answerRow("the answer"),
			},
			want: []struct {
				kind     FrameKind
				content  string
				stepID   string
				duration time.Duration
			}{
				{kind: FrameUser, content: "read two files"},
				// The step has no row, so its card comes from the event - and
				// it must not spend a block the rows hold for something else.
				{kind: FrameTool, stepID: "call-notes"},
				{kind: FrameThinking, content: "quick look", duration: 2 * time.Second},
				{kind: FrameAssistant, content: "the answer"},
			},
			once: []string{"the answer", "quick look"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			renderer := NewRenderer(nil, nil)
			renderer.viewportMode = true
			renderer.composerSuppressed = true
			replayTimelineWithWorkers(renderer, nil, tc.events, &Reducer{}, nil,
				map[string][]state.Message{workerID: tc.rows}, testStepCards)
			vm := renderer.perAgentVM[agentID]
			if vm == nil {
				t.Fatal("replayed subagent view is empty")
			}
			require.Len(t, vm.blocks, len(tc.want), "replayed block count")
			painted := make([]string, 0, len(vm.blocks))
			for i, want := range tc.want {
				frame := vm.blocks[i].frame
				require.Equal(t, want.kind, frame.Kind, "block %d kind", i)
				if want.stepID != "" {
					require.Equal(t, want.stepID, frame.StepID, "block %d call", i)
				}
				if want.content != "" {
					require.Equal(t, want.content, strings.TrimSpace(frame.Content), "block %d content", i)
				}
				if want.duration > 0 {
					require.Equal(t, want.duration, frame.Duration, "block %d duration", i)
				}
				painted = append(painted, frame.Title, frame.Summary, frame.Content)
			}
			joined := strings.Join(painted, "\n")
			for _, text := range tc.once {
				require.Equal(t, 1, strings.Count(joined, text), "%q must be drawn exactly once", text)
			}
		})
	}
}

// A replayed worker-backed subagent view closes with the same line the live
// one draws: the run's own elapsed, the wait for its model's first output —
// which a reload can only read back from the ended event, the push-only
// first_token event never reaches it — and the wall-clock minute the run
// ended at, taken from the event's own clock rather than the moment of the
// resume. The line belongs after every block the run's transcript rebuilt:
// the tail a later event (here a budget update, the run's actual last event)
// still holds is released at the ending, ahead of the line itself.
func TestReplaySubagentWorkerBodyWorkedLineClosesTheView(t *testing.T) {
	const (
		agentID  = "task-worker-worked"
		runID    = "exec-worker-worked"
		workerID = "worker-worked"
	)
	startedAt := time.UnixMilli(1793332807170)
	endedAt := time.UnixMilli(1793332835812)

	spawn := event.NewRunEvent("spawn", runID, "session-1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
		AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Task: "read two files",
		ParentRunID: "parent-1", ParentToolCallID: "call-spawn", TaskIndex: 0, ExecutionID: runID,
		WorkerSessionID: workerID,
	}, startedAt)
	budget := func(id string, at time.Time) event.RunEvent {
		return event.NewRunEvent(id, runID, "session-1", event.CompactEventBudgetUpdated,
			event.TokenBudgetUpdatedPayload{AgentID: agentID, TokenUsage: 128, PercentLeft: 99}, at)
	}
	toolStarted := event.NewRunEvent("tool-start", runID, "session-1", event.RunEventToolStarted, event.ToolCallStartedPayload{
		Kind: event.RunEventToolStarted, StepID: "call-readme", ToolName: "read_file",
		ToolMeta: event.ToolCallMeta{ToolName: "read_file", AgentID: agentID, Status: "running",
			Input: map[string]any{"file_path": "README.md"}},
	}, startedAt.Add(2*time.Second))
	toolDone := event.NewRunEvent("tool-done", runID, "session-1", event.RunEventToolCompleted, event.ToolCallCompletedPayload{
		Kind: event.RunEventToolCompleted, StepID: "call-readme", ToolName: "read_file",
		DisplayFacts: tool.CardFactsJSON(tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "read_file",
			Input: map[string]any{"file_path": "README.md"}, Output: map[string]any{"preview_text": "1|scratch project"}}),
		ToolMeta: event.ToolCallMeta{ToolName: "read_file", AgentID: agentID, Status: "completed",
			Input: map[string]any{"file_path": "README.md"}},
	}, startedAt.Add(2*time.Second))
	ended := event.NewRunEvent("ended", runID, "session-1", event.RunEventSubagentEnded, event.SubagentEndedPayload{
		AgentID: agentID, AgentType: "general-purpose", TaskID: agentID, Status: "ok", Output: "final answer",
		ParentRunID: "parent-1", ParentToolCallID: "call-spawn", TaskIndex: 0, ExecutionID: runID,
		FirstTokenMs: 7491, FinishedAtMs: endedAt.UnixMilli(),
	}, endedAt)
	events := []event.RunEvent{
		spawn,
		toolStarted, toolDone,
		ended,
		budget("budget-tail", endedAt.Add(time.Second)),
	}

	rows := []state.Message{
		{RunID: runID, Role: "user", Content: "read two files"},
		{RunID: runID, Role: "assistant", Content: "",
			PartsJSON: state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-readme", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"README.md"}`},
			}), "")},
		{RunID: runID, Role: "reasoning", Content: "thinking one",
			PartsJSON: fmt.Sprintf(`[{"text":%q,"type":"text"},{"duration_ms":10000,"type":"reasoning_timing"}]`, "thinking one")},
		{RunID: runID, Role: "tool", ToolStepID: "call-readme", Content: "1|scratch project",
			PartsJSON: factsToolParts("call-readme", "1|scratch project",
				`{"tool_name":"read_file","status":"completed","agent_id":"`+agentID+`","input":{"file_path":"README.md"}}`,
				tool.StepEvent{Kind: tool.StepKindToolCompleted, ToolName: "read_file",
					Input: map[string]any{"file_path": "README.md"}, Output: map[string]any{"preview_text": "1|scratch project"}})},
		{RunID: runID, Role: "reasoning", Content: "thinking tail",
			PartsJSON: fmt.Sprintf(`[{"text":%q,"type":"text"},{"duration_ms":281,"type":"reasoning_timing"}]`, "thinking tail")},
		{RunID: runID, Role: "assistant", Content: "final answer"},
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithWorkers(renderer, nil, events, (&Reducer{}).WithTracker(NewTracker()), nil,
		map[string][]state.Message{workerID: rows}, testStepCards)

	vm := renderer.perAgentVM[agentID]
	if vm == nil {
		t.Fatal("replayed subagent view is empty")
	}
	wantKinds := []FrameKind{FrameUser, FrameThinking, FrameTool, FrameThinking, FrameAssistant, FrameStatus}
	if len(vm.blocks) != len(wantKinds) {
		t.Fatalf("replayed block count = %d, want the rebuilt blocks and the closing line (%d)", len(vm.blocks), len(wantKinds))
	}
	for i, want := range wantKinds {
		if got := vm.blocks[i].frame.Kind; got != want {
			t.Fatalf("block %d kind = %s, want %s", i, got, want)
		}
	}
	answer := vm.blocks[4].frame
	if strings.TrimSpace(answer.Content) != "final answer" {
		t.Fatalf("block before the closing line = %#v, want the execution's final answer", answer)
	}
	wantClosing := "Worked for 28s " + endedAt.Local().Format("15:04")
	if closing := vm.blocks[5].frame; closing.Title != wantClosing {
		t.Fatalf("closing title = %q, want %q", closing.Title, wantClosing)
	}
}

// The note-write result carries the stored path; sessions recorded before the
// tool returned one carry an empty object. Both must replay as the note body.
func TestReplayMemoryNoteUsesIndexedInputAndLiveFormatter(t *testing.T) {
	for _, body := range []string{`{}`, `{"path":"extensions/ad_hoc/notes/2026-08-16T19-12-00-user-profile.md"}`} {
		t.Run(body, func(t *testing.T) { replayMemoryNoteCase(t, body) })
	}
}

func replayMemoryNoteCase(t *testing.T, body string) {
	t.Helper()
	args := `{"filename":"user-profile.md","note":"## Durable preference\n\n- Prefer **concise** updates."}`
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-memory-note-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "memories_add_ad_hoc_note",
			Arguments: args,
		},
	}), "")
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-memory-note-1", ToolName: "memories_add_ad_hoc_note",
		Input: jsonMap(t, args), Output: map[string]any{"output": body},
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		t.Fatal(err)
	}
	toolParts := factsToolParts("call-memory-note-1", body, string(metaJSON), evt)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{Role: "tool", Content: body, PartsJSON: toolParts},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	frame := renderer.vm.blocks[0].frame
	if frame.Content != "## Durable preference\n\n- Prefer **concise** updates." {
		t.Fatalf("replay body=%q", frame.Content)
	}
	if frame.ToolMeta.Invocation != "save memory note user-profile.md" {
		t.Fatalf("replay invocation=%q", frame.ToolMeta.Invocation)
	}
	// The header names the note by its stored path, which is also the path the
	// note is read back by.
	header := ToolDisplayHeader(frame, "")
	if header != "Saved memory note extensions/ad_hoc/notes/user-profile.md" {
		t.Fatalf("replay header=%q", header)
	}
	painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 100, 20, 0, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "Durable preference") || strings.Contains(painted, "## Durable preference") ||
		strings.Contains(painted, `{}`) || strings.Contains(painted, `{"path"`) || strings.Contains(painted, "unreadable") {
		t.Fatalf("replayed memory note did not match live UX:\n%s", painted)
	}
}

// A resumed thread stores the model-facing memory payload, so replay has to run
// it back through the live formatter — otherwise the card shows the raw result
// JSON where the live session showed a Markdown result.
func TestReplayMemorySearchUsesLiveFormatter(t *testing.T) {
	args := `{"queries":["deploy"],"context_lines":3,"cursor":"0","case_sensitive":false}`
	body := `{"queries":["deploy"],"matches":[{"path":"MEMORY.md","match_line_number":8,"content":"- deploy with staging first"}],"truncated":false}`
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-memory-search-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "memories_search",
			Arguments: args,
		},
	}), "")
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-memory-search-1", ToolName: "memories_search",
		Input: jsonMap(t, args), Output: map[string]any{"output": body},
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		t.Fatal(err)
	}
	toolParts := factsToolParts("call-memory-search-1", body, string(metaJSON), evt)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{Role: "tool", Content: body, PartsJSON: toolParts},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	frame := renderer.vm.blocks[0].frame
	if strings.Contains(frame.Content, `"match_line_number"`) {
		t.Fatalf("replay body kept transport JSON: %q", frame.Content)
	}
	if header := ToolDisplayHeader(frame, ""); header != `Searched memories "deploy"` {
		t.Fatalf("replay header=%q", header)
	}
	painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 100, 20, 0, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "deploy with staging first") || strings.Contains(painted, `"queries"`) {
		t.Fatalf("replayed memory search did not match live UX:\n%s", painted)
	}
}

func TestReplayRequestPermissionsUsesLiveFormatterInsteadOfRawJSON(t *testing.T) {
	args := `{"reason":"run Go tests","scope":"session","permissions":{"file_system":{"read":["/Users/demo/go"],"write":["/Users/demo/Library/Caches/go-build"]}}}`
	body := `{"permissions":{"file_system":{"read":["/Users/demo/go"],"write":["/Users/demo/Library/Caches/go-build"]}},"scope":"session"}`
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-permissions-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "request_permissions",
			Arguments: args,
		},
	}), "")
	output := jsonMap(t, body)
	output["approval_status"] = "approved"
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-permissions-1", ToolName: "request_permissions",
		Input: jsonMap(t, args), Output: output,
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		t.Fatal(err)
	}
	toolParts := factsToolParts("call-permissions-1", body, string(metaJSON), evt)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{RowID: 2, Role: "tool", Content: body, PartsJSON: toolParts, ExecDurationMs: 50},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	frame := renderer.vm.blocks[0].frame
	if frame.Title != "request_permissions" {
		t.Fatalf("title=%q", frame.Title)
	}
	for _, want := range []string{
		"reason: run Go tests",
		"- read `/Users/demo/go`",
		"- write `/Users/demo/Library/Caches/go-build`",
		"✔ approved",
		"scope: session",
	} {
		if !strings.Contains(frame.Content, want) {
			t.Fatalf("replay body missing %q:\n%s", want, frame.Content)
		}
	}
	painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 120, 30, 0, DiffThemeDark).lines, "\n"))
	if strings.Contains(painted, `"permissions":`) || strings.Contains(painted, `"file_system":`) {
		t.Fatalf("replayed request_permissions exposed raw JSON:\n%s", painted)
	}
	if !strings.Contains(painted, "Requested permissions") || !strings.Contains(painted, "/Users/demo/go") {
		t.Fatalf("replayed request_permissions did not match live card UX:\n%s", painted)
	}
}

func TestReplayWriteAndEditUsePersistedLiveDiffBody(t *testing.T) {
	for _, tc := range []struct {
		toolName string
		verb     string
		diffBody string
	}{
		{
			toolName: "write_file",
			verb:     "Created",
			diffBody: "turn diff: `internal/demo.go` (+1/-0)\n\n```diff\n--- internal/demo.go:before\n+++ internal/demo.go:after\n@@ -0,0 +1 @@\n+new\n```",
		},
		{
			toolName: "edit_file",
			verb:     "Edited",
			diffBody: "turn diff: `internal/demo.go` (+1/-1)\n\n```diff\n--- internal/demo.go:before\n+++ internal/demo.go:after\n@@ -1 +1 @@\n-old\n+new\n```",
		},
	} {
		t.Run(tc.toolName, func(t *testing.T) {
			args := `{"file_path":"internal/demo.go","content":"package demo"}`
			if tc.toolName == "edit_file" {
				args = `{"file_path":"internal/demo.go","old_string":"old","new_string":"new"}`
			}
			assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
				ID:   "call-write",
				Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{
					Name:      tc.toolName,
					Arguments: args,
				},
			}), "")
			metaJSON, err := json.Marshal(tool.ToolMeta{
				ToolName: tc.toolName,
				Status:   "completed",
				Input:    map[string]any{"file_path": "internal/demo.go"},
			})
			if err != nil {
				t.Fatal(err)
			}
			diff := tool.FileDiff{Path: "internal/demo.go", Added: 1, Deleted: 0,
				UnifiedDiff: "--- internal/demo.go:before\n+++ internal/demo.go:after\n@@ -0,0 +1 @@\n+new"}
			if tc.toolName == "edit_file" {
				diff = tool.FileDiff{Path: "internal/demo.go", Added: 1, Deleted: 1,
					UnifiedDiff: "--- internal/demo.go:before\n+++ internal/demo.go:after\n@@ -1 +1 @@\n-old\n+new"}
			}
			writeEvt := tool.StepEvent{
				Kind: tool.StepKindToolCompleted, ToolName: tc.toolName,
				Input: map[string]any{"file_path": "internal/demo.go"},
				Output: map[string]any{"turn_diff": map[string]any{
					"path": diff.Path, "added": diff.Added, "deleted": diff.Deleted, "unified_diff": diff.UnifiedDiff,
				}},
			}
			toolResult := llm.ToolResultMessage("call-write", llm.Text("ok"))
			toolResult.ToolDisplay = &llm.ToolDisplayState{
				ToolMetaJSON: string(metaJSON),
				FactsJSON:    string(tool.CardFactsJSON(writeEvt)),
			}
			toolParts := state.MessagePartsJSON(toolResult, "ok")

			renderer := NewRenderer(nil, nil)
			renderer.EnableViewportMode()
			t.Cleanup(renderer.DisableViewportMode)
			replayTurnsToRenderer(renderer, []state.Message{
				{Role: "assistant", PartsJSON: assistantParts},
				{Role: "tool", Content: "ok", PartsJSON: toolParts, ExecDurationMs: 50},
			})

			if len(renderer.vm.blocks) != 1 {
				t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
			}
			frame := renderer.vm.blocks[0].frame
			if frame.Content != tc.diffBody {
				t.Fatalf("replay content=%q want persisted live diff %q", frame.Content, tc.diffBody)
			}
			painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 120, 30, 0, DiffThemeDark).lines, "\n"))
			if !strings.Contains(painted, tc.verb+" internal/demo.go") || !strings.Contains(painted, "Added 1 line") || !strings.Contains(painted, "new") {
				t.Fatalf("replayed write tool did not preserve live diff UX:\n%s", painted)
			}
			if strings.Contains(painted, "└ ok") {
				t.Fatalf("replayed write tool fell back to model-facing result:\n%s", painted)
			}
		})
	}
}

func TestTranscriptLooksLikeUserShellRecordDoesNotCaptureAgentShellToolResult(t *testing.T) {
	meta := tool.ToolMeta{ToolName: "shell"}
	if transcriptLooksLikeUserShellRecord(state.Message{Role: "tool", Content: `{"stdout":"agent output"}`}, meta) {
		t.Fatal("agent shell tool result must use normal tool replay formatting")
	}
	if !transcriptLooksLikeUserShellRecord(state.Message{Role: "user", Content: "<user_shell_command>\n<result>\nuser output\n</result>\n</user_shell_command>"}, meta) {
		t.Fatal("user-initiated shell history must retain its dedicated replay path")
	}
}

func TestReplayTurnsToRendererUnknownToolUsesInvocationWithoutSummarySuffix(t *testing.T) {
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-legacy-1", ToolName: "legacy_tool",
		Input:  map[string]any{"path": "/repo/demo"},
		Output: map[string]any{"output": "legacy result line 1\nlegacy result line 2\nlegacy result line 3\nlegacy result line 4"},
	}
	toolMetaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		t.Fatalf("marshal tool meta: %v", err)
	}
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-legacy-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "legacy_tool",
			Arguments: `{"path":"/repo/demo"}`,
		},
	}), "")
	toolBody := "legacy result line 1\nlegacy result line 2\nlegacy result line 3\nlegacy result line 4"
	toolParts := factsToolParts("call-legacy-1", toolBody, string(toolMetaJSON), evt)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{
			Role:         "tool",
			Content:      toolBody,
			PartsJSON:    toolParts,
			ToolMetaJSON: string(toolMetaJSON),
		},
	})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	frame := renderer.vm.blocks[0].frame
	header := ToolDisplayHeader(frame, "")
	if header != "Called legacy_tool" {
		t.Fatalf("header=%q", header)
	}
	if strings.Contains(header, "legacy result") {
		t.Fatalf("header leaked body text: %q", header)
	}
	painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 80, 20, 0, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "Called legacy_tool") {
		t.Fatalf("viewport missing the unknown tool's named head:\n%s", painted)
	}
	if strings.Contains(painted, `{"path"`) {
		t.Fatalf("viewport leaked the call's argument JSON:\n%s", painted)
	}
}

func TestResumeReplayUsesSameDeduplicatedToolHeader(t *testing.T) {
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-read-1", ToolName: "read_file",
		Input: map[string]any{
			"file_path": "/repo/hello.go",
			"offset":    float64(20),
			"limit":     float64(50),
		},
		Output: map[string]any{"preview_text": "1|package main\n2|func main() {}"},
	}
	toolMetaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		t.Fatalf("marshal tool meta: %v", err)
	}
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-read-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "read_file",
			Arguments: `{"file_path":"/repo/hello.go"}`,
		},
	}), "")
	toolBody := "1|package main\n2|func main() {}"
	toolParts := factsToolParts("call-read-1", toolBody, string(toolMetaJSON), evt)

	session := &fakeSession{transcriptTurns: []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{
			Role:             "tool",
			Content:          toolBody,
			PartsJSON:        toolParts,
			ToolMetaJSON:     string(toolMetaJSON),
			ExecStartedAtMs:  1780308000000,
			ExecFinishedAtMs: 1780308000500,
			ExecDurationMs:   500,
		},
		{Role: "assistant", Content: "The file defines a main function."},
	}}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	ctrl := newCommandController(session, renderer, &stubSelector{}, nil, "")
	ctrl.printSessionResumeContext("s1")

	if len(renderer.vm.blocks) < 2 {
		t.Fatal("expected replayed blocks")
	}
	var toolFrame Frame
	found := false
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameTool {
			toolFrame = block.frame
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected replayed tool frame, blocks=%#v", renderer.vm.blocks)
	}
	header := ToolDisplayHeader(toolFrame, "")
	if header != "Read /repo/hello.go lines 21-70 0.5s" {
		t.Fatalf("header=%q", header)
	}
	if got := renderer.vm.blocks[len(renderer.vm.blocks)-1].frame; got.Kind != FrameStatus || got.Title != "resumed" {
		t.Fatalf("expected trailing resumed status, got %#v", got)
	}
	var toolIndex, assistantIndex, resumedIndex = -1, -1, -1
	for i, block := range renderer.vm.blocks {
		switch {
		case block.frame.Kind == FrameTool:
			toolIndex = i
		case block.frame.Kind == FrameAssistant && strings.Contains(block.frame.Content, "main function"):
			assistantIndex = i
		case block.frame.Kind == FrameStatus && block.frame.Title == "resumed":
			resumedIndex = i
		}
	}
	if toolIndex < 0 || assistantIndex < 0 || resumedIndex < 0 || !(toolIndex < assistantIndex && assistantIndex < resumedIndex) {
		t.Fatalf("expected tool and trailing assistant before resumed status; indexes tool=%d assistant=%d resumed=%d, blocks=%#v", toolIndex, assistantIndex, resumedIndex, renderer.vm.blocks)
	}
}

// A completed session_todo call replays as the plan card it emitted — the same
// card the live run drew — and never as the ordinary tool card the live hook
// suppresses (event.ToolStepRendersAsPlan).
func TestReplayTimelineRendersPlanCardForSessionTodoRow(t *testing.T) {
	require := require.New(t)
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-todo-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "session_todo",
			Arguments: `{"action":"set","items":[{"id":"T1","content":"step one","status":"completed"}]}`,
		},
	}), "")
	body := `{"output":"{\"items\":[{\"id\":\"T1\",\"content\":\"step one\",\"status\":\"completed\"}]}"}` + "\n"
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-todo-1", ToolName: "session_todo",
		Input: jsonMap(t, `{"action":"set","items":[{"id":"T1","content":"step one","status":"completed"}]}`),
		Output: map[string]any{
			"title": "Updated Plan",
			"items": []any{map[string]any{"id": "T1", "content": "step one", "status": "completed"}},
		},
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	require.NoError(err)
	toolParts := factsToolParts("call-todo-1", body, string(metaJSON), evt)
	planUpdates := []replayPlanUpdate{{RunID: "run-1", Payload: event.PlanUpdatedPayload{
		Title: "Updated Plan",
		Items: []event.PlanUpdateItem{{ID: "T1", Content: "step one", Status: "completed"}},
	}}}

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, []state.Message{
		{RowID: 1, RunID: "run-1", Role: "assistant", PartsJSON: assistantParts},
		{RowID: 2, RunID: "run-1", Role: "tool", Content: body, PartsJSON: toolParts, ToolMetaJSON: string(metaJSON)},
	}, nil, reducer, planUpdates, testStepCards)
	flushReplayReducer(renderer, reducer)

	var plan *Frame
	for i := range renderer.vm.blocks {
		frame := renderer.vm.blocks[i].frame
		if frame.Kind == FrameTool {
			t.Fatalf("session_todo row replayed as ordinary tool card: title=%q", frame.Title)
		}
		if frame.Kind == FramePlan {
			plan = &frame
		}
	}
	require.NotNil(plan, "plan card missing from replay")
	require.Equal("Updated Plan", plan.Title)
	require.Contains(plan.Content, "step one")
}

// A failed session_todo call keeps its own card, exactly as the live hook
// keeps it: a failure has no plan card to be represented by.
func TestReplayTimelineKeepsFailedSessionTodoCard(t *testing.T) {
	require := require.New(t)
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-todo-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "session_todo",
			Arguments: `{"action":"set","items":[{"id":"T1","content":"step one","status":"pending"}]}`,
		},
	}), "")
	body := "disk full"
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-todo-1", ToolName: "session_todo",
		Input: jsonMap(t, `{"action":"set","items":[{"id":"T1","content":"step one","status":"pending"}]}`),
		Error: "disk full",
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	require.NoError(err)
	toolParts := factsToolParts("call-todo-1", body, string(metaJSON), evt)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{Role: "tool", Content: body, PartsJSON: toolParts, ToolMetaJSON: string(metaJSON)},
	}, nil, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	var toolCard *Frame
	for i := range renderer.vm.blocks {
		frame := renderer.vm.blocks[i].frame
		if frame.Kind == FrameTool {
			toolCard = &frame
		}
		if frame.Kind == FramePlan {
			t.Fatal("failed session_todo call must not render a plan card")
		}
	}
	require.NotNil(toolCard, "failed session_todo card missing from replay")
}

// A session recorded before its event log (or migrated into one) has no plan
// event to pair with, so the transcript row stays the only record of the call
// and keeps its ordinary card.
func TestReplayTimelineKeepsSessionTodoCardWithoutPlanEvent(t *testing.T) {
	require := require.New(t)
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-todo-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "session_todo",
			Arguments: `{"action":"set","items":[{"id":"T1","content":"step one","status":"completed"}]}`,
		},
	}), "")
	body := `{"output":"{\"items\":[]}"}`
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-todo-1", ToolName: "session_todo",
		Input:  jsonMap(t, `{"action":"set","items":[{"id":"T1","content":"step one","status":"completed"}]}`),
		Output: map[string]any{"items": []any{}},
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	require.NoError(err)
	toolParts := factsToolParts("call-todo-1", body, string(metaJSON), evt)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, []state.Message{
		{Role: "assistant", PartsJSON: assistantParts},
		{Role: "tool", Content: body, PartsJSON: toolParts, ToolMetaJSON: string(metaJSON)},
	}, nil, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	var toolCard *Frame
	for i := range renderer.vm.blocks {
		frame := renderer.vm.blocks[i].frame
		if frame.Kind == FrameTool {
			toolCard = &frame
		}
	}
	require.NotNil(toolCard, "session_todo card missing from replay without its plan event")
}

// A subagent's worker transcript carries the raw session_todo row its call
// wrote; live showed only the plan card (the hook suppressed the tool card,
// event.ToolStepRendersAsPlan). Replay must draw that plan card from the
// subagent's plan_updated event and leave the raw todo row out, so the view
// rebuilt from the worker transcript matches the one rebuilt from events.
func TestReplaySubagentWorkerTranscriptYieldsSessionTodoToPlanEvent(t *testing.T) {
	require := require.New(t)
	now := time.Unix(100, 0)
	agentID := "task-worker-plan"
	runID := "exec-worker-plan"
	todoArgs := `{"action":"set","items":[{"id":"T1","content":"child step","status":"in_progress"}]}`
	todoEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-todo-1", ToolName: "session_todo",
		Input:  jsonMap(t, todoArgs),
		Output: map[string]any{"output": `{"items":[{"id":"T1","content":"child step","status":"in_progress"}]}`},
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(todoEvt))
	require.NoError(err)
	body := `{"output":"{\"items\":[{\"id\":\"T1\",\"content\":\"child step\",\"status\":\"in_progress\"}]}"}`
	events := []event.RunEvent{
		event.NewRunEvent("spawn", runID, "session-1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Task: "plan it",
			ParentRunID: "parent-1", ParentToolCallID: "fanout-1", TaskIndex: 0, ExecutionID: runID,
			WorkerSessionID: "worker-plan",
		}, now),
		event.NewRunEvent("plan", runID, "session-1", event.RunEventPlanUpdated, event.PlanUpdatedPayload{
			Title: "Updated Plan", AgentID: agentID,
			Items: []event.PlanUpdateItem{{ID: "T1", Content: "child step", Status: "in_progress"}},
		}, now.Add(time.Second)),
		event.NewRunEvent("answer", runID, "session-1", event.RunEventAssistantDelta, event.AssistantDeltaPayload{
			AgentID: agentID, Text: "all checks passed",
		}, now.Add(2*time.Second)),
		event.NewRunEvent("ended", runID, "session-1", event.RunEventSubagentEnded, event.SubagentEndedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok",
			ParentRunID: "parent-1", ParentToolCallID: "fanout-1", TaskIndex: 0, ExecutionID: runID,
		}, now.Add(3*time.Second)),
	}
	workerRows := []state.Message{
		{RunID: runID, Role: "user", Content: "plan it"},
		{RunID: runID, Role: "assistant", PartsJSON: state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
			ID: "call-todo-1", Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "session_todo", Arguments: todoArgs},
		}), "")},
		{RunID: runID, Role: "tool", ToolStepID: "call-todo-1", Content: body,
			PartsJSON: factsToolParts("call-todo-1", body, string(metaJSON), todoEvt)},
		{RunID: runID, Role: "assistant", Content: "all checks passed"},
	}
	replay := func(workerTranscripts map[string][]state.Message) []string {
		renderer := NewRenderer(nil, nil)
		renderer.viewportMode = true
		renderer.composerSuppressed = true
		replayTimelineWithWorkers(renderer, nil, events, &Reducer{}, nil, workerTranscripts, testStepCards)
		vm := renderer.perAgentVM[agentID]
		if vm == nil {
			t.Fatal("replayed subagent view is empty")
		}
		out := make([]string, 0, len(vm.blocks))
		for _, block := range vm.blocks {
			out = append(out, strings.Join([]string{
				string(block.frame.Kind), block.frame.Title, block.frame.Summary, block.frame.Content,
			}, "|"))
		}
		return out
	}
	fromWorker := replay(map[string][]state.Message{"worker-plan": workerRows})
	fromEvents := replay(nil)
	joined := strings.Join(fromWorker, "\n")
	require.Contains(joined, "plan|Updated Plan|", "subagent plan card missing from worker replay")
	require.NotContains(joined, "tool|session_todo|", "raw session_todo card live suppressed survived in worker replay")
	require.Equal(fromEvents, fromWorker, "worker-transcript replay must match the event replay")
}

// A session that carries migrated (or other no-run) session_todo rows before
// the conversation's own runs must not let those rows consume the plan
// updates of a later run. Each run's plan card pairs only with that run's
// session_todo row; the migrated row keeps its own card.
func TestReplayTimelinePairsPlanCardsWithTheirOwnRun(t *testing.T) {
	require := require.New(t)
	oldArgs := `{"action":"set","items":[{"id":"M1","content":"old work","status":"completed"}]}`
	oldBody := `{"output":"{\"items\":[{\"id\":\"M1\",\"content\":\"old work\",\"status\":\"completed\"}]}"}`
	oldEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-old", ToolName: "session_todo",
		Input:  jsonMap(t, oldArgs),
		Output: map[string]any{"output": `{"items":[{"id":"M1","content":"old work","status":"completed"}]}`},
	}
	oldMeta, err := json.Marshal(tool.BuildToolMeta(oldEvt))
	require.NoError(err)
	oldParts := factsToolParts("call-old", oldBody, string(oldMeta), oldEvt)

	newArgs := `{"action":"set","items":[{"id":"T1","content":"new work","status":"completed"}]}`
	newBody := `{"output":"{\"items\":[{\"id\":\"T1\",\"content\":\"new work\",\"status\":\"completed\"}]}"}`
	newEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-new", ToolName: "session_todo",
		Input:  jsonMap(t, newArgs),
		Output: map[string]any{"output": `{"items":[{"id":"T1","content":"new work","status":"completed"}]}`},
	}
	newMeta, err := json.Marshal(tool.BuildToolMeta(newEvt))
	require.NoError(err)
	newParts := factsToolParts("call-new", newBody, string(newMeta), newEvt)

	assistantParts := func(callID, args string) string {
		return state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
			ID: callID, Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "session_todo", Arguments: args},
		}), "")
	}
	events := []event.RunEvent{
		event.NewRunEvent("e-plan", "run-1", "s1", event.RunEventPlanUpdated, event.PlanUpdatedPayload{
			Title:     "Updated Plan",
			Items:     []event.PlanUpdateItem{{ID: "T1", Content: "new work", Status: "completed"}},
			Completed: 1, Total: 1,
		}, time.Unix(102, 0).UTC()),
	}
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "old migrated history", CreatedAt: 99},
		{RowID: 2, Role: "assistant", PartsJSON: assistantParts("call-old", oldArgs), CreatedAt: 99},
		{RowID: 3, Role: "tool", ToolStepID: "call-old", Content: oldBody, PartsJSON: oldParts, ToolMetaJSON: string(oldMeta), CreatedAt: 99},
		{RowID: 4, Role: "user", Content: "new work", CreatedAt: 100},
		{RowID: 5, RunID: "run-1", Role: "assistant", PartsJSON: assistantParts("call-new", newArgs), CreatedAt: 101},
		{RowID: 6, RunID: "run-1", Role: "tool", ToolStepID: "call-new", Content: newBody, PartsJSON: newParts, ToolMetaJSON: string(newMeta), CreatedAt: 102},
	}

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, replayPlanUpdatesFromEvents(events), testStepCards)
	flushReplayReducer(renderer, reducer)

	var plan, oldTool *Frame
	var oldToolIdx, planIdx int
	for i := range renderer.vm.blocks {
		frame := renderer.vm.blocks[i].frame
		switch {
		case frame.Kind == FramePlan:
			plan = &frame
			planIdx = i
		case frame.Kind == FrameTool && strings.EqualFold(frame.Title, "session_todo"):
			oldTool = &frame
			oldToolIdx = i
		}
	}
	require.NotNil(plan, "the run's session_todo row did not replay as its plan card")
	require.Contains(plan.Content, "new work")
	require.NotNil(oldTool, "the migrated session_todo row lost its own card")
	require.NotContains(oldTool.Content, "new work", "the migrated row consumed another run's plan update")
	require.Less(oldToolIdx, planIdx, "the plan card must replay at its own run's row, after the migrated row")
}

// A subagent's plan update replays from its persisted event into that
// subagent's own view, the same routing the live delivery used.
func TestReplayTimelineRoutesSubagentPlanEventIntoItsView(t *testing.T) {
	require := require.New(t)
	planPayload, err := json.Marshal(event.PlanUpdatedPayload{
		Title:   "Updated Plan",
		AgentID: "worker-1",
		Items:   []event.PlanUpdateItem{{ID: "T1", Content: "child step", Status: "in_progress"}},
	})
	require.NoError(err)
	events := []event.RunEvent{
		event.NewRunEvent("evt-1", "run-child-1", "sess-1", event.RunEventPlanUpdated, planPayload, time.Now()),
	}

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, nil, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	// A subagent's plan frame is retained in that subagent's own view, never
	// in the conversation transcript.
	var plan *Frame
	if vm := renderer.perAgentVM["worker-1"]; vm != nil {
		for i := range vm.blocks {
			frame := vm.blocks[i].frame
			if frame.Kind == FramePlan {
				plan = &frame
			}
		}
	}
	require.NotNil(plan, "subagent plan card missing from its own replayed view")
	require.Equal("worker-1", plan.AgentID)
	require.Contains(plan.Content, "child step")
	for i := range renderer.vm.blocks {
		require.NotEqual(FramePlan, renderer.vm.blocks[i].frame.Kind, "subagent plan card leaked into the conversation")
	}
}

// Phase 3a redesign: surface errors from the session store via PrintError so
// the user sees the failure instead of an empty card.

// The helpers below were production functions that only the tests ever
// called: each is a thin composition of live code. They live here so the
// production files carry no unused code while the tests keep exercising
// the live functions underneath.

// replayTurnsToRenderer feeds each Turn through a fresh Reducer (no Tracker,
// to keep counters clean for the live session that follows) and renders the
// resulting Frames. Frames are rendered through the same path as the live
// session, so replay reproduces the main session's retained blocks exactly.
//
// A tool call is persisted as two rows: an assistant row carrying the tool_calls
// part (tool name + arguments) and a tool-role row carrying the output text plus
// a tool_call_id back-reference. Neither row alone names the tool from the tool
// row's perspective, so a pre-scan indexes every stored tool_call by id (see
// buildToolCallIndex). Each tool-role row is then rendered as one FrameTool whose
// name, invocation, and summary are reconstructed from the indexed call through
// the same agentnotify labeling the live path uses — no content parsing.
func replayTurnsToRenderer(renderer *Renderer, turns []state.Message) {
	if renderer == nil {
		return
	}
	// Batch the repaint: replay feeds every turn through RenderFrame, which
	// otherwise repaints the whole retained viewport on each append (O(n^2)
	// over thousands of turns, freezing the TUI). Suppressing per-frame paints
	// and repainting once at the end makes replay O(n).
	renderer.BeginBatch()
	defer renderer.EndBatch()
	reducer := &Reducer{}
	replayTurnsWithReducer(renderer, turns, reducer)
	flushReplayReducer(renderer, reducer)
}

func replayTurnsWithReducer(renderer *Renderer, turns []state.Message, reducer *Reducer) {
	if renderer == nil || reducer == nil {
		return
	}
	callIndex, _ := buildToolCallIndex(turns)
	subagentCalls := turn.SubagentCallsInTranscript(turns)
	for _, turn := range turns {
		replayTurnWithReducer(renderer, reducer, turn, callIndex, subagentCalls, nil, testStepCards)
	}
}

// replaySubagentRunEvents projects the durable child event stream through the
// same reducer messages as live delivery. Primary transcript rows were already
// rendered above, so only child-owned events are consumed here.
func replaySubagentRunEvents(renderer *Renderer, events []event.RunEvent) int {
	if renderer == nil || len(events) == 0 {
		return 0
	}
	renderer.BeginBatch()
	defer renderer.EndBatch()
	reducer := &Reducer{}
	count := replaySubagentRunEventsWithReducer(renderer, events, reducer)
	flushReplayReducer(renderer, reducer)
	return count
}

func replaySubagentRunEventsWithReducer(renderer *Renderer, events []event.RunEvent, reducer *Reducer) int {
	if renderer == nil || reducer == nil || len(events) == 0 {
		return 0
	}
	count := 0
	for _, evt := range events {
		msg, ok := replaySubagentRunEventMessage(evt, testStepCards)
		if !ok {
			continue
		}
		count++
		result := reducer.Reduce(msg)
		for _, frame := range result.Frames {
			if frame.Kind == FrameThinking && !frame.Final {
				continue
			}
			renderer.RenderFrame(frame)
		}
	}
	return count
}

func classifyStreamCommand(cmd turn.Command) StreamCommandAction {
	name := strings.ToLower(strings.TrimSpace(cmd.Name))
	switch name {
	case "exit":
		return StreamActionTerminalControl
	case "model", "permissions", "skills", "resume", "agent", "subagents", "connect", "sandbox":
		return StreamActionNativeUI
	default:
		return StreamActionRuntimeDispatch
	}
}

func TestPublicCommandsHaveExpectedStreamAction(t *testing.T) {
	seen := map[StreamCommandAction]int{}
	for _, cmd := range turn.All() {
		if cmd.Visibility != turn.VisibilityPublic {
			continue
		}
		if !cmd.AllowedOn(turn.SurfaceTUI) {
			continue
		}
		action := classifyStreamCommand(cmd)
		seen[action]++
	}
	if seen[StreamActionTerminalControl] == 0 {
		t.Fatal("missing terminal control commands in stream matrix")
	}
	if seen[StreamActionNativeUI] == 0 {
		t.Fatal("missing native ui commands in stream matrix")
	}
	if seen[StreamActionRuntimeDispatch] == 0 {
		t.Fatal("missing runtime dispatch commands in stream matrix")
	}
}

// replayedTimelineOrder renders a resume timeline and returns one line per
// painted block, in the order the user would scroll through them.
func replayedTimelineOrder(t *testing.T, turns []state.Message, events []event.RunEvent) []string {
	t.Helper()
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)
	out := make([]string, 0, len(renderer.vm.blocks))
	for _, block := range renderer.vm.blocks {
		parts := make([]string, 0, 3)
		for _, part := range []string{block.frame.Title, block.frame.Summary, block.frame.Content} {
			if part = strings.TrimSpace(stripANSI(part)); part != "" {
				parts = append(parts, part)
			}
		}
		out = append(out, strings.Join(parts, " "))
	}
	return out
}

// A run writes every row it produced when it ends, so a whole turn - the user
// message included, once a steer or a follow-up lands inside the same second -
// carries one second-precision created_at. Ordering the replay by that stamp
// hoisted every user row of the block above the answers they had followed,
// which is what a resumed session showed as a wall of repeated questions.
func TestReplayTimelineKeepsStoredOrderWhenAWholeTurnSharesOneTimestamp(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "first question", CreatedAt: 100},
		{RowID: 2, Role: "assistant", Content: "first answer", CreatedAt: 200},
		{RowID: 3, Role: "user", Content: "second question", CreatedAt: 200},
		{RowID: 4, Role: "assistant", Content: "second answer", CreatedAt: 200},
	}
	got := replayedTimelineOrder(t, turns, nil)
	want := []string{"you first question", "first answer", "you second question", "second answer"}
	if len(got) != len(want) {
		t.Fatalf("blocks=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("replay order=%v want %v", got, want)
		}
	}
}

// A subagent's events are stamped while its parent run is still executing, so
// they always predate the rows that run later flushes. Ordering the merged
// stream by time therefore painted every child card before the tool call that
// dispatched it - and before the user message that asked for it. The spawn
// records the parent call, and that call is a row of this transcript, so the
// card belongs directly after it.
func TestReplayTimelineAnchorsSubagentCardsToTheCallThatSpawnedThem(t *testing.T) {
	callParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID: "fanout-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "spawn_subagent", Arguments: `{"agent_type":"explore"}`},
	}), "")
	body := `{"agent_id":"child"}`
	fanoutEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "fanout-1", ToolName: "spawn_subagent",
		Input: jsonMap(t, `{"agent_type":"explore"}`), Output: jsonMap(t, body),
	}
	fanoutMeta, err := json.Marshal(tool.BuildToolMeta(fanoutEvt))
	require.NoError(t, err)
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "run the fanout", CreatedAt: 100},
		{RowID: 2, Role: "assistant", PartsJSON: callParts, CreatedAt: 300},
		{RowID: 3, Role: "tool", Content: body, ToolStepID: "fanout-1", CreatedAt: 300,
			PartsJSON: factsToolParts("fanout-1", body, string(fanoutMeta), fanoutEvt), ToolMetaJSON: string(fanoutMeta)},
		{RowID: 4, Role: "assistant", Content: "all done", CreatedAt: 300},
	}
	spawnedAt := time.Unix(200, 0)
	events := []event.RunEvent{
		event.NewRunEvent("spawned", "exec-1", "sess", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: "agent-1", AgentType: "explore", TaskID: "agent-1", Title: "look around",
			ParentRunID: "parent-1", ParentToolCallID: "fanout-1", ExecutionID: "exec-1",
		}, spawnedAt),
		event.NewRunEvent("ended", "exec-1", "sess", event.RunEventSubagentEnded, event.SubagentEndedPayload{
			AgentID: "agent-1", AgentType: "explore", TaskID: "agent-1", Status: "ok",
			ParentRunID: "parent-1", ParentToolCallID: "fanout-1", ExecutionID: "exec-1",
		}, spawnedAt.Add(time.Second)),
	}
	events[0].Sequence = 1
	events[1].Sequence = 2
	got := replayedTimelineOrder(t, turns, events)
	want := []string{
		"you run the fanout",
		"spawn_subagent Called spawn_subagent output:\n\n```json\n{\n  \"agent_id\": \"child\"\n}\n```",
		// One card for the one execution: opened by the spawn, closed by the
		// end, both anchored after the call that dispatched it.
		"Ran 1 explore task ✓ look around",
		"all done",
	}
	if len(got) != len(want) {
		t.Fatalf("blocks=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("replay order=%v want %v", got, want)
		}
	}
}

// A plan review's own events carry the approval action they answer but no tool
// step of their own, so without an anchor they fall back to the clock and land
// wherever their timestamp happens to sort — after the approval that produced
// them. The card belongs to that approval's exchange, so replay anchors it to
// the call the action names and its sequence puts it between the two lines.
func TestReplayTimelinePutsThePlanReviewCardBetweenTheApprovalLines(t *testing.T) {
	callArgs := `{"plan":"do the thing"}`
	body := `{"plan":"do the thing"}`
	exitEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-exit", ToolName: "exit_plan_mode",
		Input:  jsonMap(t, callArgs),
		Output: map[string]any{"output": `{"mode":"agent","message":"Exited plan mode."}`},
	}
	exitMeta, err := json.Marshal(tool.BuildToolMeta(exitEvt))
	require.NoError(t, err)
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "plan the work", CreatedAt: 100},
		{RowID: 2, Role: "assistant", CreatedAt: 300,
			PartsJSON: state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-exit", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: callArgs},
			}), "")},
		{RowID: 3, Role: "tool", Content: body, ToolStepID: "call-exit", CreatedAt: 300,
			PartsJSON: factsToolParts("call-exit", body, string(exitMeta), exitEvt), ToolMetaJSON: string(exitMeta)},
		{RowID: 4, Role: "assistant", Content: "all done", CreatedAt: 300},
	}
	at := time.Unix(400, 0).UTC()
	events := []event.RunEvent{
		event.NewRunEvent("approval-requested:act-1", "run-1", "s1", event.RunEventApprovalReq,
			event.ApprovalRequestedPayload{ActionID: "act-1", ActionKind: "exit_plan_mode", ToolStepID: "call-exit"}, at),
		event.NewRunEvent("approval-resolved:act-1:review_requested", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-1", ActionKind: "exit_plan_mode", Decision: "review_requested", ToolStepID: "call-exit",
				Confirmation: "✔ You asked zhipuai/glm-5.3-flash to review the plan",
			}, at),
		event.NewRunEvent("plan-review-started", "run-1", "s1", event.RunEventPlanReviewStarted,
			event.PlanReviewStartedPayload{
				ActionID: "act-1", ReviewID: "plan-review:rv-1", Provider: "zhipuai", Model: "glm-5.3-flash",
			}, at),
		event.NewRunEvent("plan-reviewed", "run-1", "s1", event.RunEventPlanReviewed,
			event.PlanReviewedPayload{
				ActionID: "act-1", ReviewID: "plan-review:rv-1", Provider: "zhipuai", Model: "glm-5.3-flash",
				Outcome: "done",
			}, at),
		event.NewRunEvent("approval-resolved:act-1:approved", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-1", ActionKind: "exit_plan_mode", Decision: "approved", ToolStepID: "call-exit",
				Confirmation: "✔ You approved forebrain to exit plan mode",
			}, at),
	}
	for i := range events {
		events[i].Sequence = int64(i + 1)
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, events, &Reducer{}, nil, testStepCards)

	asked, card, approved, tool := -1, -1, -1, -1
	seq := make([]string, 0, len(renderer.vm.blocks))
	for i, block := range renderer.vm.blocks {
		f := block.frame
		switch {
		case f.Kind == FrameFanout:
			card = i
			seq = append(seq, "card:"+f.StepID)
			if f.Summary != "Ran 1 plan-reviewer task" {
				t.Fatalf("card summary = %q, want Ran 1 plan-reviewer task", f.Summary)
			}
		case f.Kind == FrameTool && f.Title == "exit_plan_mode":
			tool = i
			seq = append(seq, "exit plan mode")
		case f.Kind == FrameStatus && strings.Contains(f.Content, "You asked"):
			asked = i
			seq = append(seq, "asked")
		case f.Kind == FrameStatus && strings.Contains(f.Content, "You approved"):
			approved = i
			seq = append(seq, "approved")
		}
	}
	if asked < 0 || card < 0 || approved < 0 || tool < 0 {
		t.Fatalf("replay lost a record: asked=%d card=%d approved=%d tool=%d %v", asked, card, approved, tool, seq)
	}
	if !(asked < card && card < approved && approved < tool) {
		t.Fatalf("the card must replay between the approval's two confirmation lines, above the call it names: %v", seq)
	}
}

// ---- canceled gates and their confirmation lines belong in the replay ----

// assistantToolCallRow builds the transcript row shape a gate leaves behind: the
// assistant message that issued a tool call, with no tool row to answer it.
func assistantToolCallRow(text, callID, toolName, args string) state.Message {
	return state.Message{
		Role: "assistant", Content: text,
		PartsJSON: state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
			ID: callID, Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: toolName, Arguments: args},
		}), text),
		CreatedAt: 100,
	}
}

// A gate that was canceled leaves an assistant row with a tool call and no
// tool row. Live painted no card for that call — the gate's wait lives
// entirely in its approval prompt, and the walk-away left only the
// confirmation line — so replay paints the same: the decision line alone, no
// tool card for an exit that never happened.
func TestReplayDrawsNoCardForCanceledExitGate(t *testing.T) {
	callArgs := `{"plan":"do the thing"}`
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "plan the work", CreatedAt: 99},
		assistantToolCallRow("here is the plan", "call-exit", "exit_plan_mode", callArgs),
	}
	events := []event.RunEvent{
		event.NewRunEvent("approval-requested:act-1", "run-1", "s1", event.RunEventApprovalReq,
			event.ApprovalRequestedPayload{ActionID: "act-1", ActionKind: "exit_plan_mode", ToolStepID: "call-exit"},
			time.Unix(101, 0).UTC()),
		event.NewRunEvent("approval-resolved:act-1:cancelled", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-1", ActionKind: "exit_plan_mode", Decision: "cancelled", ToolStepID: "call-exit",
				Confirmation: "✗ You canceled forebrain's request to exit plan mode",
			}, time.Unix(102, 0).UTC()),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	// The gate record paints nothing of its own, and the call draws no card:
	// only the decision counts as a replayed record here.
	if got := replayTimelineWithReducer(renderer, turns, events, &Reducer{}, nil, testStepCards); got != 1 {
		t.Fatalf("replayed records = %d, want the decision alone", got)
	}

	decisions := 0
	for _, block := range renderer.vm.blocks {
		switch {
		case block.frame.Kind == FrameTool:
			t.Fatalf("a canceled gate replayed a card live never drew: %#v", block.frame)
		case block.frame.Kind == FrameStatus && strings.Contains(block.frame.Content, "You canceled"):
			decisions++
			if block.frame.MaxDisplayLines != approvalConfirmationMaxLines {
				t.Fatalf("replayed confirmation lost its line cap: %#v", block.frame)
			}
			if block.frame.AgentID != "" {
				t.Fatalf("a conversation confirmation must not claim an agent: %#v", block.frame)
			}
		}
	}
	if decisions != 1 {
		t.Fatalf("replay lost the cancellation confirmation: %#v", renderer.vm.blocks)
	}
}

// toolRowWithDisplay appends the facts-only tool_display part a settled gate
// row carries onto an otherwise plain tool row. A legacy drop-key content maps
// to the same hidden reason facts the live writers now store.
func toolRowWithDisplay(rowID int64, callID, content, metaJSON string) state.Message {
	var meta tool.ToolMeta
	_ = json.Unmarshal([]byte(metaJSON), &meta)
	toolName := strings.TrimSpace(meta.ToolName)
	var facts string
	switch strings.TrimSpace(content) {
	case testPlanReviewDeliveredKey:
		facts = testReasonFacts(toolName, "denied", tool.CardReasonPlanReviewDelivered)
	case testSteerPreemptedKey:
		facts = testReasonFacts(toolName, "not_run", tool.CardReasonSteerPreempted)
	case testRejectionStoppedKey:
		facts = testReasonFacts(toolName, "not_run", tool.CardReasonRejectionStopped)
	case testCancelledBeforeStartKey:
		facts = testReasonFacts(toolName, "not_run", tool.CardReasonCancelledBeforeStart)
	default:
		evt := tool.StepEvent{Kind: tool.StepKindToolCompleted, StepID: callID, ToolName: toolName, Input: meta.Input}
		switch strings.ToLower(strings.TrimSpace(meta.Status)) {
		case "canceled":
			evt.Canceled = true
		case "denied":
			evt = tool.DeniedToolStep(callID, toolName, meta.Input, meta.DenyFeedback)
		case "failed":
			evt.Error = content
		default:
			if raw := strings.TrimSpace(content); strings.HasPrefix(raw, "{") {
				evt.Output = map[string]any{"output": raw}
			} else if raw != "" {
				evt.Output = map[string]any{"stdout": raw}
			}
		}
		facts = string(tool.CardFactsJSON(evt))
	}
	row := state.Message{
		RowID: rowID, Role: "tool", Content: content,
		PartsJSON: state.MessagePartsJSON(llm.ToolResultMessage(callID, llm.Text(content)), ""),
		CreatedAt: 101,
	}
	display, err := json.Marshal([]map[string]any{{
		"type":           "tool_display",
		"tool_meta_json": metaJSON,
		"facts_json":     facts,
	}})
	if err != nil {
		panic(err)
	}
	row.PartsJSON = strings.TrimSuffix(row.PartsJSON, "]") + "," + strings.TrimPrefix(string(display), "[")
	return row
}

// The canceled gate's settled tool row — the row the abort writes for the
// unanswered call — draws nothing either: the same rule live follows, that the
// wait's only record is the approval confirmation line. The settled answers of
// the same shape still paint their cards.
func TestReplayDropsCanceledExitGateSettledRow(t *testing.T) {
	callArgs := `{"plan":"do the thing"}`
	for _, tc := range []struct {
		name     string
		body     string
		metaJSON string
		wantCard bool
		wantText string
		wantBody string
	}{
		{name: "canceled row holds no card", body: "plan review closed the gate", metaJSON: `{"tool_name":"exit_plan_mode","status":"canceled"}`},
		// A refusal carries a card only when it carries the user's own words:
		// without them the surface already printed the confirmation line.
		{name: "denied row without the user's words holds no card", body: "(no output)", metaJSON: `{"tool_name":"exit_plan_mode","status":"denied"}`},
		// The user's words are the whole reason the card is drawn, so they must
		// survive the replay's own meta rebuild (replayToolStepMeta) and the
		// reducer's second pass over the message it returns.
		{name: "denied row in the user's words keeps its card", body: "split the milestones first", metaJSON: `{"tool_name":"exit_plan_mode","status":"denied","deny_feedback":"split the milestones first"}`, wantCard: true, wantText: "Kept planning", wantBody: "split the milestones first"},
		{name: "approved row keeps its card", body: "plan review closed the gate", metaJSON: `{"tool_name":"exit_plan_mode","status":"completed"}`, wantCard: true, wantText: "Exited plan mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turns := []state.Message{
				{RowID: 1, Role: "user", Content: "plan the work", CreatedAt: 99},
				assistantToolCallRow("here is the plan", "call-exit", "exit_plan_mode", callArgs),
				toolRowWithDisplay(3, "call-exit", tc.body, tc.metaJSON),
			}

			renderer := NewRenderer(nil, nil)
			renderer.viewportMode = true
			renderer.composerSuppressed = true
			replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

			var card *Frame
			for i := range renderer.vm.blocks {
				if renderer.vm.blocks[i].frame.Kind != FrameTool {
					continue
				}
				if card != nil {
					t.Fatalf("more than one tool card replay: %#v", renderer.vm.blocks)
				}
				card = &renderer.vm.blocks[i].frame
			}
			if !tc.wantCard {
				if card != nil {
					t.Fatalf("a canceled gate row replayed a card live never drew: %#v", card)
				}
				return
			}
			if card == nil {
				t.Fatalf("settled gate row lost its card: %#v", renderer.vm.blocks)
			}
			action, _, _ := toolDisplayParts(*card, card.Summary, "")
			if action != tc.wantText {
				t.Fatalf("settled card reads %q, want %q", action, tc.wantText)
			}
			if tc.wantBody != "" && card.Content != tc.wantBody {
				t.Fatalf("settled card body = %q, want the user's own words %q", card.Content, tc.wantBody)
			}
		})
	}
}

// A canceled exit gate leaves no card behind, so replay has no settled row to
// anchor its records after: they anchor right after the row that issued the
// call, the position live printed them at. The enter gate before it, which
// parks a card, keeps the old rule and reads above its own card.
func TestReplayPlacesCardlessGateConfirmationAfterItsCall(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "plan the work", CreatedAt: 99},
		assistantToolCallRow("calling enter_plan_mode", "call-enter", "enter_plan_mode", "{}"),
		toolRowWithDisplay(3, "call-enter", "entered plan mode", `{"tool_name":"enter_plan_mode","status":"completed"}`),
		assistantToolCallRow("calling exit_plan_mode", "call-exit", "exit_plan_mode", "{}"),
		toolRowWithDisplay(5, "call-exit", "abandoned", `{"tool_name":"exit_plan_mode","status":"canceled"}`),
	}
	events := []event.RunEvent{
		event.NewRunEvent("approval-resolved:act-enter:approved", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-enter", ActionKind: "enter_plan_mode", Decision: "approved", ToolStepID: "call-enter",
				Confirmation: "✔ You approved forebrain to enter plan mode",
			}, time.Unix(101, 0).UTC()),
		event.NewRunEvent("approval-resolved:act-exit:cancelled", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-exit", ActionKind: "exit_plan_mode", Decision: "cancelled", ToolStepID: "call-exit",
				Confirmation: "✗ You canceled forebrain's request to exit plan mode",
			}, time.Unix(102, 0).UTC()),
	}
	for i := range events {
		events[i].Sequence = int64(i + 1)
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	enterCard, exitCall, canceled := -1, -1, -1
	for i, block := range renderer.vm.blocks {
		f := block.frame
		switch {
		case f.Kind == FrameTool && f.Title == "exit_plan_mode":
			t.Fatalf("a canceled gate replayed a card live never drew: %#v", f)
		case f.Kind == FrameTool && f.Title == "enter_plan_mode":
			enterCard = i
		case f.Kind == FrameAssistant && strings.Contains(f.Content, "calling exit_plan_mode"):
			exitCall = i
		case f.Kind == FrameStatus && strings.Contains(f.Content, "You canceled"):
			canceled = i
		}
	}
	if enterCard < 0 || exitCall < 0 || canceled < 0 {
		t.Fatalf("replay lost a record: enterCard=%d exitCall=%d canceled=%d %#v", enterCard, exitCall, canceled, renderer.vm.blocks)
	}
	if !(enterCard < exitCall && exitCall < canceled) {
		t.Fatalf("the cardless gate's line must read after the call that asked: enterCard=%d exitCall=%d canceled=%d", enterCard, exitCall, canceled)
	}
}

// A cardless gate that settled keeps the same order: the decision line reads
// after the response that asked and before the settled card the decision
// produced — the approved exit, or the denial that kept planning.
func TestReplayCardlessGateDecisionPrecedesItsSettledCard(t *testing.T) {
	for _, tc := range []struct {
		name         string
		decision     string
		metaJSON     string
		body         string
		confirmation string
		wantAction   string
	}{
		{
			name: "approved", decision: "approved",
			metaJSON:     `{"tool_name":"exit_plan_mode","status":"completed"}`,
			body:         `{"mode":"agent","message":"Exited plan mode."}`,
			confirmation: "✔ You approved forebrain to exit plan mode",
			wantAction:   "Exited plan mode",
		},
		{
			// A modern refusal row: the user's words ride on the stored meta,
			// which is what makes the card draw at all.
			name: "denied", decision: "denied",
			metaJSON:     `{"tool_name":"exit_plan_mode","status":"denied","deny_feedback":"split the milestones first"}`,
			body:         "split the milestones first",
			confirmation: "✗ You did not approve forebrain to exit plan mode",
			wantAction:   "Kept planning",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turns := []state.Message{
				{RowID: 1, Role: "user", Content: "plan the work", CreatedAt: 99},
				assistantToolCallRow("calling exit_plan_mode", "call-exit", "exit_plan_mode", `{"plan":"do the thing"}`),
				toolRowWithDisplay(3, "call-exit", tc.body, tc.metaJSON),
			}
			events := []event.RunEvent{
				event.NewRunEvent("approval-resolved:act-exit:"+tc.decision, "run-1", "s1", event.RunEventApprovalResolved,
					event.ApprovalResolvedPayload{
						ActionID: "act-exit", ActionKind: "exit_plan_mode", Decision: tc.decision, ToolStepID: "call-exit",
						Confirmation: tc.confirmation,
					}, time.Unix(102, 0).UTC()),
			}
			events[0].Sequence = 1

			renderer := NewRenderer(nil, nil)
			renderer.viewportMode = true
			renderer.composerSuppressed = true
			reducer := &Reducer{}
			replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
			flushReplayReducer(renderer, reducer)

			exitCall, line, card := -1, -1, -1
			for i, block := range renderer.vm.blocks {
				f := block.frame
				switch {
				case f.Kind == FrameTool && f.Title == "exit_plan_mode":
					if card >= 0 {
						t.Fatalf("more than one exit card replay: %#v", renderer.vm.blocks)
					}
					card = i
					if action, _, _ := toolDisplayParts(f, f.Summary, ""); action != tc.wantAction {
						t.Fatalf("settled card reads %q, want %q", action, tc.wantAction)
					}
				case f.Kind == FrameAssistant && strings.Contains(f.Content, "calling exit_plan_mode"):
					exitCall = i
				case f.Kind == FrameStatus && strings.Contains(f.Content, "You "):
					line = i
				}
			}
			if exitCall < 0 || line < 0 || card < 0 {
				t.Fatalf("replay lost a record: exitCall=%d line=%d card=%d %#v", exitCall, line, card, renderer.vm.blocks)
			}
			if !(exitCall < line && line < card) {
				t.Fatalf("the decision must read after its call and before its settled card: exitCall=%d line=%d card=%d", exitCall, line, card)
			}
		})
	}
}

// The owner's real flow: a review was asked, delivered, the model revised and
// asked again, and only then did the user approve. The delivered review's own
// denial row and confirmation are internal handoff and draw nothing; the
// revision and the second gate read below the review card they followed, and
// exactly one exit card exists — the approved one.
func TestReplayDeliveredReviewKeepsTheRevisedTurnBelowIt(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "plan the work", CreatedAt: 99},
		assistantToolCallRow("here is the plan", "call-exit-a", "exit_plan_mode", "{}"),
		toolRowWithDisplay(3, "call-exit-a", testPlanReviewDeliveredKey, `{"tool_name":"exit_plan_mode","status":"denied"}`),
		assistantToolCallRow("revised plan", "call-exit-b", "exit_plan_mode", "{}"),
		toolRowWithDisplay(5, "call-exit-b", `{"mode":"agent","message":"Exited plan mode."}`, `{"tool_name":"exit_plan_mode","status":"completed"}`),
	}
	events := []event.RunEvent{
		event.NewRunEvent("approval-resolved:act-1:review_requested", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-1", ActionKind: "exit_plan_mode", Decision: "review_requested", ToolStepID: "call-exit-a",
				Confirmation: "✔ You asked zhipuai/glm-5.3-flash to review the plan",
			}, time.Unix(101, 0).UTC()),
		event.NewRunEvent("plan-review-started", "run-1", "s1", event.RunEventPlanReviewStarted,
			event.PlanReviewStartedPayload{
				ActionID: "act-1", ReviewID: "plan-review:rv-1", Provider: "zhipuai", Model: "glm-5.3-flash",
			}, time.Unix(102, 0).UTC()),
		event.NewRunEvent("plan-reviewed", "run-1", "s1", event.RunEventPlanReviewed,
			event.PlanReviewedPayload{
				ActionID: "act-1", ReviewID: "plan-review:rv-1", Provider: "zhipuai", Model: "glm-5.3-flash",
				Outcome: "done",
			}, time.Unix(103, 0).UTC()),
		event.NewRunEvent("approval-resolved:act-1:denied", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-1", ActionKind: "exit_plan_mode", Decision: "denied", ToolStepID: "call-exit-a",
				Confirmation: testPlanReviewDeliveredKey,
			}, time.Unix(104, 0).UTC()),
		event.NewRunEvent("approval-resolved:act-2:approved", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-2", ActionKind: "exit_plan_mode", Decision: "approved", ToolStepID: "call-exit-b",
				Confirmation: "✔ You approved forebrain to exit plan mode",
			}, time.Unix(105, 0).UTC()),
	}
	for i := range events {
		events[i].Sequence = int64(i + 1)
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	planText, asked, reviewCard, revised, approved, exitCard := -1, -1, -1, -1, -1, -1
	for i, block := range renderer.vm.blocks {
		f := block.frame
		switch {
		case f.Kind == FrameTool && f.Title == "exit_plan_mode":
			if exitCard >= 0 {
				t.Fatalf("more than one exit card replay: %#v", renderer.vm.blocks)
			}
			exitCard = i
		case f.Kind == FrameFanout:
			reviewCard = i
		case f.Kind == FrameAssistant && strings.Contains(f.Content, "here is the plan"):
			planText = i
		case f.Kind == FrameAssistant && strings.Contains(f.Content, "revised plan"):
			revised = i
		case f.Kind == FrameStatus && strings.Contains(f.Content, "You asked"):
			asked = i
		case f.Kind == FrameStatus && strings.Contains(f.Content, "You approved"):
			approved = i
		}
	}
	// Each response is its own sealed block, exactly once: the first one ended
	// when it issued the gate's call, so the revision that followed the review
	// is a new block, not the first response with the revision appended.
	for _, block := range renderer.vm.blocks {
		f := block.frame
		if f.Kind != FrameAssistant {
			continue
		}
		if !f.Final {
			t.Fatalf("a replayed response was left unsealed: %#v", f)
		}
		if strings.Contains(f.Content, "here is the plan") && strings.Contains(f.Content, "revised plan") {
			t.Fatalf("two responses replayed as one block: %q", f.Content)
		}
	}
	if planText < 0 || asked < 0 || reviewCard < 0 || revised < 0 || approved < 0 || exitCard < 0 {
		t.Fatalf("replay lost a record: plan=%d asked=%d card=%d revised=%d approved=%d exit=%d %#v",
			planText, asked, reviewCard, revised, approved, exitCard, renderer.vm.blocks)
	}
	if !(planText < asked && asked < reviewCard && reviewCard < revised && revised < approved && approved < exitCard) {
		t.Fatalf("the exchange must keep producer order: plan=%d asked=%d card=%d revised=%d approved=%d exit=%d",
			planText, asked, reviewCard, revised, approved, exitCard)
	}
}

// A gate whose wait holds no card still ends the response that issued it: live,
// its running step sealed the streamed text. A delivered review's answer row
// draws nothing, so replay alone has to seal that response, or the revision
// the planner wrote next is appended to it as one block.
func TestReplaySealsTheResponseThatIssuedACardlessGate(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "plan the work", CreatedAt: 99},
		assistantToolCallRow("first answer", "call-exit-a", "exit_plan_mode", "{}"),
		toolRowWithDisplay(3, "call-exit-a", testPlanReviewDeliveredKey, `{"tool_name":"exit_plan_mode","status":"denied"}`),
		{RowID: 4, Role: "assistant", Content: "second answer", CreatedAt: 100},
	}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, nil, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	var got []string
	for _, block := range renderer.vm.blocks {
		f := block.frame
		if f.Kind != FrameAssistant {
			continue
		}
		if !f.Final {
			t.Fatalf("a replayed response was left unsealed: %#v", f)
		}
		got = append(got, f.Content)
	}
	want := []string{"first answer", "second answer"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("replayed responses:\n%q\nwant:\n%q", got, want)
	}
}

// assistantToolCallsRow builds an assistant row that issued several tool calls
// in one reply.
func assistantToolCallsRow(text string, calls ...llm.ToolCall) state.Message {
	return state.Message{
		Role: "assistant", Content: text,
		PartsJSON: state.MessagePartsJSON(llm.AssistantMessage(nil, calls...), text),
		CreatedAt: 100,
	}
}

// A call a queued user message took the turn from never ran: its row carries
// the drop key, so the replay draws no card for it — not even a canceled one.
// The call that did run keeps its card.
func TestReplayDropsTheCallAQueuedMessageTookTheTurnFrom(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "run the commands", CreatedAt: 99},
		assistantToolCallsRow("running them",
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"echo one"}`}},
			llm.ToolCall{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"server.go"}`}},
		),
		toolRowWithDisplay(3, "call-1", "one", `{"tool_name":"shell","status":"completed"}`),
		toolRowWithDisplay(4, "call-2", testSteerPreemptedKey, `{"tool_name":"read_file","status":"not_run"}`),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	var cards []string
	for i := range renderer.vm.blocks {
		f := renderer.vm.blocks[i].frame
		if f.Kind != FrameTool {
			continue
		}
		cards = append(cards, f.StepID)
	}
	if len(cards) != 1 {
		t.Fatalf("tool cards = %v, want only the call that ran", cards)
	}
	if cards[0] != "call-1" {
		t.Fatalf("the surviving card is %q, want the call that ran", cards[0])
	}
}

// A call the turn was cancelled before it started — Esc while an earlier call
// of the same reply ran — never ran either: live it never drew a card, so the
// replay draws none, instead of "Ran" over the model-facing answer.
func TestReplayDropsTheCallACancelledTurnNeverStarted(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "run the commands", CreatedAt: 99},
		assistantToolCallsRow("",
			llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"sleep 30"}`}},
			llm.ToolCall{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"echo two"}`}},
		),
		toolRowWithDisplay(3, "call-1", "tool shell: context canceled", `{"tool_name":"shell","status":"failed"}`),
		toolRowWithDisplay(4, "call-2", testCancelledBeforeStartKey, `{"tool_name":"shell","status":"not_run"}`),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	var cards []string
	for i := range renderer.vm.blocks {
		f := renderer.vm.blocks[i].frame
		if strings.Contains(f.Content, testCancelledBeforeStartKey) {
			t.Fatalf("the never-started call's drop key reached the screen: %#v", f)
		}
		if f.Kind == FrameTool {
			cards = append(cards, f.StepID)
		}
	}
	if len(cards) != 1 || cards[0] != "call-1" {
		t.Fatalf("tool cards = %v, want only the call that ran", cards)
	}
}

// The same rule for a call the exit-plan gate made: it never ran either, so
// it leaves no card and no gate behind — the gate's wait never opened.
func TestReplayDropsTheSkippedExitPlanGateCall(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "plan the work", CreatedAt: 99},
		assistantToolCallsRow("planning it",
			llm.ToolCall{ID: "call-exit", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{"plan":"do the thing"}`}},
			llm.ToolCall{ID: "call-shell", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"ls"}`}},
		),
		toolRowWithDisplay(3, "call-exit", testSteerPreemptedKey, `{"tool_name":"exit_plan_mode","status":"not_run"}`),
		toolRowWithDisplay(4, "call-shell", testSteerPreemptedKey, `{"tool_name":"shell","status":"not_run"}`),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	cards := 0
	for i := range renderer.vm.blocks {
		f := renderer.vm.blocks[i].frame
		if f.Kind == FrameTool {
			cards++
		}
		if strings.Contains(f.Content, testSteerPreemptedKey) {
			t.Fatalf("the skipped call's drop key reached the screen: %#v", f)
		}
	}
	if cards != 0 {
		t.Fatalf("tool cards = %d, want none: the calls never ran", cards)
	}
}

// The orphan rebuild the exit gate opted out of still serves every other call:
// a non-gate call issued but never answered replays as the one canceled card
// live stamped on it when the run aborted.
func TestResumeRebuildsCanceledCardForNonGateOrphan(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "run it", CreatedAt: 99},
		assistantToolCallRow("running it", "call-1", "shell", `{"command":"ls"}`),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	cards := 0
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind != FrameTool {
			continue
		}
		cards++
		if block.frame.Title != "shell" {
			t.Fatalf("rebuilt card title = %q, want the orphaned tool", block.frame.Title)
		}
		if block.frame.ToolMeta.Status != "canceled" {
			t.Fatalf("rebuilt card status = %q, want the one-l 'canceled' Renderer.FinalizePendingTools stamps", block.frame.ToolMeta.Status)
		}
		if block.frame.Content != "" {
			t.Fatalf("a canceled card claims output it never produced: %q", block.frame.Content)
		}
	}
	if cards != 1 {
		t.Fatalf("orphan rebuild drew %d cards, want exactly the canceled one: %#v", cards, renderer.vm.blocks)
	}
}

// The orphan test above is only meaningful if a call that did run is left alone:
// a tool row answers it, so replay must not add a second canceled card beside
// the real one.
func TestResumeDoesNotRebuildACardForAToolCallThatRan(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "run it", CreatedAt: 99},
		assistantToolCallRow("running it", "call-1", "shell", `{"command":"ls"}`),
		{
			RowID: 3, Role: "tool", Content: `{"stdout":"a.go"}`,
			PartsJSON: state.MessagePartsJSON(llm.ToolResultMessage("call-1", llm.Text(`{"stdout":"a.go"}`)), ""),
			CreatedAt: 101,
		},
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameTool && block.frame.ToolMeta.Status == "canceled" {
			t.Fatalf("a completed call was rebuilt as canceled: %#v", block.frame)
		}
	}
}

// The same call id can be persisted twice (a duplicated turn), and the same
// assistant row can appear twice. Orphan detection is a set subtraction over the
// whole transcript, so both duplicates still yield exactly one card.
func TestResumeRebuildsOneCanceledCardForADuplicatedOrphanCall(t *testing.T) {
	row := assistantToolCallRow("running it", "call-1", "shell", `{"command":"ls"}`)
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "run it", CreatedAt: 99},
		row,
		row,
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	cards := 0
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameTool {
			cards++
		}
	}
	if cards != 1 {
		t.Fatalf("duplicated orphan call produced %d cards, want 1: %#v", cards, renderer.vm.blocks)
	}
}

// A confirmation with no tool step to anchor to - the inline network approval
// never resolves one - still replays as the line the user read. It must not
// claim a card, because nothing names which call it answered.
func TestResumeReplaysAConfirmationWithNoResolvableToolStep(t *testing.T) {
	turns := []state.Message{{RowID: 1, Role: "assistant", Content: "let me fetch that", CreatedAt: 100}}
	events := []event.RunEvent{
		event.NewRunEvent("approval-resolved:act-9:cancelled", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-9", ActionKind: "shell", Decision: "cancelled",
				Confirmation: "✗ You canceled the request to run curl example.com",
			}, time.Unix(101, 0).UTC()),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, events, &Reducer{}, nil, testStepCards)

	lines := 0
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameTool {
			t.Fatalf("a record naming no call claimed a card: %#v", block.frame)
		}
		if block.frame.Kind == FrameStatus && strings.Contains(block.frame.Content, "You canceled") {
			lines++
		}
	}
	if lines != 1 {
		t.Fatalf("confirmation lines = %d, want 1: %#v", lines, renderer.vm.blocks)
	}
}

// An approved gate keeps its card: the call ran, so the card comes from the tool
// row that answered it, and the confirmation the user read has to land on that
// card and not on whichever call happened to be drawn before it.
func TestResumePlacesAnApprovedConfirmationOnTheCallItAuthorised(t *testing.T) {
	aEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-a", ToolName: "shell",
		Input: jsonMap(t, `{"command":"ls"}`), Output: map[string]any{"stdout": "a.go", "exit_code": 0},
	}
	aRow := factsToolRow(3, "call-a", aEvt, `{"stdout":"a.go"}`)
	aRow.CreatedAt = 100
	bEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-b", ToolName: "shell",
		Input: jsonMap(t, `{"command":"rm x"}`), Output: map[string]any{"stdout": "", "exit_code": 0},
	}
	bRow := factsToolRow(5, "call-b", bEvt, `{"stdout":""}`)
	bRow.CreatedAt = 101
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "do it", CreatedAt: 99},
		assistantToolCallRow("listing", "call-a", "shell", `{"command":"ls"}`),
		aRow,
		assistantToolCallRow("removing", "call-b", "shell", `{"command":"rm x"}`),
		bRow,
	}
	events := []event.RunEvent{
		event.NewRunEvent("approval-resolved:act-b:approved", "run-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-b", ActionKind: "shell", Decision: "approved", ToolStepID: "call-b",
				Confirmation: "✔ You approved forebrain to run rm x this time",
			}, time.Unix(102, 0).UTC()),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, events, &Reducer{}, nil, testStepCards)

	line, card := -1, -1
	for i, block := range renderer.vm.blocks {
		switch {
		case block.frame.Kind == FrameStatus && strings.Contains(block.frame.Content, "You approved"):
			line = i
		case block.frame.Kind == FrameTool && block.frame.StepID == "call-b":
			card = i
		}
	}
	if line < 0 || card < 0 {
		t.Fatalf("replay lost the confirmation (%d) or the card it answers (%d): %#v", line, card, renderer.vm.blocks)
	}
	if line != card-1 {
		t.Fatalf("the confirmation must read directly above the call it authorised: line=%d card=%d", line, card)
	}
}

// A batch the run never reached replays in the order the model asked for it.
// The calls are read out of a map, so without an explicit order the cards came
// back shuffled on every resume of the same session.
func TestResumeKeepsACanceledBatchInTheOrderItWasIssued(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "look around", CreatedAt: 99},
		{
			RowID: 2, Role: "assistant", Content: "on it",
			PartsJSON: state.MessagePartsJSON(llm.AssistantMessage(nil,
				llm.ToolCall{ID: "call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"one"}`}},
				llm.ToolCall{ID: "call-2", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"two"}`}},
				llm.ToolCall{ID: "call-3", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"three"}`}},
			), "on it"),
			CreatedAt: 100,
		},
	}
	want := []string{"call-1", "call-2", "call-3"}
	for attempt := 0; attempt < 8; attempt++ {
		renderer := NewRenderer(nil, nil)
		renderer.viewportMode = true
		renderer.composerSuppressed = true
		replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)
		got := []string(nil)
		for _, block := range renderer.vm.blocks {
			if block.frame.Kind == FrameTool {
				got = append(got, block.frame.StepID)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("canceled cards = %v, want one per issued call %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("attempt %d replayed the batch as %v, want %v", attempt, got, want)
			}
		}
	}
}

// A canceled card must not claim the call ran. Live built it when the call was
// dispatched and only overwrote its status, so it reads "running ..." under a
// canceled badge - never "ran ...".
func TestCanceledCardSaysTheCallWasRunningNotThatItRan(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "list", CreatedAt: 99},
		assistantToolCallRow("on it", "call-1", "shell", `{"command":"ls -la"}`),
	}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	for _, block := range renderer.vm.blocks {
		if block.frame.Kind != FrameTool {
			continue
		}
		if strings.HasPrefix(block.frame.Summary, "ran ") {
			t.Fatalf("a canceled card claims the call ran: %q", block.frame.Summary)
		}
		if !strings.Contains(block.frame.Summary, "ls -la") {
			t.Fatalf("a canceled card lost what the call was: %q", block.frame.Summary)
		}
		return
	}
	t.Fatalf("no canceled card replayed: %#v", renderer.vm.blocks)
}

// A dispatch call is not rebuilt. Its card is a fanout block the subagent event
// log owns, and a rebuilt one would report every task it never reached as done.
func TestResumeDoesNotRebuildACardForAnInterruptedDispatch(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "fan out", CreatedAt: 99},
		assistantToolCallRow("dispatching", "call-fanout", "subagent_fanout",
			`{"tasks":[{"prompt":"one"},{"prompt":"two"}]}`),
	}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameTool || block.frame.Kind == FrameFanout {
			t.Fatalf("an interrupted dispatch was rebuilt as a card: %#v", block.frame)
		}
	}
}

// The whole path, end to end: a gate is shown and canceled, the process ends,
// and a fresh store reads back the records and replays them. The walk-away's
// only record is the confirmation line the user read — live drew no card for
// the gate, and the reopened store draws none either.
func TestCanceledGateConfirmationSurvivesAReopenedStore(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	dbPath := filepath.Join(home, "state.sqlite")
	db, err := state.OpenStateForTest(ctx, dbPath)
	require.NoError(t, err)

	runs := &state.RunStore{DB: db}
	actions := &state.ActionService{DB: db}
	sess := state.NewSessionStore(db, "main")
	cs := sessionEnv{Home: home, SQL: db, SessStore: sess, ActionSvc: actions, RunSvc: runs}.session()

	require.NoError(t, sess.Ensure(ctx, "s1", "s1"))
	run, err := runs.CreateRun(ctx, "s1", "plan the work")
	require.NoError(t, err)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{"plan": "do the thing", "session_id": "s1"})
	require.NoError(t, err)
	parked := llm.AssistantMessage([]llm.ContentPart{llm.Text("here is the plan")}, llm.ToolCall{
		ID: "call-exit", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{"plan":"do the thing"}`},
	})
	require.NoError(t, runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "exit_plan_mode",
		ToolInputJSON:   `{"plan":"do the thing"}`,
		SessionSnapshot: []llm.Message{llm.UserMessage(llm.Text("plan the work")), parked},
	}))
	require.NoError(t, sess.AppendMessageSequence(ctx, "s1",
		[]llm.Message{llm.UserMessage(llm.Text("plan the work")), parked}, "test-model", ""))

	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	require.NoError(t, err)
	require.NotNil(t, req)

	f := newFakeRawSelector(t)
	f.write([]byte{0x1b})
	f.close()
	var out bytes.Buffer
	sink := NewInteractiveApprovalSinkWithTTY(&out, f.rs).WithRecorder(cs)
	decision, err := sink.PromptToolApproval(ctx, *req)
	require.NoError(t, err)
	require.True(t, decision.Cancelled)
	require.NoError(t, db.Close())

	reopened, err := state.OpenStateForTest(ctx, dbPath)
	require.NoError(t, err)
	defer reopened.Close()
	restored := sessionEnv{
		Home: home, SQL: reopened, SessStore: state.NewSessionStore(reopened, "main"),
		ActionSvc: &state.ActionService{DB: reopened}, RunSvc: &state.RunStore{DB: reopened},
	}.session()

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	ctrl := newCommandController(restored, renderer, &stubSelector{}, nil, "")
	ctrl.printSessionResumeContext("s1")

	cards, lines := 0, 0
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameTool && block.frame.Title == "exit_plan_mode" {
			cards++
		}
		if block.frame.Kind == FrameStatus && strings.Contains(block.frame.Content, "You canceled forebrain's request to exit plan mode") {
			lines++
		}
	}
	if cards != 0 || lines != 1 {
		t.Fatalf("resume replayed %d exit cards and %d confirmation lines, want only the line: %#v", cards, lines, renderer.vm.blocks)
	}
}

// A subagent's confirmation belongs in that subagent's own view, beside the call
// it authorises - the conversation never showed the request it answers. Replay
// routes it the same way the live surface did, by the agent the record carries.
func TestResumeKeepsASubagentConfirmationInItsOwnView(t *testing.T) {
	const agentID = "agent-42"
	events := []event.RunEvent{
		event.NewRunEvent("spawn", "child-1", "s1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Task: "run the tests", ExecutionID: "exec-1",
		}, time.Unix(100, 0).UTC()),
		event.NewRunEvent("approval-resolved:act-1:approved", "child-1", "s1", event.RunEventApprovalResolved,
			event.ApprovalResolvedPayload{
				ActionID: "act-1", ActionKind: "shell", Decision: "approved", AgentID: agentID, SubagentType: "explore",
				Confirmation: "✔ You approved forebrain to always run go test ./...",
			}, time.Unix(101, 0).UTC()),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, []state.Message{{RowID: 1, Role: "user", Content: "run the tests", CreatedAt: 99}}, events, &Reducer{}, nil, testStepCards)

	vm := renderer.perAgentVM[agentID]
	if vm == nil {
		t.Fatal("the subagent view was never restored")
	}
	lines := 0
	for _, block := range vm.blocks {
		if block.frame.Kind == FrameStatus && strings.Contains(block.frame.Content, "You approved forebrain to always run") {
			lines++
		}
	}
	if lines != 1 {
		t.Fatalf("subagent view holds %d confirmations, want 1: %#v", lines, vm.blocks)
	}
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameStatus && strings.Contains(block.frame.Content, "You approved forebrain") {
			t.Fatalf("the subagent's confirmation leaked into the conversation: %#v", block.frame)
		}
	}
}

// TestReplayTimelineRebuildsCompactionCards pins that a resumed session shows
// each compaction card the live conversation finished: the done card right
// after its checkpoint with the banner the live card ended on, a pre-turn one
// after the message it made room for, and a cancelled one as cancelled. The
// events that only drove the running card replay nothing.
func TestReplayTimelineRebuildsCompactionCards(t *testing.T) {
	require := require.New(t)
	checkpoint := func(windowID string) state.Message {
		part := state.CompactBoundaryPart{Trigger: "auto", Strategy: "local", WindowID: windowID,
			ReplacementHistory: []llm.Message{llm.UserMessage(llm.Text("x"))}}
		return state.Message{Role: "system", Content: "summary", PartsJSON: state.PartsJSONWithCompactPart("summary", state.EncodeCompactBoundaryPart(part)), CreatedAt: 20}
	}
	turns := []state.Message{
		{Role: "user", Content: "first question", CreatedAt: 10},
		{Role: "assistant", Content: "first answer", CreatedAt: 10},
		checkpoint("w-1"),
		{Role: "user", Content: "second question", CreatedAt: 21},
		{Role: "assistant", Content: "second answer", CreatedAt: 22},
	}
	at := time.Unix(20, 0)
	events := []event.RunEvent{
		event.NewRunEvent("e1", "", "s", event.RunEventContextCompacting, event.ContextCompactingPayload{CompactionID: "c1", Trigger: "auto", TokensBefore: 182_400}, at),
		event.NewRunEvent("e2", "", "s", event.RunEventContextCompactProgress, event.ContextCompactProgressPayload{CompactionID: "c1", Percent: 50}, at),
		event.NewRunEvent("e3", "", "s", event.RunEventContextCompacted, event.ContextCompactedPayload{CompactionID: "c1", Trigger: "auto", BoundaryID: "w-1", TokensBefore: 182_400, TokensAfter: 12_300, Duration: "14.2s"}, at),
		event.NewRunEvent("e4", "", "s", event.RunEventContextCompactError, event.ContextCompactFailedPayload{CompactionID: "c2", Trigger: "manual", Cancelled: true}, time.Unix(30, 0)),
	}
	for i := range events {
		events[i].Sequence = int64(i + 1)
	}
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	var order []string
	for _, b := range renderer.vm.blocks {
		switch b.frame.Kind {
		case FrameUser:
			order = append(order, "user:"+b.frame.Content)
		case FrameAssistant:
			order = append(order, "assistant:"+strings.TrimSpace(b.frame.Content))
		case FrameMemoryCompact:
			require.True(b.frame.Final, "a replayed compaction card is always finished: %#v", b.frame)
			order = append(order, b.frame.Title+":"+b.frame.Summary)
		}
	}
	require.Equal([]string{
		"user:first question", "assistant:first answer",
		"user:second question",
		compactTitleDone + ":182.4k → 12.3k tokens (−93%) 14s",
		"assistant:second answer",
		compactTitleCancelled + ":",
	}, order)
}

// A resumed session draws a /goal exactly as it was drawn live: the goal's
// opening right after the message that asked for it, each round's line before
// that round's answer, and the goal's end after its last round and before the
// user's next message. The runtime's continuation prompt between the rounds
// (row 3) is meta, which SurfaceTranscriptMessages leaves out of the rows a
// replay is given; the round's line still lands where that row was.
func TestReplayTimelineDrawsAGoalWhereItHappened(t *testing.T) {
	require := require.New(t)
	base := time.Unix(1_700_000_000, 0)
	row := func(id int64, role string, msg llm.Message, at time.Duration) state.Message {
		return state.Message{RowID: id, Role: role, Content: msg.TextContent(), PartsJSON: state.MessagePartsJSON(msg, msg.TextContent()), CreatedAt: base.Add(at).Unix()}
	}
	turns := []state.Message{
		row(1, "user", llm.UserMessage(llm.Text("/goal ship")), 0),
		row(2, "assistant", llm.AssistantMessage([]llm.ContentPart{llm.Text("round one answer")}), 2*time.Second),
		row(4, "assistant", llm.AssistantMessage([]llm.ContentPart{llm.Text("round two answer")}), 6*time.Second),
		row(5, "user", llm.UserMessage(llm.Text("thanks")), 60*time.Second),
	}
	events := []event.RunEvent{
		event.NewRunEvent("goal-started:r1", "r1", "s1", event.RunEventGoalStarted, event.GoalStartedPayload{Objective: "ship", AfterRowID: 1}, base),
		event.NewRunEvent("goal-round:r1:2", "r1", "s1", event.RunEventGoalRoundStarted, event.GoalRoundStartedPayload{Round: 2, Why: "two tests fail", CheckAgentID: "check-1", AfterRowID: 2}, base.Add(3*time.Second)),
		event.NewRunEvent("goal-completed:r1", "r1", "s1", event.RunEventGoalCompleted, event.GoalCompletedPayload{Objective: "ship", Status: event.GoalStatusDone, Rounds: 2, Why: "all pass", DurationMs: 8_000, CheckAgentID: "check-2"}, base.Add(8*time.Second)),
	}

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	var order []string
	for i := range renderer.vm.blocks {
		frame := renderer.vm.blocks[i].frame
		switch frame.Kind {
		case FrameUser, FrameAssistant:
			order = append(order, strings.TrimSpace(frame.Content))
		case FrameGoal:
			order = append(order, frame.Title)
			if frame.Title == "Round 2" {
				require.Equal("check-1", frame.AgentID)
			}
		}
	}
	require.Equal([]string{"/goal ship", goalTitleStarted, "round one answer", "Round 2", "round two answer", goalTitleDone, "thanks"}, order)
}

// A finished import's report is a frame in the conversation, the same frame
// /resume replays from the recorded event.
func TestMigrationReportIsTheFrameReplayDraws(t *testing.T) {
	require := require.New(t)
	evt := event.NewRunEvent("migration-completed:1", "", "s1", event.RunEventMigrationCompleted,
		event.MigrationCompletedPayload{Source: "claude", Title: "Migration complete", Report: "Migrated from Claude Code\n  Conversations: 1 imported"}, time.Now())
	replayed := replayMigrationEventFrames(evt)
	require.Len(replayed, 1)
	live := migrationReportFrame("Migration complete", "Migrated from Claude Code\n  Conversations: 1 imported")
	require.Equal(live, replayed[0])
	require.Equal(FrameSystem, live.Kind)
	require.True(live.Final)
}

// Every run a resumed transcript holds closes with its "Worked for" line, as it
// did live: after the run's own answer, before the next turn, however short.
func TestResumeClosesEveryRunWithItsWorkedLine(t *testing.T) {
	finished := time.Date(2026, 9, 25, 7, 27, 28, 0, time.UTC)
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "first", CreatedAt: 99},
		{RowID: 2, RunID: "r1", Role: "assistant", Content: "first answer", CreatedAt: 100, RunWorkedMs: 800, RunFinishedAtMs: finished.UnixMilli()},
		{RowID: 3, Role: "user", Content: "second", CreatedAt: 110},
		{RowID: 4, RunID: "r2", Role: "assistant", Content: "second answer", CreatedAt: 111, RunWorkedMs: 72_000, RunFinishedAtMs: finished.Add(time.Minute).UnixMilli()},
	}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, nil, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	var got []string
	for _, block := range renderer.vm.blocks {
		switch block.frame.Kind {
		case FrameAssistant:
			got = append(got, block.frame.Content)
		case FrameStatus:
			got = append(got, block.frame.Title)
		}
	}
	want := []string{
		"first answer", "Worked for 1s " + finished.Local().Format("15:04"),
		"second answer", "Worked for 1m 12s " + finished.Add(time.Minute).Local().Format("15:04"),
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("replay = %q\nwant   %q", got, want)
	}
}

// TestReplayWorkedLinePerRun pins the "Worked for" closing line of replayed
// runs: one line per run, its duration from the run's worked time, and its
// completion minute from the run's finish time — for a run whose rows carry
// the run id, and for a tool row that belongs to the same run. T4 moves where
// these numbers live (fb_runs instead of every message row); this asserts the
// replayed line itself does not move.
func TestReplayWorkedLinePerRun(t *testing.T) {
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "review the diff"},
		{RowID: 2, RunID: "run-1", Role: "assistant", Content: "checked", RunWorkedMs: 90_000,
			RunFinishedAtMs: 1790503290000},
		{RowID: 3, RunID: "run-1", Role: "tool", Content: "ok", RunWorkedMs: 90_000,
			RunFinishedAtMs: 1790503290000},
		{RowID: 4, Role: "user", Content: "next"},
	}
	lines := turn.RunWorkedLines(turns)
	line, ok := lines[2]
	if !ok {
		t.Fatal("the tool row closing run-1 must produce its Worked-for line")
	}
	frame := replayWorkedFrame(line, event.PlanProgress{})
	if frame.Kind != FrameStatus || frame.RunID != "run-1" || !frame.Final {
		t.Fatalf("worked frame = %+v", frame)
	}
	if !strings.Contains(frame.Title, "1m30s") && !strings.Contains(frame.Title, "90s") && !strings.Contains(frame.Title, "1m") {
		t.Fatalf("worked title = %q, want the run's 90s duration", frame.Title)
	}
	if !strings.Contains(frame.Title, ":01") {
		t.Fatalf("worked title = %q, want the finish minute (local tz)", frame.Title)
	}
	// The assistant row inside the same run must not add a second line.
	if _, ok := lines[1]; ok {
		t.Fatal("a mid-run row must not close the run twice")
	}
	// A row with no run id has no line (rows before run binding existed get
	// their run id backfilled by the migration; the unbackfilled ones never
	// had one to show).
	if len(turn.RunWorkedLines([]state.Message{{RowID: 9, Role: "assistant", RunWorkedMs: 1000}})) != 0 {
		t.Fatal("a row outside any run has no Worked-for line")
	}
}

// The replayed "Worked for" line carries no first-token wait, measured or not:
// the terminal dropped the segment from its working and worked-for lines.
func TestReplayWorkedLineOmitsFirstToken(t *testing.T) {
	line := turn.RunWorkedLine{
		RunID:      "run-1",
		FinishedAt: time.UnixMilli(1790503290000),
		Worked:     12 * time.Second,
		FirstToken: 1200 * time.Millisecond,
	}
	want := "Worked for 12s " + line.FinishedAt.Local().Format("15:04")
	if got := replayWorkedFrame(line, event.PlanProgress{}).Title; got != want {
		t.Fatalf("replayed worked title = %q, want %q with no first-token segment", got, want)
	}
}

// A resumed run's closing line carries the checklist it ended with — the same
// ☑N/M the live line reported — so the token stays the drawer's entry after a
// /resume. A run that updated nothing reports the state it inherited, and the
// subagent checklist recorded under it never leaks into the conversation's
// counters.
func TestResumedWorkedLineCarriesItsChecklistAndIsTheDrawerEntry(t *testing.T) {
	require := require.New(t)
	todoArgs := `{"action":"set","items":[{"id":"T1","content":"归档计划","status":"completed"},{"id":"T2","content":"Writing tests","status":"in_progress"}]}`
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   "call-todo-1",
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "session_todo",
			Arguments: todoArgs,
		},
	}), "")
	body := `{"output":"ok"}` + "\n"
	todoEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-todo-1", ToolName: "session_todo",
		Input: jsonMap(t, todoArgs),
		Output: map[string]any{
			"title": "Updated Plan",
			"items": []any{
				map[string]any{"id": "T1", "content": "归档计划", "status": "completed"},
				map[string]any{"id": "T2", "content": "Writing tests", "status": "in_progress"},
			},
		},
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(todoEvt))
	require.NoError(err)
	toolParts := factsToolParts("call-todo-1", body, string(metaJSON), todoEvt)
	plan := event.PlanUpdatedPayload{
		Title:     "Updated Plan",
		Completed: 2,
		Total:     3,
		Items: []event.PlanUpdateItem{
			{ID: "T1", Content: "归档计划", Status: "completed"},
			{ID: "T2", Content: "Writing tests", Status: "in_progress"},
		},
	}
	finished := time.Date(2026, 11, 10, 9, 14, 0, 0, time.UTC)
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "把待办列出来"},
		{RowID: 2, RunID: "run-1", Role: "assistant", PartsJSON: assistantParts},
		{RowID: 3, RunID: "run-1", Role: "tool", Content: body, PartsJSON: toolParts, ToolMetaJSON: string(metaJSON),
			RunWorkedMs: 62_000, RunFinishedAtMs: finished.UnixMilli()},
		{RowID: 4, Role: "user", Content: "继续"},
		{RowID: 5, RunID: "run-2", Role: "assistant", Content: "清单没动", RunWorkedMs: 3_000,
			RunFinishedAtMs: finished.Add(time.Minute).UnixMilli()},
	}
	planRaw, err := json.Marshal(plan)
	require.NoError(err)
	subPlanRaw, err := json.Marshal(event.PlanUpdatedPayload{
		Completed: 9, Total: 9, AgentID: "sub-1",
		Items: []event.PlanUpdateItem{{ID: "S1", Content: "子代理事项", Status: "in_progress"}},
	})
	require.NoError(err)
	now := finished
	events := []event.RunEvent{
		{ID: "e-plan", RunID: "run-1", Type: event.RunEventPlanUpdated, Payload: planRaw, CreatedAt: now, Sequence: 1},
		{ID: "e-end-1", RunID: "run-1", Type: event.RunEventTurnCompleted, CreatedAt: now, Sequence: 2},
		{ID: "e-end-2", RunID: "run-2", Type: event.RunEventTurnCompleted, CreatedAt: now.Add(time.Minute), Sequence: 3},
		{ID: "e-sub", RunID: "run-2", Type: event.RunEventPlanUpdated, Payload: subPlanRaw, CreatedAt: now.Add(time.Minute), Sequence: 4},
	}

	r := newPlanDrawerScreen(t, 120, 40)
	reducer := &Reducer{}
	replayTimelineWithReducer(r, turns, events, reducer, []replayPlanUpdate{{RunID: "run-1", Payload: plan}}, testStepCards)
	flushReplayReducer(r, reducer)

	var titles []string
	for _, block := range r.vm.blocks {
		if block.frame.Kind == FrameStatus && strings.HasPrefix(block.frame.Title, workedForPrefix) {
			titles = append(titles, block.frame.Title)
		}
	}
	require.Len(titles, 2, "one closing line per run")
	require.Contains(titles[0], "☑2/3", "the run's own checklist, as live reported it")
	require.Contains(titles[1], "☑2/3", "a run that updated nothing reports the state it inherited")
	require.NotContains(titles[1], "子代理事项")

	// The replayed token is a drawer entry exactly like the live one.
	require.Len(r.vpHistoryProgress, 2, "both replayed closing lines carry their token")
	span := r.vpHistoryProgress[0]
	require.Equal("☑", drawnCellAt(r.vpPainted[span.row], span.startCol))
	clickAt(r, span.startCol+1, span.row)
	require.True(r.planDrawer.open, "clicking the resumed token did not open the drawer")
	r.mu.Lock()
	card, ok := r.latestPlanFrameLocked()
	r.mu.Unlock()
	require.True(ok)
	require.Contains(card.Content, "Writing tests")
}

// A run that failed before it said anything still closed live: its error, then
// its "Worked for" line. The user's message is the run's only row, and replay
// closes the run after it in that same order.
func TestReplayClosesASilentFailedRunAfterItsError(t *testing.T) {
	finished := time.Date(2026, 9, 25, 7, 27, 28, 0, time.UTC)
	turns := []state.Message{
		{RowID: 1, RunID: "r1", Role: "user", Content: "hello", CreatedAt: 100, RunWorkedMs: 2_000, RunFinishedAtMs: finished.UnixMilli()},
		{RowID: 2, Role: "user", Content: "again", CreatedAt: 200},
	}
	payload, err := json.Marshal(event.TurnErrorPayload{Error: "the provider refused the request", Message: "the provider refused the request"})
	if err != nil {
		t.Fatal(err)
	}
	events := []event.RunEvent{{RunID: "r1", Type: event.RunEventTurnError, Payload: payload, CreatedAt: time.Unix(150, 0), Sequence: 1}}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	var got []string
	for _, block := range renderer.vm.blocks {
		switch block.frame.Kind {
		case FrameUser:
			got = append(got, "user:"+block.frame.Content)
		case FrameError:
			got = append(got, "error")
		case FrameStatus:
			got = append(got, block.frame.Title)
		}
	}
	want := []string{"user:hello", "error", "Worked for 2s " + finished.Local().Format("15:04"), "user:again"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("replay = %q\nwant   %q", got, want)
	}
}

// TestReplayRendersTheSessionFactSpread is T5's TUI protection net. It replays
// one conversation carrying every kind of fact the event merge touches — a main
// tool call, a main plan update, a subagent's lifecycle and its own tool call,
// a goal, and an approval — and pins what the replay draws. The storage behind
// those facts changes when the run-step ledger merges into the session event
// log; the frames a user sees must not.
func TestReplayRendersTheSessionFactSpread(t *testing.T) {
	callParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"/repo/a.go"}`},
	}), "")
	body := "file body"
	readEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-1", ToolName: "read_file",
		Input:  jsonMap(t, `{"file_path":"/repo/a.go"}`),
		Output: map[string]any{"preview_text": "file body"},
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(readEvt))
	require.NoError(t, err)
	toolParts := factsToolParts("call-1", body, string(metaJSON), readEvt)
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "review the diff"},
		{RowID: 2, RunID: "run-1", Role: "assistant", PartsJSON: callParts},
		{RowID: 3, RunID: "run-1", Role: "tool", Content: body, PartsJSON: toolParts, ToolMetaJSON: string(metaJSON)},
		{RowID: 4, RunID: "run-1", Role: "assistant", Content: "done"},
	}
	now := time.Now().UTC()
	valid := func(typ string, payload any) event.RunEvent {
		raw, _ := json.Marshal(payload)
		return event.RunEvent{ID: "e-" + typ, RunID: "run-1", SessionID: "s1", Type: typ, Payload: raw, CreatedAt: now}
	}
	events := []event.RunEvent{
		valid(event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{AgentID: "agent-7", AgentType: "verification", Task: "check it", ParentToolCallID: "call-1"}),
		valid(event.RunEventSubagentEnded, event.SubagentEndedPayload{AgentID: "agent-7", AgentType: "verification", Status: "completed", Output: "looks good", ParentToolCallID: "call-1"}),
		valid(event.RunEventGoalStarted, event.GoalStartedPayload{Objective: "ship it"}),
		valid(event.RunEventApprovalReq, event.ApprovalRequestedPayload{ActionID: "act-1", ActionKind: "shell", ToolStepID: "call-1", Message: "run the tests?"}),
	}

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)

	var kinds []string
	var blob strings.Builder
	for _, block := range renderer.vm.blocks {
		f := block.frame
		kinds = append(kinds, string(f.Kind))
		blob.WriteString(string(f.Kind) + "|" + f.Title + "|" + f.Content + "\n")
	}
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(blob.String()), "\n") {
		if len(line) > 160 {
			line = line[:160] + "…"
		}
		b.WriteString(line + "\n")
	}
	t.Logf("frames:\n%s", b.String())

	// The exact frames, in order. The merge changes where these facts are
	// stored, never what they draw.
	want := strings.Join([]string{
		"user|you|review the diff",
		"tool|read_file|path: `/repo/a.go`\n\n```go\nfile body\n```",
		"assistant||done",
		// One card for the one execution, opened by the spawn and closed by
		// the end — the two lifecycle text lines it used to paint.
		"fanout||\x1b[32m✓\x1b[0m check it\n",
		"goal|Goal|ship it",
	}, "\n")
	require.Equal(t, want, strings.TrimSpace(blob.String()), "replayed frames changed; kinds=%v", kinds)
}

// A stored subagent_send row replays as the card its facts describe, not as
// the JSON body the row recorded.
func TestReplayedSubagentSendCardIsBuiltFromFacts(t *testing.T) {
	sendArgs := `{"title":"读 README","task":"阅读 README.md 并用三句话总结","subagent_type":"general-purpose"}`
	resultJSON := `{"task_id":"subagent-6e5c","run_id":"exec-1","parent_run_id":"run-9",` +
		`"status":"ok","started_at":1790000000,"agent_type":"general-purpose","agent_kind":"typed"}`
	sendEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-send", ToolName: "subagent_send",
		Input: jsonMap(t, sendArgs), Output: map[string]any{"output": resultJSON},
	}
	toolRow := factsToolRow(3, "call-send", sendEvt, resultJSON)
	toolRow.CreatedAt = 101

	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "summarize the readme", CreatedAt: 99},
		assistantToolCallRow("dispatching", "call-send", "subagent_send", sendArgs),
		toolRow,
	}
	events := []event.RunEvent{
		event.NewRunEvent("spawn-1", "run-9", "s1", event.RunEventSubagentSpawned,
			event.SubagentSpawnedPayload{
				AgentID: "subagent-6e5c", AgentType: "general-purpose", TaskID: "subagent-6e5c",
				Title: "读 README", Task: "阅读 README.md 并用三句话总结",
				ParentToolCallID: "call-send", TaskIndex: 0, ExecutionID: "exec-1",
			}, time.Unix(100, 500).UTC()),
		event.NewRunEvent("end-1", "run-9", "s1", event.RunEventSubagentEnded,
			event.SubagentEndedPayload{
				AgentID: "subagent-6e5c", AgentType: "general-purpose", TaskID: "subagent-6e5c",
				Status: "ok", ParentToolCallID: "call-send", TaskIndex: 0, ExecutionID: "exec-1",
				FinishedAtMs: 1790000042000,
			}, time.Unix(102, 0).UTC()),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, events, &Reducer{}, nil, testStepCards)

	var card *Frame
	for i := range renderer.vm.blocks {
		if renderer.vm.blocks[i].frame.Kind == FrameFanout {
			f := renderer.vm.blocks[i].frame
			card = &f
		}
	}
	if card == nil {
		t.Fatalf("the send call replayed without its card: %#v", renderer.vm.blocks)
	}
	if card.Summary != "Ran 1 general-purpose task in background" {
		t.Fatalf("summary = %q, want Ran 1 general-purpose task in background", card.Summary)
	}
	body := card.Content + card.FanoutCallError
	if strings.Contains(body, "agent_id") || strings.Contains(body, "{") {
		t.Fatalf("replayed card shows the stored JSON:\n%s", body)
	}
	if !strings.Contains(stripANSI(body), "读 README") {
		t.Fatalf("replayed card lacks the task name:\n%s", body)
	}
}

// TestReapedExecutionSettlesItsOwnCardOnLiveResume reproduces the order a
// killed process leaves behind: the resume's replay rebuilds the dispatch card
// from the stored rows and the spawned event, and only afterwards — once the
// dead owner's lease expires — does this process's reaper publish the
// execution's ended on the live event path. The live reducer must settle the
// replayed card the way the full replay would, not open an orphan titled by
// the agent type while the dispatch card ticks forever.
func TestReapedExecutionSettlesItsOwnCardOnLiveResume(t *testing.T) {
	sendArgs := `{"title":"慢读文件","task":"慢读多个文件逐步总结","subagent_type":"general-purpose"}`
	resultJSON := `{"task_id":"subagent-d09e","run_id":"child-1","parent_run_id":"run-1",` +
		`"status":"running","started_at":1791330674,"agent_type":"general-purpose"}`
	sendEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-send", ToolName: "subagent_send",
		Input: jsonMap(t, sendArgs), Output: map[string]any{"output": resultJSON},
	}
	toolRow := factsToolRow(3, "call-send", sendEvt, resultJSON)
	toolRow.CreatedAt = 101
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "派发一个慢读任务，不用等它", CreatedAt: 99},
		assistantToolCallRow("派发这个慢速任务", "call-send", "subagent_send", sendArgs),
		toolRow,
	}
	spawnedAt := time.UnixMilli(1791330674000).UTC()
	reapedAt := spawnedAt.Add(9800 * time.Millisecond)
	// The first resume replays the transcript and the spawned event only: the
	// subagent was still running when its process died, so its ended event is
	// still in the future.
	events := []event.RunEvent{
		event.NewRunEvent("spawn-1", "child-1", "s1", event.RunEventSubagentSpawned,
			event.SubagentSpawnedPayload{
				AgentID: "subagent-d09e", AgentType: "general-purpose", TaskID: "subagent-d09e",
				Title: "慢读文件", Task: "慢读多个文件逐步总结",
				ParentToolCallID: "call-send", TaskIndex: 0, ExecutionID: "exec-1",
			}, spawnedAt),
	}
	session := &fakeSession{transcriptTurns: turns, sessionEvents: events}
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	ctrl := newCommandController(session, renderer, &stubSelector{}, nil, "")
	live := &Reducer{}
	ctrl.replayCardsTo = live
	ctrl.printSessionResumeContext("s1")

	// The reaper's ended arrives on the live path after the resume, carrying
	// the spawned event's identity and the run's stamped stop time. The live
	// loop renders what the reducer returns, so the test does too.
	liveResult := live.Reduce(SubagentEndedMsg{
		AgentID: "subagent-d09e", AgentType: "general-purpose", TaskID: "subagent-d09e",
		Status: "failed", Error: "The process running this turn stopped before it finished.",
		ParentToolCallID: "call-send", TaskIndex: 0, ExecutionID: "exec-1",
		FinishedAt: reapedAt, Timestamp: time.UnixMilli(1791330900000).UTC(),
	})
	for _, frame := range liveResult.Frames {
		renderer.RenderFrame(frame)
	}

	// The ended settles the dispatch's own card; an orphan keyed by the
	// execution is the mis-binding this test pins down.
	if orphan := live.findFanoutByStepID(standaloneExecStepID("exec-1", "subagent-d09e")); orphan != nil {
		t.Fatalf("the reaped end opened an orphan card: %#v", orphan.Tasks)
	}
	fs := live.findFanoutByStepID("call-send")
	if fs == nil {
		t.Fatal("the dispatch card is gone from the live reducer")
	}
	task := fs.Tasks[0]
	if task.Status != "failed" || task.Error != "The process running this turn stopped before it finished." {
		t.Fatalf("the dispatch task settled as status=%q error=%q", task.Status, task.Error)
	}
	if !task.StartedAt.Equal(spawnedAt) || !task.EndedAt.Equal(reapedAt) {
		t.Fatalf("task clock = %s..%s, want %s..%s (the stamped runtime, not the reap)",
			task.StartedAt, task.EndedAt, spawnedAt, reapedAt)
	}
	var cards []Frame
	for i := range renderer.vm.blocks {
		if renderer.vm.blocks[i].frame.Kind == FrameFanout {
			cards = append(cards, renderer.vm.blocks[i].frame)
		}
	}
	if len(cards) != 1 || cards[0].StepID != "call-send" {
		t.Fatalf("fanout cards on screen = %d (step ids %v), want exactly the dispatch card", len(cards), fanoutStepIDs(cards))
	}
	if body := stripANSI(cards[0].Content + cards[0].FanoutCallError); !strings.Contains(body, "✗ 慢读文件") ||
		!strings.Contains(body, "The process running this turn stopped before it finished.") {
		t.Fatalf("settled card lacks its outcome:\n%s", body)
	}

	// The same facts through the full replay — the second resume's path —
	// draw the very same card.
	fullEvents := append(append([]event.RunEvent(nil), events...),
		event.NewRunEvent("end-1", "child-1", "s1", event.RunEventSubagentEnded,
			event.SubagentEndedPayload{
				AgentID: "subagent-d09e", AgentType: "general-purpose", TaskID: "subagent-d09e",
				Status: "failed", Error: "The process running this turn stopped before it finished.",
				ParentToolCallID: "call-send", TaskIndex: 0, ExecutionID: "exec-1",
				FinishedAtMs: reapedAt.UnixMilli(),
			}, time.UnixMilli(1791330900000).UTC()))
	replayRenderer := NewRenderer(nil, nil)
	replayRenderer.viewportMode = true
	replayRenderer.composerSuppressed = true
	replayTimelineWithReducer(replayRenderer, turns, fullEvents, &Reducer{}, nil, testStepCards)
	var replayCard Frame
	replayCards := 0
	for i := range replayRenderer.vm.blocks {
		if replayRenderer.vm.blocks[i].frame.Kind == FrameFanout {
			replayCard = replayRenderer.vm.blocks[i].frame
			replayCards++
		}
	}
	if replayCards != 1 {
		t.Fatalf("full replay drew %d fanout cards, want 1", replayCards)
	}
	if cards[0].Summary != replayCard.Summary || cards[0].Content != replayCard.Content ||
		cards[0].Final != replayCard.Final || !equalFanoutClocks(cards[0].FanoutLineClocks, replayCard.FanoutLineClocks) {
		t.Fatalf("live-settled card drifted from the replayed one:\nlive:    %q / %q\nreplay:  %q / %q",
			cards[0].Summary, cards[0].Content, replayCard.Summary, replayCard.Content)
	}
}

func fanoutStepIDs(cards []Frame) []string {
	ids := make([]string, 0, len(cards))
	for i := range cards {
		ids = append(ids, cards[i].StepID)
	}
	return ids
}

func equalFanoutClocks(a, b []fanoutLineClock) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Start.Equal(b[i].Start) || !a[i].End.Equal(b[i].End) {
			return false
		}
	}
	return true
}

// A replayed run flushes its transcript rows together, after the subagent
// events of that turn — so a query row whose snapshot said "running" replays
// after the execution's end already did. The row must settle from that end and
// the header must still carry the call's own duration, byte-identical to the
// live card.
func TestReplayedQueryRowSettlesWhenItsEndCameFirst(t *testing.T) {
	statusArgs := `{"task_id":"subagent-6e5c"}`
	record := `{"task_id":"subagent-6e5c","agent_type":"general-purpose","title":"读 README",` +
		`"status":"running","execution_id":"exec-1","started_at":1790000000}`
	statusRow := state.Message{
		RowID: 3, Role: "tool", Content: record, ExecDurationMs: 1600,
		CreatedAt: 101,
	}
	statusEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-status", ToolName: "subagent_status",
		Input: jsonMap(t, statusArgs), Output: map[string]any{"output": record},
	}
	statusRow = factsToolRow(3, "call-status", statusEvt, record)
	statusRow.ExecDurationMs = 1600
	statusRow.CreatedAt = 101
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "check on it", CreatedAt: 99},
		assistantToolCallRow("checking", "call-status", "subagent_status", statusArgs),
		statusRow,
	}
	events := []event.RunEvent{
		event.NewRunEvent("end-1", "exec-1", "s1", event.RunEventSubagentEnded,
			event.SubagentEndedPayload{
				AgentID: "subagent-6e5c", AgentType: "general-purpose", TaskID: "subagent-6e5c",
				Status: "ok", ExecutionID: "exec-1", FinishedAtMs: 1790000042000,
			}, time.Unix(102, 0).UTC()),
	}

	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithReducer(renderer, turns, events, &Reducer{}, nil, testStepCards)

	var card *Frame
	for i := range renderer.vm.blocks {
		if f := renderer.vm.blocks[i].frame; f.Kind == FrameFanout && f.StepID == "call-status" {
			card = &renderer.vm.blocks[i].frame
		}
	}
	if card == nil {
		t.Fatalf("the status call replayed without its card: %#v", renderer.vm.blocks)
	}
	if card.Summary != "Checked 1 general-purpose task" {
		t.Fatalf("summary = %q, want Checked 1 general-purpose task", card.Summary)
	}
	if card.Duration != 1600*time.Millisecond {
		t.Fatalf("replayed call duration = %v, want the row's 1600ms", card.Duration)
	}
	rendered := strings.Join(renderFanoutForTest(*card), "\n")
	if !strings.Contains(rendered, "Checked 1 general-purpose task 1.6s") {
		t.Fatalf("replayed header lost the call duration:\n%s", rendered)
	}
	if !strings.Contains(rendered, "✓ 读 README 42s") {
		t.Fatalf("replayed query row did not settle with its execution's end:\n%s", rendered)
	}
}

// --- Plan 037: the /skills panel's draft and version surface ---

// versionRecordsFor builds n consecutive published versions for a fixture.
func versionRecordsFor(n int) []skill.VersionRecord {
	out := make([]skill.VersionRecord, n)
	for i := range out {
		out[i] = skill.VersionRecord{
			V:    i + 1,
			Kind: skill.VersionKindPublished,
			At:   "2026-10-09T18:20:00Z",
			Stat: skill.VersionStat{Added: 12, Removed: 3},
		}
	}
	return out
}

func skillMenuLabels(items []skillMenuItem) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.label
	}
	return out
}

func newSkillsTestController(session Session, selector Selector) *commandController {
	var out bytes.Buffer
	return newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
}

// The sheet's items follow the skill's state, in the order the design fixes.
func TestSkillEntryMenuPerState(t *testing.T) {
	session := &fakeSession{skillDiffs: []SkillFileDiff{
		{Path: "SKILL.md", Added: 6, Removed: 2},
		{Path: "references/runbook.md", Added: 3},
	}}
	ctrl := newSkillsTestController(session, &scriptedSelector{})

	draftEntry := skill.Entry{Name: "gateway-5xx", Origin: skill.OriginAgent, Path: "/agent/skills/gateway-5xx"}
	require.Equal(t,
		[]string{"Publish v1", "Show changes", "Continue in workshop", "Discard draft"},
		skillMenuLabels(ctrl.skillEntryMenu(draftEntry, skillStatus{known: true, label: skill.SkillStateDraft})))

	opsEntry := skill.Entry{Name: "gateway-ops", Origin: skill.OriginAgent, Path: "/agent/skills/gateway-ops", Enabled: true}
	require.Equal(t,
		[]string{"Publish v4", "Show changes", "Discard draft", "Run it now", "Improve it", "Version history", "Disable this skill", "Show details"},
		skillMenuLabels(ctrl.skillEntryMenu(opsEntry, skillStatus{known: true, label: skill.SkillStatePending, version: 3, versions: 3, hasDraft: true})))

	require.Equal(t,
		[]string{"Run it now", "Improve it", "Version history", "Disable this skill", "Show details"},
		skillMenuLabels(ctrl.skillEntryMenu(opsEntry, skillStatus{known: true, label: skill.SkillStatePublished, version: 3, versions: 3})))

	builtinEntry := skill.Entry{Name: "skill-workshop", Origin: skill.OriginBuiltin, Path: "/home/skills/.system/skill-workshop", Enabled: true}
	require.Equal(t,
		[]string{"Run it now", "Disable this skill", "Show details"},
		skillMenuLabels(ctrl.skillEntryMenu(builtinEntry, skillStatus{known: true, builtin: true})))

	withUpdate := skillMenuLabels(ctrl.skillEntryMenu(opsEntry, skillStatus{
		known: true, label: skill.SkillStatePending, version: 3, versions: 3, hasDraft: true,
		update: &skill.SkillUpdate{Rev: "d41c8e0aaaaaa", Date: "Oct 10", Files: 2},
	}))
	require.Equal(t, "Pull the update into a draft", withUpdate[0])
}

// The publish row counts the files a draft changes, and the history row counts
// the versions.
func TestSkillEntryMenuDescriptions(t *testing.T) {
	session := &fakeSession{skillDiffs: []SkillFileDiff{{Path: "a"}, {Path: "b"}}}
	ctrl := newSkillsTestController(session, &scriptedSelector{})
	entry := skill.Entry{Name: "gateway-ops", Origin: skill.OriginAgent, Path: "/agent/skills/gateway-ops", Enabled: true}
	menu := ctrl.skillEntryMenu(entry, skillStatus{known: true, label: skill.SkillStatePending, version: 3, versions: 3, hasDraft: true})
	require.Equal(t, "2 files changed since v3", menu[0].desc)
	require.Equal(t, "Compare the draft with v3", menu[1].desc)
	require.Equal(t, "Keep v3, drop the unpublished changes", menu[2].desc)
	require.Equal(t, "3 versions compare or restore", menu[5].desc)
}

// The main list carries the status segment before the description, each piece
// in its own colour role, and the update clause after it.
func TestSkillsListStatusSegments(t *testing.T) {
	entries := []skill.Entry{
		{Name: "gateway-5xx", Description: "Gateway 5xx triage", Origin: skill.OriginAgent, Path: "/a/skills/gateway-5xx"},
		{Name: "gateway-ops", Description: "Runbook", Origin: skill.OriginAgent, Path: "/a/skills/gateway-ops", Enabled: true},
		{Name: "incident-review", Description: "Template", Origin: skill.OriginAgent, Path: "/a/skills/incident-review", Enabled: false},
		{Name: "skill-workshop", Description: "Work on skills", Origin: skill.OriginBuiltin, Path: "/home/skills/.system/skill-workshop", Enabled: true},
	}
	statuses := map[string]skillStatus{
		"/a/skills/gateway-5xx":               {known: true, label: skill.SkillStateDraft},
		"/a/skills/gateway-ops":               {known: true, label: skill.SkillStatePending, version: 3, hasDraft: true, update: &skill.SkillUpdate{Rev: "d41c8e0"}},
		"/a/skills/incident-review":           {known: true, label: skill.SkillStatePublished, version: 1},
		"/home/skills/.system/skill-workshop": {known: true, builtin: true},
	}
	items, _ := buildSkillsMenu(entries, skillOriginsByPath(entries), statuses, false)
	got := map[string]string{}
	for _, item := range items {
		if item.Category == skillsManageTab {
			continue
		}
		got[item.Label] = stripANSI(item.Description)
	}
	require.Equal(t, "Draft Gateway 5xx triage", got["gateway-5xx"])
	require.Equal(t, "v3 unpublished changes Runbook update available", got["gateway-ops"])
	require.Equal(t, "v1 (off) Template", got["incident-review"])
	require.Equal(t, "Built-in Work on skills", got["skill-workshop"])
}

// A pending skill publishes through the confirm page and its release note, and
// the list returns silently — success shows no notice (owner 2026-11-22).
func TestSkillsPublishFlow(t *testing.T) {
	session := &fakeSession{
		skillToggleOpts: []skill.Entry{{Name: "repo", Description: "inspect repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true}},
		skillVersionStates: map[string]skill.SkillVersionState{
			"/skills/repo": {Name: "repo", Current: 3, Versions: versionRecordsFor(3), HasDraft: true, DraftBase: 3},
		},
		skillDiffs:     []SkillFileDiff{{Path: "SKILL.md", Added: 6, Removed: 2}},
		publishVersion: 4,
	}
	selector := &scriptedSelector{
		richSteps:   []richStep{{label: "repo", ok: true}, {label: "Publish v4", ok: true}},
		inputs:      []selectorInput{{value: "Tighten the trigger", ok: true}},
		reviewSteps: []richStep{{label: "Publish v4", ok: true}},
	}
	ctrl := newSkillsTestController(session, selector)
	ctrl.handleSkills(context.Background())

	require.Equal(t, "repo", session.publishedSkill)
	require.Equal(t, "Tighten the trigger", session.publishNote)
	// The confirm page opened on Publish and listed the change.
	require.Equal(t, "Publish v4", selector.reviewActions[0][0])
	require.Equal(t, "Publish repo v4?\nNew sessions use v4; sessions already running keep v3.", selector.reviewLabels[0])
	// The list came back silently: no notice line above the tab bar.
	if len(selector.richLabels) < 3 || stripANSI(selector.richLabels[2]) != "" {
		t.Fatalf("list must return with no notice line: %#v", selector.richLabels)
	}
}

// Discarding opens on Cancel, so a stray Enter never drops a draft.
func TestSkillsDiscardDefaultsToCancel(t *testing.T) {
	session := &fakeSession{
		skillToggleOpts: []skill.Entry{{Name: "repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true}},
		skillVersionStates: map[string]skill.SkillVersionState{
			"/skills/repo": {Name: "repo", Current: 3, Versions: versionRecordsFor(3), HasDraft: true, DraftBase: 3},
		},
	}
	selector := &scriptedSelector{
		richSteps:   []richStep{{label: "repo", ok: true}, {label: "Discard draft", ok: true}},
		reviewSteps: []richStep{{label: "Cancel", ok: true}},
	}
	ctrl := newSkillsTestController(session, selector)
	ctrl.handleSkills(context.Background())

	require.Equal(t, 1, selector.reviewDefaults[0], "the discard confirm must open on Cancel")
	require.Equal(t, "Keep v3, drop the unpublished changes?", selector.reviewLabels[0])
	require.Equal(t, "", session.discardedSkill)
}

// A confirmed discard drops the draft.
func TestSkillsDiscardConfirmed(t *testing.T) {
	session := &fakeSession{
		skillToggleOpts: []skill.Entry{{Name: "repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true}},
		skillVersionStates: map[string]skill.SkillVersionState{
			"/skills/repo": {Name: "repo", Current: 3, Versions: versionRecordsFor(3), HasDraft: true, DraftBase: 3},
		},
	}
	selector := &scriptedSelector{
		richSteps:   []richStep{{label: "repo", ok: true}, {label: "Discard draft", ok: true}},
		reviewSteps: []richStep{{label: "Discard draft", ok: true}},
	}
	ctrl := newSkillsTestController(session, selector)
	ctrl.handleSkills(context.Background())
	require.Equal(t, "repo", session.discardedSkill)
}

// The version history loads twenty rows and pulls the rest as the list is
// scrolled.
func TestSkillsVersionHistoryPages(t *testing.T) {
	session := &fakeSession{
		skillToggleOpts: []skill.Entry{{Name: "repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true}},
		skillVersionStates: map[string]skill.SkillVersionState{
			"/skills/repo": {Name: "repo", Current: 25, Versions: versionRecordsFor(25)},
		},
	}
	selector := &scriptedSelector{
		richSteps:   []richStep{{label: "repo", ok: true}, {label: "Version history", ok: true}},
		searchSteps: []searchStep{{query: "", drain: true, idx: -1}},
	}
	ctrl := newSkillsTestController(session, selector)
	ctrl.handleSkills(context.Background())

	require.Len(t, selector.searchInitial, 1)
	require.Len(t, selector.searchInitial[0], 20, "the first page holds twenty versions")
	require.Equal(t, 25, selector.searchTotal, "draining loaded every version")
	require.Equal(t, 1, selector.searchFetches, "the remaining five arrived in one more page")
}

// Filtering the version history reaches a version beyond the first 20 loaded
// rows (v3 sits at position 22 of v25..v1) and returns that version's submenu.
func TestSkillsVersionHistoryFilterReachesUnloadedVersions(t *testing.T) {
	session := &fakeSession{
		skillToggleOpts: []skill.Entry{{Name: "repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true}},
		skillVersionStates: map[string]skill.SkillVersionState{
			"/skills/repo": {Name: "repo", Current: 25, Versions: versionRecordsFor(25)},
		},
	}
	selector := &scriptedSelector{
		richSteps:   []richStep{{label: "repo", ok: true}, {label: "Version history", ok: true}},
		searchSteps: []searchStep{{query: "v3", label: "v3", ok: true}},
	}
	ctrl := newSkillsTestController(session, selector)
	ctrl.handleSkills(context.Background())

	require.Contains(t, selector.richLabels, "repo v3",
		"the query 'v3' must open v3's version submenu, not miss an unloaded version or map to the wrong index")
}

// The restore confirm page warns about replacing the current draft only when
// one exists.
func TestSkillRestoreConfirmReplacementLine(t *testing.T) {
	session := &fakeSession{}
	entry := skill.Entry{Name: "gateway-ops", Origin: skill.OriginAgent, Path: "/agent/skills/gateway-ops"}

	withDraft := &scriptedSelector{reviewSteps: []richStep{{label: "Cancel", ok: true}}}
	ctrl := newSkillsTestController(session, withDraft)
	ctrl.restoreVersionFlow(entry, skill.SkillVersionState{Name: "gateway-ops", Current: 3, Versions: versionRecordsFor(3), HasDraft: true, DraftBase: 3}, 2)
	require.Contains(t, withDraft.reviewLabels[0], "The current draft will be replaced.")

	withoutDraft := &scriptedSelector{reviewSteps: []richStep{{label: "Cancel", ok: true}}}
	ctrl2 := newSkillsTestController(session, withoutDraft)
	ctrl2.restoreVersionFlow(entry, skill.SkillVersionState{Name: "gateway-ops", Current: 3, Versions: versionRecordsFor(3)}, 2)
	require.NotContains(t, withoutDraft.reviewLabels[0], "The current draft will be replaced.")
	require.Contains(t, withoutDraft.reviewLabels[0], "Restore v2 as a draft?")
}

// Toggling a skill from its sheet stays on the sheet and shows what the toggle
// did.
func TestSkillsToggleStaysInSheet(t *testing.T) {
	session := &fakeSession{
		skillToggleOpts: []skill.Entry{
			{Name: "repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true},
			{Name: "skill-workshop", Origin: skill.OriginBuiltin, Path: "/skills/.system/skill-workshop", Enabled: true},
		},
		skillVersionStates: map[string]skill.SkillVersionState{
			"/skills/repo": {Name: "repo", Current: 3, Versions: versionRecordsFor(3)},
		},
	}
	selector := &scriptedSelector{
		richSteps: []richStep{{label: "repo", ok: true}, {label: "Disable this skill", ok: true}},
	}
	ctrl := newSkillsTestController(session, selector)
	ctrl.handleSkills(context.Background())

	require.Equal(t, []string{"/skills/.system/skill-workshop"}, session.appliedEnabledPaths)
	require.GreaterOrEqual(t, len(selector.richLabels), 3)
	if !strings.Contains(stripANSI(selector.richLabels[2]), "Disabled repo new sessions skip it") {
		t.Fatalf("sheet did not show the toggle status: %#v", selector.richLabels)
	}
}

// Toggling a skill from its sheet keeps the cursor on the row it was invoked
// from when the sheet asks again, instead of sending it back to the first row.
func TestSkillsToggleKeepsSheetCursor(t *testing.T) {
	session := &fakeSession{
		skillToggleOpts: []skill.Entry{
			{Name: "repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true},
			{Name: "skill-workshop", Origin: skill.OriginBuiltin, Path: "/skills/.system/skill-workshop", Enabled: true},
		},
		skillVersionStates: map[string]skill.SkillVersionState{
			"/skills/repo": {Name: "repo", Current: 3, Versions: versionRecordsFor(3)},
		},
	}
	selector := &actionPanelSelector{scriptedSelector: &scriptedSelector{
		richSteps: []richStep{{label: "repo", ok: true}, {label: "Disable this skill", ok: true}},
	}}
	ctrl := newSkillsTestController(session, selector)
	ctrl.handleSkills(context.Background())

	sheet := ctrl.skillEntryMenu(skill.Entry{Name: "repo", Origin: skill.OriginProject, Path: "/skills/repo", Enabled: true},
		skillStatus{known: true, label: skill.SkillStatePublished, version: 3, versions: 3})
	toggleRow := -1
	for i, item := range sheet {
		if item.action == skillActToggle {
			toggleRow = i
			break
		}
	}
	if toggleRow < 0 {
		t.Fatalf("the sheet offers no toggle row: %v", skillMenuLabels(sheet))
	}
	if len(selector.defaults) < 3 {
		t.Fatalf("the sheet opened %d times, want the page shown again after the toggle (defaults: %v)", len(selector.defaults), selector.defaults)
	}
	if got := selector.defaults[2]; got != toggleRow {
		t.Fatalf("the sheet reopened on row %d, want the toggle row %d", got, toggleRow)
	}
}

// A restored version becomes the draft through the confirm page.
func TestSkillRestoreConfirmed(t *testing.T) {
	session := &fakeSession{}
	entry := skill.Entry{Name: "gateway-ops", Origin: skill.OriginAgent, Path: "/agent/skills/gateway-ops"}
	selector := &scriptedSelector{reviewSteps: []richStep{{label: "Restore as a draft", ok: true}}}
	ctrl := newSkillsTestController(session, selector)
	_, _ = ctrl.restoreVersionFlow(entry, skill.SkillVersionState{Name: "gateway-ops", Current: 3, Versions: versionRecordsFor(3)}, 2)
	require.Equal(t, "gateway-ops", session.restoredSkill)
	require.Equal(t, 2, session.restoredVersion)
	require.True(t, session.restoredReplace)
}

// A draft-only skill is listed beside the published ones and its sheet offers
// publish, changes, workshop and discard.
func TestSkillsDraftOnlyListed(t *testing.T) {
	session := &fakeSession{
		draftOnlySkills: []skill.Entry{{Name: "gateway-5xx", Description: "Gateway 5xx triage", Origin: skill.OriginAgent, Path: "/a/skills/.drafts/gateway-5xx"}},
		skillVersionStates: map[string]skill.SkillVersionState{
			"/a/skills/.drafts/gateway-5xx": {Name: "gateway-5xx", HasDraft: true, DraftDir: "/a/skills/.drafts/gateway-5xx"},
		},
		skillDiffs: []SkillFileDiff{{Path: "SKILL.md"}, {Path: "a.md"}, {Path: "b.md"}},
	}
	selector := &scriptedSelector{richSteps: []richStep{{label: "gateway-5xx", ok: true}}}
	ctrl := newSkillsTestController(session, selector)
	ctrl.handleSkills(context.Background())

	require.GreaterOrEqual(t, len(selector.richItems), 2)
	listed := map[string]string{}
	for _, item := range selector.richItems[0] {
		if item.Category == skillsManageTab {
			continue
		}
		listed[item.Label] = stripANSI(item.Description)
	}
	require.Equal(t, "Draft Gateway 5xx triage", listed["gateway-5xx"])
	// Opening the draft-only skill offers publish, changes, workshop, discard.
	require.Equal(t,
		[]string{"Publish v1", "Show changes", "Continue in workshop", "Discard draft"},
		[]string{selector.richItems[1][0].Label, selector.richItems[1][1].Label, selector.richItems[1][2].Label, selector.richItems[1][3].Label})
}

// Pulling an upstream update confirms, then hands the pull to the session and
// stays on the sheet, which redraws as "unpublished changes".
func TestSkillPullUpdateFlow(t *testing.T) {
	session := &fakeSession{}
	entry := skill.Entry{Name: "gateway-ops", Origin: skill.OriginAgent, Path: "/agent/skills/gateway-ops", Enabled: true}
	selector := &scriptedSelector{reviewSteps: []richStep{{label: "Pull the update", ok: true}}}
	ctrl := newSkillsTestController(session, selector)

	st := skillStatus{known: true, label: skill.SkillStatePublished, version: 3, versions: 3, hasDraft: true, update: &skill.SkillUpdate{Rev: "d41c8e0aaaaaa"}}
	// The update row is offered first, with the revision in its description.
	menu := ctrl.skillEntryMenu(entry, st)
	require.Equal(t, "Pull the update into a draft", menu[0].label)
	require.Equal(t, "d41c8e0", menu[0].desc)

	_, leave := ctrl.pullUpdateFlow(entry, st)
	require.False(t, leave, "a successful pull stays on the sheet")
	require.Equal(t, "gateway-ops", session.pulledSkill)
	require.True(t, session.pulledReplace)
	require.Contains(t, selector.reviewLabels[0], "Pull the update into a draft?")
	// The upstream revision and the about-to-be-replaced draft are both shown.
	labels := map[string]string{}
	for _, fact := range selector.reviewFacts[0] {
		labels[fact.Label] = fact.Value
	}
	require.Contains(t, labels["Upstream"], "d41c8e0")
	require.Equal(t, "The current draft will be replaced.", labels["Draft"])
}

// TestReplayReasoningRowShowsItsStoredDuration pins plan 016's replay half: a
// reasoning row carries the block's own thinking duration, so a replay draws
// "Thought for Ns" — instead of deriving a zero from the row's second-precision
// created_at, which every row of a turn shares.
func TestReplayReasoningRowShowsItsStoredDuration(t *testing.T) {
	parts := state.ReasoningPartsJSON("weighing it up", 12*time.Second)
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "reasoning", Content: "weighing it up", PartsJSON: parts, CreatedAt: 1780308000},
		{Role: "assistant", Content: "here is the answer", CreatedAt: 1780308000},
	})

	painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 120, 24, 0, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "Thought for 12s") {
		t.Fatalf("replay did not draw the stored thinking duration:\n%s", painted)
	}
}

// subagentContinueReplay is one subagent's two executions as a session records
// them: dispatched with subagent_send, then continued with subagent_continue.
// Both executions share the subagent's run id and its worker session; only the
// second's execution id differs from that run id.
func subagentContinueReplay() ([]state.Message, []event.RunEvent, map[string][]state.Message, string) {
	const (
		agentID  = "task-cont"
		runID    = "run-cont"
		workerID = "worker-cont"
	)
	call := func(id, name, args string) string {
		return state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
			ID: id, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: name, Arguments: args},
		}), "")
	}
	sendBody := `{"task_id":"` + agentID + `","agent_type":"explore","run_id":"` + runID + `","status":"running","started_at":100}`
	contBody := `{"record":{"task_id":"` + agentID + `","agent_type":"explore","title":"look around","status":"ok","execution_id":"exec-2","started_at":100,"finished_at":130}}`
	sendEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "send-1", ToolName: "subagent_send",
		Input:  parseJSONMap(`{"title":"look around","task":"first task","subagent_type":"explore"}`),
		Output: map[string]any{"output": sendBody},
	}
	contEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "cont-1", ToolName: "subagent_continue",
		Input:  parseJSONMap(`{"task_id":"` + agentID + `","message":"keep going"}`),
		Output: map[string]any{"output": contBody},
	}
	sendRow := factsToolRow(3, "send-1", sendEvt, sendBody)
	sendRow.CreatedAt = 140
	contRow := factsToolRow(5, "cont-1", contEvt, contBody)
	contRow.CreatedAt = 140
	turns := []state.Message{
		{RowID: 1, Role: "user", Content: "look around, then keep going", CreatedAt: 99},
		{RowID: 2, Role: "assistant", PartsJSON: call("send-1", "subagent_send", `{"title":"look around","task":"first task","subagent_type":"explore"}`), CreatedAt: 140},
		sendRow,
		{RowID: 4, Role: "assistant", PartsJSON: call("cont-1", "subagent_continue", `{"task_id":"`+agentID+`","message":"keep going"}`), CreatedAt: 140},
		contRow,
		{RowID: 6, Role: "assistant", Content: "all done", CreatedAt: 140},
	}
	at := func(sec int64) time.Time { return time.Unix(sec, 0) }
	spawned := func(id, execution, toolCall, task string, sec int64) event.RunEvent {
		return event.NewRunEvent(id, runID, "session-1", event.RunEventSubagentSpawned, event.SubagentSpawnedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Title: "look around", Task: task,
			ParentRunID: "parent-1", ParentToolCallID: toolCall, ExecutionID: execution, WorkerSessionID: workerID,
		}, at(sec))
	}
	ended := func(id, execution, toolCall string, sec int64) event.RunEvent {
		return event.NewRunEvent(id, runID, "session-1", event.RunEventSubagentEnded, event.SubagentEndedPayload{
			AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok",
			ParentRunID: "parent-1", ParentToolCallID: toolCall, ExecutionID: execution,
		}, at(sec))
	}
	answer := func(id, text string, sec int64) event.RunEvent {
		return event.NewRunEvent(id, runID, "session-1", event.RunEventAssistantDelta, event.AssistantDeltaPayload{AgentID: agentID, Text: text}, at(sec))
	}
	events := []event.RunEvent{
		spawned("spawn-1", runID, "send-1", "first task", 100),
		answer("answer-1", "first answer", 105),
		ended("ended-1", runID, "send-1", 110),
		spawned("spawn-2", "exec-2", "cont-1", "keep going", 120),
		answer("answer-2", "second answer", 125),
		ended("ended-2", "exec-2", "cont-1", 130),
	}
	for i := range events {
		events[i].Sequence = int64(i + 1)
	}
	workers := map[string][]state.Message{workerID: {
		{RunID: runID, Role: "user", Content: "first task"},
		{RunID: runID, Role: "assistant", Content: "first answer"},
		{RunID: runID, Role: "user", Content: "keep going"},
		{RunID: runID, Role: "assistant", Content: "second answer"},
	}}
	return turns, events, workers, agentID
}

// A continuation's events share the subagent's run id with its dispatch, so
// anchored by the run they replayed after the dispatching call — ahead of the
// subagent_continue card, which they then could not bind to: the replay drew a
// card of their own for them, and the continue card timed itself from the
// subagent's first start. They belong after the continue call.
func TestReplayBindsAContinuationToItsContinueCard(t *testing.T) {
	turns, events, _, _ := subagentContinueReplay()
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, events, reducer, nil, testStepCards)
	flushReplayReducer(renderer, reducer)
	var cards []string
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameFanout {
			cards = append(cards, strings.TrimSpace(stripANSI(block.frame.Summary)))
		}
	}
	if len(cards) != 2 || !strings.HasPrefix(cards[0], "Ran 1 explore task in background") || !strings.HasPrefix(cards[1], "Continued 1 explore task") {
		t.Fatalf("cards = %q, want the send's and the continue's, nothing else", cards)
	}
}

// Every execution of a subagent shares its run id and its worker session, so
// one body per run gave the first execution's end every later execution's rows:
// the continuation's answer was drawn ahead of the message that asked for it.
// Each execution draws its own rows, cut at the next execution's prompt.
func TestReplaySubagentViewKeepsEachExecutionsRowsInItsOwnPlace(t *testing.T) {
	turns, events, workers, agentID := subagentContinueReplay()
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	renderer.composerSuppressed = true
	replayTimelineWithWorkers(renderer, turns, events, &Reducer{}, nil, workers, testStepCards)
	vm := renderer.perAgentVM[agentID]
	if vm == nil {
		t.Fatal("replayed subagent view is empty")
	}
	index := func(text string) int {
		for i, block := range vm.blocks {
			if strings.Contains(stripANSI(block.frame.Content), text) {
				return i
			}
		}
		t.Fatalf("subagent view lacks %q", text)
		return -1
	}
	first, prompt, second := index("first answer"), index("keep going"), index("second answer")
	if !(first < prompt && prompt < second) {
		t.Fatalf("subagent view order: first answer %d, continue prompt %d, second answer %d", first, prompt, second)
	}
}

// A continue card is settled by its own result row before its execution's
// events replay. Its execution's calls still belong to it: the reloaded card
// names the subagent's last call, as the live card did.
func TestReplayContinueCardNamesTheSubagentsLastCall(t *testing.T) {
	turns, events, workers, agentID := subagentContinueReplay()
	const stepID = "shell-2"
	started := event.NewRunEvent("tool-2", "run-cont", "session-1", event.RunEventToolStarted, event.ToolCallStartedPayload{
		Kind: event.RunEventToolStarted, StepID: stepID, ToolName: "shell",
		ToolMeta: event.ToolCallMeta{ToolName: "shell", Status: "running", AgentID: agentID},
	}, time.Unix(122, 0))
	// After spawn-2, ahead of the second answer.
	events = append(events[:4], append([]event.RunEvent{started}, events[4:]...)...)
	for i := range events {
		events[i].Sequence = int64(i + 1)
	}
	call := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID: stepID, Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"sleep 600"}`},
	}), "")
	shellEvt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: stepID, ToolName: "shell",
		Input: jsonMap(t, `{"command":"sleep 600"}`), Error: "tool shell: context canceled",
	}
	shellRow := factsToolRow(0, stepID, shellEvt, "Error executing tool 'shell': tool shell: context canceled")
	shellRow.RunID = "run-cont"
	shellRow.CreatedAt = 0
	rows := workers["worker-cont"]
	workers["worker-cont"] = append(append(append([]state.Message(nil), rows[:3]...),
		state.Message{RunID: "run-cont", Role: "assistant", PartsJSON: call},
		shellRow,
	), rows[3:]...)

	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithWorkers(renderer, turns, events, reducer, nil, workers, testStepCards)
	flushReplayReducer(renderer, reducer)
	for _, block := range renderer.vm.blocks {
		f := block.frame
		if f.Kind == FrameFanout && strings.HasPrefix(stripANSI(f.Summary), "Continued") {
			if !strings.Contains(stripANSI(f.Content), "└ Failed to run sleep 600") {
				t.Fatalf("continue card = %q, want it to name the subagent's last call", stripANSI(f.Content))
			}
			return
		}
	}
	t.Fatal("no continue card was replayed")
}

// A call recorded before plan 425 D1 kept the model's own "tool <name>: "
// prefix inside the stored display body. Replayed, its card shows the reason
// the way the web shows the same row (425 D2): bare, under a header that
// already names the call.
func TestReplayFailedToolRowReadsTheBareReason(t *testing.T) {
	const why = `No agent named "forebrain-harness-70". Run peer_list to see who is reachable.`
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call-1", ToolName: "peer_send",
		Input: jsonMap(t, `{"to":"forebrain-harness-70","message":"hi"}`),
		Error: "tool peer_send: " + why,
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		t.Fatalf("marshal tool meta: %v", err)
	}
	content := "Error executing tool 'peer_send': tool peer_send: " + why
	turn := state.Message{
		RunID: "run-1", Role: "tool", ToolStepID: "call-1", ExecDurationMs: 120,
		Content:   content,
		PartsJSON: factsToolParts("call-1", content, string(metaJSON), evt),
	}
	callIndex := map[string]replayToolCall{
		"call-1": {name: "peer_send", args: `{"to":"forebrain-harness-70","message":"hi"}`},
	}
	msg, name, ok := replayToolMessage(turn, tool.ToolMeta{ToolName: "peer_send"}, callIndex, nil, testStepCards)
	if !ok {
		t.Fatal("a failed tool row must replay a card")
	}
	plain := stripANSI(renderToolCardFrame(Frame{
		Kind: FrameTool, Title: name, StepID: "call-1",
		Content: msg.Content, Summary: msg.Summary, Facts: factsPtr(msg.Facts), ToolMeta: msg.ToolMeta, Duration: msg.Duration,
	}))
	if !strings.Contains(plain, `✗ Could not send a message to forebrain-harness-70`) {
		t.Fatalf("replayed header does not name the call:\n%s", plain)
	}
	if !strings.Contains(plain, `└ No agent named "forebrain-harness-70"`) {
		t.Fatalf("replayed card body is not the bare reason:\n%s", plain)
	}
	for _, unwanted := range []string{"tool peer_send:", "(peer_send)"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("replayed card body carries %q:\n%s", unwanted, plain)
		}
	}
}

// --- /peers (plan 199 §3.4) ---

// peersTestSession is the slice of Session /peers reads: the background
// conversations this process is still working on, and the messages waiting for
// this conversation. It also answers the peer directory, so a test can see that
// /peers does not ask it for a roster any more.
type peersTestSession struct {
	Session
	listing run.PeerListing
	err     error
	held    []process.HeldPeerMessage
	bg      []BackgroundConversation
}

func (s *peersTestSession) PeerListing(context.Context, string) (run.PeerListing, error) {
	return s.listing, s.err
}

func (s *peersTestSession) BackgroundConversations(string) []BackgroundConversation { return s.bg }

func (s *peersTestSession) HeldPeerMessages(string) []process.HeldPeerMessage { return s.held }

func (s *peersTestSession) ReleasePeerMessage(string) error { return nil }

func (s *peersTestSession) DenyPeerMessage(string) error { return nil }

// /peers lists the background conversations this process is still working on,
// then the messages waiting for this conversation, and only a waiting message
// has something to answer: the row that answers opens the held prompt.
func TestPeersListsBackgroundConversationsThenHeldMessagesAndAnswersOne(t *testing.T) {
	session := &peersTestSession{
		bg: []BackgroundConversation{{
			SessionID: "conv-bg",
			Title:     "batch run 41",
			Phase:     "running",
			Subagents: []BackgroundSubagent{{TaskID: "sub-1"}},
		}},
		held: []process.HeldPeerMessage{{
			MsgID: "held-1", FromName: "planner", Preview: "please look at line 12\nand the rest",
			Cause: event.PeerHoldCauseModeMismatch,
		}},
	}
	// The held message is the second row: after the background conversation.
	selector := &stubSelector{selectRichIdx: 1, selectRichOK: true}
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	cmds := newCommandController(session, renderer, selector, nil, "")
	var asked []process.HeldPeerMessage
	cmds.askHeldPeer = func(held process.HeldPeerMessage) { asked = append(asked, held) }

	if !cmds.handlePeers(context.Background(), "conv-1") {
		t.Fatal("/peers must be handled by the TUI")
	}
	items := selector.selectRichItems
	if len(items) != 2 {
		t.Fatalf("rows=%d want 2: %+v", len(items), items)
	}
	if items[0].Label != "batch run 41" || !strings.Contains(items[0].Description, "running") ||
		!strings.Contains(items[0].Description, "1 subagent") {
		t.Fatalf("background row=%+v want its title, phase and subagents", items[0])
	}
	if items[0].Category == items[1].Category {
		t.Fatalf("background conversations and held messages share the heading %q: the list is two halves", items[0].Category)
	}
	if items[1].Label != "Message from planner" || !strings.Contains(items[1].Description, "permission modes differ") {
		t.Fatalf("held row=%+v want the sender and why it waits", items[1])
	}
	if len(asked) != 1 || asked[0].MsgID != "held-1" {
		t.Fatalf("chosen held message=%+v want held-1 put to the person", asked)
	}
}

// /peers names no agent: the roster of agents is the footer's ⇄ panel, and an
// agent row here was a row whose Enter only closed the panel (owner
// 2026-12-12).
func TestPeersNamesNoAgent(t *testing.T) {
	session := &peersTestSession{
		listing: run.PeerListing{Peers: []run.PeerEntry{
			{Name: "builder", Status: "idle", Task: "waiting for review", Kind: "terminal", SameTree: true},
		}},
		held: []process.HeldPeerMessage{{MsgID: "held-1", FromName: "planner"}},
	}
	selector := &stubSelector{selectRichIdx: 0, selectRichOK: true}
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	cmds := newCommandController(session, renderer, selector, nil, "")
	asked := 0
	cmds.askHeldPeer = func(process.HeldPeerMessage) { asked++ }

	if !cmds.handlePeers(context.Background(), "conv-1") {
		t.Fatal("/peers must be handled by the TUI")
	}
	for _, item := range selector.selectRichItems {
		if strings.Contains(item.Label, "builder") || strings.Contains(item.Description, "same tree") {
			t.Fatalf("the panel names an agent: %+v", item)
		}
	}
	if len(selector.selectRichItems) != 1 {
		t.Fatalf("rows=%d want the one waiting message: %+v", len(selector.selectRichItems), selector.selectRichItems)
	}
}

// The /peers footer names the keys the panel has: Enter for the message
// waiting for the person, and no Enter key at all when the list holds none —
// a background conversation is stopped from the picker's own action, and a
// footer that promised Enter there promised a key that only closed the panel.
func TestPeersFooterNamesOnlyTheKeysItHas(t *testing.T) {
	held := []peerPanelItem{{
		item: SelectItem{Label: "Message from planner"},
		held: &process.HeldPeerMessage{MsgID: "held-1"},
	}}
	background := []peerPanelItem{{
		item:       SelectItem{Label: "batch run 41"},
		background: &BackgroundConversation{SessionID: "conv-bg"},
	}}

	waiting := &richPickerState{
		items: []SelectItem{{Label: "Message from planner"}}, selectable: []int{0},
		noFilter: true, keys: peersPickerKeys(held),
	}
	hint := stripANSIAll(waiting.panel("").layout(120, 0, 0, false).lines)
	want := "enter to answer the waiting message"
	if !strings.Contains(hint[len(hint)-1], want) {
		t.Fatalf("the footer = %q, want %q", hint[len(hint)-1], want)
	}

	stopping := &richPickerState{
		items: []SelectItem{{Label: "batch run 41"}}, selectable: []int{0},
		noFilter: true, keys: peersPickerKeys(background),
		actions: []FooterAction{{
			Label: "Stop the selected background conversation",
			Key:   "Ctrl+D",
			Kind:  FooterActionRemove,
		}},
	}
	lines := stripANSIAll(stopping.panel("").layout(120, 0, 0, false).lines)
	footer := lines[len(lines)-1]
	if strings.Contains(footer, "enter to") {
		t.Fatalf("the footer names an Enter key the panel does not have: %q", footer)
	}
	if !strings.Contains(footer, "ctrl+d to stop the selected background conversation") {
		t.Fatalf("the footer = %q, want the stop action named", footer)
	}
}

// Stopping a background conversation reopens the list on the row the stop
// happened at, not back on the first row.
func TestPeersStopKeepsCursor(t *testing.T) {
	session := &peersTestSession{
		bg: []BackgroundConversation{
			{SessionID: "conv-bg-1", Title: "batch run 41", Phase: "running"},
			{SessionID: "conv-bg-2", Title: "batch run 42", Phase: "running"},
		},
	}
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{},
		actionSteps: []actionStep{
			{action: FooterActionRemove, row: 1, ok: true},
			{ok: false},
		},
	}
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	cmds := newCommandController(session, renderer, selector, nil, "")
	if !cmds.handlePeers(context.Background(), "conv-1") {
		t.Fatal("/peers must be handled by the TUI")
	}
	if len(selector.actionDefaults) < 2 {
		t.Fatalf("/peers opened %d times, want the list shown again after the stop (defaults: %v)", len(selector.actionDefaults), selector.actionDefaults)
	}
	if got := selector.actionDefaults[1]; got != 1 {
		t.Fatalf("/peers reopened on row %d, want the stopped row 1", got)
	}
}

// Every row of /peers says how long ago the agent it names last said
// anything: the background conversation's own registration, and the held
// message's sender, in the same words the agent roster uses
// (owner 2026-12-12).
func TestPeersNamesHowLongEveryRowHasWaited(t *testing.T) {
	session := &peersTestSession{
		bg: []BackgroundConversation{{SessionID: "conv-bg", Title: "batch run 41", Phase: "running", ActiveAgo: "3m"}},
		held: []process.HeldPeerMessage{{
			MsgID: "held-1", FromName: "planner", SenderActiveAgo: "5m",
		}},
	}
	selector := &stubSelector{selectRichIdx: 0, selectRichOK: true}
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	cmds := newCommandController(session, renderer, selector, nil, "")
	if !cmds.handlePeers(context.Background(), "conv-1") {
		t.Fatal("/peers must be handled by the TUI")
	}
	items := selector.selectRichItems
	if len(items) != 2 {
		t.Fatalf("rows=%d want 2: %+v", len(items), items)
	}
	if !strings.Contains(items[0].Description, "3m") {
		t.Fatalf("the background row does not say how long it wrote nothing: %+v", items[0])
	}
	if !strings.Contains(items[1].Description, "5m") {
		t.Fatalf("the held row does not say how long its sender said nothing: %+v", items[1])
	}
}

// With no background conversation working and nothing waiting, /peers says so
// instead of opening an empty picker.
func TestPeersSaysWhenThereIsNothingToList(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	cmds := newCommandController(&peersTestSession{}, renderer, &stubSelector{}, nil, "")

	if !cmds.handlePeers(context.Background(), "conv-1") {
		t.Fatal("/peers must be handled by the TUI")
	}
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want one line saying there is nothing to list", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Title != "peers" || !strings.Contains(card.Content, "no peer message is waiting") {
		t.Fatalf("empty /peers card=%+v want the honest empty answer", card)
	}
	if strings.Contains(card.Content, "agent on this machine") {
		t.Fatalf("the empty answer still speaks of agents: %q", card.Content)
	}
}

// TestPeerCardHeaderDrawsOneDirectionalMark pins the peer letter's head: one
// glyph — the arrow that says the words arrived — and one sentence naming who
// wrote them. The system card's own ● in front of that arrow was a second icon
// saying nothing, and "peer" named the transport rather than the sender (owner
// 2026-11-05).
func TestPeerCardHeaderDrawsOneDirectionalMark(t *testing.T) {
	envelope := "<cross-session-message from=\"uds:/tmp/a.sock\" from-session=\"conv-peer-a\" from-name=\"builder\">\n" +
		"please review line 12\n</cross-session-message>"

	for _, tc := range []struct{ name, text, want string }{
		{"an envelope names its sender", envelope, "↘ Received a message from builder"},
		{"a row with no envelope names nobody", "plain words, no envelope", "↘ Received a message from another agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renderer := NewRenderer(nil, nil)
			renderer.EnableViewportMode()
			t.Cleanup(renderer.DisableViewportMode)

			row := state.WithMessageOrigin(
				state.MessagePartsJSON(llm.UserMessage(llm.Text(tc.text)), tc.text), state.MessageOriginPeer)
			replayTurnsToRenderer(renderer, []state.Message{{Role: "user", Content: tc.text, PartsJSON: row}})
			if len(renderer.vm.blocks) != 1 {
				t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
			}

			lines := renderFrameLines(renderer.vm.blocks[0].frame, 80, DiffThemeDark, 0)
			if len(lines) == 0 {
				t.Fatal("the letter drew no lines")
			}
			if got := stripAllANSI(lines[0]); got != tc.want {
				t.Fatalf("letter head = %q, want %q", got, tc.want)
			}
		})
	}
}

// The /model effort picker draws the wire value alone — the id the request
// carries, lower-cased — with the description column left empty and nothing
// marking which level the model row is configured with (owner 2026-12-03: the
// settings marker is not the user's business). An item that names no value keeps
// the plain label it always had.
func TestSlashModelEffortPickerRendersTheWebLabels(t *testing.T) {
	session := &fakeSession{}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	selector := &stubSelector{selectRichOK: false}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	picker := &turn.Picker{Command: "model-effort", Title: "Reasoning effort", Items: []turn.PickerItem{
		{Value: "b\n", Label: "none", ValueLabel: "none"},
		{Value: "c\n", Label: "high", ValueLabel: "high", Current: true},
		{Value: "d\n", Label: "xhigh", ValueLabel: "xhigh", Description: "out in the far column"},
	}}
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, picker)

	got := make([]SelectItem, len(selector.selectRichItems))
	copy(got, selector.selectRichItems)
	if len(got) != 3 {
		t.Fatalf("picker rows = %+v", got)
	}
	if got[0].Label != "none" {
		t.Fatalf("off row label = %q, want the wire value alone", got[0].Label)
	}
	if got[1].Label != "high" || got[1].Mark != "" {
		t.Fatalf("high row = %+v, want the wire value with nothing beside it", got[1])
	}
	if got[2].Label != "xhigh" {
		t.Fatalf("xhigh row label = %q, want the wire value, not the old display name", got[2].Label)
	}
	for i, item := range got {
		if item.Description != "" {
			t.Fatalf("row %d description = %q, want the single column the effort list draws", i, item.Description)
		}
	}
	if got := selector.selectRichDefaultIdx; got != 1 {
		t.Fatalf("picker opened on %d, want the item the conversation is pinned to (1)", got)
	}
}

// A subagent's report and a peer_send note ride the in-process agent-message
// element (pkg/process's subagentReportEnvelope, pkg/run's peerMessageText),
// and the card must read them the way a cross-session letter reads: the
// sender's roster key names it, and the report's own words — not the element
// they travelled in — are the body.
func TestReplayPeerRowAgentMessageNamesSenderAndDropsMarkup(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	text := "<agent-message from=\"subagent-0f4c9f2e-1b2a-4c3d-8e5f-6a7b8c9d0e1f\">\nYour subagent finished successfully.\n\nIts final report:\n\nprobe report\n</agent-message>"
	row := state.WithMessageOrigin(state.MessagePartsJSON(llm.UserMessage(llm.Text(text)), text), state.MessageOriginPeer)
	replayTurnsToRenderer(renderer, []state.Message{{Role: "user", Content: text, PartsJSON: row}})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	wantTitle := "Received a message from subagent-0f4c9f2e-1b2a-4c3d-8e5f-6a7b8c9d0e1f"
	if card.Kind != FrameSystem || card.Title != wantTitle {
		t.Fatalf("agent-message row kind=%s title=%q want a system card naming the sender", card.Kind, card.Title)
	}
	if card.Content != "Your subagent finished successfully.\n\nIts final report:\n\nprobe report" {
		t.Fatalf("agent-message row content=%q want the report's own words", card.Content)
	}
	if !card.MarkdownBody || card.Marker != "↘" {
		t.Fatalf("agent-message row marker=%q markdown=%v want the peer card's own mark and Markdown", card.Marker, card.MarkdownBody)
	}
}

// modelRemoveTestSession carries the /model Remove capability over the
// fakeSession base, the way configPanelTestSession carries /config's.
type modelRemoveTestSession struct {
	*fakeSession
	removes      []string
	reply        string
	refusal      string
	err          error
	nextPicker   *turn.Picker // answered once by ExecuteSurfaceSlash("/model")
	nextReply    string
	executeCalls int
}

func (s *modelRemoveTestSession) DeleteConfiguredModel(_ context.Context, id string) (string, error) {
	s.removes = append(s.removes, id)
	return s.reply, s.err
}

// ModelRemoveRefusal answers the pre-check; both fields together say what the
// config holds before anything is written.
func (s *modelRemoveTestSession) ModelRemoveRefusal(_ context.Context, _ string) (string, bool) {
	return s.refusal, s.refusal != ""
}

func (s *modelRemoveTestSession) ExecuteSurfaceSlash(ctx context.Context, sid, line string) (SlashOutcome, bool) {
	s.executeCalls++
	if line == "/model" {
		if p := s.nextPicker; p != nil {
			s.nextPicker = nil
			return SlashOutcome{Handled: true, Picker: p}, true
		}
		return SlashOutcome{Handled: true, Reply: s.nextReply}, true
	}
	return s.fakeSession.ExecuteSurfaceSlash(ctx, sid, line)
}

// modelPickerForRemove is the two-row /model list the Remove cases drive: both
// rows configured, the first one the row in force.
func modelPickerForRemove() *turn.Picker {
	return &turn.Picker{Command: "model", Title: "Model", Hint: "The model this agent runs on", Items: []turn.PickerItem{
		{Value: "llm-1", Label: "deepseek/deepseek-v4", Description: "https://api.deepseek.com/chat/completions", EndpointTail: "/chat/completions", Current: true},
		{Value: "llm-2", Label: "openai/gpt-5", Description: "https://api.openai.com/v1/chat/completions", EndpointTail: "/v1/chat/completions"},
	}}
}

// Keep on the removal confirmation changes nothing (plan 345): no delete, no
// choice applied, and the list comes back — the confirmation asks with Keep
// preselected, so Enter alone is not a deletion.
func TestModelPickerRemoveKeepChangesNothing(t *testing.T) {
	session := &modelRemoveTestSession{fakeSession: &fakeSession{}}
	renderer := NewRenderer(nil, nil)
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{richSteps: []richStep{{label: "Keep item", ok: true}}},
		actionSteps:      []actionStep{{action: FooterActionRemove, row: 0, ok: true}},
	}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	handled, _, _, _ := runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, modelPickerForRemove())

	require.True(t, handled)
	require.Empty(t, session.removes)
	require.Empty(t, session.choices)
	require.Equal(t, 0, session.executeCalls)
	// Keep is the preselected row, and to remove item is the danger row.
	require.Equal(t, []int{1}, selector.defaults)
	require.Len(t, selector.richItems, 1)
	require.Equal(t, "Remove item", selector.richItems[0][0].Label)
	require.True(t, selector.richItems[0][0].Danger)
	require.Equal(t, "Keep item", selector.richItems[0][1].Label)
	// The list re-opened on the same rows, and the exhausted script closed it.
	require.Len(t, selector.labels, 2)
	require.Len(t, selector.items[1], 2)
}

// Keeping a row in the removal confirmation reopens the list on the row the
// user was on, not back on the model in force.
func TestModelPickerRemoveKeepKeepsCursor(t *testing.T) {
	session := &modelRemoveTestSession{fakeSession: &fakeSession{}}
	renderer := NewRenderer(nil, nil)
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{richSteps: []richStep{{label: "Keep item", ok: true}}},
		actionSteps: []actionStep{
			{action: FooterActionRemove, row: 1, ok: true},
			{ok: false},
		},
	}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, modelPickerForRemove())

	require.Empty(t, session.removes)
	require.GreaterOrEqual(t, len(selector.actionDefaults), 2)
	require.Equal(t, 0, selector.actionDefaults[0])
	require.Equal(t, 1, selector.actionDefaults[1])
}

// Remove deletes the row under the cursor, says the reply, and re-opens the
// list on the table as it now stands (plan 345).
func TestModelPickerRemoveDeletesAndReopensTheList(t *testing.T) {
	session := &modelRemoveTestSession{
		fakeSession: &fakeSession{},
		reply:       "Removed deepseek/r1.",
		nextPicker: &turn.Picker{Command: "model", Title: "Model", Items: []turn.PickerItem{
			{Value: "llm-2", Label: "openai/gpt-5", Description: "https://api.openai.com/v1/chat/completions", EndpointTail: "/v1/chat/completions", Current: true},
		}},
	}
	renderer := NewRenderer(nil, nil)
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{richSteps: []richStep{{label: "Remove item", ok: true}}},
		actionSteps:      []actionStep{{action: FooterActionRemove, row: 0, ok: true}},
	}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, modelPickerForRemove())

	require.Equal(t, []string{"llm-1"}, session.removes)
	require.Contains(t, frameText(renderer), "Removed deepseek/r1.")
	require.Equal(t, 1, session.executeCalls)
	// Deleting is not selecting: no model choice reached the engine.
	require.Empty(t, session.choices)
	require.Len(t, selector.labels, 2)
	require.Len(t, selector.items[1], 1)
	require.Equal(t, "openai/gpt-5", selector.items[1][0].Label)
	// The footer names the key that works with and without the filter, and
	// the action serves rows — fireAction reports them only then.
	require.Equal(t, "Remove", selector.opts[0].FooterActions[0].Label)
	require.Equal(t, "Ctrl+D", selector.opts[0].FooterActions[0].Key)
	require.NotNil(t, selector.opts[0].FooterActions[0].RowActive)
}

// A row the configuration refuses answers at the click (plan 422): the
// confirmation never opens, nothing is written, and the list stays where the
// person left it.
func TestModelPickerRemoveRefusalAnswersAtTheClick(t *testing.T) {
	session := &modelRemoveTestSession{
		fakeSession: &fakeSession{},
		refusal:     "It is the default model of main; choose another default first.",
	}
	renderer := NewRenderer(nil, nil)
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{},
		actionSteps:      []actionStep{{action: FooterActionRemove, row: 0, ok: true}},
	}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, modelPickerForRemove())

	require.Contains(t, frameText(renderer), "It is the default model of main; choose another default first.")
	// No confirmation page, no delete, no re-read.
	require.Empty(t, selector.richItems)
	require.Empty(t, session.removes)
	require.Equal(t, 0, session.executeCalls)
	require.Empty(t, session.choices)
}

// A refusal the pre-check could not see still comes back from the write, as a
// sentence, and the list stays (plan 345).
func TestModelPickerRemoveServerRefusalKeepsTheList(t *testing.T) {
	session := &modelRemoveTestSession{
		fakeSession: &fakeSession{},
		reply:       "It is still referenced by subagent explore; point those settings elsewhere first.",
		nextPicker:  modelPickerForRemove(),
	}
	renderer := NewRenderer(nil, nil)
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{richSteps: []richStep{{label: "Remove item", ok: true}}},
		actionSteps:      []actionStep{{action: FooterActionRemove, row: 0, ok: true}},
	}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, modelPickerForRemove())

	require.Equal(t, []string{"llm-1"}, session.removes)
	require.Contains(t, frameText(renderer), "It is still referenced by subagent explore")
	require.Equal(t, 1, session.executeCalls)
	require.Empty(t, session.choices)
	// The refused row is still listed: the list re-opened with both rows.
	require.Len(t, selector.labels, 2)
	require.Len(t, selector.items[1], 2)
}

// A delete that fails is an error, not a sentence: it is printed and the
// picker closes (plan 345).
func TestModelPickerRemoveErrorExits(t *testing.T) {
	session := &modelRemoveTestSession{fakeSession: &fakeSession{}, err: errors.New("boom")}
	renderer := NewRenderer(nil, nil)
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{richSteps: []richStep{{label: "Remove item", ok: true}}},
		actionSteps:      []actionStep{{action: FooterActionRemove, row: 0, ok: true}},
	}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	handled, _, _, _ := runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, modelPickerForRemove())

	require.True(t, handled)
	require.Equal(t, []string{"llm-1"}, session.removes)
	require.Equal(t, 0, session.executeCalls)
	require.Empty(t, session.choices)
	require.Contains(t, frameText(renderer), "boom")
	// The failed delete closed the picker rather than re-opening it.
	require.Len(t, selector.labels, 1)
}

// Deleting the last row says the engine's own empty-table sentence and closes
// (plan 345): there is no list left to re-open.
func TestModelPickerRemoveLastRowSaysTheListIsEmpty(t *testing.T) {
	session := &modelRemoveTestSession{
		fakeSession: &fakeSession{},
		reply:       "Removed openai/gpt-5.",
		nextReply:   "This agent has no models configured.",
	}
	renderer := NewRenderer(nil, nil)
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{richSteps: []richStep{{label: "Remove item", ok: true}}},
		actionSteps:      []actionStep{{action: FooterActionRemove, row: 0, ok: true}},
	}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	picker := &turn.Picker{Command: "model", Title: "Model", Items: []turn.PickerItem{
		{Value: "llm-2", Label: "openai/gpt-5", Description: "https://api.openai.com/v1/chat/completions", EndpointTail: "/v1/chat/completions", Current: true},
	}}
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, picker)

	text := frameText(renderer)
	require.Contains(t, text, "Removed openai/gpt-5.")
	require.Contains(t, text, "This agent has no models configured.")
	require.Equal(t, 1, session.executeCalls)
	require.Empty(t, session.choices)
	require.Len(t, selector.labels, 1)
}

// Only the model list carries Remove: the effort list a chosen model offers in
// turn keeps the plain path (plan 345).
func TestModelPickerEffortListArmsNoRemove(t *testing.T) {
	session := &modelRemoveTestSession{fakeSession: &fakeSession{}}
	renderer := NewRenderer(nil, nil)
	selector := &actionPanelSelector{
		scriptedSelector: &scriptedSelector{richSteps: []richStep{{label: "high", ok: true}}},
	}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	picker := &turn.Picker{Command: "model-effort", Title: "Thinking level", Items: []turn.PickerItem{
		{Value: "high", Label: "high"},
		{Value: "low", Label: "low"},
	}}
	runSlashPicker(context.Background(), ctrl, renderer, nil, &streamState{sessionID: "s1"}, picker)

	require.Empty(t, selector.labels)
	require.Equal(t, []turn.SlashChoice{{Command: "model-effort", Value: "high"}}, session.choices)
}

// projectTypeFakeSession is a session that carries /project's two methods on top
// of the ordinary fake: the capability is optional, so the flow is tested
// against a session that asserts it and one that does not.
type projectTypeFakeSession struct {
	*fakeSession
	snapshot  ProjectTypeSnapshot
	stateErr  error
	written   []string
	reply     string
	setErr    error
	stateCall []string
}

func (f *projectTypeFakeSession) ProjectTypeState(ctx context.Context, sessionID string) (ProjectTypeSnapshot, error) {
	_, _ = ctx, sessionID
	f.stateCall = append(f.stateCall, sessionID)
	return f.snapshot, f.stateErr
}

func (f *projectTypeFakeSession) SetProjectType(ctx context.Context, sessionID, projectType string) (string, error) {
	_, _ = ctx, sessionID
	f.written = append(f.written, projectType)
	return f.reply, f.setErr
}

func projectTypeFrame(t *testing.T, renderer *Renderer, title string) (Frame, bool) {
	t.Helper()
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameSystem && block.frame.Title == title {
			return block.frame, true
		}
	}
	return Frame{}, false
}

// The words /project says are the design's, verbatim: the plan's copy table is
// the contract the terminal and the prototype share.
func TestProjectTypeCopy(t *testing.T) {
	unstarted := ProjectTypeSnapshot{ProjectID: "prj-1", Name: "monthly", ProjectType: state.ProjectTypeOffice}
	born := ProjectTypeSnapshot{ProjectID: "prj-1", Name: "monthly", ProjectType: state.ProjectTypeOffice, SessionType: state.ProjectTypeOffice, Born: true}
	batchScreen := ProjectTypeSnapshot{ProjectID: "prj-1", Name: "monthly", ProjectType: state.ProjectTypeBatch, SessionType: state.ProjectTypeBatch, Born: true}

	require.Equal(t, "this one has not started, so it takes the new type.", projectTypeScope(unstarted, false, state.ProjectTypeCoding))
	require.Equal(t, "this one keeps Office work.", projectTypeScope(born, false, state.ProjectTypeCoding))
	require.Equal(t, "this screen keeps replaying a batch execution.", projectTypeScope(batchScreen, false, state.ProjectTypeCoding))
	require.Equal(t,
		"this screen keeps replaying a batch execution; restart Forebrain Harness to start a Coding conversation.",
		projectTypeScope(batchScreen, true, state.ProjectTypeCoding))

	require.Equal(t,
		"Project type\nmonthly. A change reaches conversations started after it; this one has not started, so it takes the new type.",
		projectTypePickerLabel(unstarted))
	require.Equal(t,
		"Change project type\nChange monthly from Office work to Coding? Only conversations started after the change get the new type; this one keeps Office work.",
		projectTypeConfirmLabel(born, state.ProjectTypeCoding))
	require.Equal(t,
		"Change project type\nChange monthly from Office work to Batch runs? Only conversations started after the change get the new type; this one has not started, so it takes the new type. Batch projects take tasks created on the web; the terminal only views them.",
		projectTypeConfirmLabel(unstarted, state.ProjectTypeBatch))
	require.Equal(t,
		"Change project type\nChange monthly from Batch runs to Coding? Only conversations started after the change get the new type; this screen keeps replaying a batch execution; restart Forebrain Harness to start a Coding conversation. The task page and task notifications stop for this project; tasks already created stay readable.",
		projectTypeConfirmLabel(batchScreen, state.ProjectTypeCoding))

	require.Equal(t, "Project type is now Batch runs. Batch projects take tasks created on the web; the terminal only views them.",
		projectTypeReply(state.ProjectTypeOffice, false, state.ProjectTypeBatch))
	require.Equal(t, "Project type is now Batch runs. Batch projects take tasks created on the web; the terminal only views them. This conversation keeps Office work.",
		projectTypeReply(state.ProjectTypeOffice, true, state.ProjectTypeBatch))
	require.Equal(t, "Project type is now Office work. This conversation takes the new type when it starts.",
		projectTypeReply("", false, state.ProjectTypeOffice))
	require.Equal(t, "Project type is now Coding. Tasks already created stay readable. Restart Forebrain Harness to start a Coding conversation.",
		projectTypeReply(state.ProjectTypeBatch, true, state.ProjectTypeCoding))
	require.Equal(t, "Project type is now Coding. This conversation keeps Office work; /new starts a Coding conversation.",
		projectTypeReply(state.ProjectTypeOffice, true, state.ProjectTypeCoding))

	// A project with no name still reads as a sentence.
	require.Equal(t, "Project type\nprj-1. A change reaches conversations started after it; this one has not started, so it takes the new type.",
		projectTypePickerLabel(ProjectTypeSnapshot{ProjectID: "prj-1", ProjectType: state.ProjectTypeCoding}))
}

// A confirmed change writes once and answers one frame; the picker opens on the
// type in force and marks it.
func TestHandleProjectWritesAfterConfirmation(t *testing.T) {
	session := &projectTypeFakeSession{
		fakeSession: &fakeSession{},
		snapshot:    ProjectTypeSnapshot{ProjectID: "prj-1", Name: "monthly", ProjectType: state.ProjectTypeOffice},
		reply:       "Project type is now Coding. This conversation takes the new type when it starts.",
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	selector := &scriptedSelector{richSteps: []richStep{{label: "Coding", ok: true}, {label: "Yes, change to Coding", ok: true}}}
	ctrl := newCommandController(session, renderer, selector, nil, "")

	if !ctrl.handleProject("s1") {
		t.Fatal("/project must always answer")
	}
	require.Equal(t, []string{state.ProjectTypeCoding}, session.written)
	require.Len(t, selector.richLabels, 2)
	require.Contains(t, selector.richLabels[0], "Project type\nmonthly.")
	require.Equal(t, "Change project type", strings.SplitN(selector.richLabels[1], "\n", 2)[0])
	require.Len(t, selector.richItems[0], 3)
	require.Equal(t, "Office work ✓", selector.richItems[0][0].Label, "the type in force carries the mark")
	require.Equal(t, "Coding", selector.richItems[0][1].Label)
	frame, ok := projectTypeFrame(t, renderer, "project")
	require.True(t, ok)
	require.Equal(t, session.reply, frame.Content)
}

// Cancel is a no-op at both pages: nothing is written, nothing is said, and the
// picker comes back on the row the operator had chosen.
func TestHandleProjectCancelWritesNothing(t *testing.T) {
	session := &projectTypeFakeSession{
		fakeSession: &fakeSession{},
		snapshot:    ProjectTypeSnapshot{ProjectID: "prj-1", Name: "monthly", ProjectType: state.ProjectTypeOffice},
	}

	// Esc on the picker.
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	ctrl := newCommandController(session, renderer, &scriptedSelector{richSteps: []richStep{{ok: false}}}, nil, "")
	require.True(t, ctrl.handleProject("s1"))
	require.Empty(t, session.written)
	_, framed := projectTypeFrame(t, renderer, "project")
	require.False(t, framed)

	// Esc on the confirmation: back to the picker on the row just chosen, then
	// Esc there closes.
	selector := &scriptedSelector{richSteps: []richStep{{label: "Coding", ok: true}, {ok: false}, {ok: false}}}
	ctrl = newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	require.True(t, ctrl.handleProject("s1"))
	require.Empty(t, session.written)
	require.Len(t, selector.richLabels, 3)
	require.Contains(t, selector.richLabels[2], "Project type\nmonthly.")

	// "No, go back" is the same path.
	selector = &scriptedSelector{richSteps: []richStep{{label: "Coding", ok: true}, {label: "No, go back", ok: true}, {ok: false}}}
	ctrl = newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	require.True(t, ctrl.handleProject("s1"))
	require.Empty(t, session.written)

	// Choosing the type in force closes without a confirmation page at all.
	selector = &scriptedSelector{richSteps: []richStep{{label: "Office work", ok: true}}}
	ctrl = newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	require.True(t, ctrl.handleProject("s1"))
	require.Empty(t, session.written)
	require.Len(t, selector.richLabels, 1)
}

// A conversation with no project says so instead of opening a picker, and a
// session without the capability reports it rather than answering silence.
func TestHandleProjectWithoutAProjectOrTheCapability(t *testing.T) {
	session := &projectTypeFakeSession{fakeSession: &fakeSession{}}
	renderer := NewRenderer(nil, nil)
	selector := &scriptedSelector{}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	require.True(t, ctrl.handleProject("s1"))
	frame, ok := projectTypeFrame(t, renderer, "project")
	require.True(t, ok)
	require.Equal(t, "This conversation has no project.", frame.Content)
	require.Empty(t, selector.richLabels)

	plain := &fakeSession{}
	renderer = NewRenderer(nil, nil)
	ctrl = newCommandController(plain, renderer, selector, nil, "")
	require.True(t, ctrl.handleProject("s1"))
	require.NotEmpty(t, renderer.vm.blocks, "a session without the registry reports it")
}

// A write that failed before changing anything answers an error frame and no
// reply; one that changed the type but could not re-bind answers both.
func TestHandleProjectReportsAFailedWrite(t *testing.T) {
	session := &projectTypeFakeSession{
		fakeSession: &fakeSession{},
		snapshot:    ProjectTypeSnapshot{ProjectID: "prj-1", Name: "monthly", ProjectType: state.ProjectTypeOffice},
		setErr:      errors.New("project type was not changed: disk is full"),
	}
	renderer := NewRenderer(nil, nil)
	selector := &scriptedSelector{richSteps: []richStep{{label: "Coding", ok: true}, {label: "Yes, change to Coding", ok: true}}}
	ctrl := newCommandController(session, renderer, selector, nil, "")
	require.True(t, ctrl.handleProject("s1"))
	require.Len(t, session.written, 1)
	_, framed := projectTypeFrame(t, renderer, "project")
	require.False(t, framed, "a failed write sends no reply frame")
	require.NotEmpty(t, renderer.vm.blocks, "the error is on screen")

	// Changed, but re-bound failed: the reply still lands, beside the error.
	session.setErr = errors.New("project type changed, but the conversation's runtime was not re-bound: pool closed")
	session.reply = "Project type is now Coding. This conversation takes the new type when it starts."
	renderer = NewRenderer(nil, nil)
	selector = &scriptedSelector{richSteps: []richStep{{label: "Coding", ok: true}, {label: "Yes, change to Coding", ok: true}}}
	ctrl = newCommandController(session, renderer, selector, nil, "")
	require.True(t, ctrl.handleProject("s1"))
	frame, framed := projectTypeFrame(t, renderer, "project")
	require.True(t, framed)
	require.Equal(t, session.reply, frame.Content)
}

// The notice that a peer message for a finished subagent was forwarded to the
// dispatcher arrives as a row another session wrote, and it is neither a letter
// nor a receipt list: it is this process saying what it did with a message. Its
// card says that in a sentence (plan 420), live and on resume alike, and never
// the system-reminder prompt the model read.
func TestPeerOriginCardForwardedNote(t *testing.T) {
	note := "<system-reminder>\nA peer message addressed to your subagent builder arrived after that subagent finished, " +
		"so it is delivered to you. Decide whether to continue the subagent with subagent_continue or to answer the sender yourself.\n" +
		"</system-reminder>"

	card, ok := peerOriginCard(state.MessageOriginPeer, note)
	if !ok {
		t.Fatal("a forwarded notice drew no card")
	}
	if card.Kind != MsgKindSystem || card.Title != "Forwarded message" {
		t.Fatalf("forwarded notice card = %+v, want a system card titled Forwarded message", card)
	}
	want := "A peer message for builder arrived after that subagent finished; it was delivered to you."
	if card.Content != want {
		t.Fatalf("forwarded notice card content = %q, want %q", card.Content, want)
	}
	if !card.MarkdownBody {
		t.Fatalf("forwarded notice card = %+v, want a Markdown body", card)
	}

	// The same row read back from the transcript draws the same card: the
	// reader must not see one thing live and another on resume.
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	row := state.WithMessageOrigin(state.MessagePartsJSON(llm.UserMessage(llm.Text(note)), note), state.MessageOriginPeer)
	replayTurnsToRenderer(renderer, []state.Message{{Role: "user", Content: note, PartsJSON: row}})
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	replayed := renderer.vm.blocks[0].frame
	if replayed.Title != "Forwarded message" || replayed.Content != want {
		t.Fatalf("replayed forwarded notice = %+v, want the card the live one drew", replayed)
	}
}

// migrateFakeSession gives the command controller the three migrate calls the
// /migrate flow drives; the plain fakeSession has none of them.
type migrateFakeSession struct{ *fakeSession }

func (s *migrateFakeSession) BuildMigrateOptions(bool, string, string) *migrate.Options {
	return nil
}

func (s *migrateFakeSession) PreviewMigrationAsync(context.Context, *migrate.Options, func()) {}

func (s *migrateFakeSession) RunMigrationAsync(context.Context, *migrate.Options) {}

// TestMigrateNoSourcesMessageNamesEverySource pins the refusal a machine with no
// agent installed gets: every source by name and by default directory, so the
// message keeps telling the truth as sources are added.
func TestMigrateNoSourcesMessageNamesEverySource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.UserHomeDir reads USERPROFILE on Windows; the empty-HOME trick does not apply")
	}
	// Every root resolver falls back to os.UserHomeDir, which fails on an
	// empty HOME — the only way a test can hide a source home that really
	// exists on this machine.
	t.Setenv("HOME", "")
	t.Setenv("CLAUDE_HOME", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	// An empty HOME already makes the default directories unresolvable; the
	// explicit empties are the second lock on the same door.
	t.Setenv("QODERCN_CONFIG_DIR", "")
	t.Setenv("QODER_CONFIG_DIR", "")
	t.Setenv("ZCODE_STORAGE_DIR", "")

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	ctrl := newCommandController(&migrateFakeSession{fakeSession: &fakeSession{}}, renderer, &stubSelector{}, nil, "")
	if !ctrl.handleMigrate(context.Background(), "s-1") {
		t.Fatal("handleMigrate did not handle the command")
	}
	text := frameText(renderer)
	for _, want := range []string{"none of Claude Code (~/.claude)", "Codex (~/.codex)", "WorkBuddy (~/.workbuddy)", "Qoder CN (~/.qoder-cn)", "Qoder (~/.qoder)", "ZCode (~/.zcode)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("no-sources message missing %q:\n%s", want, text)
		}
	}
}

// Replay-path cases: they drive commands.go's replay renderer
// (renderReplayDeliverables, replayFrameDeliverables), so they sit beside
// commands_test.go's own tests.
// TestReplayShowsNoDeliverablesForFailedOrCancelledTurn pins the resumed
// conversation's half of the rule: the stored terminal event of a failed or
// cancelled run still carries its artifact rows (the record of what it wrote),
// and the replay must not draw them as the turn's delivery.
func TestReplayShowsNoDeliverablesForFailedOrCancelledTurn(t *testing.T) {
	artifacts := event.RunArtifacts{Artifacts: []event.Artifact{{
		ID: "art-1", Name: "report.md", Title: "Report", Kind: "markdown", RelPath: "report.md", Size: 32,
	}}}
	for _, tc := range []struct {
		name    string
		typ     string
		payload any
	}{
		{"failed", event.RunEventTurnError, event.TurnErrorPayload{Error: "HTTP 429", RunArtifacts: artifacts}},
		{"cancelled", event.RunEventTurnCancelled, event.TurnCancelledPayload{Message: "cancelled", RunArtifacts: artifacts}},
	} {
		payload, err := json.Marshal(tc.payload)
		if err != nil {
			t.Fatalf("%s: marshal: %v", tc.name, err)
		}
		rows := replayFrameDeliverables([]event.RunEvent{{Type: tc.typ, RunID: "run-1", Payload: payload}})["run-1"]
		if len(rows.rows) != 0 || !rows.withheld {
			t.Fatalf("%s: replay delivery = %#v, want no rows and the group withheld", tc.name, rows)
		}
	}
	// The completed run's rows still replay.
	payload, err := json.Marshal(event.TurnCompletedPayload{RunArtifacts: artifacts})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	rows := replayFrameDeliverables([]event.RunEvent{{Type: event.RunEventTurnCompleted, RunID: "run-1", Payload: payload}})["run-1"]
	if len(rows.rows) != 1 || rows.withheld {
		t.Fatalf("completed replay delivery = %#v, want the one delivered file", rows)
	}
}

// TestReplayCompletedEndingWinsOverAStrayError pins the run that recovered: a
// transient failure recorded beside the run's own completed ending does not
// withhold the delivery, whatever order the log holds the two events in.
func TestReplayCompletedEndingWinsOverAStrayError(t *testing.T) {
	artifacts := event.RunArtifacts{Artifacts: []event.Artifact{{ID: "art-1", Name: "report.md", RelPath: "report.md"}}}
	completedPayload, err := json.Marshal(event.TurnCompletedPayload{RunArtifacts: artifacts})
	if err != nil {
		t.Fatalf("marshal completed: %v", err)
	}
	errorPayload, err := json.Marshal(event.TurnErrorPayload{Error: "transient"})
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	completed := event.RunEvent{Type: event.RunEventTurnCompleted, RunID: "run-1", Payload: completedPayload}
	failed := event.RunEvent{Type: event.RunEventTurnError, RunID: "run-1", Payload: errorPayload}
	for _, order := range [][]event.RunEvent{{failed, completed}, {completed, failed}} {
		delivery := replayFrameDeliverables(order)["run-1"]
		if delivery.withheld || len(delivery.rows) != 1 {
			t.Fatalf("delivery = %#v, want the completed run's file delivered", delivery)
		}
	}
}

// TestReplayWithholdsTheGroupOfAFailedOrCancelledTurn is the resumed
// conversation's whole group: the turn presented files live and its stored
// ending was a failure or a cancel. Neither half of the group — what the
// present_files row carried, nor what the terminal event carried — is drawn.
// A completed ending still draws the union of both.
func TestReplayWithholdsTheGroupOfAFailedOrCancelledTurn(t *testing.T) {
	frameOnly := event.Artifact{ID: "art-topup", Name: "notes.txt", Title: "notes.txt", Kind: "text", RelPath: "out/notes.txt", Size: 12}
	for _, tc := range []struct {
		name       string
		typ        string
		payload    any
		wantGroups int
	}{
		{"failed", event.RunEventTurnError, event.TurnErrorPayload{Error: "HTTP 429", RunArtifacts: event.RunArtifacts{Artifacts: []event.Artifact{frameOnly}}}, 0},
		{"cancelled", event.RunEventTurnCancelled, event.TurnCancelledPayload{Message: "cancelled", RunArtifacts: event.RunArtifacts{Artifacts: []event.Artifact{frameOnly}}}, 0},
		{"completed", event.RunEventTurnCompleted, event.TurnCompletedPayload{RunArtifacts: event.RunArtifacts{Artifacts: []event.Artifact{frameOnly}}}, 1},
	} {
		payload, err := json.Marshal(tc.payload)
		if err != nil {
			t.Fatalf("%s: marshal: %v", tc.name, err)
		}
		turns := replayedDeliverableTurns(true, deliverableRows())
		events := []event.RunEvent{{Type: tc.typ, RunID: "run-1", Payload: payload}}
		renderer := NewRenderer(nil, nil)
		renderer.EnableViewportMode()
		replayTimelineWithWorkers(renderer, turns, events, &Reducer{}, nil, nil, testStepCards)
		groups := 0
		rows := 0
		for _, block := range renderer.vm.blocks {
			if block.frame.Kind == FrameDeliverables {
				groups++
				rows = len(block.frame.Deliverables)
			}
		}
		renderer.DisableViewportMode()
		if groups != tc.wantGroups {
			t.Fatalf("%s: replay drew %d deliverables groups, want %d", tc.name, groups, tc.wantGroups)
		}
		if tc.wantGroups == 1 && rows != len(deliverableRows())+1 {
			t.Fatalf("%s: replayed group holds %d rows, want the presented files plus the top-up", tc.name, rows)
		}
	}
}

// A reasoning row written before the provider's zero-width characters were
// cleaned holds a thinking block with nothing a reader can see: Kimi K3.1
// behind the QKey relay streams a whole block as word joiners. The card such
// a row drew was empty, so the row draws nothing at all.
func TestReplayReasoningRowWithNothingVisibleDrawsNoCard(t *testing.T) {
	joiner := string(rune(0x2060))
	parts := state.ReasoningPartsJSON(joiner, 5*time.Second)
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	replayTurnsToRenderer(renderer, []state.Message{
		{Role: "reasoning", Content: joiner, PartsJSON: parts, CreatedAt: 1780308000},
		{Role: "assistant", Content: "here is the answer", CreatedAt: 1780308000},
	})

	painted := stripANSI(strings.Join(renderViewport(&renderer.vm, 120, 24, 0, DiffThemeDark).lines, "\n"))
	if strings.Contains(painted, "Thought for") {
		t.Fatalf("replay drew a thinking card with nothing to show:\n%s", painted)
	}
	if !strings.Contains(painted, "here is the answer") {
		t.Fatalf("replay did not draw the answer:\n%s", painted)
	}
}

// A background process's exit note replays as its own card (plan 518): the one
// human reader in pkg/process unwraps the model-facing note, and the card says
// what ran and how it ended rather than painting the system-reminder wrapper.
func TestReplayDrawsAProcessExitAsItsCard(t *testing.T) {
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	logPath := filepath.Join(t.TempDir(), "7.log")
	if err := os.WriteFile(logPath, []byte("all tests passed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	note := process.ProcessExitNoteText(tool.ProcessExitInfo{
		ID: 7, PID: 99, Command: "make test", SessionID: "s1",
		LogPath: logPath, ExitCode: 2,
	})
	row := state.WithMessageOrigin(state.MessagePartsJSON(llm.UserMessage(llm.Text(note)), note), state.MessageOriginProcess)
	replayTurnsToRenderer(renderer, []state.Message{{Role: "user", Content: note, PartsJSON: row}})

	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Kind != FrameSystem || card.Title != "Background process failed" {
		t.Fatalf("process card kind=%s title=%q, want a system card for a failed process", card.Kind, card.Title)
	}
	if !strings.Contains(card.Content, "`make test`") || !strings.Contains(card.Content, "all tests passed") {
		t.Fatalf("process card content=%q, want the command and the bounded tail", card.Content)
	}
	if strings.Contains(card.Content, "system-reminder") || strings.Contains(card.Content, "Continue the task") {
		t.Fatalf("process card kept the model-facing note: %q", card.Content)
	}
	if !card.MarkdownBody {
		t.Fatalf("process card = %+v, want a Markdown body", card)
	}
}

// The live half of the same card: a process exit note delivered into the
// running turn draws through the same reader and title as the replay.
func TestDeliveredProcessExitInputDrawsItsCard(t *testing.T) {
	note := process.ProcessExitNoteText(tool.ProcessExitInfo{
		ID: 8, PID: 100, Command: "sleep 1; echo done", SessionID: "s1",
		LogPath: filepath.Join(t.TempDir(), "8.log"), ExitCode: 0,
	})
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredInputCards(renderer, []run.Input{{Text: note, Origin: state.MessageOriginProcess}})
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("blocks=%d want 1", len(renderer.vm.blocks))
	}
	card := renderer.vm.blocks[0].frame
	if card.Kind != FrameSystem || card.Title != "Background process exited" {
		t.Fatalf("live process card kind=%s title=%q, want a system card for a clean exit", card.Kind, card.Title)
	}
	if !strings.Contains(card.Content, "`sleep 1; echo done`") || !strings.Contains(card.Content, "0 — exited cleanly") {
		t.Fatalf("live process card content=%q, want the command and the clean exit sentence", card.Content)
	}
	if strings.Contains(card.Content, "system-reminder") {
		t.Fatalf("live process card kept the model-facing wrapper: %q", card.Content)
	}
}

// The /processes command (plan 520): the panel when the surface has one, a text
// listing of the engine's snapshot everywhere else.
// /processes is handled through the panel when the surface has one, and falls
// back to a text listing of the engine's snapshot everywhere else.
func TestHandleProcessesPanelAndTextFallback(t *testing.T) {
	session := newFakeProcessPanelSession()
	renderer := NewRenderer(nil, nil)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")

	opened := ""
	cmds.openPanel = func(kind string) bool {
		opened = kind
		return true
	}
	if !cmds.handleProcesses("s1") {
		t.Fatal("handleProcesses must be handled on the TUI")
	}
	if opened != "processes" {
		t.Fatalf("openPanel kind = %q, want processes", opened)
	}
	if session.reads != 0 {
		t.Fatalf("the panel path must leave the reading to openProcessesPanel, reads=%d", session.reads)
	}

	cmds.openPanel = nil
	if !cmds.handleProcesses("s1") {
		t.Fatal("the text fallback must still handle /processes")
	}
	if session.reads != 1 {
		t.Fatalf("text fallback reads = %d, want 1", session.reads)
	}
	var found bool
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameSystem && block.frame.Title == "processes" {
			found = true
			for _, want := range []string{"#1 pid 4242 npm run dev", "session sess-a", "#2 pid 4243 go run ./cmd/api"} {
				if !strings.Contains(block.frame.Content, want) {
					t.Fatalf("fallback frame missing %q:\n%s", want, block.frame.Content)
				}
			}
			if strings.Contains(block.frame.Content, "·") {
				t.Fatalf("processes fallback draws a middle-dot connector:\n%s", block.frame.Content)
			}
		}
	}
	if !found {
		t.Fatalf("the text fallback drew no processes frame: %#v", renderer.vm.blocks)
	}
}

// --- plan 521E: a replayed row draws its card from its facts alone; a row
// without usable facts draws nothing. ---

func replayFactsRowTestRow(t *testing.T, rowID int64, callID, content, metaJSON string, factsJSON string) state.Message {
	t.Helper()
	row := state.Message{
		RowID: rowID, Role: "tool", Content: content,
		PartsJSON: state.MessagePartsJSON(llm.ToolResultMessage(callID, llm.Text(content)), ""),
		CreatedAt: 101,
	}
	part := map[string]any{"type": "tool_display", "tool_meta_json": metaJSON}
	if factsJSON != "" {
		part["facts_json"] = factsJSON
	}
	display, err := json.Marshal([]map[string]any{part})
	if err != nil {
		t.Fatalf("marshal the row's display part: %v", err)
	}
	row.PartsJSON = strings.TrimSuffix(row.PartsJSON, "]") + "," + strings.TrimPrefix(string(display), "[")
	return row
}

func TestReplayFactsRowWithoutBodyDrawsItsCardFromFacts(t *testing.T) {
	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, ToolName: "read_file",
		Input:  map[string]any{"file_path": "/tmp/facts-row/a.go"},
		Output: map[string]any{"preview_text": "1|package main", "preview_kind": "file"},
	}
	factsJSON := string(tool.CardFactsJSON(evt))
	// The row's own content is the model-facing output the call produced —
	// the thing a replay must never put on the screen raw.
	row := replayFactsRowTestRow(t, 1, "call-1", `{"preview_text":"1|package main","preview_kind":"file"}`,
		`{"tool_name":"read_file","status":"completed"}`, factsJSON)
	callIndex := map[string]replayToolCall{
		"call-1": {name: "read_file", args: `{"file_path":"/tmp/facts-row/a.go"}`},
	}
	msg, _, ok := replayToolMessage(row, tool.ToolMeta{}, callIndex, nil, testStepCards)
	if !ok {
		t.Fatal("a facts row without a stored body must still replay a card")
	}
	if msg.Content == "" || !strings.Contains(msg.Content, "path: `/tmp/facts-row/a.go`") {
		t.Fatalf("facts row body must be the formatted read card: %q", msg.Content)
	}
	if !strings.Contains(msg.Content, "package main") {
		t.Fatalf("facts row body must show the read's content: %q", msg.Content)
	}
	if strings.Contains(msg.Content, "preview_kind") {
		t.Fatalf("facts row body must not be the raw model output: %q", msg.Content)
	}
	parsed, ok := tool.ParseCardFacts(msg.Facts)
	if !ok || parsed.Tool != "read_file" {
		t.Fatalf("facts row must carry its facts onto the card, got %s", msg.Facts)
	}
}

func TestReplayRowWithoutFactsDrawsNoCard(t *testing.T) {
	// A row carrying no card facts draws nothing: the v40 upgrade cleared the
	// historical rows that predate facts, and no legacy body is decoded into
	// a card (plan 521E).
	row := state.Message{
		RowID: 2, Role: "tool", Content: `{"model_facing":"raw output"}`,
		PartsJSON: state.MessagePartsJSON(llm.ToolResultMessage("call-2", llm.Text(`{"model_facing":"raw output"}`)), ""),
		CreatedAt: 101,
	}
	callIndex := map[string]replayToolCall{
		"call-2": {name: "read_file", args: `{"file_path":"/tmp/facts-row/b.go"}`},
	}
	if _, _, ok := replayToolMessage(row, tool.ToolMeta{}, callIndex, nil, testStepCards); ok {
		t.Fatal("a row with no card facts must draw no card")
	}
}

// resumedSameStepIDShellTurn builds the two rows one completed shell call of a
// run leaves in the transcript — the assistant row issuing it and the tool row
// answering it — under the given run id and call id. Two calls of two different
// runs may share the call id: providers that number calls per response, and the
// fake provider, restart their numbering on every turn.
func resumedSameStepIDShellTurn(t *testing.T, firstRow int64, callID, runID, command, output string) []state.Message {
	t.Helper()
	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: callID, ToolName: "shell",
		Input:  map[string]any{"command": command},
		Output: map[string]any{"stdout": output, "exit_code": float64(0)},
	}
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		t.Fatalf("marshal tool meta: %v", err)
	}
	toolBody := fmt.Sprintf(`{"stdout":%q,"exit_code":0}`, output)
	assistantParts := state.MessagePartsJSON(llm.AssistantMessage(nil, llm.ToolCall{
		ID:   callID,
		Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{
			Name:      "shell",
			Arguments: fmt.Sprintf(`{"command":%q}`, command),
		},
	}), "")
	return []state.Message{
		{RowID: firstRow, RunID: runID, Role: "assistant", PartsJSON: assistantParts, CreatedAt: 100},
		{
			RowID: firstRow + 1, RunID: runID, Role: "tool", ToolStepID: callID, Content: toolBody,
			PartsJSON:    factsToolParts(callID, toolBody, string(metaJSON), evt),
			ToolMetaJSON: string(metaJSON), CreatedAt: 101,
		},
	}
}

func replayedToolCards(renderer *Renderer) []Frame {
	var cards []Frame
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameTool {
			cards = append(cards, block.frame)
		}
	}
	return cards
}

// A resumed session whose two turns each called a tool under the same StepID
// must replay both calls as their own cards: the second turn's card must not
// replace the first turn's.
func TestResumedReplaySameStepIDToolCallsOfDifferentRunIDKeepTheirOwnCards(t *testing.T) {
	turns := append(
		resumedSameStepIDShellTurn(t, 1, "call_fake_0", "run-a", "echo one", "one"),
		resumedSameStepIDShellTurn(t, 3, "call_fake_0", "run-b", "echo two", "two")...,
	)
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)

	replayTimelineWithReducer(renderer, turns, nil, &Reducer{}, nil, testStepCards)

	cards := replayedToolCards(renderer)
	if len(cards) != 2 {
		t.Fatalf("tool cards = %d, want 2 (the later run replaced the earlier run's card): %#v", len(cards), cards)
	}
	if cards[0].RunID != "run-a" || !strings.Contains(cards[0].Content, "one") || strings.Contains(cards[0].Content, "two") {
		t.Fatalf("earlier run's card = %#v, want run-a's own result", cards[0])
	}
	if cards[1].RunID != "run-b" || !strings.Contains(cards[1].Content, "two") || strings.Contains(cards[1].Content, "one") {
		t.Fatalf("later run's card = %#v, want run-b's own result", cards[1])
	}
}

// After a resume replays an earlier turn's tool card, the new live turn runs
// under its own run id; a call that reuses the StepID of a replayed card must
// append a card for its own run and leave the replayed card untouched.
func TestResumedSessionLiveToolCardWithSameStepIDKeepsReplayedCard(t *testing.T) {
	turns := resumedSameStepIDShellTurn(t, 1, "call_fake_0", "run-a", "echo one", "one")
	renderer := NewRenderer(nil, nil)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	reducer := &Reducer{}
	replayTimelineWithReducer(renderer, turns, nil, reducer, nil, testStepCards)

	evt := tool.StepEvent{
		Kind: tool.StepKindToolCompleted, StepID: "call_fake_0", ToolName: "shell",
		Input:  map[string]any{"command": "echo two"},
		Output: map[string]any{"stdout": "two", "exit_code": float64(0)},
	}
	result := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "call_fake_0",
		ToolName:  "shell",
		Content:   "two",
		Summary:   "two",
		Facts:     tool.CardFactsJSON(evt),
		ToolMeta:  tool.BuildToolMeta(evt),
		ToolPhase: event.RunEventToolCompleted,
		RunID:     "run-b",
	}})
	for _, frame := range result.Frames {
		renderer.RenderFrame(frame)
	}

	cards := replayedToolCards(renderer)
	if len(cards) != 2 {
		t.Fatalf("tool cards = %d, want 2 (the live turn replaced the replayed card): %#v", len(cards), cards)
	}
	if cards[0].RunID != "run-a" || !strings.Contains(cards[0].Content, "one") || strings.Contains(cards[0].Content, "two") {
		t.Fatalf("replayed card was rewritten by the live turn: %#v", cards[0])
	}
	if cards[1].RunID != "run-b" || !strings.Contains(cards[1].Content, "two") {
		t.Fatalf("live turn's card = %#v, want run-b's own card", cards[1])
	}
}
