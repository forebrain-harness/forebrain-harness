package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	"github.com/forebrain-harness/forebrain-harness/pkg/channel"
	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"go.yaml.in/yaml/v3"
)

func (s *Server) handleWorkerInternalEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	sec := strings.TrimSpace(os.Getenv("FOREBRAIN_WORKER_CALLBACK_SECRET"))
	if sec == "" {
		http.Error(w, "disabled", http.StatusServiceUnavailable)
		return
	}
	if strings.TrimSpace(r.Header.Get("X-Forebrain-Worker-Secret")) != sec {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var ev callback
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// --- Configuration, channels, providers and hooks -------------------------
//
// These endpoints are how the web surface configures what the terminal
// configures through its wizards. They all follow the same three steps: read
// the file as it is persisted, apply the caller's change to that value, then
// save and reload. Reading the file rather than the live config matters —
// the live config carries runtime overlays (permission presets, trust-derived
// sandbox settings) that must not be written back into forebrain.yaml.

// configWriteResult is the shared answer of every settings write: what the
// runtime is running now, and where it came from.
// configWriteResult is every config write's answer. Applied stays true for
// the readers the file era served; applies says when the write takes effect
// — it lands in the state database now, and the next turn's sync adopts it
// (plan 188 §2).
type configWriteResult struct {
	Path    string `json:"path"`
	AgentID string `json:"agent_id,omitempty"`
	Applied bool   `json:"applied"`
	Applies string `json:"applies"`
}

// nextTurnConfigWriteResult is the one answer every migrated write endpoint
// sends: stored now, applied by the next turn's configuration sync.
func (s *Server) nextTurnConfigWriteResult(agentID string) configWriteResult {
	return configWriteResult{Path: s.configPath(), AgentID: agentID, Applied: true, Applies: "next_turn"}
}

func (s *Server) configPath() string {
	if s == nil || s.Env == nil {
		return ""
	}
	return strings.TrimSpace(s.Env.ConfigPath)
}

// persistedConfig reads the configuration as written — the startup sections
// from forebrain.yaml plus the stored sections from the state database —
// without the ${ENV} expansion the composed load performs.
// Every read-modify-write starts here so a stored section never bakes an
// expanded secret back in. A home with no file yet reads as the empty
// configuration, the same reading startup gives it.
func (s *Server) persistedConfig(ctx context.Context) (config.Root, error) {
	if s == nil || s.Env == nil {
		return config.Root{}, fmt.Errorf("no environment is bound")
	}
	cfg, err := s.Env.ComposedPersistedConfig(ctx)
	if err != nil && errors.Is(err, fs.ErrNotExist) {
		return config.Root{}, nil
	}
	return cfg, err
}

// withConfigSection runs one read-modify-write of one Root section in the
// state database (plan 188 W2). The store's BEGIN IMMEDIATE transaction is
// the mutual exclusion the file mutex used to provide; the candidate is
// value-domain validated inside it, and a refusal comes back as
// *state.InvalidSectionError.
func (s *Server) withConfigSection(ctx context.Context, section string, fn func(cfg *config.Root) error) error {
	if s == nil || s.Env == nil {
		return fmt.Errorf("no environment is bound")
	}
	return s.Env.UpdateRootSection(ctx, section, fn)
}

// configSectionError is a refusal the request itself caused — the value it
// sent, or a rule about what it may send — carrying the status the surface
// answers with.
type configSectionError struct {
	status int
	msg    string
}

func (e *configSectionError) Error() string { return e.msg }

func configBadRequest(format string, a ...any) error {
	return &configSectionError{status: http.StatusBadRequest, msg: fmt.Sprintf(format, a...)}
}

func configConflict(format string, a ...any) error {
	return &configSectionError{status: http.StatusConflict, msg: fmt.Sprintf(format, a...)}
}

// failConfigSection answers a section write's error the way its cause reads:
// the request's own refusals with the status they chose, a validator
// rejection as a bad request, anything else as the store failing.
func failConfigSection(w http.ResponseWriter, err error) {
	var refused *configSectionError
	if errors.As(err, &refused) {
		http.Error(w, refused.msg, refused.status)
		return
	}
	var invalid *state.InvalidSectionError
	if errors.As(err, &invalid) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// handleConfigFileSchema serves the keys forebrain.yaml supports (plan 207
// §3.6). It is the file's whitelist as one source — config.FileSupportedKeys —
// read by the settings page's configuration editor, so a key the file does not
// carry is drawn as not existing rather than left looking configured.
func (s *Server) handleConfigFileSchema(w http.ResponseWriter, r *http.Request) {
	writeAgentsJSON(w, map[string]any{"keys": config.FileSupportedKeys()})
}

// handleConfigFile serves the settings page's configuration editor (plan 191
// §3.2). GET hands over the text of forebrain.yaml on disk; PUT writes it back
// after checking nothing but its YAML syntax.
//
// The file is not the runtime configuration's source any more — every setting
// the pages draw is stored in fb_config — so PUT writes the file and no
// database row, and a key the file does not support (a retired setting, one the
// pages own, a typo) is not an error: it is saved as written and ignored when
// the file is read (owner ruling §0.19). Only text that is not YAML at all is
// refused, with the line and the reason, and then nothing is written.
func (s *Server) handleConfigFile(w http.ResponseWriter, r *http.Request) {
	path := s.configPath()
	switch r.Method {
	case http.MethodGet:
		text, err := process.ReadConfigFile(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{
			"path": path,
			"yaml": text,
			// Whether the web may offer the approval presets at all: a machine
			// with no usable sandbox has nothing to configure, so the whole
			//「审批与沙箱」surface is hidden and the composer's preset switch
			// reads 完全访问 (plan 215 §3.4). It rides here because this is what
			// the composer already reads; the settings page gets the same answer
			// from GET /api/settings, from the same function.
			"approval_presets_visible": safety.SandboxAvailable(),
			// A --yolo gateway runs every conversation with full access
			// whatever its own row says, so the composer's switch is fixed
			// there too; the settings page keeps its stored default, which
			// is a real save for the processes started without the flag.
			"approval_preset_fixed": safety.RuntimeYOLOEnabled(),
		})
	case http.MethodPut:
		var req struct {
			YAML string `json:"yaml"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if syntax := configFileSyntaxError(req.YAML); syntax != nil {
			writeSettingsJSON(w, http.StatusBadRequest, map[string]any{
				"line":    syntax.line,
				"message": syntax.message,
			})
			return
		}
		if err := process.WriteConfigFile(path, []byte(req.YAML)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{"saved": true})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleChannels reads and writes one project's channels. Channels are project
// data: a channel binds an external account to one project's conversations, so
// the write lands in that project's rows and nowhere else. GET returns each
// kind's stored config with its secret fields masked; PUT writes the kinds the
// body names, leaving a masked secret untouched.
func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	project, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	store := s.projectChannelStore(agentID)
	if store == nil {
		http.Error(w, "channels unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := store.List(r.Context(), project.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		stored := map[string]state.ProjectChannel{}
		for _, row := range rows {
			stored[row.Kind] = row
		}
		// Every kind the engine can build is offered, so a page can configure a
		// channel a project has nothing stored for; a kind with no row is
		// rendered from its own defaults.
		q := readListQuery(r)
		out := map[string]any{}
		table := make([]projectChannelRow, 0, len(channel.ChannelKinds))
		for _, kind := range channel.ChannelKinds {
			row, saved := stored[kind]
			fields, configured, ok := projectChannelFields(kind, row, saved)
			if !ok {
				// A saved configuration that does not parse is left out of both
				// answers: there is nothing trustworthy to show or to edit.
				continue
			}
			if !q.Paged {
				redactChannelFields(fields)
				out[kind] = fields
				continue
			}
			// The hints are read from the stored values, so they are taken
			// before the fields are masked.
			secretKeys, hints := projectChannelSecrets(fields)
			redactChannelFields(fields)
			enabled, _ := fields["enabled"].(bool)
			labelZh, labelEn := channelLabel(kind)
			table = append(table, projectChannelRow{
				Kind:        kind,
				LabelZh:     labelZh,
				LabelEn:     labelEn,
				Enabled:     enabled,
				Configured:  configured,
				Fields:      fields,
				SecretKeys:  secretKeys,
				SecretHints: hints,
			})
		}
		if !q.Paged {
			writeAgentsJSON(w, map[string]any{"project_id": project.ID, "kinds": channel.ChannelKinds, "channels": out})
			return
		}
		// The search box reads the kind and either of its names, which is what
		// the table shows.
		needle := strings.ToLower(q.Q)
		matched := make([]projectChannelRow, 0, len(table))
		for _, row := range table {
			if q.Q != "" &&
				!strings.Contains(strings.ToLower(row.Kind), needle) &&
				!strings.Contains(strings.ToLower(row.LabelZh), needle) &&
				!strings.Contains(strings.ToLower(row.LabelEn), needle) {
				continue
			}
			matched = append(matched, row)
		}
		page, servedPage := pageOf(matched, q)
		writeListPage(w, "rows", page, len(matched), servedPage, q, nil)
	case http.MethodPut:
		var section map[string]map[string]any
		if err := json.NewDecoder(r.Body).Decode(&section); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Read the whole submission the way the engine will read it back
		// before any row is written: a reserved control-plane inbound path is
		// refused here, so a rejected submission leaves the stored channels
		// exactly as they were — no half-written set, and no conflicting value
		// saved first for a switch to enable later.
		raw, merr := json.Marshal(section)
		if merr != nil {
			http.Error(w, merr.Error(), http.StatusBadRequest)
			return
		}
		if _, perr := config.ParseChannelsSectionJSON(string(raw)); perr != nil {
			http.Error(w, perr.Error(), http.StatusBadRequest)
			return
		}
		if err := s.saveProjectChannels(r.Context(), store, project.ID, section); err != nil {
			var taken state.ErrChannelAccountTaken
			if errors.As(err, &taken) {
				http.Error(w, taken.Error(), http.StatusConflict)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// The channels just changed, so the running set is rebound.
		if active, aerr := s.activePrimarySummary(); aerr == nil {
			s.bindChannelsTo(r.Context(), active)
		}
		writeAgentsJSON(w, map[string]any{"project_id": project.ID, "applied": true})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// projectChannelRow is one row of a project's channel table: the kind named the
// way the page names it, whether a configuration is saved for it, and the fields
// the editor fills in.
type projectChannelRow struct {
	Kind    string `json:"kind"`
	LabelZh string `json:"label_zh"`
	LabelEn string `json:"label_en"`
	Enabled bool   `json:"enabled"`
	// Configured says a configuration is really saved — a stored row whose JSON
	// is blank or `{}` holds nothing the person filled in, so its switches and
	// editors are not offered as though it did.
	Configured  bool              `json:"configured"`
	Fields      map[string]any    `json:"fields"`
	SecretKeys  []string          `json:"secret_keys"`
	SecretHints map[string]string `json:"secret_hints"`
}

// projectChannelFields renders one kind's field map the way a page reads it: the
// saved configuration when there is one, the kind's own defaults otherwise, with
// "enabled" beside them. ok is false for a saved configuration that does not
// parse; the kind is then left out of the answer entirely.
func projectChannelFields(kind string, row state.ProjectChannel, saved bool) (fields map[string]any, configured bool, ok bool) {
	fields = map[string]any{}
	if !saved {
		// Every field the kind declares, not only the ones that carry a
		// default: a form for a channel nobody configured yet still has to
		// offer its inputs.
		for key, value := range config.ChannelKindFields(kind) {
			fields[key] = value
		}
		fields["enabled"] = false
		return fields, false, true
	}
	if raw := strings.TrimSpace(row.ConfigJSON); raw != "" && raw != "{}" {
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			return nil, false, false
		}
		configured = true
	}
	fields["enabled"] = row.Enabled
	return fields, configured, true
}

// projectChannelSecrets names the secret fields of one kind's configuration and
// the hint a page shows for each one that holds a value. It reads the stored
// values, so it runs before the fields are masked.
func projectChannelSecrets(fields map[string]any) ([]string, map[string]string) {
	keys := make([]string, 0, 2)
	hints := map[string]string{}
	for key, value := range fields {
		if !config.IsSecretLikeConfigKey(key) {
			continue
		}
		keys = append(keys, key)
		text, _ := value.(string)
		if strings.TrimSpace(text) == "" {
			continue
		}
		hints[key] = channelSecretHint(text)
	}
	sort.Strings(keys)
	return keys, hints
}

// channelSecretHint is the hint a page shows for one stored secret: `••••` and
// the value's last four characters, or the mask alone when the value cannot be
// read back (a short one, or a ${VAR} reference with nothing behind it). It is
// the model-service page's hint with its mask, so the two read alike.
func channelSecretHint(value string) string {
	hint := providerKeyHint(value)
	if hint == providerSecretMask {
		return providerSecretMask
	}
	return providerSecretMask + hint
}

// saveProjectChannels writes the kinds a page submitted and clears the ones it
// dropped, so the stored set matches what the page showed. A kind whose secret
// came back masked keeps the stored value under it.
func (s *Server) saveProjectChannels(ctx context.Context, store *state.ProjectChannelStore, projectID string, section map[string]map[string]any) error {
	existing, err := store.List(ctx, projectID)
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for kind, fields := range section {
		kind = strings.TrimSpace(kind)
		if kind == "" {
			continue
		}
		kept[kind] = true
		prior, hasPrior := channelRowFor(existing, kind)
		// A masked secret that came back untouched keeps the stored value: the
		// page never saw it, so it must not overwrite it with the mask.
		mergeRedactedChannelFields(fields, prior.ConfigJSON, hasPrior)
		enabled, _ := fields["enabled"].(bool)
		delete(fields, "enabled")
		// A secret the page typed is stored as it was typed: channels keep
		// their credentials in the state database in plaintext like every other
		// credential (owner rulings 2026-10-30 and 2026-11-07), and the page
		// only ever reads a mask.
		raw, merr := json.Marshal(fields)
		if merr != nil {
			return merr
		}
		accountKey := channelAccountKey(kind, raw)
		if err := store.Upsert(ctx, state.ProjectChannel{
			ProjectID:  projectID,
			Kind:       kind,
			Enabled:    enabled,
			ConfigJSON: string(raw),
			AccountKey: accountKey,
		}); err != nil {
			return err
		}
	}
	for _, row := range existing {
		if kept[row.Kind] {
			continue
		}
		if err := store.Delete(ctx, projectID, row.Kind); err != nil {
			return err
		}
	}
	return nil
}

func channelRowFor(rows []state.ProjectChannel, kind string) (state.ProjectChannel, bool) {
	for _, row := range rows {
		if row.Kind == kind {
			return row, true
		}
	}
	return state.ProjectChannel{}, false
}

// redactChannelFields masks every secret field a page reads back. An empty
// field stays empty: "unset" and "set but hidden" are different facts.
func redactChannelFields(fields map[string]any) {
	for k, v := range fields {
		if !config.IsSecretLikeConfigKey(k) {
			continue
		}
		if s, ok := v.(string); ok && s != "" {
			fields[k] = config.RedactedSecretPlaceholder
		}
	}
}

// mergeRedactedChannelFields restores the stored value under a secret field the
// page sent back untouched (its masked placeholder), so a round-tripped form
// keeps the secret already on disk. A masked field with nothing stored before
// is dropped rather than saved as the mask.
func mergeRedactedChannelFields(fields map[string]any, priorJSON string, hasPrior bool) {
	var prior map[string]any
	if hasPrior {
		_ = json.Unmarshal([]byte(strings.TrimSpace(priorJSON)), &prior)
	}
	for k, v := range fields {
		if !config.IsSecretLikeConfigKey(k) {
			continue
		}
		s, ok := v.(string)
		if !ok || s != config.RedactedSecretPlaceholder {
			continue
		}
		if pv, ok := prior[k].(string); ok && strings.TrimSpace(pv) != "" {
			fields[k] = pv
			continue
		}
		delete(fields, k)
	}
}

// channelAccountKey computes the account identity a project channel's stored
// config speaks as, resolving its ${VAR} secrets the way a bind would, so one
// bot account cannot silently belong to two projects.
func channelAccountKey(kind string, rawJSON []byte) string {
	return channel.AccountKeyJSON(kind, rawJSON)
}

// projectScope resolves the project a route's :id names, on behalf of the
// active primary agent, answering the request itself when either is
// unavailable.
func (s *Server) projectScope(w http.ResponseWriter, r *http.Request) (state.Project, string, bool) {
	active, err := s.activePrimarySummary()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return state.Project{}, "", false
	}
	if s.Env == nil || s.Env.SQL == nil {
		http.Error(w, "projects unavailable", http.StatusServiceUnavailable)
		return state.Project{}, "", false
	}
	project, err := state.NewProjectStore(s.Env.SQL, active.ID).Get(r.Context(), strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id")))
	if err != nil {
		http.Error(w, "project not found", http.StatusNotFound)
		return state.Project{}, "", false
	}
	return project, active.ID, true
}

// providerSecretMask is what a page shows instead of a secret it may not
// read. The mask remains the channel pages' own.
const providerSecretMask = "\u2022\u2022\u2022\u2022"

// providerKeyHint is the last four characters of a stored channel secret. A
// value that is still a ${ENV} reference names nothing a hint could show —
// "KEY}" would be noise — so it is masked whole, and so is any value four
// characters or shorter (plan 268: a channel's secret is the plaintext the
// state database holds).
func providerKeyHint(key string) string {
	key = strings.TrimSpace(key)
	if isWholeEnvReference(key) {
		return providerSecretMask
	}
	if key == "" || len(key) <= 4 {
		return providerSecretMask
	}
	return key[len(key)-4:]
}

// isWholeEnvReference reports whether value is exactly one ${NAME} reference.
func isWholeEnvReference(value string) bool {
	v := strings.TrimSpace(value)
	if !strings.HasPrefix(v, "${") || !strings.HasSuffix(v, "}") {
		return false
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(v, "${"), "}")) != ""
}

// hookRow is one row of the settings page's hooks table: one command under one
// matcher of one event. The two indices locate it inside HooksSettings, which
// is what an edit or a delete addresses — both write the whole table back.
type hookRow struct {
	Event      string `json:"event"`
	Matcher    string `json:"matcher"`
	Command    string `json:"command"`
	MatcherIdx int    `json:"matcher_idx"`
	CommandIdx int    `json:"command_idx"`
}

// hookTable flattens the stored map into the table's rows: events in name
// order, then each event's matchers and their commands in the order they are
// written, so the same configuration always renders the same table. The
// command column reads whichever field the hook's kind carries, which is what
// a reader looks for there.
func hookTable(hooks config.HooksSettings) []hookRow {
	events := make([]string, 0, len(hooks))
	for event := range hooks {
		events = append(events, event)
	}
	sort.Strings(events)
	rows := make([]hookRow, 0, len(events))
	for _, event := range events {
		for matcherIdx, matcher := range hooks[event] {
			for commandIdx, cmd := range matcher.Hooks {
				command := cmd.Command
				if command == "" {
					command = cmd.Prompt
				}
				if command == "" {
					command = cmd.URL
				}
				rows = append(rows, hookRow{
					Event:      event,
					Matcher:    matcher.Matcher,
					Command:    command,
					MatcherIdx: matcherIdx,
					CommandIdx: commandIdx,
				})
			}
		}
	}
	return rows
}

// handleHooks reads and writes the hook table. Hooks run commands, so the write
// is validated against the hook schema before it is persisted rather than
// failing later at the moment a hook was supposed to fire.
//
// A read with "page" answers one page of the flattened table (hooks are stored
// as a map of events, which a table cannot page directly); an edit or a delete
// still writes the whole map back, so it reads the unpaged answer first.
func (s *Server) handleHooks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		q := readListQuery(r)
		if !q.Paged {
			writeAgentsJSON(w, map[string]any{
				"hooks":       cfg.Hooks,
				"known_types": config.PersistentHookTypes(),
				"events":      config.HookEventNames(),
			})
			return
		}
		table := hookTable(cfg.Hooks)
		// The search reads the three columns the table shows.
		needle := strings.ToLower(q.Q)
		matched := make([]hookRow, 0, len(table))
		for _, row := range table {
			if q.Q != "" &&
				!strings.Contains(strings.ToLower(row.Event), needle) &&
				!strings.Contains(strings.ToLower(row.Matcher), needle) &&
				!strings.Contains(strings.ToLower(row.Command), needle) {
				continue
			}
			matched = append(matched, row)
		}
		page, servedPage := pageOf(matched, q)
		writeListPage(w, "rows", page, len(matched), servedPage, q, map[string]any{
			"known_types": config.PersistentHookTypes(),
			"events":      config.HookEventNames(),
		})
	case http.MethodPut:
		var req struct {
			Hooks config.HooksSettings `json:"hooks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := config.ValidateHooksSettings(req.Hooks); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.withConfigSection(r.Context(), "hooks", func(cfg *config.Root) error {
			cfg.Hooks = req.Hooks
			return nil
		}); err != nil {
			failConfigSection(w, err)
			return
		}
		writeAgentsJSON(w, s.nextTurnConfigWriteResult(""))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleCronSettings reads and writes the install's scheduled-task settings —
// today the conversation retention. It is global configuration, so it is
// served apart from the agent-scoped /cron routes. The write is validated by
// the same function the loader uses, so a value the YAML editor would reject
// never reaches the file from here either.
func (s *Server) handleCronSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.persistedConfig(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{
			"retention_days": cfg.CronRetentionDays(),
			"configured":     cfg.Cron.RetentionDays != nil,
			"default_days":   config.DefaultCronRetentionDays,
			"min_days":       config.MinCronRetentionDays,
			"max_days":       config.MaxCronRetentionDays,
		})
	case http.MethodPut:
		var req struct {
			RetentionDays *int `json:"retention_days"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := config.ValidateCronSection(config.CronSection{RetentionDays: req.RetentionDays}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.withConfigSection(r.Context(), "cron", func(cfg *config.Root) error {
			cfg.Cron = config.CronSection{RetentionDays: req.RetentionDays}
			return nil
		}); err != nil {
			failConfigSection(w, err)
			return
		}
		writeAgentsJSON(w, s.nextTurnConfigWriteResult(""))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleRuntimeInfo answers GET /api/runtime: the install facts the settings
// page's runtime tab shows that only the gateway knows — the state it is in,
// the auth mode it reads requests under, how many primary agents are
// configured, and the three directories that hold its data. The version and
// the address the browser reached are the browser's own, so they are not
// repeated here.
func (s *Server) handleRuntimeInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	agents := 0
	if resolver, err := s.primaryAgentResolver(); err == nil {
		agents = len(resolver.All())
	}
	payload := map[string]any{
		"status": "ok",
		"agents": agents,
		"home":   s.Home,
		// The data directory's own spelling, beside "state" below: the
		// gateway does not import the bootstrap package for two names.
		"logs_dir":  filepath.Join(s.Home, "logs"),
		"state_dir": filepath.Join(s.Home, "state"),
	}
	writeJSON(w, payload)
}

// --- Cron jobs and heartbeats ---------------------------------------------
//
// A cron job is a standing instruction for the active primary agent: it fires
// a prompt in a fresh session on a schedule and delivers the answer. A
// heartbeat is the other half of the same idea, kept inside one conversation:
// a recurring prompt that fires into that session while it is idle.

type cronJobRequest struct {
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
	Prompt   string `json:"prompt"`
	// Deliver is a pointer so an edit that does not name a delivery target
	// leaves the job's own alone: the table's pause switch sends only
	// {"enabled": …}, and a job must not lose where it posts when it is paused.
	Deliver     *string `json:"deliver"`
	Enabled     *bool   `json:"enabled"`
	RepeatLimit int     `json:"repeat_limit"`
	// ProjectID is ignored on the wire: a job belongs to the project the route
	// names, which the handler supplies.
	ProjectID string `json:"project_id"`
}

func (r cronJobRequest) input() process.CronJobInput {
	in := process.CronJobInput{
		Name:        r.Name,
		Schedule:    r.Schedule,
		Prompt:      r.Prompt,
		Enabled:     r.Enabled,
		RepeatLimit: r.RepeatLimit,
		ProjectID:   r.ProjectID,
	}
	if r.Deliver != nil {
		in.Deliver = *r.Deliver
		in.DeliverSet = true
	}
	return in
}

// cronScope resolves the tenant a standing-work request belongs to. Jobs are
// the active primary agent's, so a request never names an agent: it operates on
// whichever one the runtime is currently bound to.
func (s *Server) cronScope(w http.ResponseWriter) (*process.CronService, string, bool) {
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return nil, "", false
	}
	active, err := s.activePrimarySummary()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return nil, "", false
	}
	return svc, active.ID, true
}

func (s *Server) handleCronJobs(w http.ResponseWriter, r *http.Request) {
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return
	}
	project, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		jobs, err := svc.ListJobsForProject(r.Context(), agentID, project.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		q := readListQuery(r)
		if !q.Paged {
			writeAgentsJSON(w, map[string]any{"agent_id": agentID, "project_id": project.ID, "records": jobs})
			return
		}
		// The search box reads the task's name and what it is asked to do, the
		// two things a person recognises a task by.
		needle := strings.ToLower(q.Q)
		matched := make([]state.CronJob, 0, len(jobs))
		for _, job := range jobs {
			if q.Q != "" &&
				!strings.Contains(strings.ToLower(job.Name), needle) &&
				!strings.Contains(strings.ToLower(job.Prompt), needle) {
				continue
			}
			matched = append(matched, job)
		}
		page, servedPage := pageOf(matched, q)
		writeListPage(w, "records", page, len(matched), servedPage, q, map[string]any{
			"agent_id":   agentID,
			"project_id": project.ID,
		})
	case http.MethodPost:
		var req cronJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in := req.input()
		// The job belongs to the project the route names, not to anything the
		// body claims.
		in.ProjectID = project.ID
		job, err := svc.CreateJob(r.Context(), agentID, in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeAgentsJSON(w, job)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleCronJob(w http.ResponseWriter, r *http.Request) {
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return
	}
	project, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("jobId"))
	switch r.Method {
	case http.MethodGet:
		job, err := svc.Job(r.Context(), agentID, id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeAgentsJSON(w, job)
	case http.MethodPut:
		var req cronJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in := req.input()
		in.ProjectID = project.ID
		job, err := svc.UpdateJob(r.Context(), agentID, id, in)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeAgentsJSON(w, job)
	case http.MethodDelete:
		if err := svc.DeleteJob(r.Context(), agentID, id); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeAgentsJSON(w, map[string]any{"deleted": id})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleCronJobRun fires a job now without disturbing its schedule. The run is
// asynchronous: its answer lands in the job's run history, which is where a
// surface reads it back.
func (s *Server) handleCronJobRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return
	}
	_, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("jobId"))
	if err := svc.RunJobNow(context.Background(), agentID, id); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeAgentsJSON(w, map[string]any{"started": id})
}

func (s *Server) handleCronJobRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	svc := s.cron()
	if svc == nil {
		http.Error(w, "cron service unavailable", http.StatusServiceUnavailable)
		return
	}
	_, agentID, ok := s.projectScope(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("jobId"))
	q := readListQuery(r)
	if q.Paged {
		// A table's page replaces the old "limit": the window is page and
		// page_size, and the answer says how many fires the job has in all.
		runs, total, err := svc.JobRunsPage(r.Context(), agentID, id, q.PageSize, (q.Page-1)*q.PageSize)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		servedPage := min(q.Page, max((total+q.PageSize-1)/q.PageSize, 1))
		writeListPage(w, "runs", runs, total, servedPage, q, map[string]any{"job_id": id})
		return
	}
	limit := 50
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	runs, err := svc.JobRuns(r.Context(), agentID, id, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeAgentsJSON(w, map[string]any{"job_id": id, "records": runs})
}

// handleHeartbeat reads, sets and clears one session's recurring instruction.
// A heartbeat is part of its conversation, so every method answers only for a
// session this agent owns; another agent's is indistinguishable from none.
func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	svc, _, ok := s.cronScope(w)
	if !ok {
		return
	}
	requireOwned := func(sid string) bool {
		owned, err := s.sessionOwned(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return false
		}
		if !owned {
			http.NotFound(w, r)
			return false
		}
		return true
	}
	switch r.Method {
	case http.MethodGet:
		sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
		if sid == "" {
			http.Error(w, "session_id is required", http.StatusBadRequest)
			return
		}
		if !requireOwned(sid) {
			return
		}
		hb, err := svc.Heartbeat(r.Context(), sid)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{"session_id": sid, "heartbeat": heartbeatResponse(hb)})
	case http.MethodPut:
		var req struct {
			SessionID   string `json:"session_id"`
			IntervalSec int    `json:"interval_seconds"`
			Prompt      string `json:"prompt"`
			Paused      bool   `json:"paused"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.SessionID) != "" && !requireOwned(req.SessionID) {
			return
		}
		hb, err := svc.SetHeartbeat(r.Context(), state.Heartbeat{
			SessionID:   strings.TrimSpace(req.SessionID),
			IntervalSec: req.IntervalSec,
			Prompt:      req.Prompt,
		}, req.Paused)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeAgentsJSON(w, heartbeatResponse(&hb))
	case http.MethodDelete:
		sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
		if sid == "" {
			http.Error(w, "session_id is required", http.StatusBadRequest)
			return
		}
		if !requireOwned(sid) {
			return
		}
		if err := svc.ClearHeartbeat(r.Context(), sid); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAgentsJSON(w, map[string]any{"cleared": sid})
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// handleHeartbeats lists the heartbeats on this agent's conversations, each
// with the title of the conversation it belongs to, so a surface can show
// which conversations are being asked again without opening each one.
func (s *Server) handleHeartbeats(w http.ResponseWriter, r *http.Request) {
	svc, agentID, ok := s.cronScope(w)
	if !ok {
		return
	}
	beats, err := svc.ListHeartbeats(r.Context(), agentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	records := make([]map[string]any, 0, len(beats))
	for i := range beats {
		title, err := s.Sessions.SessionTitle(r.Context(), beats[i].SessionID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		row := heartbeatResponse(&beats[i])
		row["session_title"] = title
		records = append(records, row)
	}
	writeAgentsJSON(w, map[string]any{"records": records})
}

// heartbeatResponse renders a heartbeat for a surface. The pause flag is not
// stored: it is derived here from the schedule, so the wire field a client
// reads stays the same while the store keeps one representation of "paused".
func heartbeatResponse(hb *state.Heartbeat) map[string]any {
	if hb == nil {
		return nil
	}
	out := map[string]any{
		"session_id":       hb.SessionID,
		"interval_seconds": hb.IntervalSec,
		"prompt":           hb.Prompt,
		"paused":           hb.NextRunAt == nil,
	}
	if hb.NextRunAt != nil {
		out["next_run_at"] = *hb.NextRunAt
	}
	if hb.LastFiredAt != nil {
		out["last_fired_at"] = *hb.LastFiredAt
	}
	return out
}

func intFromQuery(raw string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && v > 0 {
		return v
	}
	return def
}

// ===== Settings page: the path registry (plan 191 §3.1) =====
// settingsKind is how a path's value crosses the wire: the same value types the
// page's field controls produce.
type settingsKind string

const (
	settingsBool       settingsKind = "bool"
	settingsNumber     settingsKind = "num"
	settingsText       settingsKind = "text"
	settingsStrings    settingsKind = "strings"
	settingsTokenizers settingsKind = "tokenizers"
)

// settingsField is one registered configuration item.
type settingsField struct {
	// path is the dotted path a request names, matching the prototype's F().
	path string
	// section is the Root section the path lives in — the unit one save
	// writes, and the unit the composition validates.
	section string
	// secret items never leave the gateway as plaintext: GET answers whether
	// one is set and its last four characters (plan 191 §0.20).
	secret bool
	kind   settingsKind
	// def is the value the item has when the stored one is unset — the
	// resolution the runtime already applies (the config package's own
	// Effective* getters and Default* constants). A nil def means the stored
	// zero value *is* the value (an empty provider means "not enabled", an
	// empty list means "none").
	def any
	// rule is the Chinese description of the values the item accepts, shown
	// when the gateway refuses a save. Empty means only the type is checked
	// and the reason is generic.
	rule string
}

// settingsFieldList is the registry, in the order the page draws the items so a
// save is applied — and a refusal attributed — in a stable order.
var settingsFieldList = []settingsField{
	// 审批与沙箱
	{path: "approval_preset", section: "approval_preset", kind: settingsText,
		def: string(config.ApprovalPresetWorkspaceWrite), rule: "默认，或完全访问"},
	{path: "sandbox_workspace_write.writable_roots", section: "sandbox_workspace_write", kind: settingsStrings},
	{path: "sandbox_workspace_write.network_access", section: "sandbox_workspace_write", kind: settingsBool, def: true},
	// Loopback is its own row because it is its own switch (plan 357): a
	// sandboxed command still reaches 127.0.0.1 — a server it started — with
	// network access off, and unset keeps that on (EffectiveNetworkLoopback).
	{path: "sandbox_workspace_write.network_loopback", section: "sandbox_workspace_write", kind: settingsBool, def: true},
	{path: "batch.sandbox_default", section: "batch", kind: settingsBool, def: true},

	// 子代理
	{path: "agents.defaults.enable_subagent", section: "agents", kind: settingsBool, def: false},
	{path: "agents.defaults.execution.max_parallel_subagents", section: "agents", kind: settingsNumber,
		def: config.DefaultMaxParallelSubagents()},
	// The /goal evaluator's own model and reasoning effort (plan 299): one global
	// row, not a per-agent entry, so it is registered here beside the two
	// subagent defaults rather than on the sidebar's subagent page.
	{path: "agents.goal_evaluator.model", section: "agents", kind: settingsText},
	{path: "agents.goal_evaluator.reasoning_effort", section: "agents", kind: settingsText},
	// The exit-plan approval's reviewer is configured the same way (plan 313):
	// one global row, system-dispatched, so the pair sits beside the goal
	// check's rather than on the per-agent subagent page.
	{path: "agents.plan_reviewer.model", section: "agents", kind: settingsText},
	{path: "agents.plan_reviewer.reasoning_effort", section: "agents", kind: settingsText},
	// The idle composer's next-step suggestion runs on its own model and
	// thinking level (plan 453): one global row, system-dispatched, configured
	// beside the two rows above.
	{path: promptSuggestionModelPath, section: "agents", kind: settingsText},
	{path: "agents.prompt_suggestion.reasoning_effort", section: "agents", kind: settingsText},

	// 对等通信（只存库的段；行仅在检测到 Claude Code 时显示，见 meta）
	{path: "peers.claude_code", section: "peers", kind: settingsBool, def: false},

	// 联网工具
	{path: "agents.defaults.web_search.provider", section: "agents", kind: settingsText,
		rule: "Tavily、Brave、百度、DeepSeek，或不启用"},
	{path: "agents.defaults.web_search.tavily.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_search.tavily.search_depth", section: "agents", kind: settingsText,
		def: "basic", rule: "基础，或深入"},
	{path: "agents.defaults.web_search.brave.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_search.baidu.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_search.deepseek.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_fetch.provider", section: "agents", kind: settingsText,
		rule: "内置抓取，或 DeepSeek"},
	{path: "agents.defaults.web_fetch.deepseek.api_key", section: "agents", secret: true, kind: settingsText},
	{path: "agents.defaults.web_fetch.allow_private_ip", section: "agents", kind: settingsBool, def: false},

	// 浏览器（plans 547/550）：扩展驱动用户自己的 Chrome，这五行是它的总开关、
	// 审批、profile、屏蔽站点与页内 JS 开关。
	{path: "agents.defaults.browser.enabled", section: "agents", kind: settingsBool, def: true},
	{path: "agents.defaults.browser.approval", section: "agents", kind: settingsText,
		def: config.BrowserApprovalAsk, rule: "ask（每站点问一次），或 never（从不问）"},
	{path: "agents.defaults.browser.profile", section: "agents", kind: settingsText},
	{path: "agents.defaults.browser.blocked_hosts", section: "agents", kind: settingsStrings},
	{path: "agents.defaults.browser.allow_evaluate", section: "agents", kind: settingsBool, def: true},

	// 会话
	{path: "compact.auto_compact_percent", section: "compact", kind: settingsNumber,
		def: config.DefaultAutoCompactPercent, rule: "50–90 %"},
	{path: "compact.prompt", section: "compact", kind: settingsText, def: assembly.DefaultPrompt},
	{path: "agents.defaults.network_retry_max", section: "agents", kind: settingsNumber,
		def: config.DefaultNetworkRetryMax, rule: "0 或更多次"},
	{path: "agents.defaults.stream_idle_timeout_seconds", section: "agents", kind: settingsNumber,
		def: config.DefaultStreamIdleTimeoutSeconds, rule: "0–1800 秒"},
	{path: "agents.defaults.context_inject.model_context_tokens", section: "agents", kind: settingsNumber,
		def: 200000, rule: "0 或更多词元"},
	{path: "agents.defaults.context_inject.warn_remaining_percent", section: "agents", kind: settingsNumber,
		def: config.DefaultWarnRemainingPercent, rule: "1–50 %"},
	{path: "agents.defaults.context_inject.max_pre_hook_rules_chars", section: "agents", kind: settingsNumber,
		def: 120000, rule: "0 或更多字"},
	{path: "agents.defaults.guardrails.input.max_runes", section: "agents", kind: settingsNumber,
		def: config.DefaultGuardrailsMaxRunes, rule: "0 或更多字"},
	{path: "agents.defaults.guardrails.input.block_substrings", section: "agents", kind: settingsStrings},
	{path: "agents.defaults.token_estimate.download", section: "agents", kind: settingsBool, def: true},
	{path: "agents.defaults.token_estimate.hubs", section: "agents", kind: settingsStrings,
		def: []string{"huggingface", "modelscope"}},
	{path: "agents.defaults.token_estimate.huggingface_endpoint", section: "agents", kind: settingsText,
		def: "https://huggingface.co"},
	{path: "agents.defaults.token_estimate.modelscope_endpoint", section: "agents", kind: settingsText,
		def: "https://modelscope.cn"},
	{path: "agents.defaults.token_estimate.default_tokenizer", section: "agents", kind: settingsText,
		def: "gpt-o200k"},
	{path: "agents.defaults.token_estimate.tokenizers", section: "agents", kind: settingsTokenizers},

	// 记忆
	{path: "features.memories", section: "features", kind: settingsBool, def: true},
	{path: "memories.extract_model", section: "memories", kind: settingsText, def: config.MemoryModelCurrent},
	{path: "memories.consolidation_model", section: "memories", kind: settingsText, def: config.MemoryModelCurrent},
	{path: "memories.search_top_k", section: "memories", kind: settingsNumber, def: 5, rule: "1–20 条"},
	{path: "memories.max_raw_memories_for_consolidation", section: "memories", kind: settingsNumber,
		def: 256, rule: "1–4096 条"},
	{path: "memories.max_unused_days", section: "memories", kind: settingsNumber, def: 30, rule: "0–365 天"},
	{path: "memories.max_rollout_age_days", section: "memories", kind: settingsNumber, def: 10, rule: "0–90 天"},
	{path: "memories.max_rollouts_per_startup", section: "memories", kind: settingsNumber,
		def: 2, rule: "1–128 个会话"},
	{path: "memories.min_rollout_idle_hours", section: "memories", kind: settingsNumber,
		def: 6, rule: "1–48 小时"},

	// 定时任务
	{path: "cron.retention_days", section: "cron", kind: settingsNumber,
		def: config.DefaultCronRetentionDays, rule: "1–3650 天"},

	// 共享技能、语言服务器
	{path: "features.lsp", section: "features", kind: settingsBool, def: true},
	{path: "features.prompt_suggestions", section: "features", kind: settingsBool, def: true},
	{path: "lsp.recommendations", section: "lsp", kind: settingsBool, def: true},
	{path: "lsp.diagnostics.after_edit", section: "lsp", kind: settingsBool, def: true},
	{path: "lsp.max_servers", section: "lsp", kind: settingsNumber, def: 6, rule: "1–32 台"},
	{path: "lsp.idle_timeout", section: "lsp", kind: settingsNumber, def: 600, rule: "0，或 60–86400 秒"},
	{path: "lsp.request_timeout", section: "lsp", kind: settingsNumber, def: 30, rule: "1–600 秒"},
	{path: "lsp.diagnostics.wait_ms", section: "lsp", kind: settingsNumber, def: 2500, rule: "0–30000 毫秒"},
	{path: "lsp.diagnostics.min_severity", section: "lsp", kind: settingsText, def: "warning",
		rule: "错误、警告、信息，或提示"},
	{path: "lsp.diagnostics.max_per_file", section: "lsp", kind: settingsNumber, def: 20, rule: "1–200 条"},
	{path: "lsp.diagnostics.max_files", section: "lsp", kind: settingsNumber, def: 10, rule: "1–50 个"},
	{path: "lsp.diagnostics.late_delivery", section: "lsp", kind: settingsBool, def: true},
}

// settingsIndex is the registry resolved against config.Root: the field index
// path of each item, its Go type, and the lookup by path. A path the Root type
// cannot resolve, or whose type is not what the kind says, panics at init — the
// table and the configuration cannot drift apart silently (plan 191 §3.1's
// coverage requirement is this check plus TestSettingsPathsResolveInRoot).
var (
	settingsByPath = map[string]*settingsResolvedField{}
	settingsOrder  []string
)

type settingsResolvedField struct {
	settingsField
	// index is the field index path from config.Root, resolved by yaml tag.
	index []int
	// typ is the field's own type, pointers included.
	typ reflect.Type
}

func init() {
	for i := range settingsFieldList {
		field := settingsFieldList[i]
		index, typ, err := resolveSettingsPath(field.path)
		if err != nil {
			panic(fmt.Sprintf("settings path %q: %v", field.path, err))
		}
		if err := checkSettingsKind(field.path, field.kind, typ); err != nil {
			panic(err)
		}
		if _, dup := settingsByPath[field.path]; dup {
			panic(fmt.Sprintf("settings path %q is registered twice", field.path))
		}
		settingsByPath[field.path] = &settingsResolvedField{settingsField: field, index: index, typ: typ}
		settingsOrder = append(settingsOrder, field.path)
	}
}

// resolveSettingsPath walks config.Root by yaml tag, segment by segment, and
// returns the field index path and the field's type.
func resolveSettingsPath(path string) ([]int, reflect.Type, error) {
	typ := reflect.TypeOf(config.Root{})
	var index []int
	for _, segment := range strings.Split(path, ".") {
		for typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct {
			return nil, nil, fmt.Errorf("%q is not a section", segment)
		}
		found := false
		for i := 0; i < typ.NumField(); i++ {
			if strings.Split(typ.Field(i).Tag.Get("yaml"), ",")[0] != segment {
				continue
			}
			index = append(index, i)
			typ = typ.Field(i).Type
			found = true
			break
		}
		if !found {
			return nil, nil, fmt.Errorf("%q names no field", segment)
		}
	}
	return index, typ, nil
}

// checkSettingsKind reports whether typ can carry the value kind.
func checkSettingsKind(path string, kind settingsKind, typ reflect.Type) error {
	base := typ
	for base.Kind() == reflect.Pointer {
		base = base.Elem()
	}
	want := func(k settingsKind) error {
		return fmt.Errorf("settings path %q is %s, the registry says %s", path, base, k)
	}
	switch kind {
	case settingsBool:
		if base.Kind() != reflect.Bool {
			return want(kind)
		}
	case settingsNumber:
		if base.Kind() != reflect.Int {
			return want(kind)
		}
	case settingsText:
		if base.Kind() != reflect.String {
			return want(kind)
		}
	case settingsStrings:
		if base != reflect.TypeOf([]string{}) {
			return want(kind)
		}
	case settingsTokenizers:
		if base != reflect.TypeOf([]config.TokenizerOverride{}) {
			return want(kind)
		}
	default:
		return fmt.Errorf("settings path %q has unknown kind %q", path, kind)
	}
	return nil
}

// settingsFieldFor returns the registered field for a path.
func settingsFieldFor(path string) (*settingsResolvedField, bool) {
	field, ok := settingsByPath[strings.TrimSpace(path)]
	return field, ok
}

// settingsFieldValue returns the value the field holds in root, with the
// registry's default standing in for an unset one, so the page always shows a
// value (owner ruling 191 §0.4: everything stored has a value to show).
func (f *settingsResolvedField) settingsFieldValue(root config.Root) any {
	v, ok := settingsFieldTarget(reflect.ValueOf(&root).Elem(), f.index, false)
	var stored any
	if ok {
		if v.Kind() == reflect.Pointer {
			if !v.IsNil() {
				stored = v.Elem().Interface()
			}
		} else {
			stored = v.Interface()
		}
	}
	return settingsEffectiveValue(f.settingsField, f.typ, stored)
}

// settingsSecretValue is what GET answers for a credential: whether one is set
// and the last four characters of it — never the value itself (plan 191 §0.20).
// Fewer than four characters is answered as no hint at all: the page draws the
// bullets and nothing more.
func settingsSecretValue(stored any) map[string]any {
	text, _ := stored.(string)
	return map[string]any{"set": text != "", "last4": secretLast4(text)}
}

// secretLast4 is the four characters a masked credential shows: its last four,
// or nothing at all when it is shorter than that — the page then draws the
// bullets and no tail (plan 191 §3.3). It never returns the value.
func secretLast4(text string) string {
	if len(text) < 4 {
		return ""
	}
	return text[len(text)-4:]
}

// settingsEffectiveValue resolves a stored value against the field's default: a
// pointer field's nil and a value field's zero both mean "unset" when the
// registry names a default.
func settingsEffectiveValue(field settingsField, typ reflect.Type, stored any) any {
	isPointer := typ.Kind() == reflect.Pointer
	if stored == nil {
		if field.def != nil {
			return field.def
		}
		return zeroSettingsValue(field.kind)
	}
	// An empty list is a value — "no directories", "no overrides" — and the
	// page draws it as one; only an unset list takes the default.
	if value := reflect.ValueOf(stored); value.Kind() == reflect.Slice {
		if value.Len() == 0 && field.def != nil {
			return field.def
		}
		if value.Len() == 0 && value.IsNil() {
			return zeroSettingsValue(field.kind)
		}
		return stored
	}
	if !isPointer && field.def != nil && reflect.ValueOf(stored).IsZero() {
		return field.def
	}
	return stored
}

// zeroSettingsValue is the value of an unset field with no default.
func zeroSettingsValue(kind settingsKind) any {
	switch kind {
	case settingsBool:
		return false
	case settingsNumber:
		return 0
	case settingsStrings:
		return []string{}
	case settingsTokenizers:
		return []config.TokenizerOverride{}
	default:
		return ""
	}
}

// settingsFieldTarget walks index from v, dereferencing pointers. With
// allocate, a nil pointer on the way is created — which is how a nested item
// such as agents.defaults.web_search.tavily.api_key is written into a section
// that has no tavily entry yet. ok is false when a pointer on the way is nil
// and allocate is false.
func settingsFieldTarget(v reflect.Value, index []int, allocate bool) (reflect.Value, bool) {
	for _, i := range index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				if !allocate {
					return reflect.Value{}, false
				}
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return reflect.Value{}, false
		}
		v = v.Field(i)
	}
	return v, true
}

// settingsAssign writes raw — one JSON value of the field's kind — into root's
// field, creating the pointers on the way. A value of the wrong type is the
// request's error, reported with the path it named.
func (f *settingsResolvedField) settingsAssign(root *config.Root, raw json.RawMessage) error {
	target, ok := settingsFieldTarget(reflect.ValueOf(root).Elem(), f.index, true)
	if !ok {
		return fmt.Errorf("path %q names no field", f.path)
	}
	holder := reflect.New(f.typ)
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(holder.Interface()); err != nil {
		return settingsRefused(f.path, f.rule, "取值格式不正确")
	}
	if f.kind == settingsStrings || f.kind == settingsTokenizers {
		if holder.Elem().IsNil() {
			// An empty list is a value — "no directories", "no overrides" —
			// not a missing one.
			holder.Elem().Set(reflect.MakeSlice(f.typ, 0, 0))
		}
	}
	target.Set(holder.Elem())
	return nil
}

// settingsPatchError is the body a refused save answers with: the path that was
// refused and the reason, in Chinese, for the page to show under that row
// (plan 191 §3.1, §0.1 — a raw backend message never reaches the screen).
type settingsPatchError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// settingsRefused builds the refusal for a path.
func settingsRefused(path, rule, fallback string) error {
	message := fallback
	if strings.TrimSpace(rule) != "" {
		message = fmt.Sprintf("%s（可填 %s）", fallback, rule)
	}
	return &settingsPatchRefusal{body: settingsPatchError{Path: path, Message: message}}
}

// settingsPatchRefusal carries a refusal through the write path, so the handler
// answers it as 400 with its body rather than as a failure.
type settingsPatchRefusal struct {
	body settingsPatchError
}

func (e *settingsPatchRefusal) Error() string { return e.body.Message }

// settingsRangeRefused is the refusal for a value the loader's own validation
// turned down, attributed to the path whose save reached it.
func settingsRangeRefused(field *settingsResolvedField) error {
	return settingsRefused(field.path, field.rule, "取值不在允许范围内")
}

// settingsItem is one patched value: the field it belongs to and the raw JSON
// the page sent for it.
type settingsItem struct {
	field *settingsResolvedField
	raw   json.RawMessage
}

// settingsItemLoads applies one patched item to a copy of the stored
// configuration and runs the loader's checks on the result: how a refusal is
// attributed when a patch wrote several items together.
func settingsItemLoads(base config.Root, item settingsItem) bool {
	one, err := cloneSettingsRoot(base)
	if err != nil {
		return false
	}
	one.LLMModels = base.LLMModels
	if item.field.settingsAssign(&one, item.raw) != nil {
		return false
	}
	if normalizeMemoryModelPath(&one, item.field.path) != nil || normalizeSystemModelPath(&one, item.field.path) != nil {
		return false
	}
	return settingsCandidateLoads(one) == nil
}

// ===== Settings page: GET/PATCH /api/settings (plan 191 §3.1) =====
// handleSettings serves the settings page's reads and group saves.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.getSettings(w, r)
	case http.MethodPatch:
		s.patchSettings(w, r)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

// getSettings answers every registered path's current value.
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	root, err := s.persistedConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	values := make(map[string]any, len(settingsOrder))
	secrets := make(map[string]any)
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		value := field.settingsFieldValue(root)
		if field.secret {
			secrets[path] = settingsSecretValue(value)
			continue
		}
		values[path] = value
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"values":  values,
		"secrets": secrets,
		"meta": map[string]any{
			// A machine with no usable sandbox has nothing to configure: the
			// whole 审批与沙箱 surface is hidden and the composer's preset
			// reads 完全访问 (plans 215, 191 §0.12, §0.22). One flag stands for
			// the whole section on purpose — the 允许联网 switch lives in it,
			// and a second flag describing the same screen is how the two
			// drift apart.
			"approval_presets_visible": safety.SandboxAvailable(),
			// The interop switch is offered only on a machine that has
			// Claude Code's session directory: without it the switch would
			// promise an interop that cannot run (owner 2026-10-30, plan
			// 195 §3.7). The stored value stays whatever it is while the
			// row is hidden.
			"claude_code_available": process.ClaudeCodeDetected(),
			// The handoff prompt's 恢复默认 button needs the prompt it restores
			// to: the reply never invents its own copy (plan 191 §0.13).
			"builtin_handoff_prompt": assembly.DefaultPrompt,
		},
	})
}

