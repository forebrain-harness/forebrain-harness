package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"
)

var envReferencePattern = regexp.MustCompile(`\$\{([^}]+)\}`)
var primaryAgentIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

var builtInSubagentDefinitionNames = map[string]struct{}{
	"general-purpose": {},
	"explore":         {},
	"plan":            {},
	"verification":    {},
}

// builtInPublicSubagentNames and builtInSystemSubagentNames are this package's
// copy of agent.PublicSubagentNames / agent.SystemSubagentNames, which decide
// whether a subagent entry overrides a built-in or declares a custom one. They
// are copies rather than a read of the agent package so the configuration layer
// stays independent of the runtime it configures;
// TestBuiltInSubagentNameCopiesMatchAgentPackage fails when the two disagree,
// so add a new built-in to both places.
var builtInPublicSubagentNames = []string{"general-purpose", "explore", "plan", "verification"}

var builtInSystemSubagentNames = []string{"plan-reviewer", "goal-evaluator"}

// readConfigFile reads the configuration, riding out the instant a save's
// atomic replacement makes the path unreadable on Windows: a reader that gave
// up there would report the configuration missing while the writer was
// finishing a perfectly good file.
func readConfigFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil || runtime.GOOS != "windows" {
		return data, err
	}
	for attempt := 0; attempt < 8; attempt++ {
		delay := 1 << attempt
		if delay > 20 {
			delay = 20
		}
		time.Sleep(time.Duration(delay) * time.Millisecond)
		if data, err = os.ReadFile(path); err == nil {
			return data, nil
		}
	}
	return data, err
}

func Load(path string) (Root, error) {
	r, err := loadPersisted(path)
	if err != nil {
		return Root{}, err
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	r.SourceFiles = []string{path}
	expandRootEnvReferences(&r, os.LookupEnv)
	if err := validateLoadedRoot(&r); err != nil {
		return Root{}, err
	}
	return r, nil
}

// LoadPersisted reads the on-disk configuration without expanding the
// ${ENV} references it carries. Use it for read-modify-write operations so a UI
// setting change cannot persist the values behind those references back into
// forebrain.yaml.
func LoadPersisted(path string) (Root, error) {
	r, err := loadPersisted(path)
	if err != nil {
		return Root{}, err
	}
	if err := validateLoadedRoot(&r); err != nil {
		return Root{}, err
	}
	return r, nil
}

// FinishLoad runs the tail of Load on a root the caller assembled by hand:
// ${ENV} expansion and validation, in Load's order, resolving every reference
// from the process environment. The composed runtime configuration — the YAML's
// startup sections plus the database's runtime sections (plan 187) — runs
// through the same steps a root read from one file did, so both behave
// identically.
func FinishLoad(r *Root) error {
	return FinishLoadWith(r, os.LookupEnv)
}

// FinishLoadWith is FinishLoad with the lookup the ${ENV} references resolve
// from. The composed configuration resolves them from the operator's variables
// first and the process environment second (plan 259, plan 268): a container
// still supplies values through its environment, and a value the operator
// stored in the variables table wins over an inherited one of the same name.
func FinishLoadWith(r *Root, lookup func(string) (string, bool)) error {
	if r == nil {
		return fmt.Errorf("finish load: nil root")
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}
	expandRootEnvReferences(r, lookup)
	applyGeneratedGatewayToken(r)
	return validateLoadedRoot(r)
}

// generatedGatewayToken is the token a gateway process generated for itself
// because its configuration has none in effect (owner 2026-11-12). It lives in
// this process only — it is printed where the gateway was started and never
// written to the configuration file — and it stands in exactly where the
// configuration's own token is empty, so a token the operator writes into
// gateway.auth.token takes over the moment the configuration is read again.
var generatedGatewayToken atomic.Pointer[string]

// SetGeneratedGatewayToken installs the token this process generated for
// itself; "" removes it. Process-wide: one process serves one gateway.
func SetGeneratedGatewayToken(token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		generatedGatewayToken.Store(nil)
		return
	}
	generatedGatewayToken.Store(&token)
}

// applyGeneratedGatewayToken fills an empty gateway.auth.token with the
// generated one. It runs in the tail every loaded configuration takes, after
// the references are expanded: a reference nothing resolves is an empty token
// too.
func applyGeneratedGatewayToken(r *Root) {
	if strings.TrimSpace(r.Gateway.Auth.Token) != "" {
		return
	}
	if token := generatedGatewayToken.Load(); token != nil {
		r.Gateway.Auth.Token = *token
	}
}

func loadPersisted(path string) (Root, error) {
	b, err := readConfigFile(path)
	if err != nil {
		return Root{}, err
	}
	if err := rejectPlaintextConfigSecrets(path, b); err != nil {
		return Root{}, err
	}
	// Only the supported keys come out of the file (plan 207 §3.6): the file
	// is where the gateway's startup sections and the credentials pointer
	// live, and every runtime setting is stored in fb_config. Parsing into
	// FileRoot rather than Root is what makes a key the file still carries —
	// an install whose import has not rewritten it yet, or a hand edit —
	// ignored rather than refused, and what keeps a stored section's value
	// from failing the startup by having the wrong type.
	var file FileRoot
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".yaml", ".yml":
		if err := yaml.Unmarshal(b, &file); err != nil {
			return Root{}, err
		}
	case ".json":
		if err := json.Unmarshal(b, &file); err != nil {
			return Root{}, err
		}
	default:
		if err := json.Unmarshal(b, &file); err != nil {
			if err2 := yaml.Unmarshal(b, &file); err2 != nil {
				return Root{}, err
			}
		}
	}
	// ApprovalPreset is deliberately left at its zero value: the file never
	// carries it, and empty is how "not configured" reaches
	// safety.EffectiveConfig, which reads it as the workspace-write default.
	r := Root{Gateway: file.Gateway, Credentials: file.Credentials}
	normalize(&r)
	return r, nil
}

