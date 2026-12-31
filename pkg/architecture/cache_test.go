package architecture_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/architecture"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

func TestTUIEntrypointDoesNotImportCoreRuntimeInternals(t *testing.T) {
	repoRoot := findRepoRoot(t)
	targetRoot := filepath.Join(repoRoot, "pkg", "tui")
	if info, err := os.Stat(targetRoot); err != nil || !info.IsDir() {
		t.Fatalf("TUI entrypoint %s is unavailable: %v", targetRoot, err)
	}
	forbidden := []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/gateway",
		"github.com/forebrain-harness/forebrain-harness/pkg/agentrun",
		"github.com/forebrain-harness/forebrain-harness/pkg/clifacade",
		"github.com/forebrain-harness/forebrain-harness/pkg/forkagent",
		"github.com/forebrain-harness/forebrain-harness/pkg/supervisorrun",
	}

	var violations []string
	err := filepath.WalkDir(targetRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fs := token.NewFileSet()
		file, perr := parser.ParseFile(fs, path, nil, parser.ImportsOnly)
		if perr != nil {
			violations = append(violations, "parse error: "+path+": "+perr.Error())
			return nil
		}
		for _, imp := range file.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if importPath == bad {
					rel, _ := filepath.Rel(repoRoot, path)
					violations = append(violations, rel+" imports forbidden "+bad)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk TUI entrypoint: %v", err)
	}

	if len(violations) > 0 {
		t.Fatalf("entrypoint boundary violations:\n%s", strings.Join(violations, "\n"))
	}
}

func TestNoTopLevelInternal(t *testing.T) {
	root := findRepoRoot(t)
	if _, err := os.Stat(filepath.Join(root, "internal")); !os.IsNotExist(err) {
		t.Fatalf("top-level internal directory must not exist: %v", err)
	}
}

func TestAgentRunDoesNotImportSurfaces(t *testing.T) {
	root := findRepoRoot(t)
	checkNoImports(t, filepath.Join(root, "pkg", "run"), []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/tui",
		"github.com/forebrain-harness/forebrain-harness/pkg/gateway",
	})
}

func TestGatewayDoesNotImportTUI(t *testing.T) {
	root := findRepoRoot(t)
	checkNoImports(t, filepath.Join(root, "pkg", "gateway"), []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/tui",
	})
}

func checkNoImports(t *testing.T, root string, forbidden []string) {
	t.Helper()
	bad := make(map[string]struct{}, len(forbidden))
	for _, path := range forbidden {
		bad[path] = struct{}{}
	}
	var violations []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			if _, ok := bad[strings.Trim(imp.Path.Value, `"`)]; ok {
				violations = append(violations, path+" imports "+imp.Path.Value)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Fatalf("surface dependency violations:\n%s", strings.Join(violations, "\n"))
	}
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	cur := wd
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatalf("could not find repo root from %s", wd)
		}
		cur = parent
	}
}

// fanOutBudget is §3.7's fan-out table expressed as a ratchet, in the same
// spirit as TestRunnerOnlyShrinks.
//
// Five packages are over their §3.7 target today, and that is not a surprise:
// tui and gateway may only import process, turn, event, config, llm and
// channel (six), and they currently reach eighteen packages each because the
// P4–P7 decomposition that would pull that logic down into turn/session/run
// has not landed. Asserting the target outright would just add a permanently
// red test, and rewriting the target to match reality would throw away the
// goal.
//
// So this asserts the *measured* number instead: current may not grow, and
// when it drops the constant has to be lowered with it, which keeps the gap
// between reality and target visible and measured in CI rather than buried in
// prose. A package already at or under its §3.7 target is pinned at that
// target and may shrink further for free; only a package carrying debt has to
// keep its recorded ceiling in step with reality.
type fanOutBudget struct {
	// current is the ceiling this test enforces. Lower it whenever the real
	// number drops; never raise it.
	current int
	// target is §3.7's limit, or -1 for process, which §3.7 exempts as the
	// composition root.
	target int
}

var fanOutBudgets = map[string]fanOutBudget{
	"agent": {current: 1, target: 1},
	"llm":   {current: 8, target: 8},

	"state":     {current: 8, target: 8},
	"config":    {current: 8, target: 8},
	"home":      {current: 8, target: 8},
	"telemetry": {current: 8, target: 8},
	"channel":   {current: 8, target: 8},
	// peer is the protocol library: the standard library plus x/sys, uuid and
	// x/text (NFKC), and not one pkg/... import — see packageLayer.
	"peer": {current: 0, target: 0},
	// browser is the browser bridge's local half (plan 547): the protocol, the
	// endpoint and records, the native-messaging host relay and the installer.
	// Like peer it imports no pkg/... package — pkg/process starts it and
	// pkg/run calls it.
	"browser": {current: 0, target: 0},

	// The tool layer gained pkg/pdf as a deliberate direct dependency: read_file
	// hands the model the pixels of a PDF's pages, so the renderer is an
	// enumerated Layer-2 dependency of the tool layer rather than something
	// injected. The owner relaxed this one ceiling on 2026-10-15; the injection
	// alternative has no host package with budget headroom (run, process, tui
	// and gateway all sit at their measured maxima). It may not grow again
	// without the owner.
	"tool":   {current: 9, target: 8}, // over by one
	"hook":   {current: 8, target: 8},
	"mcp":    {current: 8, target: 8},
	"event":  {current: 8, target: 8},
	"safety": {current: 8, target: 8},
	"skill":  {current: 8, target: 8},
	// pdf is the tool layer's enumerated rendering dependency (read_file
	// hands the model a PDF's page pixels). Its single in-module import is
	// pkg/llm — the shared asset-location contract (llm.AssetsDir) the
	// packaged-fonts fallback reads through — which sits in a strictly lower
	// layer, so it stays well under the Layer-2 target.
	"pdf": {current: 1, target: 8},
	// lsp's four are config, home, event, tool — home arrives with task 05;
	// until then the skeleton sits under the same ceiling.
	"lsp":    {current: 4, target: 4},
	"memory": {current: 8, target: 8},
	// migrate's dependency set is the migration contract itself: the four
	// Layer-2 capabilities it reuses plus state/config/llm for writing the
	// imported history. The ceiling is the measured number; it may not grow,
	// and run/process are reached only through injected callbacks (B8).
	// migrate's dependency set is the migration contract itself: the five
	// Layer-2 capabilities it reuses (memory, skill, mcp, tool's durable
	// ToolMeta, safety) plus state/config/llm for writing the imported
	// history. The ceiling is the measured number; it may not grow, and
	// run/process are reached only through injected callbacks (B8).
	"migrate":  {current: 8, target: 8},
	"assembly": {current: 9, target: 8}, // over by one

	"session": {current: 6, target: 6},
	"turn":    {current: 12, target: 12},
	"run":     {current: 15, target: 12}, // over by three: plan 547 imports pkg/browser (owner 2026-12-20)
	// The card layer (plan 521C) reaches exactly its one Layer-2 input: the
	// facts and the display vocabulary pkg/tool owns (its payload types ride
	// inside tool's own event types). Its consumers hold it behind
	// tool.StepCardViews, so neither surface's fan-out grows; this ceiling
	// keeps the layer itself from becoming a second engine.
	"cardview": {current: 1, target: 1},

	// The composition root gained pkg/mcp as a deliberate direct dependency:
	// resolving the session's effective MCP list (project files, consents,
	// scope stamps) is assembly work that belongs here, not in a lower layer.
	// The composition root also imports pkg/lsp: it owns the process-wide
	// language-server pool and hands each runner its view, the same reason
	// it imports pkg/mcp, and pkg/peer: the local peer protocol the
	// composition root runs for both surfaces (plan 195).
	// The composition root also imports pkg/pdf, the way the tool layer does
	// (see tool above): it is the one place that can inject pdf.PageCount
	// into run.Deps.PageCount — plan 455 reads a file part's occupancy by
	// its pages — because pkg/run may not import pkg/pdf and every other
	// host sits at its measured maximum. The owner raised this one ceiling
	// from 20 to 21 on 2026-12-06; it may not grow again without the owner.
	// 21 → 22 with plan 547: the composition root is the only place that can
	// start the per-process browser bridge (pkg/browser), for the same reason
	// it owns the peer protocol. The owner raised this ceiling on 2026-12-20.
	"process": {current: 22, target: -1}, // §3.7 sets no limit for the composition root

	// The P4–P7 gap. Both may import only process, turn, event, config, llm
	// and channel; both currently reach twenty. TUI is at twenty: /migrate is
	// terminal-only and drives the migrate package directly, a dependency the
	// gateway deliberately does not take, and plan 267 made the terminal's model
	// setup drive pkg/subscription's registry — the sign-ins and the models they
	// offer — because the terminal is the machine with the user's browser.
	"tui": {current: 20, target: 6},
	// 18 → 19 with plan 265: the models page drives pkg/subscription's registry
	// (the sign-ins) instead of spelling them out itself.
	"gateway": {current: 19, target: 6},
}

