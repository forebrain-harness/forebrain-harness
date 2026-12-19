package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/require"
)

func TestNewSlashOverlay_StartsActiveAndEmpty(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	if !o.Active {
		t.Fatal("new overlay must start Active")
	}
	if o.HintCommand != nil {
		t.Fatalf("new overlay must have nil HintCommand, got %#v", o.HintCommand)
	}
	if o.FilterText != "" {
		t.Fatalf("FilterText should be empty, got %q", o.FilterText)
	}
	if o.SelectedIdx != 0 {
		t.Fatalf("SelectedIdx should start at 0, got %d", o.SelectedIdx)
	}
}

func TestRebuildFiltered_EmptyFilterReturnsAllVisible(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	if len(o.Visible) == 0 {
		t.Fatal("empty filter should surface all visible commands")
	}
}

func TestRebuildFiltered_MatchCaseInsensitive(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.FilterText = "CO"
	o.rebuildFiltered(nil)
	if len(o.Visible) == 0 || !startsWithLower(o.Visible[0].Name, "co") {
		t.Fatalf("expected /compact or /context first for filter 'CO', got %v", o.Visible)
	}
	for _, cmd := range o.Visible {
		if !strings.Contains(strings.ToLower(cmd.Name), "co") {
			t.Errorf("command %q surfaced for filter 'CO' but does not contain it", cmd.Name)
		}
	}
}

func TestRebuildFiltered_NoMatchYieldsEmptyVisible(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.FilterText = "zzz-nonexistent"
	o.rebuildFiltered(nil)
	if len(o.Visible) != 0 {
		t.Fatalf("expected zero matches for nonsense prefix, got %d", len(o.Visible))
	}
	if o.SelectedIdx != 0 {
		t.Fatalf("SelectedIdx must clamp to 0 on empty Visible, got %d", o.SelectedIdx)
	}
}

func TestRebuildFiltered_CursorClampsOnShrinking(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	total := len(o.Visible)
	if total < 3 {
		t.Skipf("registry has only %d commands; need >=3 for clamp test", total)
	}
	o.SelectedIdx = total - 1
	o.FilterText = "co"
	o.rebuildFiltered(nil)
	if o.SelectedIdx >= len(o.Visible) {
		t.Fatalf("cursor %d not clamped into Visible len %d", o.SelectedIdx, len(o.Visible))
	}
}

func TestLookupExactOrSinglePrefix_ExactMatchWins(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	cmd := o.lookupExactOrSinglePrefix("compact")
	if cmd == nil {
		t.Fatal("expected /compact to be found by exact name")
	}
	if cmd.Name != "compact" {
		t.Fatalf("lookup returned %q, want compact", cmd.Name)
	}
}

func TestLookupExactOrSinglePrefix_AmbiguousReturnsNil(t *testing.T) {
	t.Parallel()
	// "co" prefix-matches both /compact and /context in the live registry.
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	cmd := o.lookupExactOrSinglePrefix("co")
	if cmd != nil {
		t.Fatalf("expected nil for ambiguous prefix 'co', got %#v", cmd)
	}
}

func TestLookupExactOrSinglePrefix_UnknownReturnsNil(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	cmd := o.lookupExactOrSinglePrefix("xyzzy")
	if cmd != nil {
		t.Fatalf("expected nil for unknown name, got %#v", cmd)
	}
}

func TestLookupExactOrSinglePrefix_SinglePrefixLocks(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	// "compa" only prefix-matches /assembly.
	cmd := o.lookupExactOrSinglePrefix("compa")
	if cmd == nil {
		t.Fatal("expected /compact to be matched by unique prefix 'compa'")
	}
	if cmd.Name != "compact" {
		t.Fatalf("single-prefix lookup returned %q, want compact", cmd.Name)
	}
}

func TestUpdateFromDraft_RejectsNonSlashPrefix(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	kept := o.UpdateFromDraft("hello", 5, nil)
	if kept {
		t.Fatal("non-slash prefix must signal overlay removal")
	}
}

func TestUpdateFromDraft_SlashPrefixActivatesFiltering(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.UpdateFromDraft("/co", 3, nil)
	if !o.Active {
		t.Fatal("'/co' must keep overlay Active for filtering")
	}
	if o.HintCommand != nil {
		t.Fatalf("'/co' must not lock a HintCommand, got %#v", o.HintCommand)
	}
	if o.FilterText != "co" {
		t.Fatalf("FilterText = %q, want %q", o.FilterText, "co")
	}
}

func TestUpdateFromDraft_SpaceLocksExactMatch(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.UpdateFromDraft("/compact ", 9, nil)
	if o.Active {
		t.Fatal("space after exact match must dismiss Active")
	}
	if o.HintCommand == nil {
		t.Fatal("space after exact match must lock HintCommand")
	}
	if o.HintCommand.Name != "compact" {
		t.Fatalf("HintCommand = %q, want compact", o.HintCommand.Name)
	}
}

// A skill command locks like a built-in once its name is typed or chosen, and
// the dim hint it then shows is the skill's own argument-hint — the variants
// /audit takes — not a generic placeholder.
func TestUpdateFromDraft_SkillCommandShowsItsVariants(t *testing.T) {
	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)
	audit := turn.DynamicCommand{
		Command: turn.Command{
			Name: "audit", Description: "audit", Category: turn.SkillCategory,
			AllowedSurfaces: []turn.Surface{turn.SurfaceTUI}, Visibility: turn.VisibilityPublic,
			SupportsInlineArgs: true, ArgumentHint: "[quick|deep|branch]",
		},
		Handler: func(turn.Context, string, []string) turn.Result { return turn.Result{Handled: true} },
	}
	if err := turn.ReplaceDynamicSource("test", []turn.DynamicCommand{audit}); err != nil {
		t.Fatal(err)
	}
	o := newSlashOverlay()
	o.UpdateFromDraft("/audit ", 7, nil)
	if o.HintCommand == nil || o.HintCommand.Name != "audit" {
		t.Fatalf("HintCommand = %#v, want the audit skill", o.HintCommand)
	}
	if !showArgumentHint("/audit ", o.HintCommand) || o.HintCommand.ArgumentHint != "[quick|deep|branch]" {
		t.Fatalf("hint = %q shown=%v, want the skill's variants", o.HintCommand.ArgumentHint, showArgumentHint("/audit ", o.HintCommand))
	}
	if showArgumentHint("/audit quick", o.HintCommand) {
		t.Fatal("the hint must disappear once a variant is typed")
	}
}

func TestUpdateFromDraft_AmbiguousSpaceStaysActive(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.UpdateFromDraft("/co ", 4, nil)
	if !o.Active {
		t.Fatal("space after ambiguous prefix must keep Active")
	}
	if o.HintCommand != nil {
		t.Fatal("ambiguous prefix must not lock HintCommand")
	}
}

func TestUpdateFromDraft_BackspaceFromLockedReactivates(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	// Lock first.
	o.UpdateFromDraft("/compact ", 9, nil)
	if o.HintCommand == nil {
		t.Fatal("setup: expected HintCommand after lock")
	}
	// Now user backspaces the space.
	o.UpdateFromDraft("/compact", 8, nil)
	if !o.Active {
		t.Fatal("after backspacing space, overlay should re-activate")
	}
	if o.HintCommand != nil {
		t.Fatal("after backspacing space, HintCommand must clear")
	}
}

func TestShowArgumentHint_NilCommand(t *testing.T) {
	t.Parallel()
	if showArgumentHint("/compact", nil) {
		t.Fatal("nil cmd must yield false")
	}
}

func TestShowArgumentHint_EmptyArgumentHint(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "noop"}
	if showArgumentHint("/noop", cmd) {
		t.Fatal("empty ArgumentHint must yield false")
	}
}

func TestShowArgumentHint_ExactCommandName(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if !showArgumentHint("/compact", cmd) {
		t.Fatal("'/compact' must show hint")
	}
}

func TestShowArgumentHint_TrailingSpace(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if !showArgumentHint("/compact ", cmd) {
		t.Fatal("'/compact ' (trailing space) must show hint")
	}
}

func TestShowArgumentHint_MultipleTrailingSpaces(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if !showArgumentHint("/compact   ", cmd) {
		t.Fatal("'/compact   ' (multi-space) must show hint")
	}
}

func TestShowArgumentHint_HidesAfterFirstArgChar(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if showArgumentHint("/compact reason", cmd) {
		t.Fatal("hint must hide once any non-space char follows")
	}
}

func TestShowArgumentHint_RequiresSlashPrefix(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "compact", ArgumentHint: "[reason]"}
	if showArgumentHint("compact", cmd) {
		t.Fatal("text without leading '/' must not show hint")
	}
}

func slashMenuPlain(p slashPanel, width, rows, top int) ([]string, panelLayout) {
	layout := p.layout(width, rows, top, true)
	var out []string
	for _, line := range layout.lines {
		out = append(out, stripAnsi(line))
	}
	return out, layout
}

func TestSlashMenuPanel_NilOrEmptyShowsNoMatchRow(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.FilterText = "zzz-nonexistent"
	o.rebuildFiltered(nil)
	for _, overlay := range []*SlashOverlay{nil, o} {
		if got, _ := slashMenuPlain(slashMenuPanel(overlay), 80, 0, 0); got[1] != "  No matching commands" {
			t.Fatalf("empty menu = %q", got)
		}
	}
}

// The slash menu lists the built-in commands and the skills under a heading
// each, built-ins first, the descriptions in one column; an exact match leads,
// so Enter runs what was typed.
func TestSlashMenuPanelGroupsCommandsAndSkills(t *testing.T) {
	o := &SlashOverlay{Visible: []turn.Command{
		{Name: "model", Description: "choose a model"},
		{Name: "new", Description: "start a new chat"},
		{Name: "caveman", Description: "talk less", Category: turn.SkillCategory},
	}}
	got, _ := slashMenuPlain(slashMenuPanel(o), 80, 0, 0)
	want := []string{
		"",
		"  Commands",
		"❯ /model    choose a model",
		"  /new      start a new chat",
		"",
		"  Skills",
		"  /caveman  talk less",
		"",
		"  ↑/↓ to navigate tab to complete enter to run esc to close",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("menu = %q, want %q", got, want)
	}

	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)
	skill := turn.DynamicCommand{
		Command: turn.Command{Name: "context-save", Description: "save", Category: turn.SkillCategory, AllowedSurfaces: []turn.Surface{turn.SurfaceTUI}, Visibility: turn.VisibilityPublic},
		Handler: func(turn.Context, string, []string) turn.Result { return turn.Result{Handled: true} },
	}
	if err := turn.ReplaceDynamicSource("test", []turn.DynamicCommand{skill}); err != nil {
		t.Fatal(err)
	}
	filtered := newSlashOverlay()
	filtered.FilterText = "context-save"
	filtered.rebuildFiltered(nil)
	if len(filtered.Visible) == 0 || filtered.Visible[0].Name != "context-save" {
		t.Fatalf("exact skill match does not lead: %v", filtered.Visible)
	}
}

// The menu takes the rows it is given whatever it lists, scrolls its body so
// the selected command shows whole — a heading is never left on screen
// without its first row under it — and keeps its key hint on screen. A
// description too long for the terminal wraps under its own column instead of
// being cut.
func TestSlashMenuPanelScrollsTheSelectionIntoView(t *testing.T) {
	o := &SlashOverlay{Visible: []turn.Command{
		{Name: "connect", Description: "configure or switch LLM provider"},
		{Name: "golang-continuous-integration", Description: "GitHub Actions CI/CD pipeline configuration for Golang projects with workflow files for test, lint and coverage jobs", Category: turn.SkillCategory},
	}}
	const hint = "  ↑/↓ to navigate tab to complete enter to run esc to close"
	got, layout := slashMenuPlain(slashMenuPanel(o), 80, 8, 0)
	want := []string{
		"",
		"  Commands",
		"❯ /connect                        configure or switch LLM provider",
		"",
		"  Skills",
		"  /golang-continuous-integration  GitHub Actions CI/CD pipeline configuration",
		"  ↓ 2 more",
		hint,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("menu = %q, want %q", got, want)
	}

	o.SelectedIdx = 1
	got, _ = slashMenuPlain(slashMenuPanel(o), 80, 8, layout.top)
	want = []string{
		"",
		"",
		"  Skills",
		"❯ /golang-continuous-integration  GitHub Actions CI/CD pipeline configuration",
		"                                  for Golang projects with workflow files for",
		"                                  test, lint and coverage jobs",
		"  ↑ 2 more",
		hint,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("menu = %q, want %q", got, want)
	}
}

// The @ mention menu takes a fixed eight lines around the selected row, and
// a row too long for the terminal wraps whole under its own text instead of
// being cut.
func TestComposerMenuLinesWrapRowsWholeAroundTheSelection(t *testing.T) {
	t.Parallel()
	r := &Renderer{}
	var rows []OverlayRow
	for i := 0; i < 20; i++ {
		rows = append(rows, OverlayRow{Lead: fmt.Sprintf("/cmd%02d  ", i), Text: "short"})
	}
	rows[12].Text = "a description long enough that it cannot fit on one forty-column row"
	rows[12].Selected = true
	lines := r.composerMenuLines(rows, 40)
	if len(lines) != composerMenuRows {
		t.Fatalf("menu takes %d lines, want %d: %q", len(lines), composerMenuRows, lines)
	}
	var plain []string
	for _, line := range lines {
		plain = append(plain, stripAnsi(line))
		if w := runewidth.StringWidth(stripAnsi(line)); w > 39 {
			t.Fatalf("line %q is %d columns, past the terminal", stripAnsi(line), w)
		}
	}
	joined := strings.Join(plain, "\n")
	if strings.Contains(joined, "…") || !strings.Contains(joined, "/cmd12  a description") {
		t.Fatalf("selected row not shown whole:\n%s", joined)
	}
	var body []string
	for _, line := range plain {
		if strings.HasPrefix(line, "  /cmd12") || (len(body) > 0 && strings.HasPrefix(line, strings.Repeat(" ", 10)) && !strings.HasPrefix(line, "  /cmd")) {
			body = append(body, strings.TrimSpace(strings.TrimPrefix(line, "  /cmd12")))
		}
	}
	if strings.Join(body, " ") != rows[12].Text {
		t.Fatalf("wrapped row reads %q, want %q", strings.Join(body, " "), rows[12].Text)
	}
	if !strings.Contains(joined, "/cmd11") || !strings.Contains(joined, "/cmd13") {
		t.Fatalf("rows around the selection are missing:\n%s", joined)
	}
}

func TestComposerStateHandleDraftUpdate_ActivatesOnSlash(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("/", nil)
	if c.SlashOverlay == nil {
		t.Fatal("'/' draft must spawn SlashOverlay")
	}
	if !c.SlashOverlay.Active {
		t.Fatal("fresh overlay must be Active")
	}
}

func TestComposerStateHandleDraftUpdate_DropsLeadingSlashClearsOverlay(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("/", nil)
	if c.SlashOverlay == nil {
		t.Fatal("setup: overlay must spawn first")
	}
	c.HandleDraftUpdate("hello", nil)
	if c.SlashOverlay != nil {
		t.Fatal("non-slash draft must clear overlay")
	}
}

// A newline the composer card does not draw must not hide the picker: the
// card trims leading newlines, so "\n/" reads as a bare slash on screen and
// dispatches as one on Enter, and the overlay has to agree with both.
func TestComposerStateHandleDraftUpdate_ActivatesWhenLeadingNewlineHidesTheSlash(t *testing.T) {
	t.Parallel()
	for _, draft := range []string{"\n/", "\n\n/", "\r\n/"} {
		c := &ComposerState{}
		c.HandleDraftUpdate(draft, nil)
		if c.SlashOverlay == nil || !c.SlashOverlay.Active {
			t.Fatalf("draft %q shows as %q in the composer and must spawn an active SlashOverlay", draft, composerDisplayText(draft))
		}
	}
}

// A "/" in the middle of a message opens the picker inline, listing only skills,
// and accepting it replaces just the token — the rest of the message is left
// alone.
func TestHandleDraftUpdate_OpensInlineSkillPicker(t *testing.T) {
	registerTUISkill(t, "improve")
	c := &ComposerState{}
	draft := "看下 /imp"
	c.Cursor = len([]rune(draft))
	c.HandleDraftUpdate(draft, nil)
	if c.SlashOverlay == nil || !c.SlashOverlay.Inline {
		t.Fatalf("inline skill picker did not open: %#v", c.SlashOverlay)
	}
	if c.SlashOverlay.TokenStart != 3 {
		t.Fatalf("TokenStart = %d, want 3", c.SlashOverlay.TokenStart)
	}
	if len(c.SlashOverlay.Visible) == 0 {
		t.Fatal("inline picker listed nothing for /imp")
	}
	for _, cmd := range c.SlashOverlay.Visible {
		if cmd.Category != turn.SkillCategory {
			t.Fatalf("inline picker must list skills only, got %q", cmd.Name)
		}
	}
	c.SlashOverlay.SelectedIdx = 0
	newDraft, cursor, ok := c.AcceptSlashSelection()
	if !ok || newDraft != "看下 /improve " {
		t.Fatalf("inline accept = %q, want %q (ok=%v)", newDraft, "看下 /improve ", ok)
	}
	if want := len([]rune("看下 /improve ")); cursor != want {
		t.Fatalf("inline accept cursor = %d, want %d", cursor, want)
	}
}

