// The runtime configuration's composed source: the YAML file's startup
// sections plus the state database's runtime sections (plan 187), and the
// per-turn sync that adopts a changed configuration at the turn boundary.
package process

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	homepkg "github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/minimax"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/modelinfo"
	openaiauth "github.com/forebrain-harness/forebrain-harness/pkg/llm/openai"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm/opencode"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"go.yaml.in/yaml/v3"
)

// rootConfigSections lists the Root sections fb_config persists, by the name a
// reader sees in forebrain.yaml. gateway and credentials are deliberately
// absent: they are the file's startup sections — the gateway binds before a
// database may exist, and the credentials pointer is a transition-period
// file concern (plan 187 §1.1). A new Root section must be added here (or
// deliberately kept out and documented) the moment it is added to Root.
var rootConfigSections = []string{
	"approval_preset",
	"sandbox_workspace_write",
	"compact",
	"cron",
	"agents",
	"hooks",
	"memories",
	"batch",
	"features",
	"lsp",
	"peers",
}

// dbOnlyConfigSections are the Root sections forebrain.yaml never sets: they
// live in the state database only (owner 2026-10-30), so the one-time legacy
// import skips them — a file-era install cannot have carried one — and the
// composition's file zeroing already keeps any stray file copy dead.
var dbOnlyConfigSections = map[string]bool{
	"peers": true,
}

// rootConfigSectionFields resolves each section name to its Root field, by
// yaml tag, once. A name with no matching field panics at init: the section
// table and Root cannot drift apart silently (plan 187 §8).
var rootConfigSectionFields = func() map[string][]int {
	t := reflect.TypeOf(appcfg.Root{})
	out := make(map[string][]int, len(rootConfigSections))
	for _, name := range rootConfigSections {
		for i := 0; i < t.NumField(); i++ {
			if strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0] == name {
				out[name] = []int{i}
				break
			}
		}
	}
	if len(out) != len(rootConfigSections) {
		panic("rootConfigSections is out of sync with config.Root")
	}
	return out
}()

// configStore returns the fb_config accessor over this environment's state
// database. The store itself is stateless; a nil database is the caller's
// error to report.
func (env *Environment) configStore() (*state.ConfigStore, error) {
	if env == nil || env.SQL == nil {
		return nil, fmt.Errorf("no state database")
	}
	return &state.ConfigStore{DB: env.SQL}, nil
}

// composeConfig reads the runtime's effective configuration source (plan 187
// §1.2): the YAML file contributes its startup sections — gateway and the
// transition-period credentials pointer — and fb_config contributes every
// runtime section it holds. A section the database does not hold reads as its
// zero value: after the legacy import rewrote the file, the file's runtime
// sections are dead and the database is the only source. The composed root
// then runs through the same tail Load runs — ${ENV} expansion and validation
// — so a composed configuration and a file-loaded one behave identically.
func composeConfig(ctx context.Context, env *Environment) (appcfg.Root, error) {
	if env == nil || strings.TrimSpace(env.ConfigPath) == "" {
		return appcfg.Root{}, fmt.Errorf("compose config: no config path")
	}
	if env.SQL == nil {
		return appcfg.Root{}, fmt.Errorf("compose config: no state database")
	}
	return composeConfigFrom(ctx, env.ConfigPath, env.SQL)
}

func composeConfigFrom(ctx context.Context, cfgPath string, db *sql.DB) (appcfg.Root, error) {
	out, err := composeSectionsFrom(ctx, cfgPath, db, nil)
	if err != nil {
		return appcfg.Root{}, err
	}
	if err := appcfg.FinishLoadWith(&out, envLookup(ctx, db)); err != nil {
		return appcfg.Root{}, fmt.Errorf("compose config: %w", err)
	}
	return out, nil
}

// envLookup is the lookup the composed configuration's ${ENV} references
// resolve from: the operator's variables first — that table is where a value an
// MCP or LSP entry names is kept (plan 259/268) — and the process environment
// second, because a container supplies values that way. A variables table that
// cannot be read leaves the process environment alone rather than failing the
// composition; the read is logged and every reference falls through to it.
func envLookup(ctx context.Context, db *sql.DB) func(string) (string, bool) {
	vars := map[string]string{}
	if db != nil {
		if m, err := (&state.EnvVarStore{DB: db}).Map(ctx); err != nil {
			slog.Warn("the operator's variables could not be read; ${NAME} references resolve from the environment only", "err", err)
		} else {
			vars = m
		}
	}
	return func(name string) (string, bool) {
		if v, ok := vars[strings.TrimSpace(name)]; ok {
			return v, true
		}
		return os.LookupEnv(name)
	}
}