func validateLoadedRoot(r *Root) error {
	if !r.ApprovalPreset.Valid() {
		return fmt.Errorf("approval_preset must be workspace_write or full_access")
	}
	if v := r.Agents.Defaults.NetworkRetryMax; v != nil && *v < 0 {
		return fmt.Errorf("agents.defaults.network_retry_max must be non-negative")
	}
	if err := r.Agents.Defaults.Browser.Validate(); err != nil {
		return err
	}
	if v := r.Agents.Defaults.StreamIdleTimeoutSeconds; v != nil && *v < 0 {
		return fmt.Errorf("agents.defaults.stream_idle_timeout_seconds must be non-negative")
	}
	if err := validateSandboxConfig(r); err != nil {
		return err
	}
	if err := validateMCPToolApprovalModes(r); err != nil {
		return err
	}
	if err := validateTokenEstimate(r.Agents.Defaults.TokenEstimate); err != nil {
		return err
	}
	if err := validateLSPSection(r); err != nil {
		return err
	}
	if err := ValidateHooksSettings(r.Hooks); err != nil {
		return err
	}
	if err := ValidateCronSection(r.Cron); err != nil {
		return err
	}
	// The settings page's goal-evaluator row is global, so it has no per-agent
	// entry to be validated with: this one call is its whole verdict, and it
	// sits here rather than in validatePrimaryAgents because that function
	// returns early for an install with no definitions at all — the shape a
	// fresh install has, and the one this row must still be checked on
	// (plan 299). The reference resolves against the global model table: the
	// row is the same for every primary agent.
	if err := ValidateGoalEvaluatorModel(r.Agents.GoalEvaluator, func(ref string) bool {
		_, ok := ResolveModelRef(r, "main", ref)
		return ok
	}); err != nil {
		return err
	}
	// The exit-plan approval's reviewer row is judged exactly the same way, for
	// the same reasons: global, system-dispatched, and checked here so a fresh
	// install with no definitions is still covered (plan 313).
	if err := ValidatePlanReviewerModel(r.Agents.PlanReviewer, func(ref string) bool {
		_, ok := ResolveModelRef(r, "main", ref)
		return ok
	}); err != nil {
		return err
	}
	// The idle composer's next-step suggestion row is judged the same way: one
	// global row, system-dispatched, checked against the same model table
	// (plan 453).
	if err := ValidatePromptSuggestionModel(r.Agents.PromptSuggestion, func(ref string) bool {
		_, ok := ResolveModelRef(r, "main", ref)
		return ok
	}); err != nil {
		return err
	}
	// The per-type model rows are global for the same reason, and resolve
	// against the same table: one verdict for the whole section (plan 315).
	if err := ValidateSubagentModels(r.Agents.SubagentModels, func(ref string) bool {
		_, ok := ResolveModelRef(r, "main", ref)
		return ok
	}); err != nil {
		return err
	}
	if err := validatePrimaryAgents(r); err != nil {
		return err
	}
	// The subagent role's own definitions (P3): judged after the primary ones,
	// which own the id pattern and the per-agent subagent entries.
	if err := validateDefinitionRoles(r); err != nil {
		return err
	}
	return nil
}

// ValidateCronSection checks the install's scheduled-task settings. It is the
// one verdict behind every write path — startup, configuration application,
// the YAML editor,
// and the structured settings endpoint — so an out-of-range retention is
// rejected wherever it comes from.
func ValidateCronSection(c CronSection) error {
	if c.RetentionDays == nil {
		return nil
	}
	if *c.RetentionDays < MinCronRetentionDays || *c.RetentionDays > MaxCronRetentionDays {
		return fmt.Errorf("cron.retention_days must be between %d and %d", MinCronRetentionDays, MaxCronRetentionDays)
	}
	return nil
}

// expandRootEnvReferences replaces every ${NAME} reference the configuration
// carries with the value lookup reports. Root.LLMModels is skipped: a model
// row's key is the plaintext the model table holds, and no environment
// variable supplies a model's key any more (owner 2026-11-07, plans 262, 268).
func expandRootEnvReferences(r *Root, lookup func(string) (string, bool)) {
	if r == nil {
		return
	}
	v := reflect.ValueOf(r).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		if t.Field(i).Name == "LLMModels" {
			continue
		}
		expandStringEnvReferences(v.Field(i), lookup)
	}
}

func expandStringEnvReferences(v reflect.Value, lookup func(string) (string, bool)) {
	if !v.IsValid() {
		return
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return
		}
		expandStringEnvReferences(v.Elem(), lookup)
		return
	}
	switch v.Kind() {
	case reflect.String:
		if v.CanSet() {
			v.SetString(expandBracedEnvReferences(v.String(), lookup))
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			expandStringEnvReferences(v.Field(i), lookup)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			expandStringEnvReferences(v.Index(i), lookup)
		}
	case reflect.Map:
		expandMapStringEnvReferences(v, lookup)
	}
}

