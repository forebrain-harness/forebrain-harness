package migrate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Report is the full outcome of one import, dry run or real.
type Report struct {
	DryRun bool
	Source Kind
	// SourceRoot is the source directory this run actually read (the picker
	// input, resolved); the report and preview both carry it so
	// "which directory was this" stays answerable after the fact.
	SourceRoot string
	Sessions   []SessionOutcome
	// MessageRows counts mapped rows: inserted rows on a real run, mapped
	// rows on a dry run.
	MessageRows int
	// SourceBytes is the transcript volume of the conversations written (a
	// dry run: that would be written), the base of the database-growth
	// estimate.
	SourceBytes int64
	Memories    []MemoryOutcome
	Skills      []SkillOutcome
	Plans       []PlanOutcome
	MCP         []MCPOutcome
	LSP         []LSPOutcome
	// Projects are the projects the import writes forebrain's own project files
	// into (a dry run: would write).
	Projects []ProjectWrite
	// Notices is everything else the person running the import must know.
	Notices []string
	History HistoryOutcome
	// Consolidation states what the post-import memory pass actually did.
	Consolidation string
	// SkippedCategories names categories the caller excluded with Only.
	SkippedCategories []string
}

// ProjectWrite is a project an import writes forebrain's own project files into
// — the MCP servers and permission rules of the source's project
// configuration — or, in a dry run, would write them into.
type ProjectWrite struct {
	Path string
	// Unloaded says why forebrain will not load the files, empty when it will.
	Unloaded string
	// Notes is what else is particular to this project.
	Notes []string
}

// SessionCounts tallies the session outcomes by status.
func (r *Report) SessionCounts() (migrated, skipped, failed, owned int) {
	for _, outcome := range r.Sessions {
		switch outcome.Status {
		case StatusMigrated:
			migrated++
		case StatusFailed:
			failed++
		case StatusOwned:
			owned++
		case StatusRebound, StatusUpdated:
			// Both are counted separately: rebound is healed-not-skipped,
			// updated is an increment with its own report line, so no bucket
			// double-reports the same rows.
		default:
			skipped++
		}
	}
	return
}

// countUpdated tallies the conversations whose transcripts grew and this run
// (or, on a dry run, would) append to, with the new message rows among them.
func (r *Report) countUpdated() (units, messages int) {
	for _, outcome := range r.Sessions {
		if outcome.Status == StatusUpdated {
			units++
			messages += outcome.Messages
		}
	}
	return
}

// writtenMemoryCount reports how many notes this run actually wrote — the
// only honest trigger for the post-import memory pass. Outcome rows count
// nothing: a rerun that skipped every note must not pay for a consolidation
// pass, and a global-instruction note that was rewritten counts exactly as
// the one note it is.
func (r *Report) writtenMemoryCount() int {
	written := 0
	for _, memory := range r.Memories {
		written += len(memory.Written)
	}
	return written
}

// Plan is the dry-run preview the confirm dialog shows.
type Plan struct {
	Source     Kind
	SourceRoot string
	Sessions   int
	Subagents  int
	// Updated counts conversations already imported whose transcripts grew;
	// UpdatedMessages, the rows a run would append to them.
	Updated         int
	UpdatedMessages int
	// AlreadyHere counts conversations a previous import (or this agent)
	// already has; Refused, the ones that cannot be imported.
	AlreadyHere  int
	Refused      int
	MessageRows  int
	SourceBytes  int64
	DBEstimate   int64
	Memories     int
	Skills       int
	Plans        int
	MCPGlobal    int
	MCPProject   int
	LSPEnabled   int
	LSPWritten   int
	HistoryLines int
	Projects     []ProjectWrite
	Notices      []string
}

// PlanClaude previews a Claude Code import without writing anything. It runs
// the same discovery and parsing the real run uses, so the numbers it shows
// are the numbers a run would produce on the same data.
func PlanClaude(ctx context.Context, opts *Options, progress func(Progress)) (*Plan, *Report, error) {
	runOpts := *opts
	runOpts.DryRun = true
	report, err := RunClaude(ctx, &runOpts, progress)
	if err != nil {
		return nil, nil, err
	}
	return reportToPlan(report), report, nil
}

// estimateDBGrowth sizes the expected database increase from the transcript
// volume: the mapped payload plus SQLite's row and index overhead.
func estimateDBGrowth(sourceBytes int64) int64 {
	return sourceBytes + sourceBytes/4
}

func countMCP(outcomes []MCPOutcome, scope string, native bool) int {
	n := 0
	for _, outcome := range outcomes {
		if outcome.Scope == scope && (outcome.Status == "native") == native {
			n++
		}
	}
	return n
}

// RunSource dispatches an import to its source implementation.
func RunSource(ctx context.Context, source string, opts *Options, progress func(Progress)) (*Report, error) {
	var report *Report
	var err error
	switch Kind(strings.TrimSpace(strings.ToLower(source))) {
	case "", KindClaude:
		report, err = RunClaude(ctx, opts, progress)
	case KindCodex:
		report, err = RunCodex(ctx, opts, progress)
	case KindWorkBuddy:
		report, err = RunWorkBuddy(ctx, opts, progress)
	case KindQoderCN, KindQoder:
		report, err = RunQoder(ctx, Kind(strings.TrimSpace(strings.ToLower(source))), opts, progress)
	case KindZCode:
		report, err = RunZCode(ctx, opts, progress)
	default:
		return nil, fmt.Errorf("unknown migration source %q", source)
	}
	if err != nil || report == nil {
		return report, err
	}
	if opts != nil && !opts.DryRun {
		importWritten := 0
		for _, outcome := range report.Sessions {
			if outcome.Status == StatusMigrated || outcome.Status == StatusUpdated {
				importWritten += outcome.ImagesWritten
			}
		}
		backfillWritten, backfillKept, backfillErr := backfillInlineImages(ctx, opts)
		if backfillErr != nil {
			report.Notices = append(report.Notices, "image backfill incomplete: "+backfillErr.Error())
		}
		if importWritten+backfillWritten > 0 {
			report.Notices = append(report.Notices, fmt.Sprintf("migrated images: externalized %d, kept inline %d", importWritten+backfillWritten, backfillKept))
		}
	}
	return report, nil
}

