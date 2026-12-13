// row_backing.go is the subscription side of the pickers' quota rule (plan
// 500): a subscription that wrote model rows can vouch for which of them the
// account may still spend on, and the dispatcher turns those answers into the
// mark the composition reads.
//
// The composition cannot import this package (it provisioned its rows through
// pkg/process, which cannot be imported back), so the init here installs the
// dispatcher through pkg/process's InstallModelRowBacker — the pattern
// InstallConfigSectionValidator uses for the same inversion.
package subscription

import (
	"context"
	"database/sql"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// RowBacker is a subscription that can vouch for the model rows it wrote:
// whether the account may still spend on each of them, as the subscription's
// last read saw it.
type RowBacker interface {
	// RowsBacked answers, for rows whose Source is this subscription's id,
	// whether each still has quota. known is false when the subscription
	// cannot say — it has not read the account, or the read failed — and
	// then nothing it wrote is hidden.
	RowsBacked(ctx context.Context, env Env, rows []state.LLMModel) (backed map[string]bool, known bool)
}

// RowsWithoutQuota is the backer the composition root installs: every row
// whose subscription says the account has no quota left for it. A row with no
// source belongs to no subscription; a source the registry does not serve, a
// subscription that cannot vouch (not a RowBacker, or known=false) and one
// that errors leave their rows exactly where they are — unknown hides
// nothing. db == nil names no database to answer from.
func RowsWithoutQuota(ctx context.Context, home string, db *sql.DB, rows []state.LLMModel) map[string]bool {
	if db == nil || len(rows) == 0 {
		return nil
	}
	type sourceRows struct {
		ids  []string
		rows []state.LLMModel
	}
	bySource := make(map[string]sourceRows)
	for _, row := range rows {
		source := strings.ToLower(strings.TrimSpace(row.Source))
		if source == "" {
			continue
		}
		group := bySource[source]
		group.ids = append(group.ids, strings.TrimSpace(row.ID))
		group.rows = append(group.rows, row)
		bySource[source] = group
	}
	out := make(map[string]bool)
	for source, group := range bySource {
		sub, ok := ByID(source)
		if !ok {
			continue
		}
		backer, ok := sub.(RowBacker)
		if !ok {
			continue
		}
		backed, known := backer.RowsBacked(ctx, Env{Home: home, DB: db}, group.rows)
		if !known || backed == nil {
			continue
		}
		for _, id := range group.ids {
			if !backed[id] {
				out[id] = true
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func init() { process.InstallModelRowBacker(RowsWithoutQuota) }