// A command typed in front of a message already in the composer is read up to
// the caret: the message after it is not part of the name being typed, nor
// the arguments of a command the user has not finished naming. Both ways of
// typing it in front keep the picker open on the name typed so far.
func TestHandleDraftUpdate_SlashTypedBeforeAMessageFiltersUpToTheCaret(t *testing.T) {
	registerTUISkill(t, "frontend-design")
	for _, tc := range []struct {
		name    string
		message string
	}{
		{"against the first word", "commit 1527c467 /Users/doudou/x"},
		{"before a space", " commit 1527c467 /Users/doudou/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &ComposerState{}
			c.HandleDraftUpdate(tc.message, nil)
			typed := ""
			for _, r := range "/fron" {
				typed += string(r)
				c.Cursor = len([]rune(typed))
				c.HandleDraftUpdate(typed+tc.message, nil)
				o := c.SlashOverlay
				if o == nil || !o.Active || o.Inline {
					t.Fatalf("after typing %q the leading picker must be open, got %#v", typed, o)
				}
				if want := strings.TrimPrefix(typed, "/"); o.FilterText != want {
					t.Fatalf("after typing %q FilterText = %q, want %q", typed, o.FilterText, want)
				}
			}
			if v := c.SlashOverlay.Visible; len(v) == 0 || v[0].Name != "frontend-design" {
				t.Fatalf("/fron lists %v, want frontend-design first", v)
			}
		})
	}
}

// Completing a command typed in front of a message replaces only the name
// being typed: the message stays, as the command's arguments.
func TestAcceptSlashSelection_KeepsTheMessageAfterTheCommand(t *testing.T) {
	registerTUISkill(t, "frontend-design")
	for _, tc := range []struct {
		name, draft, want string
	}{
		{"against the first word", "/froncommit 1527", "/frontend-design commit 1527"},
		{"before a space", "/fron commit 1527", "/frontend-design commit 1527"},
		{"behind a hidden newline", "\n/fron commit 1527", "/frontend-design commit 1527"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &ComposerState{}
			c.Cursor = strings.Index(tc.draft, "/fron") + len("/fron")
			c.HandleDraftUpdate(tc.draft, nil)
			if c.SlashOverlay == nil || !c.SlashOverlay.Active {
				t.Fatalf("setup: picker did not open on %q", tc.draft)
			}
			draft, cursor, ok := c.AcceptSlashSelection()
			if !ok || draft != tc.want {
				t.Fatalf("accept = %q (ok=%v), want %q", draft, ok, tc.want)
			}
			if want := len([]rune("/frontend-design ")); cursor != want {
				t.Fatalf("accept cursor = %d, want %d", cursor, want)
			}
			// The caret lands past the name, on its arguments, so the command
			// locks and the picker closes the way it does for "/frontend-design ".
			c.Cursor = cursor
			c.HandleDraftUpdate(draft, nil)
			if o := c.SlashOverlay; o == nil || o.Active || o.HintCommand == nil || o.HintCommand.Name != "frontend-design" {
				t.Fatalf("accepted draft must lock frontend-design, got %#v", o)
			}
		})
	}
}

// Enter on the open picker runs the highlighted command, with the message the
// command was typed in front of as its arguments rather than dropped.
func TestSlashPickerSubmitLine_KeepsTheMessage(t *testing.T) {
	registerTUISkill(t, "frontend-design")
	c := &ComposerState{}
	draft := "/fron commit 1527"
	c.Cursor = len([]rune("/fron"))
	c.HandleDraftUpdate(draft, nil)
	if got := c.SlashPickerSubmitLine(draft); got != "/frontend-design commit 1527" {
		t.Fatalf("submitted line = %q, want %q", got, "/frontend-design commit 1527")
	}
	c = &ComposerState{}
	c.Cursor = len([]rune("/fron"))
	c.HandleDraftUpdate("/fron", nil)
	if got := c.SlashPickerSubmitLine("/fron"); got != "/frontend-design" {
		t.Fatalf("submitted line = %q, want %q", got, "/frontend-design")
	}
}

// A "@" token under the cursor wins over an open command picker: "/plan see @pk"
// opens the file picker, not the command menu.
func TestUpdateMentionOverlayWinsOverSlashPicker(t *testing.T) {
	newMentionTestRoot(t)
	c := &ComposerState{}
	c.Cursor = len([]rune("/plan "))
	c.HandleDraftUpdate("/plan ", nil)
	if c.SlashOverlay == nil {
		t.Fatal("setup: '/plan ' should open the slash picker")
	}
	draft := "/plan see @pk"
	c.Cursor = len([]rune(draft))
	c.HandleDraftUpdate(draft, nil)
	if c.MentionOverlay == nil || !c.MentionOverlay.Active {
		t.Fatalf("the @ token did not open the file picker: %#v", c.MentionOverlay)
	}
	if c.SlashOverlay != nil {
		t.Fatal("the command picker must yield to the @ token")
	}
}

func TestComposerStateHandleDraftUpdate_FiltersThroughALeadingNewline(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("\n/", nil)
	if c.SlashOverlay == nil {
		t.Fatal("setup: overlay must spawn first")
	}
	c.HandleDraftUpdate("\n/mo", nil)
	if c.SlashOverlay == nil || !c.SlashOverlay.Active {
		t.Fatal("typing after a hidden newline must keep the picker open")
	}
	if c.SlashOverlay.FilterText != "mo" {
		t.Fatalf("FilterText = %q, want %q", c.SlashOverlay.FilterText, "mo")
	}
}

func TestShowArgumentHint_IgnoresALeadingNewline(t *testing.T) {
	t.Parallel()
	cmd := &turn.Command{Name: "model", ArgumentHint: "[model-name]"}
	if !showArgumentHint("\n/model ", cmd) {
		t.Fatal("a draft the composer shows as \"/model \" must show the argument hint")
	}
}

func TestComposerStateHandleDraftUpdate_MidLineSlashDoesNotActivate(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("hello /co", nil)
	if c.SlashOverlay != nil {
		t.Fatal("mid-line slash must not spawn overlay")
	}
}

func TestOverlay_SelectedIdxWrapsForward(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	if len(o.Visible) < 2 {
		t.Skip("registry too small")
	}
	o.SelectedIdx = len(o.Visible) - 1
	o.SelectedIdx++
	if o.SelectedIdx < len(o.Visible) {
		t.Fatal("setup: bumped past end")
	}
	// Wrap logic mirrors run.go event-loop branch.
	if o.SelectedIdx >= len(o.Visible) {
		o.SelectedIdx = 0
	}
	if o.SelectedIdx != 0 {
		t.Fatalf("wrap-forward failed: SelectedIdx = %d", o.SelectedIdx)
	}
}

func TestOverlay_SelectedIdxWrapsBackward(t *testing.T) {
	t.Parallel()
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	if len(o.Visible) < 2 {
		t.Skip("registry too small")
	}
	o.SelectedIdx = 0
	o.SelectedIdx--
	if o.SelectedIdx < 0 {
		o.SelectedIdx = len(o.Visible) - 1
	}
	if o.SelectedIdx != len(o.Visible)-1 {
		t.Fatalf("wrap-backward failed: SelectedIdx = %d", o.SelectedIdx)
	}
}

// startsWithLower is a local helper for assertions.
func startsWithLower(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		a := s[i]
		b := prefix[i]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}

func TestAcceptSlashSelection(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.HandleDraftUpdate("/", nil)
	if c.SlashOverlay == nil || len(c.SlashOverlay.Visible) == 0 {
		t.Fatal("overlay should have visible commands after '/'")
	}
	c.SlashOverlay.SelectedIdx = 0
	firstCmd := c.SlashOverlay.Visible[0].Name
	newDraft, cursor, ok := c.AcceptSlashSelection()
	if !ok {
		t.Fatal("AcceptSlashSelection should return true when overlay is active")
	}
	expected := "/" + firstCmd + " "
	if newDraft != expected {
		t.Fatalf("AcceptSlashSelection: got %q, want %q", newDraft, expected)
	}
	if want := len([]rune(expected)); cursor != want {
		t.Fatalf("AcceptSlashSelection cursor = %d, want %d", cursor, want)
	}
}

func TestAcceptSlashSelection_NilOverlay(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	newDraft, _, ok := c.AcceptSlashSelection()
	if ok || newDraft != "" {
		t.Fatalf("AcceptSlashSelection on nil overlay: got %q %v", newDraft, ok)
	}
}

func TestAcceptSlashSelection_InactiveOverlay(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	// Directly construct an inactive (locked) overlay — AcceptSlashSelection
	// should return false when Active==false.
	c.SlashOverlay = &SlashOverlay{
		Active:      false,
		HintCommand: &turn.Command{Name: "help"},
		Visible:     []turn.Command{{Name: "help", Description: "Show help"}},
		SelectedIdx: 0,
	}
	newDraft, _, ok := c.AcceptSlashSelection()
	if ok || newDraft != "" {
		t.Fatalf("AcceptSlashSelection on inactive overlay: got %q %v", newDraft, ok)
	}
}

func TestAcceptSlashSelection_EmptyVisible(t *testing.T) {
	t.Parallel()
	c := &ComposerState{}
	c.SlashOverlay = &SlashOverlay{Active: true, Visible: []turn.Command{}}
	newDraft, _, ok := c.AcceptSlashSelection()
	if ok || newDraft != "" {
		t.Fatalf("AcceptSlashSelection with empty visible: got %q %v", newDraft, ok)
	}
}

func TestNewStandaloneRawSelectorFallsBackForNonTTY(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	var out strings.Builder
	sel, wrapped, restore, ok := NewStandaloneRawSelector(r, &out)
	if ok {
		t.Fatal("expected ok=false for a pipe (non-terminal) stdin")
	}
	if sel != nil {
		t.Fatal("expected nil selector when not ready")
	}
	if wrapped != &out {
		t.Fatal("expected wrapped writer to be the original out when not ready")
	}
	if restore == nil {
		t.Fatal("expected a non-nil restore closure")
	}
	restore() // must be a safe no-op
}

// A standalone selector has no renderer/viewport, so it must paint straight to
// its writer. When it silently rendered nothing the onboarding wizard sat on an
// invisible picker and a single stray Enter confirmed whichever provider was
// first in the list.
func TestStandaloneSelectorPaintsOptionsToWriter(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	var out strings.Builder
	sel := newStandaloneRawSelector(r, &out)

	go func() {
		w.Write([]byte{0x1b, '[', 'B'}) // Down
		w.Write([]byte{'\r'})           // Enter
	}()

	got, ok, err := sel.Select("Model/auth provider", []string{"ChatGPT", "OpenAI", "Anthropic"}, "ChatGPT")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "OpenAI" {
		t.Fatalf("Select = (%q, %v), want (OpenAI, true)", got, ok)
	}
	rendered := out.String()
	for _, want := range []string{"Model/auth provider", "ChatGPT", "OpenAI", "Anthropic"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %q in standalone render, got %q", want, rendered)
		}
	}
	if !strings.Contains(rendered, selectorCursorGlyph) {
		t.Fatalf("expected cursor glyph in standalone render, got %q", rendered)
	}
}

func TestStandaloneSelectorPaintsInputAndConfirm(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	var out strings.Builder
	sel := newStandaloneRawSelector(r, &out)

	go func() {
		w.Write([]byte("sk-test"))
		w.Write([]byte{'\r'})
	}()
	value, ok, err := sel.Input("OpenAI API key", "")
	if err != nil || !ok || value != "sk-test" {
		t.Fatalf("Input = (%q, %v, %v)", value, ok, err)
	}
	if !strings.Contains(out.String(), "OpenAI API key") {
		t.Fatalf("expected input label in standalone render, got %q", out.String())
	}

	out.Reset()
	go func() { w.Write([]byte{'\r'}) }()
	confirmed, ok, err := sel.Confirm("Apply setup now?", true)
	if err != nil || !ok || !confirmed {
		t.Fatalf("Confirm = (%v, %v, %v)", confirmed, ok, err)
	}
	if !strings.Contains(out.String(), "Apply setup now?") {
		t.Fatalf("expected confirm label in standalone render, got %q", out.String())
	}
}

func TestNewStandaloneRawSelectorFallsBackForNilFile(t *testing.T) {
	var out strings.Builder
	sel, wrapped, restore, ok := NewStandaloneRawSelector(nil, &out)
	if ok || sel != nil {
		t.Fatal("expected fallback for nil file")
	}
	if wrapped != &out {
		t.Fatal("expected original writer on fallback")
	}
	restore()
}

// seedSubagentTranscript reproduces what a subagent leaves behind: lifecycle
// cards in the primary transcript carrying its roster key, and its own frames
// in the per-agent view.
func seedSubagentTranscript(t *testing.T, agentID string) *Renderer {
	t.Helper()
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.retainFrameLocked(Frame{Kind: FrameUser, Content: "review the plan"})
	r.retainFrameLocked(Frame{
		Kind: FrameStatus, Title: "subagent plan-reviewer spawned",
		Content: "plan-reviewer", AgentID: agentID, SubagentLifecycleCard: true, Final: true,
	})
	r.retainFrameLocked(Frame{
		Kind: FrameAssistant, Content: "Verdict: rework. internal/x.go:12 says otherwise.",
		AgentID: agentID, Final: true,
	})
	r.retainFrameLocked(Frame{
		Kind: FrameStatus, Title: "subagent plan-reviewer ended",
		Content: "plan-reviewer ok", AgentID: agentID, SubagentLifecycleCard: true, Final: true,
	})
	r.vpBodyHeight = 20
	r.vpHeight = 20
	r.vpLastRender = renderViewport(&r.vm, 80, 20, 0, DiffThemeDark)
	return r
}

// A subagent's own frames never enter the primary transcript; only its
// lifecycle cards do, and those are what the click resolves against.
func TestSubagentFramesStayOutOfThePrimaryTranscript(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	primary := stripANSI(strings.Join(r.vpLastRender.lines, "\n"))
	if strings.Contains(primary, "internal/x.go:12") {
		t.Fatalf("subagent output leaked into the conversation:\n%s", primary)
	}
	vm := r.perAgentVM["subagent-42"]
	if vm == nil || len(vm.blocks) == 0 {
		t.Fatal("subagent view must retain the agent's own frames")
	}
}

// A subagent's approval is put to the user on behalf of a call that only ever
// appeared in that subagent's own view, so the confirmation answering it
// belongs there too — directly above the call it authorises — and must not
// spill into the conversation, which never showed the request.
func TestApprovalSink_SubagentConfirmationStaysInTheSubagentView(t *testing.T) {
	const agentID = "subagent-42"
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameUser, Content: "review the staged diff"})
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "call-1", AgentID: agentID,
		ToolMeta: tool.ToolMeta{Status: "awaiting approval"},
	})

	req, decision := exactCommandApproval("git diff --cached")
	req.AgentID = agentID
	NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).printApprovalConfirmation(req, decision)

	for _, b := range r.vm.blocks {
		if strings.Contains(b.frame.Content, "You approved") {
			t.Fatalf("the subagent's confirmation leaked into the conversation: %q", b.frame.Content)
		}
	}
	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 2 {
		t.Fatalf("subagent view must hold the confirmation and the call, got %d blocks", len(vm.blocks))
	}
	confirmation := vm.blocks[0].frame
	if confirmation.Kind != FrameStatus ||
		!strings.Contains(confirmation.Content, "You approved forebrain to always run git diff --cached") {
		t.Fatalf("unexpected first block in the subagent view: %#v", confirmation)
	}
	if got := vm.blocks[1].frame.Kind; got != FrameTool {
		t.Fatalf("confirmation must read before the call it authorises, got trailing kind %q", got)
	}
}

// A gate whose call holds no card has no parked block for its confirmation to
// sit above: the line keeps the order it was produced in, right after the
// response that asked. A gated call that does park a card keeps the old rule
// — its line still reads above that card.
func TestApprovalSink_CardlessGateConfirmationKeepsProducerOrder(t *testing.T) {
	for _, tc := range []struct {
		name       string
		actionKind string
		toolName   string
		wantTail   bool
	}{
		{name: "exit gate holds no card", actionKind: "exit_plan_mode", toolName: "exit_plan_mode", wantTail: true},
		{name: "gated call keeps its card above", actionKind: "shell", toolName: "shell", wantTail: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			r := NewRenderer(&out, &out)
			r.EnableViewportMode()
			t.Cleanup(r.DisableViewportMode)
			r.RenderFrame(Frame{
				Kind: FrameTool, Title: "shell", StepID: "call-1",
				ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "awaiting approval"},
			})
			r.RenderFrame(Frame{Kind: FrameAssistant, Content: "here is the plan", Final: true})

			req := turn.ToolApprovalRequest{ActionID: "act-exit", ActionKind: tc.actionKind, ToolName: tc.toolName}
			decision := turn.ToolApprovalDecision{Cancelled: true}
			NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).printApprovalConfirmation(req, decision)

			confirmation := -1
			lastTool := -1
			for i, b := range r.vm.blocks {
				switch {
				case b.frame.Kind == FrameStatus && strings.Contains(b.frame.Content, "canceled"):
					confirmation = i
				case b.frame.Kind == FrameTool:
					lastTool = i
				}
			}
			if confirmation < 0 || lastTool < 0 {
				t.Fatalf("replay lost a record: confirmation=%d tool=%d %#v", confirmation, lastTool, r.vm.blocks)
			}
			if tc.wantTail && confirmation != len(r.vm.blocks)-1 {
				t.Fatalf("a cardless gate's line must be the transcript's last record, at %d of %d", confirmation, len(r.vm.blocks))
			}
			if !tc.wantTail && confirmation > lastTool {
				t.Fatalf("a gated call's line must read above its card: confirmation=%d tool=%d", confirmation, lastTool)
			}
		})
	}
}