// composeSectionsFrom assembles the persisted form of the composed source:
// the YAML file's startup sections plus the database's stored sections, with
// override substituting (or, for a nil value, removing) sections for this
// one composition. No ${ENV} expansion, no validation run — this is the layer a
// read-modify-write reads and the candidate validator composes, the role
// LoadPersisted played for the file (plan 188 §1).
func composeSectionsFrom(ctx context.Context, cfgPath string, db *sql.DB, override map[string]json.RawMessage) (appcfg.Root, error) {
	store := &state.ConfigStore{DB: db}
	yamlRoot, err := appcfg.LoadPersisted(cfgPath)
	if err != nil {
		return appcfg.Root{}, fmt.Errorf("compose config: load %s: %w", cfgPath, err)
	}
	out := yamlRoot
	v := reflect.ValueOf(&out).Elem()
	for _, idx := range rootConfigSectionFields {
		f := v.FieldByIndex(idx)
		f.Set(reflect.Zero(f.Type()))
	}
	sections, err := store.LoadSections(ctx)
	if err != nil {
		return appcfg.Root{}, fmt.Errorf("compose config: read sections: %w", err)
	}
	for name, raw := range override {
		if raw == nil {
			delete(sections, name)
			continue
		}
		sections[name] = raw
	}
	for name, raw := range sections {
		idx, ok := rootConfigSectionFields[name]
		if !ok || len(raw) == 0 {
			// Credential sections (auth.*) are rows in the same table but not
			// Root fields; they are read through the credential stores.
			continue
		}
		if err := json.Unmarshal(raw, v.FieldByIndex(idx).Addr().Interface()); err != nil {
			return appcfg.Root{}, fmt.Errorf("compose config: section %s: %w", name, err)
		}
	}
	// The install-wide model table is not a section: it is one row per model,
	// and every agent reads the one view (plan 260).
	models, err := (&state.LLMModelStore{DB: db}).List(ctx)
	if err != nil {
		return appcfg.Root{}, fmt.Errorf("compose config: read model table: %w", err)
	}
	out.LLMModels, err = llmModelsFromRows(models)
	if err != nil {
		return appcfg.Root{}, fmt.Errorf("compose config: read model table: %w", err)
	}
	// The rows the install's subscriptions no longer stand behind carry the
	// runtime-only NoQuota mark (plan 500): the pickers take them off their
	// lists until the quota is back. The answer rides on the rows already
	// read above — no second query — and a subscription that cannot say (no
	// backer installed, or one that answered nothing) hides nothing.
	if backer := currentModelRowBacker(); backer != nil {
		if spent := backer(ctx, filepath.Dir(cfgPath), db, models); len(spent) > 0 {
			for i := range out.LLMModels {
				if spent[strings.TrimSpace(out.LLMModels[i].ID)] {
					out.LLMModels[i].NoQuota = true
				}
			}
		}
	}
	return out, nil
}

// llmModelsFromRows projects fb_llm_models rows into the configuration's model
// view, field by field. A row's params are stored as the JSON text a request
// carries; a row that does not parse names its id — never its key — because
// the row is what an operator edits, and the error must send them to it.
func llmModelsFromRows(rows []state.LLMModel) ([]appcfg.LLMModelConfig, error) {
	out := make([]appcfg.LLMModelConfig, 0, len(rows))
	for _, row := range rows {
		cfg, err := row.ConfigRow()
		if err != nil {
			return nil, fmt.Errorf("model %s: params: %w", row.ID, err)
		}
		out = append(out, cfg)
	}
	return out, nil
}

// installModelOverrides publishes what the composed configuration says about
// models into the process-wide catalog lookup, and refreshes the live
// capability answers in the background. It is called every time this process
// adopts a configuration, and it never waits on a network: the two data-only
// layers (the registry's plan tables and the rows' overrides) are installed
// inline, and the live lookups run on their own goroutine with a per-source
// timeout, so startup and every turn boundary stay untouched by a slow or
// unreachable provider.
func installModelOverrides(root appcfg.Root) {
	installBuiltinModelTables()
	byRow, pairOf := modelOverridesFor(root.LLMModels)
	llm.SetModelOverrides(byRow, pairOf)
	if testing.Testing() {
		// A test binary reaches no provider: the live refresh is exercised
		// directly by the tests that install their own sources
		// (TestRefreshModelCatalogCaps...). Production is the only caller that
		// should depend on a network at all.
		resetModelCatalogCaps()
		return
	}
	refreshModelCatalogCaps(root.LLMModels, installedModelInfoResolver())
}

var (
	modelInfoResolverOnce sync.Once
	modelInfoResolver     *modelinfo.Resolver
)

// installedModelInfoResolver is the process's one live-lookup chain. It is
// built once, not per adoption: models.dev's document is 6.5MB and its source
// caches it for hours, so a resolver rebuilt on every configuration change
// would re-download it on every turn boundary that moved the configuration.
func installedModelInfoResolver() *modelinfo.Resolver {
	modelInfoResolverOnce.Do(func() { modelInfoResolver = modelinfo.New() })
	return modelInfoResolver
}