func expandMapStringEnvReferences(v reflect.Value, lookup func(string) (string, bool)) {
	if v.IsNil() {
		return
	}
	for _, key := range v.MapKeys() {
		value := v.MapIndex(key)
		if value.Kind() == reflect.String {
			v.SetMapIndex(key, reflect.ValueOf(expandBracedEnvReferences(value.String(), lookup)))
			continue
		}
		if value.Kind() == reflect.Pointer && value.IsNil() {
			continue
		}
		if value.Kind() == reflect.Pointer || value.Kind() == reflect.Struct ||
			value.Kind() == reflect.Slice || value.Kind() == reflect.Array || value.Kind() == reflect.Map {
			next := reflect.New(value.Type()).Elem()
			next.Set(value)
			expandStringEnvReferences(next, lookup)
			v.SetMapIndex(key, next)
		}
	}
}

func expandBracedEnvReferences(s string, lookup func(string) (string, bool)) string {
	return envReferencePattern.ReplaceAllStringFunc(s, func(match string) string {
		if !isSingleEnvReference(match) {
			return match
		}
		name := strings.TrimSuffix(strings.TrimPrefix(match, "${"), "}")
		if lookup == nil {
			return ""
		}
		v, ok := lookup(name)
		if !ok {
			return ""
		}
		return v
	})
}

func Save(path string, r Root) error {
	normalize(&r)
	applyPersistedDefaults(&r)
	if err := validatePrimaryAgents(&r); err != nil {
		return err
	}

	// Save rewrites a whole file, runtime sections included, so the copy it
	// restores secrets from is the whole file too (LoadLegacyFileSections):
	// reading only the supported keys here would clear the very references
	// this write is supposed to preserve.
	if persisted, err := LoadLegacyFileSections(path); err == nil {
		restorePersistedSecrets(&r, persisted)
	}

	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".json" {
		b, _ := json.MarshalIndent(r, "", "  ")
		return writeFileAtomic(path, b, 0o600)
	}

	b, err := marshalConfigYAML(r)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b, 0o600)
}

// marshalConfigYAML writes the configuration document Save persists, with the
// two-space indentation forebrain.yaml has always had. It is a property of this
// file, not of the encoder default: the file is hand-edited, and a write that
// reindented every section would be a layout change its owner did not ask for.
// SetGatewayToken keeps its own encoder for the same reason.
func marshalConfigYAML(value any) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// restorePersistedSecrets keeps the persisted form of every secret in a
// configuration about to be written: the value the file already holds (a
// ${ENV_NAME} reference, or now a plaintext one) survives the write, and a
// field the file does not carry is cleared rather than written with an
// expanded runtime value.
func restorePersistedSecrets(dst *Root, src Root) {
	if dst == nil {
		return
	}
	restoreSecretValues(reflect.ValueOf(dst).Elem(), reflect.ValueOf(src))
}

func restoreSecretValues(dst, src reflect.Value) {
	if !dst.IsValid() || !src.IsValid() || dst.Type() != src.Type() {
		return
	}
	switch dst.Kind() {
	case reflect.Struct:
		for i := 0; i < dst.NumField(); i++ {
			field := dst.Type().Field(i)
			if field.PkgPath != "" {
				continue
			}
			dstField, srcField := dst.Field(i), src.Field(i)
			name := strings.Split(field.Tag.Get("yaml"), ",")[0]
			if isSecretLikeConfigKey(name) && dstField.Kind() == reflect.String {
				// Skip restore if dst is already a safe-to-persist env reference.
				// This preserves the authoritative value after reorders/mutations.
				dstStr := dstField.String()
				if dstStr != "" && isSingleEnvReference(dstStr) {
					continue
				}
				dstField.Set(srcField)
				continue
			}
			restoreSecretValues(dstField, srcField)
		}
	case reflect.Ptr:
		if src.IsNil() {
			if containsSecretConfigField(dst.Type().Elem()) {
				dst.SetZero()
			}
			return
		}
		if !dst.IsNil() {
			restoreSecretValues(dst.Elem(), src.Elem())
		}
	case reflect.Slice:
		// For slices with secret-bearing structs, match by identity when possible
		// so reorders preserve the correct secret for each logical entry.
		if dst.Len() > 0 && src.Len() > 0 && containsSecretConfigField(dst.Type().Elem()) {
			restoreSliceSecretsWithIdentity(dst, src)
		} else {
			for i := 0; i < dst.Len(); i++ {
				var srcItem reflect.Value
				if i < src.Len() {
					srcItem = src.Index(i)
				} else {
					srcItem = reflect.Zero(dst.Index(i).Type())
				}
				restoreSecretValues(dst.Index(i), srcItem)
			}
		}
	case reflect.Map:
		for _, key := range dst.MapKeys() {
			dstItem := dst.MapIndex(key)
			srcItem := src.MapIndex(key)
			if !srcItem.IsValid() {
				srcItem = reflect.Zero(dstItem.Type())
			}
			copy := reflect.New(dstItem.Type()).Elem()
			copy.Set(dstItem)
			restoreSecretValues(copy, srcItem)
			dst.SetMapIndex(key, copy)
		}
	}
}