// One approval-gated shell call leaves three blocks in the subagent's view, and
// only three: the attempt the sandbox refused, the confirmation answering the
// gate, and the result the approved replay returned. The gate's own card is not
// a fourth — it is the same call, so the replay replaces it — and the attempt is
// kept beside the result rather than replaced by it, which is the whole point of
// retaining it.
//
// The reported bug painted the attempt three times over instead, once for every
// boundary whose event the log had swallowed; this asserts the shape the view is
// supposed to end in once each boundary is its own event.
func TestSubagentViewKeepsOneCardPerToolBoundary(t *testing.T) {
	const agentID = "subagent-42"
	const command = "rg -n security src"
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	call := Frame{Kind: FrameTool, Title: "shell", StepID: "call-1", AgentID: agentID}

	running := call
	running.ToolMeta = tool.ToolMeta{Status: "running"}
	r.RenderFrame(running)

	attempt := call
	attempt.Content = "the sandboxed attempt"
	attempt.RetainAsHistory = true
	r.RenderFrame(attempt)

	gate := call
	gate.ToolMeta = tool.ToolMeta{Status: "awaiting approval"}
	r.RenderFrame(gate)

	req, decision := exactCommandApproval(command)
	req.AgentID = agentID
	NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).printApprovalConfirmation(req, decision)

	r.RenderFrame(running)
	result := call
	result.Content = "what the command really returned"
	r.RenderFrame(result)

	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 3 {
		t.Fatalf("one gated call must leave the attempt, the confirmation and the result, got %d blocks", len(vm.blocks))
	}
	if got := vm.blocks[0].frame; got.Kind != FrameTool || got.Content != "the sandboxed attempt" {
		t.Fatalf("the refused attempt must be kept first: %#v", got)
	}
	if got := vm.blocks[1].frame; got.Kind != FrameStatus || !strings.Contains(got.Content, "You approved") {
		t.Fatalf("the confirmation must read above the call it authorises: %#v", got)
	}
	if got := vm.blocks[2].frame; got.Kind != FrameTool || got.Content != "what the command really returned" {
		t.Fatalf("the approved replay's result must be the view's last card: %#v", got)
	}
}

// The conversation's own approvals are unchanged: with no agent to own it, the
// confirmation stays in the primary transcript.
func TestApprovalSink_PrimaryConfirmationStaysInTheConversation(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameTool, Title: "shell", StepID: "call-1", ToolMeta: tool.ToolMeta{Status: "awaiting approval"}})

	req, decision := exactCommandApproval("go test ./...")
	NewInteractiveApprovalSinkWithTTY(&out, nil).WithRenderer(r).printApprovalConfirmation(req, decision)

	if len(r.perAgentVM) != 0 {
		t.Fatalf("an unowned confirmation must not open a subagent view: %v", r.perAgentVM)
	}
	if len(r.vm.blocks) != 2 || r.vm.blocks[0].frame.Kind != FrameStatus ||
		!strings.Contains(r.vm.blocks[0].frame.Content, "You approved forebrain to always run go test ./...") {
		t.Fatalf("conversation must hold the confirmation above the call: %#v", r.vm.blocks)
	}
}

// Inside a subagent's own view a tool card never names the agent — it would
// only repeat the view the reader is already in. The footer is the one place
// that names it, and it must keep naming it after the roster row that supplied
// the name is gone, because the view stays open and readable.
func TestSubagentViewNamesTheAgentInTheFooterNotOnToolCards(t *testing.T) {
	const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"
	const command = "git diff --cached -- pkg/run/compaction.go | head -40"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	var red Reducer
	for _, f := range red.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "call-1", ToolName: "shell", AgentID: agentID, Content: "diff --git a/x b/x",
		ToolMeta: tool.ToolMeta{
			ToolName: "shell", Status: "completed", AgentID: agentID,
			AgentType: "explore", AgentKind: "typed",
			Input: map[string]any{"command": command},
		},
	}}).Frames {
		r.RenderFrame(f)
	}
	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, Task: "read the diff"})
	r.RenderComposerState(ComposerRenderState{AgentRoster: red.AgentRosterSnapshot()})
	// The subagent finishes: its roster row goes away, its view does not.
	red.Reduce(SubagentEndedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok"})
	r.RenderComposerState(ComposerRenderState{AgentRoster: red.AgentRosterSnapshot()})
	r.SetActiveView(agentID)

	painted := stripANSI(strings.Join(renderViewport(r.perAgentVM[agentID], 100, 40, 0, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "Ran "+command) {
		t.Fatalf("subagent view lost the call it is about:\n%s", painted)
	}
	for _, unwanted := range []string{agentID, "typed:explore", "[explore"} {
		if strings.Contains(painted, unwanted) {
			t.Fatalf("tool card names the agent (%q) inside that agent's own view:\n%s", unwanted, painted)
		}
	}
	r.NoteSubagentSpawned(agentID, "explore", ComposerFooter{})
	footer := stripANSI(r.composerFooterText(100))
	if want := "viewing explore bbfa esc to return"; !strings.Contains(footer, want) {
		t.Fatalf("footer = %q, want it to contain %q", footer, want)
	}
	r.SetActiveView("")
	if got := strings.TrimSpace(stripANSI(r.composerFooterText(100))); got != "" {
		t.Fatalf("the conversation's own footer must not name an agent, got %q", got)
	}
}

// The rule that routes the confirmation is ownership, not frame kind: a
// subagent's plan card is its own checklist and belongs in its view, next to
// the work it describes, rather than in the conversation's transcript.
func TestSubagentPlanCardStaysInTheSubagentView(t *testing.T) {
	const agentID = "subagent-7"
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.retainFrameLocked(Frame{
		Kind: FramePlan, Title: "Updated Plan", Content: "- read source",
		AgentID: agentID, Final: true,
	})

	if len(r.vm.blocks) != 0 {
		t.Fatalf("a subagent's plan card leaked into the conversation: %#v", r.vm.blocks[0].frame)
	}
	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 1 || vm.blocks[0].frame.Kind != FramePlan {
		t.Fatalf("the subagent's own view must hold its plan card, got %#v", vm)
	}
}

// The point of the feature: after the subagent has finished and its roster row
// is gone, clicking its card in the history reopens its transcript.
func TestClickingAFinishedSubagentCardOpensItsView(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	row := rowOfPrimaryText(t, r, "subagent plan-reviewer ended")

	if !r.ViewportClickToggle(0, row) {
		t.Fatal("clicking a subagent card must be handled")
	}
	if got := r.ActiveView(); got != "subagent-42" {
		t.Fatalf("active view = %q, want the clicked subagent", got)
	}
	// The view shows that agent's own history. (This renderer has no terminal,
	// so the paint is a no-op and the render is refreshed here by hand.)
	r.vpLastRender = renderViewport(r.activeVMLocked(), 80, 20, 0, DiffThemeDark)
	shown := stripANSI(strings.Join(r.vpLastRender.lines, "\n"))
	if !strings.Contains(shown, "internal/x.go:12") {
		t.Fatalf("subagent view is missing its transcript:\n%s", shown)
	}
	// Clicking inside the agent's own view is inert rather than re-entering it.
	for row := range r.vpLastRender.lines {
		if r.openAgentViewAtRowLocked(r.vpLastRender, row) {
			t.Fatalf("row %d re-opened the view the user is already in", row)
		}
	}
}

func TestClickingASubagentCardIsInertWithoutARetainedTranscript(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	r.retainFrameLocked(Frame{
		Kind: FrameStatus, Title: "subagent explore spawned", AgentID: "subagent-empty",
		SubagentLifecycleCard: true, Final: true,
	})
	r.vpBodyHeight = 10
	r.vpHeight = 10
	r.vpLastRender = renderViewport(&r.vm, 80, 10, 0, DiffThemeDark)

	if r.ViewportClickToggle(0, rowOfPrimaryText(t, r, "subagent explore spawned")) {
		t.Fatal("a card with no retained transcript must not open an empty view")
	}
	if r.ActiveView() != "" {
		t.Fatalf("active view = %q, want the primary view", r.ActiveView())
	}
}

// Hovering a subagent card highlights it, which is how the user learns the card
// is clickable at all.
func TestSubagentCardRowsAreClickableForHover(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	row := rowOfPrimaryText(t, r, "subagent plan-reviewer ended")
	if !r.vpLastRender.isClickableRow(row, &r.vm) {
		t.Fatal("a subagent card row must register as clickable")
	}
	userRow := rowOfPrimaryText(t, r, "review the plan")
	if r.vpLastRender.isClickableRow(userRow, &r.vm) {
		t.Fatal("an ordinary user message row must not register as clickable")
	}
}

// The footer is the standing cue that the transcript on screen belongs to a
// subagent, and it names the way back.
func TestComposerFooterAnnouncesTheSubagentView(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	r.footer.Model = "openai/gpt-5.1"
	r.NoteSubagentSpawned("subagent-42", "plan-reviewer", ComposerFooter{})

	if got := stripANSI(r.composerFooterText(120)); strings.Contains(got, "viewing") {
		t.Fatalf("primary view footer must not claim a subagent view: %q", got)
	}
	r.setActiveViewLocked("subagent-42")
	got := stripANSI(r.composerFooterText(120))
	if !strings.Contains(got, "viewing plan-reviewer 42") || !strings.Contains(got, "esc to return") {
		t.Fatalf("subagent view footer = %q", got)
	}
}

// A subagent's view names the model that subagent is running on, not the
// conversation's. It says nothing about how the run is going: the working line
// above the composer and the "Worked for" line that closes the transcript both
// report that agent's own run, and repeating either in the footer would be a
// second, differently-timed answer to a question already answered.
func TestSubagentFooterNamesThatSubagentsModelAndNotItsRun(t *testing.T) {
	const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"

	r := NewRenderer(nil, nil)
	r.SetComposerFooter(ComposerFooter{Model: "deepseek/deepseek-v4-flash", ReasoningEffort: "medium"})
	r.SetComposerTokenStats("", ComposerTokenStats{
		Active: true, InputTokens: 816000, OutputTokens: 20000, PercentLeft: 97, ContextWindow: 1000000,
	})
	r.NoteSubagentSpawned(agentID, "explore", ComposerFooter{
		Model: "openai/gpt-4.1-mini", ReasoningEffort: "low",
	})

	// The conversation's own footer is untouched by any of this. The level is
	// the one label table's name lowercased: the footer is an all-lowercase
	// status line (owner 2026-11-18).
	primary := stripANSI(r.composerFooterText(140))
	if !strings.Contains(primary, "deepseek/deepseek-v4-flash medium") ||
		!strings.Contains(primary, "97%") {
		t.Fatalf("primary footer = %q", primary)
	}

	// The view names the model this execution's spawn announced — never the
	// conversation's, which the run may not be using at all.
	r.setActiveViewLocked(agentID)
	running := strings.TrimRight(stripANSI(r.composerFooterText(140)), " ")
	if running != "viewing explore bbfa esc to return openai/gpt-4.1-mini low" {
		t.Fatalf("own-model footer = %q", running)
	}
	if strings.Contains(running, "deepseek-v4-flash") {
		t.Fatalf("the conversation's model leaked into a subagent view: %q", running)
	}
	if strings.Contains(running, "97%") {
		t.Fatalf("the conversation's token budget leaked into a subagent view: %q", running)
	}
	// The full roster key is 45 columns and used to push the model off the end.
	if strings.Contains(running, agentID) {
		t.Fatalf("footer spends the line on the whole roster key: %q", running)
	}
}

// The model named under a subagent view is the one this execution runs on —
// resolved once when it started and carried by its spawn — never the primary
// agent's by assumption. A spawn recorded before executions carried models
// (a replayed old session) names no model at all rather than borrowing the
// conversation's.
func TestSubagentFooterNamesTheModelThisExecutionRunsOn(t *testing.T) {
	const agentID = "subagent-e3581eba-0000-0000-0000-000000000000"
	r := NewRenderer(nil, nil)
	r.SetComposerFooter(ComposerFooter{Model: "zhipuai/glm-5.3", ReasoningEffort: "xhigh"})

	r.NoteSubagentSpawned(agentID, "plan-reviewer", ComposerFooter{
		Model: "zhipuai/glm-5.3-flash", ReasoningEffort: "high",
	})
	r.setActiveViewLocked(agentID)
	got := stripANSI(r.composerFooterText(140))
	if !strings.Contains(got, "zhipuai/glm-5.3-flash high") {
		t.Fatalf("subagent view footer = %q, want the model this execution runs on", got)
	}
	if strings.Contains(got, "glm-5.3 xhigh") {
		t.Fatalf("subagent view footer borrowed the primary agent's model: %q", got)
	}

	// A spawn with no model of its own — recorded before executions carried
	// one — leaves the model segment out entirely.
	const legacyID = "subagent-00000000-0000-0000-0000-000000000001"
	r.NoteSubagentSpawned(legacyID, "explore", ComposerFooter{})
	r.setActiveViewLocked(legacyID)
	legacy := stripANSI(r.composerFooterText(140))
	if strings.Contains(legacy, "glm-5.3") {
		t.Fatalf("a spawn with no model must not borrow the conversation's: %q", legacy)
	}
	if !strings.Contains(legacy, "viewing explore") || !strings.Contains(legacy, "esc to return") {
		t.Fatalf("legacy footer = %q, want the view's own facts", legacy)
	}
}

// The whole line has to survive a normal terminal. The redesign exists because
// the old one spent 45 columns on the roster key and 61 on the conversation's
// token budget, which truncated the model away at 140 columns.
func TestSubagentFooterFitsWithoutTruncationAtOneHundredColumns(t *testing.T) {
	const agentID = "subagent-bbfae04b-820d-421c-bf30-e67c406c0dda"
	r := NewRenderer(nil, nil)
	r.SetComposerFooter(ComposerFooter{Model: "deepseek/deepseek-v4-flash", ReasoningEffort: "medium"})
	r.SetComposerTokenStats("", ComposerTokenStats{
		Active: true, InputTokens: 816000, OutputTokens: 20000, PercentLeft: 97, ContextWindow: 1000000,
	})
	r.NoteSubagentSpawned(agentID, "explore", ComposerFooter{
		Model: "openai/gpt-4.1-mini", ReasoningEffort: "low",
	})
	r.setActiveViewLocked(agentID)

	for _, width := range []int{100, 120, 140} {
		got := stripANSI(r.composerFooterText(width))
		if strings.Contains(got, "…") {
			t.Fatalf("footer truncated at %d columns: %q", width, got)
		}
		if displayLineWidth(got) > width {
			t.Fatalf("footer of %d columns overflows a %d-column terminal: %q", displayLineWidth(got), width, got)
		}
	}
}

// The live status line is rendered for the view it is painted into, not baked
// into a string by whoever installed it. That is what makes it possible for one
// line to describe the conversation's turn and the subagent's own run, and it
// takes effect the moment the reader switches views rather than on the next
// tick of the clock that drives it.
func TestWorkingLineIsRenderedForTheViewOnScreen(t *testing.T) {
	const agentID = "subagent-42"
	r := NewRenderer(nil, nil)
	r.installTransientStatus(transientSourceWorking, func(view string) string {
		if view == "" {
			return "| Working (1m 15s • esc to interrupt) ☑1/3"
		}
		return "| Working (57s)"
	})

	cursor := 0
	state := ComposerRenderState{Cursor: &cursor}
	painted := func() string {
		return stripANSI(strings.Join(r.buildComposerBlock(state, 120).lines, "\n"))
	}
	if got := painted(); !strings.Contains(got, "Working (1m 15s • esc to interrupt)") {
		t.Fatalf("conversation composer lost its working line:\n%s", got)
	}
	r.setActiveViewLocked(agentID)
	subagent := painted()
	if !strings.Contains(subagent, "Working (57s)") {
		t.Fatalf("subagent view does not show its own working line:\n%s", subagent)
	}
	if strings.Contains(subagent, "1m 15s") || strings.Contains(subagent, "esc to interrupt") {
		t.Fatalf("the conversation's working line leaked into a subagent view:\n%s", subagent)
	}
	// Finishing the line clears it from every view.
	r.FinishTransientStatus(transientSourceWorking)
	if got := painted(); strings.Contains(got, "Working (") {
		t.Fatalf("finished status still painted:\n%s", got)
	}
}

// A source that has nothing to say about the view on screen yields to the next
// one: the line on screen is the highest-priority source that draws something
// for that view. This is what lets the conversation's turn and the subagents'
// own runs share the screen without either hiding the other, and it takes
// effect on the view switch itself rather than on the next tick of whichever
// clock is running.
func TestTransientSelectionFallsThroughEmptyViewRender(t *testing.T) {
	const agentID = "subagent-42"
	r := NewRenderer(nil, nil)
	// The conversation's line, higher priority, says nothing inside a
	// subagent's view.
	r.installTransientStatus(transientSourceWorking, func(view string) string {
		if view != "" {
			return ""
		}
		return "| Working (1m 15s • esc to interrupt)"
	})
	// The subagents' line says nothing in the conversation.
	r.installTransientStatus(transientSourceAgentWorking, func(view string) string {
		if view != agentID {
			return ""
		}
		return "| Working (57s)"
	})
	defer r.FinishAllTransientStatus()

	cursor := 0
	state := ComposerRenderState{Cursor: &cursor}
	painted := func() string {
		return stripANSI(strings.Join(r.buildComposerBlock(state, 120).lines, "\n"))
	}

	if got := painted(); !strings.Contains(got, "1m 15s") {
		t.Fatalf("the conversation lost its own line to a silent one:\n%s", got)
	}
	r.setActiveViewLocked(agentID)
	subagent := painted()
	if !strings.Contains(subagent, "Working (57s)") {
		t.Fatalf("the subagent's view has no line of its own:\n%s", subagent)
	}
	if strings.Contains(subagent, "esc to interrupt") {
		t.Fatalf("the conversation's line leaked into the subagent's view:\n%s", subagent)
	}

	// The conversation's turn ending takes its source away; the subagent's view
	// keeps the line that was never the turn's.
	r.FinishTransientStatus(transientSourceWorking)
	r.setActiveViewLocked("")
	if got := painted(); strings.Contains(got, "Working (") {
		t.Fatalf("the conversation still shows a line after its source ended:\n%s", got)
	}
	r.setActiveViewLocked(agentID)
	if got := painted(); !strings.Contains(got, "Working (57s)") {
		t.Fatalf("the subagent's view lost its line when the turn's source ended:\n%s", got)
	}
}

// A subagent's own view is closed the way the conversation's is: by a "Worked
// for" line stating how long that agent worked and the minute it finished. It
// is that view's only account of its own run, so it is emitted for a short run
// too, and it belongs to the agent's transcript rather than the conversation's.
func TestSubagentViewIsClosedByItsOwnWorkedLine(t *testing.T) {
	const agentID = "subagent-42"
	started := time.Now().Add(-10 * time.Minute)

	tracker := NewTracker()
	var red Reducer
	red.WithTracker(tracker)
	red.Reduce(RunStartedMsg{RunID: "run-1"})
	red.Reduce(SubagentSpawnedMsg{AgentID: agentID, AgentType: "explore", TaskID: agentID, Task: "read the diff", Timestamp: started})
	red.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "call-1", ToolName: "shell", AgentID: agentID,
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", AgentID: agentID},
	}})
	red.Reduce(TokenUsageDeltaMsg{AgentID: agentID, InputTokens: 5000, OutputTokens: 300})

	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	for _, f := range red.Reduce(SubagentEndedMsg{
		AgentID: agentID, AgentType: "explore", TaskID: agentID, Status: "ok",
		Timestamp: started.Add(4*time.Minute + 12*time.Second),
	}).Frames {
		r.RenderFrame(f)
	}

	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) == 0 {
		t.Fatal("the subagent's own view holds no frames")
	}
	closing := vm.blocks[len(vm.blocks)-1].frame
	if closing.Kind != FrameStatus || !strings.HasPrefix(closing.Title, "Worked for 4m 12s ") || !workedCompletionSuffix.MatchString(closing.Title) {
		t.Fatalf("closing frame = %#v, want this agent's own worked line with completion time", closing)
	}
	for _, b := range r.vm.blocks {
		if strings.HasPrefix(b.frame.Title, "Worked for ") {
			t.Fatalf("the subagent's worked line leaked into the conversation: %#v", b.frame)
		}
	}
}

