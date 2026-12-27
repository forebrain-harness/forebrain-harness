package llm

import (
	"context"
	"strings"
	"testing"
)

func TestNormalizeStopReason(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"max_tokens", StopReasonOutputLimit},
		{"length", StopReasonOutputLimit},
		{"MAX_TOKENS", StopReasonOutputLimit},
		{"max_output_tokens", StopReasonOutputLimit},
		// The Responses status "incomplete" is deliberately not an output
		// limit: the content filter cuts a response the same way.
		{"incomplete", "incomplete"},
		{"content_filter", "content_filter"},
		{"end_turn", "end_turn"},
		{"", ""},
		{"  Max_Tokens  ", StopReasonOutputLimit},
	}
	for _, tc := range cases {
		if got := NormalizeStopReason(tc.in); got != tc.want {
			t.Errorf("NormalizeStopReason(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if !OutputLimitReached("max_tokens") || !OutputLimitReached("length") || !OutputLimitReached("MAX_TOKENS") {
		t.Error("OutputLimitReached must hold for every output-limit vocabulary")
	}
	if OutputLimitReached("incomplete") || OutputLimitReached("content_filter") || OutputLimitReached("") {
		t.Error("OutputLimitReached must not hold for non-limit reasons")
	}
}

func TestOutputLimitRecoveryShouldContinue(t *testing.T) {
	ctx := context.Background()
	var r OutputLimitRecovery
	if r.ShouldContinue(ctx, "output_limit", "fragment", 1) {
		t.Error("a response with tool calls is never continued")
	}
	if r.ShouldContinue(ctx, "end_turn", "完整的一句话。", 0) {
		t.Error("a response that is neither cut by the output limit nor cut structurally is never continued")
	}
	if !r.ShouldContinue(ctx, "output_limit", "fragment", 0) {
		t.Error("the first cut-off response must continue")
	}
	for i := 0; i < OutputLimitContinuations; i++ {
		_ = r.Resume("fragment")
	}
	if r.ShouldContinue(ctx, "output_limit", "fragment", 0) {
		t.Errorf("the recovery must stop after %d continuations", OutputLimitContinuations)
	}
	if !r.Exhausted() {
		t.Error("Exhausted must be true once the continuation budget is spent")
	}
}

func TestOutputLimitRecoveryResume(t *testing.T) {
	var r OutputLimitRecovery
	msgs := r.Resume("")
	if len(msgs) != 1 || msgs[0].Role != RoleUser {
		t.Fatalf("Resume(\"\") = %d messages, want exactly 1 user message", len(msgs))
	}
	// The thinking-only prompt is the one sent when there is no fragment to
	// continue from; an empty assistant turn is rejected by every protocol.
	if !strings.Contains(msgs[0].TextContent(), "reason much more briefly") {
		t.Errorf("Resume(\"\") must send the thinking-only prompt, got %.60q", msgs[0].TextContent())
	}

	msgs = r.Resume("abc")
	if len(msgs) != 2 {
		t.Fatalf("Resume(\"abc\") = %d messages, want 2", len(msgs))
	}
	if msgs[0].Role != RoleAssistant || msgs[0].TextContent() != "abc" {
		t.Errorf("first message must be the assistant fragment, got role=%s text=%q", msgs[0].Role, msgs[0].TextContent())
	}
	if msgs[1].Role != RoleUser {
		t.Errorf("second message must be the user prompt, got role=%s", msgs[1].Role)
	}
	if !strings.Contains(msgs[1].TextContent(), "Resume directly") {
		t.Errorf("Resume with a fragment must send the resume prompt, got %.60q", msgs[1].TextContent())
	}
	// The first sentence must not claim a cause: the same prompt is now also
	// sent when the provider called a cut stream a normal finish.
	if !strings.HasPrefix(msgs[1].TextContent(), "Your previous answer was cut off before it finished.") {
		t.Errorf("resume prompt must open with the cause-neutral sentence, got %.60q", msgs[1].TextContent())
	}
	if strings.Contains(msgs[1].TextContent(), "Output token limit hit") {
		t.Errorf("resume prompt must not assert the output limit as the cause, got %.80q", msgs[1].TextContent())
	}
}

// TestAnswerCutOff pins the predicate against the answers it was designed on.
// The positives are the seven real tails the backtest found (a population of
// every tool-call-free assistant answer in the state database, 7 hits and 0
// false positives), each quoted verbatim from the rows it came from, plus two
// probes that distinguish this implementation from a cheaper one.
func TestAnswerCutOff(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{
			name: "567541: open parenthesis at the end (R1)",
			text: "未评审范围：`sql/20261123-审核队列凭证应急修复.sql` 的 SQL 语义、`audit_copilot` 仓库、以及 001 已落地实现的代码质量（那属于执",
			want: true,
		},
		{
			name: "425091: open Chinese quote at the end (R1)",
			text: "实现两处引擎修复：未知工具用通用中文动词＋工具名；答复里有“给人",
			want: true,
		},
		{
			name: "297264: open corner bracket at the end (R1)",
			text: "2. 脚本只做存量。之后新进 `system_user` 的用户不会自动有主智能体行——那正是你这轮让放弃的「completions /",
			want: true,
		},
		{
			name: "127630: open parenthesis before an English tail (R1)",
			text: "内容是 **OpenAI 官方 API 的 OpenAPI 3.1 规范**（title: \"OpenAI API\", version",
			want: true,
		},
		{
			name: "449330: unpaired backtick at the end of the line (R2)",
			text: "- 同时附上使用了 `MEMORY.md` 的 `",
			want: true,
		},
		{
			name: "405201: backtick opens a span that runs on (R2)",
			text: "**`Login`（:136-142）**：`AuthorizeURL()`、`UserCode()`（注释 `// device_code only`）、`Submit(ctx",
			want: true,
		},
		{
			name: "405137: backtick opens a span that runs on (R2)",
			text: "- 入口有两个：抽屉里服务商选 `自定义`；以及**对话页模型下拉底部** `添加",
			want: true,
		},
		{
			// The cut landed inside a code span, so the backtick has no
			// partner and must not be stripped: the parenthesis behind it is
			// real prose structure.
			name: "cut inside an unterminated span still sees the parenthesis (R1)",
			text: "说明：见 `（那属于执",
			want: true,
		},
		{
			// The discriminator between "drop the span" and "drop everything
			// before the span": the parenthesis sits before the paired span,
			// so only an implementation that keeps the text around the span
			// finds it.
			name: "parenthesis before a paired span still counts (R1)",
			text: "（见 `x` 说明",
			want: true,
		},
		{
			name: "333175: complete answer ending on a period",
			text: "on`). No commit, no stash/checkout; `plans/` untouched. Pre-existing unformatted `pkg/tui/chat_turn_test.go` left alone.",
			want: false,
		},
		{
			name: "290062: complete answer ending on a full stop",
			text: "随两页既有 yaml 块惯例（英 :34/:257、中 :32/:250 均有先例）；计划 Done criteria 的「git status 只显示两个文件」在嵌套仓现场不适用（owner 有未提交改动），已用编辑前后状态对照替代证明。",
			want: false,
		},
		{
			name: "Chinese list ending on a bare noun",
			text: "- 改了 output_limit.go\n- 改了 orchestration_llm.go",
			want: false,
		},
		{
			name: "balanced brackets that close before the end",
			text: "结构（已核对）完成",
			want: false,
		},
		{
			name: "answer ending on a code fence line",
			text: "说明如下：\n```",
			want: false,
		},
		{
			name: "backtick quoting a character",
			text: "用 ` 包裹代码",
			want: false,
		},
		{
			name: "backtick naming the character",
			text: "反引号是 ` 这个符号",
			want: false,
		},
		{
			// The parenthesis lives inside a paired span: literal text, not an
			// unclosed structure.
			name: "parenthesis quoted inside a paired span",
			text: "用 `（` 转义",
			want: false,
		},
		{
			// 115983: a subagent report whose body quotes an unclosed
			// parenthesis inside a span and whose answer ends on a fence. A
			// full-text scan called this a cut; the last-line scan does not.
			name: "body span holding an unclosed parenthesis, answer ends on a fence",
			text: "### 勘误\n\n- `grep count 勘误（2026-10-10` 得到的差异与上文一致\n\nDone. Followed the per instructions.\n```",
			want: false,
		},
		{name: "empty", text: "", want: false},
		{name: "whitespace only", text: "  \n\t\n ", want: false},
	}
	for _, tc := range cases {
		if got := AnswerCutOff(tc.text); got != tc.want {
			t.Errorf("AnswerCutOff(%s) = %v, want %v (text %.60q)", tc.name, got, tc.want, tc.text)
		}
	}
}