// PlanSource previews an import from the named source without writing.
func PlanSource(ctx context.Context, source string, opts *Options, progress func(Progress)) (*Plan, *Report, error) {
	switch Kind(strings.TrimSpace(strings.ToLower(source))) {
	case "", KindClaude:
		return PlanClaude(ctx, opts, progress)
	case KindCodex:
		return PlanCodex(ctx, opts, progress)
	case KindWorkBuddy:
		return PlanWorkBuddy(ctx, opts, progress)
	case KindQoderCN, KindQoder:
		return PlanQoder(ctx, Kind(strings.TrimSpace(strings.ToLower(source))), opts, progress)
	case KindZCode:
		return PlanZCode(ctx, opts, progress)
	default:
		return nil, nil, fmt.Errorf("unknown migration source %q", source)
	}
}

// PlanCodex previews a Codex import without writing anything. It runs the
// same discovery and parsing the real run uses, so the numbers it shows are
// the numbers a run would produce on the same data.
func PlanCodex(ctx context.Context, opts *Options, progress func(Progress)) (*Plan, *Report, error) {
	runOpts := *opts
	runOpts.DryRun = true
	report, err := RunCodex(ctx, &runOpts, progress)
	if err != nil {
		return nil, nil, err
	}
	return reportToPlan(report), report, nil
}

// PlanWorkBuddy previews a WorkBuddy import without writing anything. It runs
// the same discovery and parsing the real run uses, so the numbers it shows
// are the numbers a run would produce on the same data.
func PlanWorkBuddy(ctx context.Context, opts *Options, progress func(Progress)) (*Plan, *Report, error) {
	runOpts := *opts
	runOpts.DryRun = true
	report, err := RunWorkBuddy(ctx, &runOpts, progress)
	if err != nil {
		return nil, nil, err
	}
	return reportToPlan(report), report, nil
}

// PlanQoder previews a Qoder import without writing anything. It runs the same
// discovery and parsing the real run uses, so the numbers it shows are the
// numbers a run would produce on the same data.
func PlanQoder(ctx context.Context, kind Kind, opts *Options, progress func(Progress)) (*Plan, *Report, error) {
	runOpts := *opts
	runOpts.DryRun = true
	report, err := RunQoder(ctx, kind, &runOpts, progress)
	if err != nil {
		return nil, nil, err
	}
	return reportToPlan(report), report, nil
}

// PlanZCode previews a ZCode import without writing anything. It runs the
// same discovery and parsing the real run uses, so the numbers it shows are
// the numbers a run would produce on the same data.
func PlanZCode(ctx context.Context, opts *Options, progress func(Progress)) (*Plan, *Report, error) {
	runOpts := *opts
	runOpts.DryRun = true
	report, err := RunZCode(ctx, &runOpts, progress)
	if err != nil {
		return nil, nil, err
	}
	return reportToPlan(report), report, nil
}

// reportToPlan folds a dry-run report into the confirm dialog's preview.
func reportToPlan(report *Report) *Plan {
	plan := &Plan{
		Source:       report.Source,
		SourceRoot:   report.SourceRoot,
		MessageRows:  report.MessageRows,
		SourceBytes:  report.SourceBytes,
		DBEstimate:   estimateDBGrowth(report.SourceBytes),
		MCPGlobal:    countMCP(report.MCP, "global", false),
		MCPProject:   countMCP(report.MCP, "project", false),
		HistoryLines: report.History.SourceLines,
		Projects:     report.Projects,
		Notices:      append([]string(nil), report.Notices...),
	}
	for _, outcome := range report.Sessions {
		switch {
		case outcome.Status == StatusMigrated && outcome.IsChild:
			plan.Subagents++
		case outcome.Status == StatusMigrated:
			plan.Sessions++
		case outcome.Status == StatusUpdated:
			plan.Updated++
			plan.UpdatedMessages += outcome.Messages
		case outcome.Status == StatusRebound:
			// Already here — the run would only rebind it to its project,
			// which is processing, not refusal.
			plan.AlreadyHere++
		case outcome.Status == StatusSkipped:
			plan.AlreadyHere++
		default:
			plan.Refused++
		}
	}
	for _, memory := range report.Memories {
		plan.Memories += len(memory.Written) + len(memory.Skipped)
	}
	for _, skill := range report.Skills {
		if skill.Status == "installed" {
			plan.Skills++
		}
	}
	for _, planOutcome := range report.Plans {
		if planOutcome.Status == "installed" {
			plan.Plans++
		}
	}
	for _, outcome := range report.LSP {
		switch outcome.Status {
		case "enabled":
			plan.LSPEnabled++
		case "written":
			plan.LSPWritten++
		}
	}
	return plan
}

