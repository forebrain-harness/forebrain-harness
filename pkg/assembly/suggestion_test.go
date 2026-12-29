package assembly

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// TestSuggestionStructuralFilter pins the post-filter to structural checks
// only: short inputs of any language, non-marker single words and slash
// commands pass, whole-reply silence markers are rejected in the wrapped and
// misspelled forms models actually emit, and tone/wording never causes
// rejection (tone belongs to SuggestionPrompt).
func TestSuggestionStructuralFilter(t *testing.T) {
	cases := []struct {
		raw  string
		want string // "" = accept
	}{
		{"run the tests", ""},
		{"跑一下测试", ""},
		{"跑", ""},
		{"a", ""},
		{"yes", ""},
		{"/compact", ""},
		{"让我们继续", ""},
		{"让我看看日志", ""},
		{"谢谢", ""},
		{"looks good", ""},
		{"(run the tests)", ""},
		{"what should I do next?", ""},
		{"Suggestion: run the tests", ""},
		{"", "empty"},
		{"   ", "empty"},
		{"<silence/>", "silence"},
		{"  <silence/>  ", "silence"},
		{"<silence />", "silence"},
		{"<silence>", "silence"},
		{"</silence>", "silence"},
		{"<silence></silence>", "silence"},
		{"[silence]", "silence"},
		{"  [Silence]  ", "silence"},
		{"<slience/>", "silence"},
		{"`<silence/>`", "silence"},
		{`"silence."`, "silence"},
		{"silence", "silence"},
		{"Stay silent", "silence"},
		{"add a silence flag", ""},
		{"run the tests\n- step", "has_formatting"},
		{"run\r\ntests", "has_formatting"},
		{"**run tests**", "has_formatting"},
		{strings.Repeat("a", 99), ""},
		{strings.Repeat("a", 100), "too_long"},
		{strings.Repeat("字", 100), "too_long"},
		{"one two three four five six seven eight nine ten eleven twelve", ""},
		{"one two three four five six seven eight nine ten eleven twelve thirteen", "too_many_words"},
	}
	for _, c := range cases {
		norm := NormalizeSuggestion(c.raw)
		got := SuggestionRejection(norm)
		if got != c.want {
			t.Errorf("raw=%q norm=%q rejection=%q want %q", c.raw, norm, got, c.want)
		}
	}
}

// TestSuggestionPromptContract pins the properties SuggestionPrompt relies on:
// English-only instructions and examples (owner rule), provider-neutral text with
// no vendor/model names, explicit no-tools and no-reversal rules, and the literal
// silence token the prompt asks for.
func TestSuggestionPromptContract(t *testing.T) {
	for _, r := range SuggestionPrompt {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			t.Fatalf("SuggestionPrompt carries non-English script rune %q", r)
		}
	}
	low := strings.ToLower(SuggestionPrompt)
	for _, name := range []string{"claude", "anthropic", "openai", "gpt", "deepseek", "qoder", "gemini", "kimi", "glm"} {
		if strings.Contains(low, name) {
			t.Errorf("SuggestionPrompt names vendor/model %q", name)
		}
	}
	for _, want := range []string{
		"do not call tools",
		"Never suggest the opposite of what the assistant just recommended",
		"To stay silent, reply with exactly: " + suggestionSilenceToken,
	} {
		if !strings.Contains(SuggestionPrompt, want) {
			t.Errorf("SuggestionPrompt missing %q", want)
		}
	}
}

// TestSuggestNextStepSilenceTokenAndPlacement checks the two halves of the
// silence contract: SuggestNextStep appends SuggestionPrompt as a trailing user
// message (a system message would be hoisted into the top-level system field by
// some providers, moving the instruction before the cached history), and a
// model that answers with the silence token produces no ghost.
func TestSuggestNextStepSilenceTokenAndPlacement(t *testing.T) {
	for _, reply := range []string{suggestionSilenceToken, "  " + suggestionSilenceToken + "\n", "[silence]", "<slience/>"} {
		var gotInstruction llm.Message
		svc := Service{ConversationSummary: func(string) ConversationSummarizer {
			return func(_ context.Context, instruction llm.Message) (*llm.Result, error) {
				gotInstruction = instruction
				msg := llm.UserMessage(llm.Text(reply))
				return &llm.Result{Message: &msg}, nil
			}
		}}
		got, err := svc.SuggestNextStep(context.Background(), "s1")
		if err != nil || got != "" {
			t.Fatalf("reply %q: silence should yield empty suggestion got=%q err=%v", reply, got, err)
		}
		if gotInstruction.Role != llm.RoleUser || gotInstruction.TextContent() != SuggestionPrompt {
			t.Fatalf("instruction sent role=%q text=%q, want trailing user SuggestionPrompt", gotInstruction.Role, gotInstruction.TextContent())
		}
	}
}