// TestShouldContinueOnClaimedCompleteStop pins which provider words can be
// contradicted by the text. The answer is cut in every case; only a reason that
// claims the answer is whole turns it into a continuation.
func TestShouldContinueOnClaimedCompleteStop(t *testing.T) {
	cut := "未评审范围：`sql/x.sql` 的 SQL 语义（那属于执"
	whole := "完整的一句话。"
	cases := []struct {
		reason   string
		fragment string
		want     bool
	}{
		// The four protocols' own words for "the answer is complete", plus
		// Gemini's upper-case spelling (NormalizeStopReason returns anything it
		// does not recognize unchanged, so the comparison must fold case).
		{"stop", cut, true},
		{"end_turn", cut, true},
		{"completed", cut, true},
		{"STOP", cut, true},
		// A cut that the provider admits stays on the output-limit path.
		{"length", cut, true},
		// Reasons that say something else cut the answer: re-asking is wrong.
		{"content_filter", cut, false},
		{"stop_sequence", cut, false},
		{"incomplete", cut, false},
		{"pause_turn", cut, false},
		{"refusal", cut, false},
		{"SAFETY", cut, false},
		// A claimed-complete answer that really is complete is left alone.
		{"stop", whole, false},
		{"end_turn", "", false},
	}
	for _, tc := range cases {
		var r OutputLimitRecovery
		if got := r.ShouldContinue(context.Background(), tc.reason, tc.fragment, 0); got != tc.want {
			t.Errorf("ShouldContinue(%q, %.40q) = %v, want %v", tc.reason, tc.fragment, got, tc.want)
		}
	}
}