// Text renders the preview the confirm dialog shows: what would be imported,
// where from, and what will not take effect the moment it is written.
func (p *Plan) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "From %s", sourceDisplayName(p.Source))
	if root := strings.TrimSpace(p.SourceRoot); root != "" {
		fmt.Fprintf(&b, " (%s)", root)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "  Conversations: %s, plus %s subagent transcripts %s messages",
		formatCount(int64(p.Sessions)), formatCount(int64(p.Subagents)), formatCount(int64(p.MessageRows)))
	if p.Updated > 0 {
		fmt.Fprintf(&b, " %s to update (%s new messages)",
			formatCount(int64(p.Updated)), formatCount(int64(p.UpdatedMessages)))
	}
	if p.AlreadyHere > 0 {
		fmt.Fprintf(&b, " %s already here", formatCount(int64(p.AlreadyHere)))
	}
	if p.Refused > 0 {
		fmt.Fprintf(&b, " %s cannot be imported", formatCount(int64(p.Refused)))
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "  Memories: %d Skills: %d Plans: %d\n", p.Memories, p.Skills, p.Plans)
	fmt.Fprintf(&b, "  MCP servers: %d global %d in projects\n", p.MCPGlobal, p.MCPProject)
	if p.LSPEnabled > 0 || p.LSPWritten > 0 {
		fmt.Fprintf(&b, "  Language servers: %d enabled %d added\n", p.LSPEnabled, p.LSPWritten)
	}
	// A source with no input history (WorkBuddy) says nothing about it: the
	// preview only names the categories a run would read.
	if p.HistoryLines > 0 {
		fmt.Fprintf(&b, "  Input history: %s lines\n", formatCount(int64(p.HistoryLines)))
	}
	if p.SourceBytes > 0 {
		fmt.Fprintf(&b, "  Database: grows by about %s (%s of transcripts)\n", humanBytes(p.DBEstimate), humanBytes(p.SourceBytes))
	} else {
		b.WriteString("  Database: no new conversations to store\n")
	}
	writeImportNotes(&b, p.Source, true, p.Projects, p.Notices)
	return strings.TrimRight(b.String(), "\n")
}

// writeImportNotes renders what the person running an import must know
// beyond the counts: the projects that get forebrain's own project files — what
// that means is said once, then each project with what is particular to it —
// and every other note.
func writeImportNotes(b *strings.Builder, source Kind, dryRun bool, projects []ProjectWrite, notices []string) {
	if len(projects) > 0 {
		name := sourceDisplayName(source)
		copied := "are copied"
		if dryRun {
			copied = "would be copied"
		}
		// WorkBuddy's project configuration carries MCP servers only: its
		// permission model is per-path sandbox rules with no forebrain
		// counterpart, so the sentence must not promise permission rules.
		what := "MCP servers and permission rules"
		switch source {
		case KindWorkBuddy, KindQoderCN, KindQoder, KindZCode:
			// These sources' project configuration carries MCP servers
			// only: a sentence about permission rules would promise
			// something no file holds.
			what = "MCP servers"
		}
		b.WriteString("\nProject files\n")
		fmt.Fprintf(b, "  %s's %s %s into a .forebrain folder in each project below. "+
			"The copies load in new sessions only, each server asks before it first starts and is authorized on its own "+
			"even when a global one has the same name, and %s keeps reading its originals, so the two will drift apart.\n", name, what, copied, name)
		for _, project := range projects {
			line := "  " + project.Path
			if project.Unloaded != "" {
				line += " — will not load: " + project.Unloaded
			}
			b.WriteString(line + "\n")
			for _, note := range project.Notes {
				b.WriteString("    " + note + "\n")
			}
		}
	}
	seen := map[string]bool{}
	wrote := false
	for _, notice := range notices {
		if seen[notice] {
			continue
		}
		seen[notice] = true
		if !wrote {
			b.WriteString("\nNotes\n")
			wrote = true
		}
		b.WriteString("  " + notice + "\n")
	}
}

func humanBytes(v int64) string {
	const unit = 1024
	if v < unit {
		return fmt.Sprintf("%d B", v)
	}
	amount := float64(v)
	for _, suffix := range []string{"KB", "MB", "GB", "TB"} {
		amount /= unit
		if amount < unit {
			return fmt.Sprintf("%.1f %s", amount, suffix)
		}
	}
	return fmt.Sprintf("%.1f PB", amount/unit)
}

// validate refuses options no import can honor. Both Run entries check here,
// so claude and codex fail the same misconfiguration the same way: an import
// scoped to the current project with no project root would otherwise widen
// claude to everything while codex skips every rollout for having "no working
// directory" — one misconfiguration, two contradictory silent behaviors.
func (opts *Options) validate() error {
	if opts.OnlyProject && strings.TrimSpace(opts.CurrentProjectRoot) == "" {
		return errors.New("current project root is empty: scoping the import to the current project requires a project root")
	}
	return nil
}