// patchSettings applies one group's changes.
func (s *Server) patchSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Values  map[string]json.RawMessage `json:"values"`
		Secrets map[string]string          `json:"secrets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Message: "请求格式不正确"})
		return
	}
	wrote := map[string]any{"saved": true, "applies": "next_turn"}
	if len(req.Values) == 0 && len(req.Secrets) == 0 {
		writeSettingsJSON(w, http.StatusOK, wrote)
		return
	}
	// Every named path must be one the page draws, and a credential may only
	// arrive through the secrets field: nothing is read or written before that
	// is settled.
	for path := range req.Values {
		field, ok := settingsFieldFor(path)
		if !ok {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "没有这个配置项"})
			return
		}
		if field.secret {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "凭据请通过 secrets 字段提交"})
			return
		}
	}
	for path := range req.Secrets {
		field, ok := settingsFieldFor(path)
		if !ok {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "没有这个配置项"})
			return
		}
		if !field.secret {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "这个配置项不是凭据"})
			return
		}
	}

	base, err := s.persistedConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	candidate, err := cloneSettingsRoot(base)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The clone is a JSON round trip, and the model table rides on the root as a
	// runtime field — so put the rows back: a setting that names a model (the two
	// memory choices) resolves against the table this install actually has.
	candidate.LLMModels = base.LLMModels

	items := make([]settingsItem, 0, len(req.Values)+len(req.Secrets))
	for _, path := range settingsOrder {
		field := settingsByPath[path]
		raw, ok := req.Values[path]
		if !ok {
			// An empty secret is "leave it alone" — the page's 更换 box is
			// opened, then left blank (plan 191 §0.20).
			if text, has := req.Secrets[path]; has && strings.TrimSpace(text) != "" {
				raw, ok = mustSettingsJSON(text), true
			}
		}
		if !ok {
			continue
		}
		if err := field.settingsAssign(&candidate, raw); err != nil {
			var refusal *settingsPatchRefusal
			if errors.As(err, &refusal) {
				writeSettingsJSON(w, http.StatusBadRequest, refusal.body)
				return
			}
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: "取值格式不正确"})
			return
		}
		// The memory pipeline's two model choices name a configured model or
		// "current" (the conversation's own): a legacy label is translated to
		// the row id it names, and a reference nothing carries is refused here
		// rather than by a memory run much later (plan 265).
		if err := normalizeMemoryModelPath(&candidate, path); err != nil {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: err.Error()})
			return
		}
		// The two system subagents' model rows — the /goal evaluator's and the
		// exit-plan reviewer's — are the same kind of choice one step
		// narrower: a configured row and nothing else, because the engine
		// resolves each globally (plans 299, 313).
		if err := normalizeSystemModelPath(&candidate, path); err != nil {
			writeSettingsJSON(w, http.StatusBadRequest, settingsPatchError{Path: path, Message: err.Error()})
			return
		}
		items = append(items, settingsItem{field: field, raw: raw})
	}
	if len(items) == 0 {
		writeSettingsJSON(w, http.StatusOK, wrote)
		return
	}
	// The loader's own checks judge the candidate every item was applied to,
	// not each item on its own: a patch is one write, and two items that are
	// only valid together — a cleared row's model and its level — must not be
	// refused halfway on a state that is never stored. A refusal names the
	// item that fails on its own, else the last one written: its Chinese
	// range description is what the page shows (plan 191 §0.1, §0.20).
	if err := settingsCandidateLoads(candidate); err != nil {
		refused := items[len(items)-1].field
		for _, item := range items {
			if !settingsItemLoads(base, item) {
				refused = item.field
				break
			}
		}
		writeSettingsJSON(w, http.StatusBadRequest, settingsRangeRefused(refused).(*settingsPatchRefusal).body)
		return
	}
	applied := make([]*settingsResolvedField, len(items))
	for i, item := range items {
		applied[i] = item.field
	}

	sections := settingsSectionsOf(applied)
	if err := s.Env.WriteRootSections(r.Context(), sections, candidate); err != nil {
		var refused *configSectionError
		var invalid *state.InvalidSectionError
		switch {
		case errors.As(err, &refused):
			writeSettingsJSON(w, refused.status, settingsPatchError{Message: refused.msg})
		case errors.As(err, &invalid):
			writeSettingsJSON(w, http.StatusBadRequest,
				settingsPatchError{Path: settingsFirstPathIn(applied, invalid.Section), Message: "这个组里有取值不被接受"})
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeSettingsJSON(w, http.StatusOK, wrote)
}

// memoryModelPaths are the two settings that name a configured model instead of
// a budget: the model the memory pipeline extracts and consolidates on.
const (
	memoryExtractModelPath       = "memories.extract_model"
	memoryConsolidationModelPath = "memories.consolidation_model"
)

// normalizeMemoryModelPath puts one memory model setting into the form the
// pipeline runs with: "current" (the conversation's own model, and the empty
// value, which the page shows as that default), or the id of a configured model
// row. A legacy "provider/model" label resolves to the row it names, so a page
// written before plan 262 keeps working; a value that names no configured model
// is refused — the memory stages run on that row, and a stale reference is not a
// preference. A path that is not one of the two is left alone.
func normalizeMemoryModelPath(cfg *config.Root, path string) error {
	if cfg == nil {
		return nil
	}
	var value *string
	switch path {
	case memoryExtractModelPath:
		value = &cfg.Memories.ExtractModel
	case memoryConsolidationModelPath:
		value = &cfg.Memories.ConsolidationModel
	default:
		return nil
	}
	ref := strings.TrimSpace(*value)
	if ref == "" || ref == config.MemoryModelCurrent {
		return nil
	}
	entry, ok := config.ResolveModelRef(cfg, "main", ref)
	if !ok {
		return fmt.Errorf("这个设置项要选一个已配置的模型")
	}
	*value = strings.TrimSpace(entry.ID)
	return nil
}

// The system subagents' model rows: the /goal evaluator's (plan 299), the
// exit-plan approval's reviewer (plan 313) and the idle composer's next-step
// suggestion (plan 453). Each is one global row, chosen on the settings page's
// subagent tab.
const (
	goalEvaluatorModelPath    = "agents.goal_evaluator.model"
	planReviewerModelPath     = "agents.plan_reviewer.model"
	promptSuggestionModelPath = "agents.prompt_suggestion.model"
)

// normalizeSystemModelPath puts one of those rows' models into the form the
// engine resolves globally: the id of a configured model row. Empty is "no
// global row" and stays empty; a legacy "provider/model" label resolves to the
// row it names; anything else is refused here rather than by a round much
// later. The row id is what makes the choice global: only the id branch of the
// reference resolution ignores the agent name, so a stored label would silently
// become a per-agent reference.
func normalizeSystemModelPath(cfg *config.Root, path string) error {
	if cfg == nil {
		return nil
	}
	var row *config.SubagentConfig
	switch path {
	case goalEvaluatorModelPath:
		row = &cfg.Agents.GoalEvaluator
	case planReviewerModelPath:
		row = &cfg.Agents.PlanReviewer
	case promptSuggestionModelPath:
		row = &cfg.Agents.PromptSuggestion
	default:
		return nil
	}
	ref := strings.TrimSpace(row.Model)
	if ref == "" {
		return nil
	}
	entry, ok := config.ResolveModelRef(cfg, "main", ref)
	if !ok {
		return fmt.Errorf("这个设置项要选一个已配置的模型")
	}
	row.Model = strings.TrimSpace(entry.ID)
	return nil
}

// settingsCandidateLoads runs the loader's own checks over the candidate
// configuration. Nothing it changes is written: the answer is only whether the
// configuration would start.
func settingsCandidateLoads(candidate config.Root) error {
	probe, err := cloneSettingsRoot(candidate)
	if err != nil {
		return err
	}
	// The clone is a JSON round trip and the model table rides on the root as a
	// runtime field, so put the rows back — exactly as the candidate above got
	// them from the configuration it was read from. The loader's checks resolve
	// model references by row id (agents.goal_evaluator.model and
	// agents.plan_reviewer.model among them, plans 299, 313), and a probe
	// without the table would refuse every one of them: the
	// answer has to be the one the composed configuration gets, and that
	// configuration carries the table (process.composeSectionsFrom).
	probe.LLMModels = candidate.LLMModels
	return config.FinishLoad(&probe)
}

// cloneSettingsRoot deep-copies a root, so a candidate can be changed and
// validated without touching the configuration the copy came from — a shallow
// copy would share the sections' maps and slices.
func cloneSettingsRoot(root config.Root) (config.Root, error) {
	raw, err := json.Marshal(root)
	if err != nil {
		return config.Root{}, err
	}
	var out config.Root
	if err := json.Unmarshal(raw, &out); err != nil {
		return config.Root{}, err
	}
	return out, nil
}

// settingsSectionsOf lists the sections the applied items belong to, once each,
// in registry order.
func settingsSectionsOf(applied []*settingsResolvedField) []string {
	seen := make(map[string]bool, len(applied))
	out := make([]string, 0, len(applied))
	for _, field := range applied {
		if seen[field.section] {
			continue
		}
		seen[field.section] = true
		out = append(out, field.section)
	}
	return out
}

// settingsFirstPathIn names the first applied path of a section, so a refusal
// the store produced without a path still points at a row.
func settingsFirstPathIn(applied []*settingsResolvedField, section string) string {
	for _, field := range applied {
		if field.section == section {
			return field.path
		}
	}
	return ""
}

// mustSettingsJSON renders a string as the JSON value it is; a string always
// renders, so there is nothing to fail on.
func mustSettingsJSON(text string) json.RawMessage {
	raw, err := json.Marshal(text)
	if err != nil {
		return json.RawMessage(fmt.Sprintf("%q", text))
	}
	return raw
}

// writeSettingsJSON answers with a JSON body and its status.
func writeSettingsJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ===== Configuration editor: what stops a save (plan 191 §3.2) =====
// configFileSyntax is the first line the parser refuses, and why, in Chinese
// for the editor to show above itself (plan 191 §0.19). The line is 1-based.
type configFileSyntax struct {
	line    int
	message string
}

var (
	// yamlErrorLine is where yaml.v3 says the trouble is.
	yamlErrorLine = regexp.MustCompile(`line (\d+):`)
	// yamlKeyLine is a line that names a key, which is what a mapping body is
	// made of.
	yamlKeyLine = regexp.MustCompile(`^\s*[^:#\s][^:#]*:(\s|$)`)
	// yamlKeyLookingLine is a line that looks like a key with its colon lost:
	// an identifier, a space, and something after it.
	yamlKeyLookingLine = regexp.MustCompile(`^\s*[A-Za-z_][\w.-]*\s+\S`)
)

