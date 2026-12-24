// The schema preflight for a home whose configuration file is gone but whose
// state database remains (plan 566): the launch brings the schema current
// before the first-setup gate, instead of letting onboarding open the old
// database writable after it has taken the terminal.
package process

import (
	"context"
	"fmt"
	"os"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// UpgradeStateSchema brings the state database's schema to this binary's
// version before an interactive surface opens it (plan 566). The legacy-home
// preflight opens the database only when the configuration file exists; a
// home without one may still hold a database an earlier install left behind,
// and first-time setup opens that database writable after it has taken the
// terminal, before its first page paints. Running this first moves that open
// in front of every screen, under the caller's context and observer.
//
// Unlike openStateForWrite this creates nothing: no configuration file is
// seeded, and a home whose SQLite file does not exist is left alone. A
// configured server database cannot be recognised by stat, so it is opened.
func UpgradeStateSchema(ctx context.Context, rt Context, onSchemaMigration func(state.SchemaMigrationEvent)) error {
	if strings.TrimSpace(rt.Home) == "" {
		return fmt.Errorf("empty home")
	}
	var databaseURL string
	if strings.TrimSpace(rt.ConfigPath) != "" {
		configured, err := appcfg.FileDatabaseURL(rt.ConfigPath)
		if err != nil {
			return fmt.Errorf("read database.url from %s: %w", rt.ConfigPath, err)
		}
		databaseURL = configured
	}
	if strings.TrimSpace(databaseURL) == "" {
		if _, err := os.Stat(state.StateDBPath(rt.Home)); err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("look for the state database: %w", err)
		}
	}
	db, err := state.OpenStateFromHomeWithOptions(ctx, rt.Home, databaseURL, &state.OpenOptions{
		OnSchemaMigration: onSchemaMigration,
	})
	if err != nil {
		return fmt.Errorf("open state database: %w", err)
	}
	defer db.Close()
	return nil
}