// RunClaude imports Claude Code's on-disk history under these options. It
// never fails wholesale: category errors land in the report and the run
// moves on, and every session writes in its own transaction (§6).
func RunClaude(ctx context.Context, opts *Options, progress func(Progress)) (*Report, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	root := claudeRootAt(opts.SourceRoot)
	if root == "" {
		return nil, fmt.Errorf("Claude Code's data directory (~/.claude or $CLAUDE_HOME) was not found")
	}
	progress = withPercentProgress(progress, claudeStageOrder(opts))
	if progress != nil {
		progress(Progress{Stage: "discovering", Detail: root})
	}
	data, err := discoverClaude(root)
	if err != nil {
		return nil, err
	}
	report := &Report{Source: KindClaude, SourceRoot: root, DryRun: opts.DryRun}
	for _, category := range []string{"sessions", "memories", "skills", "plans", "mcp", "lsp", "history"} {
		if !opts.wants(category) {
			report.SkippedCategories = append(report.SkippedCategories, category)
		}
	}

	if opts.wants("sessions") {
		ledger := newUnitLedger(ctx, opts, string(KindClaude))
		sessions, rows, bytes := importSessions(ctx, data, opts, progress, ledger)
		report.Sessions = sessions
		report.MessageRows = rows
		report.SourceBytes = bytes
	}
	if opts.wants("memories") {
		memories, err := importMemories(ctx, data, opts, data.JSONProjectPaths, progress)
		if err != nil {
			report.Memories = memories
			report.Notices = append(report.Notices, "memory import stopped early: "+err.Error())
		} else {
			report.Memories = memories
		}
	}
	if opts.wants("skills") {
		report.Skills = importSkills(data, opts, progress)
	}
	if opts.wants("plans") {
		report.Plans = importPlans(data, opts, progress)
	}
	if opts.wants("mcp") {
		mcpOutcomes, notices, projects, err := importMCP(data, opts, progress)
		report.MCP = mcpOutcomes
		report.Projects = projects
		report.Notices = append(report.Notices, notices...)
		if err != nil {
			report.Notices = append(report.Notices, "MCP import stopped early: "+err.Error())
		}
	}
	if opts.wants("lsp") {
		lspOutcomes, notices, err := importLSP(data, opts, progress)
		report.LSP = lspOutcomes
		report.Notices = append(report.Notices, notices...)
		if err != nil {
			report.Notices = append(report.Notices, "LSP import stopped early: "+err.Error())
		}
	}
	if opts.wants("history") {
		history, err := mergeInputHistory(data, opts, progress)
		report.History = history
		if err != nil {
			report.Notices = append(report.Notices, "input-history merge failed: "+err.Error())
		}
		if history.SourceLines == 0 {
			report.History.SourceLines = data.HistoryLines
		}
	}
	// The global instruction file is a memory-category asset (§4.7): both
	// sources implement the same branch.
	if opts.wants("memories") {
		report.Memories = append(report.Memories, importClaudeGlobalInstructions(data, opts))
		// The consolidation gate sits after every memory-category write,
		// global instructions included, and opens only when something was
		// actually written — a rerun that skipped every note owes no pass.
		if !opts.DryRun {
			if report.writtenMemoryCount() > 0 {
				report.Consolidation = consolidateNow(ctx, opts, progress)
			} else {
				report.Consolidation = "not run — no new notes"
			}
		}
	}
	reportOrphanedMigratedSessions(ctx, opts, report)
	return report, nil
}

// RunCodex imports a Codex home's history under these options. It never
// fails wholesale: category errors land in the report and the run moves on,
// and every session writes in its own transaction (§6).
func RunCodex(ctx context.Context, opts *Options, progress func(Progress)) (*Report, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	root := codexRootAt(opts.SourceRoot)
	if root == "" {
		return nil, fmt.Errorf("Codex's data directory (~/.codex or $CODEX_HOME) was not found")
	}
	progress = withPercentProgress(progress, codexStageOrder(opts))
	if progress != nil {
		progress(Progress{Stage: "discovering", Detail: root})
	}
	data, err := discoverCodex(root)
	if err != nil {
		return nil, err
	}
	report := &Report{Source: KindCodex, SourceRoot: root, DryRun: opts.DryRun}
	for _, category := range []string{"sessions", "memories", "skills", "plans", "mcp", "history"} {
		if !opts.wants(category) {
			report.SkippedCategories = append(report.SkippedCategories, category)
		}
	}
	report.Notices = append(report.Notices, data.Degraded...)

	// Sessions and plans share one parse (§4.10): the plan extraction reads
	// the same parsed sessions the importer wrote. The ledger makes the
	// shared parse incremental too — an unchanged rollout with intact plans
	// is neither parsed again nor re-extracted.
	var parsed map[string]*parsedSession
	var ledger *unitLedger
	if opts.wants("sessions") || opts.wants("plans") {
		units := codexUnits(data, opts)
		if opts.wants("sessions") {
			ledger = newUnitLedger(ctx, opts, string(KindCodex))
			parsed = map[string]*parsedSession{}
			sessions, rows, bytes, captured := importUnitsCapture(ctx, units, parseCodexRollout, opts, progress, parsed, ledger)
			report.Sessions = sessions
			report.MessageRows = rows
			report.SourceBytes = bytes
			parsed = captured
		} else {
			parsed = map[string]*parsedSession{}
			for _, unit := range units {
				if p, err := parseCodexRollout(ctx, unit.Path, strings.TrimPrefix(unit.TargetID, "cli-"), nil); err == nil {
					unit.applyDefaults(p)
					parsed[unit.TargetID] = p
				}
			}
		}
	}
	if opts.wants("memories") {
		memories, err := importCodexMemories(ctx, data, opts, progress)
		if err != nil {
			report.Memories = memories
			report.Notices = append(report.Notices, "memory import stopped early: "+err.Error())
		} else {
			report.Memories = memories
		}
		report.Memories = append(report.Memories, importCodexGlobalInstructions(data, opts))
		if !opts.DryRun {
			// Same gate as the Claude side, and for the same reason: only
			// notes this run actually wrote owe a consolidation pass.
			if report.writtenMemoryCount() > 0 {
				report.Consolidation = consolidateNow(ctx, opts, progress)
			} else {
				report.Consolidation = "not run — no new notes"
			}
		}
	}
	if opts.wants("skills") {
		report.Skills = importSkillsFrom(data.PluginSkills, opts, progress, func(*Options) []SkillOutcome {
			return codexSystemSkillNotes(root)
		})
	}
	if opts.wants("plans") {
		report.Plans = extractCodexPlans(parsed, opts, progress, ledger)
	}
	if opts.wants("mcp") {
		userOutcomes, userNotices, err := importCodexUserMCP(data, opts)
		report.MCP = append(report.MCP, userOutcomes...)
		report.Notices = append(report.Notices, userNotices...)
		if err != nil {
			report.Notices = append(report.Notices, "user-level MCP import stopped early: "+err.Error())
		}
		projectOutcomes, projects := importCodexProjectConfig(data, opts, progress)
		report.MCP = append(report.MCP, projectOutcomes...)
		report.Projects = projects
	}
	if opts.wants("history") {
		history, err := mergeHistoryEntries(data.History, data.HistoryLines, opts, progress)
		report.History = history
		if err != nil {
			report.Notices = append(report.Notices, "input-history merge failed: "+err.Error())
		}
		if history.SourceLines == 0 {
			report.History.SourceLines = data.HistoryLines
		}
	}
	// Codex-specific accounting the report must state rather than leave the
	// reader to infer (§11): what was dropped because the source encrypted it.
	var encrypted, developer, cancelled int
	for _, session := range parsed {
		encrypted += session.stats.EncryptedReasoning
		developer += session.stats.DeveloperMessages
		cancelled += session.stats.CancelledResults
	}
	if opts.wants("sessions") || opts.wants("plans") {
		if encrypted > 0 {
			report.Notices = append(report.Notices,
				fmt.Sprintf("%d reasoning items were not migrated: the source stored them encrypted and no plaintext exists", encrypted))
		}
		if developer > 0 {
			report.Notices = append(report.Notices,
				fmt.Sprintf("%d developer messages were dropped: forebrain's model context has no developer role", developer))
		}
		if cancelled > 0 {
			report.Notices = append(report.Notices,
				fmt.Sprintf("%d interrupted tool calls were answered with a cancelled result so the sessions stay continuable", cancelled))
		}
	}
	if len(data.PluginSkills) > 0 {
		report.Notices = append(report.Notices,
			"imported skills take effect in new sessions only — the current session's tool table is frozen")
	}
	reportOrphanedMigratedSessions(ctx, opts, report)
	return report, nil
}