// restoreSliceSecretsWithIdentity matches dst slice elements to src by
// structural identity (equal non-secret fields), falling back to the element in
// the same position only when the two name the same secret owner. This prevents
// secret swaps when a credential-bearing list is reordered, stops an entry that
// landed in another entry's slot from being handed that entry's key, keeps a
// login-backed entry keyless once a write cleared it, and drops a reference the
// configuration itself attributes to another provider.
func restoreSliceSecretsWithIdentity(dst, src reflect.Value) {
	for i := 0; i < dst.Len(); i++ {
		dstItem := dst.Index(i)
		// Try to find a src element with matching non-secret identity
		srcItem := findMatchingSourceItem(dstItem, src)
		if !srcItem.IsValid() && i < src.Len() && sameSecretOwner(dstItem, src.Index(i)) {
			// Fall back to positional only for the same credential owner
			srcItem = src.Index(i)
		}
		if keyClearedByWrite(dstItem) || foreignProviderKey(dstItem, srcItem, src) {
			// The key must go: either the write path removed it on purpose, or
			// it names another provider's key. restoreSecretValues leaves a
			// value that is already a ${ENV} reference in place, which is
			// right for a key the user keeps and wrong for one that must go,
			// so the field is emptied here rather than left to the restore.
			clearProviderAPIKey(dstItem)
			srcItem = reflect.Zero(dstItem.Type())
		}
		if !srcItem.IsValid() {
			srcItem = reflect.Zero(dstItem.Type())
		}
		restoreSecretValues(dstItem, srcItem)
	}
}

// sameSecretOwner reports whether the positional pair names the same credential
// owner, so restoring a secret between them cannot hand one provider's key to
// another. The provider name is the owner: an entry whose model or base_url
// changed in place still owns the key it had, while a provider inserted at (or
// shifted into) a slot that used to hold a different provider owns nothing there
// and must start without a key. Elements of any other type have no owner this
// function can name, so they are never paired positionally.
func sameSecretOwner(dst, src reflect.Value) bool {
	d, ok := providerEntryOf(dst)
	if !ok {
		return false
	}
	s, ok := providerEntryOf(src)
	if !ok {
		return false
	}
	dp, sp := strings.TrimSpace(d.Provider), strings.TrimSpace(s.Provider)
	return dp != "" && sp != "" && strings.EqualFold(dp, sp)
}

// providerEntryOf reads a slice element as an AgentLLMProviderConfig and
// reports false for every other element type: the secret-bearing slices this
// package restores are not all provider lists, and only a provider entry has an
// owner or a key that can be attributed.
func providerEntryOf(v reflect.Value) (AgentLLMProviderConfig, bool) {
	if !v.IsValid() || !v.CanInterface() {
		return AgentLLMProviderConfig{}, false
	}
	c, ok := v.Interface().(AgentLLMProviderConfig)
	return c, ok
}

// clearProviderAPIKey empties the entry's api_key so a key the write path
// dropped stays dropped.
func clearProviderAPIKey(v reflect.Value) {
	f := v.FieldByName("APIKey")
	if f.IsValid() && f.CanSet() && f.Kind() == reflect.String {
		f.SetString("")
	}
}

// keyClearedByWrite reports whether the entry's key was removed on purpose by
// the write that produced this configuration — /connect configuring the
// provider from a login. An empty api_key alone cannot say that: it is also
// what an entry looks like when its ${ENV} reference on disk resolved to
// nothing, and that reference must survive the save.
func keyClearedByWrite(v reflect.Value) bool {
	c, ok := providerEntryOf(v)
	return ok && c.APIKeyCleared
}

// providerKeyEnvName is the variable name a ${ENV} reference names when it
// belongs to a provider: UPPERCASE(provider) with dashes as underscores, then
// _API_KEY. A model's key is plaintext in the model table (plans 262, 268), so
// this spelling only has to recognize the references a file-era configuration
// still carries.
func providerKeyEnvName(provider string) string {
	p := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(provider)), "-", "_")
	return p + "_API_KEY"
}

// foreignProviderKey reports whether the key this save would write for a
// login-backed entry is a ${ENV} reference another provider in the same list
// declares as its own: that provider's row carries the same reference, and the
// name is the variable the write path gives that provider. Such a reference is
// a secret lent across providers — how /connect used to hand a displaced
// provider's key to a new entry — and a login-backed entry must never keep one,
// because for OpenCode a configured key outranks the login file in the client's
// resolution order, which is what produced the 401. Nothing else is touched: a
// custom name, a token two providers share under a name neither owns, and a
// reference nobody claims all stay, so the check removes only what the
// configuration itself attributes to another provider.
func foreignProviderKey(dstItem, srcItem, src reflect.Value) bool {
	dst, ok := providerEntryOf(dstItem)
	if !ok || !CredentialsBackedProvider(dst.Provider) {
		return false
	}
	srcEntry, ok := providerEntryOf(srcItem)
	if !ok {
		return false
	}
	ref := strings.TrimSpace(srcEntry.APIKey)
	name := envNameOfReference(ref)
	if name == "" || name == providerKeyEnvName(dst.Provider) {
		return false
	}
	for j := 0; j < src.Len(); j++ {
		other, ok := providerEntryOf(src.Index(j))
		if !ok || strings.EqualFold(strings.TrimSpace(other.Provider), strings.TrimSpace(dst.Provider)) {
			continue
		}
		if strings.TrimSpace(other.APIKey) == ref && providerKeyEnvName(other.Provider) == name {
			return true
		}
	}
	return false
}

