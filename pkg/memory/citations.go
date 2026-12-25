package memory

import (
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const (
	citationOpen  = "<oai-mem-citation>"
	citationClose = "</oai-mem-citation>"
)

type CitationStreamFilter struct {
	buffer strings.Builder
}

// Push consumes one streamed assistant delta and returns only text that is
// provably outside hidden citation markup. It buffers partial tag prefixes and
// complete citation bodies across arbitrary chunk boundaries.
func (f *CitationStreamFilter) Push(chunk string) string {
	if f == nil || chunk == "" {
		return ""
	}
	f.buffer.WriteString(chunk)
	return f.drain(false)
}

// Finish flushes remaining visible text. An unterminated complete citation tag
// whose body opens a citation block is treated as hidden through EOF; a partial
// opening-tag prefix remains visible, and so does a tag that merely names the
// markup (see classifyCitationBody).
func (f *CitationStreamFilter) Finish() string {
	if f == nil {
		return ""
	}
	return f.drain(true)
}

func (f *CitationStreamFilter) drain(eof bool) string {
	value := f.buffer.String()
	f.buffer.Reset()
	var visible strings.Builder
	for value != "" {
		open := strings.Index(value, citationOpen)
		if open < 0 {
			if eof {
				visible.WriteString(value)
				return visible.String()
			}
			keep := longestCitationOpenPrefix(value)
			visible.WriteString(value[:len(value)-keep])
			f.buffer.WriteString(value[len(value)-keep:])
			return visible.String()
		}
		visible.WriteString(value[:open])
		body := value[open+len(citationOpen):]
		switch classifyCitationBody(body) {
		case citationBodyMarkup:
			close := strings.Index(body, citationClose)
			if close < 0 {
				// A block the model started and has not closed yet: hidden,
				// and through EOF when it never closes.
				if !eof {
					f.buffer.WriteString(citationOpen)
					f.buffer.WriteString(body)
				}
				return visible.String()
			}
			value = body[close+len(citationClose):]
			continue
		case citationBodyUndecided:
			if !eof {
				f.buffer.WriteString(citationOpen)
				f.buffer.WriteString(body)
				return visible.String()
			}
			// At EOF the body never reached a child tag, so it holds nothing
			// to hide: the tag is text the answer wrote.
		}
		// Prose naming the markup: the tag stays, and scanning resumes after
		// it so a real block later in the same answer still strips.
		visible.WriteString(citationOpen)
		value = body
	}
	return visible.String()
}

func longestCitationOpenPrefix(value string) int {
	max := len(citationOpen) - 1
	if len(value) < max {
		max = len(value)
	}
	for n := max; n > 0; n-- {
		if strings.HasSuffix(value, citationOpen[:n]) {
			return n
		}
	}
	return 0
}

// citationBlockOpeners are the child tags a real citation block opens with:
// the instruction hands the model a block whose body starts with
// <citation_entries> and <rollout_ids>, and older turns spelled the ids
// <thread_ids>. A body that opens with anything else is an answer naming the
// markup — a code span quoting `<oai-mem-citation>`, a sentence about the tag —
// and is the model's own text, not hidden markup.
var citationBlockOpeners = []string{"<citation_entries>", "<rollout_ids>", "<thread_ids>"}

type citationBodyKind int

const (
	// citationBodyUndecided: more bytes are needed to tell the two apart.
	citationBodyUndecided citationBodyKind = iota
	// citationBodyMarkup: the body opens a citation block.
	citationBodyMarkup
	// citationBodyProse: the body cannot be a citation block.
	citationBodyProse
)

// classifyCitationBody reads the bytes following an <oai-mem-citation> tag and
// says whether they open the citation block or are the answer's own prose.
// Leading blanks are skipped because the model indents the block it was shown.
func classifyCitationBody(rest string) citationBodyKind {
	trimmed := strings.TrimLeft(rest, " \t\r\n")
	if trimmed == "" {
		return citationBodyUndecided
	}
	for _, opener := range citationBlockOpeners {
		if strings.HasPrefix(trimmed, opener) {
			return citationBodyMarkup
		}
		if strings.HasPrefix(opener, trimmed) {
			return citationBodyUndecided
		}
	}
	return citationBodyProse
}

type CitationEntry struct {
	Path      string `json:"path"`
	LineStart int    `json:"line_start"`
	LineEnd   int    `json:"line_end"`
	Note      string `json:"note"`
}

type MemoryCitation struct {
	Entries    []CitationEntry `json:"entries"`
	RolloutIDs []string        `json:"rollout_ids"`
}

// StripAndParseCitations removes the hidden <oai-mem-citation> blocks from text
// and parses what they cite. A tag is markup only when the bytes after it open a
// real citation block (classifyCitationBody); everywhere else it is the answer's
// own text and stays, together with what follows it. The scan decides tag by
// tag rather than pairing the first opening tag with the next closing one: a
// prose mention before a real block must not swallow the text between them.
func StripAndParseCitations(text string) (string, *MemoryCitation) {
	var bodies []string
	var visible strings.Builder
	rest := text
	for {
		open := strings.Index(rest, citationOpen)
		if open < 0 {
			visible.WriteString(rest)
			break
		}
		body := rest[open+len(citationOpen):]
		if classifyCitationBody(body) != citationBodyMarkup {
			visible.WriteString(rest[:open+len(citationOpen)])
			rest = body
			continue
		}
		visible.WriteString(rest[:open])
		closeAt := strings.Index(body, citationClose)
		if closeAt < 0 {
			bodies = append(bodies, body)
			break
		}
		bodies = append(bodies, body[:closeAt])
		rest = body[closeAt+len(citationClose):]
	}
	return visible.String(), ParseMemoryCitation(bodies)
}

func ParseMemoryCitation(bodies []string) *MemoryCitation {
	var citation MemoryCitation
	seen := make(map[string]struct{})
	for _, body := range bodies {
		if block, ok := extractCitationBlock(body, "<citation_entries>", "</citation_entries>"); ok {
			for _, line := range strings.Split(block, "\n") {
				if entry, ok := parseCitationEntry(line); ok {
					citation.Entries = append(citation.Entries, entry)
				}
			}
		}
		if block, ok := extractCitationBlock(body, "<rollout_ids>", "</rollout_ids>"); ok {
			appendCitationIDs(&citation, seen, block)
		} else if block, ok := extractCitationBlock(body, "<thread_ids>", "</thread_ids>"); ok {
			appendCitationIDs(&citation, seen, block)
		}
	}
	if len(citation.Entries) == 0 && len(citation.RolloutIDs) == 0 {
		return nil
	}
	return &citation
}

func appendCitationIDs(citation *MemoryCitation, seen map[string]struct{}, block string) {
	if citation == nil {
		return
	}
	for _, raw := range strings.Split(block, "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if _, exists := seen[raw]; exists {
			continue
		}
		seen[raw] = struct{}{}
		citation.RolloutIDs = append(citation.RolloutIDs, raw)
	}
}

