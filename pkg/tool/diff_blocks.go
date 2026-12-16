package tool

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// DiffBlock is one changed file a shell card shows as a diff block: a header
// line, then the change as a unified diff.
type DiffBlock struct {
	Verb        string // "Updated", "Created" or "Deleted"
	Path        string // as displayed: relative to the working directory when inside it
	Added       int
	Deleted     int
	UnifiedDiff string // empty: header only (an empty file created/deleted, or a diff too large to show)
}

// DiffBlocks is the file-change part of a shell card: the files, then the short
// notes that follow them.
type DiffBlocks struct {
	Files []DiffBlock
	Notes []string
}

// The note texts, copied verbatim from Claude Code's bashEditDiff.
const (
	diffNoteSkipped   = "(file diff skipped for this git command)"
	diffNoteShared    = "(another command ran in this repository at the same time; a change made by either may show under either result)"
	diffNoteTreeMoved = "(a git step in this command can move the working tree, so these may be its changes, not edits)"
)

// DiffUnavailableNotePrefix opens the note historical cards carry when the
// diff machinery could not compute a diff. The engine no longer writes it
// (owner 2026-11-18); readers drop it so old bodies read like new ones.
const DiffUnavailableNotePrefix = "(file diff unavailable"

// diffHunkUsage reports how many hunk body lines a unified diff carries and
// how many bytes they span: every line after the first "@@" line that is not
// itself a "@@" line.
func diffHunkUsage(diff string) (lines, chars int) {
	started := false
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "@@") {
			started = true
			continue
		}
		if !started {
			continue
		}
		lines++
		chars += len(line)
	}
	return lines, chars
}

// diffFilesWord pluralizes a count for the more-files note.
func diffFilesWord(n int) string {
	if n == 1 {
		return "file"
	}
	return "files"
}

// diffFileCount renders "1 file" / "N files".
func diffFileCount(n int) string {
	return fmt.Sprintf("%d %s", n, diffFilesWord(n))
}

// diffMoreFilesNote is the note for changed files the card did not show:
// when some files are shown it counts the rest; when none are shown it says
// why (binary, mode-only or too large).
func diffMoreFilesNote(filesShown bool, n int) string {
	if filesShown {
		return fmt.Sprintf("… %d more %s changed", n, diffFilesWord(n))
	}
	return diffFileCount(n) + " changed (binary, mode only or too large to show)"
}

// displayPathRelativeTo is how a card names a file: relative to dir when the
// file is inside it, absolute otherwise.
func displayPathRelativeTo(dir, abs string) string {
	if dir == "" {
		return abs
	}
	if rel, err := filepath.Rel(dir, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel
	}
	// The same directory can be spelled two ways when it sits behind a
	// symlink (/tmp vs /private/tmp on macOS, where git resolves the work
	// tree root but the caller's working directory stays logical). Resolve
	// and retry once before falling back to the absolute path.
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		if rel, err := filepath.Rel(resolved, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rel
		}
	}
	return abs
}

// displayPathFor is displayPathRelativeTo against the call's working
// directory.
func displayPathFor(ctx context.Context, abs string) string {
	wd, err := WorkingDir(ctx)
	if err != nil {
		return abs
	}
	return displayPathRelativeTo(wd, abs)
}

// applyPatchDiffBlocks turns an apply_patch completion output into the diff
// blocks its card shows: one block per file the patch touched, the per-file
// diff the engine already computed. apply_patch carries no notes.
func applyPatchDiffBlocks(output map[string]any) (DiffBlocks, bool) {
	if !boolFromAny(output["apply_patch"]) {
		return DiffBlocks{}, false
	}
	blocks := DiffBlocks{}
	for _, raw := range sliceFromAny(output["files"]) {
		entry := mapFromAny(raw)
		if len(entry) == 0 {
			continue
		}
		verb := "Updated"
		switch stringFromAny(entry["operation"]) {
		case "add":
			verb = "Created"
		case "delete":
			verb = "Deleted"
		}
		path := stringFromAny(entry["display_path"])
		if path == "" {
			path = stringFromAny(entry["abs_path"])
		}
		if source := stringFromAny(entry["source_abs_path"]); source != "" {
			sourceDisplay := stringFromAny(entry["source_display_path"])
			if sourceDisplay == "" {
				sourceDisplay = source
			}
			path = sourceDisplay + " → " + path
		}
		sum, _ := extractTurnDiff(entry["turn_diff"])
		blocks.Files = append(blocks.Files, DiffBlock{
			Verb: verb, Path: path,
			Added: sum.Added, Deleted: sum.Deleted, UnifiedDiff: sum.UnifiedDiff,
		})
	}
	if len(blocks.Files) == 0 {
		return DiffBlocks{}, false
	}
	return blocks, true
}

// shellEditDiffBlocks turns the "shell_edit_diff" value of a shell completion
// output into the diff blocks its card shows, with Claude Code's note set minus
// the one this engine no longer speaks: the diff machinery's own failures stay
// out of the card (owner 2026-11-18, see below).
func shellEditDiffBlocks(output map[string]any) (DiffBlocks, bool) {
	diff, ok := DecodeShellEditDiff(output["shell_edit_diff"])
	if !ok {
		return DiffBlocks{}, false
	}
	if diff.Skipped {
		return DiffBlocks{Notes: []string{diffNoteSkipped}}, true
	}
	// The diff machinery's own failures are not user-facing (owner 2026-11-18):
	// an unavailable diff leaves the card with the command output alone, and a
	// count of changed files too large to show keeps the existing note wording.
	if len(diff.Files) == 0 && diff.MoreFiles == 0 && diff.Shared {
		return DiffBlocks{Notes: []string{diffNoteShared}}, true
	}
	blocks := DiffBlocks{}
	for _, f := range diff.Files {
		path := f.DisplayPath
		if path == "" {
			path = f.Path
		}
		verb := "Updated"
		switch f.Status {
		case "created":
			verb = "Created"
		case "deleted":
			verb = "Deleted"
		}
		blocks.Files = append(blocks.Files, DiffBlock{
			Verb: verb, Path: path,
			Added: f.Added, Deleted: f.Deleted, UnifiedDiff: f.UnifiedDiff,
		})
	}
	if diff.MoreFiles > 0 {
		blocks.Notes = append(blocks.Notes, diffMoreFilesNote(len(blocks.Files) > 0, diff.MoreFiles))
	}
	if diff.TreeMoved {
		blocks.Notes = append(blocks.Notes, diffNoteTreeMoved)
	}
	if diff.Shared {
		blocks.Notes = append(blocks.Notes, diffNoteShared)
	}
	if len(blocks.Files) == 0 && len(blocks.Notes) == 0 {
		return DiffBlocks{}, false
	}
	return blocks, true
}

// shellDiffBlocks picks the diff blocks a shell card shows from its
// completion output: apply_patch reports the files it patched, every other
// command reports the working-tree changes the snapshot pair observed.
func shellDiffBlocks(output map[string]any) (DiffBlocks, bool) {
	if boolFromAny(output["apply_patch"]) {
		return applyPatchDiffBlocks(output)
	}
	return shellEditDiffBlocks(output)
}