// envNameOfReference returns the variable a ${NAME} reference names, or "" for
// anything else.
func envNameOfReference(ref string) string {
	if !isSingleEnvReference(ref) {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(ref), "${"), "}")
}

// findMatchingSourceItem searches src slice for an element whose non-secret
// fields match dstItem. Returns invalid reflect.Value if no match.
func findMatchingSourceItem(dstItem, src reflect.Value) reflect.Value {
	if dstItem.Kind() != reflect.Struct && (dstItem.Kind() != reflect.Ptr || dstItem.Elem().Kind() != reflect.Struct) {
		return reflect.Value{}
	}
	dstElem := dstItem
	if dstItem.Kind() == reflect.Ptr {
		if dstItem.IsNil() {
			return reflect.Value{}
		}
		dstElem = dstItem.Elem()
	}
	for i := 0; i < src.Len(); i++ {
		srcItem := src.Index(i)
		srcElem := srcItem
		if srcItem.Kind() == reflect.Ptr {
			if srcItem.IsNil() {
				continue
			}
			srcElem = srcItem.Elem()
		}
		if structIdentityMatches(dstElem, srcElem) {
			return srcItem
		}
	}
	return reflect.Value{}
}

// structIdentityMatches returns true if dst and src have equal non-secret
// string fields. Used to match reordered AgentLLMProviderConfig entries.
func structIdentityMatches(dst, src reflect.Value) bool {
	if dst.Kind() != reflect.Struct || src.Kind() != reflect.Struct {
		return false
	}
	if dst.Type() != src.Type() {
		return false
	}
	matchCount := 0
	for i := 0; i < dst.NumField(); i++ {
		field := dst.Type().Field(i)
		if field.PkgPath != "" {
			continue
		}
		name := strings.Split(field.Tag.Get("yaml"), ",")[0]
		// Skip secret fields and non-string fields
		if isSecretLikeConfigKey(name) || field.Type.Kind() != reflect.String {
			continue
		}
		dstVal := dst.Field(i).String()
		srcVal := src.Field(i).String()
		dstTrim := strings.TrimSpace(dstVal)
		srcTrim := strings.TrimSpace(srcVal)
		// Both empty: no signal
		if dstTrim == "" && srcTrim == "" {
			continue
		}
		// Mismatch: not the same entry
		if !strings.EqualFold(dstTrim, srcTrim) {
			return false
		}
		matchCount++
	}
	// Require at least one non-secret field match to avoid false positives
	return matchCount > 0
}

func containsSecretConfigField(t reflect.Type) bool {
	for t.Kind() == reflect.Ptr || t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return false
	}
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.PkgPath != "" {
			continue
		}
		name := strings.Split(field.Tag.Get("yaml"), ",")[0]
		if isSecretLikeConfigKey(name) || containsSecretConfigField(field.Type) {
			return true
		}
	}
	return false
}

// clampPercent holds a configured percent inside [lo, hi]. Unset (0) stays 0 so
// the runtime can select its own default; any other value is clamped instead of
// rejected, which is what these settings promise ("above 90 is stored as 90").
func clampPercent(p, lo, hi int) int {
	if p <= 0 {
		return 0
	}
	return min(max(p, lo), hi)
}

func normalize(r *Root) {
	r.Compact.Prompt = strings.TrimSpace(r.Compact.Prompt)
	// The stored percent is what the runtime will read back, so it is held to
	// the range the setting accepts rather than rejected: "above 90 is stored as
	// 90" is the rule, not a load failure (plan 204 §0.3).
	r.Compact.AutoCompactPercent = clampPercent(r.Compact.AutoCompactPercent, MinAutoCompactPercent, MaxAutoCompactPercent)
	// Same rule for the warning's share of the window.
	r.Agents.Defaults.ContextInject.WarnRemainingPercent = clampPercent(
		r.Agents.Defaults.ContextInject.WarnRemainingPercent, MinWarnRemainingPercent, MaxWarnRemainingPercent)
	if r.Gateway.HTTPAddr == "" {
		r.Gateway.HTTPAddr = "127.0.0.1:6060"
	}
	if r.Agents.Definitions == nil {
		r.Agents.Definitions = map[string]AgentDefinition{}
	}
	if _, ok := r.Agents.Definitions["main"]; !ok {
		r.Agents.Definitions["main"] = AgentDefinition{}
	}
	// A default_model written before the model table existed is a
	// "provider/model" label. One a row still carries stays (it keeps naming
	// that row); one nothing resolves to is an unset choice — the agent
	// follows main's default — so an install whose lists are gone still boots
	// with no migration (owner 2026-11-16: a legacy label means unset, plan
	// 315).
	clearUnresolvedDefaultModelLabels(r)
	// A public built-in's entry is a model-and-level pin now (P5): the prompt
	// rewrite and the switch it once carried are retired settings, dropped
	// here unconditionally — a stored prompt the user wrote too, which is the
	// difference from the label rule above, where only a value nothing
	// resolves to is cleared (owner 2026-11-19). The retirement is in-memory,
	// so a stored row loses nothing until the next write of its section.
	stripRetiredBuiltinEntryFields(r)
	NormalizeMCPServers(r.Agents.Defaults.MCPServers)
	for k := range r.Agents.Definitions {
		d := r.Agents.Definitions[k]
		NormalizeMCPServers(d.MCPServers)
		r.Agents.Definitions[k] = d
	}
	normalizeSandboxConfig(r)
	normalizeLSPSection(&r.LSP)
}

