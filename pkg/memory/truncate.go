package memory

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const approxBytesPerToken = 4

// MiddleTokens truncates text using the common four-bytes-per-token estimate
// while retaining context from both ends of the input.
func MiddleTokens(value string, maxTokens int) string {
	if value == "" {
		return ""
	}
	maxBytes := max(0, maxTokens) * approxBytesPerToken
	if maxTokens > 0 && len(value) <= maxBytes {
		return value
	}
	if maxBytes == 0 {
		return tokenMarker(approxTokens(len(value)))
	}

	leftBudget := maxBytes / 2
	rightBudget := maxBytes - leftBudget
	leftEnd, rightStart := split(value, leftBudget, rightBudget)
	removed := approxTokens(max(0, len(value)-maxBytes))
	return value[:leftEnd] + tokenMarker(removed) + value[rightStart:]
}

func split(value string, leftBudget, rightBudget int) (int, int) {
	tailTarget := max(0, len(value)-rightBudget)
	leftEnd := 0
	rightStart := len(value)
	suffixStarted := false
	for index, char := range value {
		charEnd := index + utf8.RuneLen(char)
		if charEnd <= leftBudget {
			leftEnd = charEnd
			continue
		}
		if index >= tailTarget && !suffixStarted {
			rightStart = index
			suffixStarted = true
		}
	}
	if rightStart < leftEnd {
		rightStart = leftEnd
	}
	return leftEnd, rightStart
}

func approxTokens(bytes int) int {
	return (bytes + approxBytesPerToken - 1) / approxBytesPerToken
}

func tokenMarker(removed int) string {
	return fmt.Sprintf("…%d tokens truncated…", removed)
}

// lineGapMarker is the standalone line a budget-cut read shows in place of the
// whole lines it left out. It names the omitted range in absolute file line
// numbers, so both a reader and a citation can tell which file line each
// visible run around it names.
func lineGapMarker(firstLine, lastLine int) string {
	if firstLine == lastLine {
		return fmt.Sprintf("…line %d omitted…", firstLine)
	}
	return fmt.Sprintf("…lines %d-%d omitted…", firstLine, lastLine)
}

// readCut is one budget cut's outcome: the content a read shows and the
// absolute file line numbers its visible runs occupy.
type readCut struct {
	Content     string
	StartLine   int // absolute line number of Content's first visible file line
	OmittedFrom int // first whole line the cut hid; 0 when nothing was hid
	OmittedTo   int // last whole line the cut hid; 0 when nothing was hid
}

// cutReadLines applies the read token budget to a run of whole lines. It never
// cuts inside a line or a rune: the visible head is the longest run of leading
// whole lines that fits half the budget, the visible tail is the longest
// suffix that fits the other half, and the line between them is the marker
// naming the range it stands for. maxTokens is a positive budget.
func cutReadLines(value string, firstLine, maxTokens int) readCut {
	maxBytes := max(0, maxTokens) * approxBytesPerToken
	if value == "" || len(value) <= maxBytes {
		return readCut{Content: value, StartLine: firstLine}
	}
	lines := wholeLines(value)
	headCount, tailStart := wholeLineRuns(lines, maxBytes/2, maxBytes-maxBytes/2)
	omittedFrom := firstLine + headCount
	omittedTo := firstLine + tailStart - 1
	startLine := firstLine
	if headCount == 0 && tailStart < len(lines) {
		startLine = firstLine + tailStart
	}
	var visible strings.Builder
	for _, line := range lines[:headCount] {
		visible.WriteString(line)
	}
	visible.WriteString(lineGapMarker(omittedFrom, omittedTo))
	visible.WriteString("\n")
	for _, line := range lines[tailStart:] {
		visible.WriteString(line)
	}
	return readCut{Content: visible.String(), StartLine: startLine, OmittedFrom: omittedFrom, OmittedTo: omittedTo}
}

// wholeLines splits text into its lines, each keeping its own line terminator,
// so joining them reproduces the input byte for byte. A trailing newline ends
// the last line instead of starting an empty one.
func wholeLines(value string) []string {
	var lines []string
	start := 0
	for index := 0; index < len(value); index++ {
		if value[index] == '\n' {
			lines = append(lines, value[start:index+1])
			start = index + 1
		}
	}
	if start < len(value) {
		lines = append(lines, value[start:])
	}
	return lines
}

// wholeLineRuns picks the two visible runs of a line cut: headCount leading
// lines that fit whole inside the left budget, and the index the longest
// suffix fitting the right budget starts at (len(lines) when not even the last
// line fits, which leaves the tail run empty).
func wholeLineRuns(lines []string, leftBudget, rightBudget int) (headCount, tailStart int) {
	consumed := 0
	for headCount < len(lines) && consumed+len(lines[headCount]) <= leftBudget {
		consumed += len(lines[headCount])
		headCount++
	}
	consumed = 0
	tailStart = len(lines)
	for index := len(lines) - 1; index >= 0 && consumed+len(lines[index]) <= rightBudget; index-- {
		consumed += len(lines[index])
		tailStart = index
	}
	return headCount, tailStart
}