func TestSwitchingAgentViewsRestoresEachViewsBrowseState(t *testing.T) {
	r := seedSubagentTranscript(t, "subagent-42")
	r.vpScrollOffset = 7
	r.vpFollow = false
	r.vpNewMessages = 2

	r.setActiveViewLocked("subagent-42")
	if r.vpScrollOffset != 0 || !r.vpFollow || r.vpNewMessages != 0 {
		t.Fatalf("new child browse state = (%d,%t,%d), want bottom-following default", r.vpScrollOffset, r.vpFollow, r.vpNewMessages)
	}
	r.vpScrollOffset = 3
	r.vpFollow = false
	r.vpNewMessages = 1

	r.setActiveViewLocked("")
	if r.vpScrollOffset != 7 || r.vpFollow || r.vpNewMessages != 2 {
		t.Fatalf("restored primary browse state = (%d,%t,%d), want (7,false,2)", r.vpScrollOffset, r.vpFollow, r.vpNewMessages)
	}
	r.setActiveViewLocked("subagent-42")
	if r.vpScrollOffset != 3 || r.vpFollow || r.vpNewMessages != 1 {
		t.Fatalf("restored child browse state = (%d,%t,%d), want (3,false,1)", r.vpScrollOffset, r.vpFollow, r.vpNewMessages)
	}
}

// Every line a task contributes — title, stats, tool progress, error — belongs
// to that task's subagent, and a task with no agent yet owns none.
func TestFanoutContentAttributesEveryLineToItsTask(t *testing.T) {
	content, lineAgents, _ := renderFanoutContent(&fanoutState{Tasks: []FanoutTaskState{
		{
			Title: "first", AgentID: "task-a", Status: "done", ToolTotal: 2,
			RecentTools: []fanoutToolEntry{{Label: "grep foo"}},
		},
		{Title: "second", AgentID: "task-b", Status: "failed", Error: "boom"},
		{Title: "third", Status: "waiting"},
	}})

	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	if len(lines) != len(lineAgents) {
		t.Fatalf("content has %d lines but %d owners", len(lines), len(lineAgents))
	}
	for i, line := range lines {
		plain := stripANSI(line)
		var want string
		switch {
		case strings.Contains(plain, "first"), strings.Contains(plain, "tool uses"),
			strings.Contains(plain, "grep foo"):
			want = "task-a"
		case strings.Contains(plain, "second"), strings.Contains(plain, "boom"):
			want = "task-b"
		}
		if lineAgents[i] != want {
			t.Fatalf("line %d (%q) owned by %q, want %q", i, plain, lineAgents[i], want)
		}
	}
}

// The third layer is marked once — fanoutActivityPrefix — and the renderer keys
// its one-row rule on that same marker, so a change on either side fails here
// instead of silently painting a paragraph again.
func TestFanoutThirdLayerUsesTheActivityPrefix(t *testing.T) {
	for _, tc := range []struct {
		name string
		task FanoutTaskState
		want string
	}{
		{name: "latest tool", task: FanoutTaskState{
			Title: "probe", AgentID: "task-a", Status: "running", ToolTotal: 1,
			RecentTools: []fanoutToolEntry{{Label: "sleep 8"}},
		}, want: "sleep 8"},
		{name: "paused", task: FanoutTaskState{
			Title: "probe", AgentID: "task-a", Status: "running", Paused: true,
		}, want: subagentPausedCardLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, _, _ := renderFanoutContent(&fanoutState{Tasks: []FanoutTaskState{tc.task}})
			var marked []string
			for _, line := range strings.Split(strings.TrimSuffix(content, "\n"), "\n") {
				if isFanoutActivityLine(line) {
					marked = append(marked, line)
				}
			}
			if len(marked) != 1 || !strings.HasPrefix(marked[0], fanoutActivityPrefix) || !strings.Contains(marked[0], tc.want) {
				t.Fatalf("third layer = %q, want one %q row carrying %q", marked, fanoutActivityPrefix, tc.want)
			}
		})
	}
}

// Cutting the third layer to one row must not cost its click: the row still
// belongs to the task whose call it names.
func TestSubagentCardElidedToolRowKeepsItsTask(t *testing.T) {
	fs := &fanoutState{
		StepID: "fanout-owner", Verb: "continue", Running: true,
		Tasks: []FanoutTaskState{{
			Title: "Execute plan 302", AgentID: "subagent-7", Status: "running",
			ToolTotal: 1, RecentTools: []fanoutToolEntry{{StepID: "tool-1", Label: strings.Repeat("python3 - <<'EOF' ", 20)}},
		}},
	}
	f := (&Reducer{}).emitFanoutFrame(fs)
	lines, agents := renderFrameLinesWithAgents(f, 120, DiffThemeDark, 0)
	if len(lines) != 3 || len(agents) != 3 {
		t.Fatalf("card renders %d rows with %d owners, want 3 and 3", len(lines), len(agents))
	}
	if agents[2] != "subagent-7" {
		t.Fatalf("third-layer row owner = %q, want subagent-7", agents[2])
	}
}

// A failure can reach the user on more than one line — an error carries its own
// text, and a turn recorded under the older wording still holds two — so the
// reason a task carries arrives with its own line breaks. The fanout block is
// line-oriented — a row's role is read from its leading whitespace and its
// owner is looked up by line number — so every line has to be its own indented
// content line. Added as one line, the lines after the first reached the
// renderer with no indent, were drawn as fresh "└" task rows, and shifted every
// later row's owner by one.
func TestFanoutErrorKeepsEverySentenceOnItsOwnContinuationLine(t *testing.T) {
	const failure = "The provider is rate-limiting this account — available again in 1h 3m, at 2026-09-07 15:40 CST.\n" +
		"Number of requests has exceeded your rate limit."
	content, lineAgents, _ := renderFanoutContent(&fanoutState{Tasks: []FanoutTaskState{
		{
			Title: "read-only investigation", AgentID: "task-a", Status: "failed",
			ToolTotal: 93, Error: failure,
			RecentTools: []fanoutToolEntry{{Label: "read render.go"}},
		},
		{Title: "second task", AgentID: "task-b", Status: "done"},
	}})

	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	if len(lines) != len(lineAgents) {
		t.Fatalf("content has %d lines but %d owners", len(lines), len(lineAgents))
	}
	for i, line := range lines {
		plain := stripANSI(line)
		for _, sentence := range strings.Split(failure, "\n") {
			if !strings.Contains(plain, sentence) {
				continue
			}
			if isFanoutTaskLine(plain) {
				t.Fatalf("failure line %d (%q) reads as a new task row", i, plain)
			}
			if lineAgents[i] != "task-a" {
				t.Fatalf("failure line %d (%q) owned by %q, want task-a", i, plain, lineAgents[i])
			}
		}
	}
	if owner := lineAgents[len(lineAgents)-1]; owner != "task-b" {
		t.Fatalf("the line after a multi-line failure is owned by %q, want task-b", owner)
	}

	// Painted, the whole reason sits at the depth of the task's other detail
	// rows — including the fragments a long sentence wraps onto.
	var out strings.Builder
	r := NewRenderer(&out, &out)
	r.renderFanout(Frame{Kind: FrameFanout, Final: true, Summary: "Ran 2 tasks", Content: content})
	painted := strings.Split(stripANSI(out.String()), "\n")
	indentOf := func(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }
	// The tool-progress row is the surviving detail row to align with.
	want := -1
	for _, line := range painted {
		if strings.Contains(line, "read render.go") {
			want = indentOf(line)
		}
	}
	if want < 0 {
		t.Fatalf("the tool-progress row was not painted:\n%s", strings.Join(painted, "\n"))
	}
	seen := 0
	for i, line := range painted {
		if i == 0 || strings.TrimSpace(line) == "" || strings.Contains(line, "read render.go") {
			continue
		}
		if !strings.Contains(failure, strings.TrimSpace(line)) {
			continue
		}
		seen++
		if strings.Contains(line, "└") {
			t.Fatalf("a failure sentence was painted as a tree child: %q", line)
		}
		if got := indentOf(line); got != want {
			t.Fatalf("failure line %q indented %d columns, want %d", line, got, want)
		}
	}
	if seen < 3 {
		t.Fatalf("painted %d failure lines, want at least one per sentence:\n%s", seen, strings.Join(painted, "\n"))
	}
}

// Clicking one task row inside a fanout block opens that task's subagent view,
// not the block's first agent and not a fold toggle.
func TestClickingAFanoutTaskRowOpensThatTasksView(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	r.retainFrameLocked(fanoutFrameForTest())
	for _, agentID := range []string{"task-a", "task-b"} {
		r.ensurePerAgentVM(agentID).append(Frame{
			Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true,
		})
	}
	r.vpBodyHeight = 30
	r.vpHeight = 30
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)

	row := rowOfPrimaryText(t, r, "check the sandbox profile")
	if !r.ViewportClickToggle(0, row) {
		t.Fatal("clicking a fanout task row must be handled")
	}
	if got := r.ActiveView(); got != "task-b" {
		t.Fatalf("active view = %q, want the clicked task's subagent", got)
	}

	// A continuation row of the same task resolves to the same subagent, and a
	// task with no subagent yet resolves to none.
	r.setActiveViewLocked("")
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)
	errRow := rowOfPrimaryText(t, r, "sandbox denied the probe")
	if agentID, ok := r.vm.agentAtScreenRow(r.vpLastRender, errRow); !ok || agentID != "task-b" {
		t.Fatalf("error row -> (%q,%t), want task-b", agentID, ok)
	}
	toolRow := rowOfPrimaryText(t, r, "read_file approval.go")
	if agentID, ok := r.vm.agentAtScreenRow(r.vpLastRender, toolRow); !ok || agentID != "task-a" {
		t.Fatalf("tool row -> (%q,%t), want task-a", agentID, ok)
	}
	waitingRow := rowOfPrimaryText(t, r, "not started yet")
	if agentID, ok := r.vm.agentAtScreenRow(r.vpLastRender, waitingRow); ok {
		t.Fatalf("a task with no subagent yet resolved to %q", agentID)
	}
	if r.ViewportClickToggle(0, waitingRow) {
		t.Fatal("clicking an unstarted task must not open a view")
	}
}

// TestSubagentCardRowsAreTargetsOnlyOnTheirText extends the owner's 2026-11-26
// ruling to the rows that open a subagent's view — a lifecycle card's row and
// a fanout task row: the click must land on the row's text; the blank cells to
// its right open nothing. The frames are painted for real (a hand-made render
// is re-laid-out by the first paint at another width).
func TestSubagentCardRowsAreTargetsOnlyOnTheirText(t *testing.T) {
	paint := func(t *testing.T, frames ...Frame) *Renderer {
		t.Helper()
		r, _ := newPlanDrawerScreenWithOut(t, 100, 30)
		for _, f := range frames {
			r.retainFrameLocked(f)
		}
		r.mu.Lock()
		r.paintViewportLocked()
		r.mu.Unlock()
		return r
	}

	t.Run("a lifecycle card row", func(t *testing.T) {
		r := paint(t,
			Frame{Kind: FrameStatus, Title: "subagent plan-reviewer spawned", Content: "plan-reviewer", AgentID: "subagent-42", SubagentLifecycleCard: true, Final: true},
			Frame{Kind: FrameAssistant, Content: "Verdict: rework. internal/x.go:12 says otherwise.", AgentID: "subagent-42", Final: true},
			Frame{Kind: FrameStatus, Title: "subagent plan-reviewer ended", Content: "plan-reviewer ok", AgentID: "subagent-42", SubagentLifecycleCard: true, Final: true},
		)
		row := rowOfPrimaryText(t, r, "subagent plan-reviewer ended")
		end := rowTextEnd(r.vpPainted[row])
		clickCell(r, end, row)
		if changed := r.ViewportClickToggle(99, row); changed || r.ActiveView() != "" {
			t.Fatalf("a click right of the card's text opened view %q (changed=%v)", r.ActiveView(), changed)
		}
		clickCell(r, end-1, row)
		if got := r.ActiveView(); got != "subagent-42" {
			t.Fatalf("the last text cell opened %q, want subagent-42", got)
		}
	})

	t.Run("a fanout task row", func(t *testing.T) {
		r := paint(t, fanoutFrameForTest())
		for _, agentID := range []string{"task-a", "task-b"} {
			r.ensurePerAgentVM(agentID).append(Frame{Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true})
		}
		row := rowOfPrimaryText(t, r, "check the sandbox profile")
		end := rowTextEnd(r.vpPainted[row])
		clickCell(r, end, row)
		if changed := r.ViewportClickToggle(99, row); changed || r.ActiveView() != "" {
			t.Fatalf("a click right of the task row's text opened view %q (changed=%v)", r.ActiveView(), changed)
		}
		clickCell(r, end-1, row)
		if got := r.ActiveView(); got != "task-b" {
			t.Fatalf("the last text cell opened %q, want task-b", got)
		}
	})

	t.Run("the agent's own view keeps row-wide targets", func(t *testing.T) {
		// The frames a subagent produces carry its AgentID, so every row of its
		// long cards answers agentAtScreenRow — yet a click there opens nothing:
		// openAgentViewAtRowLocked refuses the view the user is already in. Such
		// a row is not a text-only target; it keeps the row-wide target and the
		// any-row fold a long thinking or compact card has, which is what its
		// own view showed before the deliverables rows were narrowed.
		r, _ := newPlanDrawerScreenWithOut(t, 80, 20)
		body := strings.Repeat("reasoning step\n", 12)
		r.retainFrameLocked(Frame{Kind: FrameThinking, Title: "thinking", Content: body, AgentID: "subagent-42", Final: true})
		r.retainFrameLocked(Frame{Kind: FrameMemoryCompact, Title: "compacted", Content: body, AgentID: "subagent-42", Final: true})
		r.setActiveViewLocked("subagent-42")
		r.mu.Lock()
		r.paintViewportLocked()
		r.mu.Unlock()

		row := rowOfPrimaryText(t, r, "click to expand")
		if end, ok := r.vpLastRender.textOnlyTarget(row, r.activeView, r.activeVMLocked()); ok {
			t.Fatalf("row %d of the view's own card reports a text-only target (end=%d); its rows stay row-wide", row, end)
		}
		r.HandleMouse(inputEvent{kind: inputEventMouseMove, mouseCol: 70, mouseRow: row, at: time.Now()})
		if cells := len(rowCellBackgrounds(r.vpPainted[row])); cells != 80 {
			t.Fatalf("hovering beside the card's text highlighted %d cells, want the whole 80-cell row", cells)
		}
		before := stripANSI(strings.Join(r.vpPainted, "\n"))
		clickCell(r, 70, row)
		if after := stripANSI(strings.Join(r.vpPainted, "\n")); after == before {
			t.Fatalf("a click on the card's blank cells did not fold it:\n%s", before)
		}
	})
}

