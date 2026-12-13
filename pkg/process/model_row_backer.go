// model_row_backer.go is the seam the composition root uses to learn which
// configured model rows the install's subscriptions no longer stand behind:
// the account has no quota left for them (plan 500).
//
// The knowledge lives above this package — pkg/subscription walks the
// registered subscriptions — and pkg/subscription already imports pkg/process
// to provision rows, so the composition root cannot import it back. The
// install-function pattern is the one InstallConfigSectionValidator uses: the
// upper package hands its function over at init, and composition reads it
// through a package-level slot. Nothing is persisted: the answer is a runtime
// judgment recomputed at every composition, so the row on disk is untouched
// and the mark disappears the moment the quota is back.
package process

import (
	"context"
	"database/sql"
	"sync"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// ModelRowBacker names the configured model rows the install's subscriptions
// will not stand behind right now — the account has no quota left for them —
// keyed by row id. nil means nothing is known.
type ModelRowBacker func(ctx context.Context, home string, db *sql.DB, rows []state.LLMModel) map[string]bool

// modelRowBackerMu guards the slot the installer and the composer share:
// composition runs on request goroutines while a plugin's init may still be
// registering.
var (
	modelRowBackerMu sync.RWMutex
	modelRowBacker   ModelRowBacker
)

// InstallModelRowBacker installs the backer pkg/subscription provides: that
// package imports this one to provision rows, so the composition root cannot
// import it back. The zero install names nothing.
func InstallModelRowBacker(backer ModelRowBacker) {
	modelRowBackerMu.Lock()
	defer modelRowBackerMu.Unlock()
	modelRowBacker = backer
}

// currentModelRowBacker is the backer installed last, nil when none is: a
// composition without one marks nothing, exactly as before plan 500.
func currentModelRowBacker() ModelRowBacker {
	modelRowBackerMu.RLock()
	defer modelRowBackerMu.RUnlock()
	return modelRowBacker
}