// A request marked WithoutOutputLimitContinuation is never re-asked, whatever
// came back: the connection test sends it, and its first response — a thinking
// model's included, cut by the test's own 16-token budget — is its answer.
func TestOutputLimitRecoverySkipsAMarkedRequest(t *testing.T) {
	const cutInsideBracket = "未评审范围：`sql/x.sql` 的 SQL 语义（那属于执"
	ctx := WithoutOutputLimitContinuation(context.Background())
	for _, reason := range []string{"output_limit", "max_tokens", "length", "stop"} {
		var r OutputLimitRecovery
		if r.ShouldContinue(ctx, reason, cutInsideBracket, 0) {
			t.Errorf("ShouldContinue(%q) under WithoutOutputLimitContinuation = true, want the one response kept", reason)
		}
	}
	// The switch rides on the request's context: an adapter's derived context
	// (the streaming marker) keeps it, and a context without it continues as
	// before — on the output limit, and on a "stop" the text contradicts.
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	var r OutputLimitRecovery
	if r.ShouldContinue(child, "length", "frag", 0) {
		t.Error("a context derived from the marked one must keep the switch")
	}
	if !r.ShouldContinue(context.Background(), "length", "frag", 0) {
		t.Error("an unmarked request must still continue on the output limit")
	}
	if !r.ShouldContinue(context.Background(), "stop", cutInsideBracket, 0) {
		t.Error("an unmarked request must still continue a claimed-complete answer cut mid-bracket")
	}
}

func TestOutputTokenCap(t *testing.T) {
	// The shipped catalog's opencode-go/qwen3.8-max row carries a 131072
	// output limit; the cap compresses it to the default.
	if got := OutputTokenCap("opencode-go", "qwen3.8-max", 0); got != DefaultOutputTokenCap {
		t.Errorf("OutputTokenCap(catalog 131072, no row) = %d, want %d", got, DefaultOutputTokenCap)
	}
	if got := OutputTokenCap("opencode-go", "qwen3.8-max", 50000); got != 50000 {
		t.Errorf("OutputTokenCap(row 50000) = %d, want 50000", got)
	}
	if got := OutputTokenCap("nobody", "never-heard-of-it", 0); got != DefaultOutputTokenCap {
		t.Errorf("OutputTokenCap(unknown model) = %d, want %d", got, DefaultOutputTokenCap)
	}
	// A catalog row below the cap keeps its own, smaller figure.
	if got := OutputTokenCap("openai", "gpt-4o", 0); got <= 0 || got > DefaultOutputTokenCap {
		t.Errorf("OutputTokenCap(openai/gpt-4o) = %d, want the catalog figure capped at %d", got, DefaultOutputTokenCap)
	}
}

