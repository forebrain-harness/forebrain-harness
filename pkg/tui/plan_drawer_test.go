package tui

// plan_drawer_test.go covers the todo drawer: the width split, the pure layout
// over the newest plan frame, what the list shows (and what it deliberately
// hides), and the scroll/clamp behaviour the wheel and plan updates share.
//
// These tests drive the same entries the product does — buildPlanDrawerLayout
// for the layout, the renderer's latestPlanFrameLocked for the data — so a
// change to planText or to the frame routing shows up here rather than only on a
// real screen. They set the package-level terminal size, so none of them may run
// in parallel.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/chroma/v2/lexers"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
)

// planFrameFor builds the plan frame exactly as PlanUpdatedMsg does, so the
// drawer reads the same Content the transcript card shows.
func planFrameFor(payload event.PlanUpdatedPayload) Frame {
	return Frame{Kind: FramePlan, Title: planTitle(payload), Content: planText(payload), Final: true, AgentID: payload.AgentID}
}

func planTodoItem(content, status string) event.PlanUpdateItem {
	return event.PlanUpdateItem{Content: content, Status: status}
}

// planDrawerTestFrame is the seven-item list the real-machine acceptance uses,
// including one long CJK item that must wrap rather than ellipsize.
func planDrawerTestFrame() Frame {
	return planFrameFor(event.PlanUpdatedPayload{
		Items: []event.PlanUpdateItem{
			planTodoItem("归档计划并保留完整中文长路径，验证历史与抽屉都自动软换行而不截断", "completed"),
			planTodoItem("构建修复前二进制", "completed"),
			planTodoItem("新增回归测试", "completed"),
			planTodoItem("修改 pkg/tui/input_events.go 的鼠标交互并验证 hover", "in_progress"),
			planTodoItem("验证中文、路径和很长的事项正文在右侧抽屉中完整换行显示，不出现省略号", "pending"),
			planTodoItem("tmux 真机 A/B 验收", "pending"),
			planTodoItem("收口并清理临时环境", "pending"),
		},
	})
}

// planDrawer283Frame is the 27-item plan-283 list, verbatim from the owner's
// screenshots of the drawer that reported the unit bug: at drawer width 48 its
// items soft-wrap onto 43 display rows, so a row-based hint and an item-based
// one disagree.
func planDrawer283Frame() Frame {
	items := []struct{ text, status string }{
		{"环境准备：worktree 状态确认 + pnpm install + /tmp/283-artifacts", "completed"},
		{"Part A: 原型验证 grep（三条确认痕迹）", "completed"},
		{"B0: 模型授权开关数据面（schema×3 + 迁移 v34 + config_store + 投影 + 快照再生）", "completed"},
		{"B1: 引擎数据面 pkg/turn（类型 + Decide + LastPlanReview + gate）", "pending"},
		{"B1b: 再评审续聊（event 字段 + BuildReReviewPrompt + ContinuePlanReviewSubagent + Reviewer 分支）", "pending"},
		{"B2: 模式状态 PlanHandOff（pkg/state/mode.go）", "in_progress"},
		{"B3: 子代理 model 参数与实时查库", "pending"},
		{"B3b: 内置工具 list_usable_models（注册+卡片+金样）", "pending"},
		{"B4: exit_plan_mode 工具与卡片（交接合同）", "pending"},
		{"B5: 实施提醒与计划模式提示", "pending"},
		{"B6: TUI 接线（chat_surface/channels）", "pending"},
		{"B7: TUI 面板 overlays.go（六行顺序 + 选择器复用 + 数字键1..9）", "pending"},
		{"B8: 网关（approval.go + api_extra.go）", "pending"},
		{"B9: TUI 原型文档同步 tui-prototype.html", "pending"},
		{"B10: fake 真机驱动（TUI 交接+再评审五项证据）", "pending"},
		{"B11: TUI onboard/connect 授权页", "pending"},
		{"B12: 网关模型接口与订阅写入", "pending"},
		{"E1: 能力表按行建键（llm catalog + process config_db）", "pending"},
		{"E2: 所有调用点带行 id（LookupRow/modelHitFor/ContextGaugeOf）", "pending"},
		{"E3+F3: fake driver 真机核对（同名两行能力 + 实测窗口）合并一次会话", "pending"},
		{"F1: 观测键按行（observed.go + tokenizers.go）", "pending"},
		{"F2: 生产调用点带行 id（run/assembly） + 全仓核对", "pending"},
		{"C1: 前端数据层（api.ts + usePendingActions.ts）", "pending"},
		{"C2: PlanApprovalDock.vue 与文案", "pending"},
		{"C3: 测试与 e2e", "pending"},
		{"C4: 网页模型页授权开关", "pending"},
		{"收尾：回归面 + 最终证据 + diff stat + 报告", "pending"},
	}
	var payload event.PlanUpdatedPayload
	for _, it := range items {
		payload.Items = append(payload.Items, planTodoItem(it.text, it.status))
	}
	return planFrameFor(payload)
}

// plainPlanDrawerRows strips the styling so a test can read what the user sees.
func plainPlanDrawerRows(rows []string) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = sgrPattern.ReplaceAllString(row, "")
	}
	return out
}

func TestPlanDrawerWidth(t *testing.T) {
	cases := []struct {
		total, drawer, left int
	}{
		{120, 40, 80},
		{80, 32, 48},
		{60, 30, 30},
		{200, 48, 152},
		{100, 33, 67},
		{40, 20, 20},
		{20, 10, 10},
	}
	for _, tc := range cases {
		drawer, left := planDrawerWidth(tc.total)
		if drawer != tc.drawer || left != tc.left {
			t.Fatalf("planDrawerWidth(%d) = (%d,%d), want (%d,%d)", tc.total, drawer, left, tc.drawer, tc.left)
		}
		if drawer+left != tc.total {
			t.Fatalf("planDrawerWidth(%d) splits into %d columns, want %d", tc.total, drawer+left, tc.total)
		}
		if drawer*2 > tc.total {
			t.Fatalf("planDrawerWidth(%d) gives the drawer %d columns, more than half the terminal", tc.total, drawer)
		}
	}
}

// Every row of a split frame is exactly the terminal width: the history region
// plus the drawer's own cells. A row one cell short leaves a hole at the right
// edge; one cell long wraps the terminal and shifts every row below it.
func TestPlanDrawerLayoutRowsFillTheTerminalWidth(t *testing.T) {
	frame := planDrawerTestFrame()
	for _, total := range []int{120, 80, 60} {
		drawerWidth, leftWidth := planDrawerWidth(total)
		layout := buildPlanDrawerLayout(frame, drawerWidth, 30, 0, true)
		layout.leftWidth = leftWidth
		for row := 0; row < 30; row++ {
			line := planDrawerBlankCells(layout, row, false)
			if got := displayLineWidth(line); got != total {
				t.Fatalf("width %d row %d paints %d cells, want %d: %q", total, row, got, total, line)
			}
			if strings.Contains(line, "\x1b[K") {
				t.Fatalf("width %d row %d fills its tail with \\x1b[K: %q", total, row, line)
			}
		}
	}
}

func TestPlanDrawerLayoutTitleAndCloseSpan(t *testing.T) {
	layout := buildPlanDrawerLayout(planDrawerTestFrame(), 40, 30, 0, true)
	if layout.title != "Updated Plan" {
		t.Fatalf("title = %q, want the plan frame's default title", layout.title)
	}
	// The close control occupies the title row's rightmost three body cells:
	// half-open [D-4, D-1) — columns 36, 37 and 38 for D = 40.
	if layout.closeSpan.row != 0 || layout.closeSpan.startCol != 36 || layout.closeSpan.endCol != 39 {
		t.Fatalf("close span = %+v, want row 0, cols [36,39)", layout.closeSpan)
	}
	titleRow := sgrPattern.ReplaceAllString(layout.planDrawerScreenRow(0, false), "")
	if !strings.Contains(titleRow, "Updated Plan") || !strings.Contains(titleRow, "×") {
		t.Fatalf("title row = %q, want the title and the close glyph", titleRow)
	}
	if got := displayLineWidth(layout.planDrawerScreenRow(0, false)); got != 40 {
		t.Fatalf("title row paints %d cells, want 40", got)
	}
	// The divider opens the drawer's column and the close control closes the
	// title row's body, followed by the body's one-cell right padding.
	if !strings.HasPrefix(titleRow, "│ ") {
		t.Fatalf("title row = %q, want it to open with the divider and one pad", titleRow)
	}
	if !strings.HasSuffix(titleRow, " ×  ") {
		t.Fatalf("title row = %q, want it to end with the close control", titleRow)
	}
	if !layout.closeSpan.contains(37, 0) || layout.closeSpan.contains(39, 0) || layout.closeSpan.contains(35, 0) {
		t.Fatalf("close span %+v is not the title row's last three body cells", layout.closeSpan)
	}
	// Hovering the close control paints only its own three cells.
	hovered := layout.planDrawerScreenRow(0, true)
	if !strings.Contains(hovered, "\x1b[48;5;"+hoverBackgroundColor+"m × \x1b[0m") {
		t.Fatalf("hovered title row = %q, want the close control on the hover background", hovered)
	}
	if got := displayLineWidth(hovered); got != 40 {
		t.Fatalf("hovered title row paints %d cells, want 40", got)
	}
}

// A plan whose title is long, and a terminal narrower than the title needs, must
// still produce a title row of exactly the drawer width.
func TestPlanDrawerLayoutLongTitleKeepsTheCloseControl(t *testing.T) {
	frame := planFrameFor(event.PlanUpdatedPayload{
		Title: "一条非常非常长的中文计划标题，长度远超抽屉宽度所允许的范围，用于验证标题截断后关闭控件仍在原位",
		Items: []event.PlanUpdateItem{planTodoItem("唯一事项", "in_progress")},
	})
	layout := buildPlanDrawerLayout(frame, 40, 10, 0, true)
	row := layout.planDrawerScreenRow(0, false)
	if got := displayLineWidth(row); got != 40 {
		t.Fatalf("long-title row paints %d cells, want 40", got)
	}
	if layout.closeSpan.contains(37, 0) == false {
		t.Fatalf("close span %+v does not cover the title row's last cells", layout.closeSpan)
	}
}

func TestPlanDrawerLatestFrame(t *testing.T) {
	r := newComposerRenderer(t, 120, 40)
	r.RenderFrame(Frame{Kind: FrameStatus, Final: true, Content: "working"})
	first := planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{planTodoItem("第一版事项", "in_progress")}})
	r.RenderFrame(first)
	second := planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{planTodoItem("第二版事项", "completed")}})
	r.RenderFrame(second)

	r.mu.Lock()
	got, ok := r.latestPlanFrameLocked()
	r.mu.Unlock()
	if !ok {
		t.Fatal("latestPlanFrameLocked found no plan frame")
	}
	if !strings.Contains(got.Content, "第二版事项") || strings.Contains(got.Content, "第一版事项") {
		t.Fatalf("latest plan frame = %q, want the newest one", got.Content)
	}

	// A subagent's view answers with that subagent's own plan, and the
	// conversation keeps its own: the drawer never mixes two agents' lists.
	sub := planFrameFor(event.PlanUpdatedPayload{
		AgentID: "sub-1",
		Items:   []event.PlanUpdateItem{planTodoItem("子代理事项", "pending")},
	})
	vm := r.ensurePerAgentVM("sub-1")
	vm.append(sub)

	r.SetActiveView("sub-1")
	r.mu.Lock()
	got, ok = r.latestPlanFrameLocked()
	r.mu.Unlock()
	if !ok || !strings.Contains(got.Content, "子代理事项") {
		t.Fatalf("subagent view's latest plan frame = %q (ok=%v), want the subagent's own list", got.Content, ok)
	}
	r.SetActiveView("")
	r.mu.Lock()
	got, ok = r.latestPlanFrameLocked()
	r.mu.Unlock()
	if !ok || !strings.Contains(got.Content, "第二版事项") {
		t.Fatalf("conversation's latest plan frame = %q (ok=%v), want its own list back", got.Content, ok)
	}
}

// A plan list is shown with its own status glyphs and hanging indents.
func TestPlanDrawerContent(t *testing.T) {
	layout := buildPlanDrawerLayout(planDrawerTestFrame(), 40, 40, 0, true)
	rows := plainPlanDrawerRows(layout.rows)
	if len(rows) == 0 {
		t.Fatal("drawer laid out no rows for a seven-item plan")
	}
	join := strings.Join(rows, "\n")
	for _, want := range []string{"归档计划", "构建修复前二进制", "新增回归测试", "input_events.go", "tmux 真机 A/B 验收", "收口并清理临时环境"} {
		if !strings.Contains(join, want) {
			t.Fatalf("drawer rows are missing %q:\n%s", want, join)
		}
	}
	for _, row := range rows {
		if strings.Contains(row, "…") {
			t.Fatalf("drawer row is ellipsized: %q", row)
		}
		if got := displayLineWidth(row); got > planDrawerBodyWidth(40) {
			t.Fatalf("drawer row is %d cells wide, over the %d-cell body: %q", got, planDrawerBodyWidth(40), row)
		}
	}
	// The active item is the one bright row; its continuation rows hang under
	// the item's text rather than under the glyph.
	if layout.activeRow < 0 {
		t.Fatal("drawer found no ▣ item")
	}
	activeRow := sgrPattern.ReplaceAllString(layout.rows[layout.activeRow], "")
	if !strings.HasPrefix(activeRow, "▣ ") {
		t.Fatalf("active row = %q, want it to start with the ▣ glyph", activeRow)
	}
	for i := layout.activeRow + 1; i < len(layout.rows); i++ {
		row := sgrPattern.ReplaceAllString(layout.rows[i], "")
		if strings.HasPrefix(row, " ") && !strings.HasPrefix(row, "▣") {
			// A wrapped continuation of some item: it is indented past the
			// glyph column so text lines up with the item's own text.
			if !strings.HasPrefix(row, "  ") {
				t.Fatalf("continuation row %d is not aligned with the item text: %q", i, row)
			}
			continue
		}
		break
	}

	// An emptied list is shown as its placeholder, not as nothing at all.
	empty := planFrameFor(event.PlanUpdatedPayload{})
	emptyLayout := buildPlanDrawerLayout(empty, 40, 20, 0, true)
	if got := strings.Join(plainPlanDrawerRows(emptyLayout.rows), "\n"); !strings.Contains(got, "(empty plan)") {
		t.Fatalf("empty plan drawer = %q, want the (empty plan) placeholder", got)
	}
}

// A CJK item wider than the body wraps onto as many rows as it needs, with no
// character split in half and no ellipsis.
func TestPlanDrawerContentWrapsCJKLines(t *testing.T) {
	long := "验证中文、路径和很长的事项正文在右侧抽屉中完整换行显示，不出现省略号，并且每一行都不超过抽屉正文的显示宽度"
	frame := planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{planTodoItem(long, "pending")}})
	layout := buildPlanDrawerLayout(frame, 40, 40, 0, true)
	rows := plainPlanDrawerRows(layout.rows)
	if len(rows) < 2 {
		t.Fatalf("long CJK item stayed on %d row(s), want it wrapped: %q", len(rows), rows)
	}
	var joined strings.Builder
	for _, row := range rows {
		if got := displayLineWidth(row); got > planDrawerBodyWidth(40) {
			t.Fatalf("wrapped row is %d cells wide, over the %d-cell body: %q", got, planDrawerBodyWidth(40), row)
		}
		joined.WriteString(strings.TrimSpace(row))
	}
	if !strings.Contains(joined.String(), long) {
		t.Fatalf("wrapping lost item text:\n%s", joined.String())
	}
}

// The overflow hint speaks the list's own unit: a todo item counts once however
// many rows it wraps onto. The owner read "16 below" beside a list that had 10
// todos left, because the hint summed the display rows those todos occupy.
func TestPlanDrawerOverflowHintCountsItems(t *testing.T) {
	layout := buildPlanDrawerLayout(planDrawer283Frame(), 48, 29, 0, true)
	if got := layout.planDrawerHint(); got != "10 below" {
		t.Fatalf("hint = %q, want %q: 27 items wrap onto 43 rows and items 1..17 are on screen", got, "10 below")
	}
	atEnd := buildPlanDrawerLayout(planDrawer283Frame(), 48, 29, 1<<20, false)
	if got := atEnd.planDrawerHint(); got != "8 above" {
		t.Fatalf("hint = %q, want %q: items 1..8 are wholly above the window", got, "8 above")
	}
	// The same frame one row taller also shows item 18's first row, and an
	// item the window cuts counts as seen.
	taller := buildPlanDrawerLayout(planDrawer283Frame(), 48, 30, 0, true)
	if got := taller.planDrawerHint(); got != "9 below" {
		t.Fatalf("hint = %q, want %q: item 18's first row is on screen", got, "9 below")
	}
}

// An entry the window cuts is partly on screen, so it is not something the
// reader has yet to reach: when such an entry is the only content past an edge
// there is no number to report, and the list keeps the row the hint held.
func TestPlanDrawerOverflowHintSkipsACutItem(t *testing.T) {
	two := planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{
		planTodoItem("短", "completed"),
		planTodoItem("验证中文、路径和很长的事项正文在右侧抽屉中完整换行显示，不出现省略号，并且每一行都不超过抽屉正文的显示宽度", "pending"),
	}})
	cut := buildPlanDrawerLayout(two, 40, 4, 0, true)
	if cut.hintRow || cut.planDrawerHint() != "" {
		t.Fatalf("hintRow=%v hint=%q, want no hint: the only content past the edge is one cut item", cut.hintRow, cut.planDrawerHint())
	}
	if cut.rowsTotal <= 3 || len(cut.rows) != 3 {
		t.Fatalf("rowsTotal=%d visible=%d, want the long item taller than the 3-row body with every row kept", cut.rowsTotal, len(cut.rows))
	}
}

// A plan frame with no items — the markdown text a written plan puts in the
// frame — has no list for the reader to count, so the hint keeps counting
// display rows there.
func TestPlanDrawerOverflowHintCountsRowsWithoutItems(t *testing.T) {
	plain := Frame{Kind: FramePlan, Title: "Plan", Content: strings.Join([]string{
		"第一行很长的中文计划正文用于验证换行以后逐行计入溢出提示",
		"第二行很长的中文计划正文用于验证换行以后逐行计入溢出提示",
		"第三行很长的中文计划正文用于验证换行以后逐行计入溢出提示",
		"第四行很长的中文计划正文用于验证换行以后逐行计入溢出提示",
	}, "\n")}
	layout := buildPlanDrawerLayout(plain, 40, 5, 0, true)
	if layout.rowsTotal != 8 || len(layout.rows) != 3 {
		t.Fatalf("plain frame laid out rowsTotal=%d visible=%d, want 8 / 3 (2 rows per line)", layout.rowsTotal, len(layout.rows))
	}
	if layout.above != 0 || layout.below != layout.rowsTotal-len(layout.rows) {
		t.Fatalf("plain frame reports above %d / below %d, want row counts 0 / %d: %+v", layout.above, layout.below, layout.rowsTotal-len(layout.rows), layout)
	}
	if hint := layout.planDrawerHint(); hint != "5 below" {
		t.Fatalf("hint = %q, want %q (display rows, because a plain frame has no items)", hint, "5 below")
	}
}

func TestPlanDrawerScroll(t *testing.T) {
	frame := planDrawerTestFrame()
	const height = 8

	// Opening focuses the active item: with seven items and a short drawer the
	// list scrolls far enough to show the ▣ row instead of leaving it below the
	// fold.
	focused := buildPlanDrawerLayout(frame, 40, height, 0, true)
	if focused.activeRow < 0 {
		t.Fatal("no active row to focus")
	}
	if focused.activeRow < focused.scroll || focused.activeRow >= focused.scroll+len(focused.rows) {
		t.Fatalf("opening left the active row %d outside the visible rows [%d,%d)", focused.activeRow, focused.scroll, focused.scroll+len(focused.rows))
	}
	// above counts items: a list at its top reports none.
	if focused.above != 0 {
		t.Fatalf("above = %d at the top of the list, want 0", focused.above)
	}

	// Once the user has scrolled the list themselves, a plan update only
	// clamps the offset: it never pulls the list back to the active item.
	manual := buildPlanDrawerLayout(frame, 40, height, 2, false)
	if manual.scroll != 2 {
		t.Fatalf("manual scroll moved to %d, want to stay at 2", manual.scroll)
	}
	// Scrolling two display rows past the first item leaves exactly that one
	// item wholly above the window.
	if manual.above != 1 {
		t.Fatalf("above = %d after scrolling past the first (two-row) item, want 1", manual.above)
	}
	// An offset past the end is clamped, and a list at its end reports no
	// items below.
	clamped := buildPlanDrawerLayout(frame, 40, height, 1<<20, false)
	if clamped.below != 0 {
		t.Fatalf("below = %d at the end of the list, want 0", clamped.below)
	}
	if clamped.scroll != clamped.rowsTotal-len(clamped.rows) {
		t.Fatalf("clamped scroll = %d, want %d (rows %d, visible %d)", clamped.scroll, clamped.rowsTotal-len(clamped.rows), clamped.rowsTotal, len(clamped.rows))
	}
	if clamped.above == 0 {
		t.Fatalf("a list scrolled to its end reports no items above: %+v", clamped)
	}

	// A list that fits does not pretend to scroll.
	short := buildPlanDrawerLayout(planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{planTodoItem("只有一条", "in_progress")}}), 40, 20, 5, false)
	if short.scroll != 0 || short.above != 0 || short.below != 0 {
		t.Fatalf("a one-item list reports scroll %d, above %d, below %d; want 0,0,0", short.scroll, short.above, short.below)
	}
	if hint := short.planDrawerHint(); hint != "" {
		t.Fatalf("a list that fits shows the overflow hint %q", hint)
	}

	// The overflow hint reports both directions in items; one-row items keep
	// that number unambiguous.
	seven := planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{
		planTodoItem("一", "pending"), planTodoItem("二", "pending"),
		planTodoItem("三", "pending"), planTodoItem("四", "pending"),
		planTodoItem("五", "pending"), planTodoItem("六", "pending"),
		planTodoItem("七", "pending"),
	}})
	both := buildPlanDrawerLayout(seven, 40, 5, 1, false)
	if hint := both.planDrawerHint(); hint != "1 above 3 below" {
		t.Fatalf("hint = %q, want %q", hint, "1 above 3 below")
	}
	overflowing := buildPlanDrawerLayout(frame, 40, 6, 1, false)
	if overflowing.planDrawerMaxScroll() != overflowing.rowsTotal-len(overflowing.rows) {
		t.Fatalf("max scroll = %d, want %d", overflowing.planDrawerMaxScroll(), overflowing.rowsTotal-len(overflowing.rows))
	}

	// No active item: the list starts at the first row.
	noActive := buildPlanDrawerLayout(planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{
		planTodoItem("一", "completed"),
		planTodoItem("二", "pending"),
		planTodoItem("三", "pending"),
		planTodoItem("四", "pending"),
		planTodoItem("五", "pending"),
		planTodoItem("六", "pending"),
		planTodoItem("七", "pending"),
	}}), 40, 5, 0, true)
	if noActive.activeRow != -1 {
		t.Fatalf("activeRow = %d for a list with no ▣ item, want -1", noActive.activeRow)
	}
	if noActive.scroll != 0 {
		t.Fatalf("a list with no active item starts at row %d, want 0", noActive.scroll)
	}
}