// RunZCode imports a ZCode home's history under these options. It never fails
// wholesale: category errors land in the report and the run moves on, and
// every session writes in its own transaction (§6).
//
// A conversation that is running right now is left out: the product writes
// its parts in place while the turn runs, so a half-written part would be
// imported once and never corrected. The report says how many were left out
// and asks for a rerun.
func RunZCode(ctx context.Context, opts *Options, progress func(Progress)) (*Report, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	root := zcodeRootAt(opts.SourceRoot)
	if root == "" {
		return nil, fmt.Errorf("ZCode's data directory (~/.zcode or $ZCODE_STORAGE_DIR) was not found")
	}
	progress = withPercentProgress(progress, zcodeStageOrder(opts))
	if progress != nil {
		progress(Progress{Stage: "discovering", Detail: root})
	}
	data, err := discoverZCode(root)
	if err != nil {
		return nil, err
	}
	defer data.close()
	report := &Report{Source: KindZCode, SourceRoot: root, DryRun: opts.DryRun}
	for _, category := range []string{"sessions", "memories", "skills", "plans", "mcp", "history"} {
		if !opts.wants(category) {
			report.SkippedCategories = append(report.SkippedCategories, category)
		}
	}
	report.Notices = append(report.Notices, data.Degraded...)
	if len(data.SkippedRunning) > 0 {
		titles := make([]string, 0, len(data.SkippedRunning))
		for _, session := range data.SkippedRunning {
			title := strings.TrimSpace(session.Title)
			if title == "" {
				title = session.ID
			}
			titles = append(titles, title)
		}
		report.Notices = append(report.Notices, fmt.Sprintf(
			"%d conversations are running in ZCode right now and were left out — quit ZCode and run /migrate again: %s",
			len(data.SkippedRunning), strings.Join(titles, ", ")))
	}

	if opts.wants("sessions") {
		ledger := newUnitLedger(ctx, opts, string(KindZCode))
		parsed := map[string]*parsedSession{}
		sessions, rows, bytes, captured := importUnitsCapture(ctx, zcodeUnits(data, opts), zcodeParser(data), opts, progress, parsed, ledger)
		report.Sessions = sessions
		report.MessageRows = rows
		report.SourceBytes = bytes
		var cancelled int
		for _, session := range captured {
			cancelled += session.cancelledResults
		}
		if cancelled > 0 {
			report.Notices = append(report.Notices,
				fmt.Sprintf("%d interrupted tool calls were answered with a cancelled result so the sessions stay continuable", cancelled))
		}
	}
	if opts.wants("memories") {
		memories, err := importZCodeMemories(ctx, data, opts, progress)
		report.Memories = memories
		if err != nil {
			report.Notices = append(report.Notices, "memory import stopped early: "+err.Error())
		}
		// The user instruction file is a memory-category asset, like Claude's
		// CLAUDE.md and Codex's AGENTS.md.
		if data.GlobalInstructionsPath != "" {
			report.Memories = append(report.Memories, importZCodeGlobalInstructions(data, opts))
		}
		if !opts.DryRun {
			// Same gate as the other sources, and for the same reason: only
			// notes this run actually wrote owe a consolidation pass.
			if report.writtenMemoryCount() > 0 {
				report.Consolidation = consolidateNow(ctx, opts, progress)
			} else {
				report.Consolidation = "not run — no new notes"
			}
		}
	}
	if opts.wants("skills") {
		report.Skills = importZCodeSkills(data, opts, progress)
	}
	if opts.wants("plans") {
		report.Plans = importZCodePlans(data, opts, progress)
	}
	if opts.wants("mcp") {
		userOutcomes, userNotices, err := importZCodeUserMCP(data, opts)
		report.MCP = append(report.MCP, userOutcomes...)
		report.Notices = append(report.Notices, userNotices...)
		if err != nil {
			report.Notices = append(report.Notices, "user-level MCP import stopped early: "+err.Error())
		}
		projectOutcomes, projects := importZCodeProjectMCP(data, opts, progress)
		report.MCP = append(report.MCP, projectOutcomes...)
		report.Projects = projects
	}
	if opts.wants("history") {
		history, err := importZCodeHistory(data, opts, progress)
		report.History = history
		if err != nil {
			report.Notices = append(report.Notices, "input-history merge failed: "+err.Error())
		}
		if history.SourceLines == 0 {
			report.History.SourceLines = data.HistoryLines
		}
	}
	reportOrphanedMigratedSessions(ctx, opts, report)
	return report, nil
}