// A request capped by the room left in its context window takes the smaller
// of the configured cap and the bound; nested bounds tighten to the smallest,
// and a later continuation round gives back the tokens earlier rounds added.
func TestRequestMaxTokensBoundAndClip(t *testing.T) {
	base := context.Background()
	if _, ok := RequestMaxTokens(base); ok {
		t.Fatal("an unbound context must report no output bound")
	}
	if got := ClipMaxOutputTokens(base, 384_000); got != 384_000 {
		t.Fatalf("ClipMaxOutputTokens(unbound, 384000) = %d, want the configured cap", got)
	}

	ctx := WithRequestMaxTokens(base, 300_000)
	if got := ClipMaxOutputTokens(ctx, 384_000); got != 300_000 {
		t.Fatalf("clip 384000 against 300000 = %d, want 300000", got)
	}
	if got := ClipMaxOutputTokens(ctx, 32_000); got != 32_000 {
		t.Fatalf("clip 32000 against 300000 = %d, want the smaller configured cap", got)
	}
	// A second bound only tightens.
	ctx = WithRequestMaxTokens(ctx, 500_000)
	if limit, ok := RequestMaxTokens(ctx); !ok || limit != 300_000 {
		t.Fatalf("nested bound = %d/%t, want 300000", limit, ok)
	}

	if got, ok := RequestMaxTokensAfter(base, 384_000, 1000); !ok || got != 384_000 {
		t.Fatalf("unbound after growth = %d/%t, want 384000", got, ok)
	}
	if got, ok := RequestMaxTokensAfter(ctx, 384_000, 0); !ok || got != 300_000 {
		t.Fatalf("round 1 = %d/%t, want 300000", got, ok)
	}
	if got, ok := RequestMaxTokensAfter(ctx, 384_000, 100_000); !ok || got != 200_000 {
		t.Fatalf("round after 100k growth = %d/%t, want 200000", got, ok)
	}
	if _, ok := RequestMaxTokensAfter(ctx, 384_000, 300_000); ok {
		t.Fatal("growth consuming the whole bound must leave no room")
	}
}

// The DeepSeek Flash incident: a 1M window, a configured 384k output cap, and
// 666,226 projected input tokens. The provider counts input + max_tokens
// against its window; the output budget must therefore come down to the room
// that is left instead of asking for 384k and failing the request.
func TestRequestOutputRoomLeavesRoomForLargeConfiguredOutput(t *testing.T) {
	room := RequestOutputRoom(1_000_000, 666_226)
	if room <= 0 {
		t.Fatalf("room = %d, want a positive output budget", room)
	}
	if room >= 384_000 {
		t.Fatalf("room = %d, want less than the 384k configured cap so input + output stays in the window", room)
	}
	if got := 666_226 + room; got > 1_000_000 {
		t.Fatalf("input + capped output = %d, want <= 1000000", got)
	}
	// At the default 90% auto-compact threshold every window size still leaves
	// a positive output budget (the margin is 1% of the window, floored at a
	// small share on tiny windows).
	for _, window := range []int{4096, 8192, 32_000, 128_000, 1_000_000} {
		if got := RequestOutputRoom(window, window*90/100); got <= 0 {
			t.Errorf("RequestOutputRoom(%d, 90%%) = %d, want a positive budget", window, got)
		}
	}
	if got := RequestOutputRoom(1_000_000, 1_000_000); got != 0 {
		t.Fatalf("room at a full window = %d, want 0", got)
	}
	if got := RequestOutputRoom(0, 0); got != 0 {
		t.Fatalf("room without a window = %d, want 0", got)
	}
}

func TestOutputLimitRecoveryGrowthTokens(t *testing.T) {
	var r OutputLimitRecovery
	growth := r.GrowthTokens(100)
	if growth <= 100 {
		t.Fatalf("GrowthTokens(100) = %d, want the round output plus the resume instruction", growth)
	}
	if got := r.GrowthTokens(-5); got < 1 {
		t.Fatalf("GrowthTokens(-5) = %d, want only the resume instruction", got)
	}
}
