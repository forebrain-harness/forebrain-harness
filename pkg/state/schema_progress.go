// Schema migration observation: the events a writable state open reports
// while it inspects or upgrades the schema (plan 566), and the open options
// that carry the observer.
package state

// SchemaMigrationPhase names a stage reported while opening a writable state
// database. An observer must return quickly; it runs on the goroutine doing
// the database work.
type SchemaMigrationPhase string

const (
	SchemaPhaseChecking   SchemaMigrationPhase = "checking"
	SchemaPhaseCreating   SchemaMigrationPhase = "creating"
	SchemaPhaseUpgrading  SchemaMigrationPhase = "upgrading"
	SchemaPhaseVerifying  SchemaMigrationPhase = "verifying"
	SchemaPhaseCommitted  SchemaMigrationPhase = "committed"
	SchemaPhaseCompacting SchemaMigrationPhase = "compacting"
	SchemaPhaseReady      SchemaMigrationPhase = "ready"
)

// SchemaMigrationEvent is one progress observation from a writable open.
// Dialect is "sqlite", "mysql", or "postgres". Step is 1-based within Steps;
// StepVersion is the version the active migration produces. Committed is true
// only after the schema version is durably written; compaction runs after that.
// Fresh is true when the database was created from empty rather than upgraded,
// so the surface does not describe first-time setup as an upgrade. Ready is
// emitted after the schema open finishes successfully, resetting the surface
// to a neutral opening state while the rest of process.Open completes.
type SchemaMigrationEvent struct {
	Phase       SchemaMigrationPhase
	Dialect     string
	FromVersion int
	ToVersion   int
	Step        int
	Steps       int
	StepVersion int
	Committed   bool
	Fresh       bool
}

// SchemaMigrationError wraps a failure that happened after an upgrade started
// (or after it committed), carrying the last event so the surface can describe
// the database state without guessing from process-level errors.
type SchemaMigrationError struct {
	Event SchemaMigrationEvent
	Err   error
}

func (e *SchemaMigrationError) Error() string { return e.Err.Error() }
func (e *SchemaMigrationError) Unwrap() error { return e.Err }

// reportSchemaMigration forwards one event to the open's observer. A nil
// observer — the nil options and no-options opens — is a no-op.
func reportSchemaMigration(opts *OpenOptions, ev SchemaMigrationEvent) {
	if opts == nil || opts.OnSchemaMigration == nil {
		return
	}
	opts.OnSchemaMigration(ev)
}