// RunWorkBuddy imports a WorkBuddy home's history under these options. It
// never fails wholesale: category errors land in the report and the run moves
// on, and every session writes in its own transaction (§6).
//
// Sessions do not use importUnitsCapture: WorkBuddy's plans are file copies
// attributed by a transcript mention, so nothing downstream needs the parse
// result, and a unit the ledger settles must not be parsed again.
func RunWorkBuddy(ctx context.Context, opts *Options, progress func(Progress)) (*Report, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	root := workbuddyRootAt(opts.SourceRoot)
	if root == "" {
		return nil, fmt.Errorf("WorkBuddy's data directory (~/.workbuddy or $WORKBUDDY_CONFIG_DIR) was not found")
	}
	progress = withPercentProgress(progress, workbuddyStageOrder(opts))
	if progress != nil {
		progress(Progress{Stage: "discovering", Detail: root})
	}
	data, err := discoverWorkbuddy(root)
	if err != nil {
		return nil, err
	}
	report := &Report{Source: KindWorkBuddy, SourceRoot: root, DryRun: opts.DryRun}
	for _, category := range []string{"sessions", "memories", "skills", "plans", "mcp"} {
		if !opts.wants(category) {
			report.SkippedCategories = append(report.SkippedCategories, category)
		}
	}

	if opts.wants("sessions") {
		ledger := newUnitLedger(ctx, opts, string(KindWorkBuddy))
		sessions, rows, bytes := importUnits(ctx, workbuddyUnits(data, opts), parseWorkBuddyTranscript, opts, progress, ledger)
		report.Sessions = sessions
		report.MessageRows = rows
		report.SourceBytes = bytes
	}
	if opts.wants("memories") {
		memories, err := importWorkBuddyMemories(ctx, data, opts, progress)
		report.Memories = memories
		if err != nil {
			report.Notices = append(report.Notices, "memory import stopped early: "+err.Error())
		}
		// The user instruction file is a memory-category asset, like Claude's
		// CLAUDE.md and Codex's AGENTS.md.
		if data.GlobalInstructionsPath != "" {
			report.Memories = append(report.Memories, importWorkBuddyGlobalInstructions(data, opts))
		}
		if !opts.DryRun {
			// Same gate as the other two sources, and for the same reason:
			// only notes this run actually wrote owe a consolidation pass.
			if report.writtenMemoryCount() > 0 {
				report.Consolidation = consolidateNow(ctx, opts, progress)
			} else {
				report.Consolidation = "not run — no new notes"
			}
		}
	}
	if opts.wants("skills") {
		report.Skills = importWorkBuddySkills(data, opts, progress)
	}
	if opts.wants("plans") {
		report.Plans = importWorkBuddyPlans(data, opts, progress)
	}
	if opts.wants("mcp") {
		userOutcomes, userNotices, err := importWorkBuddyUserMCP(data, opts)
		report.MCP = append(report.MCP, userOutcomes...)
		report.Notices = append(report.Notices, userNotices...)
		if err != nil {
			report.Notices = append(report.Notices, "user-level MCP import stopped early: "+err.Error())
		}
		projectOutcomes, projects := importWorkBuddyProjectMCP(data, opts, progress)
		report.MCP = append(report.MCP, projectOutcomes...)
		report.Projects = projects
	}
	reportOrphanedMigratedSessions(ctx, opts, report)
	return report, nil
}

