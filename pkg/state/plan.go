// Package doc for the plan store lives in doc.go. This file holds the pieces of
// the plan model that outlive the directory layout: what counts as a plan
// document, the record of one, and the implementation-status heading that
// closes the loop.
//
// Plan files themselves are project artifacts: they live in the project's
// plans/ directory, shared with the improve skill's backlog and resolved by
// conversation ownership (see plan_set.go). There is no per-conversation
// directory and no state-area path mode any more.
package state

import (
	"os"
	"strings"
	"time"
)

// isPlanMarkdown reports whether a directory entry counts as a plan file:
// a non-hidden, non-directory entry whose name ends in .md (case-insensitive).
// It is the single definition every plan listing shares.
func isPlanMarkdown(e os.DirEntry) bool {
	if e.IsDir() {
		return false
	}
	name := e.Name()
	if strings.HasPrefix(name, ".") {
		return false
	}
	return strings.HasSuffix(strings.ToLower(name), ".md")
}

// PlanFile is one plan document a conversation wrote, as a list needs it: where
// it lives, when it was written, and its text.
type PlanFile struct {
	Path      string // absolute
	Name      string // base name, e.g. "001-add-auth-validation.md"
	UpdatedAt time.Time
	Markdown  string
}

// maxListedPlanBytes caps how much of one plan is carried in a list response.
// A plan is prose; a megabyte of it is not a plan but a mistake, and the whole
// history of a long conversation would otherwise sit in one JSON body.
const maxListedPlanBytes = 1 << 20

// ImplementationHeading is the canonical heading an agent appends to a plan
// file once it has carried the plan out. It closes the plan loop: the plan
// file records not only what was intended but what actually landed.
//
// The heading is matched, not just written, so it must stay a single literal
// the reminder text and the detector share.
const ImplementationHeading = "## Implementation Status"

// HasImplementationRecord reports whether plan content already carries the
// implementation record appended by ImplementationHeading. Matching is done on
// a heading line so that a passing mention of the phrase in prose does not
// count as a record.
func HasImplementationRecord(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		if strings.EqualFold(strings.TrimSpace(line), ImplementationHeading) {
			return true
		}
	}
	return false
}