// The overflow hint eats a body row only when there is something to report and
// room to keep two content rows, so a list that exactly fits is not truncated by
// a hint row it does not need.
func TestPlanDrawerScrollHintRowBudget(t *testing.T) {
	three := planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{
		planTodoItem("一", "in_progress"),
		planTodoItem("二", "pending"),
		planTodoItem("三", "pending"),
	}})
	// height 4 = title + three item rows: everything fits, no hint row.
	fits := buildPlanDrawerLayout(three, 40, 4, 0, true)
	if len(fits.rows) != 3 {
		t.Fatalf("three one-row items in a height-4 drawer laid out %d rows, want 3", len(fits.rows))
	}
	if hint := fits.planDrawerHint(); hint != "" {
		t.Fatalf("hint = %q, want none when the list fits", hint)
	}
	// height 3 = title + two item rows, and the list keeps those two rows
	// rather than spending one of them on the hint.
	tight := buildPlanDrawerLayout(three, 40, 3, 0, true)
	if len(tight.rows) != 2 {
		t.Fatalf("height-3 drawer laid out %d rows, want 2", len(tight.rows))
	}
	if hint := tight.planDrawerHint(); hint != "" {
		t.Fatalf("hint = %q, want none when the hint would cost half the list", hint)
	}

	// With room for two content rows and a hint, an overflowing list reports
	// what is left below it.
	five := planFrameFor(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{
		planTodoItem("一", "in_progress"),
		planTodoItem("二", "pending"),
		planTodoItem("三", "pending"),
		planTodoItem("四", "pending"),
		planTodoItem("五", "pending"),
	}})
	overflows := buildPlanDrawerLayout(five, 40, 4, 0, true)
	if len(overflows.rows) != 2 {
		t.Fatalf("height-4 drawer laid out %d rows, want 2 (title + hint are fixed)", len(overflows.rows))
	}
	if hint := overflows.planDrawerHint(); hint != "3 below" {
		t.Fatalf("hint = %q, want %q", hint, "3 below")
	}
}

// newPlanDrawerScreen is a viewport renderer sized to a fixed terminal, with
// the renderer's own output captured so a test can read what was painted.
func newPlanDrawerScreen(t *testing.T, width, height int) *Renderer {
	t.Helper()
	r, _ := newPlanDrawerScreenWithOut(t, width, height)
	return r
}

// newPlanDrawerScreenWithOut also returns the renderer's own output, which is
// how a hover test proves a repeated report writes nothing.
func newPlanDrawerScreenWithOut(t *testing.T, width, height int) (*Renderer, *bytes.Buffer) {
	t.Helper()
	setForcedTermSize(width, height)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	t.Cleanup(func() { drainCaretRequest() })
	return r, &out
}

// fillPlanDrawerTranscript gives the renderer a transcript with something to
// reflow: long history lines, a full-bleed user card, and a plan frame.
func fillPlanDrawerTranscript(r *Renderer) {
	for i := 0; i < 8; i++ {
		r.RenderFrame(Frame{Kind: FrameAssistant, Final: true, Content: fmt.Sprintf(
			"历史消息第 %d 条，内容足够长，以便在历史区域变窄之后必须重新换行：the quick brown fox jumps over the lazy dog", i)})
	}
	r.RenderFrame(Frame{Kind: FrameUser, Final: true, Content: "建立七项待办并保留足够长的历史消息用于分栏重排验收"})
	r.RenderFrame(Frame{Kind: FrameAssistant, Final: true, Content: "好的，已经建立待办并开始执行。"})
	r.RenderFrame(planDrawerTestFrame())
}

// ansiEscapePattern matches every escape sequence a painted row can carry: the
// SGR styling, plus the cursor/erase controls some rows end with (the composer's
// status and preview rows terminate in \x1b[K rather than padding themselves to
// the terminal width). A cell reader has to drop all of them — an escape is not
// a glyph, and the erase leaves the terminal showing blank cells.
var ansiEscapePattern = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")

// drawnCellAt returns the rune the terminal shows at a 0-based display column
// of a painted row, and "" past the end of what the row paints.
func drawnCellAt(row string, col int) string {
	plain := ansiEscapePattern.ReplaceAllString(row, "")
	at := 0
	for _, rn := range plain {
		width := runewidth.RuneWidth(rn)
		if at <= col && col < at+width {
			return string(rn)
		}
		at += width
	}
	return ""
}

// planDrawerOpenForTest opens the drawer the way a click on the progress token
// does, without going through the mouse protocol.
func planDrawerOpenForTest(t *testing.T, r *Renderer) {
	t.Helper()
	r.mu.Lock()
	opened := r.openPlanDrawerLocked()
	r.mu.Unlock()
	if !opened {
		t.Fatal("the drawer did not open over a transcript that has a plan frame")
	}
}

// TestPlanDrawerSplitNarrowsTheHistoryAndKeepsTheComposer is the core of the
// "non-covering" half of the contract: the history region gives the drawer its
// columns and reflows, while the composer's own rows, its caret and the body
// height stay exactly as they were.
func TestPlanDrawerSplitNarrowsTheHistoryAndKeepsTheComposer(t *testing.T) {
	const width, height = 120, 40
	r := newPlanDrawerScreen(t, width, height)
	fillPlanDrawerTranscript(r)
	cursor := 3
	r.RenderComposerState(ComposerRenderState{Text: "draft text", Cursor: &cursor})

	composerBefore := append([]string(nil), r.vpLastComposer.lines...)
	cursorRowBefore, cursorColBefore := r.vpLastComposer.cursorRow, r.vpLastComposer.cursorCol
	bodyHeightBefore := r.vpBodyHeight
	caretBefore := [2]int{r.cursorScreenRow, r.cursorScreenCol}

	planDrawerOpenForTest(t, r)

	if !r.vpDrawerOpen {
		t.Fatal("the paint did not record an open drawer")
	}
	if got, want := r.vpDrawerLayout.leftWidth, 80; got != want {
		t.Fatalf("history region is %d columns, want %d (120 - 40)", got, want)
	}
	if r.vpBodyHeight != bodyHeightBefore {
		t.Fatalf("body height changed from %d to %d; the drawer must not steal composer rows", bodyHeightBefore, r.vpBodyHeight)
	}
	if strings.Join(r.vpLastComposer.lines, "\n") != strings.Join(composerBefore, "\n") {
		t.Fatalf("the composer changed when the drawer opened:\nbefore:\n%s\nafter:\n%s",
			strings.Join(composerBefore, "\n"), strings.Join(r.vpLastComposer.lines, "\n"))
	}
	if r.vpLastComposer.cursorRow != cursorRowBefore || r.vpLastComposer.cursorCol != cursorColBefore {
		t.Fatalf("the composer caret moved from (%d,%d) to (%d,%d)", cursorRowBefore, cursorColBefore, r.vpLastComposer.cursorRow, r.vpLastComposer.cursorCol)
	}
	if got := [2]int{r.cursorScreenRow, r.cursorScreenCol}; got != caretBefore {
		t.Fatalf("the hardware caret moved from %v to %v", caretBefore, got)
	}

	// Every body row is exactly the terminal width, and the seam is the
	// drawer's divider at the history region's last column + 1.
	for row := 0; row < r.vpBodyHeight; row++ {
		painted := r.vpPainted[row]
		if got := displayLineWidth(painted); got != width {
			t.Fatalf("body row %d paints %d cells, want exactly %d: %q", row, got, width, painted)
		}
		if got := drawnCellAt(painted, r.vpDrawerLayout.leftWidth); got != "│" {
			t.Fatalf("body row %d has %q at the seam column %d, want the divider: %q", row, got, r.vpDrawerLayout.leftWidth, painted)
		}
		if strings.Contains(painted, "\x1b[K") {
			t.Fatalf("body row %d fills its tail with \\x1b[K: %q", row, painted)
		}
	}
	// The history itself was laid out narrower. Plain blocks keep the region's
	// right padding; a user card is full-bleed and runs one padding column
	// further, exactly to the divider.
	for _, b := range r.vm.blocks {
		span, ok := r.vpLastRender.spanForBlock(b.id)
		if !ok {
			continue
		}
		budget := r.vpDrawerLayout.leftWidth - viewportRightPadding
		if b.frame.Kind == FrameUser {
			budget = r.vpDrawerLayout.leftWidth
		}
		for row := span.startRow; row < span.startRow+span.rowCount; row++ {
			if got := displayLineWidth(r.vpLastRender.allLines[row]); got > budget {
				t.Fatalf("%s block line %d is %d columns wide, over its %d-column budget: %q",
					b.frame.Kind, row, got, budget, r.vpLastRender.allLines[row])
			}
		}
	}
	// The drawer's head is on the first body row.
	titleRow := r.vpPainted[0]
	if !strings.Contains(sgrPattern.ReplaceAllString(titleRow, ""), "Updated Plan") {
		t.Fatalf("the drawer's title is not on the first body row: %q", titleRow)
	}
	// The close control sits in the middle of its three-cell zone, which is the
	// title row's rightmost three body cells.
	closeCell := r.vpDrawerLayout.leftWidth + r.vpDrawerLayout.closeSpan.startCol + 1
	if got := drawnCellAt(titleRow, closeCell); got != "×" {
		t.Fatalf("the close control is not drawn at column %d (found %q): %q", closeCell, got, titleRow)
	}
}

// Opening the drawer must reflow the history rather than clip it: the same text
// comes back, wrapped at the narrower width.
func TestPlanDrawerSplitReflowsTheHistory(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	long := "这一条历史消息很长，用来验证变窄之后每一行都按新的宽度重新换行而不是被裁掉或者被抽屉覆盖 the quick brown fox jumps over the lazy dog again and again"
	r.RenderFrame(Frame{Kind: FrameAssistant, Final: true, Content: long})
	r.RenderFrame(planDrawerTestFrame())

	widthBefore := 0
	for _, line := range r.vpLastRender.allLines {
		if got := displayLineWidth(line); got > widthBefore {
			widthBefore = got
		}
	}
	planDrawerOpenForTest(t, r)
	widthAfter := 0
	for _, line := range r.vpLastRender.allLines {
		if got := displayLineWidth(line); got > widthAfter {
			widthAfter = got
		}
	}
	if widthAfter >= widthBefore {
		t.Fatalf("the transcript did not reflow: widest line %d columns before, %d after narrowing", widthBefore, widthAfter)
	}
	if widthAfter > r.vpDrawerLayout.leftWidth {
		t.Fatalf("a transcript line is still %d columns wide, past the %d-column region", widthAfter, r.vpDrawerLayout.leftWidth)
	}
	var joined strings.Builder
	for _, line := range r.vpLastRender.allLines {
		joined.WriteString(strings.TrimSpace(sgrPattern.ReplaceAllString(line, "")))
	}
	if !strings.Contains(joined.String(), "again and again") {
		t.Fatalf("reflowing dropped history text:\n%s", joined.String())
	}
}

// A reader who scrolled away from the bottom keeps the block they were reading
// at the top of the narrower region — the anchor is a block and a row inside it,
// not a row offset that the rewrap would invalidate.
func TestPlanDrawerSplitKeepsTheReaderPosition(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 30)
	fillPlanDrawerTranscript(r)
	r.ViewportScroll(-14)

	topBlock, _ := r.vpLastRender.blockAtRow(0)
	if topBlock < 0 {
		t.Fatalf("the test did not scroll onto a block (top row is a gap)")
	}
	spanBefore, ok := r.vpLastRender.spanForBlock(topBlock)
	if !ok {
		t.Fatal("top block has no span")
	}
	relBefore := r.vpLastRender.firstRow - spanBefore.startRow

	planDrawerOpenForTest(t, r)

	topAfter, _ := r.vpLastRender.blockAtRow(0)
	if topAfter != topBlock {
		t.Fatalf("the top of the history moved from block %d to %d across the reflow", topBlock, topAfter)
	}
	spanAfter, ok := r.vpLastRender.spanForBlock(topBlock)
	if !ok {
		t.Fatal("top block lost its span")
	}
	if relAfter := r.vpLastRender.firstRow - spanAfter.startRow; relAfter != relBefore {
		t.Fatalf("the reader's row inside block %d moved from %d to %d", topBlock, relBefore, relAfter)
	}
	if r.vpFollow {
		t.Fatal("opening the drawer re-armed follow mode and dropped the reader's position")
	}
}

// A slash/overlay panel replaces the composer and shortens the history region.
// The drawer stays open, its own row count follows the shorter body, and it
// registers no progress hot zone for a status row that is not on screen.
func TestPlanDrawerSplitSurvivesAnOverlay(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 30)
	fillPlanDrawerTranscript(r)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "draft", Cursor: &cursor})
	r.installTransientStatus(transientSourceWorking, func(string) string {
		return "| Working (3s • esc to interrupt) ☑3/7"
	})
	t.Cleanup(func() { r.FinishTransientStatus(transientSourceWorking) })

	planDrawerOpenForTest(t, r)
	bodyBefore := r.vpBodyHeight
	if r.vpProgressSpan.row < 0 {
		t.Fatalf("no progress hot zone for a status line that shows ☑3/7 (span %+v)", r.vpProgressSpan)
	}

	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("overlay line %d", i)
	}
	r.BeginComposerOverlay()
	r.SetOverlayComposer(lines, -1, 0)

	if !r.planDrawer.open || !r.vpDrawerOpen {
		t.Fatal("the drawer closed when an overlay took the composer")
	}
	if r.vpBodyHeight >= bodyBefore {
		t.Fatalf("the history region did not shrink for the overlay: %d then %d rows", bodyBefore, r.vpBodyHeight)
	}
	if r.vpProgressSpan.row >= 0 {
		t.Fatalf("an overlay frame registered a progress hot zone at %+v; there is no status row on it", r.vpProgressSpan)
	}
	for row := 0; row < r.vpBodyHeight; row++ {
		if got := drawnCellAt(r.vpPainted[row], r.vpDrawerLayout.leftWidth); got != "│" {
			t.Fatalf("body row %d lost the divider beside the overlay: %q", row, r.vpPainted[row])
		}
	}
}

// The floating jump control belongs to the history region: with the drawer open
// it centres on the left column and never lands on the list.
func TestPlanDrawerSplitJumpStaysLeft(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 30)
	fillPlanDrawerTranscript(r)
	planDrawerOpenForTest(t, r)
	r.ViewportScroll(-10)

	span := r.jumpButtonSpanLocked()
	if span.row < 0 {
		t.Fatal("the jump control is not shown over a scrolled transcript")
	}
	if span.endCol > r.vpDrawerLayout.leftWidth || span.startCol < 0 {
		t.Fatalf("jump control spans columns [%d,%d), outside the %d-column history region", span.startCol, span.endCol, r.vpDrawerLayout.leftWidth)
	}
	if span.row >= r.vpBodyHeight {
		t.Fatalf("jump control sits on row %d, below the %d-row body", span.row, r.vpBodyHeight)
	}
	// The control is painted by addressing its own cells inside the row, so
	// the row keeps its width and the label lands in the history region.
	cup := fmt.Sprintf("\x1b[%d;%dH", span.row+1, span.startCol+1)
	if !strings.Contains(r.vpPainted[span.row], cup) {
		t.Fatalf("the jump control is not addressed at column %d of row %d: %q", span.startCol+1, span.row+1, r.vpPainted[span.row])
	}
}

// A user-message card is full-bleed: with the drawer open it runs exactly to the
// divider instead of being clipped a column short of it.
func TestPlanDrawerSplitUserCardReachesTheDivider(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	planDrawerOpenForTest(t, r)

	userBlock := -1
	for _, b := range r.vm.blocks {
		if b.frame.Kind == FrameUser {
			userBlock = b.id
		}
	}
	if userBlock < 0 {
		t.Fatal("no user card in the transcript")
	}
	span, ok := r.vpLastRender.spanForBlock(userBlock)
	if !ok {
		t.Fatal("the user card was not painted")
	}
	row := span.startRow - r.vpLastRender.firstRow
	if row < 0 || row >= r.vpBodyHeight {
		t.Fatalf("the user card's first row (%d) is off screen", row)
	}
	if got := drawnCellAt(r.vpPainted[row], r.vpDrawerLayout.leftWidth-2); got != "─" {
		t.Fatalf("the user card's rule stops short of the divider: column %d is %q in %q", r.vpDrawerLayout.leftWidth-2, got, r.vpPainted[row])
	}
	if got := drawnCellAt(r.vpPainted[row], r.vpDrawerLayout.leftWidth); got != "│" {
		t.Fatalf("the divider is not the cell after the user card: %q", got)
	}
}

// Closing the drawer gives the history its width back, leaving the composer and
// the reading position exactly as they were.
func TestPlanDrawerSplitCloseRestoresTheLayout(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "draft", Cursor: &cursor})
	fullWidthLines := len(r.vpLastRender.allLines)
	composerBefore := append([]string(nil), r.vpLastComposer.lines...)

	planDrawerOpenForTest(t, r)
	r.mu.Lock()
	closed := r.closePlanDrawerLocked()
	r.mu.Unlock()
	if !closed {
		t.Fatal("closePlanDrawerLocked reported nothing to close")
	}
	if r.vpDrawerOpen {
		t.Fatal("the drawer is still recorded as painted after closing")
	}
	if got := len(r.vpLastRender.allLines); got != fullWidthLines {
		t.Fatalf("the transcript kept its narrow layout after closing: %d lines, want %d", got, fullWidthLines)
	}
	if strings.Join(r.vpLastComposer.lines, "\n") != strings.Join(composerBefore, "\n") {
		t.Fatalf("the composer changed when the drawer closed")
	}
	for row := 0; row < r.vpBodyHeight; row++ {
		if got := displayLineWidth(r.vpPainted[row]); got > 120 {
			t.Fatalf("body row %d paints %d cells after closing", row, got)
		}
	}
}

// A view switch and a session reset both drop the drawer's geometry with the
// plan it described.
func TestPlanDrawerSplitClosedByViewSwitchAndSessionReset(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	r.RenderFrame(planFrameFor(event.PlanUpdatedPayload{
		AgentID: "sub-1",
		Items:   []event.PlanUpdateItem{planTodoItem("子代理事项", "in_progress")},
	}))
	planDrawerOpenForTest(t, r)

	r.SetActiveView("sub-1")
	if r.planDrawer.open || r.vpDrawerOpen {
		t.Fatal("the drawer survived a view switch; it belongs to the view it was opened on")
	}

	r.SetActiveView("")
	planDrawerOpenForTest(t, r)
	r.ViewportResetSession()
	if r.planDrawer.open || r.vpDrawerOpen {
		t.Fatal("the drawer survived a session reset")
	}
}

// installPlanProgressStatus puts the live working line on screen with the plan
// progress token on it, the way a running turn does.
func installPlanProgressStatus(t *testing.T, r *Renderer, line string) {
	t.Helper()
	r.installTransientStatus(transientSourceWorking, func(string) string { return line })
	t.Cleanup(func() { r.FinishTransientStatus(transientSourceWorking) })
}

// The ☑N/M token is the drawer's entry, and only the token is: the hot zone
// starts on the ☑ and covers the numbers the terminal actually draws.
func TestPlanDrawerProgressTokenIsTheEntry(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	installPlanProgressStatus(t, r, "| Working (3s • esc to interrupt) ☑3/7 修改 pkg/tui/input_events.go 的鼠标交互")

	span := r.vpProgressSpan
	if span.row < r.vpBodyHeight {
		t.Fatalf("progress hot zone is on row %d, inside the %d-row transcript", span.row, r.vpBodyHeight)
	}
	if got := drawnCellAt(r.vpPainted[span.row], span.startCol); got != "☑" {
		t.Fatalf("the hot zone starts on %q, not the ☑ of the drawn token: %q", got, r.vpPainted[span.row])
	}
	if got, want := span.endCol-span.startCol, 4; got != want {
		t.Fatalf("hot zone is %d cells wide, want %d (☑3/7)", got, want)
	}
	// The active task text after the token is not part of the entry.
	if got := drawnCellAt(r.vpPainted[span.row], span.endCol); got != " " {
		t.Fatalf("hot zone runs into %q past the token; the task text must stay outside it", got)
	}

	clickAt(r, span.startCol+1, span.row)
	if !r.planDrawer.open || !r.vpDrawerOpen {
		t.Fatal("clicking the progress token did not open the drawer")
	}
	// Clicking the same token again closes it.
	clickAt(r, span.startCol+1, span.row)
	if r.planDrawer.open || r.vpDrawerOpen {
		t.Fatal("clicking the progress token again did not close the drawer")
	}
}