// RunQoder imports one Qoder edition's history under these options. It never
// fails wholesale: category errors land in the report and the run moves on, and
// every session writes in its own transaction (§6).
//
// The edition comes from the kind the dispatcher normalised, never from
// opts.Source, so a caller that leaves Source empty still gets the edition it
// asked for.
//
// Sessions do not use importUnitsCapture: Qoder's plans are file copies
// attributed by a transcript mention, so nothing downstream needs the parse
// result, and a unit the ledger settles must not be parsed again.
func RunQoder(ctx context.Context, kind Kind, opts *Options, progress func(Progress)) (*Report, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	brand, ok := qoderBrandFor(kind)
	if !ok {
		return nil, fmt.Errorf("unknown migration source %q", kind)
	}
	root := qoderRootAt(kind, opts.SourceRoot)
	if root == "" {
		return nil, fmt.Errorf("%s's data directory (~/%s or $%s) was not found", brand.display, brand.configDir, brand.configDirEnv)
	}
	progress = withPercentProgress(progress, qoderStageOrder(opts))
	if progress != nil {
		progress(Progress{Stage: "discovering", Detail: root})
	}
	data, err := discoverQoder(brand, root)
	if err != nil {
		return nil, err
	}
	report := &Report{Source: kind, SourceRoot: root, DryRun: opts.DryRun}
	for _, category := range []string{"sessions", "memories", "skills", "plans", "mcp"} {
		if !opts.wants(category) {
			report.SkippedCategories = append(report.SkippedCategories, category)
		}
	}

	if opts.wants("sessions") {
		ledger := newUnitLedger(ctx, opts, string(kind))
		sessions, rows, bytes := importUnits(ctx, qoderUnits(data, opts), qoderParser(data), opts, progress, ledger)
		report.Sessions = sessions
		report.MessageRows = rows
		report.SourceBytes = bytes
	}
	if opts.wants("memories") {
		memories, err := importQoderMemories(ctx, data, opts, progress)
		report.Memories = memories
		if err != nil {
			report.Notices = append(report.Notices, "memory import stopped early: "+err.Error())
		}
		// The user instruction file is a memory-category asset, like Claude's
		// CLAUDE.md and Codex's AGENTS.md.
		if data.GlobalInstructionsPath != "" {
			report.Memories = append(report.Memories, importQoderGlobalInstructions(data, opts))
		}
		if !opts.DryRun {
			// Same gate as the other sources, and for the same reason: only
			// notes this run actually wrote owe a consolidation pass.
			if report.writtenMemoryCount() > 0 {
				report.Consolidation = consolidateNow(ctx, opts, progress)
			} else {
				report.Consolidation = "not run — no new notes"
			}
		}
	}
	if opts.wants("skills") {
		report.Skills = importQoderSkills(data, opts, progress)
	}
	if opts.wants("plans") {
		report.Plans = importQoderPlans(data, opts, progress)
	}
	if opts.wants("mcp") {
		userOutcomes, userNotices, err := importQoderUserMCP(data, opts)
		report.MCP = append(report.MCP, userOutcomes...)
		report.Notices = append(report.Notices, userNotices...)
		if err != nil {
			report.Notices = append(report.Notices, "user-level MCP import stopped early: "+err.Error())
		}
		projectOutcomes, projects := importQoderProjectMCP(data, opts, progress)
		report.MCP = append(report.MCP, projectOutcomes...)
		report.Projects = projects
	}
	reportOrphanedMigratedSessions(ctx, opts, report)
	return report, nil
}

// consolidateNow runs the injected consolidation callback once and renders
// its honest outcome for the report (B8: nil callback or a disabled feature
// is reported as such, never as success).
func consolidateNow(ctx context.Context, opts *Options, progress func(Progress)) string {
	if opts.Consolidate == nil {
		return "notes written; consolidation not available in this session"
	}
	if progress != nil {
		progress(Progress{Stage: "consolidating", Detail: "consolidating memories…"})
	}
	if err := opts.Consolidate(ctx, "migration"); err != nil {
		return "notes written; consolidation did not run: " + err.Error()
	}
	return "consolidated"
}