// stripRetiredBuiltinEntryFields drops the two fields a public built-in's
// entry no longer carries (P5): the system prompt rewrite and the switch.
// Normalize is in-memory, so nothing stored is destroyed; the next write of
// the agents section persists the stripped shape. A system type's entry never
// had either to begin with — the loader refuses those entries whole.
func stripRetiredBuiltinEntryFields(r *Root) {
	if r == nil || len(r.Agents.Definitions) == 0 {
		return
	}
	for id, def := range r.Agents.Definitions {
		changed := false
		for i, entry := range def.Subagents {
			if !IsBuiltInSubagentDefinition(entry.Name) {
				continue
			}
			if strings.TrimSpace(entry.SystemPrompt) == "" && entry.Enabled == nil {
				continue
			}
			entry.SystemPrompt = ""
			entry.Enabled = nil
			def.Subagents[i] = entry
			changed = true
		}
		if changed {
			r.Agents.Definitions[id] = def
		}
	}
}

// clearUnresolvedDefaultModelLabels clears the default_model of every agent
// whose stored reference is a legacy label the install no longer carries. Only
// a value with a slash can be one; a row id is left alone even when the row is
// gone, because the runtime skips a dangling id rather than refusing to start.
func clearUnresolvedDefaultModelLabels(r *Root) {
	if r == nil || len(r.Agents.Definitions) == 0 {
		return
	}
	viewBuilt := false
	var view []AgentLLMProviderConfig
	for id, def := range r.Agents.Definitions {
		ref := strings.TrimSpace(def.DefaultModel)
		if !strings.Contains(ref, "/") {
			continue
		}
		if !viewBuilt {
			view = ConfiguredLLMs(r)
			viewBuilt = true
		}
		if _, ok := resolveModelRef(r, view, id, ref); ok {
			continue
		}
		def.DefaultModel = ""
		r.Agents.Definitions[id] = def
	}
}

// validateMCPToolApprovalModes validates every MCP server list the
// configuration holds: the shared one and each primary agent's own. The source
// named in the message is the section a reader can find in forebrain.yaml, so
// an entry that is wrong in an agent's list does not send them to the shared
// one.
func validateMCPToolApprovalModes(r *Root) error {
	if r == nil {
		return nil
	}
	if err := ValidateMCPServers("agents.defaults.mcp_servers", r.Agents.Defaults.MCPServers); err != nil {
		return err
	}
	for _, id := range sortedDefinitionIDs(r.Agents.Definitions) {
		def := r.Agents.Definitions[id]
		if err := ValidateMCPServers("agents.definitions."+id+".mcp_servers", def.MCPServers); err != nil {
			return err
		}
	}
	return nil
}