func TestFanOutOnlyShrinks(t *testing.T) {
	root := findRepoRoot(t)
	const modulePrefix = "github.com/forebrain-harness/forebrain-harness/pkg/"

	for name, budget := range fanOutBudgets {
		deps := map[string]bool{}
		dir := filepath.Join(root, "pkg", name)
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if perr != nil {
				return perr
			}
			for _, imp := range file.Imports {
				importPath := strings.Trim(imp.Path.Value, `"`)
				if !strings.HasPrefix(importPath, modulePrefix) {
					continue
				}
				if dep := strings.Split(strings.TrimPrefix(importPath, modulePrefix), "/")[0]; dep != name {
					deps[dep] = true
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		got := len(deps)
		if got > budget.current {
			names := make([]string, 0, len(deps))
			for d := range deps {
				names = append(names, d)
			}
			sort.Strings(names)
			t.Errorf("pkg/%s fan-out grew to %d, ceiling is %d (§3.7 target %d): %s\n"+
				"Reach a lower layer through an interface the consumer defines and process injects, "+
				"rather than importing another package here.",
				name, got, budget.current, budget.target, strings.Join(names, ", "))
			continue
		}
		// The "must lower it" half only applies where the ratchet is actually
		// tracking debt — a package whose ceiling sits above its §3.7 target.
		// A package already at or under target has its ceiling pinned to the
		// target, and shrinking further below that is free.
		if budget.target >= 0 && budget.current > budget.target && got < budget.current {
			t.Errorf("pkg/%s fan-out dropped to %d but fanOutBudgets still says %d — lower it "+
				"(§3.7 target %d), otherwise the ratchet silently re-permits the dependencies "+
				"that were just paid off.",
				name, got, budget.current, budget.target)
		}
	}
}

// TestLayer3PackagesDoNotImportEachOther enforces P9-0e: session, turn and run
// are domain siblings (process ⊃ session ⊃ turn ⊃ run), but none of the three
// may import another's package. Each depends on the others only through a
// narrow interface it defines itself (RunExecutor, SessionContext,
// SessionRepository, SkillCommandHooks, ...), wired together by
// process, the sole composition root. A direct import here means a concrete
// dependency slipped back in behind the interface boundary.
func TestLayer3PackagesDoNotImportEachOther(t *testing.T) {
	root := findRepoRoot(t)
	layer3 := []string{"session", "turn", "run"}
	for _, from := range layer3 {
		var forbidden []string
		for _, to := range layer3 {
			if to == from {
				continue
			}
			forbidden = append(forbidden, "github.com/forebrain-harness/forebrain-harness/pkg/"+to)
		}
		checkNoImports(t, filepath.Join(root, "pkg", from), forbidden)
	}
}

// TestStateDoesNotImportEvent enforces C3: state only writes records. Turning
// step rows into canonical event.RunEvent values is a projection, and the
// projector belongs to turn (the canonical event dispatcher), not the
// persistence layer. See pkg/turn/event_projection.go.
func TestStateDoesNotImportEvent(t *testing.T) {
	root := findRepoRoot(t)
	checkNoImports(t, filepath.Join(root, "pkg", "state"), []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/event",
	})
}

// TestEventDoesNotImportTool keeps the product event protocol a pure payload
// contract: it may describe permission suggestions and diff models, but it must
// not depend on the tool package's registry/execution machinery.
func TestEventDoesNotImportTool(t *testing.T) {
	root := findRepoRoot(t)
	checkNoImports(t, filepath.Join(root, "pkg", "event"), []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/tool",
	})
}

// TestHomeFanOutIsZero enforces C2: home only resolves paths and directory
// layout. It must never trigger seeding (bundled skill installs, model catalog
// writes) — those calls belong in process, the composition root.
func TestHomeFanOutIsZero(t *testing.T) {
	root := findRepoRoot(t)
	checkOnlyStdlibImports(t, filepath.Join(root, "pkg", "home"))
}

// TestAgentFanOutIsLLMOnly enforces the Layer 0 SDK-purity requirement from
// appendix B: agent is a reusable agent kernel whose only forebrain dependency is
// llm. It must not depend on telemetry, tool, run, or anything above it —
// Layer 0's dependency closure has to stay contained to Layer 0 itself.
func TestAgentFanOutIsLLMOnly(t *testing.T) {
	root := findRepoRoot(t)
	allowed := map[string]struct{}{
		"github.com/forebrain-harness/forebrain-harness/pkg/llm": {},
	}
	checkOnlyForebrainImports(t, filepath.Join(root, "pkg", "agent"), allowed)
}

// checkOnlyStdlibImports fails if any production file in root imports a
// forebrain-harness/forebrain-harness package at all.
func checkOnlyStdlibImports(t *testing.T, root string) {
	t.Helper()
	checkOnlyForebrainImports(t, root, map[string]struct{}{})
}

// packageLayer is the layer assignment from docs/plan/TUI_FIRST_RUNTIME_REFACTOR.md §3.1
// and §11.1. A package may only import packages in a strictly lower layer,
// plus whatever same-layer exceptions are separately enforced elsewhere in
// this file (Layer 3's session/turn/run mutual exclusion, event-does-not-
// import-tool, skill-does-not-import-memory). architecture and testutil are
// deliberately absent: §3.2 calls them "non-domain" test-only packages exempt
// from the layer diagram.
var packageLayer = map[string]int{
	"agent": 0, "llm": 0,
	"state": 1, "config": 1, "home": 1, "telemetry": 1, "channel": 1,
	// pkg/peer speaks the local peer-to-peer protocol (registration directory,
	// sockets, frames, envelopes). It sits beside the machine-level state it
	// reads and imports no pkg/... package at all: pkg/process is the only
	// importer, and it reaches the protocol through this library.
	"peer": 1,
	// pkg/browser is the browser bridge's local IPC layer (plan 547): the
	// protocol the Chrome extension speaks, the per-process endpoint and
	// registration records, the native-messaging host relay and the installer.
	// It imports no pkg/... package; pkg/process starts it and pkg/run imports
	// it directly.
	"browser": 1,
	// pkg/pdf renders PDF pages to images for the tool layer to hand the model.
	// It imports pkg/llm for the shared asset-location contract (llm.AssetsDir)
	// that resolves the packaged fonts' fallback directory, and the tool layer
	// imports it directly (see fanOutBudgets["tool"] and
	// sameLayerEdges["tool"]).
	"tool": 2, "pdf": 2, "hook": 2, "mcp": 2, "event": 2, "assembly": 2, "safety": 2, "skill": 2, "memory": 2, "migrate": 2, "lsp": 2,
	// Layer 3. cardview is the shared Go UI layer for a tool card (plan 521
	// R7): it renders the display pieces a card is drawn from out of the
	// facts pkg/tool derives, and imports only the layers below it. Like
	// session/turn/run it connects upward only through an injected interface
	// — the StepCardViews port its consumers define in pkg/tool, which the
	// composition root wires from the cardview implementation.
	"cardview": 3,
	"session":  3, "turn": 3, "run": 3,
	"process": 4,
	"tui":     5, "gateway": 5,
	// pkg/subscription is the sign-in registry every surface drives, and it
	// imports pkg/process, so it can only sit above the composition root.
	"subscription": 5,
	// pkg/appserver is the VS Code extension's app-server surface
	// (cmd/forebrain/app_server.go runs it); it drives the gateway's core
	// server.
	"appserver": 5,
}

// TestLayerCeiling enforces §11.1's dependency table in general form: every
// pkg/ package may only import packages that sit in a strictly lower layer.
// This is the sweep that would have caught pkg/state -> pkg/event (C3),
// pkg/agent -> pkg/telemetry, and pkg/run -> pkg/turn before they shipped —
// each was a same-or-higher-layer import that no existing test scanned for.
func TestLayerCeiling(t *testing.T) {
	root := findRepoRoot(t)
	base := filepath.Join(root, "pkg")
	const modulePrefix = "github.com/forebrain-harness/forebrain-harness/pkg/"

	var violations []string
	for name, layer := range packageLayer {
		dir := filepath.Join(base, name)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("layer table references missing package %q", name)
		}
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if perr != nil {
				return perr
			}
			for _, imp := range file.Imports {
				importPath := strings.Trim(imp.Path.Value, `"`)
				if !strings.HasPrefix(importPath, modulePrefix) {
					continue
				}
				importedName := strings.Split(strings.TrimPrefix(importPath, modulePrefix), "/")[0]
				importedLayer, known := packageLayer[importedName]
				if !known || importedName == name {
					continue
				}
				if importedLayer > layer {
					rel, _ := filepath.Rel(root, path)
					violations = append(violations, rel+" (layer "+itoa(layer)+") imports "+importPath+" (layer "+itoa(importedLayer)+")")
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("layer ceiling violations:\n%s", strings.Join(violations, "\n"))
	}
}

// nonDomainPackages are the packages packageLayer's own comment keeps out of
// the layer diagram: architecture is the guard package itself, and testutil and
// testkit exist only to serve tests. Every other package under pkg/ must
// declare its layer in packageLayer — TestLayerCeiling and
// TestSameLayerEdgesAreEnumerated only walk the table, so an unregistered
// package is never checked at all.
var nonDomainPackages = map[string]bool{"architecture": true, "testutil": true, "testkit": true}

func TestEveryPackageIsInTheLayerTable(t *testing.T) {
	root := findRepoRoot(t)
	base := filepath.Join(root, "pkg")
	var missing []string
	for _, dir := range packageDirs(t, base) {
		rel, err := filepath.Rel(base, dir)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.Split(filepath.ToSlash(rel), "/")[0]
		if _, ok := packageLayer[name]; ok || nonDomainPackages[name] {
			continue
		}
		missing = append(missing, filepath.ToSlash(rel))
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("packages missing from packageLayer:\n  %s", strings.Join(missing, "\n  "))
	}
}

// TestSkillDoesNotImportMemory enforces C7: skill and memory are same-layer
// (Layer 2) siblings; skill must reach memory only through an interface it
// defines, injected by process, not by importing the memory package directly.
func TestSkillDoesNotImportMemory(t *testing.T) {
	root := findRepoRoot(t)
	checkNoImports(t, filepath.Join(root, "pkg", "skill"), []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/memory",
	})
}