// A token the terminal width cut in half is not on screen, so it is not an
// entry: the hit zone is only ever the whole token the user can see.
func TestPlanDrawerTruncatedTokenHasNoHotZone(t *testing.T) {
	if _, end, ok := planProgressToken("| Working (3s) ☑12/1…"); ok {
		t.Fatalf("a truncated token (%q) registered a hot zone ending at %d", "☑12/1…", end)
	}
	r := newPlanDrawerScreen(t, 40, 24)
	fillPlanDrawerTranscript(r)
	installPlanProgressStatus(t, r, "| Working (3s • esc to interrupt) ☑12/17")
	if r.vpProgressSpan.row >= 0 {
		t.Fatalf("a token the 40-column line cut off registered a hot zone at %+v", r.vpProgressSpan)
	}
	// The whole token registers where it fits.
	if start, end, ok := planProgressToken("☑3/7 Step 3"); !ok || start != 0 || end != 4 {
		t.Fatalf("planProgressToken(☑3/7 Step 3) = (%d,%d,%v), want (0,4,true)", start, end, ok)
	}
}

// paintedTokenCells returns the display column and screen row of every painted
// occurrence of token, so a test can act on exactly what the user can see.
func paintedTokenCells(r *Renderer, token string) (cells [][2]int) {
	for row := 0; row < r.vpBodyHeight && row < len(r.vpPainted); row++ {
		plain := sgrPattern.ReplaceAllString(r.vpPainted[row], "")
		for offset := 0; ; {
			idx := strings.Index(plain[offset:], token)
			if idx < 0 {
				break
			}
			at := offset + idx
			cells = append(cells, [2]int{runewidth.StringWidth(plain[:at]), row})
			offset = at + len(token)
		}
	}
	return cells
}

// workedForTokenCell returns the first painted occurrence of token.
func workedForTokenCell(t *testing.T, r *Renderer, token string) (row, col int) {
	t.Helper()
	cells := paintedTokenCells(r, token)
	if len(cells) == 0 {
		t.Fatalf("%q was not painted; body rows: %#v", token, plainPlanDrawerRows(r.vpPainted))
	}
	return cells[0][1], cells[0][0]
}

// The ☑N/M a run's closing "Worked for" row carries is the drawer's second
// entry: once the run is over the live Working line is gone, so the row left in
// the transcript is the only place its checklist stays reachable.
func TestPlanDrawerWorkedForTokenIsTheEntry(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 1m 02s ☑3/7 修改 pkg/tui 的鼠标交互 12:34", Final: true})

	if got := len(r.vpHistoryProgress); got != 1 {
		t.Fatalf("the run-closing row registered %d tokens, want 1: %#v", got, r.vpHistoryProgress)
	}
	span := r.vpHistoryProgress[0]
	if span.row < 0 || span.row >= r.vpBodyHeight {
		t.Fatalf("the token's hot zone is on row %d, outside the %d-row transcript", span.row, r.vpBodyHeight)
	}
	if got := drawnCellAt(r.vpPainted[span.row], span.startCol); got != "☑" {
		t.Fatalf("the hot zone starts on %q, not the ☑ of the drawn token: %q", got, r.vpPainted[span.row])
	}
	if got, want := span.endCol-span.startCol, 4; got != want {
		t.Fatalf("hot zone is %d cells wide, want %d (☑3/7)", got, want)
	}
	// The rest of the row stays outside the entry.
	if got := drawnCellAt(r.vpPainted[span.row], span.endCol); got != " " {
		t.Fatalf("hot zone runs into %q past the token; the task text must stay outside it", got)
	}

	// A press arms the drawer control instead of starting a selection, and its
	// release toggles the drawer — the gesture the composer's token takes.
	r.ViewportSelectStart(span.startCol+1, span.row)
	if r.selectStartRow >= 0 {
		t.Fatalf("pressing the token started a text selection at row %d", r.selectStartRow)
	}
	if !r.vpPress.onPlanDrawer {
		t.Fatal("pressing the token did not arm the drawer control")
	}
	r.ViewportSelectEnd(span.startCol+1, span.row)
	if !r.planDrawer.open || !r.vpDrawerOpen {
		t.Fatal("releasing a press on the Worked for token did not open the drawer")
	}

	// The split reflows the transcript; the token moves with its row and stays
	// the entry that closes the drawer again.
	if got := len(r.vpHistoryProgress); got != 1 {
		t.Fatalf("with the drawer open the run-closing row registered %d tokens, want 1", got)
	}
	openSpan := r.vpHistoryProgress[0]
	clickAt(r, openSpan.startCol+1, openSpan.row)
	if r.planDrawer.open || r.vpDrawerOpen {
		t.Fatal("clicking the Worked for token again did not close the drawer")
	}
}

// Hovering a run-closing row's token highlights that token and nothing else,
// and moving between two such rows carries the highlight with the pointer.
func TestPlanDrawerWorkedForRowHoverHighlightsOnlyTheToken(t *testing.T) {
	r, out := newPlanDrawerScreenWithOut(t, 120, 40)
	fillPlanDrawerTranscript(r)
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 1m 02s ☑1/7 归档计划", Final: true})
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 1m 03s ☑3/7 新增回归测试", Final: true})
	if got := len(r.vpHistoryProgress); got != 2 {
		t.Fatalf("two run-closing rows registered %d tokens, want 2: %#v", got, r.vpHistoryProgress)
	}
	firstRow, firstCol := workedForTokenCell(t, r, "☑1/7")
	secondRow, secondCol := workedForTokenCell(t, r, "☑3/7")
	firstBefore, secondBefore := r.vpPainted[firstRow], r.vpPainted[secondRow]
	drainCaretRequest()

	move := func(col, row int) {
		// The paint's own timestamp, not the wall clock: Windows can hand out
		// the same reading for a paint and an event read right after it.
		r.HandleMouse(inputEvent{kind: inputEventMouseMove, mouseCol: col, mouseRow: row, at: latestPaintTime(r)})
	}
	hoverSeq := "\x1b[48;5;" + hoverBackgroundColor + "m"
	move(firstCol+1, firstRow)
	hovered := r.vpPainted[firstRow]
	if !strings.Contains(hovered, hoverSeq+"☑1/7\x1b[49m") {
		t.Fatalf("hovering the token painted no background confined to it: %q", hovered)
	}
	if strings.Contains(strings.ReplaceAll(hovered, hoverSeq+"☑1/7\x1b[49m", ""), "\x1b[4m") {
		t.Fatalf("the hovered token is underlined: %q", hovered)
	}
	if got := strings.ReplaceAll(hovered, hoverSeq+"☑1/7\x1b[49m", "☑1/7"); got != firstBefore {
		t.Fatalf("hovering changed more than the token:\nbefore %q\nafter  %q", firstBefore, got)
	}
	if got := r.vpPainted[secondRow]; got != secondBefore {
		t.Fatalf("hovering the first row changed the second:\nwant %q\ngot  %q", secondBefore, got)
	}

	// The same cell, reported again and again, writes nothing.
	out.Reset()
	for i := 0; i < 20; i++ {
		move(firstCol+1, firstRow)
	}
	if out.Len() != 0 {
		t.Fatalf("20 repeated hover reports on the same token wrote %d bytes", out.Len())
	}

	// Moving onto the other token moves the highlight with it.
	move(secondCol+1, secondRow)
	if got := r.vpPainted[firstRow]; got != firstBefore {
		t.Fatalf("leaving the first token did not restore its row:\nwant %q\ngot  %q", firstBefore, got)
	}
	if got := r.vpPainted[secondRow]; !strings.Contains(got, hoverSeq+"☑3/7\x1b[49m") {
		t.Fatalf("hovering the second token painted no background on it: %q", got)
	}

	// Leaving both restores both.
	move(1, 1)
	if got := r.vpPainted[firstRow]; got != firstBefore {
		t.Fatalf("leaving the tokens did not restore the first row: %q", got)
	}
	if got := r.vpPainted[secondRow]; got != secondBefore {
		t.Fatalf("leaving the tokens did not restore the second row: %q", got)
	}
}

// A ☑N/M that is not a run-closing row's own token is inert: the guard is the
// block's kind and its "Worked for " title, not the glyph.
func TestPlanDrawerPlanTokenOutsideRunClosingRowsIsInert(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	r.RenderFrame(Frame{Kind: FrameAssistant, Final: true, Content: "正文里的字面量 ☑9/9 不是抽屉入口"})
	r.RenderFrame(Frame{Kind: FrameTool, StepID: "call-1", Title: "shell", Content: "☑9/9 也出现在工具输出里", Final: true})
	// A subagent's closing row belongs to that agent's view, not to this one.
	r.RenderFrame(Frame{Kind: FrameStatus, AgentID: "sub-1", Title: "Worked for 2s ☑1/2", Final: true})

	if got := len(r.vpHistoryProgress); got != 0 {
		t.Fatalf("non-closing rows registered %d tokens: %#v", got, r.vpHistoryProgress)
	}
	cells := paintedTokenCells(r, "☑9/9")
	if len(cells) != 2 {
		t.Fatalf("painted %d literal tokens, want 2 (assistant body and tool output): %#v", len(cells), plainPlanDrawerRows(r.vpPainted))
	}
	for _, cell := range cells {
		clickAt(r, cell[0]+1, cell[1])
		if r.planDrawer.open {
			t.Fatalf("clicking a literal token at row %d col %d opened the drawer", cell[1], cell[0])
		}
	}

	// The same row is an entry inside the subagent's own view, where it exists,
	// and it opens that view's list.
	sub := newPlanDrawerScreen(t, 120, 40)
	for i := 0; i < 6; i++ {
		sub.RenderFrame(Frame{Kind: FrameAssistant, Final: true, AgentID: "sub-1", Content: fmt.Sprintf(
			"子代理的第 %d 条回复，足够长，以便在抽屉打开之后必须按更窄的宽度重新换行：the quick brown fox jumps over the lazy dog", i)})
	}
	sub.RenderFrame(planFrameFor(event.PlanUpdatedPayload{
		AgentID: "sub-1",
		Items:   []event.PlanUpdateItem{planTodoItem("子代理事项", "in_progress")},
	}))
	sub.RenderFrame(Frame{Kind: FrameStatus, AgentID: "sub-1", Title: "Worked for 2s ☑1/2", Final: true})
	if got := len(sub.vpHistoryProgress); got != 0 {
		t.Fatalf("the conversation registered a subagent's closing row (%d tokens)", got)
	}
	sub.SetActiveView("sub-1")
	if got := len(sub.vpHistoryProgress); got != 1 {
		t.Fatalf("the subagent view registered %d tokens, want its own closing row", got)
	}
	span := sub.vpHistoryProgress[0]
	clickAt(sub, span.startCol+1, span.row)
	if !sub.planDrawer.open {
		t.Fatal("clicking the subagent view's closing token did not open its drawer")
	}
	sub.mu.Lock()
	plan, ok := sub.latestPlanFrameLocked()
	sub.mu.Unlock()
	if !ok || !strings.Contains(plan.Content, "子代理事项") {
		t.Fatalf("the drawer opened on the subagent's plan frame = %q (ok=%v)", plan.Content, ok)
	}
}

// A token the row's width cut was never on screen, so it is not an entry.
func TestPlanDrawerWorkedForTruncatedTokenHasNoHotZone(t *testing.T) {
	r := newPlanDrawerScreen(t, 24, 24)
	fillPlanDrawerTranscript(r)
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 1h 02m 03s ☑3/7", Final: true})
	if got := len(r.vpHistoryProgress); got != 0 {
		t.Fatalf("a token the 24-column rule cut off registered a hot zone at %#v", r.vpHistoryProgress)
	}

	// The same width registers the whole token where the title leaves it room.
	fit := newPlanDrawerScreen(t, 24, 24)
	fillPlanDrawerTranscript(fit)
	fit.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 3s ☑3/7", Final: true})
	if got := len(fit.vpHistoryProgress); got != 1 {
		t.Fatalf("a fully drawn token registered %d hot zones, want 1: %#v", got, fit.vpHistoryProgress)
	}
	span := fit.vpHistoryProgress[0]
	if got := drawnCellAt(fit.vpPainted[span.row], span.startCol); got != "☑" {
		t.Fatalf("the hot zone starts on %q, not the ☑ of the drawn token", got)
	}
}

// The × on the drawer's title row closes it, and only its own three cells are
// the target.
func TestPlanDrawerCloseControlClosesIt(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	planDrawerOpenForTest(t, r)

	closeCell := r.vpDrawerLayout.leftWidth + r.vpDrawerLayout.closeSpan.startCol + 1
	clickAt(r, closeCell, 0)
	if r.planDrawer.open {
		t.Fatal("clicking the drawer's close control did not close it")
	}
}

// A click inside the open drawer is consumed: it neither closes the drawer nor
// reaches the cells the transcript would have had there.
func TestPlanDrawerClickInsideIsConsumed(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	planDrawerOpenForTest(t, r)
	drainCaretRequest()

	viewBefore := r.ActiveView()
	scrollBefore := r.vpScrollOffset
	clickAt(r, r.vpDrawerLayout.leftWidth+5, 4)

	if !r.planDrawer.open {
		t.Fatal("a click inside the drawer closed it")
	}
	if r.selectStartRow >= 0 {
		t.Fatalf("a click inside the drawer started a text selection at row %d", r.selectStartRow)
	}
	if got := drainCaretRequest(); got != -1 {
		t.Fatalf("a click inside the drawer requested composer caret %d", got)
	}
	if r.ActiveView() != viewBefore {
		t.Fatalf("a click inside the drawer switched the view to %q", r.ActiveView())
	}
	if r.vpScrollOffset != scrollBefore {
		t.Fatalf("a click inside the drawer scrolled the transcript from %d to %d", scrollBefore, r.vpScrollOffset)
	}
}

// The drawer is opened and closed through its own controls — the token, the
// close control, Escape. Using the screen beside it is not a close: the drawer
// covers only the right column, so the history and the composer on its left
// keep working while it stays open.
func TestPlanDrawerOutsideClickDoesNotClose(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	toolRow := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	r.RenderFrame(Frame{Kind: FrameTool, Title: "shell", Content: toolRow, Summary: "ran echo"})
	r.RenderFrame(planDrawerTestFrame())
	planDrawerOpenForTest(t, r)
	drainCaretRequest()

	// A click on the tool card's preview body folds it, and leaves the drawer
	// open: the card is not under the drawer, so nothing about it is swallowed.
	blockID, _ := r.vpLastRender.blockAtRow(1)
	if blockID < 0 {
		t.Fatal("row 1 is not part of the tool card")
	}
	viewBefore := r.ActiveView()
	offsetBefore := r.vpScrollOffset
	clickAt(r, 2, 1)

	if !r.planDrawer.open {
		t.Fatal("a click on the history closed the drawer; only its own controls may")
	}
	if b := r.activeVMLocked().blockByID(blockID); b == nil || !b.expanded {
		t.Fatal("the click on the card did not fold it while the drawer was open")
	}
	if got := drainCaretRequest(); got != -1 {
		t.Fatalf("the click on the card requested composer caret %d", got)
	}
	if r.ActiveView() != viewBefore {
		t.Fatalf("the click on the card switched the view to %q", r.ActiveView())
	}
	if r.vpScrollOffset != offsetBefore {
		t.Fatalf("the click on the card jumped the transcript from %d to %d", offsetBefore, r.vpScrollOffset)
	}

	// A click in the composer places the caret and leaves the drawer open too.
	cursor := len("hello world")
	r.RenderComposerState(ComposerRenderState{Text: "hello world", Cursor: &cursor})
	planDrawerOpenForTest(t, r)
	drainCaretRequest()
	row := composerTextRowScreen(r, 0)
	prefix := r.vpLastComposer.text.rows[0].prefixWidth
	clickAt(r, prefix+6, row)
	if got := drainCaretRequest(); got != 6 {
		t.Fatalf("clicking the composer with the drawer open requested caret %d, want 6", got)
	}
	if !r.planDrawer.open {
		t.Fatal("a click in the composer closed the drawer; only its own controls may")
	}

	// The close control is still the way out.
	planDrawerOpenForTest(t, r)
	closeCell := r.vpDrawerLayout.leftWidth + r.vpDrawerLayout.closeSpan.startCol + 1
	clickAt(r, closeCell, 0)
	if r.planDrawer.open {
		t.Fatal("the close control no longer closes the drawer")
	}
}

// The wheel over the drawer scrolls the list — the divider column included — in
// display rows, and never the transcript under it. At the list's end the notch
// falls through to the transcript instead of being swallowed.
func TestPlanDrawerWheelScrollsTheList(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 24)
	fillPlanDrawerTranscript(r)
	items := make([]event.PlanUpdateItem, 0, 40)
	for i := 0; i < 40; i++ {
		items = append(items, planTodoItem(fmt.Sprintf("事项 %02d", i), "pending"))
	}
	r.RenderFrame(planFrameFor(event.PlanUpdatedPayload{Items: items}))
	planDrawerOpenForTest(t, r)
	// Start at the top of the list so both directions are exercisable.
	r.mu.Lock()
	r.planDrawer.scroll = 0
	r.planDrawer.followActive = false
	r.paintViewportLocked()
	r.mu.Unlock()

	scrollBefore := r.vpScrollOffset
	notch := func(up bool, col, row int) {
		delta := wheelScrollLines
		if up {
			delta = -wheelScrollLines
		}
		// The report names the screen on the terminal when it was read: the
		// last paint's own timestamp, which the clock cannot read behind.
		r.HandleMouse(inputEvent{kind: inputEventMouseWheel, wheelDelta: delta, mouseCol: col, mouseRow: row, at: latestPaintTime(r)})
	}
	notch(false, r.vpDrawerLayout.leftWidth+2, 3)
	if got, want := r.planDrawer.scroll, wheelScrollLines; got != want {
		t.Fatalf("one wheel notch over the drawer scrolled the list to %d, want %d display rows", got, want)
	}
	if r.vpScrollOffset != scrollBefore {
		t.Fatalf("wheel over the drawer scrolled the transcript from %d to %d", scrollBefore, r.vpScrollOffset)
	}
	if r.planDrawer.followActive {
		t.Fatal("a manual wheel left the list in follow-the-active-item mode")
	}

	// The divider column belongs to the drawer.
	before := r.planDrawer.scroll
	notch(false, r.vpDrawerLayout.leftWidth, 5)
	if r.planDrawer.scroll == before {
		t.Fatalf("a notch on the divider column (%d) did not scroll the list", r.vpDrawerLayout.leftWidth)
	}

	// At the top the notch falls through to the transcript.
	r.mu.Lock()
	r.planDrawer.scroll = 0
	r.paintViewportLocked()
	r.mu.Unlock()
	r.vpFollow = true
	notch(true, r.vpDrawerLayout.leftWidth+2, 3)
	if r.planDrawer.scroll != 0 {
		t.Fatalf("the list scrolled past its top to %d", r.planDrawer.scroll)
	}
	if r.vpFollow {
		t.Fatal("a notch the list could not use was swallowed instead of scrolling the transcript")
	}
}

// Hovering the token paints the shared background over exactly the token's
// cells, with no underline and no other decoration, and moving off restores the
// faint line. A pointer that keeps reporting the same cell writes nothing: with
// ?1003h that is the difference between a highlight and a flooded terminal.
func TestPlanDrawerHoverHighlightsOnlyTheToken(t *testing.T) {
	r, out := newPlanDrawerScreenWithOut(t, 120, 40)
	fillPlanDrawerTranscript(r)
	installPlanProgressStatus(t, r, "| Working (3s • esc to interrupt) ☑3/7")
	span := r.vpProgressSpan
	if span.row < 0 {
		t.Fatal("no progress hot zone to hover")
	}
	plainBefore := r.vpPainted[span.row]
	drainCaretRequest()

	move := func(col, row int) {
		// The report names the screen on the terminal when it was read: the
		// last paint's own timestamp, not time.Now() — the clock can read
		// slightly behind a paint it has already served, which would resolve
		// the hover against a screen without the token.
		r.HandleMouse(inputEvent{kind: inputEventMouseMove, mouseCol: col, mouseRow: row, at: latestPaintTime(r)})
	}
	move(span.startCol+1, span.row)
	hovered := r.vpPainted[span.row]
	// The working line is faint; the hover must cancel faint inside the token
	// (terminals dim a faint cell's background into invisibility) and restore
	// it after, so the highlight shows like the worked-for token's.
	hoverSeq := "\x1b[22m\x1b[48;5;" + hoverBackgroundColor + "m☑3/7\x1b[49m\x1b[2m"
	if !strings.Contains(hovered, hoverSeq) {
		t.Fatalf("hovering the token did not paint a full-intensity highlight confined to it: %q", hovered)
	}
	if strings.Contains(strings.ReplaceAll(hovered, "\x1b[48;5;"+hoverBackgroundColor+"m", ""), "\x1b[4m") {
		t.Fatalf("the hovered token is underlined: %q", hovered)
	}
	// Only the token's cells changed.
	if got := strings.ReplaceAll(hovered, hoverSeq, "☑3/7"); got != plainBefore {
		t.Fatalf("hovering changed more than the token:\nbefore %q\nafter  %q", plainBefore, got)
	}

	// The same cell, reported again and again, must write nothing at all.
	out.Reset()
	for i := 0; i < 20; i++ {
		move(span.startCol+1, span.row)
	}
	if out.Len() != 0 {
		t.Fatalf("20 repeated hover reports on the same cell wrote %d bytes", out.Len())
	}

	// Moving off the token restores the faint status line.
	move(1, 1)
	if got := r.vpPainted[span.row]; got != plainBefore {
		t.Fatalf("moving off the token did not restore the line:\nwant %q\ngot  %q", plainBefore, got)
	}

	// The drawer does not take the token's hover with it: the entry that opened
	// the drawer is still the entry that closes it, so it keeps its own
	// highlight on the split screen too.
	planDrawerOpenForTest(t, r)
	if got := r.vpProgressSpan; got != span {
		t.Fatalf("opening the drawer moved the token's hot zone to %+v, want %+v", got, span)
	}
	move(span.startCol+1, span.row)
	if got := r.vpPainted[span.row]; !strings.Contains(got, hoverSeq) {
		t.Fatalf("hovering the token with the drawer open painted no highlight on it: %q", got)
	}
}