// sortedDefinitionIDs lists the agent definition keys in ascending order, so a
// validation error names the same agent on every load rather than whichever
// one a map iteration happened to reach first.
func sortedDefinitionIDs(defs map[string]AgentDefinition) []string {
	ids := make([]string, 0, len(defs))
	for id := range defs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// validateTokenEstimate checks the agents.defaults.token_estimate section: the
// hubs are known, and every override names a model and exactly one of a
// built-in tokenizer id or a local path.
func validateTokenEstimate(c TokenEstimateConfig) error {
	for _, hub := range c.Hubs {
		switch strings.ToLower(strings.TrimSpace(hub)) {
		case "huggingface", "modelscope":
		default:
			return fmt.Errorf("agents.defaults.token_estimate.hubs: unknown hub %q (want huggingface or modelscope)", hub)
		}
	}
	for i, override := range c.Tokenizers {
		if strings.TrimSpace(override.Model) == "" {
			return fmt.Errorf("agents.defaults.token_estimate.tokenizers[%d]: model is required", i)
		}
		hasTokenizer := strings.TrimSpace(override.Tokenizer) != ""
		hasPath := strings.TrimSpace(override.Path) != ""
		if hasTokenizer == hasPath {
			return fmt.Errorf("agents.defaults.token_estimate.tokenizers[%d] (%s): exactly one of tokenizer or path must be set", i, override.Model)
		}
		// One process serves several projects (the gateway), so a relative
		// path would resolve against whatever its working directory is.
		if hasPath && !filepath.IsAbs(strings.TrimSpace(override.Path)) {
			return fmt.Errorf("agents.defaults.token_estimate.tokenizers[%d] (%s): path must be absolute", i, override.Model)
		}
	}
	return nil
}

func intPtr(v int) *int { return &v }

// NormalizeMCPServers canonicalizes approval-mode strings in place. It runs on
// every MCP server list regardless of source — the global file and project
// files share one shape, so they share one normalization.
func NormalizeMCPServers(servers []MCPServerConfig) {
	for i := range servers {
		server := &servers[i]
		server.DefaultToolsApprovalMode = MCPToolApprovalMode(strings.ToLower(strings.TrimSpace(string(server.DefaultToolsApprovalMode))))
		for name, tool := range server.Tools {
			tool.ApprovalMode = MCPToolApprovalMode(strings.ToLower(strings.TrimSpace(string(tool.ApprovalMode))))
			server.Tools[name] = tool
		}
	}
}

// ValidateMCPServers checks one MCP server list and reports the first problem
// with source naming the list it came from ("agents.defaults.mcp_servers" or
// "agents.definitions.<id>.mcp_servers" for the shared and per-agent lists in
// forebrain.yaml, the project file path for a project one) so the message
// points the user at the section they need to fix.
func ValidateMCPServers(source string, servers []MCPServerConfig) error {
	for i, server := range servers {
		if !server.DefaultToolsApprovalMode.Valid() {
			return fmt.Errorf("%s[%d].default_tools_approval_mode must be auto, prompt, writes, or approve", source, i)
		}
		if err := ValidateMCPTimeout(server.StartupTimeout); err != nil {
			return fmt.Errorf("%s[%d].startup_timeout %w", source, i, err)
		}
		if err := ValidateMCPTimeout(server.RequestTimeout); err != nil {
			return fmt.Errorf("%s[%d].request_timeout %w", source, i, err)
		}
		// A server that is both switched off and required is a contradiction:
		// nothing can start it, so any run that cannot do without it can never
		// succeed. Rejecting it here says so once, at the file, instead of
		// failing the first unattended run that needed it.
		if !ServerEnabled(server) && server.Required {
			return fmt.Errorf("%s[%d].required is true while enabled is false; a required server must be enabled", source, i)
		}
		for name, tool := range server.Tools {
			if !tool.ApprovalMode.Valid() {
				return fmt.Errorf("%s[%d].tools.%s.approval_mode must be auto, prompt, writes, or approve", source, i, name)
			}
		}
	}
	return nil
}

func applyPersistedDefaults(r *Root) {
	if r == nil {
		return
	}
	f := false

	r.Gateway.HTTPAddr = strings.TrimSpace(r.Gateway.HTTPAddr)

	if r.Agents.Defaults.ContextInject.WarnRemainingPercent <= 0 {
		r.Agents.Defaults.ContextInject.WarnRemainingPercent = DefaultWarnRemainingPercent
	}
	if r.Compact.AutoCompactPercent <= 0 {
		r.Compact.AutoCompactPercent = DefaultAutoCompactPercent
	}

	if r.Agents.Defaults.Guardrails.Input.MaxRunes <= 0 {
		r.Agents.Defaults.Guardrails.Input.MaxRunes = DefaultGuardrailsMaxRunes
	}
	if r.Agents.Defaults.EnableSubagent == nil {
		// Subagent tools (subagent_run, subagent_fanout, etc.) are opt-in:
		// they must be enabled explicitly via agents.defaults.enable_subagent.
		r.Agents.Defaults.EnableSubagent = &f
	}

	materializeOptionalDefaults(r)
}

// materializeOptionalDefaults writes the resolved value of every optional
// setting back into the configuration about to be persisted, so forebrain.yaml
// documents the settings that exist and the values actually in force instead of
// an opaque `features: {}`.
//
// Every value is read back through the same accessor the runtime consults, so
// the persisted default cannot drift from the running default: changing one
// changes both. Save is the only caller — a loaded configuration keeps nil
// meaning "unset" in memory.
func materializeOptionalDefaults(r *Root) {
	features := r.EffectiveFeatures()
	r.Features.Memories = BoolPtr(features.Memories)
	r.Features.LSP = BoolPtr(features.LSP)
	r.Features.PromptSuggestions = BoolPtr(features.PromptSuggestions)
	r.Features.CopyOnSelect = BoolPtr(features.CopyOnSelect)

	lsp := r.EffectiveLSP()
	r.LSP.Recommendations = BoolPtr(lsp.Recommendations)
	r.LSP.Diagnostics.AfterEdit = BoolPtr(lsp.AfterEdit)
	r.LSP.Diagnostics.LateDelivery = BoolPtr(lsp.LateDelivery)
	waitMS := int(lsp.Wait / time.Millisecond)
	r.LSP.Diagnostics.WaitMS = &waitMS

	memories := r.EffectiveMemories()
	r.Memories.MaxRawMemoriesForConsolidation = intPtr(memories.MaxRawMemoriesForConsolidation)
	r.Memories.MaxUnusedDays = intPtr(memories.MaxUnusedDays)
	r.Memories.MaxRolloutAgeDays = intPtr(memories.MaxRolloutAgeDays)
	r.Memories.MaxRolloutsPerStartup = intPtr(memories.MaxRolloutsPerStartup)
	r.Memories.MinRolloutIdleHours = intPtr(memories.MinRolloutIdleHours)

	r.SandboxWorkspaceWrite.NetworkAccess = BoolPtr(r.SandboxWorkspaceWrite.EffectiveNetworkAccess())
	r.SandboxWorkspaceWrite.NetworkLoopback = BoolPtr(r.SandboxWorkspaceWrite.EffectiveNetworkLoopback())
}

func IsEffectivePrimaryAgent(id string, def AgentDefinition) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "main" {
		return true
	}
	if IsBuiltInSubagentDefinition(id) {
		return false
	}
	return def.Primary
}

func IsBuiltInSubagentDefinition(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	_, ok := builtInSubagentDefinitionNames[id]
	return ok
}