// installBuiltinModelTables teaches the catalog lookup the plan model tables
// of providers models.json has no rows for (volcengine, byteplus). Every call
// installs every table, so the layer always matches this build's registry.
func installBuiltinModelTables() {
	for _, provider := range appcfg.BuiltinProviders() {
		if len(provider.Models) == 0 {
			continue
		}
		models := make([]llm.Model, 0, len(provider.Models))
		for _, m := range provider.Models {
			models = append(models, llm.Model{
				ID:                  m.ID,
				Provider:            provider.ID,
				APIModel:            m.ID,
				ContextWindow:       m.ContextWindow,
				DefaultMaxTokens:    m.MaxOutput,
				SupportsAttachments: m.Images,
				SupportsImage:       m.Images,
			})
		}
		llm.SetBuiltinModels(provider.ID, models)
	}
}

// modelOverridesFor projects every configured row's capabilities, keyed by its
// row id, and names each row's provider/model so a caller that knows only the
// pair can still find its row when the pair names exactly one (owner
// 2026-11-10: same-named rows keep their own settings instead of the first
// row's winning).
func modelOverridesFor(rows []appcfg.LLMModelConfig) (map[string]llm.ModelOverride, map[string]string) {
	out := make(map[string]llm.ModelOverride, len(rows))
	pairOf := make(map[string]string, len(rows))
	for _, row := range rows {
		id := strings.TrimSpace(row.ID)
		if id == "" {
			continue
		}
		override, ok := modelOverrideForRow(row)
		if !ok {
			continue
		}
		out[id] = override
		if pair := llm.JoinProviderModel(row.Provider, row.Model); strings.TrimSpace(pair) != "" {
			pairOf[id] = pair
		}
	}
	return out, pairOf
}

// modelOverrideForRow projects one row's capability columns into the lookup's
// override type: the shared projection state.ModelOverrideFromCaps owns, so a
// row installed into the catalog and a row read live by a dispatch agree.
// ok is false for a row that names no capability and no catalog entry.
func modelOverrideForRow(row appcfg.LLMModelConfig) (llm.ModelOverride, bool) {
	return state.ModelOverrideFromCaps(row.Caps, row.CatalogProvider, row.Model)
}

var (
	modelCatalogCapsMu  sync.RWMutex
	modelCatalogCaps    map[string]modelinfo.Info
	modelCatalogCapsGen uint64
)

// ModelCatalogCaps returns the live capability answer for one configured row,
// keyed by row id. ok is false while the row's lookup is still running, after
// it failed, or when the provider does not list the model — all three mean the
// same thing to a surface: show the levels to pick from, never a spinner.
func ModelCatalogCaps(rowID string) (modelinfo.Info, bool) {
	modelCatalogCapsMu.RLock()
	defer modelCatalogCapsMu.RUnlock()
	info, ok := modelCatalogCaps[strings.TrimSpace(rowID)]
	return info, ok
}

// ResolveModelInfo answers one model's live capability question — the thinking
// levels its vendor's own list gives, else models.dev's — through the
// process's one resolver chain, so the 6.5MB models.dev document is downloaded
// once and serves every caller. source is the subscription that wrote (or will
// write) the row, "" for a hand-entered one; it picks which source answers
// first. It is what the models page asks for a model that is not in the table
// yet — for a stored row ModelCatalogCaps answers without a request.
func ResolveModelInfo(ctx context.Context, provider, model, source, apiKey string) (modelinfo.Info, error) {
	return installedModelInfoResolver().Resolve(ctx,
		modelinfo.Row{Provider: provider, Model: model}, source, apiKey)
}

func resetModelCatalogCaps() {
	modelCatalogCapsMu.Lock()
	modelCatalogCapsGen++
	modelCatalogCaps = nil
	modelCatalogCapsMu.Unlock()
}

