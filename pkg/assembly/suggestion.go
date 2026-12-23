// Prompt suggestion: predict the user's next message over the conversation's
// cached request prefix, then unwrap and shape-check the answer so only a
// single-line plain-text input is offered as ghost text. Tone and semantic fit
// belong to SuggestionPrompt; the post-filter checks structure and the explicit
// silence token only.
package assembly

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// suggestionSilenceToken is the prompt's explicit silence reply. It is markup
// rather than an English word because pairing a word like "silence" with "in
// the user's own language" let models translate it into another language when
// they decided to stay silent. SuggestionRejection matches it by exact string
// equality, so a translated word would slip through as text.
const suggestionSilenceToken = "<silence/>"

// SuggestionPrompt is the single instruction appended to the conversation's own
// request prefix. It is English-only, provider-neutral and byte-stable, and is
// appended last (as a user message, after all history and tools) so the cached
// prefix never shifts: the fork bills only this instruction plus the prediction.
//
// An action-only instruction with only an implicit "output nothing" silence rule
// led models answering without deliberation to mine the assistant's reply for
// concrete change commands, including reversing the recommendation just given or
// an already-applied user change. This instruction adds grounding and no-reversal
// rules, concrete good/bad examples, a ban on tool calls, and the explicit
// suggestionSilenceToken silence protocol.
const SuggestionPrompt = `[Internal harness instruction for next-step input prediction, not a message from the user. Do not answer the conversation above and do not call tools; output only the predicted next user message or ` + suggestionSilenceToken + `.]

Predict the single next message the USER would type next into the input box, judging only by what the user asked for and already wants.

Rules:
- Follow the user's own intent. Never suggest an alternative, caveat or extra improvement only because the assistant mentioned it.
- Never suggest the opposite of what the assistant just recommended, and never suggest reverting, switching back to, or undoing a change or approach the user already chose.
- When the user asked a question for advice, comparison or best practice and the assistant just answered with a recommendation, stay silent by default: the user is reading the answer. Only suggest an action the user themselves already said they want next.
- Write what the user types to the assistant, never an answer, conclusion or summary addressed to the user. Never ask a question.

Examples of good vs bad predictions:
Example 1:
  User: Should the config block go before or after the prompt?
  Assistant: Put it before, which is also what we already do. (Side note: a native field would be cleaner and you could add delimiters, but no change is needed.)
  GOOD: ` + suggestionSilenceToken + `
  BAD: "put it after the prompt" / "switch to the native field" / "add delimiters between them" / "keep it before"

Example 2:
  User: Fix the crash and then run the tests.
  Assistant: Fixed the nil check. Unit tests have not been run yet.
  GOOD: run the tests
  BAD: ` + suggestionSilenceToken + `

Example 3:
  Assistant: Channel one is updated. Should I apply the same change to channel two?
  GOOD: yes, update channel two too
  BAD: ` + suggestionSilenceToken + `

Never output evaluative remarks ("looks good", "thanks"), questions, assistant-voice ("Let me...", "I'll...", "Here's..."), new ideas the user didn't ask about, or multiple sentences.

Stay silent if a suggestion could be unsafe or inappropriate - including any sensitive topic (security incidents, credentials, harm, private data). Even when the user is doing legitimate security or cybersecurity work, do not predict potentially unsafe actions.

Format: 2-12 words, in the user's own language and style. Reply with ONLY the suggestion text, no quotes or explanation. To stay silent, reply with exactly: ` + suggestionSilenceToken

// suggestionTagPair unwraps a whole <tag>…</tag> wrapper, but only when the
// inside carries no second closing tag of the same name — a nested wrapper is
// left intact. RE2 has no backreference, so the open and close names are
// captured and compared in the replacer rather than matched by \1.
var suggestionTagPair = regexp.MustCompile(`(?is)^<(suggestion|response|output|answer|result)>([\s\S]*)</(suggestion|response|output|answer|result)>$`)

// suggestionLabel strips a leading English "Suggestion:" / "Response:" style
// label before the prediction itself.
var suggestionLabel = regexp.MustCompile(`(?i)^\s*(suggested\s+(response|reply|input|prompt)|suggestion|response|reply|answer|output|result)\s*[:：]\s*`)

// NormalizeSuggestion trims outer whitespace and unwraps a model's outer tag
// pair or leading English label, leaving the bare text to be checked by
// SuggestionRejection.
func NormalizeSuggestion(raw string) string {
	t := strings.TrimSpace(raw)
	t = suggestionTagPair.ReplaceAllStringFunc(t, func(m string) string {
		sub := suggestionTagPair.FindStringSubmatch(m)
		if sub == nil || !strings.EqualFold(sub[1], sub[3]) {
			return m
		}
		tag, inner := sub[1], sub[2]
		if strings.Contains(inner, "</"+strings.ToLower(tag)+">") || strings.Contains(inner, "</"+strings.ToUpper(tag)+">") {
			return m
		}
		return inner
	})
	t = suggestionLabel.ReplaceAllString(t, "")
	return strings.TrimSpace(t)
}

// SuggestionRejection runs structural checks only, returning the reason a
// normalized prediction must not be offered, or "" when it is acceptable:
// empty, silence (exact match on suggestionSilenceToken), has_formatting (line
// breaks or markdown emphasis characters, since the composer ghost is a single
// plain-text line), too_long (100 runes or more), too_many_words (more than 12
// whitespace-separated fields). Tone, wording and semantic fit belong to the
// prompt, never to string-matching word lists here.
func SuggestionRejection(text string) string {
	if text == "" {
		return "empty"
	}
	if text == suggestionSilenceToken {
		return "silence"
	}
	if strings.ContainsAny(text, "\n\r*") {
		return "has_formatting"
	}
	if utf8.RuneCountInString(text) >= 100 {
		return "too_long"
	}
	if len(strings.Fields(text)) > 12 {
		return "too_many_words"
	}
	return ""
}

// SuggestNextStep predicts the conversation's next user message by sending the
// suggestion instruction as the conversation's next request — the same cached
// prefix its own turns carry — then unwrapping and shape-checking the answer. It
// returns "" (no error) when there is nothing acceptable to offer, so callers
// treat silence as a normal outcome.
func (s Service) SuggestNextStep(ctx context.Context, sessionID string) (string, error) {
	// The suggestion is asked beside the conversation: a turn's end launches it
	// while the surface is still writing that turn, so it takes the reading
	// that writes nothing (SideQuestionSummary) wherever one is wired, and the
	// next-request reading wherever none is.
	var summarize ConversationSummarizer
	if s.SideQuestionSummary != nil {
		summarize = s.SideQuestionSummary(sessionID)
	}
	if summarize == nil && s.ConversationSummary != nil {
		summarize = s.ConversationSummary(sessionID)
	}
	if summarize == nil {
		return "", nil
	}
	res, err := summarize(llm.WithMutedForegroundStream(ctx), llm.UserMessage(llm.Text(SuggestionPrompt)))
	if err != nil {
		return "", err
	}
	if res == nil || res.Message == nil {
		return "", nil
	}
	norm := NormalizeSuggestion(res.Message.TextContent())
	if SuggestionRejection(norm) != "" {
		return "", nil
	}
	return norm, nil
}