// Text renders the report a person reads: where the import came from and
// what it counted, then what it did per category, then what the person must
// know before it surprises them.
func (r *Report) Text() string {
	var b strings.Builder
	head := "Migrated from "
	if r.DryRun {
		head = "Would migrate from "
	}
	b.WriteString(head + sourceDisplayName(r.Source))
	if root := strings.TrimSpace(r.SourceRoot); root != "" {
		b.WriteString(" (" + root + ")")
	}
	b.WriteString("\n")

	migrated, skipped, failed, owned := r.SessionCounts()
	rebound := countRebound(r.Sessions)
	updated, updatedMessages := r.countUpdated()
	imported := "imported"
	if r.DryRun {
		imported = "to import"
	}
	fmt.Fprintf(&b, "  Conversations: %d %s", migrated, imported)
	if updated > 0 {
		updatedWord := "updated"
		if r.DryRun {
			updatedWord = "to update"
		}
		fmt.Fprintf(&b, " %d %s (%d new messages)", updated, updatedWord, updatedMessages)
	}
	if rebound > 0 {
		fmt.Fprintf(&b, " %d rebound", rebound)
	}
	fmt.Fprintf(&b, " %d already here %d failed %d belong to another agent\n", skipped, failed, owned)
	fmt.Fprintf(&b, "  Messages: %s\n", formatCount(int64(r.MessageRows)))
	if len(r.Memories) > 0 {
		written, skippedNotes := 0, 0
		for _, memory := range r.Memories {
			written += len(memory.Written)
			skippedNotes += len(memory.Skipped)
		}
		fmt.Fprintf(&b, "  Memories: %d written %d skipped\n", written, skippedNotes)
	}
	if len(r.Skills) > 0 {
		byStatus := map[string]int{}
		for _, skill := range r.Skills {
			byStatus[skill.Status]++
		}
		fmt.Fprintf(&b, "  Skills: %d installed %d up to date %d changed on both sides %d read natively\n",
			byStatus["installed"], byStatus["up-to-date"], byStatus["diverged"], byStatus["native"])
	}
	if len(r.Plans) > 0 {
		byStatus := map[string]int{}
		for _, plan := range r.Plans {
			byStatus[plan.Status]++
		}
		fmt.Fprintf(&b, "  Plans: %d installed %d up to date %d changed on both sides %d skipped\n",
			byStatus["installed"], byStatus["up-to-date"], byStatus["diverged"], byStatus["skipped"])
	}
	if len(r.MCP) > 0 {
		fmt.Fprintf(&b, "  MCP servers: %d written %d skipped %d read natively\n",
			countStatus(r.MCP, "written"), countStatus(r.MCP, "skipped"), countStatus(r.MCP, "native"))
	}
	if len(r.LSP) > 0 {
		byStatus := map[string]int{}
		for _, entry := range r.LSP {
			byStatus[entry.Status]++
		}
		fmt.Fprintf(&b, "  Language servers: %d enabled %d added %d skipped\n",
			byStatus["enabled"], byStatus["written"], byStatus["skipped"])
	}
	if r.History.SourceLines > 0 || r.History.Added > 0 {
		fmt.Fprintf(&b, "  Input history: %d added %d already there, of %d lines\n",
			r.History.Added, r.History.Skipped, r.History.SourceLines)
	}
	if !r.DryRun && r.Consolidation != "" {
		b.WriteString("  Memory consolidation: " + r.Consolidation + "\n")
	}
	if len(r.SkippedCategories) > 0 {
		b.WriteString("  Left out on request: " + strings.Join(r.SkippedCategories, ", ") + "\n")
	}

	if failed > 0 || owned > 0 {
		b.WriteString("\nConversations not imported\n")
		for _, outcome := range r.Sessions {
			if outcome.Status != StatusFailed && outcome.Status != StatusOwned {
				continue
			}
			fmt.Fprintf(&b, "  %s — %s\n", outcome.SourcePath, outcome.Reason)
		}
	}
	if migrated > 0 && !r.DryRun {
		b.WriteString("\nImported conversations — /resume lists them\n")
		for _, outcome := range r.Sessions {
			if outcome.Status != StatusMigrated {
				continue
			}
			prefix := "  "
			if outcome.IsChild {
				prefix = "    ↳ "
			}
			// The id keeps every result identifiable, however titles collide.
			if title := strings.TrimSpace(outcome.Title); title != "" {
				fmt.Fprintf(&b, "%s%s %d messages %s\n", prefix, title, outcome.Messages, outcome.TargetID)
			} else {
				fmt.Fprintf(&b, "%s%s %d messages\n", prefix, outcome.TargetID, outcome.Messages)
			}
		}
	}
	if rebound > 0 && !r.DryRun {
		b.WriteString("\nRebound conversations — imported earlier, now bound to their projects\n")
		for _, outcome := range r.Sessions {
			if outcome.Status != StatusRebound {
				continue
			}
			prefix := "  "
			if outcome.IsChild {
				prefix = "    ↳ "
			}
			if title := strings.TrimSpace(outcome.Title); title != "" {
				fmt.Fprintf(&b, "%s%s %s\n", prefix, title, outcome.TargetID)
			} else {
				fmt.Fprintf(&b, "%s%s\n", prefix, outcome.TargetID)
			}
		}
	}
	if orphans := orphanedSourceGone(r.Sessions); len(orphans) > 0 {
		b.WriteString("\nConversations whose source transcripts are gone — they cannot be bound\n")
		for _, outcome := range orphans {
			fmt.Fprintf(&b, "  %s %s\n", outcome.TargetID, outcome.Reason)
		}
	}
	if len(r.Memories) > 0 {
		b.WriteString("\nMemories\n")
		for _, memory := range r.Memories {
			line := fmt.Sprintf("  %s → %s", memory.ProjectDir, firstNonEmpty(memory.ResolvedPath, "global scope"))
			if memory.Reason != "" {
				line += " (" + memory.Reason + ")"
			}
			b.WriteString(line + "\n")
		}
	}
	if len(r.Skills) > 0 {
		b.WriteString("\nSkills\n")
		for _, skill := range r.Skills {
			b.WriteString("  " + outcomeLine(skill.Name, skill.Status, skill.Detail) + "\n")
		}
	}
	if len(r.Plans) > 0 {
		b.WriteString("\nPlans\n")
		for _, plan := range r.Plans {
			b.WriteString("  " + outcomeLine(plan.Name, plan.Status, plan.Detail) + "\n")
		}
	}
	if len(r.MCP) > 0 {
		b.WriteString("\nMCP servers\n")
		for _, entry := range r.MCP {
			b.WriteString("  " + outcomeLine(entry.Name+" ("+entry.Scope+")", entry.Status, entry.Detail) + "\n")
		}
	}
	if len(r.LSP) > 0 {
		b.WriteString("\nLanguage servers\n")
		for _, entry := range r.LSP {
			b.WriteString("  " + outcomeLine(entry.Name, entry.Status, entry.Detail) + "\n")
		}
	}
	writeImportNotes(&b, r.Source, r.DryRun, r.Projects, r.Notices)
	return strings.TrimRight(b.String(), "\n")
}

// orphanedSourceGone picks the read-only outcomes the closing inventory
// appended: migrated rows with no project whose source transcript is gone.
func orphanedSourceGone(outcomes []SessionOutcome) []SessionOutcome {
	var out []SessionOutcome
	for _, outcome := range outcomes {
		if outcome.Status == StatusSkipped && outcome.Reason == reasonSourceTranscriptGone {
			out = append(out, outcome)
		}
	}
	return out
}

// outcomeLine is one item of a category: its name, what happened to it, and
// why when there is more to say.
func outcomeLine(name, status, detail string) string {
	line := name + " — " + strings.ReplaceAll(status, "-", " ")
	if detail = strings.TrimSpace(detail); detail != "" {
		line += ": " + detail
	}
	return line
}

// countRebound tallies the conversations this run bound to their projects.
// StatusRebound sits outside SessionCounts' four buckets, so the summary line
// states it separately without double-reporting into "already here".
func countRebound(outcomes []SessionOutcome) int {
	n := 0
	for _, outcome := range outcomes {
		if outcome.Status == StatusRebound {
			n++
		}
	}
	return n
}

func countStatus(outcomes []MCPOutcome, status string) int {
	n := 0
	for _, outcome := range outcomes {
		if outcome.Status == status {
			n++
		}
	}
	return n
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func formatCount(v int64) string {
	digits := fmt.Sprintf("%d", v)
	var parts []string
	for len(digits) > 3 {
		parts = append([]string{digits[len(digits)-3:]}, parts...)
		digits = digits[:len(digits)-3]
	}
	parts = append([]string{digits}, parts...)
	return strings.Join(parts, ",")
}

// SortStrings returns a sorted copy, for deterministic report listings.
func SortStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}