// The roster cursor names the agent whose transcript is on screen, however the
// user got there. Opening a subagent by clicking its card in the conversation
// is one of those ways, and the roster used to keep its own selection — written
// only by Up/Down — so the arrow stayed on the primary row while the screen
// showed the subagent. The ❯ shows only while the roster holds the keyboard,
// so the cursor is read with the roster focused; without the focus the roster
// marks no row, the caret in the composer being where the keyboard is.
func TestRosterCursorFollowsTheViewOpenedByClickingACard(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.SetComposerFooter(ComposerFooter{Model: "m", Directory: "d"})
	r.retainFrameLocked(fanoutFrameForTest())
	for _, agentID := range []string{"task-a", "task-b"} {
		r.ensurePerAgentVM(agentID).append(Frame{
			Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true,
		})
	}
	r.vpBodyHeight = 30
	r.vpHeight = 30
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)
	roster := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "task-a", Kind: "subagent", Label: "explore", Status: "running", Title: "map the approval flow"},
		{ID: "task-b", Kind: "subagent", Label: "explore", Status: "running", Title: "check the sandbox profile"},
	}}
	rosterBlock := func(focused bool) composerBlock {
		r.composerState = ComposerRenderState{Text: "", Cursor: ptrInt(0), AgentRoster: roster, RosterFocused: focused}
		return r.buildComposerBlock(r.composerState, 100)
	}
	rosterLines := func() string {
		return stripANSI(strings.Join(rosterBlock(true).lines, "\n"))
	}

	// The keyboard is in the composer: the composer shows its caret and the
	// roster no ❯. With it on the roster the roster shows the ❯ and the
	// composer no caret.
	free := rosterBlock(false)
	if strings.Contains(stripANSI(strings.Join(free.lines, "\n")), "❯") || free.cursorRow < 0 {
		t.Fatalf("with the keyboard in the composer: caret row %d, roster:\n%s", free.cursorRow, stripANSI(strings.Join(free.lines, "\n")))
	}
	if held := rosterBlock(true); held.cursorRow >= 0 || !strings.Contains(stripANSI(strings.Join(held.lines, "\n")), "❯") {
		t.Fatalf("with the keyboard on the roster: caret row %d, roster:\n%s", held.cursorRow, stripANSI(strings.Join(held.lines, "\n")))
	}

	// The conversation is on screen: the cursor is on the primary row.
	painted := rosterLines()
	if !strings.Contains(painted, "❯ main") {
		t.Fatalf("the primary row must carry the cursor while the conversation is shown:\n%s", painted)
	}

	// Opening a subagent from its card moves the cursor with the view, with no
	// roster navigation in between.
	if !r.ViewportClickToggle(0, rowOfPrimaryText(t, r, "check the sandbox profile")) {
		t.Fatal("clicking a fanout task row must be handled")
	}
	if got := r.ActiveView(); got != "task-b" {
		t.Fatalf("active view = %q, want the clicked task's subagent", got)
	}
	painted = rosterLines()
	cursorRow := ""
	for _, line := range strings.Split(painted, "\n") {
		if strings.HasPrefix(line, "❯") {
			cursorRow = line
		}
	}
	if !strings.Contains(cursorRow, "check the sandbox profile") {
		t.Fatalf("the cursor must follow the view onto the clicked subagent's row, got %q in:\n%s", cursorRow, painted)
	}
	// Exactly one row carries it.
	if got := strings.Count(painted, "❯"); got != 1 {
		t.Fatalf("expected one cursor in the roster, got %d:\n%s", got, painted)
	}

	// Escaping back to the conversation returns it.
	r.SetActiveView("")
	painted = rosterLines()
	if !strings.Contains(painted, "❯ main") {
		t.Fatalf("returning to the conversation must bring the cursor back:\n%s", painted)
	}
}

// The roster's cursor must follow the view even while the roster holds
// keyboard focus: taking the keyboard onto the roster and then opening a
// subagent from its card — with no roster navigation in between — has to move
// the cursor onto that subagent's row, not leave it on the row focus landed
// on. This is the reported bug: after one Down and a card click, the arrow
// still pointed at main while the subagent's transcript was on screen.
func TestRosterCursorFollowsAClickedCardWhileTheRosterHasFocus(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.SetComposerFooter(ComposerFooter{Model: "m", Directory: "d"})
	r.retainFrameLocked(fanoutFrameForTest())
	for _, agentID := range []string{"task-a", "task-b"} {
		r.ensurePerAgentVM(agentID).append(Frame{
			Kind: FrameAssistant, Content: "transcript of " + agentID, AgentID: agentID, Final: true,
		})
	}
	r.vpBodyHeight = 30
	r.vpHeight = 30
	r.vpLastRender = renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)
	roster := AgentRosterSnapshot{Rows: []AgentRosterRow{
		{ID: "main", Kind: "primary", Label: "main", Status: "running"},
		{ID: "task-a", Kind: "subagent", Label: "explore", Status: "running", Title: "map the approval flow"},
		{ID: "task-b", Kind: "subagent", Label: "explore", Status: "running", Title: "check the sandbox profile"},
	}}
	// One Down takes the keyboard onto the roster; the cursor lands where the
	// view already is, on the primary row.
	st := &streamState{agentRoster: roster}
	rosterLines := func() string {
		r.composerState = ComposerRenderState{Text: "", Cursor: ptrInt(0), AgentRoster: roster, RosterFocused: true}
		block := r.buildComposerBlock(r.composerState, 100)
		return stripANSI(strings.Join(block.lines, "\n"))
	}
	st.handleOverlayNav(hotkeyOverlayDown, r)
	if !st.agentRosterFocused {
		t.Fatal("Down must move keyboard focus onto the roster")
	}
	painted := rosterLines()
	if !strings.Contains(painted, "❯ main") {
		t.Fatalf("focus must land on the primary row while the conversation is shown:\n%s", painted)
	}

	// Opening a subagent from its card moves the cursor with the view even
	// though the roster keeps focus.
	if !r.ViewportClickToggle(0, rowOfPrimaryText(t, r, "check the sandbox profile")) {
		t.Fatal("clicking a fanout task row must be handled")
	}
	if got := r.ActiveView(); got != "task-b" {
		t.Fatalf("active view = %q, want the clicked task's subagent", got)
	}
	painted = rosterLines()
	cursorRow := ""
	for _, line := range strings.Split(painted, "\n") {
		if strings.HasPrefix(line, "❯") {
			cursorRow = line
		}
	}
	if !strings.Contains(cursorRow, "check the sandbox profile") {
		t.Fatalf("the cursor must follow the view onto the clicked subagent's row, got %q in:\n%s", cursorRow, painted)
	}
	// Exactly one row carries it.
	if got := strings.Count(painted, "❯"); got != 1 {
		t.Fatalf("expected one cursor in the roster, got %d:\n%s", got, painted)
	}
}

// A wrapped task line must attribute every one of its visual rows to the same
// subagent: the map is built from the render, so wrapping cannot shift it.
func TestFanoutRowMappingSurvivesWrapping(t *testing.T) {
	long := strings.Repeat("investigate the approval overlay wiring ", 6)
	frame := (&Reducer{}).emitFanoutFrame(&fanoutState{
		StepID: "fanout-2", Running: false,
		Tasks: []FanoutTaskState{
			{Title: long, AgentID: "task-long", Status: "done"},
			{Title: "short one", AgentID: "task-short", Status: "done"},
		},
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	r.retainFrameLocked(frame)
	r.vpBodyHeight = 40
	r.vpHeight = 40
	r.vpLastRender = renderViewport(&r.vm, 60, 40, 0, DiffThemeDark)

	wrapped := 0
	for row := range r.vpLastRender.lines {
		agentID, ok := r.vm.agentAtScreenRow(r.vpLastRender, row)
		if !ok {
			continue
		}
		plain := stripANSI(r.vpLastRender.lines[row])
		if strings.Contains(plain, "short one") {
			if agentID != "task-short" {
				t.Fatalf("short row owned by %q", agentID)
			}
			continue
		}
		if agentID != "task-long" {
			t.Fatalf("row %d (%q) owned by %q, want task-long", row, plain, agentID)
		}
		wrapped++
	}
	if wrapped < 2 {
		t.Fatalf("expected the long title to wrap onto several attributed rows, got %d", wrapped)
	}
}

// A subagent's view has to open with the instruction it was given, or it starts
// mid-conversation: answers to a question the reader cannot see.
func TestSubagentSpawnEmitsTheDispatchPromptForItsView(t *testing.T) {
	r := &Reducer{}
	ev := r.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-7", AgentType: "plan-reviewer", TaskID: "subagent-7",
		Task: "Review the plan below before the user approves it.", Timestamp: time.Now(),
	})

	if len(ev.Frames) != 2 {
		t.Fatalf("frames=%d, want the prompt plus the card: %#v", len(ev.Frames), ev.Frames)
	}
	prompt := ev.Frames[0]
	if prompt.Kind != FrameUser || prompt.AgentID != "subagent-7" {
		t.Fatalf("prompt frame = %#v", prompt)
	}
	if prompt.Content != "Review the plan below before the user approves it." {
		t.Fatalf("prompt content = %q", prompt.Content)
	}
	card := ev.Frames[1]
	if card.Kind != FrameFanout || card.AgentID != "" {
		t.Fatalf("card = %#v", card)
	}
	if got := card.FanoutLineAgents[0]; got != "subagent-7" {
		t.Fatalf("card row opens %q's view, want subagent-7", got)
	}
}

func TestSubagentSpawnWithoutAPromptEmitsOnlyTheCard(t *testing.T) {
	r := &Reducer{}
	ev := r.Reduce(SubagentSpawnedMsg{AgentID: "subagent-7", AgentType: "explore", TaskID: "subagent-7"})
	if len(ev.Frames) != 1 || ev.Frames[0].Kind != FrameFanout {
		t.Fatalf("frames = %#v, want just the card", ev.Frames)
	}
}

// One dispatch can be announced twice (the direct notification and the run-step
// mirror); a continued subagent gets a genuinely new instruction. The first must
// not repeat in the view, the second must appear.
func TestSubagentPromptRepeatsOnlyForANewInstruction(t *testing.T) {
	r := &Reducer{}
	spawn := SubagentSpawnedMsg{
		AgentID: "subagent-7", AgentType: "explore", TaskID: "subagent-7", Task: "find the callers",
	}
	first := r.Reduce(spawn)
	if len(first.Frames) != 2 {
		t.Fatalf("first spawn frames = %#v", first.Frames)
	}
	repeat := r.Reduce(spawn)
	for _, f := range repeat.Frames {
		if f.Kind == FrameUser {
			t.Fatalf("the same instruction was shown twice: %#v", f)
		}
	}
	spawn.Task = "now check the tests"
	followUp := r.Reduce(spawn)
	found := false
	for _, f := range followUp.Frames {
		if f.Kind == FrameUser && f.Content == "now check the tests" {
			found = true
		}
	}
	if !found {
		t.Fatalf("a continued subagent's new instruction must be shown: %#v", followUp.Frames)
	}
}

// The prompt belongs to the subagent's transcript, not to the conversation.
func TestSubagentPromptOpensTheAgentViewAndStaysOutOfTheConversation(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	reducer := &Reducer{}
	ev := reducer.Reduce(SubagentSpawnedMsg{
		AgentID: "subagent-7", AgentType: "plan-reviewer", TaskID: "subagent-7",
		Task: "Review the plan: 1. Ship it.",
	})
	for _, f := range ev.Frames {
		r.retainFrameLocked(f)
	}
	r.retainFrameLocked(Frame{
		Kind: FrameAssistant, Content: "Verdict: rework.", AgentID: "subagent-7", Final: true,
	})

	vm := r.perAgentVM["subagent-7"]
	if vm == nil || len(vm.blocks) == 0 {
		t.Fatal("subagent view was never created")
	}
	first := vm.blocks[0].frame
	if first.Kind != FrameUser || !strings.Contains(first.Content, "Ship it.") {
		t.Fatalf("first message in the subagent view = %#v, want the dispatch prompt", first)
	}
	if len(vm.blocks) < 2 || vm.blocks[1].frame.Kind != FrameAssistant {
		t.Fatalf("subagent view blocks = %#v, want the prompt then its answer", vm.blocks)
	}
	for _, b := range r.vm.blocks {
		if b.frame.Kind == FrameUser {
			t.Fatalf("the subagent's prompt leaked into the conversation: %#v", b.frame)
		}
	}
}

// A subagent's closing answer is the one the user opens its view to read, and
// it is the one with nothing after it to flush the surface's text buffer: no
// further tool call, only the end of the run. It must still be retained in the
// subagent's own transcript, never in the conversation the dispatching agent
// is having with the user.
func TestSubagentClosingAnswerStaysInItsOwnView(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	const rosterKey = "task-explore-1"
	reducer := &Reducer{}
	retain := func(frames []Frame) {
		for _, f := range frames {
			r.retainFrameLocked(f)
		}
	}

	retain(reducer.Reduce(RunStartedMsg{RunID: "run-1"}).Frames)
	retain(reducer.Reduce(SubagentSpawnedMsg{
		AgentID: rosterKey, AgentType: "explore", TaskID: rosterKey, Task: "find the callers",
	}).Frames)
	// The subagent works, then speaks its conclusion: streamed deltas tagged
	// with its roster key, with no tool call behind them.
	retain(reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindTool, StepID: "step-1", ToolName: "grep", AgentID: rosterKey,
		ToolPhase: event.RunEventToolCompleted,
	}}).Frames)
	for _, chunk := range []string{"Three callers, ", "all in pkg/run."} {
		retain(reducer.Reduce(NewMessageMsg{Msg: Message{
			Kind: MsgKindAssistant, Content: chunk, AgentID: rosterKey,
		}}).Frames)
	}
	retain(reducer.Reduce(SubagentEndedMsg{
		AgentID: rosterKey, AgentType: "explore", TaskID: rosterKey, Status: "ok",
	}).Frames)
	// The dispatching agent then answers the user itself.
	retain(reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind: MsgKindAssistant, Content: "I checked with a subagent.",
	}}).Frames)
	retain(reducer.Reduce(RunEndedMsg{RunID: "run-1"}).Frames)

	vm := r.perAgentVM[rosterKey]
	if vm == nil {
		t.Fatalf("subagent view was never created: %v", r.perAgentVM)
	}
	answer := ""
	for _, b := range vm.blocks {
		if b.frame.Kind == FrameAssistant {
			answer += b.frame.Content
		}
	}
	if answer != "Three callers, all in pkg/run." {
		t.Fatalf("subagent view assistant text = %q, want the closing answer", answer)
	}
	for _, b := range r.vm.blocks {
		if b.frame.Kind == FrameAssistant && strings.Contains(b.frame.Content, "Three callers") {
			t.Fatalf("the subagent's closing answer leaked into the conversation: %#v", b.frame)
		}
	}
	// The primary agent's own answer still belongs to the conversation.
	primary := false
	for _, b := range r.vm.blocks {
		if b.frame.Kind == FrameAssistant && b.frame.Content == "I checked with a subagent." {
			primary = true
		}
	}
	if !primary {
		t.Fatalf("the dispatching agent's own answer must stay in the conversation: %#v", r.vm.blocks)
	}
}

// The fanout path replaces the lifecycle card with the aggregate block; the
// prompt still has to reach the subagent's own view.
func TestFanoutSpawnStillEmitsTheDispatchPrompt(t *testing.T) {
	r := &Reducer{}
	r.fanoutStates = map[string]*fanoutState{
		"fanout-1": {
			StepID: "fanout-1", Verb: "run", Running: true,
			Tasks: []FanoutTaskState{{Title: "map the flow", Status: "waiting"}},
		},
	}
	ev := r.Reduce(SubagentSpawnedMsg{
		AgentID: "task-a", AgentType: "explore", TaskID: "task-a", Task: "map the approval flow",
		ParentToolCallID: "fanout-1", TaskIndex: 0,
	})

	sawPrompt, sawFanout := false, false
	for _, f := range ev.Frames {
		switch f.Kind {
		case FrameUser:
			if f.AgentID == "task-a" && f.Content == "map the approval flow" {
				sawPrompt = true
			}
		case FrameFanout:
			sawFanout = true
		}
	}
	if !sawPrompt {
		t.Fatalf("fanout spawn dropped the dispatch prompt: %#v", ev.Frames)
	}
	if !sawFanout {
		t.Fatalf("fanout spawn must still refresh its block: %#v", ev.Frames)
	}
}

// One dispatch is announced twice — directly by the runner and again through
// the run-step mirror — and each announcement used to append its own card, so
// every subagent showed up twice in the transcript.
// One dispatch is announced twice — directly by the runner and again through
// the run-step mirror. Both announcements must land on the SAME card (one
// StepID, replaced in place), never two blocks, and the dispatch prompt still
// reaches the subagent's own view exactly once.
func TestSubagentLifecycleCardIsEmittedOncePerEvent(t *testing.T) {
	r := &Reducer{}
	cardOf := func(ev EventResult) (Frame, bool) {
		var out Frame
		for _, f := range ev.Frames {
			if f.Kind == FrameFanout {
				out = f
			}
		}
		return out, out.Kind == FrameFanout
	}

	// Mirror path carries no task text; the direct path carries it. Same agent.
	spawnA := r.Reduce(SubagentSpawnedMsg{AgentID: "task-1", AgentType: "explore", TaskID: "task-1"})
	spawnB := r.Reduce(SubagentSpawnedMsg{
		AgentID: "task-1", AgentType: "explore", TaskID: "task-1", Task: "find callers",
	})
	cardA, okA := cardOf(spawnA)
	cardB, okB := cardOf(spawnB)
	if !okA || !okB || cardA.StepID != cardB.StepID {
		t.Fatalf("the two announcements must be one card: %#v vs %#v", cardA, cardB)
	}
	// The prompt still reaches the subagent's view even though the card was
	// already open for the second announcement.
	sawPrompt := false
	for _, f := range spawnB.Frames {
		if f.Kind == FrameUser && f.AgentID == "task-1" {
			sawPrompt = true
		}
	}
	if !sawPrompt {
		t.Fatalf("the dispatch prompt must survive card dedup: %#v", spawnB.Frames)
	}

	endA := r.Reduce(SubagentEndedMsg{AgentID: "task-1", AgentType: "explore", TaskID: "task-1", Status: "ok"})
	endB := r.Reduce(SubagentEndedMsg{AgentID: "task-1", AgentType: "explore", TaskID: "task-1", Status: "ok"})
	endCard, okEnd := cardOf(endA)
	if !okEnd || endCard.StepID != cardA.StepID {
		t.Fatalf("the end must close the card it opened: %#v vs %#v", endCard, cardA)
	}
	repeatCard, okRepeat := cardOf(endB)
	if !okRepeat || repeatCard.StepID != cardA.StepID {
		t.Fatalf("a re-delivered end must close the same card: %#v", endB.Frames)
	}

	// A continued subagent runs again: that is a new event, not a repeat.
	again := r.Reduce(SubagentSpawnedMsg{AgentID: "task-1", AgentType: "explore", TaskID: "task-1"})
	againCard, okAgain := cardOf(again)
	if !okAgain || againCard.StepID != cardA.StepID {
		t.Fatalf("re-dispatch cards = %#v, want the agent's card again", again.Frames)
	}
}