// ValidMemoryCitationThreadIDs returns canonical UUID thread IDs suitable for
// database usage accounting. Citation metadata intentionally remains lossless;
// malformed or non-UUID IDs are ignored only at this accounting boundary.
func ValidMemoryCitationThreadIDs(citation *MemoryCitation) []string {
	if citation == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(citation.RolloutIDs))
	out := make([]string, 0, len(citation.RolloutIDs))
	for _, raw := range citation.RolloutIDs {
		parsed, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		canonical := parsed.String()
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
	}
	return out
}

func parseCitationEntry(line string) (CitationEntry, bool) {
	line = strings.TrimSpace(line)
	noteIndex := strings.LastIndex(line, "|note=[")
	if noteIndex < 0 {
		return CitationEntry{}, false
	}
	location, noteWithClose := line[:noteIndex], line[noteIndex+len("|note=["):]
	if !strings.HasSuffix(noteWithClose, "]") {
		return CitationEntry{}, false
	}
	colon := strings.LastIndex(location, ":")
	if colon < 0 {
		return CitationEntry{}, false
	}
	rangeText := location[colon+1:]
	dash := strings.Index(rangeText, "-")
	if dash < 0 {
		return CitationEntry{}, false
	}
	start, errStart := strconv.Atoi(strings.TrimSpace(rangeText[:dash]))
	end, errEnd := strconv.Atoi(strings.TrimSpace(rangeText[dash+1:]))
	if errStart != nil || errEnd != nil {
		return CitationEntry{}, false
	}
	return CitationEntry{Path: strings.TrimSpace(location[:colon]), LineStart: start, LineEnd: end, Note: strings.TrimSpace(strings.TrimSuffix(noteWithClose, "]"))}, true
}

func extractCitationBlock(text, open, close string) (string, bool) {
	start := strings.Index(text, open)
	if start < 0 {
		return "", false
	}
	rest := text[start+len(open):]
	end := strings.Index(rest, close)
	if end < 0 {
		return "", false
	}
	return rest[:end], true
}