// IsReservedDefinitionID reports whether id names a subagent type the runtime
// already owns: the four public built-ins the model may dispatch and the two
// the system dispatches itself. Both roles refuse to be created under one of
// these keys — a definitions entry under them is a built-in's shell rather than
// a definition a person wrote (P3 ruling #8) — so every write path that creates
// a definition asks this one function.
//
// The loader does not refuse them: definitions.explore is a live shell key an
// install may already carry (its default_model is the built-in type's
// install-wide model choice), and refusing it at load would unload that install.
func IsReservedDefinitionID(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	return IsBuiltInSubagentDefinition(id) || slices.Contains(builtInSystemSubagentNames, id)
}

// definitionCarriesSubagentBody reports whether a definition carries any field
// of the subagent role. It is what separates a subagent definition from the two
// shapes that must stay inert: a bare `{primary: false}` (an agent that never
// chose a role) and a built-in key's shell (description and default_model
// only). The description is deliberately not one of these fields — both roles
// carry it.
func definitionCarriesSubagentBody(def AgentDefinition) bool {
	return strings.TrimSpace(def.Model) != "" ||
		strings.TrimSpace(def.ReasoningEffort) != "" ||
		strings.TrimSpace(def.SystemPrompt) != "" ||
		strings.TrimSpace(def.Tools) != "" ||
		len(def.AllowedTools) > 0
}

// validateDefinitionRoles judges the definitions validatePrimaryAgents does not
// claim: the ones playing the subagent role (P3 ruling #16). A primary-role
// definition keeps today's rules untouched, subagent-only fields included — they
// are ignored there, not refused (ruling #17's refusals belong to the write
// paths, which know a role is being chosen).
//
// A subagent-role definition is validated only when it carries the subagent
// body: a bare `{primary: false}` and a built-in key's shell keep loading
// exactly as they did before, which is what makes this change invisible to the
// configurations already stored (the loader must never refuse a configuration it
// accepted). When it does carry the body, its body is held to the same rules a
// custom subagent entry gets, minus the description.
//
// The definition id itself is not judged here: validatePrimaryAgents already
// holds every key of agents.definitions to primaryAgentIDPattern, and the two
// roles have no second rule (owner 2026-11-22: a subagent definition's name
// follows the primary's).
func validateDefinitionRoles(r *Root) error {
	if r == nil || r.Agents.Definitions == nil {
		return nil
	}
	for _, id := range sortedDefinitionIDs(r.Agents.Definitions) {
		def := r.Agents.Definitions[id]
		if IsEffectivePrimaryAgent(id, def) || !definitionCarriesSubagentBody(def) {
			continue
		}
		where := fmt.Sprintf("agents.definitions.%s", id)
		// The body the two rules below judge. The description is not part of it
		// (both roles carry one, and neither has to), and neither Name nor
		// Enabled is judged here.
		entry := SubagentConfig{
			SystemPrompt:    def.SystemPrompt,
			Model:           def.Model,
			ReasoningEffort: def.ReasoningEffort,
			Tools:           def.Tools,
			AllowedTools:    def.AllowedTools,
		}
		if err := validateCustomSubagentBody(where, entry); err != nil {
			return err
		}
		if err := validateSubagentModel(where, where+": thinking level requires a model.", entry, func(ref string) bool {
			// The same resolution every other model reference gets: a row of the
			// install-wide table, or a legacy label one of them carries.
			_, ok := ResolveModelRef(r, id, ref)
			return ok
		}); err != nil {
			return err
		}
	}
	return nil
}

func validatePrimaryAgents(r *Root) error {
	if r == nil || r.Agents.Definitions == nil {
		return nil
	}
	for id, def := range r.Agents.Definitions {
		if !primaryAgentIDPattern.MatchString(id) {
			return fmt.Errorf("agents.definitions.%s: invalid agent id", id)
		}
		// A default_model is a global model-table row id (plan 315): the
		// runtime skips one naming no row (the model page may delete it), so a
		// stale id cannot keep the install from starting (plan 260). A legacy
		// "provider/model" label nothing resolves to has already been cleared
		// by normalize, which is what makes an old install boot unchanged.
		if err := ValidateAgentSubagents(id, def, builtInPublicSubagentNames, builtInSystemSubagentNames, SubagentDefinitionNames(r.Agents.Definitions), func(ref string) bool {
			// The same resolution a default_model reference gets: a row id this
			// install carries (plan 262), or a legacy label. A label keeps its
			// own rule inside the check, so a dangling one still loads.
			_, ok := ResolveModelRef(r, id, ref)
			return ok
		}); err != nil {
			return err
		}
	}
	return nil
}

// ParseRootYAML reads a configuration from YAML text the way a file is read:
// same unmarshal, same normalisation, same validation. An editor that submits
// text therefore gets the same verdict the loader would give the file, before
// anything is written to disk.
func ParseRootYAML(b []byte) (Root, error) {
	var r Root
	if err := yaml.Unmarshal(b, &r); err != nil {
		return Root{}, err
	}
	normalize(&r)
	if err := validateLoadedRoot(&r); err != nil {
		return Root{}, err
	}
	return r, nil
}

// ValidPrimaryAgentID reports whether id is a legal tenant key: the one id rule
// agents.definitions keys follow, primary and subagent role alike.
func ValidPrimaryAgentID(id string) bool {
	return primaryAgentIDPattern.MatchString(id)
}

// ValidateAgentRoot runs the loader's validation on a root that is about to
// be written, so a configuration the CLI would reject never reaches disk.
func ValidateAgentRoot(r *Root) error {
	return validateLoadedRoot(r)
}