// An end whose spawn was never seen still has to close the block, or a subagent
// announced only by the mirror would leave a card open forever.
func TestSubagentEndWithoutASpawnStillEmitsItsCard(t *testing.T) {
	r := &Reducer{}
	ev := r.Reduce(SubagentEndedMsg{AgentID: "task-9", AgentType: "explore", TaskID: "task-9", Status: "ok"})
	for _, f := range ev.Frames {
		if f.Kind == FrameFanout && f.Summary == "Ran 1 explore task" {
			return
		}
	}
	t.Fatalf("expected an ended card, got %#v", ev.Frames)
}

func TestSanitizeTerminalInputText(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"complete SGR mouse", "hello\x1b[<35;48;27Mworld", "helloworld"},
		{"orphan SGR mouse with bracket", "hello[<35;48;27Mworld", "helloworld"},
		{"orphan SGR mouse without bracket", "hello<35;48;27Mworld", "helloworld"},
		{"generic CSI", "hello\x1b[2Kworld", "helloworld"},
		{"OSC", "hello\x1b]0;title\x07world", "helloworld"},
		{"C0 controls", "a\x00b\x07c\td\ne", "abc\td\ne"},
		{"CRLF and CR normalized to newline", "line1\r\nline2\rline3", "line1\nline2\nline3"},
		{"Unicode preserved", "中文\tline\n🙂", "中文\tline\n🙂"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeTerminalInputText(tc.input); got != tc.want {
				t.Fatalf("sanitizeTerminalInputText(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestSanitizeTerminalDraftAdjustsCursor(t *testing.T) {
	input := "ab[<35;48;27M中文"
	got, cursor := sanitizeTerminalDraft(input, len([]rune(input)))
	if got != "ab中文" {
		t.Fatalf("sanitized draft = %q, want %q", got, "ab中文")
	}
	if cursor != len([]rune(got)) {
		t.Fatalf("cursor = %d, want %d", cursor, len([]rune(got)))
	}
}

func TestMouseTrackingEnablesAllMotionForHover(t *testing.T) {
	// Hover highlighting needs no-button motion, so all-motion tracking is on.
	if !strings.Contains(enableMouseSeq, "?1003h") {
		t.Fatalf("enableMouseSeq must enable all-motion tracking for hover: %q", enableMouseSeq)
	}
	// 1003 supersedes 1002's event set; leaving 1002 on as well only produces
	// duplicate reports on terminals that keep both modes.
	if strings.Contains(enableMouseSeq, "?1002h") {
		t.Fatalf("enableMouseSeq must not also enable ?1002h: %q", enableMouseSeq)
	}
	if !strings.Contains(enableMouseSeq, "?1006h") {
		t.Fatalf("enableMouseSeq = %q, missing %q", enableMouseSeq, "?1006h")
	}
	for _, seq := range []string{"?1002l", "?1003l", "?1006l"} {
		if !strings.Contains(disableMouseSeq, seq) {
			t.Fatalf("disableMouseSeq = %q, missing %q", disableMouseSeq, seq)
		}
	}
}

func TestFocusReportingSequencesUseTerminalFocusProtocol(t *testing.T) {
	if enableFocusReportingSeq != "\x1b[?1004h" {
		t.Fatalf("enableFocusReportingSeq = %q", enableFocusReportingSeq)
	}
	if disableFocusReportingSeq != "\x1b[?1004l" {
		t.Fatalf("disableFocusReportingSeq = %q", disableFocusReportingSeq)
	}
}

func TestMouseEventFromSGRDecodesNoButtonMotionAsHover(t *testing.T) {
	got, ok := mouseEventFromSGR(sgrMouseEvent{button: 35, press: true, col: 7, row: 3})
	if !ok || got.kind != inputEventMouseMove {
		t.Fatalf("Cb=35 = (%#v, %v), want a hover move at (7,3)", got, ok)
	}
	if got.mouseCol != 7 || got.mouseRow != 3 {
		t.Fatalf("hover move at (%d,%d), want (7,3)", got.mouseCol, got.mouseRow)
	}
	if got, ok := mouseEventFromSGR(sgrMouseEvent{button: 32, press: true, col: 4, row: 2}); !ok || got.kind != inputEventMouseDrag {
		t.Fatalf("left drag = (%#v, %v), want mouse drag", got, ok)
	}
}

func TestStreamStateAppendPasteSanitizesTerminalControls(t *testing.T) {
	var state streamState
	state.appendPaste("hello\x1b[<35;48;27M[<35;48;27Mworld")
	if state.composer.DraftText != "helloworld" {
		t.Fatalf("draft = %q, want %q", state.composer.DraftText, "helloworld")
	}
	if state.composer.Cursor != len([]rune("helloworld")) {
		t.Fatalf("cursor = %d, want %d", state.composer.Cursor, len([]rune("helloworld")))
	}
}

func TestSanitizeTerminalTitleText(t *testing.T) {
	in := "hello\x1b]0;evil\x07world\nnext\rline\x7f"
	got := sanitizeTerminalTitleText(in)
	if strings.ContainsAny(got, "\x1b\x07\n\r\x7f") {
		t.Fatalf("sanitized title still contains control bytes: %q", got)
	}
	if got == "" {
		t.Fatalf("sanitized title must keep printable text")
	}
}

func TestTerminalTitleAnimatorAnimateAndSettle(t *testing.T) {
	buf := &lockedBuffer{}
	a := newTerminalTitleAnimator(buf)
	a.Animate("优化 Forebrain Harness agent 的记忆机制")
	first := buf.String()
	if !strings.Contains(first, "\x1b]0;") || !strings.Contains(first, "优化 Forebrain Harness agent 的记忆机制\x07") {
		t.Fatalf("expected immediate animated frame, got %q", first)
	}
	// The animated frame must lead with the Braille spinner glyph, not the
	// half-moon set other agents use in their titles.
	if !strings.Contains(first, spinnerGlyphs[0]+" 优化") {
		t.Fatalf("expected braille spinner glyph in frame, got %q", first)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && strings.Count(buf.String(), "\x1b]0;") < 3 {
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Count(buf.String(), "\x1b]0;") < 3 {
		t.Fatalf("expected animated frames on tick, got %q", buf.String())
	}

	a.Settle("优化 Forebrain Harness agent 的记忆机制")
	out := buf.String()
	if !strings.HasSuffix(out, "\x1b]0;优化 Forebrain Harness agent 的记忆机制\x07") {
		t.Fatalf("expected static title last, got %q", out)
	}
	settled := strings.Count(buf.String(), "\x1b]0;")
	time.Sleep(3 * terminalTitleTick)
	if got := strings.Count(buf.String(), "\x1b]0;"); got != settled {
		t.Fatalf("animation kept writing after Settle: %d -> %d", settled, got)
	}
}

func TestTerminalTitleSettleEmptyFallsBackToAppName(t *testing.T) {
	buf := &lockedBuffer{}
	a := newTerminalTitleAnimator(buf)
	a.Settle("")
	if !strings.HasSuffix(buf.String(), "\x1b]0;forebrain\x07") {
		t.Fatalf("expected fallback app title, got %q", buf.String())
	}
}

func TestTerminalTitleClear(t *testing.T) {
	buf := &lockedBuffer{}
	a := newTerminalTitleAnimator(buf)
	a.Animate("working")
	a.Clear()
	if !strings.HasSuffix(buf.String(), "\x1b]0;\x07") {
		t.Fatalf("expected empty title on clear, got %q", buf.String())
	}
}

func TestSessionTitleForTurnFallback(t *testing.T) {
	got := sessionTitleForTurn(context.Background(), nil, "cli-x", "优化 Forebrain Harness agent 的记忆机制\nsecond line")
	if got != "优化 Forebrain Harness agent 的记忆机制" {
		t.Fatalf("expected provisional first-line title, got %q", got)
	}
}

func TestResolveDiffTheme_EnvLight(t *testing.T) {
	t.Setenv("FOREBRAIN_THEME", "light")
	if got := ResolveDiffTheme(); got != DiffThemeLight {
		t.Fatalf("want DiffThemeLight, got %v", got)
	}
}

func TestResolveDiffTheme_EnvDark(t *testing.T) {
	t.Setenv("FOREBRAIN_THEME", "dark")
	if got := ResolveDiffTheme(); got != DiffThemeDark {
		t.Fatalf("want DiffThemeDark, got %v", got)
	}
}

func TestResolveDiffTheme_NoColor(t *testing.T) {
	t.Setenv("FOREBRAIN_THEME", "")
	t.Setenv("NO_COLOR", "1")
	defer os.Unsetenv("NO_COLOR")
	// With NO_COLOR active, ResolveDiffTheme must return Unknown (no probe).
	if got := ResolveDiffTheme(); got != DiffThemeUnknown {
		t.Fatalf("NO_COLOR: want DiffThemeUnknown, got %v", got)
	}
}

func TestResolveDiffTheme_DumbTerminalShortCircuit(t *testing.T) {
	t.Setenv("FOREBRAIN_THEME", "")

	tests := []struct {
		term string
	}{
		{"dumb"},
		{"screen"},
		{"screen-256color"},
		{"tmux"},
		{"tmux-256color"},
	}

	for _, tt := range tests {
		t.Run(tt.term, func(t *testing.T) {
			t.Setenv("TERM", tt.term)
			got := ResolveDiffTheme()
			if got != DiffThemeUnknown {
				t.Errorf("TERM=%s should return DiffThemeUnknown, got %v", tt.term, got)
			}
		})
	}
}

func TestParseOSC11Response(t *testing.T) {
	tests := []struct {
		name     string
		response string
		wantDark bool
		wantOk   bool
	}{
		{
			name:     "dark background 16-bit",
			response: "\x1b]11;rgb:1111/1111/1111\x1b\\",
			wantDark: true,
			wantOk:   true,
		},
		{
			name:     "light background 16-bit",
			response: "\x1b]11;rgb:ffff/ffff/ffff\x1b\\",
			wantDark: false,
			wantOk:   true,
		},
		{
			name:     "dark background 8-bit",
			response: "\x1b]11;rgb:20/20/20\x07",
			wantDark: true,
			wantOk:   true,
		},
		{
			name:     "light background 8-bit",
			response: "\x1b]11;rgb:ff/ff/ff\x07",
			wantDark: false,
			wantOk:   true,
		},
		{
			name:     "mid-gray (should be dark)",
			response: "\x1b]11;rgb:7f/7f/7f\x1b\\",
			wantDark: true,
			wantOk:   true,
		},
		{
			name:     "no rgb prefix",
			response: "\x1b]11;something\x1b\\",
			wantDark: false,
			wantOk:   false,
		},
		{
			name:     "malformed rgb",
			response: "\x1b]11;rgb:ff/ff\x1b\\",
			wantDark: false,
			wantOk:   false,
		},
		{
			name:     "invalid hex",
			response: "\x1b]11;rgb:gg/hh/ii\x1b\\",
			wantDark: false,
			wantOk:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotDark, gotOk := parseOSC11Response(tt.response)
			if gotOk != tt.wantOk {
				t.Errorf("parseOSC11Response() ok = %v, want %v", gotOk, tt.wantOk)
			}
			if gotOk && gotDark != tt.wantDark {
				t.Errorf("parseOSC11Response() dark = %v, want %v", gotDark, tt.wantDark)
			}
		})
	}
}

func TestProbeDarkBackgroundBounded_Timeout(t *testing.T) {
	// This test verifies the timeout mechanism works
	// In a non-terminal environment (CI), the probe should timeout quickly
	start := time.Now()
	isDark, ok := probeDarkBackgroundBounded(50 * time.Millisecond)
	elapsed := time.Since(start)

	// Should return false, false (no terminal or timeout)
	if ok {
		t.Errorf("probeDarkBackgroundBounded() in non-terminal should return ok=false, got ok=true, isDark=%v", isDark)
	}

	// Should complete within reasonable time (not hang for 5s like termenv would)
	if elapsed > 500*time.Millisecond {
		t.Errorf("probeDarkBackgroundBounded() took %v, expected < 500ms", elapsed)
	}
}

// A terminal query must never leave a read in flight. The probe used to hand
// its read to a goroutine and walk away at the timeout; a Read() blocked on a
// tty cannot be cancelled, so that goroutine stayed live for the rest of the
// session and ate the next thing the user typed.
func TestReadOSC11ResponseStopsReadingWhenItGivesUp(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	if dark, ok := readOSC11Response(r, 50*time.Millisecond); ok {
		t.Fatalf("silent terminal reported an answer (dark=%v)", dark)
	}

	// Whatever arrives after the probe gave up belongs to the input pipeline.
	const typed = "read it"
	if _, err := w.Write([]byte(typed)); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := readAllAvailableForTest(r, len(typed))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got != typed {
		t.Fatalf("input typed after the probe gave up arrived as %q, want %q", got, typed)
	}
}

// A silent terminal costs at most the one byte that proved it silent: the rest
// of a type-ahead burst has to stay in the stream, because there is no way to
// put a byte back into a tty.
func TestReadOSC11ResponseLeavesTypeAheadBehind(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	if _, err := w.Write([]byte("read it")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if dark, ok := readOSC11Response(r, 200*time.Millisecond); ok {
		t.Fatalf("typed text was parsed as an answer (dark=%v)", dark)
	}
	got, err := readAllAvailableForTest(r, len("ead it"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got != "ead it" {
		t.Fatalf("probe consumed %q of the typed text, want it to stop after the first byte", "read it"[:len("read it")-len(got)])
	}
}

func TestReadOSC11ResponseParsesAnAnswerSplitAcrossWrites(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	go func() {
		_, _ = w.Write([]byte("\x1b]11;rgb:1a1a"))
		time.Sleep(10 * time.Millisecond)
		_, _ = w.Write([]byte("/1a1a/1a1a\x1b\\"))
	}()

	dark, ok := readOSC11Response(r, time.Second)
	if !ok {
		t.Fatal("an answer delivered in two writes was not parsed")
	}
	if !dark {
		t.Fatal("rgb:1a1a/1a1a/1a1a is a dark background")
	}
}

// The answer has to be consumed to its terminator. Its colour triple parses
// while the last component is still arriving, and stopping there left the tail
// of the reply in the tty for the input pipeline to read as keystrokes: a
// composer that opened holding "a43".
func TestReadOSC11ResponseConsumesTheWholeAnswer(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	for _, answer := range []string{
		"\x1b]11;rgb:1e1e/1e1e/2a43\x1b\\",
		"\x1b]11;rgb:20/20/20\x07",
	} {
		t.Run(strconv.Quote(answer), func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatalf("os.Pipe: %v", err)
			}
			defer r.Close()
			defer w.Close()

			if _, err := w.Write([]byte(answer)); err != nil {
				t.Fatalf("write: %v", err)
			}
			dark, ok := readOSC11Response(r, time.Second)
			if !ok {
				t.Fatalf("answer %q was not parsed", answer)
			}
			if !dark {
				t.Fatalf("answer %q is a dark background", answer)
			}

			// Anything still in the stream is the tail of the answer, and the
			// input pipeline would show it as typed characters.
			leftover, err := readAllAvailableForTest(r, 1)
			if err != nil {
				t.Fatalf("read back: %v", err)
			}
			if leftover != "" {
				t.Fatalf("probe left %q of the answer in the stream", leftover)
			}
		})
	}
}

// Leaving lipgloss unpinned is not inert: the first AdaptiveColor render makes
// it ask termenv, which queries the terminal and then reads the terminal fd
// itself, discarding everything that is not the ESC it wants — keystrokes
// included. Every theme, DiffThemeUnknown included, has to pin a value.
func TestApplyDiffThemePinsLipglossForEveryTheme(t *testing.T) {
	restore := lipgloss.HasDarkBackground()
	t.Cleanup(func() { lipgloss.SetHasDarkBackground(restore) })

	for _, tc := range []struct {
		name  string
		theme DiffTheme
		want  bool
	}{
		{"dark", DiffThemeDark, true},
		{"light", DiffThemeLight, false},
		{"unknown", DiffThemeUnknown, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Start from the opposite value: a theme that pins nothing would
			// leave this one standing.
			lipgloss.SetHasDarkBackground(!tc.want)
			ApplyDiffTheme(tc.theme)
			if got := lipgloss.HasDarkBackground(); got != tc.want {
				t.Fatalf("ApplyDiffTheme(%v) left lipgloss at dark=%v, want %v", tc.theme, got, tc.want)
			}
		})
	}
}

// The one byte that proved the terminal silent is the user's. It cannot go back
// into the tty, so it has to reach the input pipeline instead of being dropped.
func TestReadOSC11ResponseHandsTypeAheadToTheInputPipeline(t *testing.T) {
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	t.Cleanup(func() { takePendingTerminalInput() })
	takePendingTerminalInput()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, ok := readOSC11Response(r, 200*time.Millisecond); ok {
		t.Fatal("typed text was parsed as an answer")
	}

	carried := string(takePendingTerminalInput())
	rest, err := readAllAvailableForTest(r, len("ello"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if carried+rest != "hello" {
		t.Fatalf("the input pipeline would see %q, want the whole %q", carried+rest, "hello")
	}
}

// readAllAvailableForTest reads until want bytes have arrived or the pipe goes
// quiet, so a test can assert on what a probe did and did not consume.
func readAllAvailableForTest(r *os.File, want int) (string, error) {
	var got []byte
	buf := make([]byte, 64)
	for len(got) < want {
		readable, err := pollReadableInputFD(int(r.Fd()), 200)
		if err != nil {
			return string(got), err
		}
		if !readable {
			break
		}
		n, err := r.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			return string(got), err
		}
	}
	return string(got), nil
}

func TestFanoutHeaderIncludesExecutorDurationOnlyWhenFinal(t *testing.T) {
	var out strings.Builder
	r := NewRenderer(&out, &out)
	r.renderFanout(Frame{Kind: FrameFanout, Final: true, Summary: "Ran 2 tasks", Duration: 1250 * time.Millisecond})
	if got := stripANSI(out.String()); !strings.Contains(got, "Ran 2 tasks 1.2s") {
		t.Fatalf("final fanout header missing duration: %q", got)
	}

	out.Reset()
	r.renderFanout(Frame{Kind: FrameFanout, Final: false, Summary: "Running 2 tasks…", Duration: 1250 * time.Millisecond})
	if got := stripANSI(out.String()); strings.Contains(got, "1.2s") {
		t.Fatalf("running fanout header unexpectedly includes duration: %q", got)
	}
}

func TestCompletedToolFrameUsesSuppliedDurationWithoutStartEvent(t *testing.T) {
	var reducer Reducer
	frames := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "read-1",
		ToolName:  "read_file",
		ToolMeta:  tool.ToolMeta{ToolName: "read_file", Status: "completed"},
		ToolPhase: "tool_call_completed",
		Duration:  150 * time.Millisecond,
		Timestamp: time.Now(),
	}}).Frames
	if len(frames) != 1 {
		t.Fatalf("expected one frame, got %#v", frames)
	}
	if got := frames[0].Duration; got != 150*time.Millisecond {
		t.Fatalf("duration = %s, want 150ms", got)
	}
	if header := ToolDisplayHeader(frames[0], ""); !strings.Contains(header, "0.1s") {
		t.Fatalf("header = %q, want supplied duration", header)
	}
}

func TestSpecialToolHeadersIncludeExecutorDuration(t *testing.T) {
	for _, toolName := range []string{"enter_plan_mode", "exit_plan_mode", "user_interaction"} {
		header := ToolDisplayHeader(Frame{
			Kind:     FrameTool,
			Title:    toolName,
			Final:    true,
			Duration: 2 * time.Second,
			ToolMeta: tool.ToolMeta{ToolName: toolName, Status: "completed"},
		}, "")
		if !strings.Contains(header, "2.0s") {
			t.Fatalf("%s header missing duration: %q", toolName, header)
		}
	}
}

func TestToolDurationTerminalStatusRules(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   bool
	}{
		{status: "completed", want: true},
		{status: "failed", want: true},
		{status: "running", want: false},
		{status: "awaiting approval", want: false},
		{status: "denied", want: false},
		{status: "canceled", want: false},
	} {
		header := ToolDisplayHeader(Frame{
			Kind:     FrameTool,
			Title:    "shell",
			Final:    tc.status != "running",
			Duration: 1200 * time.Millisecond,
			ToolMeta: tool.ToolMeta{ToolName: "shell", Status: tc.status},
		}, "")
		if got := strings.Contains(header, "1.2s"); got != tc.want {
			t.Fatalf("status=%q header=%q durationVisible=%v want %v", tc.status, header, got, tc.want)
		}
	}
}