// TestToolAndHookDoNotImportAgent enforces C4. The design doc states the
// invariant as "tool, hook !-> agent 之上任何执行层", and P9-0b/P9-0c spent two
// tasks establishing it by inverting the dependency into tool-side ports
// (AgentSpawner, ForkRunner) that agentrun implements and process injects.
// The invariant holds today but nothing was enforcing it, so reintroducing a
// direct tool -> agent import would silently undo that work: these are Layer 2
// capability packages, and a capability that can construct an agent can spawn
// execution from underneath the layer that is supposed to own it.
func TestToolAndHookDoNotImportAgent(t *testing.T) {
	root := findRepoRoot(t)
	for _, pkg := range []string{"tool", "hook"} {
		checkNoImports(t, filepath.Join(root, "pkg", pkg), []string{
			"github.com/forebrain-harness/forebrain-harness/pkg/agent",
		})
	}
}

// TestSkillDoesNotImportTurn is the other half of C7/C8 (the design doc pairs
// them as "skill !-> memory, turn"). TestSkillDoesNotImportMemory already
// guards the memory side; turn was left unguarded even though it is the more
// dangerous direction, since turn sits a full layer above skill and importing
// it would invert the layering rather than merely couple two siblings.
func TestSkillDoesNotImportTurn(t *testing.T) {
	root := findRepoRoot(t)
	checkNoImports(t, filepath.Join(root, "pkg", "skill"), []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/turn",
	})
}

