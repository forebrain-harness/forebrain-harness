package llm

import (
	"strings"
	"testing"
)

// The characters no reader sees, named by their code points so the file
// stays readable: what they look like in an editor is nothing at all.
func invisibleRune(code int) string { return string(rune(code)) }

const (
	softHyphen      = 0x00ad
	mongolianSep    = 0x180e
	zeroWidthSpace  = 0x200b
	zeroWidthJoiner = 0x200d
	zeroWidthNoJoin = 0x200c
	leftToRightMark = 0x200e
	rightToLeftMark = 0x200f
	wordJoiner      = 0x2060
	functionApply   = 0x2061
	byteOrderMark   = 0xfeff
)

// The word joiner is what Kimi K3.1 behind the QKey relay streams a whole
// thinking block as: one invisible character, nothing else.
func TestCleanReasoningTextDropsTheCharactersNoReaderSees(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"word joiner alone", invisibleRune(wordJoiner), ""},
		{"two word joiners", invisibleRune(wordJoiner) + invisibleRune(wordJoiner), ""},
		{"zero width space", invisibleRune(zeroWidthSpace), ""},
		{"byte order mark", invisibleRune(byteOrderMark), ""},
		{"soft hyphen", invisibleRune(softHyphen), ""},
		{"mongolian vowel separator", invisibleRune(mongolianSep), ""},
		{"word joiner around text", "I" + invisibleRune(wordJoiner) + " think", "I think"},
		{"word joiner between words", "Let" + invisibleRune(wordJoiner) + "me", "Letme"},
		{"empty", "", ""},
		{"plain text", "I think", "I think"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanReasoningText(tc.in); got != tc.want {
				t.Fatalf("CleanReasoningText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// The space between two streamed chunks is what keeps the words apart: a
// cleaner that dropped it would jam the thinking together.
func TestCleanReasoningTextKeepsTheSpaceBetweenChunks(t *testing.T) {
	t.Parallel()

	if got := CleanReasoningText("Let" + invisibleRune(wordJoiner) + " me"); got != "Let me" {
		t.Fatalf("CleanReasoningText kept %q, want %q", got, "Let me")
	}
	if got := CleanReasoningText(" "); got != " " {
		t.Fatalf("CleanReasoningText(%q) = %q, want a space", " ", got)
	}
}

// The characters that hold an emoji or a script together carry a meaning of
// their own and stay.
func TestCleanReasoningTextKeepsTheCharactersThatCarryMeaning(t *testing.T) {
	t.Parallel()

	for _, code := range []int{zeroWidthJoiner, zeroWidthNoJoin, leftToRightMark, rightToLeftMark, functionApply} {
		r := invisibleRune(code)
		if got := CleanReasoningText("a" + r + "b"); got != "a"+r+"b" {
			t.Fatalf("CleanReasoningText dropped U+%04X from %q", code, "a"+r+"b")
		}
	}
	family := "\U0001F468‍\U0001F469‍\U0001F467"
	if got := CleanReasoningText(family); got != family {
		t.Fatalf("CleanReasoningText changed an emoji family: %q", got)
	}
}

// A block of nothing but the characters no reader sees is not a thought: the
// emptiness rules downstream trim the text, and a word joiner is not
// whitespace, so it used to pass every one of them.
func TestCleanReasoningTextLeavesNothingVisibleEmpty(t *testing.T) {
	t.Parallel()

	cleaned := CleanReasoningText(invisibleRune(wordJoiner))
	if strings.TrimSpace(cleaned) != "" {
		t.Fatalf("CleanReasoningText(%q) = %q, want nothing a reader can see", invisibleRune(wordJoiner), cleaned)
	}
}