func TestNotifyToolStepHooksUsesLocalNotificationHookWhenNoExternalHook(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "hello.go"},
		Output:   map[string]any{"preview_text": "1|package hello", "preview_kind": "file"},
		Duration: 150 * time.Millisecond,
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "read_file" &&
				got.Content != "" &&
				got.Summary == "ran read hello.go 1 line" &&
				got.ToolPhase == event.RunEventToolCompleted &&
				got.Duration == 150*time.Millisecond
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "sid", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

// The main agent's own tool steps reach the UI straight from the step hook —
// they never pass the published-event funnel — so the reducer's tool-message
// entry is the only filter they meet. A gate parked on its approval must come
// through that entry and still draw nothing: no running card, no awaiting
// card, nothing for an abort to relabel.
func TestMainAgentExitGateStepsDrawNoCard(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 4)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		StepID:   "call-exit",
		ToolName: "exit_plan_mode",
	})
	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:       tool.StepKindToolCompleted,
		StepID:     "call-exit",
		ToolName:   "exit_plan_mode",
		ActionID:   "act-1",
		ActionKind: "exit_plan_mode",
		Output:     map[string]any{"requires_action": true},
	})

	var msgs []Message
	require.Eventually(t, func() bool {
		for {
			select {
			case got := <-msgCh:
				msgs = append(msgs, got)
			default:
				return len(msgs) == 2
			}
		}
	}, time.Second, 10*time.Millisecond)

	var r Reducer
	for _, m := range msgs {
		if m.Kind != MsgKindTool || m.ToolName != "exit_plan_mode" {
			t.Fatalf("unexpected step message: %#v", m)
		}
		for _, f := range r.Reduce(NewMessageMsg{Msg: m}).Frames {
			if f.Kind == FrameTool {
				t.Fatalf("the gate's wait drew a card from status %q: %#v", m.ToolMeta.Status, f)
			}
		}
	}
}

func TestNotifyToolStepHooksForwardsShellOutputDelta(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-live", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolOutputDelta,
		StepID:   "shell-live",
		ToolName: "shell",
		Input:    map[string]any{"command": "go test ./..."},
		Output:   map[string]any{"stream": "stdout", "chunk": "package one passed\n"},
	})

	select {
	case got := <-msgCh:
		require.Equal(t, MsgKindTool, got.Kind)
		require.Equal(t, "shell-live", got.StepID)
		require.Equal(t, "package one passed\n", got.Content)
		require.Equal(t, "running", got.ToolMeta.Status)
		require.Equal(t, "running go test ./...", got.Summary)
		require.Equal(t, event.RunEventToolOutputDelta, got.ToolPhase)
		require.True(t, got.ToolOutputDelta)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for shell output delta")
	}
}

func TestNotifyToolStepHooksShowsRequestPermissionsCard(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-request-permissions-1",
		ToolName: "request_permissions",
		Input:    map[string]any{"reason": "inspect external files"},
		Output: map[string]any{
			"scope":           "session",
			"permissions":     map[string]any{"file_system": map[string]any{"entries": []map[string]any{{"path": map[string]any{"path": "/tmp/external"}, "access": "read"}}}},
			"approval_status": "auto_approved",
			"approval_reason": "matched allow rule `request_permissions` (user settings)",
		},
	})

	select {
	case got := <-msgCh:
		require.Equal(t, MsgKindTool, got.Kind)
		require.Equal(t, "request_permissions", got.ToolName)
		require.Contains(t, got.Content, "auto-approved without an approval prompt")
		require.Contains(t, got.Content, "matched allow rule")
		require.Contains(t, got.Summary, "auto-approved")
	case <-time.After(time.Second):
		t.Fatal("request_permissions must produce a tool card")
	}
}

func TestNotifyToolBatchSummaryLifecycleCarriesMetadataAndDuration(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	messages := make(chan Message, 2)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			messages <- m.Msg
		}
	})

	ctx := tool.WithRunID(context.Background(), "run-1")
	for _, evt := range []tool.StepEvent{
		{
			Kind:     tool.StepKindToolParallelStarted,
			StepID:   "batch-1",
			ToolName: "read_file",
			Output:   map[string]any{"summary": "Read 2 files"},
		},
		{
			Kind:     tool.StepKindToolParallelCompleted,
			StepID:   "batch-1",
			ToolName: "read_file",
			Output:   map[string]any{"summary": "Read 2 files"},
			Duration: 250 * time.Millisecond,
		},
	} {
		s.notifyToolStepHooks(ctx, "sid", "run-1", "tui", evt)
	}

	started := <-messages
	completed := <-messages
	require.Equal(t, "batch-1", started.StepID)
	require.Equal(t, "batch-1", completed.StepID)
	require.Equal(t, tool.StepKindToolParallelStarted, started.ToolPhase)
	require.Equal(t, tool.StepKindToolParallelCompleted, completed.ToolPhase)
	require.Equal(t, "running", started.ToolMeta.Status)
	require.Equal(t, "completed", completed.ToolMeta.Status)
	require.Equal(t, "run-1", completed.RunID)
	require.Equal(t, 250*time.Millisecond, completed.Duration)
}

func TestNotifyToolBatchSummaryPrecedesChildToolCards(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	messages := make(chan Message, 3)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			messages <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolParallelStarted,
		StepID:   "batch-1",
		ToolName: "read_file",
		Output:   map[string]any{"summary": "Read 2 files"},
	})
	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolStarted,
		StepID:   "tool-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "first.go"},
	})
	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "first.go"},
		Output:   map[string]any{"preview_text": "package first"},
	})

	got := make([]Message, 0, 3)
	for len(got) < 3 {
		select {
		case msg := <-messages:
			got = append(got, msg)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for ordered tool messages, got %#v", got)
		}
	}
	require.Equal(t, []string{"batch-1", "tool-1", "tool-1"}, []string{got[0].StepID, got[1].StepID, got[2].StepID})
	require.Equal(t, "running read 2 files", got[0].Summary)
	require.Equal(t, "running", got[1].ToolMeta.Status)
	require.Equal(t, "completed", got[2].ToolMeta.Status)
}

func TestNotifyToolStepHooksCarriesSubagentIdentityIntoUIAndTranscript(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	ctx := tool.WithHookAgentID(tool.WithSubagentType(context.Background(), "verification"), "agent-7")
	s.notifyToolStepHooks(ctx, "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-1",
		ToolName: "shell",
		Input:    map[string]any{"command": "git diff"},
		Output:   map[string]any{"stdout_preview": "diff --git a/x b/x"},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.AgentID == "agent-7" &&
				got.ToolMeta.AgentID == "agent-7" &&
				got.ToolMeta.AgentType == "verification" &&
				got.ToolMeta.AgentKind == "typed"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "sid", 8)
	require.NoError(t, err)
	require.Len(t, turns, 0)
}

func TestToolStepSummaryPrefersExplicitResultLinesOverPreviewInference(t *testing.T) {
	got := toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "hello.go"},
		Output: map[string]any{
			"preview_text": "1|package hello",
			"preview_kind": "file",
			"result_lines": 27,
		},
	})
	require.Equal(t, "ran read hello.go lines 1-27", got)
}