// The drawer's close control hovers the same way, on its own cells only, and
// repaints nothing while the pointer stays on it.
func TestPlanDrawerHoverCloseControl(t *testing.T) {
	r, out := newPlanDrawerScreenWithOut(t, 120, 40)
	fillPlanDrawerTranscript(r)
	planDrawerOpenForTest(t, r)
	closeCell := r.vpDrawerLayout.leftWidth + r.vpDrawerLayout.closeSpan.startCol + 1
	plainTitle := r.vpPainted[0]

	move := func(col, row int) {
		r.HandleMouse(inputEvent{kind: inputEventMouseMove, mouseCol: col, mouseRow: row, at: latestPaintTime(r)})
	}
	move(closeCell, 0)
	hovered := r.vpPainted[0]
	if !strings.Contains(hovered, "\x1b[48;5;"+hoverBackgroundColor+"m × \x1b[0m") {
		t.Fatalf("hovering the close control painted no background over its cells: %q", hovered)
	}
	if got := strings.ReplaceAll(hovered, "\x1b[48;5;"+hoverBackgroundColor+"m × \x1b[0m", " × "); got != plainTitle {
		t.Fatalf("hovering the close control changed more than its cells:\nbefore %q\nafter  %q", plainTitle, got)
	}
	out.Reset()
	for i := 0; i < 20; i++ {
		move(closeCell, 0)
	}
	if out.Len() != 0 {
		t.Fatalf("20 repeated hover reports on the close control wrote %d bytes", out.Len())
	}
	// Leaving it restores the row.
	move(1, 1)
	if got := r.vpPainted[0]; got != plainTitle {
		t.Fatalf("leaving the close control did not restore the title row:\nwant %q\ngot  %q", plainTitle, got)
	}
}

// A drag that starts on the drawer never becomes a text selection of the cells
// the drawer covers, and a drag from the history into the drawer keeps selecting
// from the history's own text.
func TestPlanDrawerSelectionDoesNotReachUnderIt(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	planDrawerOpenForTest(t, r)
	drainCaretRequest()

	// Press inside the drawer, drag across it, release: nothing is selected.
	r.ViewportSelectStart(r.vpDrawerLayout.leftWidth+3, 3)
	r.ViewportSelectDrag(r.vpDrawerLayout.leftWidth+9, 6)
	r.ViewportSelectEnd(r.vpDrawerLayout.leftWidth+9, 6)
	if r.selectDidDrag {
		t.Fatal("a drag inside the drawer became a text selection")
	}
	if !r.planDrawer.open {
		t.Fatal("a drag inside the drawer closed it")
	}

	// A drag that starts in the history and runs into the drawer still copies
	// history text, and only history text.
	r.ViewportSelectStart(1, 2)
	r.ViewportSelectDrag(r.vpDrawerLayout.leftWidth+4, 2)
	r.ViewportSelectEnd(r.vpDrawerLayout.leftWidth+4, 2)
	if !r.selectDidDrag {
		t.Fatal("a drag from the history into the drawer selected nothing")
	}
	text := r.extractSelectedTextLocked()
	if strings.Contains(text, "│") || strings.Contains(text, "Updated Plan") {
		t.Fatalf("the selection picked up drawer cells: %q", text)
	}
}

// Esc closes the open drawer on each of the three paths that would otherwise
// cancel the turn, and it does nothing else: no cancellation, no draft change,
// no view switch, no session switch. The second Esc is the one the original
// behaviour sees, and the layers above the drawer keep Esc for themselves.
func TestPlanDrawerEscClosesItBeforeTheCancelPaths(t *testing.T) {
	esc := inputEvent{kind: inputEventHotkey, hotkey: hotkeyEscapeInterrupt}

	t.Run("active run", func(t *testing.T) {
		r := newPlanDrawerScreen(t, 120, 40)
		r.RenderFrame(planDrawerTestFrame())
		planDrawerOpenForTest(t, r)
		foreground := &foregroundTurn{submission: mustComposerSubmission("keep me")}
		session := &fakeSession{mcpSkipResult: true}
		state := &streamState{sessionID: "s1", activeForeground: foreground, composer: ComposerState{DraftText: "typing"}}
		view := r.ActiveView()

		handleActiveRunInput(context.Background(), session, r, nil, state, nil, esc, nil)
		if r.planDrawer.open {
			t.Fatal("Esc did not close the open drawer")
		}
		if session.cancelCalls != 0 {
			t.Fatalf("closing the drawer cancelled the run %d times", session.cancelCalls)
		}
		if foreground.isWithdrawn() {
			t.Fatal("closing the drawer withdrew the running submission")
		}
		if session.mcpSkipCalls != 0 {
			t.Fatalf("closing the drawer skipped MCP servers (%d calls) instead of stopping", session.mcpSkipCalls)
		}
		if state.composer.DraftText != "typing" {
			t.Fatalf("closing the drawer changed the draft to %q", state.composer.DraftText)
		}
		if r.ActiveView() != view {
			t.Fatalf("closing the drawer switched the view to %q", r.ActiveView())
		}

		// The next Esc is the run's again.
		handleActiveRunInput(context.Background(), session, r, nil, state, nil, esc, nil)
		if session.mcpSkipCalls != 1 {
			t.Fatalf("the second Esc consulted the MCP skipper %d times, want once", session.mcpSkipCalls)
		}
	})

	t.Run("idle", func(t *testing.T) {
		r := newPlanDrawerScreen(t, 120, 40)
		r.RenderFrame(planDrawerTestFrame())
		planDrawerOpenForTest(t, r)
		session := &fakeSession{mcpSkipResult: true}
		state := &streamState{sessionID: "s1", composer: ComposerState{DraftText: "typing"}}

		if !handleIdleHotkey(context.Background(), session, r, state, nil, nil, hotkeyEscapeInterrupt) {
			t.Fatal("idle Esc must be handled")
		}
		if r.planDrawer.open {
			t.Fatal("idle Esc did not close the open drawer")
		}
		if session.mcpSkipCalls != 0 {
			t.Fatalf("idle Esc closed the drawer and then skipped MCP servers (%d calls)", session.mcpSkipCalls)
		}
		if state.composer.DraftText != "typing" {
			t.Fatalf("closing the drawer changed the draft to %q", state.composer.DraftText)
		}
		if !handleIdleHotkey(context.Background(), session, r, state, nil, nil, hotkeyEscapeInterrupt) {
			t.Fatal("the second idle Esc must be handled")
		}
		if session.mcpSkipCalls != 1 {
			t.Fatalf("the second idle Esc consulted the MCP skipper %d times, want once", session.mcpSkipCalls)
		}
	})

	t.Run("blocking slash", func(t *testing.T) {
		r := newPlanDrawerScreen(t, 120, 40)
		r.RenderFrame(planDrawerTestFrame())
		planDrawerOpenForTest(t, r)
		session := &fakeSession{}
		state := &streamState{sessionID: "s1", composer: ComposerState{DraftText: "typing"}}

		if cancel := handleBlockingSlashInput(session, r, state, esc); cancel {
			t.Fatal("Esc closed the drawer and also cancelled the blocking operation")
		}
		if r.planDrawer.open {
			t.Fatal("Esc did not close the drawer while a blocking command was in flight")
		}
		if state.composer.DraftText != "typing" {
			t.Fatalf("closing the drawer changed the draft to %q", state.composer.DraftText)
		}
		if cancel := handleBlockingSlashInput(session, r, state, esc); !cancel {
			t.Fatal("the second Esc must cancel the blocking operation as before")
		}
	})

	// A layer above the drawer keeps Esc: a focused roster swallows it and the
	// drawer stays open.
	t.Run("roster first", func(t *testing.T) {
		r := newPlanDrawerScreen(t, 120, 40)
		r.RenderFrame(planDrawerTestFrame())
		planDrawerOpenForTest(t, r)
		state := &streamState{sessionID: "s1", agentRosterFocused: true, activeForeground: &foregroundTurn{submission: mustComposerSubmission("keep me")}}

		handleActiveRunInput(context.Background(), &fakeSession{}, r, nil, state, nil, esc, nil)
		if state.agentRosterFocused {
			t.Fatal("Esc did not unfocus the roster")
		}
		if !r.planDrawer.open {
			t.Fatal("Esc was spent on the drawer before the roster that has focus")
		}
	})
}

// fillPlanDrawerToggleTranscript is fillPlanDrawerTranscript plus a folded tool
// card, so a toggle has both kinds of cached layout to carry across: the full
// lines and the fold.
func fillPlanDrawerToggleTranscript(r *Renderer) {
	fillPlanDrawerTranscript(r)
	out := make([]string, 20)
	for i := range out {
		out[i] = fmt.Sprintf("ok   github.com/forebrain-harness/forebrain-harness/pkg/tui/case%02d  0.%02ds", i, i)
	}
	r.RenderFrame(Frame{
		Kind: FrameTool, StepID: "call-shell", Title: "shell", Final: true,
		Content: strings.Join(out, "\n"), Summary: "go test ./pkg/tui/",
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "go test ./pkg/tui/"}},
	})
	r.RenderFrame(Frame{Kind: FrameAssistant, Final: true, Content: "测试全部通过，继续下一项。"})
}

// planDrawerRenderGens is how many times each block of the view on screen has
// been laid out so far.
func planDrawerRenderGens(r *Renderer) []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	vm := r.activeVMLocked()
	gens := make([]int, len(vm.blocks))
	for i, b := range vm.blocks {
		gens[i] = b.renderGen
	}
	return gens
}

func planDrawerCloseForTest(t *testing.T, r *Renderer) {
	t.Helper()
	if !r.ClosePlanDrawer() {
		t.Fatal("the drawer did not close")
	}
}

// warmPlanDrawerForTest runs the background warmer's steps to completion.
func warmPlanDrawerForTest(r *Renderer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for r.warmDrawerToggleLocked(time.Hour) {
	}
}

// The reported freeze: in a long session the drawer took seconds to open while
// a reply streamed, because a toggle re-laid every block of the transcript out
// at the new width under the renderer's lock. A block keeps the width it left,
// so after one open, closing and reopening render nothing — and show exactly
// what they showed before.
func TestPlanDrawerToggleKeepsTheWidthItLeft(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerToggleTranscript(r)
	closedLines := append([]string(nil), r.vpLastRender.allLines...)

	planDrawerOpenForTest(t, r)
	openLines := append([]string(nil), r.vpLastRender.allLines...)
	gens := planDrawerRenderGens(r)

	planDrawerCloseForTest(t, r)
	if got := strings.Join(r.vpLastRender.allLines, "\n"); got != strings.Join(closedLines, "\n") {
		t.Fatalf("closing the drawer did not restore the full-width transcript:\nbefore:\n%s\nafter:\n%s", strings.Join(closedLines, "\n"), got)
	}
	planDrawerOpenForTest(t, r)
	if got := strings.Join(r.vpLastRender.allLines, "\n"); got != strings.Join(openLines, "\n") {
		t.Fatalf("reopening the drawer laid the transcript out differently:\nfirst:\n%s\nagain:\n%s", strings.Join(openLines, "\n"), got)
	}
	if after := planDrawerRenderGens(r); fmt.Sprint(after) != fmt.Sprint(gens) {
		t.Fatalf("closing and reopening re-rendered blocks: render counts %v became %v", gens, after)
	}
}

// The warmer lays the transcript out for the toggle ahead of the click, so even
// the first open renders no block — and paints what a cold open paints.
func TestPlanDrawerWarmedOpenRendersNothing(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerToggleTranscript(r)
	warmPlanDrawerForTest(r)
	gens := planDrawerRenderGens(r)

	planDrawerOpenForTest(t, r)
	if after := planDrawerRenderGens(r); fmt.Sprint(after) != fmt.Sprint(gens) {
		t.Fatalf("a warmed open still rendered blocks: render counts %v became %v", gens, after)
	}
	warmed := strings.Join(r.vpPainted, "\n")

	cold := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerToggleTranscript(cold)
	planDrawerOpenForTest(t, cold)
	if got := strings.Join(cold.vpPainted, "\n"); got != warmed {
		t.Fatalf("the warmed open painted a different screen than a cold one:\nwarmed:\n%s\ncold:\n%s", warmed, got)
	}
}

// While the drawer is open the warmer prepares the close: a block that arrived
// beside the drawer is laid out at the full width too, so closing renders
// nothing either.
func TestPlanDrawerWarmerPreparesTheClose(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerToggleTranscript(r)
	planDrawerOpenForTest(t, r)
	r.RenderFrame(Frame{Kind: FrameAssistant, Final: true, Content: "抽屉打开期间到达的新回复，关闭抽屉时不应重新排版整段历史。"})
	warmPlanDrawerForTest(r)
	gens := planDrawerRenderGens(r)

	planDrawerCloseForTest(t, r)
	if after := planDrawerRenderGens(r); fmt.Sprint(after) != fmt.Sprint(gens) {
		t.Fatalf("closing a warmed drawer rendered blocks: render counts %v became %v", gens, after)
	}
	if !strings.Contains(sgrPattern.ReplaceAllString(strings.Join(r.vpLastRender.allLines, "\n"), ""), "抽屉打开期间到达的新回复") {
		t.Fatal("the reply that arrived beside the drawer is missing after it closed")
	}
}

// A card folded open beside the drawer is still open after it closes: the
// fold kept for the other width is keyed on the fold state too.
func TestPlanDrawerToggleFollowsAFoldChange(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerToggleTranscript(r)
	planDrawerOpenForTest(t, r)
	planDrawerCloseForTest(t, r)
	var card *viewBlock
	for _, b := range r.vm.blocks {
		if b.frame.Kind == FrameTool {
			card = b
		}
	}
	if card == nil || !card.collapsible {
		t.Fatal("the transcript has no folded tool card")
	}
	folded := len(r.vpLastRender.allLines)

	planDrawerOpenForTest(t, r)
	r.mu.Lock()
	card.expanded = true
	r.paintViewportLocked()
	r.mu.Unlock()
	planDrawerCloseForTest(t, r)
	if got := len(r.vpLastRender.allLines); got <= folded {
		t.Fatalf("the card expanded beside the drawer is folded again after it closed: %d rows, folded was %d", got, folded)
	}
	text := sgrPattern.ReplaceAllString(strings.Join(r.vpLastRender.allLines, "\n"), "")
	if !strings.Contains(text, "case19") {
		t.Fatalf("the expanded card does not show its last row after the drawer closed:\n%s", text)
	}
}

// A frame that changed since the other width was laid out is never served from
// it: the change invalidates the current lines, and that drops the spare too.
func TestBlockSpareWidthDroppedWhenTheFrameChanges(t *testing.T) {
	vm := viewModel{}
	b := vm.append(Frame{Kind: FrameAssistant, Final: true, Content: "alpha"})
	renderBlockFull(b, 80, DiffThemeDark, 0)
	renderBlockFull(b, 60, DiffThemeDark, 0)
	if !b.spare.valid || b.spare.width != 80 {
		t.Fatalf("the width left was not kept: spare %+v", b.spare)
	}
	b.frame.Content = "omega"
	b.cache.valid = false
	got := strings.Join(renderBlockFull(b, 80, DiffThemeDark, 0), "\n")
	if !strings.Contains(got, "omega") || strings.Contains(got, "alpha") {
		t.Fatalf("a changed frame was served from the stale spare: %q", got)
	}
}

// The warmer leaves alone what a toggle could not reuse: a reply still
// streaming changes with every delta, so laying it out ahead is wasted work.
func TestPlanDrawerWarmerSkipsAStreamingReply(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerToggleTranscript(r)
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "still streaming"})
	warmPlanDrawerForTest(r)
	last := r.vm.blocks[len(r.vm.blocks)-1]
	if last.frame.Final || last.frame.Kind != FrameAssistant {
		t.Fatalf("the last block is not the streaming reply: %+v", last.frame)
	}
	if last.spare.valid {
		t.Fatal("the warmer laid out a reply that is still streaming")
	}
	if first := r.vm.blocks[0]; !first.spare.valid {
		t.Fatal("the warmer did not lay out a settled block")
	}
}

// Without a plan there is no drawer to open, and nothing to warm.
func TestPlanDrawerWarmerIdleWithoutAPlan(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	r.RenderFrame(Frame{Kind: FrameAssistant, Final: true, Content: "no plan here"})
	warmPlanDrawerForTest(r)
	for _, b := range r.vm.blocks {
		if b.spare.valid {
			t.Fatalf("a %s block was warmed for a drawer that cannot open", b.frame.Kind)
		}
	}
}

// The warmer goroutine does the same work in the background after a paint,
// and stops when asked.
func TestPlanDrawerWarmerRunsInTheBackground(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	stop := r.StartDrawerWarmer()
	defer stop()
	fillPlanDrawerToggleTranscript(r)
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		warm := r.vm.blocks[0].spare.valid
		r.mu.Unlock()
		if warm {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the background warmer did not lay the transcript out for the toggle")
		}
		time.Sleep(10 * time.Millisecond)
	}
	gens := planDrawerRenderGens(r)
	stop()
	planDrawerOpenForTest(t, r)
	if after := planDrawerRenderGens(r); fmt.Sprint(after) != fmt.Sprint(gens) {
		t.Fatalf("an open after background warming rendered blocks: %v became %v", gens, after)
	}
}

// The painter and the warmer agree on the width a toggle lays the history out
// at, with the drawer and without it.
func TestViewportHistoryWidthIsThePaintedWidth(t *testing.T) {
	for _, width := range []int{120, 80, 61} {
		r := newPlanDrawerScreen(t, width, 30)
		fillPlanDrawerToggleTranscript(r)
		assistant := r.vm.blocks[0]
		if got, want := assistant.cache.width, viewportHistoryWidth(width, false); got != want {
			t.Fatalf("width %d: history laid out at %d, viewportHistoryWidth says %d", width, got, want)
		}
		planDrawerOpenForTest(t, r)
		if got, want := assistant.cache.width, viewportHistoryWidth(width, true); got != want {
			t.Fatalf("width %d with the drawer: history laid out at %d, viewportHistoryWidth says %d", width, got, want)
		}
	}
}

func TestLexerForFileNameMatchesChroma(t *testing.T) {
	for _, name := range []string{"main.go", "reducer.go", "README.md", "Makefile", "no-such-kind.zzz"} {
		want := lexers.Match(name)
		if want == nil {
			want = lexers.Fallback
		}
		for i := 0; i < 2; i++ {
			if got := lexerForFileName(name); got != want {
				t.Fatalf("lexerForFileName(%q) = %v, want %v", name, got.Config().Name, want.Config().Name)
			}
		}
	}
}

// The subagent view has a drawer of its own, and its toggle is warmed the same
// way: the warmer works on the view on screen, whichever it is.
func TestPlanDrawerWarmedOpenInASubagentView(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	fillPlanDrawerTranscript(r)
	for i := 0; i < 6; i++ {
		r.RenderFrame(Frame{Kind: FrameAssistant, Final: true, AgentID: "sub-1", Content: fmt.Sprintf(
			"子代理的第 %d 条回复，足够长，以便在抽屉打开之后必须按更窄的宽度重新换行：the quick brown fox jumps over the lazy dog", i)})
	}
	r.RenderFrame(planFrameFor(event.PlanUpdatedPayload{
		AgentID: "sub-1",
		Items:   []event.PlanUpdateItem{planTodoItem("子代理事项", "in_progress")},
	}))
	r.SetActiveView("sub-1")
	warmPlanDrawerForTest(r)
	gens := planDrawerRenderGens(r)
	if len(gens) < 7 {
		t.Fatalf("the subagent view holds %d blocks, want its replies and its plan", len(gens))
	}

	planDrawerOpenForTest(t, r)
	if after := planDrawerRenderGens(r); fmt.Sprint(after) != fmt.Sprint(gens) {
		t.Fatalf("a warmed open in the subagent view rendered blocks: %v became %v", gens, after)
	}
	if !strings.Contains(sgrPattern.ReplaceAllString(r.vpPainted[1], ""), "子代理事项") {
		t.Fatalf("the subagent view's drawer does not list its own plan: %q", r.vpPainted[1])
	}
	planDrawerCloseForTest(t, r)
	if after := planDrawerRenderGens(r); fmt.Sprint(after) != fmt.Sprint(gens) {
		t.Fatalf("closing the subagent view's drawer rendered blocks: %v became %v", gens, after)
	}
}

func TestExitPlanProceedChoicesPreserveCurrentPermissions(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	sessions := state.NewSessionStore(db, "main")
	runner := &run.Runner{Deps: &run.Deps{Home: home}}
	chat := sessionEnv{Home: home, ActionSvc: actions, SessStore: sessions, Runner: runner}.session()

	for _, tc := range []struct {
		name         string
		sessionID    string
		mode         safety.PermissionMode
		clearContext bool
		wantTurns    int
	}{
		{name: "clear context and proceed", sessionID: "clear-and-proceed", mode: safety.ModeNever, clearContext: true, wantTurns: 0},
		{name: "proceed", sessionID: "proceed", mode: safety.ModeUnlessTrusted, wantTurns: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := sessions.Append(ctx, tc.sessionID, "user", "plan this change"); err != nil {
				t.Fatal(err)
			}
			action, err := actions.CreatePending(ctx, tc.sessionID, "exit_plan_mode", map[string]any{
				"session_id": tc.sessionID,
				"action":     "exit",
			})
			if err != nil {
				t.Fatal(err)
			}
			runner.ApplyPermissionUpdate(safety.PermissionUpdate{
				Type:        safety.UpdateSetMode,
				Destination: safety.DestinationSession,
				SessionID:   tc.sessionID,
				Mode:        tc.mode,
			})

			decision := turn.ToolApprovalDecision{Approved: true, ClearContext: tc.clearContext}
			if err := chat.completeSurfaceToolApprovalDecision(ctx, action.ID, decision); err != nil {
				t.Fatal(err)
			}
			if got := runner.PermissionSnapshotForSession(tc.sessionID).Mode; got != tc.mode {
				t.Fatalf("permission mode=%s want unchanged %s", got, tc.mode)
			}
			stored, err := actions.Get(ctx, action.ID)
			if err != nil || stored.Status != state.ActionApproved {
				t.Fatalf("action=%+v err=%v", stored, err)
			}
			turns, err := chat.SurfaceActiveContextMessages(ctx, tc.sessionID)
			if err != nil {
				t.Fatal(err)
			}
			if len(turns) != tc.wantTurns {
				t.Fatalf("active context turns=%d want %d", len(turns), tc.wantTurns)
			}
		})
	}
}