// configFileSyntaxError reports the first thing that makes text unusable, or
// nil when it is YAML the runtime could read.
func configFileSyntaxError(text string) *configFileSyntax {
	if syntax := yamlParseSyntax(text); syntax != nil {
		return syntax
	}
	return missingColonSyntax(text)
}

// yamlParseSyntax runs the parser and translates its refusal. The parser is the
// authority for tabs and unterminated quotes, which it cannot read at all.
func yamlParseSyntax(text string) *configFileSyntax {
	var document yaml.Node
	err := yaml.Unmarshal([]byte(text), &document)
	if err == nil {
		return nil
	}
	reason := err.Error()
	line := 0
	if match := yamlErrorLine.FindStringSubmatch(reason); len(match) == 2 {
		if n, convErr := strconv.Atoi(match[1]); convErr == nil {
			line = n
		}
	}
	message := "不是合法的 YAML"
	switch {
	case strings.Contains(reason, "cannot start any token"):
		message = "缩进不能用 Tab"
	case strings.Contains(reason, "unexpected end of stream"):
		message = "引号没有闭合"
	case strings.Contains(reason, "could not find expected ':'"):
		message = "缺少冒号"
	case strings.Contains(reason, "did not find expected"),
		strings.Contains(reason, "mapping values are not allowed"):
		message = "缩进不正确"
	}
	if line < 1 {
		line = 1
	}
	return &configFileSyntax{line: line, message: message}
}