// refreshModelCatalogCaps resolves every configured row in the background and
// publishes each answer as it arrives. A newer sweep supersedes an older one:
// the generation counter makes the stale sweep's answers land nowhere, so a
// configuration adopted while a lookup was in flight cannot be overwritten by
// the configuration it replaced.
func refreshModelCatalogCaps(rows []appcfg.LLMModelConfig, resolver *modelinfo.Resolver) {
	modelCatalogCapsMu.Lock()
	modelCatalogCapsGen++
	gen := modelCatalogCapsGen
	modelCatalogCaps = map[string]modelinfo.Info{}
	modelCatalogCapsMu.Unlock()
	if len(rows) == 0 || resolver == nil {
		return
	}
	pending := make([]appcfg.LLMModelConfig, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.ID) == "" {
			continue
		}
		pending = append(pending, row)
	}
	go func() {
		// One line per distinct failure per sweep, not per row: every configured
		// row asks the same sources, so an install with twenty rows meets one
		// unreachable API twenty times. The model travels as a field, never as
		// part of the key — a keyed-by-text line is the class of failure, and
		// the first row that hit it names it.
		logged := map[string]bool{}
		for _, row := range pending {
			// One row at a time: a sweep must not open a connection per row
			// at once, and the resolver already bounds each source.
			info, err := resolver.Resolve(context.Background(), modelinfo.Row{Provider: row.Provider, Model: row.Model}, "", row.APIKey)
			if err != nil {
				if errors.Is(err, modelinfo.ErrNotListed) {
					// Not a failure: the catalog does not list the model (or
					// lists it without discrete levels), which is the same
					// answer to the person as an unreachable source — the
					// levels are theirs to pick. Silent.
					continue
				}
				key := err.Error()
				if logged[key] {
					continue
				}
				logged[key] = true
				slog.Debug("live model capabilities unavailable", "model", row.Model, "provider", row.Provider, "err", err)
				continue
			}
			modelCatalogCapsMu.Lock()
			if gen == modelCatalogCapsGen {
				modelCatalogCaps[row.ID] = info
			}
			modelCatalogCapsMu.Unlock()
		}
	}()
}

// validateRootSection is the write-side gate the state store runs on every
// section update (plan 188 §1): the candidate — or its removal — is composed
// with the rest of the install's configuration and the result runs the same
// tail Load runs. Only value-domain checks apply: the plaintext-secret scans
// are file-side guardrails, and credentials live in the database in
// plaintext (owner ruling 2026-10-30, plan 187 §1.3). Sections that are not
// Root fields (the auth.* credential rows) never compose and are exempt.
func validateRootSection(ctx context.Context, cfgPath string, db *sql.DB, section string, candidate json.RawMessage) error {
	if _, ok := rootConfigSectionFields[section]; !ok {
		return nil
	}
	composed, err := composeSectionsFrom(ctx, cfgPath, db, map[string]json.RawMessage{section: candidate})
	if err != nil {
		return err
	}
	return appcfg.FinishLoadWith(&composed, envLookup(ctx, db))
}

// InstallConfigSectionValidator installs the store's write-side gate for
// this process: every UpdateSection — from any surface, including packages
// that build their store straight from a database handle — runs it. Open
// calls it with the environment's config path and database; a test harness
// that never opens one calls it directly with the same pair.
func InstallConfigSectionValidator(cfgPath string, db *sql.DB) {
	state.SetSectionValidator(func(ctx context.Context, section string, candidate json.RawMessage) error {
		return validateRootSection(ctx, cfgPath, db, section, candidate)
	})
}