func TestExitPlanClearContextValidation(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	actions := newTestActions(t, db)
	chat := sessionEnv{ActionSvc: actions}.session()

	for _, tc := range []struct {
		name     string
		kind     string
		decision turn.ToolApprovalDecision
	}{
		{name: "non exit action", kind: "shell", decision: turn.ToolApprovalDecision{Approved: true, ClearContext: true}},
		{name: "unapproved exit", kind: "exit_plan_mode", decision: turn.ToolApprovalDecision{Denied: true, ClearContext: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action, err := actions.CreatePending(ctx, "s1", tc.kind, map[string]any{"session_id": "s1"})
			if err != nil {
				t.Fatal(err)
			}
			if err := chat.completeSurfaceToolApprovalDecision(ctx, action.ID, tc.decision); err == nil {
				t.Fatal("invalid clear-context decision was accepted")
			}
			stored, err := actions.Get(ctx, action.ID)
			if err != nil || stored.Status != state.ActionPending {
				t.Fatalf("action=%+v err=%v", stored, err)
			}
		})
	}
}

func TestApprovalConfirmationTextExitPlanApproval(t *testing.T) {
	for _, toolName := range []string{"exit_plan_mode", "ExitPlanMode"} {
		t.Run(toolName, func(t *testing.T) {
			for _, decision := range []turn.ToolApprovalDecision{
				{Approved: true},
				{Approved: true, Update: &safety.PermissionUpdate{
					Type: safety.UpdateSetMode,
					Mode: safety.ModeOnRequest,
				}},
			} {
				msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
					ToolName:           toolName,
					PermissionToolName: toolName,
				}, decision)
				if !approved {
					t.Fatal("approved plan exit must be reported as approved")
				}
				if want := "You approved forebrain to exit plan mode"; msg != want {
					t.Fatalf("confirmation = %q, want %q", msg, want)
				}
			}
		})
	}
}

func TestApprovalConfirmationTextExitPlanDenial(t *testing.T) {
	for _, toolName := range []string{"exit_plan_mode", "ExitPlanMode"} {
		t.Run(toolName, func(t *testing.T) {
			for _, reason := range []string{"", "Please revise the validation section."} {
				msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
					ToolName:           toolName,
					PermissionToolName: toolName,
				}, turn.ToolApprovalDecision{Denied: true, DenyReason: reason})
				if approved {
					t.Fatal("denied plan exit must not be reported as approved")
				}
				if want := "You did not approve forebrain to exit plan mode"; msg != want {
					t.Fatalf("confirmation = %q, want %q", msg, want)
				}
				if strings.Contains(msg, reason) && reason != "" {
					t.Fatalf("confirmation must not repeat feedback: %q", msg)
				}
			}
		})
	}

	msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{ToolName: "shell", PermissionInput: "git status"}, turn.ToolApprovalDecision{Denied: true})
	if approved || msg != "You did not approve forebrain to run git status" {
		t.Fatalf("ordinary denial changed: approved=%t msg=%q", approved, msg)
	}
}

func TestApprovalConfirmationTextWebSearchNeverShowsJSON(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:        "web_search",
		ToolInputJSON:   `{"query":"terminal UI patterns","limit":3}`,
		PermissionInput: `{"query":"terminal UI patterns","limit":3}`,
	}
	tests := []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{name: "approved", decision: turn.ToolApprovalDecision{Approved: true}, want: "You approved a web search for “terminal UI patterns”", approved: true},
		{name: "denied", decision: turn.ToolApprovalDecision{Denied: true}, want: "You did not approve a web search for “terminal UI patterns”"},
		{name: "canceled", decision: turn.ToolApprovalDecision{Cancelled: true}, want: "You did not approve a web search for “terminal UI patterns”"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, tt.decision)
			if got != tt.want || approved != tt.approved {
				t.Fatalf("confirmation=%q approved=%v; want %q, %v", got, approved, tt.want, tt.approved)
			}
			if strings.Contains(got, "{") || strings.Contains(got, `"query"`) {
				t.Fatalf("confirmation exposed raw JSON: %q", got)
			}
		})
	}
}

// A tool with no command of its own — peer_list — carries its gate facts as a
// JSON object, and a subagent's request adds its ids to it. The confirmation
// names the tool, in both views and for a remembered rule alike, and never
// prints that object.
func TestApprovalConfirmationTextNamesAToolWhoseInputIsJSON(t *testing.T) {
	primary := turn.ToolApprovalRequest{ToolName: "peer_list", PermissionInput: `{"category":"session"}`}
	subagent := turn.ToolApprovalRequest{
		ToolName:        "peer_list",
		AgentID:         "subagent-67fad623-5159-431e-a1c4-503e8b72931f",
		PermissionInput: `{"agent_id":"subagent-67fad623-5159-431e-a1c4-503e8b72931f","category":"session","subagent_type":"general-purpose"}`,
	}
	always := turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Behavior: safety.BehaviorAllow, Destination: safety.DestinationSession,
		Rules: []safety.PermissionRuleValue{{ToolName: "peer_list", RuleContent: `{"category":"session"}`}},
	}}
	tests := []struct {
		name     string
		req      turn.ToolApprovalRequest
		decision turn.ToolApprovalDecision
		want     string
	}{
		{"primary approved", primary, turn.ToolApprovalDecision{Approved: true}, "You approved forebrain to run peer_list this time"},
		{"subagent approved", subagent, turn.ToolApprovalDecision{Approved: true}, "You approved forebrain to run peer_list this time"},
		{"denied", primary, turn.ToolApprovalDecision{Denied: true}, "You did not approve forebrain to run peer_list"},
		{"always this session", primary, always, "You approved forebrain to run peer_list every time this session"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := approvalConfirmationText(tt.req, tt.decision)
			if got != tt.want {
				t.Fatalf("confirmation=%q; want %q", got, tt.want)
			}
		})
	}
}

func TestApprovalConfirmationTextRetrieveOutputNeverShowsJSON(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "retrieve_output",
		PermissionToolName: "retrieve_output",
		ToolInputJSON:      `{"category":"shell","id":4,"query":"internal/clifacade/chat_session_permission_state.go","reason":"Recover the relevant diff.","top":5}`,
		PermissionInput:    `{"category":"shell","id":4,"query":"internal/clifacade/chat_session_permission_state.go","reason":"Recover the relevant diff.","top":5}`,
	}
	tests := []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{
			name: "approved", decision: turn.ToolApprovalDecision{Approved: true}, approved: true,
			want: "You approved Forebrain Harness to search saved output #4 for “internal/clifacade/chat_session_permission_state.go” this time",
		},
		{
			name: "denied", decision: turn.ToolApprovalDecision{Denied: true},
			want: "You did not approve Forebrain Harness to search saved output #4 for “internal/clifacade/chat_session_permission_state.go”",
		},
		{
			name: "canceled", decision: turn.ToolApprovalDecision{Cancelled: true},
			want: "You canceled the request to search saved output #4 for “internal/clifacade/chat_session_permission_state.go”",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, test.decision)
			if got != test.want || approved != test.approved {
				t.Fatalf("confirmation=%q approved=%v; want %q, %v", got, approved, test.want, test.approved)
			}
			if strings.Contains(got, "{") || strings.Contains(got, `"query"`) {
				t.Fatalf("confirmation exposed raw JSON: %q", got)
			}
		})
	}
}

func TestApprovalConfirmationTextEnterPlanApproval(t *testing.T) {
	for _, toolName := range []string{"enter_plan_mode", "EnterPlanMode"} {
		t.Run(toolName, func(t *testing.T) {
			msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
				ToolName:           toolName,
				PermissionToolName: toolName,
				PermissionInput:    `{"reason":"Need an implementation plan."}`,
			}, turn.ToolApprovalDecision{Approved: true})
			if !approved {
				t.Fatal("approved plan entry must be reported as approved")
			}
			if want := "You approved forebrain to enter plan mode"; msg != want {
				t.Fatalf("confirmation = %q, want %q", msg, want)
			}
		})
	}
}

func TestApprovalConfirmationTextEnterPlanDenial(t *testing.T) {
	for _, toolName := range []string{"enter_plan_mode", "EnterPlanMode"} {
		t.Run(toolName, func(t *testing.T) {
			for _, reason := range []string{"", "Use a smaller scope."} {
				msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
					ToolName:           toolName,
					PermissionToolName: toolName,
					PermissionInput:    `{"reason":"Need an implementation plan."}`,
				}, turn.ToolApprovalDecision{Denied: true, DenyReason: reason})
				if approved {
					t.Fatal("denied plan entry must not be reported as approved")
				}
				if want := "You did not approve forebrain to enter plan mode"; msg != want {
					t.Fatalf("confirmation = %q, want %q", msg, want)
				}
				if reason != "" && strings.Contains(msg, reason) {
					t.Fatalf("confirmation must not repeat feedback: %q", msg)
				}
			}
		})
	}
}

func TestExitPlanModeDeniedToolFrameStandsAlone(t *testing.T) {
	var reducer Reducer
	// The gate's wait paints no card on any surface, so the denial the user
	// made is the first and only frame the step produces: it stands alone.
	denied := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "exit-call-1",
		ToolName: "exit_plan_mode",
		Content:  "Please split the plan into milestones.",
		// The words are what makes the card draw: a wordless refusal is the
		// answer the surface already stated in its own confirmation line.
		ToolMeta:  tool.ToolMeta{ToolName: "exit_plan_mode", Status: "denied", DenyFeedback: "Please split the plan into milestones."},
		ToolPhase: "tool_call_completed",
		Timestamp: time.Now(),
	}}).Frames
	if len(denied) != 1 || !strings.Contains(ToolDisplayHeader(denied[0], ""), "Kept planning") {
		t.Fatalf("denied = %#v", denied)
	}
	if got := summaryToolBody(denied[0], "exit_plan_mode"); got != "Please split the plan into milestones." {
		t.Fatalf("denied body = %q", got)
	}
	if toolStatusPending(denied[0]) || !toolStatusDenied(denied[0]) {
		t.Fatalf("denied status not terminal: %#v", denied[0].ToolMeta)
	}
	if denied[0].Duration != 0 {
		t.Fatalf("Kept planning must not carry executor duration: %#v", denied[0])
	}

	empty := denied[0]
	empty.Content = ""
	if got := summaryToolBody(empty, "exit_plan_mode"); got != "" {
		t.Fatalf("empty denial body = %q", got)
	}
}

func TestAllowedRootDeniedReadFrameReplacesPendingCard(t *testing.T) {
	var reducer Reducer
	pending := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   "read-call-1",
		ToolName: "read_file",
		ToolMeta: tool.ToolMeta{
			ToolName: "read_file",
			Status:   "awaiting approval",
			Input:    map[string]any{"file_path": "/outside/note.txt", "offset": float64(0), "limit": float64(20)},
		},
		Timestamp: time.Now(),
	}}).Frames
	if len(pending) != 1 || !toolStatusPending(pending[0]) {
		t.Fatalf("pending = %#v", pending)
	}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	renderer.RenderFrame(pending[0])
	if len(renderer.vm.blocks) != 1 || !toolStatusPending(renderer.vm.blocks[0].frame) {
		t.Fatalf("pending viewport blocks = %#v", renderer.vm.blocks)
	}

	canceled := reducer.Reduce(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    "read-call-1",
		ToolName:  "read_file",
		FilePath:  "/outside/note.txt",
		ToolMeta:  tool.ToolMeta{ToolName: "read_file", Status: "canceled", Input: pending[0].ToolMeta.Input},
		ToolPhase: "tool_call_completed",
		Timestamp: time.Now(),
	}}).Frames
	if len(canceled) != 1 || canceled[0].StepID != pending[0].StepID {
		t.Fatalf("canceled = %#v", canceled)
	}
	if toolStatusPending(canceled[0]) || !toolStatusCanceled(canceled[0]) {
		t.Fatalf("canceled status not terminal: %#v", canceled[0].ToolMeta)
	}
	if canceled[0].Duration != 0 || canceled[0].FilePath != "/outside/note.txt" {
		t.Fatalf("canceled frame metadata = %#v", canceled[0])
	}
	if header := ToolDisplayHeader(canceled[0], ""); !strings.Contains(header, "Canceled") || !strings.Contains(header, "/outside/note.txt") {
		t.Fatalf("canceled header = %q", header)
	}
	renderer.RenderFrame(canceled[0])
	if len(renderer.vm.blocks) != 1 {
		t.Fatalf("same-step completion appended instead of replacing: %#v", renderer.vm.blocks)
	}
	if toolStatusPending(renderer.vm.blocks[0].frame) || !toolStatusCanceled(renderer.vm.blocks[0].frame) {
		t.Fatalf("viewport block did not become terminal: %#v", renderer.vm.blocks[0].frame)
	}
}

func TestExitPlanChoicesOfferReviewOnlyWhenModelsAreConfigured(t *testing.T) {
	withModels := buildExitPlanChoices(exitPlanReviewRequest(t, "# Plan\n"), 0)
	if len(withModels) != 4 {
		t.Fatalf("choices=%d want 4", len(withModels))
	}
	if got := withModels[3].label; got != "Ask another model to review this plan" {
		t.Fatalf("review label=%q", got)
	}
	if !withModels[3].isPlanReview || withModels[3].allowOnce || withModels[3].denyOnce || withModels[3].cancel {
		t.Fatalf("review choice must decide nothing: %#v", withModels[3])
	}
	// The three verdicts keep their positions so the number keys do not move.
	if withModels[0].label != "Yes, clear context and proceed" || withModels[1].label != "Yes, proceed" ||
		withModels[2].label != "No, keep planning" {
		t.Fatalf("verdict rows moved: %#v", withModels[:3])
	}
	if denyChoiceIndex(withModels) != 2 {
		t.Fatalf("n must still select keep planning, got index %d", denyChoiceIndex(withModels))
	}

	withoutModels := buildExitPlanChoices(turn.ToolApprovalRequest{
		ToolName: "exit_plan_mode", PermissionToolName: "exit_plan_mode",
	}, 0)
	if len(withoutModels) != 3 {
		t.Fatalf("choices without configured models=%d want 3", len(withoutModels))
	}
	if planReviewChoiceIndex(withoutModels) >= 0 {
		t.Fatal("a session with no configured reviewer must not offer the review row")
	}
}