// missingColonSyntax catches the one mistake the parser forgives: a key whose
// colon is gone. YAML reads `token abc` inside a mapping as the plain scalar
// "token abc", so the document still parses — and the setting simply vanishes,
// which is the outcome the editor must refuse instead (the prototype's own
// 配置文件 scene is exactly this line).
func missingColonSyntax(text string) *configFileSyntax {
	parentIndent := -1
	// parentIsKey says whether the block the current line sits in was opened by
	// a key, which is what makes a colonless line a mistake rather than a
	// continuation of a list item or a block scalar's own text.
	parentIsKey := true
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if trimmed == "-" || strings.HasPrefix(trimmed, "- ") {
			parentIndent, parentIsKey = indent, false
			continue
		}
		if yamlKeyLine.MatchString(line) {
			// A block scalar's body is text, not keys: it goes unexamined.
			value := strings.TrimSpace(line[strings.Index(line, ":")+1:])
			blockScalar := strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">")
			parentIndent, parentIsKey = indent, !blockScalar
			continue
		}
		if parentIsKey && indent > parentIndent && yamlKeyLookingLine.MatchString(line) {
			return &configFileSyntax{line: i + 1, message: "缺少冒号"}
		}
		parentIndent, parentIsKey = indent, false
	}
	return nil
}