// ensureStartupConfigFile creates forebrain.yaml when a home has none yet
// (plan 188 W9): the setup flow writes its configuration to the state
// database, but the file must exist — the gateway binds before a database
// may exist, and its startup sections live there. A file that exists is
// never touched.
func ensureStartupConfigFile(cfgPath string) error {
	if _, err := os.Stat(cfgPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	// appcfg.FileRoot is exactly the file (plan 207 §3.6): marshaling anything
	// else — a Root, even a zero one — would drag a stored section along.
	var body []byte
	var err error
	if strings.ToLower(filepath.Ext(cfgPath)) == ".json" {
		body, err = json.MarshalIndent(appcfg.FileRoot{}, "", "  ")
	} else {
		body, err = yaml.Marshal(appcfg.FileRoot{})
	}
	if err != nil {
		return err
	}
	if strings.ToLower(filepath.Ext(cfgPath)) != ".json" {
		body = append([]byte("# runtime configuration lives in the state database (fb_config)\n"), body...)
	}
	dir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(cfgPath, body, 0o600)
}

// RootConfigSections names the Root sections fb_config persists, by the name
// a reader sees in forebrain.yaml (a copy; callers cannot mutate the table).
// gateway and credentials are deliberately absent — they are the file's
// startup sections (plan 187 §1.1).
func RootConfigSections() []string {
	out := make([]string, len(rootConfigSections))
	copy(out, rootConfigSections)
	return out
}

// MarshalRootSection renders one section of root as the bytes its fb_config
// row holds: the Root field's own JSON, or nil when the field is zero — a
// zero section stores no row. An unknown name is the caller's error.
func MarshalRootSection(root appcfg.Root, section string) (json.RawMessage, error) {
	idx, ok := rootConfigSectionFields[section]
	if !ok {
		return nil, fmt.Errorf("unknown config section %q", section)
	}
	field := reflect.ValueOf(&root).Elem().FieldByIndex(idx)
	if field.IsZero() {
		return nil, nil
	}
	out, err := json.Marshal(field.Interface())
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ConfigStore returns the fb_config accessor over this environment's state
// database, with the write-side validation Open installed. A nil database is
// the caller's error to report.
func (env *Environment) ConfigStore() (*state.ConfigStore, error) {
	return env.configStore()
}

// ComposedPersistedConfig reads the persisted form of the runtime
// configuration — the YAML's startup sections plus the stored sections, as
// LoadPersisted composed them: no ${ENV} expansion, no validation. It is the read-modify-write base for a surface changing one
// section, the role file-era readers gave LoadPersisted.
func (env *Environment) ComposedPersistedConfig(ctx context.Context) (appcfg.Root, error) {
	if env == nil || strings.TrimSpace(env.ConfigPath) == "" {
		return appcfg.Root{}, fmt.Errorf("no config path is bound")
	}
	if env.SQL == nil {
		return appcfg.Root{}, fmt.Errorf("no state database")
	}
	return composeSectionsFrom(ctx, env.ConfigPath, env.SQL, nil)
}

// WriteRootSections writes several sections of root in one transaction (plan
// 191 §3.1): a settings group's items can live in more than one Root section —
// the approval group spans approval_preset, sandbox_workspace_write and batch —
// and such a save lands whole or not at all. The caller reads the configuration
// first (ComposedPersistedConfig), changes the sections it means to change, and
// hands the result here; each named section is rendered and stored inside the
// store's single transaction, where the validator still judges it.
func (env *Environment) WriteRootSections(ctx context.Context, sections []string, root appcfg.Root) error {
	if env == nil || env.SQL == nil {
		return fmt.Errorf("no state database")
	}
	if len(sections) == 0 {
		return fmt.Errorf("config section name required")
	}
	next := make(map[string]json.RawMessage, len(sections))
	for _, name := range sections {
		raw, err := MarshalRootSection(root, name)
		if err != nil {
			return err
		}
		next[name] = raw
	}
	store, err := env.configStore()
	if err != nil {
		return err
	}
	return store.UpdateSections(ctx, sections, func(map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return next, nil
	})
}

// UpdateRootSection runs one read-modify-write of one Root section in the
// state database (plan 188 W2): fn receives a root holding exactly the named
// section — its current stored value, the zero value when nothing is stored
// — mutates it in place, and that section is what lands: inside the store's
// BEGIN IMMEDIATE transaction, so concurrent section writes serialize the
// way the file mutex used to make them, and validated there — a candidate
// that would not compose into a loadable configuration rolls back as
// *state.InvalidSectionError. A surface whose decision needs other sections
// reads them first through ComposedPersistedConfig; changes to any other
// section fn makes are dropped.
func (env *Environment) UpdateRootSection(ctx context.Context, section string, fn func(cfg *appcfg.Root) error) error {
	if env == nil || env.SQL == nil {
		return fmt.Errorf("no state database")
	}
	if fn == nil {
		return fmt.Errorf("config section update needs a function")
	}
	if _, ok := rootConfigSectionFields[section]; !ok {
		return fmt.Errorf("unknown config section %q", section)
	}
	store, err := env.configStore()
	if err != nil {
		return err
	}
	return store.UpdateSection(ctx, section, func(cur json.RawMessage) (json.RawMessage, error) {
		cfg := appcfg.Root{}
		field := reflect.ValueOf(&cfg).Elem().FieldByIndex(rootConfigSectionFields[section])
		if len(cur) > 0 {
			// The row holds the section's own JSON — the value its Root field
			// marshals to — so it unmarshals into that field, not into a Root.
			if err := json.Unmarshal(cur, field.Addr().Interface()); err != nil {
				return nil, fmt.Errorf("read section %s: %w", section, err)
			}
		}
		if err := fn(&cfg); err != nil {
			return nil, err
		}
		// Only the named section's field lands, whatever else fn touched: a
		// row holds exactly one section, and a write that reaches a second
		// one is a bug this drop makes visible instead of silent corruption.
		field = reflect.ValueOf(&cfg).Elem().FieldByIndex(rootConfigSectionFields[section])
		if field.IsZero() {
			// A zero section reads the same absent as stored empty; dropping
			// the row keeps the table to what the install means.
			return nil, nil
		}
		out, err := json.Marshal(field.Interface())
		if err != nil {
			return nil, fmt.Errorf("marshal section %s: %w", section, err)
		}
		return out, nil
	})
}

// StartupConfig reads the configuration a process starts from before its
// environment exists: the startup gates (first-setup, startup-config), the
// pre-session readers, and anything else that must judge the configuration
// before Open runs. The state database is the source once it holds sections;
// until then the file is, and it is read whole — a file-era home the legacy
// import has not reached yet still starts on what its file says (plan 207
// §3.5), which is also what the import will move into the database.
//
// A home with no configuration at all reads as an empty root: a caller that
// must tell that apart from a configured one asks NeedsFirstSetup.
func StartupConfig(ctx context.Context, home string) (appcfg.Root, error) {
	root, fromFile, err := readStartupConfig(ctx, home)
	if err != nil || !fromFile {
		return root, err
	}
	// The file-era read takes the same tail Load gave it: ${ENV} expansion and
	// validation, so a copied configuration whose secret is missing reads as
	// missing rather than as a reference that looks set.
	if err := appcfg.FinishLoad(&root); err != nil {
		return appcfg.Root{}, err
	}
	return root, nil
}

// PersistedStartupConfig is StartupConfig without Load's tail: ${ENV}
// references stay references. It is what a surface that writes the
// configuration back reads — /connect must not bake one machine's expanded
// secrets into the file it saves.
func PersistedStartupConfig(ctx context.Context, home string) (appcfg.Root, error) {
	root, _, err := readStartupConfig(ctx, home)
	return root, err
}

// readStartupConfig is the one decision both readers share: the composed
// configuration once the state database holds sections, the file's own
// sections until then (the fromFile flag). The file is read whole for that
// case, the way the legacy import reads it.
func readStartupConfig(ctx context.Context, home string) (appcfg.Root, bool, error) {
	if composed, ok, err := ComposedStartupConfig(ctx, home); err != nil {
		return appcfg.Root{}, false, err
	} else if ok {
		return composed, false, nil
	}
	// The same loose path resolution the startup resolve uses: a home with no
	// config file at all has no configuration either way.
	cfgPath, err := homepkg.ResolveConfigPath(home)
	if err != nil {
		cfgPath = homepkg.ConfigPath(home)
	}
	root, err := appcfg.LoadLegacyFileSections(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return appcfg.Root{}, true, nil
		}
		return appcfg.Root{}, true, err
	}
	return root, true, nil
}

// ComposedStartupConfig reads the composed configuration for a process that
// has not opened its environment yet — the startup gates (first-setup,
// startup-config) and anything else that must judge the configuration before
// Open runs. It reports false in the transition cases where the file is still
// the answer: no SQLite state file yet, one this binary cannot read read-only
// (an older binary has not migrated it), or one that holds no sections (the
// legacy import has not run). A database that holds sections but cannot be
// composed is an error — fail-closed, the same verdict Open gives later.
//
// A configured server that cannot be reached is a failure to report, never an
// empty configuration; an outdated schema is not a failure to reach. The two
// are told apart by engine and by error, so an install whose database is down,
// whose password is wrong or whose host is unreachable says so instead of
// reading as a fresh home that still has to be set up (plan 236).
//
// The database opens read-only: this path runs in commands that must not
// migrate anything, and a database needing migration is exactly the case
// where the file-era configuration is the right answer. Where it lives comes
// from the file's database section, which the state database cannot hold
// (plan 209).
func ComposedStartupConfig(ctx context.Context, home string) (appcfg.Root, bool, error) {
	// The same loose path resolution the startup resolve uses: a home with
	// no config file at all has nothing to compose either way.
	cfgPath, err := homepkg.ResolveConfigPath(home)
	if err != nil {
		cfgPath = homepkg.ConfigPath(home)
	}
	databaseURL, err := appcfg.FileDatabaseURL(cfgPath)
	if err != nil {
		return appcfg.Root{}, false, fmt.Errorf("read database.url from %s: %w", cfgPath, err)
	}
	// Decide by engine, not by failure (plan 236): a configured server that
	// cannot be reached is a failure to report, never an empty configuration,
	// so the only silent fallback left is the home's own SQLite file not
	// existing yet. The missing file is found by stat, not by the open's error:
	// state.Open returns the driver's sqlite3.Error, which has no Unwrap, so
	// errors.Is(err, fs.ErrNotExist) is always false against it.
	if strings.TrimSpace(databaseURL) == "" {
		statePath := state.StateDBPath(home)
		if _, err := os.Stat(statePath); err != nil {
			if os.IsNotExist(err) {
				return appcfg.Root{}, false, nil
			}
			return appcfg.Root{}, false, fmt.Errorf("look for the state database at %s: %w", statePath, err)
		}
	}
	db, err := state.OpenFromConfig(ctx, home, databaseURL, &state.OpenOptions{ReadOnly: true})
	if err != nil {
		// An outdated schema is not a failure to reach the database: this
		// binary cannot read it read-only until it is upgraded or migration
		// runs, and the file is still the answer until then.
		if errors.Is(err, state.ErrStateSchemaOutdated) || errors.Is(err, state.ErrStateSchemaNewer) {
			return appcfg.Root{}, false, nil
		}
		// Name the file and the engine that failed, never the URL: it may
		// carry the password. A SQLite database is the home's own file, which
		// the configuration does not name — say where it is instead.
		if strings.TrimSpace(databaseURL) == "" {
			return appcfg.Root{}, false, fmt.Errorf("open the SQLite state database at %s: %w", state.StateDBPath(home), err)
		}
		engine := "configured"
		if scheme, _, found := strings.Cut(strings.TrimSpace(databaseURL), "://"); found {
			engine = scheme
		}
		return appcfg.Root{}, false, fmt.Errorf("open the %s state database named by %s: %w", engine, cfgPath, err)
	}
	defer db.Close()
	store := &state.ConfigStore{DB: db}
	sections, err := store.LoadSections(ctx)
	if err != nil {
		return appcfg.Root{}, false, fmt.Errorf("read stored config sections: %w", err)
	}
	if len(sections) == 0 {
		return appcfg.Root{}, false, nil
	}
	root, err := composeConfigFrom(ctx, cfgPath, db)
	if err != nil {
		return appcfg.Root{}, false, err
	}
	return root, true, nil
}

// configSnapshotFingerprint renders a composed root to its canonical JSON —
// Go's encoder sorts map keys and emits struct fields in declaration order,
// so the same configuration always hashes the same — and digests it. Source
// files are runtime-only (json:"-") and stay out.
//
// LLMModels is json:"-" so it never leaves the process; it still has to move
// the fingerprint, or a model-page edit would not reach the next turn. Its
// wire shape is spelled out here rather than borrowed from the struct, which
// carries no tags: a field added to LLMModelConfig or LLMModelCaps must be
// added to these types too.
func configSnapshotFingerprint(root appcfg.Root) ([]byte, error) {
	b, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	models, err := json.Marshal(llmModelsFingerprintWireFrom(root.LLMModels))
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write(b)
	h.Write(models)
	return h.Sum(nil), nil
}

// llmModelsFingerprintWire is the fingerprint's view of one model row.
type llmModelsFingerprintWire struct {
	ID              string                      `json:"id"`
	Provider        string                      `json:"provider"`
	Model           string                      `json:"model"`
	BaseURL         string                      `json:"base_url"`
	APIPath         string                      `json:"api_path"`
	APIKey          string                      `json:"api_key"`
	Params          appcfg.LLMRequestParams     `json:"params"`
	Caps            llmModelCapsFingerprintWire `json:"caps"`
	URLVerbatim     bool                        `json:"url_verbatim"`
	SubagentAllowed bool                        `json:"subagent_allowed"`
	NoQuota         bool                        `json:"no_quota"`
}

// llmModelCapsFingerprintWire is the fingerprint's view of a row's overrides:
// a nil pointer and a nil slice mean "the catalog decides", and both are
// distinguishable from an explicit false or an explicit empty list.
type llmModelCapsFingerprintWire struct {
	Images        *bool    `json:"images"`
	PDF           *bool    `json:"pdf"`
	Video         *bool    `json:"video"`
	Audio         *bool    `json:"audio"`
	Reasoning     *bool    `json:"reasoning"`
	ReasoningOff  *bool    `json:"reasoning_off"`
	Efforts       []string `json:"efforts"`
	DefaultEffort string   `json:"default_effort"`
	ContextWindow *int64   `json:"context_window"`
	MaxOutput     *int64   `json:"max_output"`
}

func llmModelsFingerprintWireFrom(models []appcfg.LLMModelConfig) []llmModelsFingerprintWire {
	if len(models) == 0 {
		return nil
	}
	out := make([]llmModelsFingerprintWire, 0, len(models))
	for _, m := range models {
		out = append(out, llmModelsFingerprintWire{
			ID:              m.ID,
			Provider:        m.Provider,
			Model:           m.Model,
			BaseURL:         m.BaseURL,
			APIPath:         m.APIPath,
			APIKey:          m.APIKey,
			Params:          append(appcfg.LLMRequestParams(nil), m.Params...),
			URLVerbatim:     m.URLVerbatim,
			SubagentAllowed: m.SubagentAllowed,
			NoQuota:         m.NoQuota,
			Caps: llmModelCapsFingerprintWire{
				Images:        m.Caps.Images,
				PDF:           m.Caps.PDF,
				Video:         m.Caps.Video,
				Audio:         m.Caps.Audio,
				Reasoning:     m.Caps.Reasoning,
				ReasoningOff:  m.Caps.ReasoningOff,
				Efforts:       m.Caps.Efforts,
				DefaultEffort: m.Caps.DefaultEffort,
				ContextWindow: m.Caps.ContextWindow,
				MaxOutput:     m.Caps.MaxOutput,
			},
		})
	}
	return out
}

// SyncConfigFromDB re-reads the composed configuration and adopts it when it
// changed. Submit calls it at the turn boundary, before any queueing or
// execution, so a running turn never sees its configuration move and a write
// one surface made becomes effective on the next turn of every surface
// (plan 187 §3.2). The steady state is one sqlite read, one file read, and a
// hash comparison; the full re-application runs only when the hash moved.
//
// A read or validation failure fails the turn (fail-closed): the write side
// validated before storing, so a read that errors means the store itself is
// broken, not that the configuration is undesirable.
//
// Callers must not hold a lock the OnConfigReload callback acquires: this
// method invokes that callback while holding reloadMu, the order
// applyComposedConfigLocked always runs under.
func (env *Environment) SyncConfigFromDB(ctx context.Context) error {
	if env == nil {
		return nil
	}
	if !env.runtimeConfigFromDB || env.SQL == nil || strings.TrimSpace(env.ConfigPath) == "" {
		// An environment that does not compose — the OpenOptions.Config test
		// bypass, or a hand-built one with no database — has nothing to sync;
		// the production surfaces always have all three.
		return nil
	}
	composed, err := composeConfig(ctx, env)
	if err != nil {
		return fmt.Errorf("sync config: %w", err)
	}
	next, err := configSnapshotFingerprint(composed)
	if err != nil {
		return fmt.Errorf("sync config: %w", err)
	}
	env.reloadMu.Lock()
	defer env.reloadMu.Unlock()
	if bytes.Equal(env.configFingerprint, next) {
		return nil
	}
	if err := env.applyComposedConfigLocked(composed); err != nil {
		return fmt.Errorf("sync config: %w", err)
	}
	env.configFingerprint = next
	return nil
}

// dbCredentialStore adapts fb_config's credential rows to the storage ports
// pkg/llm/openai and pkg/llm/opencode declare. Both logins live in the table
// under their section name, in the on-disk shape of the file each came from;
// a nil byte value means "no login stored", which Load returns for an absent
// row and Save writes by removing it.
type dbCredentialStore struct {
	store   *state.ConfigStore
	section string
}

func (s dbCredentialStore) LoadCredentials(ctx context.Context) (json.RawMessage, error) {
	return s.store.LoadCredential(ctx, s.section)
}

func (s dbCredentialStore) SaveCredentials(ctx context.Context, raw json.RawMessage) error {
	return s.store.SaveCredential(ctx, s.section, raw)
}

// dbMCPOAuthStore adapts the fb_mcp_oauth table to pkg/mcp's overlay port:
// one row per (namespace, server), the file's JSON as the row's bytes.
type dbMCPOAuthStore struct {
	store *state.ConfigStore
}

func (s dbMCPOAuthStore) LoadOAuth(ctx context.Context, projectKey, serverName string) (json.RawMessage, error) {
	return s.store.LoadMCPOAuthRow(ctx, projectKey, serverName)
}

func (s dbMCPOAuthStore) SaveOAuth(ctx context.Context, projectKey, serverName string, raw json.RawMessage) error {
	return s.store.SaveMCPOAuthRow(ctx, projectKey, serverName, raw)
}

// dbMiniMaxCredentialStore adapts the same table to pkg/llm/minimax's port.
// That port is keyed per sign-in rather than per section, because one vendor
// holds four logins here (minimax-mcode, minimax-mcode-cn, minimax-mplan,
// minimax-mplan-cn), so the section name is derived from the provider id and
// each login gets its own row beside auth.chatgpt and auth.opencode.
type dbMiniMaxCredentialStore struct {
	store *state.ConfigStore
}

func minimaxCredentialSection(provider string) string {
	return "auth." + strings.ToLower(strings.TrimSpace(provider))
}

func (s dbMiniMaxCredentialStore) LoadCredentials(ctx context.Context, provider string) (json.RawMessage, error) {
	return s.store.LoadCredential(ctx, minimaxCredentialSection(provider))
}

func (s dbMiniMaxCredentialStore) SaveCredentials(ctx context.Context, provider string, raw json.RawMessage) error {
	return s.store.SaveCredential(ctx, minimaxCredentialSection(provider), raw)
}

// installCredentialStores installs the database-backed implementations
// behind the credential storage ports openai, opencode, and mcp declare,
// after the state database has opened and the legacy import filled the rows
// (plan 187 §1.4). The packages' own Load and Save keep reading and writing
// their files until plan 188 switches those paths over; installing now means
// that switch needs no composition change. Like the other port
// installations in Open, repeating it across Open calls is safe: every call
// registers the same shape of implementation.
func installCredentialStores(sqlDB *sql.DB) {
	store := &state.ConfigStore{DB: sqlDB}
	openaiauth.SetCredentialsStore(dbCredentialStore{store: store, section: "auth.chatgpt"})
	opencode.SetCredentialsStore(dbCredentialStore{store: store, section: "auth.opencode"})
	minimax.SetCredentialsStore(dbMiniMaxCredentialStore{store: store})
	mcp.SetOAuthOverlayStore(dbMCPOAuthStore{store: store})
}

// ReadConfigFile returns the file's text. A home with no file yet reads as the
// empty string: the editor has nothing to show, and writes what the user types.
func ReadConfigFile(path string) (string, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return string(body), nil
}

// WriteConfigFile replaces the file with body, atomically — no reader ever sees
// a half-written configuration — at 0600 for a file it creates and at the mode
// of the file it replaces. It writes no database row: the file is the user's.
func WriteConfigFile(path string, body []byte) error {
	return writeFileAtomic0600(path, body)
}