func TestExitPlanOverlayPicksReviewerWithoutDecidingApproval(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	// "4" selects the review row, Enter opens the picker, "2" picks the model
	// that is not the current one, Enter requests the review.
	decision, err := runOverlayWithKeys(t, req, []byte{'4', '\r', '2', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.Approved || decision.Denied || decision.Cancelled {
		t.Fatalf("requesting a review must not decide the approval: %#v", decision)
	}
	if decision.RequestPlanReview == nil {
		t.Fatal("expected a plan review request")
	}
	if got := *decision.RequestPlanReview; got.Provider != "openai" || got.Model != "gpt-5.1" {
		t.Fatalf("selected reviewer=%#v", got)
	}
	if got := decision.RequestPlanReview.ID; got != "row-b" {
		t.Fatalf("selected row=%q, want the id the picker drew", got)
	}
}

// The picker hands over the row it was on, not the first row of the pair it
// shares: two rows of one provider/model are two reviewers, and the row is what
// decides which endpoint and key serve the review.
func TestExitPlanReviewPickerPassesTheRowItChose(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{ID: "row-1", Provider: "openai", Model: "gpt-4o",
			Endpoint: "http://one.test/v1", EndpointTail: "/v1"},
		{ID: "row-2", Provider: "openai", Model: "gpt-4o",
			Endpoint: "http://two.test/v1", EndpointTail: "/v1"},
	}
	// "4" selects the review row, Enter opens the picker on the first row, "j"
	// moves to the second, Enter requests the review from that one.
	decision, err := runOverlayWithKeys(t, req, []byte{'4', '\r', 'j', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.RequestPlanReview == nil {
		t.Fatalf("expected a plan review request, got %#v", decision)
	}
	if got := decision.RequestPlanReview.ID; got != "row-2" {
		t.Fatalf("selected row=%q, want row-2 — the row the cursor was on", got)
	}
	if got := decision.RequestPlanReview.Endpoint; got != "http://two.test/v1" {
		t.Fatalf("selected endpoint=%q, want the second row's", got)
	}
}

func TestExitPlanOverlayReviewShortcutDefaultsToAnotherModel(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	// "m" opens the picker directly; Enter takes the pre-selected row, which is
	// the first model that is not the one that wrote the plan.
	decision, err := runOverlayWithKeys(t, req, []byte{'m', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.RequestPlanReview == nil {
		t.Fatalf("expected a plan review request, got %#v", decision)
	}
	if got := decision.RequestPlanReview.Model; got != "gpt-5.1" {
		t.Fatalf("default reviewer=%q, want the non-current model", got)
	}
}

func TestExitPlanOverlayEscapeLeavesPickerWithApprovalIntact(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	f := newFakeRawSelector(t)
	overlay := newApprovalOverlay(context.Background(), io.Discard, f.rs, req, nil)
	done := make(chan struct{})
	var decision turn.ToolApprovalDecision
	var runErr error
	go func() {
		decision, runErr = overlay.Run()
		close(done)
	}()

	// Each write is spaced out because a bare Esc is only recognised as one
	// when no byte follows it within the escape-sequence window.
	f.write([]byte{'m'})
	time.Sleep(120 * time.Millisecond)
	f.write([]byte{0x1b})
	time.Sleep(120 * time.Millisecond)
	// Back on the choice list: pick "Yes, proceed" and commit.
	f.write([]byte{'2', '\r'})

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("overlay did not return after leaving the reviewer picker")
	}
	if runErr != nil {
		t.Fatalf("overlay run failed: %v", runErr)
	}
	if decision.RequestPlanReview != nil {
		t.Fatalf("escaping the picker must not request a review: %#v", decision)
	}
	if !decision.Approved || decision.ClearContext {
		t.Fatalf("expected plain approval after leaving the picker: %#v", decision)
	}
}

func TestExitPlanOverlayRendersPickerAndCollectedReviews(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n\nStep one.\n")
	req.PlanReviews = []turn.PlanReviewNote{{
		Provider: "openai",
		Model:    "gpt-5.1",
		Text:     "Verdict: rework. The plan never says how the change is verified.",
		Duration: 4 * time.Second,
	}}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Here is the plan:",
		"Review by openai/gpt-5.1",
		"never says how the change is verified",
		"Ask another model to review this plan",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("overlay missing %q:\n%s", want, plain)
		}
	}

	overlay.enterPlanReviewMode()
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Which model should review this plan?",
		"anthropic/claude-opus-4-1 ●",
		"openai/gpt-5.1",
		"enter to request the review",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("reviewer picker missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "Yes, proceed") {
		t.Fatalf("picker must replace the verdict rows:\n%s", plain)
	}
}

// A re-submitted plan's approval collected no review of its own — the delivery
// closed the action that did — so it shows the conclusion line of the review
// the planner just absorbed, and it still asks whether to proceed on a plan
// whose file the panel could not read.
func TestExitPlanOverlayRendersLatestReviewVerdict(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n\nStep one.\n")
	req.LatestReviewVerdict = &turn.PlanReviewVerdict{
		Provider: "openai",
		Model:    "gpt-5.1",
		Line:     "**Verdict: approve with changes** — one test needs its expected output pinned.",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Review by openai/gpt-5.1",
		"Verdict: approve with changes",
		"one test needs its expected output pinned",
		"Would you like to proceed?",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("overlay missing %q:\n%s", want, plain)
		}
	}

	// The verdict is what the panel has to ask about when the plan file is
	// gone: the question belongs to the conclusion line, not to the file.
	empty := exitPlanReviewRequest(t, "")
	empty.LatestReviewVerdict = req.LatestReviewVerdict
	lines, _ = newApprovalOverlay(context.Background(), io.Discard, nil, empty, nil).buildApprovalContent(100)
	if plain := stripANSI(strings.Join(lines, "\n")); !strings.Contains(plain, "Would you like to proceed?") {
		t.Fatalf("verdict-only panel must still ask to proceed:\n%s", plain)
	}
}

// The picker asks its own question in the verdict line's place instead of below
// it: the panel asks one thing at a time, and the proceed question is not
// answerable while the model list holds the keys. A blank line separates the
// question from the models it asks about.
func TestExitPlanReviewPickerQuestionTakesTheVerdictLine(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n\nStep one.\n")
	lines := func(picking bool) []string {
		overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
		if picking {
			overlay.enterPlanReviewMode()
		}
		rendered, _ := overlay.buildApprovalContent(100)
		out := make([]string, len(rendered))
		for i, line := range rendered {
			out[i] = stripANSI(line)
		}
		return out
	}
	at := func(lines []string, want string) int {
		for i, line := range lines {
			if strings.Contains(line, want) {
				return i
			}
		}
		return -1
	}
	const (
		proceed  = "Would you like to proceed?"
		question = "Which model should review this plan?"
	)
	verdict, picking := lines(false), lines(true)
	proceedAt := at(verdict, proceed)
	if proceedAt < 0 {
		t.Fatalf("the verdict list must ask %q:\n%s", proceed, strings.Join(verdict, "\n"))
	}
	if got := at(picking, proceed); got >= 0 {
		t.Fatalf("the picker repeated the verdict question on line %d:\n%s", got, strings.Join(picking, "\n"))
	}
	questionAt := at(picking, question)
	if questionAt != proceedAt {
		t.Fatalf("the question is on line %d, want the verdict line %d:\n%s",
			questionAt, proceedAt, strings.Join(picking, "\n"))
	}
	if questionAt+1 >= len(picking) || strings.TrimSpace(picking[questionAt+1]) != "" {
		t.Fatalf("no blank line between the question and the models:\n%s", strings.Join(picking, "\n"))
	}
	if questionAt+2 >= len(picking) || !strings.Contains(picking[questionAt+2], "anthropic/claude-opus-4-1") {
		t.Fatalf("the model rows do not start under the blank line:\n%s", strings.Join(picking, "\n"))
	}
}

// exitPlanReviewPickerLines draws the reviewer picker the way the overlay does
// and returns its lines with their styling stripped.
func exitPlanReviewPickerLines(t *testing.T, req turn.ToolApprovalRequest, width int) []string {
	t.Helper()
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanReviewMode()
	rendered, _ := overlay.buildApprovalContent(width)
	lines := make([]string, len(rendered))
	for i, line := range rendered {
		lines[i] = stripANSI(line)
	}
	return lines
}

// The reviewer picker is the model list's two columns: the provider/model, then
// where that model's requests go — two rows of one provider tell each other
// apart by it — and every endpoint starts at the same display column.
func TestExitPlanReviewPickerRendersTwoColumns(t *testing.T) {
	lines := exitPlanReviewPickerLines(t, exitPlanReviewRequest(t, "# Plan\n\nStep one.\n"), 120)
	endpoints := map[string]string{
		"openai/gpt-5.1":            "https://api.openai.com/v1/chat/completions",
		"anthropic/claude-opus-4-1": "https://api.anthropic.com/v1/messages",
	}
	column := -1
	for name, endpoint := range endpoints {
		line := ""
		for _, candidate := range lines {
			if strings.Contains(candidate, name) && strings.Contains(candidate, endpoint) {
				line = candidate
			}
		}
		if line == "" {
			t.Fatalf("%q does not share a line with its endpoint %q:\n%s", name, endpoint, strings.Join(lines, "\n"))
		}
		at := displayLineWidth(line[:strings.Index(line, endpoint)])
		if column == -1 {
			column = at
			continue
		}
		if at != column {
			t.Fatalf("endpoint columns differ: %d and %d\n%s", column, at, strings.Join(lines, "\n"))
		}
	}
	// The name column is the names alone: the endpoint column clears the
	// model-in-force mark by one cell — the lead, the widest name, the fixed
	// gap and that one cell. A name that fills the column would otherwise hand
	// the ● the whole gap.
	longest := "anthropic/claude-opus-4-1"
	if want := displayLineWidth(panelIndent) + displayLineWidth(longest) +
		planReviewMarkRoom() + 1; column != want {
		t.Fatalf("endpoint column = %d, want %d (lead + marked name cell + 1)\n%s", column, want, strings.Join(lines, "\n"))
	}
	// …and the ● keeps one cell of its own before the endpoint: the mark ends
	// the name cell instead of eating the column gap.
	marked := ""
	for _, line := range lines {
		if strings.Contains(line, longest+" "+selectorCheckedGlyph) && strings.Contains(line, "https://") {
			marked = line
		}
	}
	if marked == "" {
		t.Fatalf("no marked row names %q and its endpoint:\n%s", longest, strings.Join(lines, "\n"))
	}
	glyphAt := displayLineWidth(marked[:strings.Index(marked, selectorCheckedGlyph)])
	urlAt := displayLineWidth(marked[:strings.Index(marked, "https://")])
	if gap := urlAt - glyphAt - displayLineWidth(selectorCheckedGlyph); gap < 1 {
		t.Fatalf("%d cells stand between the ● and the URL, want at least 1: %q", gap, marked)
	}
}

// The model in force carries the ● the pickers use, right after its name, in
// the accent colour; no row spells out "(current)".
func TestExitPlanReviewPickerMarksCurrentWithGlyph(t *testing.T) {
	lines := exitPlanReviewPickerLines(t, exitPlanReviewRequest(t, "# Plan\n"), 120)
	for _, line := range lines {
		switch {
		case strings.Contains(line, "anthropic/claude-opus-4-1"):
			if !strings.Contains(line, "claude-opus-4-1 "+selectorCheckedGlyph) {
				t.Fatalf("the model in force carries no ●: %q", line)
			}
		case strings.Contains(line, "openai/gpt-5.1"):
			if strings.Contains(line, selectorCheckedGlyph) {
				t.Fatalf("a model that is not in force carries the ●: %q", line)
			}
		}
	}
	if plain := strings.Join(lines, "\n"); strings.Contains(plain, "(current)") {
		t.Fatalf("the picker spells out the current model instead of marking it:\n%s", plain)
	}
}

// The picker has no row numbers: nothing left to number, and no digit to jump
// to one.
func TestExitPlanReviewPickerHasNoRowNumbers(t *testing.T) {
	lines := exitPlanReviewPickerLines(t, exitPlanReviewRequest(t, "# Plan\n"), 120)
	plain := strings.Join(lines, "\n")
	if !strings.Contains(plain, "anthropic/claude-opus-4-1") || !strings.Contains(plain, "openai/gpt-5.1") {
		t.Fatalf("the picker does not draw its models:\n%s", plain)
	}
	for _, numbered := range []string{"1. anthropic/claude-opus-4-1", "2. openai/gpt-5.1", "1. openai/gpt-5.1", "2. anthropic/claude-opus-4-1", "1. "} {
		if strings.Contains(plain, numbered) {
			t.Fatalf("the picker numbers its rows (%q):\n%s", numbered, plain)
		}
	}
}

// Narrow, the list stacks whole: each name takes its own line and its endpoint
// hangs under it, at the cursor's width, never beside a name it cannot line up
// with.
func TestExitPlanReviewPickerStacksWhenNarrow(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{Provider: "anthropic", Model: "claude-opus-4-1-reasoning-long",
			Endpoint: "https://api.anthropic.com/v1/messages", EndpointTail: "/v1/messages"},
		{Provider: "openai", Model: "gpt-5.1",
			Endpoint: "https://api.openai.com/v1/chat/completions", EndpointTail: "/v1/chat/completions"},
	}
	const width = 68
	lines := exitPlanReviewPickerLines(t, req, width)
	for _, name := range []string{"anthropic/claude-opus-4-1-reasoning-long", "openai/gpt-5.1"} {
		at := -1
		for i, line := range lines {
			if strings.Contains(line, name) {
				at = i
			}
		}
		if at < 0 {
			t.Fatalf("%q is not drawn:\n%s", name, strings.Join(lines, "\n"))
		}
		if strings.Contains(lines[at], "https://") {
			t.Fatalf("%q shares its line with an endpoint:\n%s", name, strings.Join(lines, "\n"))
		}
		if at+1 >= len(lines) || !strings.Contains(lines[at+1], "https://") {
			t.Fatalf("%q has no endpoint under it:\n%s", name, strings.Join(lines, "\n"))
		}
		if !strings.HasPrefix(lines[at+1], "  https://") {
			t.Fatalf("the endpoint under %q is not hung at the cursor's width: %q", name, lines[at+1])
		}
	}
	for _, line := range lines {
		if got := displayLineWidth(line); got > width {
			t.Fatalf("row %q is %d columns wide, want at most %d", line, got, width)
		}
	}
}

// The digits are no shortcuts here any more: only ↑/↓ and j/k move the
// selection, so the number a user reads on a keyboard hints nothing it cannot do.
func TestExitPlanReviewPickerIgnoresDigitKeys(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{Provider: "anthropic", Model: "claude-opus-4-1", Current: true},
		{Provider: "zhipuai", Model: "glm-5.3"},
		{Provider: "deepseek", Model: "deepseek-v4-flash"},
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanReviewMode()
	// The picker opens on the first model that is not the one in force.
	if overlay.planReviewCursor != 1 {
		t.Fatalf("cursor = %d, want the first model that is not in force", overlay.planReviewCursor)
	}
	for _, r := range []rune{'1', '2', '3', '9'} {
		if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyRune, r: r}); done {
			t.Fatalf("%q ended the picker", r)
		}
		if overlay.planReviewCursor != 1 {
			t.Fatalf("%q moved the cursor to %d", r, overlay.planReviewCursor)
		}
	}
	if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyDown}); done || overlay.planReviewCursor != 2 {
		t.Fatalf("Down left the cursor at %d (done=%v)", overlay.planReviewCursor, done)
	}
	if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyUp}); done || overlay.planReviewCursor != 1 {
		t.Fatalf("Up left the cursor at %d (done=%v)", overlay.planReviewCursor, done)
	}
}

func TestExitPlanOverlayFeedbackSaysTheReviewIsSentAlong(t *testing.T) {
	req := exitPlanReviewRequest(t, "# Plan\n")
	req.PlanReviews = []turn.PlanReviewNote{{Provider: "openai", Model: "gpt-5.1", Text: "Verdict: rework."}}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.feedback = feedbackPlanDeny

	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "The review above is sent to Forebrain Harness with your feedback.") {
		t.Fatalf("feedback editor must say the review travels with it:\n%s", plain)
	}
}

func TestApprovalConfirmationTextPlanReviewRequest(t *testing.T) {
	msg, ok := approvalConfirmationText(
		turn.ToolApprovalRequest{ToolName: "exit_plan_mode", PermissionToolName: "exit_plan_mode"},
		turn.ToolApprovalDecision{RequestPlanReview: &turn.PlanReviewModelOption{
			Provider: "openai", Model: "gpt-5.1",
		}},
	)
	if !ok {
		t.Fatal("a review request is not a rejection")
	}
	if want := "You asked openai/gpt-5.1 to review the plan"; msg != want {
		t.Fatalf("confirmation = %q, want %q", msg, want)
	}
}

// stubRawInputController is defined in run_test.go.

// TestNestedAcquireComposerInputIsRefused pins the ownership contract: a
// modal owns the terminal for its whole lifetime, not just while a read is in
// flight, so a second modal that asks for it while the first is open is told
// it is busy. Letting it in through the gaps between the first modal's reads
// is what used to put two readers on one fd — the split-escape freeze — and
// an inner release then resumed the reader under the still-open outer modal.
// The owner's release is the one that resumes the reader.
func TestNestedAcquireComposerInputIsRefused(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Start from a known-clean state: force-resume the reader and reset the
	// nestable pause depth so a stale depth from a prior test can't interfere.
	resumeInteractiveInputRead()
	interactiveInputPauseDepth.Store(0)
	t.Cleanup(func() {
		interactiveInputPauseDepth.Store(0)
		resumeInteractiveInputRead()
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})
	defer cancel()
	// Drain events in the background so the middle goroutine never blocks the
	// inner reader on ch<- (mimicking the main loop consuming events).
	go func() {
		for range events {
		}
	}()

	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	rs := newRawSelector(r, renderer)

	// Outer selector acquires stdin (pauses the background reader).
	releaseOuter, err := rs.acquireComposerInput()
	if err != nil {
		t.Fatalf("outer acquireComposerInput: %v", err)
	}
	defer releaseOuter()
	if !interactiveInputPaused.Load() {
		t.Fatal("expected reader paused after outer acquireComposerInput")
	}

	// A second modal asking for the terminal while the first owns it is
	// refused — the caller surfaces "another dialog is active" instead of
	// interleaving its reads with the owner's.
	if release, err := rs.acquireComposerInput(); !errors.Is(err, errStdinBusy) {
		release()
		t.Fatalf("nested acquireComposerInput = %v, want %v", err, errStdinBusy)
	}
	if !interactiveInputPaused.Load() {
		t.Fatal("a refused nested acquire must leave the reader paused")
	}

	// The owner's release resumes the reader.
	releaseOuter()
	// Give the reader a moment to observe the resume.
	deadline := time.Now().Add(time.Second)
	for interactiveInputPaused.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if interactiveInputPaused.Load() {
		t.Fatal("expected reader resumed after outer release")
	}
}

// TestPendingEscapeClearedOnPause reproduces the freeze caused by a partial SGR
// mouse escape sequence left in the middle goroutine's pendingEscape buffer
// when a modal overlay (approval overlay, slash selector) opens via
// acquireComposerInput and consumes the remaining bytes via readKey.
//
// Scenario:
//  1. A partial SGR mouse report (ESC [ < 6) arrives and is stored in
//     pendingEscape by the middle goroutine, which waits for the M/m
//     terminator.
//  2. A modal overlay opens (acquireComposerInput), pausing the background
//     reader. The overlay's readKey() consumes the remaining bytes (4;10;5M)
//     directly from stdin.
//  3. The overlay closes (releaseInteractiveInputPause), resuming the reader.
//  4. New keyboard input arrives, but pendingEscape still holds the stale
//     partial SGR prefix. isSGRMousePrefix returns true, sgrMouseComplete
//     returns false, and the unconditional continue swallows EVERY
//     subsequent byte. The TUI is permanently frozen: no keyboard, no
//     mouse, no Ctrl+C.
//
// The fix clears pendingEscape when the reader is paused (in the middle
// goroutine's time.After case), so the stale partial sequence is discarded
// before new input arrives. A 32-byte length guard provides defense-in-depth.
func TestPendingEscapeClearedOnPause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start from a known-clean state.
	resumeInteractiveInputRead()
	interactiveInputPauseDepth.Store(0)
	t.Cleanup(func() {
		interactiveInputPauseDepth.Store(0)
		resumeInteractiveInputRead()
	})

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})
	defer cancel()

	// Drain events in the background, counting input events (draft/line).
	eventCount := make(chan inputEvent, 64)
	go func() {
		for ev := range events {
			eventCount <- ev
		}
		close(eventCount)
	}()

	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	rs := newRawSelector(r, renderer)

	// 1. Write a partial SGR mouse sequence. The middle goroutine stores it
	//    in pendingEscape and waits for the M/m terminator.
	partialSGR := []byte{0x1b, '[', '<', '6'}
	if _, err := w.Write(partialSGR); err != nil {
		t.Fatalf("write partial SGR: %v", err)
	}
	// Wait for the inner reader to read and the middle goroutine to process.
	time.Sleep(100 * time.Millisecond)

	// 2. Simulate a modal overlay: pause the reader, consume the remaining
	//    bytes via readKey, then resume.
	release, acquired := rs.tryAcquireComposerInput()
	if !acquired {
		t.Fatal("tryAcquireComposerInput failed")
	}
	// Wait for the middle goroutine's time.After case to clear pendingEscape
	// (the root-cause fix). 5ms is enough since the timer fires every 1ms.
	time.Sleep(50 * time.Millisecond)

	// 3. Write the remaining bytes of the SGR mouse sequence. The reader is
	//    paused, so readKey() will consume them directly from the pipe.
	rest := []byte("4;10;5M")
	if _, err := w.Write(rest); err != nil {
		t.Fatalf("write rest: %v", err)
	}
	// Consume the remaining bytes via readKey (simulating the approval
	// overlay reading from stdin).
	for i := 0; i < len(rest); i++ {
		if _, err := rs.readKey(); err != nil {
			t.Fatalf("readKey %d: %v", i, err)
		}
	}

	// 4. Release the reader (approval overlay closes).
	release()

	// 5. Write normal keyboard input. A carriage return produces an
	//    inputEventLine that the main loop would consume.
	if _, err := w.Write([]byte("hi\r")); err != nil {
		t.Fatalf("write hi: %v", err)
	}

	// 6. Verify that keyboard events are produced (not swallowed by a stale
	//    pendingEscape buffer). Without the fix, every byte of "hi\r" would
	//    be appended to pendingEscape (which starts with ESC [ <), and
	//    isSGRMousePrefix would swallow them all - no events would ever be
	//    produced.
	gotEvent := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case ev, ok := <-eventCount:
			if !ok {
				break
			}
			// Accept any user-input event: line (Enter), draft (typed char),
			// paste (burst-flushed), or hotkey.
			if ev.kind != inputEventDone && ev.kind != inputEventMouseClick &&
				ev.kind != inputEventMouseWheel && ev.kind != inputEventMouseMove &&
				ev.kind != inputEventMousePress && ev.kind != inputEventMouseDrag &&
				ev.kind != inputEventMouseRelease {
				gotEvent = true
			}
		case <-time.After(50 * time.Millisecond):
		}
		if gotEvent {
			break
		}
	}
	if !gotEvent {
		t.Fatal("BUG REPRODUCED: no input events produced after modal overlay - " +
			"pendingEscape corruption froze the input pipeline")
	}
}

func TestLineSelectorSelectByIndex(t *testing.T) {
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		return "2", nil
	})
	got, ok, err := selector.Select("pick", []string{"one", "two"}, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "two" {
		t.Fatalf("unexpected select result: ok=%v value=%q", ok, got)
	}
}

func TestLineSelectorSelectFallsBackToDefault(t *testing.T) {
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		return "", nil
	})
	got, ok, err := selector.Select("pick", []string{"one", "two"}, "one")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if !ok || got != "one" {
		t.Fatalf("unexpected select result: ok=%v value=%q", ok, got)
	}
}

func TestLineSelectorSelectOutputUsesCRLF(t *testing.T) {
	var out strings.Builder
	selector := NewSelector(&out, func(context.Context) (string, error) {
		return "", nil
	})

	_, _, err := selector.Select("Command", []string{"/model", "/permissions", "/skills"}, "")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}

	got := out.String()
	if strings.Contains(got, "\n") {
		for i := 0; i < len(got); i++ {
			if got[i] == '\n' && (i == 0 || got[i-1] != '\r') {
				t.Fatalf("selector output contains bare newline: %q", got)
			}
		}
	}
}

// A picker lists each option on one line and answers with the option itself,
// trimmed; blank options are not listed.
func TestPickerOptionsListOneLineAndAnswerTheOption(t *testing.T) {
	display, values := pickerOptions([]string{"  alpha\tbeta  ", "  ", "alpha beta", "line1\nline2"})
	if strings.Join(display, "|") != "alpha beta|alpha beta|line1 line2" {
		t.Fatalf("display = %q", display)
	}
	if strings.Join(values, "|") != "alpha\tbeta|alpha beta|line1\nline2" {
		t.Fatalf("values = %q", values)
	}
}

func TestLineSelectorInputAndConfirm(t *testing.T) {
	lines := []string{" typed  ", "y"}
	i := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		if i >= len(lines) {
			return "", errors.New("unexpected read")
		}
		v := lines[i]
		i++
		return v, nil
	})
	value, ok, err := selector.Input("name", "")
	if err != nil {
		t.Fatalf("Input error: %v", err)
	}
	if !ok || value != "typed" {
		t.Fatalf("unexpected input result: ok=%v value=%q", ok, value)
	}
	confirmed, ok, err := selector.Confirm("confirm", false)
	if err != nil {
		t.Fatalf("Confirm error: %v", err)
	}
	if !ok || !confirmed {
		t.Fatalf("unexpected confirm result: ok=%v value=%v", ok, confirmed)
	}
}

func TestLineSelectorInputAllowsEmptyValue(t *testing.T) {
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		return "", nil
	})
	value, ok, err := selector.Input("optional", "")
	if err != nil {
		t.Fatalf("Input error: %v", err)
	}
	if !ok || value != "" {
		t.Fatalf("unexpected empty input result: ok=%v value=%q", ok, value)
	}
}

func TestLineSelectorMemorySettingsTransactionalFlow(t *testing.T) {
	lines := []string{"1", "save"}
	index := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		value := lines[index]
		index++
		return value, nil
	}).(MemorySettingsSelector)
	result, err := selector.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsSave || !result.Enabled {
		t.Fatalf("result=%#v", result)
	}
}

func TestLineSelectorMemoryResetGoBackRetainsStagedSettings(t *testing.T) {
	// 1=toggle the switch, 2=open the reset submenu, 3=go back within it, save.
	lines := []string{"1", "2", "3", "save"}
	index := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		value := lines[index]
		index++
		return value, nil
	}).(MemorySettingsSelector)
	result, err := selector.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsSave || !result.Enabled {
		t.Fatalf("result=%#v", result)
	}
}

func TestLineSelectorMemoryResetConfirmsProjectScope(t *testing.T) {
	lines := []string{"2", "1"}
	index := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		value := lines[index]
		index++
		return value, nil
	}).(MemorySettingsSelector)
	result, err := selector.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsResetProject {
		t.Fatalf("result=%#v", result)
	}
}

func TestLineSelectorMemoryResetConfirmsEverything(t *testing.T) {
	lines := []string{"2", "2"}
	index := 0
	selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
		value := lines[index]
		index++
		return value, nil
	}).(MemorySettingsSelector)
	result, err := selector.SelectMemorySettings(false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != MemorySettingsResetAll {
		t.Fatalf("result=%#v", result)
	}
}

func TestLineSelectorMultiSelectByIndexAndDefault(t *testing.T) {
	t.Run("select by comma separated indexes", func(t *testing.T) {
		selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
			return "1, 3", nil
		})
		got, ok, err := selector.MultiSelect("pick many", []string{"one", "two", "three"}, []string{"two"})
		if err != nil {
			t.Fatalf("MultiSelect error: %v", err)
		}
		if !ok {
			t.Fatalf("expected ok")
		}
		if strings.Join(got, ",") != "one,three" {
			t.Fatalf("unexpected multi select result: %q", strings.Join(got, ","))
		}
	})

	t.Run("empty input keeps defaults", func(t *testing.T) {
		selector := NewSelector(&strings.Builder{}, func(context.Context) (string, error) {
			return "", nil
		})
		got, ok, err := selector.MultiSelect("pick many", []string{"one", "two", "three"}, []string{"two"})
		if err != nil {
			t.Fatalf("MultiSelect error: %v", err)
		}
		if !ok {
			t.Fatalf("expected ok")
		}
		if strings.Join(got, ",") != "two" {
			t.Fatalf("unexpected defaults result: %q", strings.Join(got, ","))
		}
	})
}