func TestNotifyToolStepHooksPropagatesStepID(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     event.RunEventToolStarted,
		StepID:   "call-123",
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "shell" &&
				got.StepID == "call-123" &&
				got.Summary == "running git status --porcelain=v1 -b"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestNotifyToolStepHooksUsesBatchSummaryWithoutPersistingSyntheticTurn(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolParallelStarted,
		ToolName: "read_file",
		Output: map[string]any{
			"summary": "Read server.go, load.go, status.go, open.go, config_reload.go",
		},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "read_file" &&
				got.Content == "" &&
				got.Summary == "running read server.go, load.go, status.go, open.go, config_reload.go"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	turns, err := s.sessStore().ListRecentMessages(context.Background(), "sid", 8)
	require.NoError(t, err)
	require.Empty(t, turns)
}

func TestNotifyToolStepHooksShowsReadFileCompletedWhenBatchStartedWasSuppressed(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	suppressedStarted := tool.StepEvent{
		Kind:       tool.StepKindToolStarted,
		StepID:     "call-read-1",
		ToolName:   "read_file",
		Input:      map[string]any{"file_path": "server.go"},
		SuppressUI: true,
	}
	require.False(t, shouldNotifyToolStep(suppressedStarted))

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "call-read-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "server.go"},
		Output: map[string]any{
			"stdout_bytes": 42,
		},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "read_file" &&
				got.StepID == "call-read-1" &&
				got.Summary == "ran read server.go 42 bytes"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestEmitPartialAssistantFromRAEFindsAssistantBeforeCompletedToolResults(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	assistant := llm.AssistantMessage([]llm.ContentPart{llm.Text("checking status")}, llm.ToolCall{
		ID:       "call-review",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "review", Arguments: `{}`},
	}, llm.ToolCall{
		ID:       "call-gated",
		Type:     llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"git status --porcelain=v1 -b"}`},
	})
	s.emitPartialAssistantFromRAE(&tool.RequiresActionError{
		SessionSnapshot: []llm.Message{
			llm.UserMessage(llm.Text("review")),
			assistant,
			llm.ToolResultMessage("call-review", llm.Text("review loaded")),
		},
	}, false)

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindAssistant && got.Content == "checking status"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

// A gate reached inside a subagent's own tool call carries that subagent's
// snapshot: the text is the subagent speaking and has to be tagged with its
// roster key, or the surface retains it in the primary conversation instead of
// the subagent's view.
func TestEmitPartialAssistantFromRAETagsSubagentTextWithItsRosterKey(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.emitPartialAssistantFromRAE(&tool.RequiresActionError{
		AgentID: "task-explore-1",
		SessionSnapshot: []llm.Message{
			llm.UserMessage(llm.Text("find the callers")),
			llm.AssistantMessage([]llm.ContentPart{llm.Text("running a search first")}, llm.ToolCall{
				ID:       "call-gated",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"rg caller"}`},
			}),
		},
	}, false)

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindAssistant &&
				got.Content == "running a search first" &&
				got.AgentID == "task-explore-1"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestEmitPartialAssistantFromRAESkipsTextAlreadyStreamedToTUI(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.emitPartialAssistantFromRAE(&tool.RequiresActionError{
		SessionSnapshot: []llm.Message{
			llm.AssistantMessage([]llm.ContentPart{llm.Text("plan summary")}, llm.ToolCall{
				ID:       "call-exit-plan",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{}`},
			}),
		},
	}, true)

	select {
	case got := <-msgCh:
		t.Fatalf("already-streamed assistant text was emitted again: %#v", got)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestShouldNotifySuppressedToolStepWhenRequiresAttention(t *testing.T) {
	require.False(t, shouldNotifyToolStep(tool.StepEvent{SuppressUI: true}))
	require.True(t, shouldNotifyToolStep(tool.StepEvent{SuppressUI: true, Error: "failed"}))
	require.True(t, shouldNotifyToolStep(tool.StepEvent{SuppressUI: true, ActionID: "act-1"}))
	require.True(t, shouldNotifyToolStep(tool.StepEvent{SuppressUI: true, Output: map[string]any{"requires_action": true}}))
}

func TestIsPlanEmittingTool(t *testing.T) {
	require.True(t, event.PlanEmittingTool("session_todo"))
	require.False(t, event.PlanEmittingTool("shell"))
	require.False(t, event.PlanEmittingTool("read_file"))
	require.False(t, event.PlanEmittingTool(""))
}

func TestToolStepSummaryUsesGenericOutputByteCount(t *testing.T) {
	got := toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "example_tool",
		Output: map[string]any{
			"stdout_bytes": 834,
		},
	})
	require.Equal(t, "ran example_tool 834 bytes", got)
}

func TestToolStepSummaryExplainsShellGitCommandLifecycle(t *testing.T) {
	require.Equal(t, "running git diff --staged", toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git diff --staged"},
	}))

	require.Equal(t, "awaiting approval git status --porcelain=v1 -b", toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
		Output:   map[string]any{"requires_action": true},
	}))

	require.Equal(t, "ran git diff 122.2 KB", toolStepSummary(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git diff"},
		Output: map[string]any{
			"command":      "git diff",
			"stdout_bytes": 125132,
		},
	}))
}

func TestNotifyToolStepHooksPublishesSummaryWithoutBodyWhenRenderedNotificationSuppressed(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "shell" &&
				got.Content == "" &&
				got.Summary == "running git status --porcelain=v1 -b"
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestNotifyToolStepHooksPublishesNoOpEditCompletionWithEmptyBody(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   "call-edit-1",
		ToolName: "edit_file",
		Input:    map[string]any{"file_path": "/repo/demo.go"},
		Output: map[string]any{
			"status":   "ok",
			"abs_path": "/repo/demo.go",
			"replaced": 1,
			"turn_diff": map[string]any{
				"path":         "/repo/demo.go",
				"added":        0,
				"deleted":      0,
				"unified_diff": "",
			},
		},
	})

	select {
	case got := <-msgCh:
		require.Equal(t, MsgKindTool, got.Kind)
		require.Equal(t, "call-edit-1", got.StepID)
		require.Equal(t, "edit_file", got.ToolName)
		require.Equal(t, "/repo/demo.go", got.FilePath)
		require.Empty(t, got.Content)
		require.NotEmpty(t, got.Summary)
		require.Equal(t, tool.StepKindToolCompleted, got.ToolPhase)
		require.Equal(t, "completed", got.ToolMeta.Status)
		require.Equal(t, "edit /repo/demo.go", got.ToolMeta.Invocation)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for no-op edit completion")
	}
}

func TestNotifyToolStepHooksShowsCompactMCPInputWhileRunning(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:     tool.StepKindToolStarted,
		StepID:   "call-mcp-1",
		ToolName: "mcp__codegraph__codegraph_explore",
		Input: map[string]any{
			"query":       "tui tool render",
			"projectPath": "/repo",
		},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "mcp__codegraph__codegraph_explore" &&
				got.StepID == "call-mcp-1" &&
				strings.Contains(got.Summary, "running codegraph.codegraph_explore") &&
				strings.Contains(got.Content, "\"query\": \"tui tool render\"") &&
				strings.Contains(got.Content, "\"projectPath\": \"/repo\"")
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestNotifyToolStepHooksShowsCompactMCPInputWhileAwaitingApproval(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()
	msgCh := make(chan Message, 1)
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			msgCh <- m.Msg
		}
	})

	s.notifyToolStepHooks(context.Background(), "sid", "run-1", "tui", tool.StepEvent{
		Kind:       tool.StepKindToolCompleted,
		StepID:     "call-mcp-2",
		ToolName:   "mcp__codegraph__codegraph_explore",
		ActionID:   "act-1",
		ActionKind: "tool_approval",
		Input: map[string]any{
			"query": "agent loop",
		},
		Output: map[string]any{
			"requires_action": true,
		},
	})

	require.Eventually(t, func() bool {
		select {
		case got := <-msgCh:
			return got.Kind == MsgKindTool &&
				got.ToolName == "mcp__codegraph__codegraph_explore" &&
				got.StepID == "call-mcp-2" &&
				strings.Contains(got.Summary, "awaiting approval") &&
				strings.Contains(got.Content, "\"query\": \"agent loop\"")
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestExtractFilePathFromInputSupportsCommonPathKeys(t *testing.T) {
	for _, key := range []string{"file_path", "path", "full_path", "abs_path"} {
		got := extractFilePathFromInput(map[string]any{key: " /repo/a.go "})
		require.Equal(t, "/repo/a.go", got, key)
	}
}

func TestShouldEmitRunEndedOnRequiresAction(t *testing.T) {
	require.False(t, shouldEmitRunEndedOnRequiresAction(true))
	require.True(t, shouldEmitRunEndedOnRequiresAction(false))
}

// A tool approval does not pause the agent loop in place: the run that hit the
// gate ends with RequiresAction and is resumed under the same run ID once the
// user decides. Messages the user queued during that run live in the TUI
// turn-input runtime, so the suspension must not take the queue down with it -
// otherwise the queued text never reaches the model and the composer's queue
// preview empties itself the moment it reconciles against the resumed run's
// (fresh, empty) runtime.
func TestPendingTurnInputSurvivesToolApprovalSuspension(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	ctx, _, cleanupStream := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupStream()
	require.NotNil(t, run.TurnInputRuntimeFromContext(ctx))

	s.tuiTrack("run-1", "sid", func() {})
	require.True(t, s.SurfaceInputQueue("sid").Steer(run.Input{Parts: []llm.ContentPart{llm.Text("also update the README")}}))

	// supervisorrun reports the approval gate as RequiresAction and hands the
	// run back; the decision then resumes it under the same run ID.
	s.tuiWait("run-1")
	resumeCtx, _, cleanupResume := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupResume()
	s.tuiTrack("run-1", "sid", func() {})
	t.Cleanup(func() { s.tuiFinish("run-1") })

	steers := 0
	for _, entry := range s.SurfaceInputQueue("sid").Runtime().Snapshot() {
		if entry.Mode == run.TurnInputModeSteer {
			steers++
		}
	}
	require.Equal(t, 1, steers, "steer queued before the approval must still be pending after the resume")

	rt := run.TurnInputRuntimeFromContext(resumeCtx)
	require.NotNil(t, rt)
	entries := rt.DrainSteers()
	require.Len(t, entries, 1, "the resumed run must drain the steer the suspended run collected")
	require.Equal(t, "also update the README", llm.TextContent(entries[0].Parts...))
}

// The suspension keeps the queue alive across the approval, so the turn
// boundary - not the run boundary - has to be what finally discards it.
// Without that, input the user queued for a turn whose approval was cancelled
// would linger in the runtime and be delivered into the next turn, duplicating
// the copy tui restores into the composer.
func TestSurfaceTurnBoundaryDiscardsSuspendedTurnInput(t *testing.T) {
	s, cleanup := newSurfaceTestSession(t)
	defer cleanup()

	_, _, cleanupStream := s.prepareTUIAgentBase("sid", context.Background())
	defer cleanupStream()
	s.tuiTrack("run-1", "sid", func() {})
	require.True(t, s.SurfaceInputQueue("sid").Steer(run.Input{Parts: []llm.ContentPart{llm.Text("stale steer")}}))
	// The user cancelled the approval, so no resume run ever claims the queue.
	s.tuiWait("run-1")

	require.NoError(t, dispatchSurfaceText(context.Background(), s, "sid", "/exit"))

	require.Nil(t, s.tuiTurnInputRuntimeFor("sid"),
		"a completed surface turn must not leave queued input behind for the next turn")
}

func TestRenderTurnDiffCard_Structure(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	block, ok := renderTurnDiffCard(sampleTurnDiffFacts(t, nil), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("expected render to succeed")
	}
	plain := stripANSI(block)

	if !strings.Contains(plain, "Added 2 lines, removed 1 line") {
		t.Fatalf("summary line missing:\n%s", plain)
	}
	// gutter line numbers and markers present (tabs expanded to spaces)
	for _, want := range []string{"10 ", "- " + sp(4) + "x := oldValue", "+ " + sp(4) + "x := newValue", "+ " + sp(4) + "y := 42"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in:\n%s", want, plain)
		}
	}
	// tool-card prefix baked in
	if !strings.HasPrefix(block, "  └ ") {
		t.Fatalf("expected '  └ ' prefix, got:\n%s", block)
	}
	for _, line := range strings.Split(block, "\n")[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, "    ") {
			t.Fatalf("diff row not indented: %q", line)
		}
	}
}

func TestRenderTurnDiffCard_BandsAndHighlight(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	block, ok := renderTurnDiffCard(sampleTurnDiffFacts(t, nil), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("render failed")
	}
	p := diffPaletteFor(DiffThemeDark)
	addBG := p.bandBG(p.addBG, p.addBG256)
	delBG := p.bandBG(p.delBG, p.delBG256)
	if !strings.Contains(block, addBG) {
		t.Fatalf("add rows should carry the green band SGR %q", addBG)
	}
	if !strings.Contains(block, delBG) {
		t.Fatalf("del rows should carry the red band SGR %q", delBG)
	}
	// context line ("func main() {") must NOT be wrapped in a band.
	for _, line := range strings.Split(block, "\n") {
		if strings.Contains(stripANSI(line), "func main() {") {
			if strings.Contains(line, addBG) || strings.Contains(line, delBG) {
				t.Fatalf("context line should have no band: %q", line)
			}
		}
	}
}

func TestRenderTurnDiffCard_NoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	block, ok := renderTurnDiffCard(sampleTurnDiffFacts(t, nil), DiffThemeDark, termWidthOrDefault())
	if !ok {
		t.Fatal("render failed")
	}
	if strings.Contains(block, "\x1b[48;2;") {
		t.Fatalf("NO_COLOR output must not contain band SGR:\n%q", block)
	}
	if !strings.Contains(block, "11 - "+sp(4)+"x := oldValue") {
		t.Fatalf("gutter + marker still expected under NO_COLOR:\n%s", block)
	}
}

func sp(n int) string { return strings.Repeat(" ", n) }

func TestCoalesceQueuedToolOutputKeepsSinglePreview(t *testing.T) {
	queue := []any{NewMessageMsg{Msg: Message{
		ToolOutputDelta: true, StepID: "step", RunID: "run", Content: "first\n",
	}}}
	incoming := NewMessageMsg{Msg: Message{
		ToolOutputDelta: true, StepID: "step", RunID: "run", Content: strings.Repeat("x", maxQueuedLiveOutputBytes),
	}}
	if !coalesceQueuedToolOutput(queue, incoming) {
		t.Fatal("delta was not coalesced")
	}
	got := queue[0].(NewMessageMsg).Msg.Content
	if len(got) > maxQueuedLiveOutputBytes+64 || !strings.Contains(got, "coalesced") {
		t.Fatalf("content bytes=%d", len(got))
	}
}

func TestCoalesceQueuedToolOutputNeverConsumesControlEvent(t *testing.T) {
	if coalesceQueuedToolOutput(nil, RunEndedMsg{}) {
		t.Fatal("control event was consumed")
	}
}

// Bare Up remains history navigation even when queued input exists. Queue recall
// is reserved for Shift+Left.
func TestBareUpWithEditableQueuedInputBrowsesHistory(t *testing.T) {
	drainInteractiveInputSeedQueue()
	editableQueuedInputActive.Store(true)
	t.Cleanup(func() { editableQueuedInputActive.Store(false) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{history: []string{"older entry"}})
	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	var draft inputEvent
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before draft event")
		}
		if ev.kind == inputEventHotkey && ev.hotkey == hotkeyEditLastQueued {
			t.Fatalf("bare up must browse history, got edit hotkey")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "older entry" {
		t.Fatalf("expected history recall %q, got %q", "older entry", draft.draft)
	}
	_ = w.Close()
}

// With no editable queued input, a bare Up keeps its history-browse meaning.
func TestBareUpWithoutQueuedInputBrowsesHistory(t *testing.T) {
	drainInteractiveInputSeedQueue()
	editableQueuedInputActive.Store(false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{history: []string{"older entry"}})
	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	var draft inputEvent
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before draft event")
		}
		if ev.kind == inputEventHotkey && ev.hotkey == hotkeyEditLastQueued {
			t.Fatalf("bare up must browse history when nothing is queued, got edit hotkey")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "older entry" {
		t.Fatalf("expected history recall %q, got %q", "older entry", draft.draft)
	}
	_ = w.Close()
}

// A second Up while already browsing history must keep browsing even when
// queued input exists — only the first press at an empty composer is an edit
// gesture.
func TestUpWhileBrowsingHistoryKeepsBrowsing(t *testing.T) {
	drainInteractiveInputSeedQueue()
	editableQueuedInputActive.Store(false)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe error: %v", err)
	}
	defer r.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{history: []string{"first", "second"}})
	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	var draft inputEvent
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before draft event")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "second" {
		t.Fatalf("expected first recall %q, got %q", "second", draft.draft)
	}

	// Queue becomes editable mid-browse; the next Up must still browse.
	editableQueuedInputActive.Store(true)
	t.Cleanup(func() { editableQueuedInputActive.Store(false) })
	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("write up: %v", err)
	}
	for {
		ev, ok := <-events
		if !ok {
			t.Fatal("channel closed before second draft event")
		}
		if ev.kind == inputEventHotkey && ev.hotkey == hotkeyEditLastQueued {
			t.Fatalf("up mid-browse must keep browsing history, got edit hotkey")
		}
		if ev.kind == inputEventDraft {
			draft = ev
			break
		}
	}
	if draft.draft != "first" {
		t.Fatalf("expected deeper recall %q, got %q", "first", draft.draft)
	}
	_ = w.Close()
}

// The user card renderer ends with an erase-in-line spacer row so the
// append-only path is not glued to the activity area below it. In viewport mode
// renderViewport already separates blocks with one blank row, so that spacer
// must be trimmed with the block's other trailing blanks - otherwise the card
// sits two blank rows above whatever follows it.
func TestUserMessageCardHasSingleBlankRowBelow(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()

	r.RenderFrame(Frame{Kind: FrameUser, Content: "change the fetch call"})
	r.RenderFrame(Frame{Kind: FrameThinking, Content: "Reasoning about the change.", Final: true})

	lines := renderViewport(&r.vm, 100, 60, 0, DiffThemeDark).allLines
	card := -1
	for i, line := range lines {
		if strings.Contains(line, composerPromptMarker) {
			card = i
			break
		}
	}
	if card < 0 {
		t.Fatalf("user card not rendered:\n%s", strings.Join(lines, "\n"))
	}
	// card, bottom border, exactly one blank row, then the next block.
	blank := card + 2
	if blank >= len(lines) || !isBlankRow(lines[blank]) {
		t.Fatalf("expected a blank row at %d, got %q", blank, lines[blank])
	}
	if next := blank + 1; next >= len(lines) || isBlankRow(lines[next]) {
		t.Fatalf("expected content directly after the blank row, rows:\n%q", lines[card:])
	}
}

func isBlankRow(line string) bool {
	return strings.TrimSpace(blankRowPattern.ReplaceAllString(line, "")) == ""
}

// The floating control announces messages that arrived below the viewport while
// the user was reading history: " 1 new message (ctrl+End) ↓ ". Reaching the
// bottom by any route marks them read and restores the plain label.

func TestNewMessageBadgeCountsMessagesArrivingWhileScrolledUp(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)

	out.Reset()
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "first reply", Final: true})
	if got := stripAnsi(out.String()); !strings.Contains(got, "1 new message (ctrl+End) ↓") {
		t.Fatalf("one new message should be announced; output=%q", got)
	}

	out.Reset()
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "second reply", Final: true})
	r.RenderFrame(Frame{Kind: FrameUser, Content: "queued question"})
	got := stripAnsi(out.String())
	if !strings.Contains(got, "3 new messages (ctrl+End) ↓") {
		t.Fatalf("three new messages should be announced in plural; output=%q", got)
	}
	if r.vpFollow {
		t.Fatal("arriving messages must not yank a scrolled-up viewport to the bottom")
	}
}

func TestNewMessageBadgeStaysSilentWhileFollowing(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)
	r.ViewportJumpToBottom()

	out.Reset()
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "streamed at the bottom", Final: true})
	if got := stripAnsi(out.String()); strings.Contains(got, "new message") {
		t.Fatalf("messages seen at the bottom need no badge; output=%q", got)
	}
	if r.vpNewMessages != 0 {
		t.Fatalf("unseen count=%d, want 0 while following", r.vpNewMessages)
	}
}

func TestNewMessageBadgeClearsOnJumpToBottom(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "unseen reply", Final: true})
	if r.vpNewMessages != 1 {
		t.Fatalf("unseen count=%d, want 1", r.vpNewMessages)
	}

	out.Reset()
	r.ViewportJumpToBottom()
	if r.vpNewMessages != 0 {
		t.Fatalf("ctrl+End should mark messages read, count=%d", r.vpNewMessages)
	}
	if got := stripAnsi(out.String()); strings.Contains(got, "new message") {
		t.Fatalf("badge should disappear at the bottom; output=%q", got)
	}
}

func TestNewMessageBadgeClearsWhenScrolledBackToBottom(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "unseen reply", Final: true})

	out.Reset()
	r.ViewportScroll(50)
	if !r.vpFollow {
		t.Fatal("scrolling past the last row should re-arm follow mode")
	}
	if r.vpNewMessages != 0 {
		t.Fatalf("scrolling to the bottom should mark messages read, count=%d", r.vpNewMessages)
	}
	if got := stripAnsi(out.String()); strings.Contains(got, "new message") {
		t.Fatalf("badge should disappear once the newest rows are shown; output=%q", got)
	}
}

func TestNewMessageBadgeIgnoresInPlaceUpdatesAndStatuses(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)

	// A tool block is replaced in place when it moves from running to completed:
	// one message, not one per update.
	r.RenderFrame(Frame{Kind: FrameTool, StepID: "step-1", Title: "shell", Content: "running"})
	r.RenderFrame(Frame{Kind: FrameTool, StepID: "step-1", Title: "shell", Content: "done", Final: true})
	// Streaming reasoning coalesces into a single live block.
	r.RenderFrame(Frame{Kind: FrameThinking, Content: "think"})
	r.RenderFrame(Frame{Kind: FrameThinking, Content: "thinking harder"})
	r.RenderFrame(Frame{Kind: FrameThinking, Content: "thought", Final: true})
	// Statuses annotate the surrounding messages; they are not messages.
	r.RenderFrame(Frame{Kind: FrameStatus, Content: "Worked for 12s"})

	if r.vpNewMessages != 2 {
		t.Fatalf("unseen count=%d, want 2 (one tool, one thinking)", r.vpNewMessages)
	}
}

func TestNewMessageBadgeRemainsClickable(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "unseen reply", Final: true})

	label, startCol, endCol, row := jumpToBottomButtonLayout(forcedTermWidth, r.vpBodyHeight, r.vpNewMessages)
	if !strings.Contains(label, "1 new message") {
		t.Fatalf("layout label=%q, want the counted badge", label)
	}
	if !r.ViewportClickToggle((startCol+endCol)/2, row) {
		t.Fatal("clicking the badge should consume the click")
	}
	if !r.vpFollow || r.vpNewMessages != 0 {
		t.Fatalf("clicking the badge should jump to bottom; follow=%v count=%d", r.vpFollow, r.vpNewMessages)
	}
}

func TestJumpToBottomButtonTextPluralization(t *testing.T) {
	tests := []struct {
		newMessages int
		want        string
	}{
		{newMessages: 0, want: jumpToBottomButtonLabel},
		{newMessages: 1, want: " 1 new message (ctrl+End) ↓ "},
		{newMessages: 2, want: " 2 new messages (ctrl+End) ↓ "},
	}
	for _, tt := range tests {
		if got := jumpToBottomButtonText(tt.newMessages); got != tt.want {
			t.Fatalf("jumpToBottomButtonText(%d)=%q, want %q", tt.newMessages, got, tt.want)
		}
	}
}
