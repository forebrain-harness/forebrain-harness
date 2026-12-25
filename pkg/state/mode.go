package state

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Mode string

const (
	ModeAgent Mode = "agent"
	ModePlan  Mode = "plan"
)

func CoerceMode(raw string) Mode {
	return normalizeMode(Mode(strings.TrimSpace(raw)))
}

type State struct {
	Mode          Mode   `json:"mode"`
	Phase         string `json:"phase,omitempty"`
	PrePlanMode   Mode   `json:"pre_plan_mode,omitempty"`
	PlanTurnCount int    `json:"plan_turn_count,omitempty"`
	// HasExitedPlan is set true when exit_plan_mode runs, and cleared when
	// enter_plan_mode runs. It lets enter_plan_mode detect a re-entry (user
	// previously exited plan mode and is coming back) and treat it as a fresh
	// planning episode rather than a silent continuation.
	HasExitedPlan bool `json:"has_exited_plan,omitempty"`
	// PlanKeptOnly is set when the user approved a plan as the deliverable
	// itself ("keep the plan only"): the session left plan mode without carrying
	// the plan out, so nothing should nudge it to implement the plan. Entering
	// plan mode again clears it.
	PlanKeptOnly bool `json:"plan_kept_only,omitempty"`
	// PlanHandOff records that the user handed the plan's implementation to
	// another model: the session left plan mode with the main agent as the
	// tech lead and one executor subagent to dispatch on this row. Entering
	// plan mode again clears it.
	PlanHandOff *PlanHandOff `json:"plan_hand_off,omitempty"`
	// PlanFiles are the absolute paths of the plan files THIS conversation
	// authored in the project's plans/ directory during the current planning
	// episode. The project plans/ directory is shared with the improve skill
	// and other conversations; ownership — not "newest in the directory" — is
	// what makes a plan this conversation's current plan, so approval, review
	// and execution never pick up another writer's file. README.md is the
	// shared index, never a phase: it is not recorded here. Cleared when
	// enter_plan_mode starts a fresh episode (agent -> plan); a plan -> plan
	// transition keeps the episode's ownership.
	PlanFiles []string `json:"plan_files,omitempty"`
	UpdatedAt int64    `json:"updated_at,omitempty"`
}