func TestPlanTitle(t *testing.T) {
	t.Parallel()
	if got := planTitle(event.PlanUpdatedPayload{}); got != "Updated Plan" {
		t.Fatalf("got %q", got)
	}
	if got := planTitle(event.PlanUpdatedPayload{Title: "  My Plan  "}); got != "My Plan" {
		t.Fatalf("got %q", got)
	}
}

func TestPlanText(t *testing.T) {
	t.Parallel()
	got := planText(event.PlanUpdatedPayload{
		Items: []event.PlanUpdateItem{
			{Status: "done", Content: "ship"},
			{Status: "in_progress", Content: "build"},
			{Status: "", Content: "todo"},
		},
	})
	want := "✓ ship\n▣ build\n□ todo"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestTextEmptyPlanAndBlankItems(t *testing.T) {
	t.Parallel()
	if got := planText(event.PlanUpdatedPayload{}); got != "(empty plan)" {
		t.Fatalf("got %q", got)
	}
	if got := planText(event.PlanUpdatedPayload{Items: []event.PlanUpdateItem{{Content: "   "}}}); got != "(empty plan)" {
		t.Fatalf("got %q", got)
	}
}

func TestStatusGlyphVariants(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"completed":   "✓",
		"done":        "✓",
		"in-progress": "▣",
		"active":      "▣",
		"cancelled":   "✕",
		"canceled":    "✕",
		"unknown":     "□",
	}
	for in, want := range cases {
		if got := statusGlyph(in); got != want {
			t.Fatalf("%q => %q, want %q", in, got, want)
		}
	}
}

// appendPlanReviewedEvent stores one plan_reviewed event the way a finished
// reviewer publishes it, for races constructed deterministically.
func appendPlanReviewedEvent(t *testing.T, runs *state.RunStore, sessionID, actionID, reviewID, text string) {
	t.Helper()
	payload, err := json.Marshal(event.PlanReviewedPayload{
		ActionID: actionID, ReviewID: reviewID,
		Provider: "openai", Model: "gpt-5.1",
		Text: text, DurationMs: 125000, Outcome: "done",
	})
	if err != nil {
		t.Fatalf("marshal plan_reviewed: %v", err)
	}
	if _, err := runs.AppendSessionEvent(context.Background(), state.SessionEvent{
		ID: "plan-review:" + reviewID + ":reviewed", SessionID: sessionID,
		Type: event.RunEventPlanReviewed, Payload: payload,
	}); err != nil {
		t.Fatalf("append plan_reviewed: %v", err)
	}
}

// listApprovalResolvedEvents reads one conversation's approval_resolved
// records back exactly as a reload would.
func listApprovalResolvedEvents(t *testing.T, runs *state.RunStore, sessionID string) []event.ApprovalResolvedPayload {
	t.Helper()
	records, err := runs.ListSessionEventsOfType(context.Background(), sessionID, event.RunEventApprovalResolved, 0)
	if err != nil {
		t.Fatalf("list approval_resolved: %v", err)
	}
	out := make([]event.ApprovalResolvedPayload, 0, len(records))
	for _, record := range records {
		var payload event.ApprovalResolvedPayload
		if json.Unmarshal(record.Payload, &payload) == nil {
			out = append(out, payload)
		}
	}
	return out
}

// Behavior contract, revised 2026-10-08: a completed review delivers itself.
// The approval closes as a marker denial the moment the reviewer finishes, so
// the planner revises against the review and re-submits its own exit_plan_mode
// — what the user approves from then on has already absorbed the review. A
// deny the user submits after that lands on a resolved action: it converges
// idempotently and never overwrites the marker.
func TestPlanReviewAutoDeliversAndALateUserDenyConverges(t *testing.T) {
	ctx := context.Background()
	reviewer := &stubReviewer{text: "Verdict: rework. No verification step."}
	cs, actions, actionID := newPlanReviewSession(t, reviewer)

	err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{ID: "row-2", Provider: "openai", Model: "gpt-5.1"},
	})
	if err != nil {
		t.Fatalf("requesting a review failed: %v", err)
	}
	if !strings.Contains(reviewer.seen.Plan, "1. Ship it.") {
		t.Fatalf("reviewer did not receive the plan: %#v", reviewer.seen)
	}
	if reviewer.seen.Model.Model != "gpt-5.1" {
		t.Fatalf("reviewer model = %#v", reviewer.seen.Model)
	}
	if reviewer.seen.Model.ID != "row-2" {
		t.Fatalf("reviewer row = %q, want the row the picker chose", reviewer.seen.Model.ID)
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionDenied || act.Error != turn.PlanReviewDeliveredReason {
		t.Fatalf("a completed review delivers itself; status=%s error=%q", act.Status, act.Error)
	}
	awaitResumeClaimed(t, cs, "session-1")

	// The gate the delivery closed does not come back: the next approval the
	// user sees is the revised plan's own.
	if prompted, perr := cs.buildSurfaceToolApprovalRequest(ctx, "session-1"); perr == nil && prompted != nil {
		t.Fatalf("a delivered review must close the approval, got re-prompt %#v", prompted)
	}

	// A deny the user submits after the delivery — the race window where they
	// answered while the reviewer was finishing — lands on the resolved
	// action. It must converge without error and leave the stored marker
	// alone: the delivery already told the planner everything.
	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		Denied: true, DenyReason: "I disagree about the verification step.",
	}); err != nil {
		t.Fatalf("a late deny must converge idempotently: %v", err)
	}
	act, err = actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionDenied || act.Error != turn.PlanReviewDeliveredReason {
		t.Fatalf("the late deny overwrote the delivery; status=%s error=%q", act.Status, act.Error)
	}
}

// The race the other way round — the user's typed deny commits while the
// reviewer is still finishing — keeps the old composition: the resume ranks
// the user's words above the review, and the stored row keeps only the words.
func TestDeniedExitPlanResumeRanksTheUsersWordsAboveTheReview(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})

	if _, err := actions.Deny(ctx, actionID, "I disagree about the verification step."); err != nil {
		t.Fatalf("deny: %v", err)
	}
	appendPlanReviewedEvent(t, cs.runSvc(), "session-1", actionID, "rev-race", "Verdict: rework. No verification step.")

	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	agBase, _ := cs.resumeAgentContext(context.Background(), p, actionID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())
	resumeState := tool.ToolApprovalResumeFromContext(agBase)
	if !strings.Contains(resumeState.DenyReason, "No verification step") ||
		!strings.Contains(resumeState.DenyReason, "I disagree about the verification step.") {
		t.Fatalf("the resumed denial lost the review or the user's words: %q", resumeState.DenyReason)
	}
	if resumeState.DenyFeedback != "I disagree about the verification step." {
		t.Fatalf("DenyFeedback = %q, want only the user's words", resumeState.DenyFeedback)
	}
}

func TestPlanReviewReachesThePlannerWhenTheUserTypesNothing(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{text: "Verdict: rework."})

	// The user's deny wins the race with an in-flight review: the review lands
	// after the decision, its delivery finds nothing pending, and the plain
	// denial the user made is what resumes. Constructed directly — deny, then
	// the review event the finished reviewer would have published — so the
	// race is deterministic.
	if _, err := actions.Deny(ctx, actionID, ""); err != nil {
		t.Fatalf("deny: %v", err)
	}
	appendPlanReviewedEvent(t, cs.runSvc(), "session-1", actionID, "rev-race", "Verdict: rework.")
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Error != "" {
		t.Fatalf("a denial with no typed feedback stores no words, got %q", act.Error)
	}

	// A plain denial still carries the review to the planner: the resume
	// composes it even when the user said nothing of their own.
	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	agBase, _ := cs.resumeAgentContext(context.Background(), p, actionID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())
	if got := tool.ToolApprovalResumeFromContext(agBase).DenyReason; !strings.Contains(got, "Verdict: rework.") {
		t.Fatalf("a plain denial must still carry the review: %q", got)
	}
}

// A completed review is delivered, not displayed and forgotten: the approval
// closes as a denial carrying the delivery marker, the planner's resume leads
// with the delivery instruction and carries the review, and neither the marker
// nor a user's words the user never typed reach anyone.
func TestPlanReviewAutoDeliversToPlannerAfterDone(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{text: "Verdict: rework the cache story."})

	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("requesting a review failed: %v", err)
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionDenied {
		t.Fatalf("a completed review delivers itself to the planner; status=%s", act.Status)
	}
	if act.Error != turn.PlanReviewDeliveredReason {
		t.Fatalf("stored denial = %q, want the delivery marker", act.Error)
	}

	// The delivery is durable: the resolution event names the denial, so a
	// reload replays the handoff instead of re-prompting the old approval.
	resolved := listApprovalResolvedEvents(t, cs.runSvc(), "session-1")
	if len(resolved) != 1 {
		t.Fatalf("approval_resolved events = %d, want the delivery's one", len(resolved))
	}
	if resolved[0].Decision != string(state.ActionDenied) || resolved[0].Reason != turn.PlanReviewDeliveredReason {
		t.Fatalf("delivery event = %#v, want the marker denial", resolved[0])
	}
	awaitResumeClaimed(t, cs, "session-1")

	// The gate no longer re-prompts: the planner is revising, and the approval
	// the user will see next is the revised plan's own.
	if prompted, perr := cs.buildSurfaceToolApprovalRequest(ctx, "session-1"); perr == nil && prompted != nil {
		t.Fatalf("a delivered review must close the approval, got re-prompt %#v", prompted)
	}

	// The resume the planner runs under: instruction header plus the review,
	// never the marker, and no user feedback claimed.
	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	agBase, _ := cs.resumeAgentContext(context.Background(), p, actionID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())
	resumeState := tool.ToolApprovalResumeFromContext(agBase)
	if !strings.Contains(resumeState.DenyReason, "The plan review you asked for has returned.") ||
		!strings.Contains(resumeState.DenyReason, "Verdict: rework the cache story.") ||
		strings.Contains(resumeState.DenyReason, turn.PlanReviewDeliveredReason) {
		t.Fatalf("the delivered resume lost the review or leaked the marker: %q", resumeState.DenyReason)
	}
	if resumeState.DenyFeedback != "" {
		t.Fatalf("DenyFeedback = %q, want empty: delivery claims no user words", resumeState.DenyFeedback)
	}
	if !resumeState.DeliveredReview {
		t.Fatal("the delivered resume must carry the delivery flag: its display half has no user words")
	}
}

func TestPlanReviewFailureKeepsTheApprovalAndReportsIt(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{err: errors.New("upstream 429")})
	notified := make(chan any, 8)
	cs.PrependUINotify(func(msg any) {
		notified <- msg
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("a failed review must not fail the turn: %v", err)
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionPending {
		t.Fatalf("status=%s want the approval still pending", act.Status)
	}
	// A failed review is a report, not a review: the next prompt for this
	// approval offers none.
	var notes []turn.PlanReviewNote
	if prompted, perr := cs.buildSurfaceToolApprovalRequest(ctx, "session-1"); perr == nil && prompted != nil {
		notes = prompted.PlanReviews
	}
	if len(notes) != 0 {
		t.Fatal("a failed review must not be stored as a review")
	}

	// The review's own card reports the failure — the old "Plan review by …
	// failed" notice is gone, because saying it twice is repetition.
	var started *PlanReviewStartedMsg
	var reviewed *PlanReviewReviewedMsg
	deadline := time.After(2 * time.Second)
	for reviewed == nil {
		select {
		case msg := <-notified:
			switch m := msg.(type) {
			case PlanReviewStartedMsg:
				started = &m
			case PlanReviewReviewedMsg:
				reviewed = &m
			case NewMessageMsg:
				if m.Msg.Kind == MsgKindError {
					t.Fatalf("a second failure notice was printed beside the card: %q", m.Msg.Content)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for the review card events")
		}
	}
	if started == nil || started.ReviewID != reviewed.ReviewID {
		t.Fatalf("the review events do not share one id: %#v %#v", started, reviewed)
	}
	var r Reducer
	_ = r.Reduce(*started)
	card := lastFanoutFrame(t, r.Reduce(*reviewed))
	if card.Summary != "Failed to start 1 plan-reviewer task" {
		t.Fatalf("card header = %q, want Failed to start 1 plan-reviewer task", card.Summary)
	}
	if !strings.Contains(card.FanoutCallError, "upstream 429") {
		t.Fatalf("card error = %q, want the failure reason", card.FanoutCallError)
	}
}

func TestPlanReviewRefusedForAnApprovalThatIsNotAnExitPlan(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "ls"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()

	err = cs.completeSurfaceToolApprovalDecision(ctx, act.ID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	})
	if err == nil || !strings.Contains(err.Error(), "only valid for an exit-plan decision") {
		t.Fatalf("error = %v, want a refusal for a non-exit-plan action", err)
	}
}

// Every review announces itself and closes itself: the started event is what
// lets a surface draw a "Starting … plan-reviewer task" card whose failure
// before the run opens still has a record, and the ended event carries the
// outcome. The review id ties them, and the reviewer's spawned event points
// back at it the way any subagent's points at the call that dispatched it.
func TestPlanReviewPublishesItsStartAndEnd(t *testing.T) {
	ctx := context.Background()
	type reviewEvt struct {
		typ, reviewID, outcome, text string
	}
	collect := func(cs *ChatSession) *[]reviewEvt {
		events := &[]reviewEvt{}
		cs.runner().Events = event.SinkFunc(func(_ context.Context, evt event.RunEvent) error {
			switch evt.Type {
			case event.RunEventPlanReviewStarted:
				var p event.PlanReviewStartedPayload
				if json.Unmarshal(evt.Payload, &p) == nil {
					*events = append(*events, reviewEvt{typ: evt.Type, reviewID: p.ReviewID})
				}
			case event.RunEventPlanReviewed:
				var p event.PlanReviewedPayload
				if json.Unmarshal(evt.Payload, &p) == nil {
					*events = append(*events, reviewEvt{typ: evt.Type, reviewID: p.ReviewID, outcome: p.Outcome, text: p.Text})
				}
			}
			return nil
		})
		return events
	}

	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{err: errors.New("upstream 429")})
	failed := collect(cs)
	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("a failed review must not fail the turn: %v", err)
	}
	if act, err := actions.Get(ctx, actionID); err != nil || act.Status != state.ActionPending {
		t.Fatalf("a failed review must leave the approval pending, got %v %v", act, err)
	}
	if len(*failed) != 2 ||
		(*failed)[0].typ != event.RunEventPlanReviewStarted ||
		(*failed)[1].typ != event.RunEventPlanReviewed ||
		(*failed)[0].reviewID != (*failed)[1].reviewID ||
		(*failed)[1].outcome != "failed" {
		t.Fatalf("a failed review must publish a started/reviewed pair with one id, got %#v", *failed)
	}

	okSession, okActions, okAction := newPlanReviewSession(t, &stubReviewer{text: "Verdict: rework. No verification step."})
	done := collect(okSession)
	if err := okSession.completeSurfaceToolApprovalDecision(ctx, okAction, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("requesting a review failed: %v", err)
	}
	// Contract revised 2026-10-08: a completed review no longer leaves the
	// approval pending — it delivers itself, closing the gate as the marker
	// denial so the planner revises against it.
	if act, err := okActions.Get(ctx, okAction); err != nil ||
		act.Status != state.ActionDenied || act.Error != turn.PlanReviewDeliveredReason {
		t.Fatalf("a completed review delivers itself, got %v %v", act, err)
	}
	if len(*done) != 2 ||
		(*done)[1].outcome != "done" ||
		!strings.Contains((*done)[1].text, "No verification step") {
		t.Fatalf("a completed review must publish done with its text, got %#v", *done)
	}

	// The shared review flow carries the review id as the run's tool-use id,
	// which is what the reviewer's spawned event names as its parent.
	var capturedToolUseID string
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(c context.Context) (string, error) {
			capturedToolUseID = tool.ToolUseIDFromContext(c)
			return "Verdict: fine.", nil
		},
	}}
	real, _ := newReviewRunSession(t, executor)
	reviewer, err := real.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	var flowEvents []event.RunEvent
	if err := runSharedReview(t, real, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, &flowEvents); err != nil {
		t.Fatalf("run the shared review flow: %v", err)
	}
	if len(flowEvents) != 2 {
		t.Fatalf("the flow must publish a started/reviewed pair, got %#v", flowEvents)
	}
	var started event.PlanReviewStartedPayload
	if json.Unmarshal(flowEvents[0].Payload, &started) != nil {
		t.Fatalf("started payload: %s", flowEvents[0].Payload)
	}
	if capturedToolUseID != started.ReviewID {
		t.Fatalf("review run tool-use id = %q, want the review id %q", capturedToolUseID, started.ReviewID)
	}
}

// The reviewer's answer belongs to its own view. The main conversation gets
// the lifecycle card, and the approval overlay gets the review to decide
// with — but a third copy printed as a plan card in the conversation is a
// leak of the reviewer's transcript into a conversation it never joined.
func TestPlanReviewAnswerStaysInTheReviewersView(t *testing.T) {
	ctx := context.Background()
	cs, _, actionID := newPlanReviewSession(t, &stubReviewer{text: "Verdict: rework. No verification step."})
	planCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindPlan {
			planCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{
		RequestPlanReview: &turn.PlanReviewModelOption{Provider: "openai", Model: "gpt-5.1"},
	}); err != nil {
		t.Fatalf("requesting a review failed: %v", err)
	}
	select {
	case got := <-planCards:
		t.Fatalf("the review was printed into the main conversation as a plan card: %#v", got)
	case <-time.After(100 * time.Millisecond):
	}

	// Contract revised 2026-10-08: the review no longer waits on the next
	// approval prompt — it is handed straight to the planner, the gate it
	// informed closes, and the reviewer's own card is where the user read it.
	if prompted, perr := cs.buildSurfaceToolApprovalRequest(ctx, "session-1"); perr == nil && prompted != nil {
		t.Fatalf("a delivered review must close the approval, got re-prompt %#v", prompted)
	}
	notes, nerr := turn.PlanReviewsForAction(ctx, cs.runSvc(), "session-1", actionID)
	if nerr != nil || len(notes) != 1 || !strings.Contains(notes[0].Text, "No verification step") {
		t.Fatalf("reviews the conversation holds = %#v (%v), want the finished review", notes, nerr)
	}
}

// A denial stores the user's own words; the reviews reach the model when the
// denial is resumed, not in the stored row, and the card the conversation
// shows for the refused call says only what the user said.
func TestDeniedExitPlanCardShowsOnlyTheUsersWords(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})
	// The user's typed deny commits while the reviewer is still finishing —
	// deny first, then the review event the finished reviewer publishes — so
	// the words, not the delivery, own the stored row.
	if _, err := actions.Deny(ctx, actionID, "改成先写测试"); err != nil {
		t.Fatalf("deny: %v", err)
	}
	reviewText := "Verdict: rework. The plan skips the tests."
	appendPlanReviewedEvent(t, cs.runSvc(), "session-1", actionID, "rev-race", reviewText)
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Error != "改成先写测试" {
		t.Fatalf("action error = %q, want only the user's words", act.Error)
	}

	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	toolCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.notifyToolApprovalDenied(p, actionID)
	select {
	case got := <-toolCards:
		if got.Content != "改成先写测试" {
			t.Fatalf("denied card = %q, want the user's words", got.Content)
		}
		if strings.Contains(got.Content, "<review") {
			t.Fatalf("denied card leaked the review: %q", got.Content)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the denied card")
	}

	// The model's denial still carries the review: the resume composes it from
	// the conversation's events, exactly as the denial reason did before the
	// split.
	reviewed := turn.Model{Provider: "openai", Model: "gpt-5.1"}
	agBase, _ := cs.resumeAgentContext(context.Background(), p, actionID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())
	resumeState := tool.ToolApprovalResumeFromContext(agBase)
	if resumeState == nil || !resumeState.Denied {
		t.Fatalf("resume state = %#v, want a denial", resumeState)
	}
	want := turn.ComposeDenyFeedback([]turn.PlanReviewResult{{Model: reviewed, Text: reviewText}}, "改成先写测试")
	if resumeState.DenyReason != want || !strings.Contains(resumeState.DenyReason, "<review model=") {
		t.Fatalf("model-facing deny reason = %q, want the composed review and feedback", resumeState.DenyReason)
	}
	if resumeState.DenyFeedback != "改成先写测试" {
		t.Fatalf("deny feedback = %q, want the user's words alone", resumeState.DenyFeedback)
	}

	// The collision the marker invites: the user literally types the plumbing
	// string as their deny feedback. The row carries no delivery stamp, so the
	// card says their words — not the delivered-review line.
	markerSession, markerActions, markerAction := newPlanReviewSession(t, &stubReviewer{})
	if _, err := markerActions.Deny(ctx, markerAction, turn.PlanReviewDeliveredReason); err != nil {
		t.Fatalf("deny with the marker string: %v", err)
	}
	markerP := &chatApprovalResume{
		ActionID: markerAction, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	markerCards := make(chan Message, 4)
	markerSession.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			markerCards <- m.Msg
		}
	})
	t.Cleanup(markerSession.stopUINotificationDispatcher)
	markerSession.notifyToolApprovalDenied(markerP, markerAction)
	select {
	case got := <-markerCards:
		if got.Content != turn.PlanReviewDeliveredReason {
			t.Fatalf("typed-marker card = %q, want the user's typed words", got.Content)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the typed-marker denied card")
	}
}

