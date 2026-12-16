package tool

// ShellCard is what a shell card shows, in parts: the streams, exit code,
// truncation facts, changed-file blocks and the notes that follow them.
// Absent facts are zero.
type ShellCard struct {
	Stdout             string          `json:"stdout,omitempty"`
	Stderr             string          `json:"stderr,omitempty"`
	ExitCode           *int            `json:"exit_code,omitempty"`
	StdoutOmittedBytes int             `json:"stdout_omitted_bytes,omitempty"`
	StderrOmittedBytes int             `json:"stderr_omitted_bytes,omitempty"`
	OmittedBytes       int             `json:"omitted_bytes,omitempty"`       // "output omitted N bytes" (neither stream named)
	RetrieveID         int64           `json:"retrieve_id,omitempty"`         // the full output's retrieval id, when spooled
	SpoolOmittedBytes  int             `json:"spool_omitted_bytes,omitempty"` // past the spool's 64 MB cap: not kept
	Files              []ShellCardFile `json:"files,omitempty"`
	Notes              []string        `json:"notes,omitempty"`
	// ApplyPatch marks a shell result produced by the apply_patch path: its
	// card hides the command input and the files list, showing only the diff
	// blocks beside the streams.
	ApplyPatch bool `json:"apply_patch,omitempty"`
	// FullPath is where a truncated output was spooled in full, when the tool
	// reported one; it rides the truncation note.
	FullPath string `json:"full_path,omitempty"`
	// OutputMeta is the shell result's remaining metadata (exit code, byte
	// counts, compression facts, …) as the card's output block prints it.
	OutputMeta map[string]any `json:"output_meta,omitempty"`
}

// ShellCardFile is one changed file (plan 130's DiffBlock) with JSON names.
type ShellCardFile struct {
	Verb        string `json:"verb"` // "Updated", "Created" or "Deleted"
	Path        string `json:"path"`
	Added       int    `json:"added"`
	Deleted     int    `json:"deleted"`
	UnifiedDiff string `json:"unified_diff,omitempty"`
}

// FileDiff is the change a file tool's card shows (its turn diff). Rest is
// the body after that section (diagnostics and the like), when a call
// recorded one.
type FileDiff struct {
	Path        string `json:"path"`
	Added       int    `json:"added"`
	Deleted     int    `json:"deleted"`
	UnifiedDiff string `json:"unified_diff,omitempty"`
	Rest        string `json:"rest,omitempty"`
}