// PlanHandOff is the model row a hand-off named (owner 2026-11-10). The row id
// is the identity — the same provider/model may be configured twice — and it
// is what the dispatch later resolves; the pair travels along for records and
// display.
type PlanHandOff struct {
	ModelID  string `json:"model_id,omitempty"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Effort is the reasoning level the user picked for the executor subagent,
	// empty when they picked none and the row's own configuration decides. A
	// mode file written before the picker had a second screen decodes with "".
	Effort string `json:"effort,omitempty"`
	// InPlace records that the hand-off runs in place: the project root was
	// outside any git repository when the user approved, so the executor
	// works directly in the project directory — no worktree, branch or
	// commit. A mode file written before the field existed decodes with
	// false, which is right: those hand-offs could only be approved inside
	// a repository.
	InPlace bool `json:"in_place,omitempty"`
}

func modePath(home, sessionID string) string {
	return filepath.Join(home, "state", "modes", sessionFileStem(sessionID)+".json")
}

func Get(home, sessionID string) (State, error) {
	p := modePath(home, sessionID)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return State{Mode: ModeAgent}, nil
		}
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		// A mode file we cannot parse names no mode we can honour, and an
		// unreadable mode must never lock the user inside plan mode: it fails
		// toward agent. Writes are atomic now, so a bad file is outside damage
		// rather than a half-written Set, and this log line is how it surfaces.
		slog.Warn("session mode file is corrupt; treating the session as agent", "path", p)
		return State{Mode: ModeAgent}, nil
	}
	if st.Mode == "" {
		st.Mode = ModeAgent
	}
	st.Mode = normalizeMode(st.Mode)
	return st, nil
}

func Set(home, sessionID string, st State) error {
	p := modePath(home, sessionID)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	st.UpdatedAt = time.Now().Unix()
	if st.Mode == "" {
		st.Mode = ModeAgent
	}
	st.Mode = normalizeMode(st.Mode)
	if strings.TrimSpace(string(st.PrePlanMode)) != "" {
		st.PrePlanMode = normalizeMode(st.PrePlanMode)
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, append(b, '\n'), 0o600)
}

// writeFileAtomic replaces path with data the same way pkg/run/image_source.go
// does: write a sibling temp file, fsync, then rename over the target, so a
// reader never sees a half-written file and a crash never truncates it.
//
// The temp file sits in the target's own directory, so the rename stays on one
// filesystem and is atomic; any failure removes it before returning.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, perm)
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// Switch changes a session's mode while preserving the bookkeeping the
// plan-mode flow depends on, and returns the stored state.
//
// Every surface that flips the mode — the TUI hotkey, /plan, /agent, the
// gateway, an approval landing — must use this rather than Set with a freshly
// built State. Set overwrites the whole record, so those callers were erasing
// PrePlanMode (the mode exit_plan_mode restores) and HasExitedPlan (what makes
// the next enter_plan_mode recognize a re-entry and re-read the existing plan
// instead of overwriting it).
//
// Entering plan mode stashes the mode being left and clears the exited flag;
// leaving plan mode restores the phase and records that the session has exited,
// so leaving by hotkey and leaving by exit_plan_mode are the same transition.
func Switch(home, sessionID string, mode Mode) (State, error) {
	cur, err := Get(home, sessionID)
	if err != nil {
		cur = State{Mode: ModeAgent}
	}
	next := cur
	next.Mode = normalizeMode(mode)
	next.PlanTurnCount = 0
	if next.Mode == ModePlan {
		next.Phase = "plan"
		if cur.Mode != ModePlan {
			next.PrePlanMode = normalizeMode(cur.Mode)
			// A fresh episode owns no plan files yet: agent -> plan (including
			// a re-entry) starts a new set, and the earlier files stay on disk
			// with their README rows, just no longer this conversation's. A
			// plan -> plan transition keeps the episode's ownership, so a
			// stray enter_plan_mode inside plan mode cannot erase the set the
			// conversation has already written.
			next.PlanFiles = nil
		}
		next.HasExitedPlan = false
		next.PlanKeptOnly = false
		next.PlanHandOff = nil
	} else {
		next.Phase = ""
		next.PrePlanMode = ""
		if cur.Mode == ModePlan {
			next.HasExitedPlan = true
		}
	}
	return next, Set(home, sessionID, next)
}

// KeepPlanOnly leaves plan mode the way an approved exit does and records that
// the plan is the deliverable, not work to carry out.
func KeepPlanOnly(home, sessionID string, restore Mode) (State, error) {
	next, err := Switch(home, sessionID, restore)
	if err != nil {
		return State{}, err
	}
	next.PlanKeptOnly = true
	return next, Set(home, sessionID, next)
}

// HandOffPlan leaves plan mode the way an approved exit does and records the
// model the plan's implementation was handed to.
func HandOffPlan(home, sessionID string, restore Mode, handOff PlanHandOff) (State, error) {
	next, err := Switch(home, sessionID, restore)
	if err != nil {
		return State{}, err
	}
	next.PlanHandOff = &handOff
	return next, Set(home, sessionID, next)
}

func normalizeMode(m Mode) Mode {
	switch strings.ToLower(strings.TrimSpace(string(m))) {
	case string(ModePlan):
		return ModePlan
	default:
		return ModeAgent
	}
}

// RemoveSessionStateFiles deletes the files a session keeps under one agent's
// state root, all named for the session id:
//
//	state/modes/<sid>.json          the session's mode and plan-mode bookkeeping
//	state/todos/<sid>.json          the session's checklist
//	state/intermediate/<sid>.md     the session's intermediate notes
//
// A file that does not exist is not an error: deletion must be repeatable
// over a session that never wrote some of them. Anything new that lands here
// must be added to this list or deleting a session leaves it orphaned.
//
// A conversation's plan files are deliberately not on this list. They are
// project artifacts now — files in the project's plans/ directory — kept as
// history after the conversation that wrote them is gone (owner decision
// 2026-10-09). What goes with the session is the record that made them its own:
// PlanFiles lives in the mode file listed above.
func RemoveSessionStateFiles(stateRoot, sessionID string) error {
	for _, p := range []string{
		modePath(stateRoot, sessionID),
		todoPath(stateRoot, sessionID),
		intermediatePath(stateRoot, sessionID),
	} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