// The parked refusal's card message carries the user's words on its meta —
// the same field the runtime's own denied step records and the in-place
// answer's card already carries — so the live card, a reload and the web all
// draw the refusal's sentence from one place (plan 154).
func TestDeniedApprovalCardMetaCarriesTheUsersWords(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})
	if _, err := actions.Deny(ctx, actionID, "改成移到 trash/"); err != nil {
		t.Fatalf("deny: %v", err)
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	p := &chatApprovalResume{
		ActionID: actionID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}
	toolCards := make(chan Message, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok && m.Msg.Kind == MsgKindTool {
			toolCards <- m.Msg
		}
	})
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.notifyToolApprovalDenied(p, actionID)
	select {
	case got := <-toolCards:
		if got.ToolMeta.DenyFeedback != act.Error {
			t.Fatalf("denied card meta words = %q, want the action's own %q", got.ToolMeta.DenyFeedback, act.Error)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the denied card")
	}
}

// An approval retry that converges on the already-committed decision is still
// an approval: the in-flight review the first response should have stopped
// must not outlive it just because the retry took the idempotent path.
func TestIdempotentApproveStillCancelsInFlightReview(t *testing.T) {
	ctx := context.Background()
	cs, actions, actionID := newPlanReviewSession(t, &stubReviewer{})
	// The decision is already committed: the surface call below is the retry
	// a dropped continuation dispatch recovers through.
	if _, err := actions.Approve(ctx, actionID, "approved"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	cancelled := make(chan struct{})
	reviewCancel := cs.trackPlanReviewCancel("session-1", actionID, func() { close(cancelled) })
	t.Cleanup(func() { cs.forgetPlanReviewCancel("session-1", reviewCancel) })
	// Retire the parked run's wait row so the retry's resume dispatch exits on
	// its first lookup instead of spawning a background resume that would
	// race this test's temp dir cleanup.
	fenceRunID, _, findErr := cs.runSvc().FindRunByAction(ctx, actionID)
	if findErr != nil || fenceRunID == "" {
		t.Fatalf("FindRunByAction: runID=%q err=%v", fenceRunID, findErr)
	}
	if err := cs.runSvc().ClearWait(ctx, fenceRunID); err != nil {
		t.Fatalf("ClearWait: %v", err)
	}

	if err := cs.completeSurfaceToolApprovalDecision(ctx, actionID, turn.ToolApprovalDecision{Approved: true}); err != nil {
		t.Fatalf("approve retry error: %v", err)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("an approved retry must still stop the review running against the plan")
	}
	act, err := actions.Get(ctx, actionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if act.Status != state.ActionApproved {
		t.Fatalf("action status = %s, want the committed approval kept", act.Status)
	}
}

func TestPlanReviewOptionsDedupeAndMarkTheCurrentModel(t *testing.T) {
	cfg := planReviewConfig(
		appcfg.AgentLLMProviderConfig{Provider: "anthropic", Model: "claude-sonnet-4"},
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"},
		appcfg.AgentLLMProviderConfig{Provider: "anthropic", Model: "claude-sonnet-4"},
	)
	cs := sessionEnv{Runner: &run.Runner{Deps: (&run.Deps{}).WithConfig(cfg)}}.session()

	options := planReviewOptionsFor(cs)
	if len(options) != 2 {
		t.Fatalf("options=%#v, want the duplicate entry collapsed", options)
	}
	if !options[0].Current || options[0].Model != "claude-sonnet-4" {
		t.Fatalf("first option must be the model the session runs on: %#v", options[0])
	}
	if options[1].Current || options[1].Model != "gpt-4o" {
		t.Fatalf("second option = %#v", options[1])
	}
}

func TestPlanReviewOptionsAreOnlyOfferedForExitPlanApprovals(t *testing.T) {
	cfg := planReviewConfig(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"})
	cs := sessionEnv{Runner: &run.Runner{Deps: (&run.Deps{}).WithConfig(cfg)}}.session()
	if len(planReviewOptionsFor(cs)) == 0 {
		t.Fatal("a configured session must offer at least one reviewer")
	}
	if len(planReviewOptionsFor(&ChatSession{cards: testStepCards})) != 0 {
		t.Fatal("a session with no configured model must offer no reviewer")
	}
}

// Plan review is the user's own request, so it is offered whatever
// agents.defaults.enable_subagent says: on, off, or unset.
func TestPlanReviewIsOfferedRegardlessOfSubagentSwitch(t *testing.T) {
	base := planReviewConfig(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"})
	on, off := true, false
	for name, sw := range map[string]*bool{"enabled": &on, "disabled": &off, "unset": nil} {
		cfg := *base
		cfg.Agents.Defaults.EnableSubagent = sw
		if got := planReviewOptionsFor(sessionEnv{Runner: &run.Runner{Deps: (&run.Deps{}).WithConfig(&cfg)}}.session()); len(got) == 0 {
			t.Fatalf("enable_subagent %s: a configured model must be offered as reviewer", name)
		}
	}
}

// planReviewOptionsFor reads the review models the shared layer offers this
// session's configuration — the same inputs the gate's ReviewModels injection
// passes, gathered for the tests that used to call the surface's own method.
func planReviewOptionsFor(cs *ChatSession) []turn.PlanReviewModelOption {
	provider, model := run.PrimaryModel(cs.runner())
	// No row id: these tests read the offer list by provider/model, the way a
	// selection recorded before row ids existed does.
	return turn.PlanReviewModelOptions(modelConfigFromChatSession(cs), chatSessionActiveAgentName(cs), "", provider, model)
}

func TestPlanReviewRunsAsAPlanReviewerSubagentOnTheChosenModel(t *testing.T) {
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "Verdict: rework. internal/x.go:12 says otherwise.", nil },
	}}
	cs, _ := newReviewRunSession(t, executor)
	model := turn.Model{Provider: "anthropic", Model: "claude-sonnet-4"}
	reviewer, err := cs.planReviewerFor(model)
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	var flowEvents []event.RunEvent
	if err := runSharedReview(t, cs, model, "", reviewer, &flowEvents); err != nil {
		t.Fatalf("Review error: %v", err)
	}
	if len(flowEvents) != 2 {
		t.Fatalf("the flow must publish a started/reviewed pair, got %#v", flowEvents)
	}
	var reviewed event.PlanReviewedPayload
	if json.Unmarshal(flowEvents[1].Payload, &reviewed) != nil || !strings.Contains(reviewed.Text, "Verdict: rework") {
		t.Fatalf("review text = %q", reviewed.Text)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("subagent calls=%d want 1", len(executor.calls))
	}
	call := executor.calls[0]

	if call.subagentType != run.PlanReviewSubagentType ||
		tool.SubagentTypeFromContext(call.ctx) != run.PlanReviewSubagentType {
		t.Fatalf("review must run as the plan-reviewer subtype: param=%q ctx=%q",
			call.subagentType, tool.SubagentTypeFromContext(call.ctx))
	}
	// The reviewer keeps its own transcript: appending its investigation to the
	// user's session would both pollute the conversation and disturb the prompt
	// prefix the next turn is cached on.
	if call.workerSessionID == "" || call.workerSessionID == call.sessionID {
		t.Fatalf("reviewer must get its own worker session: worker=%q session=%q",
			call.workerSessionID, call.sessionID)
	}
	// It is dispatched under the conversation's session, like a subagent spawned
	// mid-turn, which is what links it to this conversation and keeps it in the
	// parent's prompt-cache bucket rather than opening one of its own.
	if call.sessionID != "session-1" {
		t.Fatalf("review dispatched under session %q, want the conversation's", call.sessionID)
	}
	if key := llm.PromptCacheKeyFromContext(call.ctx); key != "session-1" {
		t.Fatalf("prompt cache key = %q, want the parent bucket every subagent shares", key)
	}
	// Roster identity: the run is tagged with the key the roster row and the
	// per-agent view are built from.
	if strings.TrimSpace(tool.HookAgentIDFromContext(call.ctx)) == "" {
		t.Fatal("review run must carry a roster key or it cannot open an agent view")
	}
	if root := tool.ProjectRootFromContext(call.ctx); strings.TrimSpace(root) == "" {
		t.Fatal("reviewer must be pointed at the project root or it cannot read the code")
	}
	if !strings.Contains(call.task, "1. Ship it.") {
		t.Fatalf("review task missing the plan:\n%s", call.task)
	}
	if strings.Contains(call.task, "<request") {
		t.Fatalf("the review task carries the plan alone, not the conversation's request:\n%s", call.task)
	}
	if !strings.Contains(call.task, "Investigate the project sources this plan touches") {
		t.Fatalf("review task must order investigation before judgement:\n%s", call.task)
	}
}

func TestPlanReviewRefusesAModelTheSessionHasNotConfigured(t *testing.T) {
	executor := &fakeSubagentExecutor{}
	cs, _ := newReviewRunSession(t, executor)
	model := turn.Model{Provider: "openai", Model: "o3"}
	reviewer, err := cs.planReviewerFor(model)
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}

	err = runSharedReview(t, cs, model, "", reviewer, nil)
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("err = %v, want a refusal for an unconfigured model", err)
	}
	if len(executor.calls) != 0 {
		t.Fatal("no run should start for a model that cannot be built")
	}
}

func TestPlanReviewToolApprovalIsShownAndTheRunResumes(t *testing.T) {
	ctx := context.Background()
	pendingActionID := ""
	executor := &fakeSubagentExecutor{}
	cs, actions := newReviewRunSession(t, executor)

	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "rg exit_plan_mode"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	pendingActionID = act.ID
	executor.replies = []func(context.Context) (string, error){
		func(context.Context) (string, error) {
			return "", &tool.RequiresActionError{
				ActionID: pendingActionID, ActionKind: "shell", ToolName: "shell", RunID: "review-run-1",
				ToolInput:       map[string]any{"command": "rg exit_plan_mode"},
				SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{ID: "call-1"})},
			}
		},
		func(context.Context) (string, error) { return "Verdict: approve with changes.", nil },
	}
	sink := &scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}}
	cs.SetToolApprovalSink(sink)

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	var flowEvents []event.RunEvent
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, &flowEvents); err != nil {
		t.Fatalf("Review error: %v", err)
	}
	var reviewed event.PlanReviewedPayload
	if json.Unmarshal(flowEvents[len(flowEvents)-1].Payload, &reviewed) != nil || !strings.Contains(reviewed.Text, "approve with changes") {
		t.Fatalf("review text = %q", reviewed.Text)
	}

	// The reviewer's tool request reached the user rather than being refused.
	if len(sink.requests) != 1 {
		t.Fatalf("approval prompts=%d want 1", len(sink.requests))
	}
	if got := sink.requests[0]; got.ToolName != "shell" || got.ActionID != pendingActionID ||
		got.SubagentType != run.PlanReviewSubagentType || !strings.Contains(got.ToolInputJSON, "rg exit_plan_mode") {
		t.Fatalf("approval request = %#v", got)
	}

	// The action was resolved and the same run continued with the approval.
	stored, err := actions.Get(ctx, pendingActionID)
	if err != nil {
		t.Fatalf("Get action: %v", err)
	}
	if stored.Status != state.ActionApproved {
		t.Fatalf("action status = %s want approved", stored.Status)
	}
	if len(executor.calls) != 2 {
		t.Fatalf("subagent calls=%d want the run resumed", len(executor.calls))
	}
	resumed := executor.calls[1]
	if resumed.superviseRunID != "review-run-1" {
		t.Fatalf("resume must continue the same run, got %q", resumed.superviseRunID)
	}
	if tool.ApprovedActionIDFromContext(resumed.ctx) != pendingActionID {
		t.Fatal("resumed run must carry the approved action id")
	}
	state := tool.ToolApprovalResumeFromContext(resumed.ctx)
	if state == nil || state.Denied || len(state.Session) == 0 {
		t.Fatalf("resume state = %#v", state)
	}
}

func TestPlanReviewDeniedToolResumesWithTheDenial(t *testing.T) {
	ctx := context.Background()
	executor := &fakeSubagentExecutor{}
	cs, actions := newReviewRunSession(t, executor)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "curl example.com"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	executor.replies = []func(context.Context) (string, error){
		func(context.Context) (string, error) {
			return "", &tool.RequiresActionError{
				ActionID: act.ID, ActionKind: "shell", ToolName: "shell", RunID: "review-run-2",
				ToolInput:       map[string]any{"command": "curl example.com"},
				SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{ID: "call-1"})},
			}
		},
		func(context.Context) (string, error) {
			return "Verdict: approve. Could not check the network claim.", nil
		},
	}
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{
		{Denied: true, DenyReason: "no network during review"},
	}})

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil); err != nil {
		t.Fatalf("a denied tool must not fail the review: %v", err)
	}
	state := tool.ToolApprovalResumeFromContext(executor.calls[1].ctx)
	if state == nil || !state.Denied || state.DenyReason != "no network during review" {
		t.Fatalf("resume state = %#v, want the denial and its reason", state)
	}
}

func TestPlanReviewStopsWhenTheUserCancelsATooLApproval(t *testing.T) {
	ctx := context.Background()
	executor := &fakeSubagentExecutor{}
	cs, actions := newReviewRunSession(t, executor)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "rg foo"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	executor.replies = []func(context.Context) (string, error){
		func(context.Context) (string, error) {
			return "", &tool.RequiresActionError{
				ActionID: act.ID, ActionKind: "shell", ToolName: "shell", RunID: "review-run-3",
				ToolInput: map[string]any{"command": "rg foo"},
			}
		},
	}
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Cancelled: true}}})

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	err = runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil)
	// The reviewer's gate carries no agent id, so a cancel answers it as the
	// refusal without words (plan 127): the review still stops, its run is
	// never resumed, and the error names the refusal.
	if !errors.Is(err, tool.ErrApprovalRejectedStop) {
		t.Fatalf("err = %v, want the refusal-without-words stop", err)
	}
	if len(executor.calls) != 1 {
		t.Fatal("a cancelled approval must not resume the review run")
	}
}

func TestPlanReviewPropagatesRunFailure(t *testing.T) {
	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "", errors.New("upstream 429") },
	}}
	cs, _ := newReviewRunSession(t, executor)
	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil); err == nil ||
		!strings.Contains(err.Error(), "upstream 429") {
		t.Fatalf("err = %v", err)
	}
}

// The runner records a wait row for every approval it raises, including the
// reviewer's. This loop owns the live resume while retaining the durable row
// for process-restart recovery.
func TestPlanReviewFencesItsRunWaitSoNothingElseResumesIt(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "plan-reviewer:session-1:agent", "plan-reviewer:session-1:agent"); err != nil {
		t.Fatal(err)
	}
	reviewRun, err := runs.CreateRun(ctx, "plan-reviewer:session-1:agent", "review the plan")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "rg foo"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, reviewRun.ID, state.Wait{
		RunID: reviewRun.ID, ActionID: act.ID, ToolName: "shell", ToolInputJSON: `{"command":"rg foo"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction: %v", err)
	}

	executor := &fakeSubagentExecutor{replies: []func(context.Context) (string, error){
		func(context.Context) (string, error) {
			return "", &tool.RequiresActionError{
				ActionID: act.ID, ActionKind: "shell", ToolName: "shell", RunID: reviewRun.ID,
				ToolInput: map[string]any{"command": "rg foo"},
			}
		},
		func(context.Context) (string, error) { return "Verdict: approve.", nil },
	}}
	cfg := planReviewConfig(
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "key", BaseURL: "https://example.invalid"},
	)
	cs := sessionEnv{
		Home: home, ActionSvc: actions, RunSvc: runs,
		Runner: &run.Runner{Deps: (&run.Deps{Home: home, ProjectRoot: home}).WithConfig(cfg), SubagentExecutor: executor},
	}.session()
	cs.setPendingApproval(&chatApprovalResume{ActionID: "plan-action", SessionID: "session-1"})
	cs.SetToolApprovalSink(&scriptedApprovalSink{decisions: []turn.ToolApprovalDecision{{Approved: true}}})
	// The shared flow reads the plan from the session's own plan file.
	seedOwnedPlan(t, cs, "session-1", "# Plan\n\n1. Ship it.")

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil); err != nil {
		t.Fatalf("Review error: %v", err)
	}
	if len(executor.calls) != 2 {
		t.Fatalf("subagent calls=%d want exactly one resume", len(executor.calls))
	}
	// The wait row is retained and fenced to this live session.
	runID, wait, ferr := runs.FindRunByAction(ctx, act.ID)
	if ferr != nil || strings.TrimSpace(runID) != reviewRun.ID || wait == nil || wait.ResumeOwner != cs.approvalResumeOwner() {
		t.Fatalf("review run durable fence missing: run=%q wait=%#v err=%v", runID, wait, ferr)
	}
	// The plan's own approval is untouched by the reviewer's. The slot is
	// per conversation now, so the question is asked of the conversation the
	// plan approval belongs to (plan 469).
	if p := cs.pendingApprovalFor("session-1"); p == nil || p.ActionID != "plan-action" {
		t.Fatalf("pending plan approval = %#v", p)
	}
}

// The in-memory approval path fences the wait row before it resumes. When the
// in-memory controller claim then fails, that fence must be relinquished: the
// pending record is already consumed, so a retained same-owner lease makes the
// user's next attempt and the recovery scanner both decline the resolved
// approval for the rest of the lease window.
func TestFailedApprovalResumeReleasesTheDurableFenceItTook(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	rn, err := runs.CreateRun(ctx, "session-1", "rg foo")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "rg foo"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, rn.ID, state.Wait{
		RunID: rn.ID, ActionID: act.ID, ToolName: "shell", ToolInputJSON: `{"command":"rg foo"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	cs.setPendingApproval(&chatApprovalResume{ActionID: act.ID, RunID: rn.ID, SessionID: "session-1"})
	// A tracked run is Running rather than Waiting, so ClaimResume declines it.
	cs.tuiController().Track(rn.ID, "session-1", func() {})

	// The approval decision reaches the resume inside the foreground-locked
	// dispatch context, which is the held-lock path that reports the failed
	// claim synchronously (plan 522 A2).
	if err := cs.withForegroundExecution(context.Background(), "session-1", func(ctx context.Context) error {
		if cs.resumeAfterApproval(ctx, act.ID) {
			t.Fatalf("resumeAfterApproval must report failure while the controller refuses the claim")
		}
		return nil
	}); err != nil {
		t.Fatalf("withForegroundExecution: %v", err)
	}
	_, wait, ferr := runs.FindRunByAction(ctx, act.ID)
	if ferr != nil || wait == nil {
		t.Fatalf("FindRunByAction: wait=%#v err=%v", wait, ferr)
	}
	if owner := strings.TrimSpace(wait.ResumeOwner); owner != "" {
		t.Fatalf("durable fence still owned by %q after the resume failed", owner)
	}
	if claimed, err := runs.ClaimWaitResume(ctx, rn.ID, act.ID, cs.approvalResumeOwner()); err != nil || !claimed {
		t.Fatalf("recovery claim after the failed resume: claimed=%v err=%v", claimed, err)
	}
}

// The reviewer must be a first-class subagent in the UI: it announces itself
// with the same spawn/end notifications the agent roster is built from, and it
// registers a live handle so the roster's "x" stops it like any other subagent.
func TestPlanReviewShowsInTheAgentRosterAndCanBeStoppedFromIt(t *testing.T) {
	executor := &fakeSubagentExecutor{}
	cs, _ := newReviewRunSession(t, executor)

	var notes []any
	cs.runner().Events = event.SinkFunc(func(_ context.Context, evt event.RunEvent) error {
		switch evt.Type {
		case event.RunEventSubagentSpawned:
			var p event.SubagentSpawnedPayload
			if json.Unmarshal(evt.Payload, &p) == nil {
				notes = append(notes, SubagentSpawnedMsg{AgentID: p.AgentID, AgentType: p.AgentType, TaskID: p.TaskID, Task: p.Task, Timestamp: evt.CreatedAt})
			}
		case event.RunEventSubagentEnded:
			var p event.SubagentEndedPayload
			if json.Unmarshal(evt.Payload, &p) == nil {
				notes = append(notes, SubagentEndedMsg{AgentID: p.AgentID, AgentType: p.AgentType, TaskID: p.TaskID, Status: p.Status, Error: p.Error, Timestamp: evt.CreatedAt})
			}
		}
		return nil
	})

	var spawned SubagentSpawnedMsg
	stopped := false
	executor.replies = []func(context.Context) (string, error){
		func(ctx context.Context) (string, error) {
			for _, msg := range notes {
				if m, ok := msg.(SubagentSpawnedMsg); ok {
					spawned = m
				}
			}
			// This is exactly what pressing "x" on the roster row does.
			stopped = cs.CancelSubagent(SubagentControlQuery{AgentID: spawned.AgentID})
			<-ctx.Done()
			return "", ctx.Err()
		},
	}

	reviewer, err := cs.planReviewerFor(turn.Model{Provider: "openai", Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("planReviewerFor: %v", err)
	}
	if err := runSharedReview(t, cs, turn.Model{Provider: "openai", Model: "gpt-4o"}, "", reviewer, nil); err == nil {
		t.Fatal("a stopped review must report that it did not finish")
	}

	if strings.TrimSpace(spawned.AgentID) == "" || spawned.AgentID != spawned.TaskID {
		t.Fatalf("spawn notification = %#v, want a roster key matching the task id", spawned)
	}
	if spawned.AgentType != run.PlanReviewSubagentType {
		t.Fatalf("roster label = %q, want %q", spawned.AgentType, run.PlanReviewSubagentType)
	}
	if !stopped {
		t.Fatal("the roster must be able to stop the review; no live registry handle was found")
	}

	var ended SubagentEndedMsg
	for _, msg := range notes {
		if m, ok := msg.(SubagentEndedMsg); ok {
			ended = m
		}
	}
	if ended.AgentID != spawned.AgentID {
		t.Fatalf("end notification = %#v, want the row %q removed", ended, spawned.AgentID)
	}
	if !strings.EqualFold(strings.TrimSpace(ended.Status), "cancelled") {
		t.Fatalf("end status = %q, want cancelled", ended.Status)
	}
	// The run is tagged with the roster key, which is what routes its assistant
	// text, reasoning and tool frames into that agent's own view.
	if key := tool.HookAgentIDFromContext(executor.calls[0].ctx); key != spawned.AgentID {
		t.Fatalf("run roster key = %q, want %q", key, spawned.AgentID)
	}
}
