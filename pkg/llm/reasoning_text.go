package llm

import "strings"

// invisibleReasoningRunes are the characters a provider can put inside its
// reasoning that a reader never sees: they draw no glyph anywhere and say no
// word to the model either. Kimi K3.1 behind the QKey relay streams its
// thinking as U+2060 alone in some replies — the whole block, one character
// per segment — and a block of nothing but them is a thought with nothing to
// show. Forebrain decides that a block has content by trimming it, and a
// word joiner is not whitespace, so such a block passed every check and drew
// a card the reader sees as empty.
//
// The characters that carry a meaning of their own are not here: the
// zero-width joiner and non-joiner hold emoji and scripts together, the
// directional marks and the embeddings keep a mixed-direction line in place,
// and the invisible operators mean what they say.
const invisibleReasoningRunes = "\u00ad\u180e\u200b\u2060\ufeff"

// CleanReasoningText returns the reasoning text without the characters that
// carry nothing for a reader.
//
// Everything else is kept byte for byte: the space between two streamed
// chunks is what keeps the words apart, and trimming a chunk would jam them
// together.
func CleanReasoningText(text string) string {
	if text == "" || !strings.ContainsAny(text, invisibleReasoningRunes) {
		return text
	}
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(invisibleReasoningRunes, r) {
			return -1
		}
		return r
	}, text)
}