// TestTUIDoesNotImportGateway is the other half of tui/gateway isolation:
// they are independent Layer 5 applications (§7 requires channel to start
// without the web UI), so neither may import the other.
func TestTUIDoesNotImportGateway(t *testing.T) {
	root := findRepoRoot(t)
	checkNoImports(t, filepath.Join(root, "pkg", "tui"), []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/gateway",
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := [10]byte{}
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

// checkOnlyForebrainImports fails if any production file in root imports a
// forebrain-harness/forebrain-harness package outside of allowed.
func checkOnlyForebrainImports(t *testing.T, root string, allowed map[string]struct{}) {
	t.Helper()
	const modulePrefix = "github.com/forebrain-harness/forebrain-harness/pkg/"
	var violations []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if perr != nil {
			return perr
		}
		for _, imp := range file.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			if !strings.HasPrefix(importPath, modulePrefix) {
				continue
			}
			if _, ok := allowed[importPath]; ok {
				continue
			}
			violations = append(violations, path+" imports "+importPath)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Fatalf("fan-out violations:\n%s", strings.Join(violations, "\n"))
	}
}

// sameLayerEdges is §3.6's exhaustive enumeration of the import edges allowed
// *within* a layer ("层内允许的边由实测 import 图导出，唯一枚举，其余禁止").
// TestLayerCeiling only enforces the other half of §3.6 — that no package
// imports a higher layer — so before this every same-layer edge was
// unconstrained. That gap is not theoretical: pkg/channel importing pkg/state
// would sail past the ceiling despite being exactly the sibling coupling C7
// forbids between skill and memory.
//
// This list is deliberately the measured graph rather than the design doc's
// prose, and it is tighter: hook -> tool, mcp -> safety, skill -> tool and
// state -> telemetry are all enumerated in §3.6 but no longer exist, having
// been removed over the P9 line. Recording the measured set is what keeps them
// from coming back.
var sameLayerEdges = map[string][]string{
	// Layer 0. agent -> llm is the whole of Layer 0's dependency closure,
	// which is the SDK property (TestAgentFanOutIsLLMOnly guards the rest).
	"agent": {"llm"},

	// Layer 1.
	"channel":   {"config"},
	"state":     {"config"},
	"telemetry": {"home"},

	// Layer 2, whose topological order is
	// safety < event < tool < {hook, mcp, skill, lsp} < memory < assembly.
	"assembly": {"event", "hook", "safety", "skill", "tool"},
	"event":    {"safety"},
	// lsp implements the code intelligence ports tool defines and fills in
	// the event DTOs they carry; it imports nothing else in this layer.
	"lsp":    {"event", "tool"},
	"mcp":    {"tool"},
	"memory": {"skill"},
	// migrate imports its same-layer siblings to reuse what they own: memory
	// for scope keys and the ad-hoc note store, skill for directory install
	// and digests, mcp for name comparison and consent records, tool for the
	// durable ToolMeta shape, and safety for project-trust facts. Nothing
	// above Layer 2 may appear here (consolidation and event persistence are
	// injected as callbacks by the composition root and the calling surface).
	"migrate": {"mcp", "memory", "safety", "skill", "tool"},
	// skill produces no tool metadata, so it needs nothing from event.
	"skill": {"safety"},
	// tool -> memory is the one edge that breaks the order above: it closes
	// the tool -> memory -> skill -> tool cycle §3.6 names, and P9-11a is the
	// task that removes it by moving the product tools out of tool. It is
	// listed so this test passes today, not because it is approved — when
	// P9-11a lands, delete it here and the ratchet below keeps it gone.
	// tool -> pdf is a second edge added to the tool layer's closure: read_file
	// hands the model the pages of a PDF, so the renderer is a Layer-2
	// capability the tool layer depends on directly. The owner relaxed the
	// ratchet for it on 2026-10-15 (see fanOutBudgets["tool"]).
	"tool": {"event", "memory", "pdf", "safety"},

	// Layer 3 has zero edges by design: session, turn and run connect only
	// through injected interfaces. TestLayer3PackagesDoNotImportEachOther
	// states that separately and more loudly, and both should stay.

	// Layer 5. appserver drives the gateway's core server; both surfaces reach
	// the sign-in registry subscription owns.
	"appserver": {"gateway"},
	"tui":       {"subscription"},
	"gateway":   {"subscription"},
}

// TestSameLayerEdgesAreEnumerated enforces §3.6's same-layer whitelist in both
// directions. An edge that is not listed fails as new coupling. An edge that is
// listed but no longer exists also fails, which makes this a ratchet like
// TestRunnerOnlyShrinks: removing a dependency forces the list to tighten, so
// it can never silently over-permit.
func TestSameLayerEdgesAreEnumerated(t *testing.T) {
	root := findRepoRoot(t)
	const modulePrefix = "github.com/forebrain-harness/forebrain-harness/pkg/"

	actual := map[string]map[string]bool{}
	for name, layer := range packageLayer {
		dir := filepath.Join(root, "pkg", name)
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if perr != nil {
				return perr
			}
			for _, imp := range file.Imports {
				importPath := strings.Trim(imp.Path.Value, `"`)
				if !strings.HasPrefix(importPath, modulePrefix) {
					continue
				}
				dep := strings.Split(strings.TrimPrefix(importPath, modulePrefix), "/")[0]
				if dep == name || packageLayer[dep] != layer {
					continue
				}
				if actual[name] == nil {
					actual[name] = map[string]bool{}
				}
				actual[name][dep] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	allowed := map[string]map[string]bool{}
	for from, tos := range sameLayerEdges {
		allowed[from] = map[string]bool{}
		for _, to := range tos {
			allowed[from][to] = true
		}
	}

	var unlisted, stale []string
	for from, tos := range actual {
		for to := range tos {
			if !allowed[from][to] {
				unlisted = append(unlisted, from+" -> "+to)
			}
		}
	}
	for from, tos := range allowed {
		for to := range tos {
			if !actual[from][to] {
				stale = append(stale, from+" -> "+to)
			}
		}
	}
	sort.Strings(unlisted)
	sort.Strings(stale)

	if len(unlisted) > 0 {
		t.Errorf("same-layer import edges that §3.6 does not enumerate:\n  %s\n"+
			"Same-layer coupling has to be justified and added to sameLayerEdges, or "+
			"inverted into an interface the consumer defines and process injects.",
			strings.Join(unlisted, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("sameLayerEdges lists edges that no longer exist:\n  %s\n"+
			"Delete them: the list is a ratchet, and leaving a removed edge in it "+
			"silently re-permits the coupling that was just paid off.",
			strings.Join(stale, "\n  "))
	}
}

// allowedSubpackage reports whether a depth-2 path under pkg/ is one of the
// packages a layer is allowed to split into: the llm layer's provider adapters
// and its live model-info sources, and the state layer's database dialect layer.
func allowedSubpackage(rel string) bool {
	switch rel {
	case "llm/anthropic", "llm/openai", "llm/opencode", "llm/google", "llm/minimax", "llm/hftok", "llm/modelinfo":
		return true
	case "state/dbx":
		return true
	case "gateway/openclawrpc":
		// Plan 649: the OpenClaw WS RPC compatibility protocol subset lives
		// in its own leaf subpackage under pkg/gateway so package gateway
		// only mounts it and injects seams (no import cycle).
		return true
	}
	return false
}

func TestPackageShape(t *testing.T) {
	root := findRepoRoot(t)
	base := filepath.Join(root, "pkg")
	packages := packageDirs(t, base)

	blacklist := map[string]bool{
		"adapters": true,
		"base":     true,
		"common":   true,
		"core":     true,
		"facade":   true,
		"host":     true,
		"manager":  true,
		"misc":     true,
		"utils":    true,
	}
	for _, dir := range packages {
		rel, err := filepath.Rel(base, dir)
		if err != nil {
			t.Fatal(err)
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		// The only depth-2 packages allowed: the provider adapters under
		// pkg/llm (anthropic, openai, opencode, google, minimax), plus pkg/llm/hftok,
		// the leaf counting package (stdlib + the tokenizers binding only)
		// that sits in the llm layer — and pkg/state/dbx, the database
		// dialect layer plan 209 puts beside the store: it depends on three
		// drivers and on nothing in this repository, so it is a leaf the
		// store composes rather than a second domain in it.
		if len(parts) > 2 || (len(parts) == 2 && !allowedSubpackage(strings.Join(parts, "/"))) {
			t.Fatalf("package path %q is deeper than the allowed shape", filepath.ToSlash(rel))
		}
		if blacklist[parts[len(parts)-1]] {
			t.Fatalf("package name %q is too generic", parts[len(parts)-1])
		}
		if parts[len(parts)-1] == "testutil" {
			continue
		}
		if countProductionFiles(t, dir) < 2 {
			t.Fatalf("package %q has fewer than two production files", filepath.ToSlash(rel))
		}
	}
}

func TestLowerLayersDoNotImportSurfaces(t *testing.T) {
	root := findRepoRoot(t)
	forbidden := []string{
		"github.com/forebrain-harness/forebrain-harness/pkg/tui",
		"github.com/forebrain-harness/forebrain-harness/pkg/gateway",
	}
	for name, layer := range packageLayer {
		if layer >= 5 {
			continue
		}
		checkNoImports(t, filepath.Join(root, "pkg", name), forbidden)
	}
}

func packageDirs(t *testing.T, base string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != base && (entry.Name() == "node_modules" || entry.Name() == "system_assets") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			return nil
		}
		dir := filepath.Dir(path)
		for _, current := range out {
			if current == dir {
				return nil
			}
		}
		out = append(out, dir)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func countProductionFiles(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		if _, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.PackageClauseOnly); err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		count++
	}
	return count
}

// TestEveryPackageHasDocGo enforces P10-6. Every package carries a doc.go
// today, but nothing was checking, so the next package added would silently
// arrive without one. The requirement exists because this refactor's whole
// premise is that a package is a domain: doc.go is where "what domain is this,
// which file groups are inside, and why does the name fit" gets written down,
// and a package that cannot answer those questions is usually one that should
// not exist separately.
func TestEveryPackageHasDocGo(t *testing.T) {
	root := findRepoRoot(t)
	base := filepath.Join(root, "pkg")
	var missing []string
	for _, dir := range packageDirs(t, base) {
		if _, err := os.Stat(filepath.Join(dir, "doc.go")); err != nil {
			rel, _ := filepath.Rel(base, dir)
			missing = append(missing, filepath.ToSlash(rel))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("packages without doc.go:\n  %s", strings.Join(missing, "\n  "))
	}
}

// Runner's recorded shape. Fields are a pure ratchet: lower whenever the real
// number drops, never raise it. Methods may grow when a genuinely new,
// necessary capability needs exposing -- the ratchet exists to catch
// accidental surface-area creep, not to freeze the type -- but each increase
// must be justified here, not just bumped to make the test pass.
//
// 22 fields is where the R-line lands and stays. R7's original criterion said
// "only main, mainCfg and Load()", but R8 -- dissolving the type -- was closed
// as not-to-do, and the owner separately ruled that mcp.Registry is keyed per
// Runner/session, so mcpReg lives here permanently. Every remaining field is
// one-per-Runner runtime state (the loaded agent, its tools, its MCP sessions,
// its permission runtime, its fork cache, this turn's bookkeeping); moving them
// out could only produce a side table keyed by Runner, which is worse. See the
// R7/R8 note in docs/plan/TUI_FIRST_REFACTOR_TASKS.md.
//
// 33 methods (was 32): MCPRegistry() was added to fix a real regression an
// ultrareview pass caught -- Runner.loadLocked mirrors every MCP session into
// mcp.GlobalRegistry() through Registry.Mirror, which deliberately stores no
// session (so closing the process-wide mirror can never tear down a
// connection some other Runner still owns). FormatMCPRuntimeSnapshot read
// exclusively from that global mirror, so "/mcp tools" and "/mcp resources"
// silently showed nothing on every surface: GetSession always failed because
// the mirror never has a session to give back. The fix routes those calls
// through the caller's own Runner-scoped registry instead, which still holds
// the session -- and that registry has to reach the caller somehow, so
// Runner needed a read accessor for mcpReg where it previously had none.
//
// 34 methods (was 33): ConsolidateMemoriesNow(ctx, sessionID) was added so a
// caller that just wrote memory notes to disk can run one synchronous
// consolidation pass and report the real outcome. The thin wrapper exists
// because the pass lives on the Runner's pipeline (memPipeline +
// buildMemoryPipeline), and the alternative — the caller rebuilding a
// Pipeline from outside pkg/run — would duplicate the assembly the Runner
// owns. It is a wrapper over LaunchMemoryStartup's existing dependency, not
// new surface the Runner did not already have.
//
// 24 fields (was 22): mcpLoad and mcpHub are the MCP startup generation and its
// status fan-out, and they have the same standing as mcpReg — per-Runner
// runtime state that could only be moved into a side table keyed by Runner.
// mcpLoad is what keeps r.main unpublished until the tool table is whole (a
// load whose servers are still starting), and mcpHub re-points a surface's
// subscription when a config reload replaces that generation with a new one.
// closed records that the Runner was shut down, which is what stops a load
// still in flight from publishing into a dead Runner.
//
// 36 methods (was 34): Close() is the Runner's own shutdown (the primary Runner
// had no way to release its MCP sessions, so its children outlived it), and
// MCPStartup() hands out the MCP startup view. That view carries the six calls a
// surface needs — Wait, Snapshot, Progress, Subscribe, CancelOptional,
// RequiredFailures — as methods on MCPStartup rather than on Runner, so this
// baseline grows by two instead of by eight.
//
// 25 fields (was 24): primaryState bundles the published effective
// primary-model snapshot with the fail-closed runtime-health gate. Both are
// atomics on one value type, so the model-selection transaction owns exactly
// one Runner field instead of two, and a literal-constructed Runner stays
// usable.
//
// 41 methods (was 40): ConsolidateMemoryWorkspace is the migration's
// workspace-only consolidation entry — the mirror of ConsolidateMemoriesNow
// that skips the prune and the native-rollout stage-1 claims, so an import
// pays for exactly the notes it wrote.
//
// 26 fields (was 25): mcpAttempt numbers this Runner's MCP reconcile
// generations, so each one gets a generation id of its own and a failure is
// attributed to the conversation that asked for it — the session-open
// reconciliation that landed with it.
//
// 44 methods (was 41): OpenSession, LoadSession and ReconcileSessionMCP are
// the session lifecycle's three loads — open a conversation with its own
// model choice, take over a session another runtime served, and reconcile
// the MCP half alone when the conversation kept everything else. They ride
// the Runner because the load rebuild is the Runner's, and the landings
// made session-open reconcile instead of replay MCP.
//
// 40 methods (was 39): the image-input gate (ImageInputRefusal) is the
// session-model capability check read_file consults before handing the model
// pixels — it belongs to the Runner because only the Runner knows the
// session's model, and it must ride the same session selection every other
// model decision does.
//
// 39 methods (was 36): SetPrimaryModel, ResetPrimaryModel and LoadConfig are
// the transactional model/config operations every surface funnels through —
// the runner owns the config-pointer swap and the rollback, which callers
// previously did by hand (and got wrong: a discarded rollback error left a
// half-mutated runtime).
// 27 fields (was 26): sessionPerm is the applied-preset tracker (session
// permission preset persistence), a sync.Map so the row a turn already
// applied is not re-applied every turn.
//
// 45 methods (was 44): SessionPresetFor is the one shared reading of the
// conversation's approval preset (stored row, live preset, config default)
// the gateway and the TUI both show.
//
// 46 methods (was 45): ProjectType reads the conversation type this runtime
// serves — the type each session froze at birth (plan 145); every
// type-dependent branch in 146–153 goes through it instead of the project's
// current type.
//
// 28 fields (was 27): attemptLedger is the run's attempt ledger (plan 181).
// One instance serves the conversation chain, the compaction summary's chain
// and the image-refusal recorder, which is why it hangs off the Runner rather
// than off any one chain — a per-chain ledger would restart the call numbers
// every time a summary or a refusal ran between two chat calls.
//
// 29 fields (was 28): turnActivations is each conversation's in-flight turn's
// explicit skill activations, kept for the side questions (/btw) asked beside
// the turn (plan 556). It hangs off the Runner because the two parties are
// different callers of one Runner — the turn records when its skills load,
// the side request reads while the turn is still running — and no chain of
// the turn owns both; a stored row cannot hold it (the message is ephemeral
// by design, see TestExplicitSkillActivationMessageIsEphemeral).
const (
	runnerFields = 29
	// BatchBoundaryFor joins the surface with plans/216: the batch execution's
	// filesystem boundary is resolved where the runtime already resolves the
	// skill roots it names, and the turn environment (pkg/process) asks for it
	// through this one method rather than re-deriving the expression.
	// ContinuePlanReviewSubagent joins with 283: the "review it again" entry
	// that continues the previous plan-reviewer's own conversation — the
	// approval overlay's round, carrying its write scope and approval hook.
	runnerMethods = 48
)

func TestRunnerOnlyShrinks(t *testing.T) {
	root := findRepoRoot(t)
	dir := filepath.Join(root, "pkg", "run")
	fs := token.NewFileSet()
	pkgs, err := parser.ParseDir(fs, dir, func(info os.FileInfo) bool {
		return strings.HasSuffix(info.Name(), ".go") && !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg := pkgs["run"]
	if pkg == nil {
		t.Fatal("run package not found")
	}
	fields, methods := runnerShape(pkg)
	if fields > runnerFields {
		t.Fatalf("Runner has %d fields; baseline is %d", fields, runnerFields)
	}
	if methods > runnerMethods {
		t.Fatalf("Runner has %d exported methods; baseline is %d", methods, runnerMethods)
	}
}

func runnerShape(pkg *ast.Package) (int, int) {
	fields := 0
	methods := 0
	for _, file := range pkg.Files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if ok && gen.Tok == token.TYPE {
				for _, spec := range gen.Specs {
					typ, ok := spec.(*ast.TypeSpec)
					if !ok || typ.Name.Name != "Runner" {
						continue
					}
					st, ok := typ.Type.(*ast.StructType)
					if !ok {
						continue
					}
					for _, field := range st.Fields.List {
						if len(field.Names) == 0 {
							fields++
							continue
						}
						fields += len(field.Names)
					}
				}
			}
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !fn.Name.IsExported() || !isRunner(fn.Recv) {
				continue
			}
			methods++
		}
	}
	return fields, methods
}

func isRunner(recv *ast.FieldList) bool {
	if recv == nil || len(recv.List) != 1 {
		return false
	}
	typ := recv.List[0].Type
	if ptr, ok := typ.(*ast.StarExpr); ok {
		typ = ptr.X
	}
	id, ok := typ.(*ast.Ident)
	return ok && id.Name == "Runner"
}

func TestCacheBaselineCoversSupportedProviders(t *testing.T) {
	root := findRepoRoot(t)
	file, err := os.Open(filepath.Join(root, "pkg", "architecture", "testdata", "cache_baseline.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	report, err := architecture.LoadCacheReport(file)
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"anthropic": "anthropic/claude-opus-4-6",
		"openai":    "openai/gpt-5",
		// Measured on glm-5.3-flash (the cache-optimization pass's probe
		// model); re-record all five cases together if this ever moves.
		"zhipuai":  "zhipuai/glm-5.3-flash",
		"deepseek": "deepseek/deepseek-v4-pro",
		"kimi":     "moonshotai/kimi-k3",
		"alibaba":  "alibaba/qwen3.8-max",
	}
	for provider, model := range want {
		run, ok := report.Providers[provider]
		if !ok || run.Model != model {
			t.Fatalf("baseline %s = %#v, want model %q", provider, run, model)
		}
		for _, name := range []string{"long_tool_turn", "approval_resume", "compaction", "agent_switch", "subagent"} {
			if _, ok := run.Cases[name]; !ok {
				t.Fatalf("baseline %s misses case %q", provider, name)
			}
		}
	}
}

func TestCacheBaselineModelsExistInCatalog(t *testing.T) {
	data, err := llm.RepoModelsJSONForTest()
	if err != nil {
		t.Fatal(err)
	}
	cat, err := llm.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{
		"anthropic/claude-opus-4-6",
		"openai/gpt-5",
		"zhipuai/glm-5.3-flash",
		"deepseek/deepseek-v4-pro",
		"moonshotai/kimi-k3",
		"alibaba/qwen3.8-max",
	} {
		if _, ok := cat.LookupModel(model); !ok {
			t.Fatalf("catalog misses baseline model %q", model)
		}
	}
}

func TestGraphFixture(t *testing.T) {
	root := findRepoRoot(t)
	file, err := os.Open(filepath.Join(root, "pkg", "architecture", "testdata", "graph.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	graph, err := architecture.LoadGraph(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Packages) == 0 {
		t.Fatal("graph fixture has no packages")
	}
	for _, pkg := range graph.Packages {
		if pkg.Path == "" || pkg.LOC < 0 || pkg.FanIn < 0 || pkg.FanOut < 0 {
			t.Fatalf("invalid package snapshot: %#v", pkg)
		}
	}
	seen := make(map[string]struct{}, len(graph.Edges))
	for _, edge := range graph.Edges {
		if edge.From == "" || edge.To == "" {
			t.Fatal("graph fixture has an incomplete edge")
		}
		key := edge.From + "\x00" + edge.To
		if _, ok := seen[key]; ok {
			t.Fatalf("graph fixture repeats edge %q", key)
		}
		seen[key] = struct{}{}
	}
}

func TestCheckCache(t *testing.T) {
	base := architecture.CacheReport{Providers: map[string]architecture.CacheRun{
		"openai": {Model: "gpt-test", Cases: map[string]architecture.CacheUse{"normal": {Read: 60, Creation: 10, Input: 30}}},
	}}
	if err := architecture.CheckCache(base, base); err != nil {
		t.Fatal(err)
	}
	regressed := architecture.CacheReport{Providers: map[string]architecture.CacheRun{
		"openai": {Model: "gpt-test", Cases: map[string]architecture.CacheUse{"normal": {Read: 50, Creation: 10, Input: 40}}},
	}}
	if err := architecture.CheckCache(base, regressed); err == nil {
		t.Fatal("regression was accepted")
	}
}

func TestCheckCacheRejectsMissingCase(t *testing.T) {
	base := architecture.CacheReport{Providers: map[string]architecture.CacheRun{
		"openai": {Model: "gpt-test", Cases: map[string]architecture.CacheUse{"normal": {Read: 1, Input: 1}}},
	}}
	current := architecture.CacheReport{Providers: map[string]architecture.CacheRun{
		"openai": {Model: "gpt-test", Cases: map[string]architecture.CacheUse{"other": {Read: 1, Input: 1}}},
	}}
	if err := architecture.CheckCache(base, current); err == nil {
		t.Fatal("missing case was accepted")
	}
}

// TestLLMRootDoesNotImportProviderSDKs enforces C10: pkg/llm is Layer 0, the
// package everything else builds on, and it must not drag vendor SDKs into its
// dependency closure. It used to type-assert against *openaiclient.APIError,
// *openaigo.Error and *anthropicapi.Error to classify provider failures, which
// put all three SDKs (42 packages) into `go list -deps ./pkg/llm`. Provider
// packages now normalize their own SDK's error into llm.APIError at the
// boundary, so that knowledge lives with the SDK that produced it.
//
// The check is deliberately non-recursive: pkg/llm/anthropic and
// pkg/llm/openai are exactly the places that may import these SDKs, and a
// recursive walk would forbid the thing the fix depends on. pkg/llm's own
// files import no forebrain package at all, so checking them directly is the
// whole closure -- an SDK could only get back in by being imported here.
//
// Test files are included: a provider error is now constructible only where
// its SDK is, so a test needing one belongs in the provider package too.
func TestLLMRootDoesNotImportProviderSDKs(t *testing.T) {
	root := findRepoRoot(t)
	dir := filepath.Join(root, "pkg", "llm")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{
		"github.com/anthropics/anthropic-sdk-go",
		"github.com/openai/openai-go",
		"github.com/sashabaranov/go-openai",
	}
	var checked int
	var violations []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, imp := range file.Imports {
			got := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if got == bad || strings.HasPrefix(got, bad+"/") {
					violations = append(violations, path+" imports "+got)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatalf("no Go files found in %s; the guard would pass vacuously", dir)
	}
	if len(violations) > 0 {
		t.Fatalf("pkg/llm (Layer 0) must not import a provider SDK; normalize the error in pkg/llm/<provider> instead:\n%s",
			strings.Join(violations, "\n"))
	}
}

// TestOpenAIAdapterTreeDoesNotImportLegacySDK forbids the retired
// sashabaranov/go-openai module anywhere in the OpenAI adapter tree —
// production and test files alike. pkg/llm/openai is the one adapter allowed
// to talk to an OpenAI SDK, and it now speaks only the official openai-go
// (Responses and Chat Completions together); a second SDK creeping back into
// a compat file or its tests would split request/stream/error behaviour again.
// The root-only TestLLMRootDoesNotImportProviderSDKs above guards the other
// direction (pkg/llm itself importing no SDK), so the two checks answer
// different questions and neither replaces the other.
func TestOpenAIAdapterTreeDoesNotImportLegacySDK(t *testing.T) {
	root := findRepoRoot(t)
	dir := filepath.Join(root, "pkg", "llm", "openai")
	const legacy = "github.com/sashabaranov/go-openai"
	var checked int
	var violations []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		checked++
		for _, imp := range file.Imports {
			got := strings.Trim(imp.Path.Value, `"`)
			if got == legacy || strings.HasPrefix(got, legacy+"/") {
				violations = append(violations, path+" imports "+got)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatalf("no Go files found under %s; the guard would pass vacuously", dir)
	}
	if len(violations) > 0 {
		t.Fatalf("pkg/llm/openai must import only the official OpenAI SDK; the legacy SDK may not return:\n%s",
			strings.Join(violations, "\n"))
	}
}

// TestNoDuplicateImportsWithinAFile forbids importing the same package twice in
// one file, once bare and once aliased.
//
// Go permits it, so nothing else catches it. It arrived here mechanically: the
// file-consolidation pass merged files that had each imported a package under a
// different name, and both spellings survived the merge. The result was 18
// duplicate imports across 16 files, including pkg/run/config.go referring to
// pkg/llm/openai as both "openai" and "openaillm" within the same function.
//
// It is worth a guard rather than a one-time cleanup because the cost is not
// cosmetic: two names for one package makes call sites look like they reach
// different dependencies, and it hides which local variables shadow a package
// name -- three of the sixteen files turned out to have locals named tool, run
// and state doing exactly that.
func TestNoDuplicateImportsWithinAFile(t *testing.T) {
	root := findRepoRoot(t)
	var checked int
	var violations []string
	for _, dir := range []string{"pkg", "cmd", "internal"} {
		base := filepath.Join(root, dir)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			checked++
			seen := map[string][]string{}
			for _, spec := range file.Imports {
				importPath := strings.Trim(spec.Path.Value, `"`)
				name := "<bare>"
				if spec.Name != nil {
					name = spec.Name.Name
				}
				seen[importPath] = append(seen[importPath], name)
			}
			for importPath, names := range seen {
				if len(names) > 1 {
					rel, relErr := filepath.Rel(root, path)
					if relErr != nil {
						rel = path
					}
					violations = append(violations,
						rel+" imports "+importPath+" as "+strings.Join(names, " and "))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Fatal("no Go files walked; the guard would pass vacuously")
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("a package must be imported at most once per file:\n%s", strings.Join(violations, "\n"))
	}
}

// TestImportsAreGroupedStdlibFirst enforces the grouping gofmt does not: a file
// may have at most one standard-library group followed by at most one group of
// everything else, which is what goimports produces by default.
//
// gofmt sorts within a group but never moves an import between groups, so a
// stdlib import stranded among third-party ones stays there forever and no
// existing check notices. Merging files during the consolidation pass
// concatenated their import blocks, which left 169 of 530 files with mixed
// groups -- pkg/tui/render.go had encoding/json, log/slog, path/filepath and
// unicode/utf8 sitting among the third-party imports.
//
// The convention is the repo's own: 360 files already had exactly this shape.
func TestImportsAreGroupedStdlibFirst(t *testing.T) {
	root := findRepoRoot(t)
	var checked int
	var violations []string
	for _, dir := range []string{"pkg", "cmd", "internal"} {
		base := filepath.Join(root, dir)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			block := importBlock(string(src))
			if block == "" {
				return nil
			}
			checked++
			var shape []string
			for _, group := range strings.Split(block, "\n\n") {
				kind := importGroupKind(group)
				if kind != "" {
					shape = append(shape, kind)
				}
			}
			ok := len(shape) == 1 && (shape[0] == "std" || shape[0] == "ext")
			ok = ok || (len(shape) == 2 && shape[0] == "std" && shape[1] == "ext")
			if !ok {
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil {
					rel = path
				}
				violations = append(violations, rel+" has groups "+strings.Join(shape, " | "))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Fatal("no import blocks walked; the guard would pass vacuously")
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("imports must be one stdlib group then one group for everything else (run goimports):\n%s",
			strings.Join(violations, "\n"))
	}
}

// importBlock returns the body of the file's parenthesized import block, or ""
// when it has none. Single-line imports carry no grouping to check.
func importBlock(src string) string {
	start := strings.Index(src, "\nimport (\n")
	if start < 0 {
		return ""
	}
	start += len("\nimport (\n")
	end := strings.Index(src[start:], "\n)")
	if end < 0 {
		return ""
	}
	return src[start : start+end]
}

// importGroupKind reports whether a group holds only standard-library imports
// ("std"), only others ("ext"), both ("ext+std"), or no imports at all ("").
// A path whose first segment carries a dot is a domain, hence not stdlib.
func importGroupKind(group string) string {
	var std, ext bool
	for _, line := range strings.Split(group, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		open := strings.Index(line, `"`)
		closeIdx := strings.LastIndex(line, `"`)
		if open < 0 || closeIdx <= open {
			continue
		}
		path := line[open+1 : closeIdx]
		if strings.Contains(strings.Split(path, "/")[0], ".") {
			ext = true
		} else {
			std = true
		}
	}
	switch {
	case std && ext:
		return "ext+std"
	case std:
		return "std"
	case ext:
		return "ext"
	}
	return ""
}

// goFilesUnder returns every .go file under the repo's source directories,
// as paths relative to root.
func goFilesUnder(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{"pkg", "cmd", "internal"} {
		base := filepath.Join(root, dir)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			out = append(out, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(out) == 0 {
		t.Fatal("no Go files found; the guards over them would pass vacuously")
	}
	return out
}

// TestFileNamesHaveAtMostTwoUnderscores enforces the owner's naming rule: a
// file name may contain at most two underscores, counted on the whole name
// including a test file's _test suffix, so chat_session_slash_handlers.go and
// session_store_paged_test.go are out while chat_session.go and
// session_store_test.go are in.
//
// The cap is what forces a name to describe one thing. A file that needs a
// fourth word is a file holding a fourth concern, and renaming it is not the
// fix -- splitting it, or moving the concern to the file that owns it, is.
// Counting the suffix matters because a test file is named after its
// production file: letting _test eat one of the two underscores would allow a
// three-word production name through the test file's name instead.
func TestFileNamesHaveAtMostTwoUnderscores(t *testing.T) {
	root := findRepoRoot(t)
	var violations []string
	for _, rel := range goFilesUnder(t, root) {
		name := strings.TrimSuffix(filepath.Base(rel), ".go")
		if n := strings.Count(name, "_"); n > 2 {
			violations = append(violations, fmt.Sprintf("%s (%d underscores)", rel, n))
		}
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("file names may contain at most two underscores:\n%s", strings.Join(violations, "\n"))
	}
}

// TestTestFilesCorrespondToProductionFiles enforces the owner's rule that a
// unit-test file is named after the production file it covers: X_test.go must
// sit beside X.go.
//
// One production file therefore has at most one test file, and a package can
// never hold more test files than production files -- both follow from the
// naming rule rather than needing separate counting. It also rules out the
// shape this repo had in pkg/tool, where file_unix_test.go and
// file_windows_test.go existed with no production file of either name, purely
// to vary one boolean by build tag.
func TestTestFilesCorrespondToProductionFiles(t *testing.T) {
	root := findRepoRoot(t)
	production := map[string]bool{}
	var tests []string
	for _, rel := range goFilesUnder(t, root) {
		if strings.HasSuffix(rel, "_test.go") {
			tests = append(tests, rel)
			continue
		}
		production[rel] = true
	}
	var violations []string
	for _, rel := range tests {
		if !declaresTestEntryPoint(t, filepath.Join(root, rel)) {
			// A file that declares no Test/Benchmark/Fuzz/Example/TestMain is a
			// package-level test helper (a platform split of a helper, for
			// example), not the unit-test file of a production file.
			continue
		}
		want := strings.TrimSuffix(rel, "_test.go") + ".go"
		if !production[want] {
			violations = append(violations, rel+" has no "+filepath.Base(want)+" beside it")
		}
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("every test file must be named after the production file it covers:\n%s",
			strings.Join(violations, "\n"))
	}
}

// declaresTestEntryPoint reports whether the file declares a function the
// testing package treats as an entry point: TestX, BenchmarkX, FuzzX,
// ExampleX or TestMain. A helper-only file answers false.
func declaresTestEntryPoint(t *testing.T, path string) bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		name := fn.Name.Name
		for _, prefix := range []string{"Test", "Benchmark", "Fuzz", "Example"} {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		}
	}
	return false
}

// TestSurfacesGetToolStateFromTheEnvironment enforces the call-site half of R4:
// a surface asks the composition root which tool state this process uses, and
// never reaches through the Runner to find out.
//
// "Which tool state does this process use" is a composition question. The
// Runner still builds the state during Load, because registering tools, MCP
// servers and skills is execution setup, but routing every caller through
// Environment.Tools() is what lets the Runner eventually stop being the answer
// -- which is R4's actual goal. Twenty-nine production call sites already go
// through the environment; this stops the thirtieth from going back.
//
// pkg/run owns the field and pkg/process implements Tools() on top of it, so
// both are exempt. Test files are exempt too: a test that builds a bare Runner
// with no Environment around it has no composition root to ask.
func TestSurfacesGetToolStateFromTheEnvironment(t *testing.T) {
	root := findRepoRoot(t)
	var checked int
	var violations []string
	for _, rel := range goFilesUnder(t, root) {
		if strings.HasSuffix(rel, "_test.go") {
			continue
		}
		if strings.HasPrefix(rel, "pkg/run/") || strings.HasPrefix(rel, "pkg/process/") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for i, line := range strings.Split(string(src), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			if strings.Contains(line, "Runner.Tools()") {
				violations = append(violations, fmt.Sprintf("%s:%d reaches through the Runner for tool state", rel, i+1))
			}
		}
	}
	if checked == 0 {
		t.Fatal("no production files walked outside run/process; the guard would pass vacuously")
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("surfaces must call Environment.Tools() instead:\n%s", strings.Join(violations, "\n"))
	}
}

// noImporterExempt lists the packages allowed to have no importer anywhere in
// the module. Only this one qualifies: it is the guard package itself, so
// anything importing it would be a package asserting on its own architecture.
var noImporterExempt = map[string]struct{}{
	"github.com/forebrain-harness/forebrain-harness/pkg/architecture": {},
}

// TestEveryPackageHasAnImporter is P10-7's "无 importer 包" threshold, enforced
// rather than only reported: a package nothing imports is dead weight that the
// fan-out budgets are still paying for, and the refactor has
// deleted several of exactly that shape (jobs, reviewrt, shellargv, contextmap).
//
// Importers are counted across the whole module including _test.go files, so a
// package that exists only to serve tests (testutil) counts as imported, while
// the surfaces count through cmd/forebrain.
func TestEveryPackageHasAnImporter(t *testing.T) {
	root := findRepoRoot(t)
	const modulePrefix = "github.com/forebrain-harness/forebrain-harness/"

	pkgs := map[string]struct{}{}
	imported := map[string]struct{}{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name != "." && (name == "node_modules" || name == "frontend" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, rerr := filepath.Rel(root, filepath.Dir(path))
		if rerr != nil {
			return rerr
		}
		if strings.HasPrefix(rel, "pkg/") {
			pkgs[modulePrefix+filepath.ToSlash(rel)] = struct{}{}
		}
		file, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if perr != nil {
			return perr
		}
		self := modulePrefix + filepath.ToSlash(rel)
		for _, imp := range file.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			// A package importing itself is impossible in Go, but a _test.go
			// file in the same directory names its own package when it is an
			// external test (foo_test), which would otherwise count as an
			// importer of itself.
			if p != self {
				imported[p] = struct{}{}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var orphans []string
	for p := range pkgs {
		if _, ok := noImporterExempt[p]; ok {
			continue
		}
		if _, ok := imported[p]; !ok {
			orphans = append(orphans, p)
		}
	}
	sort.Strings(orphans)
	if len(orphans) > 0 {
		t.Fatalf("packages with no importer anywhere in the module (delete them or use them):\n%s",
			strings.Join(orphans, "\n"))
	}
}

// Every way a shipped forebrain is built has to compile SQLite's FTS5 module in.
//
// Memory search declares an FTS5 virtual table as part of the state schema, so
// a binary built without the tag does not merely lose ranking — it cannot open
// the state database at all, and the failure appears only at runtime, on the
// user's machine, long after the build that caused it. The build tag is the
// kind of thing three separate release paths forget one at a time, so the rule
// is checked here instead of remembered.
func TestEveryReleaseBuildCompilesFTS5(t *testing.T) {
	root := findRepoRoot(t)
	for _, file := range []string{
		"Makefile",
		"Dockerfile",
		filepath.Join("npm", "scripts", "build-platform-packages.sh"),
	} {
		path := filepath.Join(root, file)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		text := string(data)
		if !strings.Contains(text, "go build") {
			continue
		}
		if !strings.Contains(text, "-tags fts5") {
			t.Fatalf("%s builds forebrain without -tags fts5; the shipped binary would have no FTS5 and could not open the state database", file)
		}
	}
}

// Every way a shipped forebrain is built has to install the word-segmentation
// dictionaries beside the binary.
//
// They are not compiled in: memory search reads them from dict/ next to the
// executable, so a release path that builds the binary and forgets them ships
// a forebrain whose memory search fails the first time it meets Chinese or
// Japanese — on the user's machine, long after the build. Like the FTS5 tag,
// the step is checked here instead of remembered.
func TestEveryReleaseBuildInstallsTheDictionaries(t *testing.T) {
	root := findRepoRoot(t)
	for _, file := range []string{
		"Makefile",
		"Dockerfile",
		filepath.Join("npm", "scripts", "build-platform-packages.sh"),
	} {
		data, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		text := string(data)
		if strings.Contains(text, "go build") && !strings.Contains(text, "install-dictionary.sh") {
			t.Fatalf("%s builds forebrain without installing its dictionaries (scripts/install-dictionary.sh); the shipped memory search could not segment text", file)
		}
	}
}

// The configuration write contract (plans 187/188): the state database is the
// one place a running process stores configuration and credentials. The
// guards below are the friction that makes a regression loud — a new surface
// that writes forebrain.yaml, or a package that writes a credential file
// behind the storage port's back, turns one of them red.

// bannedCallScan reports the calls to any of banned in src, by enclosing
// function name and callee. It exists as a plain function so its red case can
// be proven on a synthetic source instead of by leaving a violation in the
// tree.
func bannedCallScan(t *testing.T, filename string, src []byte, banned map[string]bool) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", filename, err)
	}
	var hits []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := calleeName(call)
			// A banned entry may name the call in full (appcfg.Save) or by
			// its bare identifier (ProviderAPIKeyConfigReference), which then
			// matches every qualifier the call site happens to use.
			last := name
			if i := strings.LastIndex(name, "."); i >= 0 {
				last = name[i+1:]
			}
			if banned[name] || banned[last] {
				hits = append(hits, fn.Name.Name+" calls "+name)
			}
			return true
		})
	}
	return hits
}

// calleeName renders a call's target as pkg.Func or Func.
func calleeName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		if pkg, ok := fn.X.(*ast.Ident); ok {
			return pkg.Name + "." + fn.Sel.Name
		}
		return fn.Sel.Name
	}
	return ""
}

// TestRuntimeCodeDoesNotWriteTheConfigFile pins the first guard: no runtime
// surface writes forebrain.yaml any more. The legacy import's one rewrite and
// the migration tool are the documented exceptions; everything else goes
// through ConfigStore.UpdateSection, which is what makes a change effective
// on the next turn rather than immediately.
func TestRuntimeCodeDoesNotWriteTheConfigFile(t *testing.T) {
	root := findRepoRoot(t)
	banned := map[string]bool{"appcfg.Save": true, "config.Save": true}
	var violations []string
	for _, dir := range []string{"pkg/gateway", "pkg/tui", "pkg/process"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			rel, _ := filepath.Rel(root, path)
			for _, hit := range bannedCallScan(t, rel, src, banned) {
				violations = append(violations, rel+": "+hit)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("runtime code writes the configuration file (use ConfigStore.UpdateSection):\n%s",
			strings.Join(violations, "\n"))
	}
}

// TestNothingBuildsDotEnvKeyReferences pins the second guard: the .env write
// path is gone, so a plaintext provider key lands in the agents section
// instead of being turned into a ${ENV} reference. Reading .env is still
// allowed — a user's own file is merged at compose time.
func TestNothingBuildsDotEnvKeyReferences(t *testing.T) {
	root := findRepoRoot(t)
	banned := map[string]bool{
		"ProviderAPIKeyConfigReference": true,
		"writeEnvReference":             true,
		"apiKeyConfigReference":         true,
	}
	var violations []string
	for _, dir := range []string{"pkg", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			rel, _ := filepath.Rel(root, path)
			for _, hit := range bannedCallScan(t, rel, src, banned) {
				violations = append(violations, rel+": "+hit)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("code builds a .env key reference (store the plaintext key instead):\n%s",
			strings.Join(violations, "\n"))
	}
}

// TestCredentialPackagesWriteFilesOnlyInTheStoreDefault pins the third guard:
// the three Layer 0 credential packages may write their file only as the
// store's default implementation. Any other function touching the file means
// a code path bypassed the installed store — the one thing plan 188's switch
// must not allow, since the database is the only source after it.
func TestCredentialPackagesWriteFilesOnlyInTheStoreDefault(t *testing.T) {
	root := findRepoRoot(t)
	cases := []struct {
		dir      string
		banned   map[string]bool
		allow    map[string]bool
		describe string
	}{
		{
			dir:    "pkg/llm/openai",
			banned: map[string]bool{"os.CreateTemp": true, "os.WriteFile": true},
			// Save is the explicit-path file writer; SaveStoredCredentials is
			// the store default. Nothing else writes a login file.
			allow: map[string]bool{"Save": true, "SaveStoredCredentials": true},
		},
		{
			dir:    "pkg/llm/opencode",
			banned: map[string]bool{"os.CreateTemp": true, "os.WriteFile": true},
			allow:  map[string]bool{"Save": true, "SaveStoredCredentials": true},
		},
	}
	var violations []string
	for _, c := range cases {
		err := filepath.WalkDir(filepath.Join(root, c.dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			rel, _ := filepath.Rel(root, path)
			for _, hit := range bannedCallScan(t, rel, src, c.banned) {
				if c.allow[strings.SplitN(hit, " calls ", 2)[0]] {
					continue
				}
				violations = append(violations, rel+": "+hit+" (outside the store default)")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", c.dir, err)
		}
	}

	// pkg/mcp writes many project files; the credential overlay tree is the
	// one this guard owns, so only a writer that also names oauthOverlayPath
	// is in scope.
	mcpRoot := filepath.Join(root, "pkg", "mcp")
	err := filepath.WalkDir(mcpRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		rel, _ := filepath.Rel(root, path)
		for _, hit := range overlayWriters(src) {
			if hit == "SaveStoredOAuth" {
				continue
			}
			violations = append(violations, rel+": "+hit+" writes the credential overlay tree")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk pkg/mcp: %v", err)
	}

	if len(violations) > 0 {
		t.Fatalf("credential files written outside the storage port:\n%s", strings.Join(violations, "\n"))
	}
}

// overlayWriters names the functions in src that both reach the overlay path
// helper and write a file.
func overlayWriters(src []byte) []string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "src.go", src, 0)
	if err != nil {
		return nil
	}
	var out []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		reachesPath, writesFile := false, false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch calleeName(call) {
			case "oauthOverlayPath":
				reachesPath = true
			case "os.WriteFile":
				writesFile = true
			}
			return true
		})
		if reachesPath && writesFile {
			out = append(out, fn.Name.Name)
		}
	}
	return out
}

// TestConfigWriteGuardsCatchViolations proves the guards above are not
// vacuous: the same scanners, run over source that does violate the rules,
// report the violation.
func TestConfigWriteGuardsCatchViolations(t *testing.T) {
	configWrite := []byte(`package gateway

func saveIt(root string) error {
	return appcfg.Save(root, nil)
}
`)
	hits := bannedCallScan(t, "synthetic.go", configWrite, map[string]bool{"appcfg.Save": true, "config.Save": true})
	if len(hits) != 1 || hits[0] != "saveIt calls appcfg.Save" {
		t.Fatalf("config-file guard did not catch the violation: %v", hits)
	}

	envRef := []byte(`package gateway

func keyFor(home, provider, key string) string {
	ref, _ := process.ProviderAPIKeyConfigReference(home, provider, key)
	return ref
}
`)
	hits = bannedCallScan(t, "synthetic.go", envRef, map[string]bool{"ProviderAPIKeyConfigReference": true})
	if len(hits) != 1 || hits[0] != "keyFor calls process.ProviderAPIKeyConfigReference" {
		t.Fatalf(".env reference guard did not catch the violation: %v", hits)
	}

	credentialWrite := []byte(`package openai

func sneak(path string, raw []byte) error {
	return os.WriteFile(path, raw, 0o600)
}
`)
	hits = bannedCallScan(t, "synthetic.go", credentialWrite, map[string]bool{"os.WriteFile": true, "os.CreateTemp": true})
	if len(hits) != 1 || hits[0] != "sneak calls os.WriteFile" {
		t.Fatalf("credential-file guard did not catch the violation: %v", hits)
	}

	overlay := []byte(`package mcp

func sneakOverlay(home string) error {
	return os.WriteFile(oauthOverlayPath(home, "", "srv"), nil, 0o600)
}
`)
	if got := overlayWriters(overlay); len(got) != 1 || got[0] != "sneakOverlay" {
		t.Fatalf("overlay guard did not catch the violation: %v", got)
	}
}

// engineLogPackages are the packages whose log calls run inside a turn: they
// hold the context a conversation's identity travels on, and none of them
// passed it to slog.
var engineLogPackages = []string{"run", "turn", "assembly", "llm", "tool"}

// slogLevelsWithoutContext are the slog entry points that take a context in
// their ...Context form, which is the form a function holding one must use.
var slogLevelsWithoutContext = map[string]bool{
	"Debug": true, "Info": true, "Warn": true, "Error": true,
}

// TestEngineLogsCarryContext keeps the engine's records attributable: a
// function that has a context.Context in hand must log through it, so the
// record carries the session, run, project and agent 284's scope reader takes
// from that context.
//
// Before this guard, not one of the repository's 325 slog calls used the
// Context form: 22 hand-wrote a session attribute and the rest said nothing
// about whose work they described. The legitimate exception is a function
// whose own parameter list has no context — giving it one only to reach the
// log would reshape code that has no other use for it, so those calls stay
// bare. They are counted and logged, not failed: the guard's job is to stop
// the number growing, and the next session starts from the number it prints.
func TestEngineLogsCarryContext(t *testing.T) {
	root := findRepoRoot(t)
	fset := token.NewFileSet()
	var files, ctxFunctions, bare int
	var violations []string
	for _, pkg := range engineLogPackages {
		dir := filepath.Join(root, "pkg", pkg)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") ||
				strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			files++
			rel := entry.Name()
			if relPath, relErr := filepath.Rel(root, path); relErr == nil {
				rel = relPath
			}
			// Every function — declared or a literal — is judged by its own
			// parameter list, so a closure that captures an outer context is
			// not credited with it.
			ast.Inspect(file, func(node ast.Node) bool {
				var body *ast.BlockStmt
				var params *ast.FieldList
				switch fn := node.(type) {
				case *ast.FuncDecl:
					body, params = fn.Body, fn.Type.Params
				case *ast.FuncLit:
					body, params = fn.Body, fn.Type.Params
				default:
					return true
				}
				if body == nil || params == nil {
					return true
				}
				ctxNames := contextParamNames(params)
				calls := bareSlogCalls(fset, body, rel)
				if len(ctxNames) > 0 {
					ctxFunctions++
					for _, call := range calls {
						violations = append(violations, call+" — reachable from "+ctxNames[0])
					}
					return true
				}
				bare += len(calls)
				return true
			})
		}
	}
	if files == 0 || ctxFunctions == 0 {
		t.Fatal("nothing was walked, or no function takes a context; the guard would pass vacuously")
	}
	t.Logf("checked %d files: %d functions hold a context, %d calls break the rule, %d bare calls remain in functions without one",
		files, ctxFunctions, len(violations), bare)
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("a function holding a context must log through it (slog.<Level>Context):\n%s",
			strings.Join(violations, "\n"))
	}
}

// contextParamNames is the names a parameter list gives its context.Context
// parameters, so a violation can name the one the call site should pass.
func contextParamNames(params *ast.FieldList) []string {
	var names []string
	for _, field := range params.List {
		if !isContextType(field.Type) {
			continue
		}
		for _, name := range field.Names {
			names = append(names, name.Name)
		}
	}
	return names
}

// isContextType reports whether a parameter is written context.Context.
func isContextType(expr ast.Expr) bool {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "context" && selector.Sel.Name == "Context"
}

// bareSlogCalls lists one body's positional slog calls as "file:line slog.Level".
// Nested function literals are skipped: the walk visits each of them on its
// own, with its own parameter list.
func bareSlogCalls(fset *token.FileSet, body *ast.BlockStmt, rel string) []string {
	var calls []string
	ast.Inspect(body, func(node ast.Node) bool {
		if node != body {
			if _, ok := node.(*ast.FuncLit); ok {
				return false
			}
		}
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := selector.X.(*ast.Ident)
		if !ok || pkg.Name != "slog" || !slogLevelsWithoutContext[selector.Sel.Name] {
			return true
		}
		calls = append(calls, fmt.Sprintf("%s:%d slog.%s", rel, fset.Position(call.Pos()).Line, selector.Sel.Name))
		return true
	})
	return calls
}

// TestOnlyTheEngineWritesTurnRecords keeps turn records a single write point:
// the engine (pkg/turn) is the only writer of kind="turn" records, so the
// terminal and the web cannot drift into two shapes for the same fact again
// (plan 307 found exactly that — nine terminal writes, no gateway ones).
//
// The two exceptions are terminal facts the engine cannot know, and each is
// matched by file and message, never by freeing a whole file: a "turn started"
// added next to an allowed "turn failed" is still a violation.
var turnRecordExceptions = map[string]string{
	// A skill that failed to load ends the turn before Submit, so the engine
	// never saw this turn; this call is the only record of it.
	"pkg/tui/chat_session.go": "turn failed",
	// Re-attaching this surface to a run that is already going is the
	// terminal's own UI state; the engine has no matching fact.
	"pkg/tui/chat_turn.go": "turn resumed",
}

func TestOnlyTheEngineWritesTurnRecords(t *testing.T) {
	root := findRepoRoot(t)
	fset := token.NewFileSet()
	var violations []string
	emitCalls := 0
	err := filepath.WalkDir(filepath.Join(root, "pkg"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return perr
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := selector.X.(*ast.Ident)
			if !ok || pkg.Name != "telemetry" || selector.Sel.Name != "Emit" {
				return true
			}
			emitCalls++
			if len(call.Args) < 4 {
				violations = append(violations, fmt.Sprintf("%s:%d — malformed Emit", rel, fset.Position(call.Pos()).Line))
				return true
			}
			if literalString(call.Args[2]) != "turn" {
				return true
			}
			msg := literalString(call.Args[3])
			if strings.HasPrefix(rel, "pkg/turn/") {
				return true
			}
			if allowed, ok := turnRecordExceptions[rel]; ok && allowed == msg {
				return true
			}
			violations = append(violations, fmt.Sprintf("%s:%d — %q", rel, fset.Position(call.Pos()).Line, msg))
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if emitCalls == 0 {
		t.Fatal("no telemetry.Emit call was walked; the guard would pass vacuously")
	}
	t.Logf("walked every non-test file under pkg/: %d telemetry.Emit calls, %d turn-record violations", emitCalls, len(violations))
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("turn records have one writer, the engine (pkg/turn.Submit); a surface must not write its own:\n%s",
			strings.Join(violations, "\n"))
	}
}

// literalString reads a string literal argument; anything else (a variable, a
// constant reference) reports "", which the caller treats as not the literal
// being looked for.
func literalString(expr ast.Expr) string {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	value, err := strconv.Unquote(lit.Value)
	if err != nil {
		return ""
	}
	return value
}