func TestSuggestionNormalizeStripsWrappers(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"Suggestion: run the tests", "run the tests"},
		{"suggestion： run the tests", "run the tests"},
		{"Response: run the tests", "run the tests"},
		{"<suggestion>run the tests</suggestion>", "run the tests"},
		{"  run the tests  ", "run the tests"},
		{"(run the tests)", "(run the tests)"}, // parentheses are not a tag wrapper
		{"提案：跑一下测试", "提案：跑一下测试"},               // only English labels are stripped
	}
	for _, c := range cases {
		if got := NormalizeSuggestion(c.raw); got != c.want {
			t.Errorf("NormalizeSuggestion(%q)=%q want %q", c.raw, got, c.want)
		}
	}
}

func TestSuggestionShapeFilters(t *testing.T) {
	if got := SuggestionRejection(strings.Repeat("a", 100)); got != "too_long" {
		t.Errorf("100 runes rejection=%q want too_long", got)
	}
	if got := SuggestionRejection("one two three four five six seven eight nine ten eleven twelve thirteen"); got != "too_many_words" {
		t.Errorf("13 words rejection=%q want too_many_words", got)
	}
	if got := SuggestionRejection("run the tests\n- step"); got != "has_formatting" {
		t.Errorf("newline rejection=%q want has_formatting", got)
	}
	if got := SuggestionRejection(suggestionSilenceToken); got != "silence" {
		t.Errorf("silence rejection=%q want silence", got)
	}
	if got := SuggestionRejection(""); got != "empty" {
		t.Errorf("empty rejection=%q want empty", got)
	}
}

// TestSuggestionSuggestNextStep checks the fork wrapper: an acceptable prediction
// passes through, a structurally rejected one becomes silence, and a missing
// summarizer or a provider error is handled without offering anything.
func TestSuggestionSuggestNextStep(t *testing.T) {
	msg := llm.UserMessage(llm.Text("run the tests"))
	svc := Service{ConversationSummary: func(string) ConversationSummarizer {
		return func(context.Context, llm.Message) (*llm.Result, error) {
			return &llm.Result{Message: &msg}, nil
		}
	}}
	got, err := svc.SuggestNextStep(context.Background(), "s1")
	if err != nil || got != "run the tests" {
		t.Fatalf("acceptable prediction got=%q err=%v", got, err)
	}

	bad := llm.UserMessage(llm.Text("first line\nsecond line"))
	svc.ConversationSummary = func(string) ConversationSummarizer {
		return func(context.Context, llm.Message) (*llm.Result, error) {
			return &llm.Result{Message: &bad}, nil
		}
	}
	got, err = svc.SuggestNextStep(context.Background(), "s1")
	if err != nil || got != "" {
		t.Fatalf("rejected prediction should be silence got=%q err=%v", got, err)
	}

	svc.ConversationSummary = func(string) ConversationSummarizer { return nil }
	got, err = svc.SuggestNextStep(context.Background(), "s1")
	if err != nil || got != "" {
		t.Fatalf("nil summarizer got=%q err=%v", got, err)
	}

	svc.ConversationSummary = nil
	got, err = svc.SuggestNextStep(context.Background(), "s1")
	if err != nil || got != "" {
		t.Fatalf("nil ConversationSummary got=%q err=%v", got, err)
	}

	boom := errors.New("provider down")
	svc.ConversationSummary = func(string) ConversationSummarizer {
		return func(context.Context, llm.Message) (*llm.Result, error) { return nil, boom }
	}
	_, err = svc.SuggestNextStep(context.Background(), "s1")
	if !errors.Is(err, boom) {
		t.Fatalf("provider error should propagate got=%v", err)
	}
}

// The suggestion is asked beside the conversation: a turn's end launches it
// while the surface is still writing that turn, so where a beside-the-
// conversation summarizer is wired it is the one asked, and the next-request
// reading — which repairs the store first — is left alone.
func TestSuggestNextStepAsksTheSideQuestionSummary(t *testing.T) {
	beside := llm.UserMessage(llm.Text("run the tests"))
	next := llm.UserMessage(llm.Text("ship it"))
	var asked []string
	svc := Service{
		SideQuestionSummary: func(string) ConversationSummarizer {
			asked = append(asked, "beside")
			return func(context.Context, llm.Message) (*llm.Result, error) { return &llm.Result{Message: &beside}, nil }
		},
		ConversationSummary: func(string) ConversationSummarizer {
			asked = append(asked, "next")
			return func(context.Context, llm.Message) (*llm.Result, error) { return &llm.Result{Message: &next}, nil }
		},
	}
	got, err := svc.SuggestNextStep(context.Background(), "s1")
	if err != nil || got != "run the tests" {
		t.Fatalf("the beside-the-conversation reading must answer got=%q err=%v", got, err)
	}
	if len(asked) != 1 || asked[0] != "beside" {
		t.Fatalf("summarizers asked = %v, want the beside-the-conversation one alone", asked)
	}
	// A nil beside-the-conversation summarizer falls back to the next-request
	// one, so a composition without it suggests as it did.
	svc.SideQuestionSummary = func(string) ConversationSummarizer { return nil }
	got, err = svc.SuggestNextStep(context.Background(), "s1")
	if err != nil || got != "ship it" {
		t.Fatalf("the fallback must ask the next-request summarizer got=%q err=%v", got, err)
	}
}
