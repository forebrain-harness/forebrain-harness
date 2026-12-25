#!/usr/bin/env python3
"""An OpenAI-compatible provider that lets you park a turn wherever you want it.

Driving forebrain's TUI means controlling *when* the model answers, because most
interactive behaviour is defined relative to the first output-bearing event:
before it, Esc withdraws the submission; after it, Esc is ordinary
cancellation. A real provider answers too fast and too unpredictably to sit in
either state on purpose.

Modes:
  hang    accept the request and never answer - holds the pre-response window
          open indefinitely.
  stream  send exactly one content delta, then hang - crosses the response
          boundary and stops, leaving the turn in flight.
  streamapprove
          the turn's first request sends the body text "checking", then a
          require_escalated shell call (echo approved-run) with its arguments
          complete, then one "tick N" body delta per second for six seconds,
          then the finish frame - so the approval gate is raised while the
          response is still streaming, which is what plan 127's in-place
          answering shows on screen. A request carrying the tool result
          answers "after approval".
  reply   send one delta and finish normally.
  drip    send the answer one word at a time with a pause between each, then
          finish. This is the ONLY mode that can verify streaming rendering: a
          single delta cannot distinguish "painted as it arrives" from "held
          until some flush boundary", because both look identical when there is
          only one. Watch the screen grow between captures.
  shell
          answer the first request with a shell call running the answer text.
          Pass a JSON object instead of a bare command to set the other shell
          arguments, e.g. sandbox_permissions, which is what raises the
          approval overlay for an ordinary command.
  toolcall
          answer the first request with an enter_plan_mode call and the second
          with an exit_plan_mode call, then reply in plain text. Both calls are
          approval gates, so this is the mode that puts a real approval overlay
          on screen and leaves a real action row behind when it is answered.
  ask     answer the first request with a two-question user_interaction call,
          then reply in plain text. This is the mode that puts the real question
          form on screen - tab bar, options and the editable Other row - which
          is the only way to see where its caret actually is.
  goal    drive a /goal run: every request from the goal evaluator (it is the
          one whose system prompt asks to judge an objective) is answered with
          the next verdict from the answer text - a JSON array such as
          '["continue","continue","done"]', default exactly that - and every
          other request drips a short "round N" answer, so each continuation
          round is visible on screen.
  limit   refuse every request with a 429 "usage limit reached" until the
          window closes (FAKE_LIMIT_SECONDS after the first request, default
          20), then reply normally. The body carries resets_in_seconds and no
          Retry-After header, so the SDK's own short retry cannot sit out the
          wait: this is the mode that drives auto-continue for real.
  tool    answer the first request with whatever tool call the answer text
          names: a JSON object {"name": ..., "arguments": {...}}, or an array of
          them to script one call per turn. Use it to put a card that only one
          tool produces on screen - a memories_search result, say - without
          teaching the harness about that tool. FAKE_REPLY_DELAY=<seconds> holds
          the plain-text replies that follow the script, which is how to keep a
          queued steer in flight.
  subagent-continue
          drive "a subagent runs, finishes, and the primary continues it".
          The subagent is recognised by its system prompt (plan or explore) and
          answered by the round its last user message asks for: the first round
          answers with the round-one report, a follow-up carrying
          CONTINUE-THE-TASK with the round-two report. The conversation's first
          request dispatches subagent_run on FAKE_SUBAGENT_TYPE (default plan);
          the request carrying its result continues it with subagent_continue
          on the same task_id; the request carrying that result ends the turn,
          saying whether the continuation round actually returned ROUND2.
          Needs ENABLE_SUBAGENT=1.
  subagent-limit
          drive "a subagent hits the usage limit" and what each kind of
          dispatch does about it, told apart by request content. The
          conversation's first request dispatches a general-purpose probe; the
          subagent's own request (recognised by its system prompt) is refused
          with the "limit" 429 for FAKE_LIMIT_SECONDS (default 20) seconds
          after its first request and then answers with the answer text. The
          conversation's later requests answer with a fixed line.
          The default dispatch is subagent_run, which the primary agent waits
          on: it receives the failure account (task_id, ran_for, reason) and
          continues the subagent itself, so no automatic continuation runs - the
          primary's next request is what reaches the subagent again.
          FAKE_SUBAGENT_DISPATCH=send dispatches it with subagent_send instead:
          nobody waits on that subagent, so it is it that arms its own
          automatic continuation, and the answer text is that continuation
          running.
  subagent-steer
          drive the "a steer queued in a subagent's view is taken at its tool
          boundary while the subagent keeps running" scenario. The
          conversation's first request dispatches the general-purpose probe;
          the subagent's first request answers with a shell call running the
          answer text (default "sleep 8", inside the shell tool's 10s timeout), and any later subagent request -
          the one carrying the tool result and the steer - sends one delta and
          then hangs. That delta is what commits the steer's delivery, and the
          hang keeps the execution running, so no execution-end repaint can
          hide a preview that failed to drop the delivered steer.
  subagent-ask
          drive "a subagent asks the user a question and the run must not die".
          The conversation's first request dispatches a general-purpose probe
          (subagent_run); the subagent's own request is answered with a
          user_interaction call whose first option label runs far past the old
          5-word cap and which carries five options, past the old 4-option
          cap — the real overlay must appear in the subagent's view instead of
          a "missing ask form payload" failure. Answering it (Enter) resumes
          the subagent, which finishes with the fixed line "answer received,
          subagent done" — the answer-text argument is unused in this mode;
          the conversation's later requests answer "primary done".
          Needs ENABLE_SUBAGENT=1.
  subagent-background
          drive "a background subagent outlives the turn that dispatched
          it, and the agent roster's x stops it". The conversation's first
          request dispatches the general-purpose probe with subagent_send,
          which nobody waits on, and its later requests answer "primary
          done", so the primary turn ends while the subagent still runs. The
          subagent's own request sends one delta and then hangs: its roster
          row stays, reading "running", until the roster's x cancels the
          execution - which closes the connection under this handler.
          Needs ENABLE_SUBAGENT=1.
  overflow-usage
          drive "a context overflow with usage, and the window the engine
          learns from it moving the compaction trigger" (plan 283 F3). Every
          reply reports usage counted from the request body itself (chars/4,
          the same arithmetic on both sides), so the conversation's measured
          occupancy grows with what is actually on the wire; the FIRST request
          whose prompt estimate exceeds FAKE_OVERFLOW_WINDOW (default 30000)
          is refused with the 400 context_length_exceeded the engine's
          overflow recovery matches, and every request after it answers
          normally, so the post-compaction retry succeeds. Compaction summary
          and memory requests answer small regardless of size: the engine must
          be able to shrink the conversation below the window it just learned.
          The default answer text is a ~16k-token filler, so a few turns grow
          the context past the window. Watch provider.log for the OVERFLOW
          line and the screen for the compact card.
  gemini
          answer generateContent requests the way the Gemini wire format
          shapes them: the turn's first request streams two text parts, a
          shell functionCall and the finish event over SSE; a request with
          the tool result answers "gemini done"; background passes get "ok";
          the non-streaming :generateContent path gets the same content as
          one JSON body. Needs FAKE_PROVIDER_KIND=opencode-gemini so the
          session's provider speaks this protocol. FAKE_GEMINI_SLOW=1 holds
          the stream 2s after the first text part, which is how a screen
          taken inside the window shows text arriving before the tool card.

Every request is logged to stderr, which is the only reliable way to know the
request actually went out: forebrain buffers assistant deltas in the reducer and
paints nothing until the run ends, so the screen looks identical before and
after the model has started answering.
"""

import http.server
import itertools
import json
import os
import socket
import socketserver
import sys
import time

MODE = sys.argv[1] if len(sys.argv) > 1 else "hang"
PORT = int(sys.argv[2]) if len(sys.argv) > 2 else 8731
TEXT = sys.argv[3] if len(sys.argv) > 3 else "FAKE_ANSWER"
DRIP_DELAY = float(sys.argv[4]) if len(sys.argv) > 4 else 0.6

# FAKE_REPLY_DELAY holds every plain-text reply of a scripted mode for that many
# seconds before its first byte. A queued steer rides on the request that
# follows a scripted tool call, so this is what keeps the window between the
# steer leaving the queue and the model's first output open long enough to act
# in it.
REPLY_DELAY = float(os.environ.get("FAKE_REPLY_DELAY") or 0)

# FAKE_TOOL_ONLY=1 sends a scripted mode's tool call with no text beside it —
# the shape GLM answers most tool-loop steps with. Without it the call carries
# a "calling <name>" body, which starts the response on its own.
TOOL_ONLY = os.environ.get("FAKE_TOOL_ONLY") == "1"

# FAKE_TOOL_USAGE=<prompt>[:<completion>] makes a scripted mode's tool-call
# response report a measured usage — the number the engine writes onto the rows
# it appends when the response ends, which is what the gauge and the compaction
# threshold read. Unset (the default) emits no usage on that frame, so the
# scripted modes behave byte for byte as they did. The text answer a scripted
# mode gives once its script is spent still carries no usage, which is the
# shape that leaves the measurement on the tool row.
def _tool_usage():
    raw = os.environ.get("FAKE_TOOL_USAGE") or ""
    if not raw:
        return None
    parts = raw.split(":")
    try:
        prompt = int(parts[0])
        completion = int(parts[1]) if len(parts) > 1 else 0
    except ValueError:
        return None
    return {
        "prompt_tokens": prompt,
        "completion_tokens": completion,
        "total_tokens": prompt + completion,
    }
TOOL_USAGE = _tool_usage()

# The tool calls a scripted mode hands out, in order. Each request past the end
# of its list is answered in plain text, so a cancelled gate leaves the run
# stopped rather than looping.
ASK_ARGUMENTS = """{"questions": [{"header": "轮询方案", "question": "若选择「请求内同步轮询」：单个安装/卸载请求最多等待多久？", "multiSelect": false, "options": [{"label": "60 秒", "description": "轮询间隔 2 秒，最多 60 秒。兼顾安装耗时与网关等待", "recommended": true}, {"label": "15 秒", "description": "轮询间隔 1 秒，最多 15 秒。请求快，但较慢的安装会超时"}, {"label": "180 秒", "description": "轮询间隔 3 秒，最多 180 秒。等待充分，但请求长时间占用连接"}]}, {"header": "等待上限", "question": "安装失败时如何回报给调用方？", "multiSelect": true, "options": [{"label": "原始报错", "description": "把底层工具的报错原文透传出去"}, {"label": "结构化错误", "description": "带错误码与阶段信息"}]}]}"""

def _shell_calls(text):
    """The shell calls the "shell" mode hands out, in order.

    A bare command is the common case. A JSON object sets the other shell
    arguments too - sandbox_permissions is the one that raises the approval
    overlay for an ordinary command - and a JSON array scripts one call per
    turn, which is how a remembered approval is shown to cover the next
    command as well as the one it was granted for.
    """
    text = text.lstrip()
    if text.startswith("["):
        return json.loads(text)
    if text.startswith("{"):
        return [json.loads(text)]
    return [{"command": text}]


SHELL_CALLS = _shell_calls(TEXT)


def _scripted_tool_calls(text):
    """The (name, arguments) pairs the "tool" mode hands out, in order.

    The answer text is a JSON object naming one call, or an array of them.
    `arguments` may be given as an object, which is encoded here, or already as
    the JSON string the wire format carries.
    """
    text = text.strip()
    if not text.startswith(("{", "[")):
        return []
    calls = json.loads(text)
    if isinstance(calls, dict):
        calls = [calls]
    pairs = []
    for call in calls:
        arguments = call.get("arguments", {})
        if not isinstance(arguments, str):
            arguments = json.dumps(arguments)
        pairs.append((call["name"], arguments))
    return pairs

TOOL_SCRIPTS = {
    "toolcall": [
        ("enter_plan_mode", '{"reason":"drive the approval overlay"}'),
        ("exit_plan_mode", "{}"),
    ],
    "ask": [("user_interaction", ASK_ARGUMENTS)],
    # The command is whatever was passed as the answer text, so one mode drives
    # every shape of shell approval the overlay has to word differently.
    "shell": [("shell", json.dumps(call)) for call in SHELL_CALLS],
    "tool": _scripted_tool_calls(TEXT) if MODE == "tool" else [],
}

# The "multishell" mode answers its first TURN request with three shell calls
# in one reply, so the run has a batch to execute: the first call sleeps, and a
# steer queued while it runs takes the turn at the next call boundary, leaving
# the two behind it unstarted.
MULTISHELL_COMMANDS = ["sleep 3; echo one", "echo two", "echo three"]
MULTISHELL_REPLY = "steer received"
# The "stopcut" mode reproduces the shape of an upstream fault: the SSE stream
# ends mid-sentence and still reports finish_reason "stop", so an answer that
# was cut off looks finished. The first turn request answers STOPCUT_FRAGMENT —
# a sentence left open inside a Chinese parenthesis AND inside a code span. A
# resuming round is recognised by the resume instruction in its last message
# (the marker is the same before and after that prompt's first sentence was
# made cause-neutral) and finishes the sentence; FAKE_STOPCUT_ALWAYS=1 keeps
# cutting every round instead, which is the exhaustion scenario: one request
# per round, 1 + llm.OutputLimitContinuations in total.
STOPCUT_FRAGMENT = "未评审范围：`sql/x.sql` 的 SQL 语义（那属于执"
STOPCUT_TAIL = "行阶段的事）。"
STOPCUT_RESUME_MARK = "Resume directly — no apology"
# The "streamtools" mode proves a tool call runs before its response ends: the
# first call touches $FAKE_MARKER, the provider waits for the file to appear
# before it sends the second call, and swaps that call for "echo MARKER
# MISSING" if the wait times out — only an executor that starts calls inside
# the stream can make the marker appear while the response is still open.
STREAMTOOLS_TURNS = itertools.count()
STREAMTOOLS_MARKER_WAIT = float(os.environ.get("FAKE_MARKER_WAIT") or 10)
# The turn counter is separate from the request counter on purpose: the
# background passes (the memory pipeline's own agents) share this provider, and
# a request counter would let one of them take the turn's scripted answer.
MULTISHELL_TURNS = itertools.count()
# The "plan-review" mode walks the flow a review delivered itself back to: the
# planner enters plan mode, submits a plan, the reviewer answers a verdict, the
# engine hands that review to the planner, and the planner resubmits — so the
# second approval is the one that has a review to answer (plan 382). The
# reviewer is told apart by its system prompt (pkg/agent's planReviewerOpening),
# never by request order: its request carries a tool table like the
# conversation's own, so it must be answered before any turn is counted.
PLAN_REVIEW_TURNS = itertools.count()
PLAN_REVIEWER_MARK = "You are reviewing a plan another agent wrote"
# The reviewer prompt's format contract asks for the verdict on the first line,
# but real reviewers sometimes open with a preamble instead (plan 399). The
# fixture does too, so the approval panel's verdict-line scan is what the
# plan-review scenario exercises; the verdict and body stay as plan 382 wrote
# them.
PLAN_REVIEW_VERDICT = (
    "The revision checks out against the sources; my one arithmetic doubt from "
    "the first pass is resolved by the full suite run.\n\n"
    "Verdict: approve with changes — the step order is sound; one verification "
    "command needs its expected output pinned.\n\n"
    "## Problems\n1. The step that runs the suite does not say what it expects.\n"
)
PLAN_REVIEW_DONE = "done"
# The memory pipeline's phase-one extraction parses its answer as JSON with
# exactly these three fields, so a background answer carries that shape.
MEMORY_STAGE1_OUTPUT = '{"raw_memory":"","rollout_summary":"","rollout_slug":null}'
# The memory pipeline's own passes run under their own system prompt (see
# pkg/memory/templates), which is what tells them apart from the
# conversation's turn.
MEMORY_AGENT_MARK = "Memory Writing Agent"
# The compaction's summary request closes with this instruction (see
# pkg/assembly's summaryReplyInstruction); it is what tells that request apart
# from the conversation's own turn, which carries the same tools.
COMPACTION_SUMMARY_MARK = "Reply with the summary itself as plain text. Do not call any tools."
TOOL_SCRIPT = TOOL_SCRIPTS.get(MODE, [])
REQUESTS = itertools.count()
# The turn counter is separate from the request counter on purpose: the
# background passes (the memory pipeline's own agents) share this provider, and
# a request counter would let one of them take the turn's scripted answer (the
# ask-mode race: a background unary request consumed the user_interaction call).
TOOL_SCRIPT_TURNS = itertools.count()
DUMPS = itertools.count(1)

LIMIT_SECONDS = float(os.environ.get("FAKE_LIMIT_SECONDS") or 20)
LIMIT_RESETS_AT = []

GOAL_VERDICTS = json.loads(TEXT) if MODE == "goal" and TEXT.strip().startswith("[") else ["continue", "continue", "done"]
GOAL_JUDGED = itertools.count()
GOAL_ROUNDS = itertools.count(1)


def _is_goal_evaluation(body):
    """Whether a request comes from the goal evaluator, by its system prompt."""
    try:
        messages = json.loads(body).get("messages") or []
    except Exception:
        return False
    for message in messages:
        content = message.get("content")
        if isinstance(content, list):
            content = " ".join(part.get("text", "") for part in content if isinstance(part, dict))
        if isinstance(content, str) and "check whether an autonomous coding agent" in content:
            return True
    return False


def _system_and_last_user(body):
    """The first system message and the last user message, as plain text.

    The subagent modes tell the main agent from a subagent by what the request
    says, not by when it arrives: an LLM client retries a dropped connection,
    and issuing answers by request order would put the retry's answer on the
    wrong conversation.
    """
    try:
        messages = json.loads(body).get("messages") or []
    except Exception:
        return "", ""
    system = ""
    last_user = ""
    for message in messages:
        content = message.get("content")
        if isinstance(content, list):
            content = " ".join(part.get("text", "") for part in content if isinstance(part, dict))
        if not isinstance(content, str):
            continue
        role = message.get("role")
        if role == "system" and system == "":
            system = content
        elif role == "user":
            last_user = content
    return system, last_user


# The general-purpose subagent's system prompt leads with this line (see
# pkg/agent/subagent_defs.go); a request carrying it is the subagent's, not the
# conversation's.
SUBAGENT_SYSTEM_MARK = "You are a general-purpose subagent"
# The main agent's first request dispatches exactly this probe.
SUBAGENT_NET_PROBE_ARGS = json.dumps({
    "title": "network probe",
    "task": "answer briefly",
    "subagent_type": "general-purpose",
})
SUBAGENT_LIMIT_RESETS_AT = []
SUBAGENT_LIMIT_MAIN = itertools.count()
SUBAGENT_STEER_MAIN = itertools.count()
SUBAGENT_ASK_MAIN = itertools.count()
SUBAGENT_BACKGROUND_MAIN = itertools.count()
# The "subagent-ask" mode's gate: the first option's label is far past the old
# 5-word cap and the question carries five options, past the old 4-option cap —
# the shapes the validator used to reject on the subagent's first attempt, and
# the ones the overlay must now render wrapped.
SUBAGENT_ASK_ARGUMENTS = json.dumps({
    "questions": [{
        "header": "实施方案",
        "question": "子代理在继续任务前需要你确认实施方案。",
        "multiSelect": False,
        "options": [
            {"label": "采用方案一并同步通知所有关联的下游服务负责人", "description": "先改核心链路，再广播变更"},
            {"label": "方案二：灰度发布", "description": "先放 5% 流量观察"},
            {"label": "方案三：只改配置不动代码", "description": "通过开关切换行为"},
            {"label": "方案四：回滚到上一个稳定版本", "description": "放弃本次变更"},
            {"label": "方案五：交给主代理自行裁量决定", "description": "不再询问，直接继续"},
        ],
    }],
})

# The "overflow-usage" mode's tunables: the model's true window, and the
# once-only latch so the post-compaction retry goes through. The filler reply
# is ~16k tokens by the same chars/4 arithmetic the prompt estimate uses.
OVERFLOW_WINDOW = int(os.environ.get("FAKE_OVERFLOW_WINDOW") or 30000)
OVERFLOWED = []
if MODE == "overflow-usage" and TEXT == "FAKE_ANSWER":
    TEXT = "x" * 64000


def _prompt_estimate(body):
    """The request's prompt size in the mode's own arithmetic: chars/4 of
    every message's text. Both the reported usage and the refusal threshold
    use it, so the conversation's numbers stay self-consistent."""
    try:
        messages = json.loads(body).get("messages") or []
    except Exception:
        return 0
    total = 0
    for message in messages:
        content = message.get("content")
        if isinstance(content, list):
            content = " ".join(part.get("text", "") for part in content if isinstance(part, dict))
        if isinstance(content, str):
            total += len(content)
    return total // 4


def _subagent_continue_tool_results(body):
    """Every tool-result message's text, in request order."""
    try:
        messages = json.loads(body).get("messages") or []
    except Exception:
        return []
    out = []
    for message in messages:
        if message.get("role") != "tool":
            continue
        content = message.get("content")
        if isinstance(content, list):
            content = " ".join(part.get("text", "") for part in content if isinstance(part, dict))
        out.append(content if isinstance(content, str) else "")
    return out


def _has_tool_result(body):
    """Whether the request already carries a tool result."""
    try:
        messages = json.loads(body).get("messages") or []
    except Exception:
        return False
    return any(message.get("role") == "tool" for message in messages)


def _request_system(body):
    """The request's system prompt, as plain text."""
    try:
        messages = json.loads(body).get("messages") or []
    except Exception:
        return ""
    for message in messages:
        content = message.get("content")
        if isinstance(content, list):
            content = " ".join(part.get("text", "") for part in content if isinstance(part, dict))
        if not isinstance(content, str):
            continue
        if message.get("role") == "system":
            return content
    return ""


def _request_last_text(body):
    """The last message's text, as plain text."""
    try:
        messages = json.loads(body).get("messages") or []
    except Exception:
        return ""
    for message in reversed(messages):
        content = message.get("content")
        if isinstance(content, list):
            content = " ".join(part.get("text", "") for part in content if isinstance(part, dict))
        if isinstance(content, str):
            return content
    return ""


def _request_tool_count(body):
    """How many tools the request carries."""
    try:
        tools = json.loads(body).get("tools") or []
    except Exception:
        return 0
    return len(tools)


def _request_is_unary(body):
    """Whether the request asks for a plain (non-streamed) answer."""
    try:
        return not json.loads(body).get("stream")
    except Exception:
        return False


def _is_memory_request(body):
    """Whether the request is one of the memory pipeline's own agents."""
    return MEMORY_AGENT_MARK in _request_system(body)


def _is_compaction_request(body):
    """Whether the request is a compaction's summary request.

    The summary request carries the conversation's own head and tools, so it
    looks like a turn; only the instruction it closes with tells them apart
    (pkg/assembly's summaryReplyInstruction, which every summary request
    ends on).
    """
    return COMPACTION_SUMMARY_MARK in _request_last_text(body)


def _is_turn_request(body):
    """Whether a request is the conversation's own turn.

    The provider serves the background passes on the same wire, and they
    arrive in whatever order they arrive in: the memory pipeline's stage-one
    extraction is a unary request with no tool table at all, its phase-two
    consolidation agent carries file tools under the memory agent's own
    system prompt, and a compaction's summary request carries the
    conversation's own tools. None of them is the turn, so none may take a
    turn's scripted answer. A turn request is the one that carries the
    agent's tool table under the agent's own system prompt.
    """
    if _is_memory_request(body) or _is_compaction_request(body):
        return False
    return _request_tool_count(body) > 0


# The "gemini" mode answers generateContent requests. A Gemini body carries
# contents/systemInstruction/tools[].functionDeclarations instead of the
# OpenAI messages/tools shape, so the turn/request helpers above each have a
# generateContent-shaped twin below.
def _gemini_system(body):
    """The systemInstruction text of a generateContent request."""
    try:
        parts = (json.loads(body).get("systemInstruction") or {}).get("parts") or []
    except Exception:
        return ""
    return " ".join(str(p.get("text", "")) for p in parts if isinstance(p, dict))


def _gemini_tool_count(body):
    """How many functionDeclarations the request carries."""
    try:
        tools = json.loads(body).get("tools") or []
    except Exception:
        return 0
    return sum(len(t.get("functionDeclarations") or []) for t in tools if isinstance(t, dict))


def _gemini_last_text(body):
    """The last text part of a generateContent request."""
    try:
        contents = json.loads(body).get("contents") or []
    except Exception:
        return ""
    for turn in reversed(contents):
        for p in reversed(turn.get("parts") or []):
            if isinstance(p, dict) and p.get("text"):
                return p["text"]
    return ""


def _gemini_has_function_response(body):
    """Whether the request already carries a tool result."""
    try:
        contents = json.loads(body).get("contents") or []
    except Exception:
        return False
    return any(
        isinstance(p, dict) and p.get("functionResponse") is not None
        for turn in contents for p in (turn.get("parts") or [])
    )


def _gemini_is_turn_request(body):
    """The generateContent-shaped version of _is_turn_request."""
    if MEMORY_AGENT_MARK in _gemini_system(body):
        return False
    if COMPACTION_SUMMARY_MARK in _gemini_last_text(body):
        return False
    return _gemini_tool_count(body) > 0


def chunk(delta=None, finish=None):
    return {
        "id": "fake-1",
        "object": "chat.completion.chunk",
        "created": 1,
        "model": "fake-model",
        "choices": [{"index": 0, "delta": delta or {}, "finish_reason": finish}],
    }


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        try:
            streamed = json.loads(body).get("stream")
        except Exception:
            streamed = None
        sys.stderr.write("REQUEST %s stream=%s mode=%s\n" % (self.path, streamed, MODE))
        sys.stderr.flush()
        # FAKE_DUMP_DIR keeps every request body, numbered in arrival order, so
        # what the model was sent -- and whether one turn's request is the
        # byte-for-byte prefix of the next -- can be read back afterwards.
        dump_dir = os.environ.get("FAKE_DUMP_DIR")
        if dump_dir:
            # A missing directory used to raise here and drop the request, so
            # the turn sat in Working forever.
            os.makedirs(dump_dir, exist_ok=True)
            with open(os.path.join(dump_dir, "request-%04d.json" % next(DUMPS)), "wb") as f:
                f.write(body)

        if MODE == "gemini":
            self.serve_gemini(body)
            return

        if MODE in TOOL_SCRIPTS:
            # The script is picked per turn, not per request: a background pass
            # (memory/compaction) must not consume the turn's scripted answer.
            if not _is_turn_request(body):
                self.serve_background(body)
                return
            self.serve_tool_script(next(TOOL_SCRIPT_TURNS))
            return

        if MODE == "multishell":
            self.serve_multishell(body)
            return

        if MODE == "streamtools":
            self.serve_streamtools(body)
            return

        if MODE == "streamapprove":
            self.serve_streamapprove(body)
            return

        if MODE == "goal":
            self.serve_goal(body)
            return

        if MODE == "subagent-continue":
            self.serve_subagent_continue(body)
            return

        if MODE == "subagent-limit":
            self.serve_subagent_limit(body)
            return

        if MODE == "subagent-steer":
            self.serve_subagent_steer(body)
            return

        if MODE == "subagent-ask":
            self.serve_subagent_ask(body)
            return

        if MODE == "subagent-background":
            self.serve_subagent_background(body)
            return

        if MODE == "plan-review":
            self.serve_plan_review(body)
            return

        if MODE == "overflow-usage":
            self.serve_overflow_usage(body)
            return

        if MODE == "limit" and self.serve_limit():
            return

        if MODE == "netdrop" and self.serve_netdrop(body):
            return

        # REQUESTS counts from 0; the mode documents request 1, 2, 3.
        if MODE == "lengthcontinue" and self.serve_lengthcontinue(next(REQUESTS) + 1):
            return

        if MODE == "stopcut" and self.serve_stopcut(body):
            return

        if MODE == "hang":
            # Never answer. The socket stays open, so forebrain keeps the turn in
            # flight and the withdrawal window stays open until Esc closes it.
            while True:
                time.sleep(3600)

        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()

        if MODE == "drip":
            first = True
            for word in TEXT.split():
                delta = {"content": ("" if first else " ") + word}
                if first:
                    delta["role"] = "assistant"
                    first = False
                self.write_event(chunk(delta=delta))
                time.sleep(DRIP_DELAY)
            self.write_event(chunk(finish="stop"))
            self.write_raw(b"data: [DONE]\n\n")
            self.write_raw(b"")
            return

        self.write_event(chunk(delta={"role": "assistant", "content": TEXT}))

        if MODE == "stream":
            # One delta and then nothing: the response boundary is crossed but
            # the turn never completes.
            while True:
                time.sleep(3600)

        final = chunk(finish="stop")
        if MODE == "usage":
            # DeepSeek-style usage with a cache split, so the persisted run
            # usage and /status's cache hit rate can be checked against known
            # numbers: 2000 prompt tokens, 1800 of them served from the cache.
            final["usage"] = {
                "prompt_tokens": 2000,
                "completion_tokens": 40,
                "total_tokens": 2040,
                "prompt_cache_hit_tokens": 1800,
                "prompt_cache_miss_tokens": 200,
            }
        self.write_event(final)
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")  # terminating zero-length chunk

    def serve_lengthcontinue(self, n):
        """Answer one turn with a length-continue, the way a reasoning model that
        ran into max_tokens does: the first request comes back with
        finish_reason "length" after some thinking, so the client re-sends the
        whole prompt with that thinking appended and takes a second answer.

        Both rounds report their own usage, and the two are far apart on
        purpose: the billing view of the call is round1+round2, while the
        request the conversation ends up standing at is round2 alone. A client
        that reports the sum as its usage puts a prompt onto the record that
        never happened — on a 1M-window session that read back as a window at
        92% and compacted it at half its real size, and the footer gauge echoed
        it. FAKE_LC_PROMPT_1 / FAKE_LC_PROMPT_2 and their _CACHED pairs pick the
        numbers, so a run can place the sum and the settled round on opposite
        sides of the configured compaction threshold.

        Requests past the pair answer in plain text: the turn that FOLLOWS the
        length-continue is the one whose compaction check already runs with the
        overhead this call taught.
        """
        p1 = int(os.environ.get("FAKE_LC_PROMPT_1") or 8000)
        p2 = int(os.environ.get("FAKE_LC_PROMPT_2") or 9000)
        c1 = int(os.environ.get("FAKE_LC_PROMPT_1_CACHED") or p1 - 1000)
        c2 = int(os.environ.get("FAKE_LC_PROMPT_2_CACHED") or p2 - 1000)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if n == 1:
            self.write_event(chunk(delta={"role": "assistant", "reasoning_content": "thinking about it"}))
            final = chunk(finish="length")
            final["usage"] = {
                "prompt_tokens": p1,
                "completion_tokens": 100,
                "total_tokens": p1 + 100,
                "prompt_tokens_details": {"cached_tokens": c1},
            }
            self.write_event(final)
        elif n == 2:
            self.write_event(chunk(delta={"role": "assistant", "content": TEXT}))
            final = chunk(finish="stop")
            final["usage"] = {
                "prompt_tokens": p2,
                "completion_tokens": 200,
                "total_tokens": p2 + 200,
                "prompt_tokens_details": {"cached_tokens": c2},
            }
            self.write_event(final)
        else:
            self.write_event(chunk(delta={"role": "assistant", "content": "second turn"}))
            self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")
        return True

    def serve_stopcut(self, body):
        """End a stream mid-sentence and call it a normal completion.

        This is the upstream fault the recovery for an honest length cut cannot
        see: `finish_reason` is "stop", the stream terminates with `[DONE]` the
        way a complete answer does, and the text stops inside a Chinese
        parenthesis and inside a code span. Nothing about the response says
        "cut", so a client that only believes `finish_reason` records half a
        sentence as the whole answer and ends the turn.

        A resuming round is the one whose last message carries the resume
        instruction, so the turn's own first request and every later round are
        told apart by the body, not by a request counter. FAKE_STOPCUT_ALWAYS=1
        cuts those rounds too, which is how the exhaustion path is reached.
        """
        if not _is_turn_request(body):
            self.serve_background(body)
            return
        resuming = STOPCUT_RESUME_MARK in _request_last_text(body)
        text = STOPCUT_FRAGMENT
        if resuming and not os.environ.get("FAKE_STOPCUT_ALWAYS"):
            text = STOPCUT_TAIL
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        self.write_event(chunk(delta={"role": "assistant", "content": text}))
        final = chunk(finish="stop")
        final["usage"] = {"prompt_tokens": 1200, "completion_tokens": 40, "total_tokens": 1240}
        self.write_event(final)
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")
        return True

    def serve_gemini(self, body):
        """Answer generateContent: the turn's script streamed over SSE, the
        background passes with a plain "ok", and the non-streaming path with
        the same content as one JSON body (plans/126's resend path).

        The turn's first request (no functionResponse yet) streams two text
        parts, then a shell functionCall, then the finish event; a request
        carrying the tool result answers "gemini done". FAKE_GEMINI_SLOW=1
        holds the stream for 2s after the first text part, so a screen taken
        inside the window shows the text but not the tool card - the proof
        the answer renders as it arrives.
        """
        parts = [{"text": "gemini done"}]
        if not _gemini_is_turn_request(body):
            parts = [{"text": "ok"}]
        elif not _gemini_has_function_response(body):
            parts = [
                {"text": "checking "},
                {"text": "the weather"},
                {"functionCall": {"name": "shell", "args": {"command": "echo gemini-tool", "description": "echo"}}},
            ]
        candidate = {"content": {"role": "model", "parts": parts}, "finishReason": "STOP"}
        usage = {"promptTokenCount": 100, "candidatesTokenCount": 20}
        if ":streamGenerateContent" not in self.path:
            payload = json.dumps({"candidates": [candidate], "usageMetadata": usage}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
            self.wfile.flush()
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        for index, part in enumerate(parts):
            if index == 1 and os.environ.get("FAKE_GEMINI_SLOW"):
                time.sleep(2)
            event = {"candidates": [{"content": {"role": "model", "parts": [part]}}]}
            self.write_raw(("data: " + json.dumps(event) + "\n\n").encode())
        # The finish frame carries only the reason and the usage: the parts
        # above already streamed, and repeating them here would double the
        # answer on the wire.
        final = {"candidates": [{"finishReason": "STOP"}], "usageMetadata": usage}
        self.write_raw(("data: " + json.dumps(final) + "\n\n").encode())
        self.write_raw(b"")

    def serve_limit(self):
        """Refuse the request while the usage window is closed.

        Returns False once the window has reopened, so the request is answered
        like reply mode.
        """
        now = time.time()
        if not LIMIT_RESETS_AT:
            LIMIT_RESETS_AT.append(now + LIMIT_SECONDS)
        remaining = LIMIT_RESETS_AT[0] - now
        if remaining <= 0:
            return False
        self.refuse_usage_limit(remaining)
        return True

    def refuse_usage_limit(self, remaining):
        """Answer with the 429 body that drives auto-continue, carrying
        resets_in_seconds so the runtime schedules the continuation itself."""
        sys.stderr.write("LIMIT refused, resets in %.1fs\n" % remaining)
        sys.stderr.flush()
        payload = json.dumps({"error": {
            "type": "usage_limit_reached",
            "message": "The usage limit has been reached",
            "plan_type": "plus",
            "resets_in_seconds": int(remaining + 0.999),
        }}).encode()
        self.send_response(429)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)
        self.wfile.flush()

    def answer_text(self, text):
        """Answer one request with the answer text, in one delta and a finish."""
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        self.write_event(chunk(delta={"role": "assistant", "content": text}))
        self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_subagent_continue(self, body):
        """Drive "a subagent runs, finishes, and the primary continues it".

        The subagent is recognised by its system prompt (plan or explore) and
        answered by the round its last user message asks for: the first round
        answers with the round-one report, a follow-up carrying CONTINUE-THE-TASK
        with the round-two report. The conversation's first request dispatches
        subagent_run on FAKE_SUBAGENT_TYPE (default plan); the request carrying
        its result continues it with subagent_continue on the same task_id; the
        request carrying that result ends the turn, saying whether the
        continuation round actually returned ROUND2.
        """
        system, last_user = _system_and_last_user(body)
        kind = None
        if "You are a plan subagent" in system:
            kind = "plan"
        elif "You are an explore subagent" in system:
            kind = "explore"
        if kind is not None:
            if "CONTINUE-THE-TASK" in last_user:
                sys.stderr.write("SUBAGENT-CONTINUE %s round 2 answered\n" % kind)
                sys.stderr.flush()
                self.answer_text("ROUND2-%s: addressed the follow-up" % kind.upper())
            else:
                sys.stderr.write("SUBAGENT-CONTINUE %s round 1 answered\n" % kind)
                sys.stderr.flush()
                self.answer_text("ROUND1-%s: first round report" % kind.upper())
            return

        if not _is_turn_request(body) and _request_tool_count(body) == 0:
            self.serve_background(body)
            return

        results = _subagent_continue_tool_results(body)
        if not results:
            kind = os.environ.get("FAKE_SUBAGENT_TYPE", "plan")
            sys.stderr.write("SUBAGENT-CONTINUE main dispatched subagent_type=%s\n" % kind)
            sys.stderr.flush()
            args = json.dumps({"title": "probe", "task": "do the task", "subagent_type": kind})
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "dispatching the probe",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_continue_0",
                    "type": "function",
                    "function": {"name": "subagent_run", "arguments": args},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
            self.write_raw(b"data: [DONE]\n\n")
            self.write_raw(b"")
            return

        last = results[-1]
        if '"task_id"' in last and '"agent_type"' in last and '"record"' not in last:
            task_id = None
            try:
                task_id = json.loads(last).get("task_id")
            except Exception:
                task_id = None
            sys.stderr.write("SUBAGENT-CONTINUE main continues task_id=%s\n" % task_id)
            sys.stderr.flush()
            args = json.dumps({"task_id": task_id, "message": "CONTINUE-THE-TASK: finish what is left"})
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "continuing the probe",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_continue_1",
                    "type": "function",
                    "function": {"name": "subagent_continue", "arguments": args},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
            self.write_raw(b"data: [DONE]\n\n")
            self.write_raw(b"")
            return

        flat = " ".join(last.split())
        sys.stderr.write("SUBAGENT-CONTINUE main saw continue result: %s\n" % flat[:500])
        sys.stderr.flush()
        text = "primary done: continuation returned round two" if "ROUND2-" in last else "primary done: continuation was refused"
        self.answer_text(text)

    def serve_subagent_limit(self, body):
        """Drive "a subagent hits the usage limit", told apart by request
        content rather than request order.

        A request whose system prompt carries the general-purpose subagent's
        mark is the subagent's: for FAKE_LIMIT_SECONDS (default 20) after its
        first request it is refused with the same 429 the "limit" mode returns,
        and afterwards it answers with the answer text. Every other request is
        the conversation's: the first dispatches exactly the network probe, the
        rest answer with a fixed line so the primary turn can end after the
        failure.

        What happens after the reset depends on how the probe was dispatched,
        which is what FAKE_SUBAGENT_DISPATCH selects. The default (subagent_run)
        is a dispatch the primary agent waits on: the failure account goes back
        to it and no automatic continuation runs, so the answer text is reached
        only by the primary's own subagent_continue. With "send" nobody waits,
        so the subagent arms its own automatic continuation and the answer text
        is that continuation running.
        """
        system, _ = _system_and_last_user(body)
        if SUBAGENT_SYSTEM_MARK in system:
            now = time.time()
            if not SUBAGENT_LIMIT_RESETS_AT:
                SUBAGENT_LIMIT_RESETS_AT.append(now + LIMIT_SECONDS)
            remaining = SUBAGENT_LIMIT_RESETS_AT[0] - now
            if remaining > 0:
                self.refuse_usage_limit(remaining)
                return
            sys.stderr.write("SUBAGENT-LIMIT answered after the reset\n")
            sys.stderr.flush()
            self.answer_text(TEXT)
            return

        nth = next(SUBAGENT_LIMIT_MAIN)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if nth == 0:
            # FAKE_SUBAGENT_DISPATCH=send dispatches the probe in the background
            # (subagent_send): only such a subagent continues itself after the
            # limit resets. A probe the main agent awaits (subagent_run, the
            # default) is handed back to it to continue.
            dispatch = "subagent_send" if os.environ.get("FAKE_SUBAGENT_DISPATCH") == "send" else "subagent_run"
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "delegating the probe",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_limit_0",
                    "type": "function",
                    "function": {"name": dispatch, "arguments": SUBAGENT_NET_PROBE_ARGS},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
        else:
            self.write_event(chunk(delta={"role": "assistant", "content": "primary noted the failure"}))
            self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_overflow_usage(self, body):
        """Drive "an overflow with usage, and the learned window moving the
        compaction trigger" (plan 283 F3).

        Every reply reports the request's own prompt estimate as usage, so the
        conversation's measured occupancy grows with what is actually on the
        wire. The first request whose estimate exceeds the window is refused
        with the 400 the engine's overflow recovery matches — the refusal that
        teaches it the true window — and everything after it answers normally,
        so the post-compaction retry succeeds. Compaction summary and memory
        requests answer small regardless of size: shrinking the conversation
        below the learned window must always be possible.
        """
        system, _ = _system_and_last_user(body)
        small = COMPACTION_SUMMARY_MARK in system or MEMORY_AGENT_MARK in system
        estimate = _prompt_estimate(body)
        if not small and not OVERFLOWED and estimate > OVERFLOW_WINDOW:
            OVERFLOWED.append(estimate)
            sys.stderr.write("OVERFLOW refused %d tokens against window %d\n" % (estimate, OVERFLOW_WINDOW))
            sys.stderr.flush()
            payload = json.dumps({"error": {
                "message": "This model's maximum context length is %d tokens. However, your messages resulted in %d tokens." % (OVERFLOW_WINDOW, estimate),
                "type": "invalid_request_error",
                "code": "context_length_exceeded",
            }}).encode()
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
            self.wfile.flush()
            return
        text = "summary: compacted demo context" if small else TEXT
        completion = len(text) // 4
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        self.write_event(chunk(delta={"role": "assistant", "content": text}))
        final = chunk(finish="stop")
        final["usage"] = {
            "prompt_tokens": estimate,
            "completion_tokens": completion,
            "total_tokens": estimate + completion,
        }
        self.write_event(final)
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_subagent_steer(self, body):
        """Drive "a steer queued in a subagent's view is taken at its tool
        boundary while the subagent keeps running".

        The subagent's first request (no tool result yet) is answered with a
        shell call running the answer text, which is the window the user
        queues a steer in. A later subagent request carries that call's result
        and the steer: it gets one delta, which commits the steer's delivery,
        and then hangs, so the subagent stays running. The conversation's
        first request dispatches the probe; the rest answer with a fixed line.
        FAKE_SUBAGENT_STEER_FINISH=1 finishes that later request instead of
        hanging, so the subagent's answer goes back to the conversation.
        """
        system, _ = _system_and_last_user(body)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if SUBAGENT_SYSTEM_MARK in system:
            if _has_tool_result(body):
                sys.stderr.write("SUBAGENT-STEER took the steer, holding the subagent\n")
                sys.stderr.flush()
                if os.environ.get("FAKE_SUBAGENT_STEER_FINISH") == "1":
                    self.write_event(chunk(delta={"role": "assistant", "content": "steer received, subagent finished"}))
                    self.write_event(chunk(finish="stop"))
                    self.write_raw(b"data: [DONE]\n\n")
                    self.write_raw(b"")
                    return
                self.write_event(chunk(delta={"role": "assistant", "content": "steer received, still working"}))
                while True:
                    time.sleep(3600)
            command = TEXT if TEXT != "FAKE_ANSWER" else "sleep 8"
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "running the slow step",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_steer_0",
                    "type": "function",
                    "function": {"name": "shell", "arguments": json.dumps({"command": command})},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
        elif next(SUBAGENT_STEER_MAIN) == 0:
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "delegating the probe",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_steer_main_0",
                    "type": "function",
                    "function": {"name": "subagent_run", "arguments": SUBAGENT_NET_PROBE_ARGS},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
        else:
            self.write_event(chunk(delta={"role": "assistant", "content": "primary done"}))
            self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_subagent_ask(self, body):
        """Drive "a subagent asks the user a question", told apart by request
        content rather than request order.

        The conversation's first request dispatches a general-purpose probe
        (subagent_run, which the primary agent waits on). The subagent's own
        request (its system prompt carries the general-purpose mark) without a
        tool result is answered with a user_interaction call whose first option
        label runs far past the old 5-word cap and which carries five options,
        past the old 4-option cap: the shapes that used to die on the first
        attempt, now rendered by the real overlay. The subagent's next request
        — carrying the answer — finishes with the fixed line "answer received,
        subagent done" (the answer-text argument is unused in this mode), and
        the conversation's later requests answer "primary done", so the whole
        loop completes. Needs ENABLE_SUBAGENT=1.
        """
        system, _ = _system_and_last_user(body)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if SUBAGENT_SYSTEM_MARK in system:
            if not _has_tool_result(body):
                sys.stderr.write("SUBAGENT-ASK handing out the gate\n")
                sys.stderr.flush()
                self.write_event(chunk(delta={
                    "role": "assistant",
                    "content": "asking before continuing",
                    "tool_calls": [{
                        "index": 0,
                        "id": "call_ask_sub_0",
                        "type": "function",
                        "function": {"name": "user_interaction", "arguments": SUBAGENT_ASK_ARGUMENTS},
                    }],
                }))
                self.write_event(chunk(finish="tool_calls"))
            else:
                sys.stderr.write("SUBAGENT-ASK answered after the gate\n")
                sys.stderr.flush()
                self.write_event(chunk(delta={"role": "assistant", "content": "answer received, subagent done"}))
                self.write_event(chunk(finish="stop"))
        elif next(SUBAGENT_ASK_MAIN) == 0:
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "delegating the probe",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_ask_main_0",
                    "type": "function",
                    "function": {"name": "subagent_run", "arguments": SUBAGENT_NET_PROBE_ARGS},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
        else:
            self.write_event(chunk(delta={"role": "assistant", "content": "primary done"}))
            self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_subagent_background(self, body):
        """Drive "a background subagent outlives the turn that dispatched it,
        and the roster's x stops it", told apart by request content.

        The conversation's first request dispatches the probe with
        subagent_send, which nobody waits on; its later requests answer a
        fixed line, so the primary turn ends while the subagent still runs.
        The subagent's own request sends one delta and then hangs, so its
        roster row stays "running" until the roster's x cancels the
        execution - the context going away closes this connection.
        """
        system, _ = _system_and_last_user(body)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if SUBAGENT_SYSTEM_MARK in system:
            sys.stderr.write("SUBAGENT-BACKGROUND holding the subagent\n")
            sys.stderr.flush()
            self.write_event(chunk(delta={"role": "assistant", "content": "probe still working"}))
            while True:
                time.sleep(3600)
        elif next(SUBAGENT_BACKGROUND_MAIN) == 0:
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "delegating the probe in the background",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_background_0",
                    "type": "function",
                    "function": {"name": "subagent_send", "arguments": SUBAGENT_NET_PROBE_ARGS},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
        else:
            self.write_event(chunk(delta={"role": "assistant", "content": "primary done"}))
            self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_plan_review(self, body):
        """Walk a plan from its first approval to the one a review reopened.

        The reviewer is recognised by its system prompt and answered first: its
        request carries a tool table like the conversation's own, so counting it
        as a turn would put the planner's scripted calls on the wrong request.
        The planner's turns then walk the flow — plan mode, the first
        exit_plan_mode (the approval the user asks a review from), and, once the
        review has been delivered and the planner resumed, exit_plan_mode again:
        that second approval is the one carrying the review's conclusion line,
        and the turn after it is the planner's closing answer. Background
        passes get the usual harmless answer.
        """
        system, _ = _system_and_last_user(body)
        if PLAN_REVIEWER_MARK in system:
            sys.stderr.write("PLAN-REVIEW reviewer answered the verdict\n")
            sys.stderr.flush()
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            self.write_event(chunk(delta={"role": "assistant", "content": PLAN_REVIEW_VERDICT}))
            self.write_event(chunk(finish="stop"))
            self.write_raw(b"data: [DONE]\n\n")
            self.write_raw(b"")
            return
        if not _is_turn_request(body):
            self.serve_background(body)
            return
        nth = next(PLAN_REVIEW_TURNS)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if nth == 0:
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "planning the work",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_plan_0",
                    "type": "function",
                    "function": {"name": "enter_plan_mode", "arguments": json.dumps({"reason": "plan the work"})},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
        elif nth in (1, 2):
            sys.stderr.write("PLAN-REVIEW planner submits the plan (turn %d)\n" % nth)
            sys.stderr.flush()
            self.write_event(chunk(delta={
                "role": "assistant",
                "content": "here is the plan",
                "tool_calls": [{
                    "index": 0,
                    "id": "call_plan_%d" % nth,
                    "type": "function",
                    "function": {"name": "exit_plan_mode", "arguments": "{}"},
                }],
            }))
            self.write_event(chunk(finish="tool_calls"))
        else:
            self.write_event(chunk(delta={"role": "assistant", "content": PLAN_REVIEW_DONE}))
            self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_goal(self, body):
        """Answer the evaluator with the next verdict, a round with text."""
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if _is_goal_evaluation(body):
            n = next(GOAL_JUDGED)
            status = GOAL_VERDICTS[min(n, len(GOAL_VERDICTS) - 1)]
            verdict = json.dumps({"status": status, "why": "verdict %d: %s" % (n + 1, status)})
            sys.stderr.write("GOAL VERDICT %s\n" % verdict)
            sys.stderr.flush()
            self.write_event(chunk(delta={"role": "assistant", "content": verdict}))
        else:
            n = next(GOAL_ROUNDS)
            first = True
            for word in ("round %d: working toward the objective" % n).split():
                delta = {"content": ("" if first else " ") + word}
                if first:
                    delta["role"] = "assistant"
                    first = False
                self.write_event(chunk(delta=delta))
                time.sleep(DRIP_DELAY)
        self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_netdrop(self, body):
        """Answer request 1 with part of the answer, then close the connection
        cleanly with no finish frame — the shape of a proxy cutting an SSE
        stream mid-answer, which must surface as a truncation and be retried
        rather than pass as a success. Every request from the second on
        returns False so the normal path answers, and the retry succeeds.

        FAKE_NETDROP_EVERY=1 drops every request instead, for driving a
        cancellation mid-backoff or a retry cap exhausting itself.
        FAKE_NETDROP_SILENT=1 drops with no bytes at all, for the zero-output
        death whose retries must leave the withdraw window open.
        FAKE_NETDROP_THINKING=1 drops request 1 after thinking and the start
        of an answer, for the keep-partial finish: the thinking stays, the
        unfinished words go, and the turn ends on the mid-response sentence
        with no resend.
        FAKE_NETDROP_THINKING_ONLY=1 drops every streaming request after
        thinking only (content carries the request number), answering
        non-streaming requests normally, for the thinking-only resend ladder
        that withdraws each dead attempt's finished thinking and ends on the
        no-response sentence.
        FAKE_NETDROP_TOOL=1 drops request 1 after one complete shell call and
        the first fragment of a second, for the finish that runs the
        completed call and continues the turn.
        FAKE_NETDROP_EMPTY=1 answers every streaming request with a 200 and
        the event-stream content type, then closes it with zero events, for
        the non-streaming fallback after a stream that never opened."""
        if os.environ.get("FAKE_NETDROP_EMPTY") or os.environ.get("FAKE_NETDROP_THINKING_ONLY"):
            if not _request_is_unary(body):
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Transfer-Encoding", "chunked")
                self.end_headers()
                if os.environ.get("FAKE_NETDROP_THINKING_ONLY"):
                    nth = next(REQUESTS) + 1
                    self.write_event(chunk(delta={"role": "assistant", "reasoning_content": "thinking #%d" % nth}))
                    # A post-thinking chunk with empty content: it flushes
                    # the reasoning and keeps the answer itself empty.
                    self.write_event(chunk(delta={"content": ""}))
                else:
                    # Zero events, and the body ends cleanly: the stream the
                    # client reads closes before producing a single event.
                    self.write_raw(b"")
                sys.stderr.write("NETDROP clean close without a finish frame\n")
                sys.stderr.flush()
                self.close_connection = True
                try:
                    self.wfile.flush()
                except Exception:
                    pass
                try:
                    self.connection.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
                try:
                    self.connection.close()
                except OSError:
                    pass
                return True
            self._answer_unary("after fallback")
            return True
        if next(REQUESTS) > 0 and not os.environ.get("FAKE_NETDROP_EVERY"):
            if os.environ.get("FAKE_NETDROP_TOOL"):
                # The completed call ran and the turn asks again: this is the
                # answer it ends on, not the default script's.
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Transfer-Encoding", "chunked")
                self.end_headers()
                self.write_event(chunk(delta={"role": "assistant", "content": "after tool"}))
                self.write_event(chunk(finish="stop"))
                self.write_raw(b"data: [DONE]\n\n")
                self.write_raw(b"")
                return True
            return False
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        silent = os.environ.get("FAKE_NETDROP_SILENT")
        thinking = os.environ.get("FAKE_NETDROP_THINKING")
        tool = os.environ.get("FAKE_NETDROP_TOOL")
        if not silent:
            if thinking:
                self.write_event(chunk(delta={"role": "assistant", "reasoning_content": "thinking about it"}))
            self.write_event(chunk(delta={"content": "partial answer that never"}))
            if tool:
                self.write_event(chunk(delta={"tool_calls": [{
                    "index": 0,
                    "id": "call_kept_1",
                    "type": "function",
                    "function": {"name": "shell", "arguments": "{\"command\":\"echo kept\"}"},
                }]}))
                self.write_event(chunk(delta={"tool_calls": [{
                    "index": 1,
                    "id": "call_kept_2",
                    "type": "function",
                    "function": {"name": "shell", "arguments": "{\"comm"},
                }]}))
        sys.stderr.write("NETDROP clean close without a finish frame\n")
        sys.stderr.flush()
        self.close_connection = True
        try:
            self.wfile.flush()
        except Exception:
            pass
        try:
            self.connection.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        try:
            self.connection.close()
        except OSError:
            pass
        return True

    def _answer_unary(self, text):
        """Answer one non-streaming request with a plain JSON completion."""
        payload = json.dumps({
            "id": "fake-1",
            "object": "chat.completion",
            "created": 1,
            "model": "fake-model",
            "choices": [{
                "index": 0,
                "message": {"role": "assistant", "content": text},
                "finish_reason": "stop",
            }],
            "usage": {"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
        }).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)
        self.wfile.flush()

    def serve_tool_script(self, nth):
        """Answer request `nth` with the scripted tool call, or with text.

        FAKE_TOOL_USAGE puts a usage on the tool-call response, so the run has a
        measurement behind it; the text answer that follows a spent script
        carries none, which is the shape the real engine writes.
        """
        if nth >= len(TOOL_SCRIPT) and REPLY_DELAY > 0:
            # No bytes at all until the delay is over, like a provider still
            # working on its first token.
            time.sleep(REPLY_DELAY)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if nth >= len(TOOL_SCRIPT):
            # "tool" spends the answer text on the call itself, so its
            # follow-up turn must not echo that JSON back as an answer.
            text = "done" if MODE == "tool" else TEXT
            self.write_event(chunk(delta={"role": "assistant", "content": text}))
            self.write_event(chunk(finish="stop"))
            self.write_raw(b"data: [DONE]\n\n")
            self.write_raw(b"")
            return
        name, arguments = TOOL_SCRIPT[nth]
        delta = {
            "role": "assistant",
            "content": "calling %s" % name,
            "tool_calls": [{
                "index": 0,
                "id": "call_fake_%d" % nth,
                "type": "function",
                "function": {"name": name, "arguments": arguments},
            }],
        }
        if TOOL_ONLY:
            del delta["content"]
        self.write_event(chunk(delta=delta))
        final = chunk(finish="tool_calls")
        if TOOL_USAGE:
            final["usage"] = TOOL_USAGE
        self.write_event(final)
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_multishell(self, body):
        """Answer a request: the turn's script for the conversation, a harmless
        answer for the background passes that share this provider.

        The script is picked per turn, not per request: the background passes
        (the memory pipeline's own agents) arrive on the same wire in
        whatever order they arrive in, and a request counter would let one of
        them take the turn's answer. The turn's first request answers with
        three shell calls, so the run has a batch to execute: the first call
        sleeps, and a steer queued while it runs takes the turn at the next
        call boundary, leaving the two behind it unstarted. The turn's later
        requests answer with the plain text the steer is waiting for.

        A background request gets an answer of its own that never touches the
        turn's script: the memory extraction parses its answer as JSON with
        three named fields, and anything else is answered in plain text.
        """
        if not _is_turn_request(body):
            self.serve_background(body)
            return
        nth = next(MULTISHELL_TURNS)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if nth == 0:
            for index, command in enumerate(MULTISHELL_COMMANDS):
                arguments = {"command": command}
                if index == 0 and os.environ.get("FAKE_SHELL_ESCALATE"):
                    # The gate plan 129 exercises: only the first call asks,
                    # so the two behind it are the batch a refusal must answer.
                    arguments["sandbox_permissions"] = "require_escalated"
                    arguments["justification"] = "trigger the approval gate"
                self.write_event(chunk(delta={
                    "role": "assistant",
                    "content": "",
                    "tool_calls": [{
                        "index": index,
                        "id": "call_multi_%d" % index,
                        "type": "function",
                        "function": {"name": "shell", "arguments": json.dumps(arguments)},
                    }],
                }))
            self.write_event(chunk(finish="tool_calls"))
        else:
            self.write_event(chunk(delta={"role": "assistant", "content": MULTISHELL_REPLY}))
            self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_streamtools(self, body):
        """Answer a request: the streamed-calls script for the conversation, a
        harmless answer for the background passes that share this provider.

        The turn's first request streams body text, then tool call 0 (a shell
        touch of $FAKE_MARKER) with its arguments complete, then the first
        fragment of call 1 — on the compat surface a new index is what
        confirms every smaller one, so this fragment is what makes call 0
        ready while the response is still open. The provider then waits for
        the marker file to appear before streaming call 1's arguments and the
        finish frame; the marker is call 0's own side effect, so it can only
        appear if the executor started the call inside the stream. On timeout
        call 1's arguments become "echo MARKER MISSING", which the screen then
        shows. The turn's later requests answer with "done".
        """
        if not _is_turn_request(body):
            self.serve_background(body)
            return
        nth = next(STREAMTOOLS_TURNS)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if nth > 0:
            self.write_event(chunk(delta={"role": "assistant", "content": "done"}))
            self.write_event(chunk(finish="stop"))
            self.write_raw(b"data: [DONE]\n\n")
            self.write_raw(b"")
            return
        marker = os.environ.get("FAKE_MARKER") or ""
        second = "echo two"
        self.write_event(chunk(delta={"role": "assistant", "content": "running both"}))
        self.write_event(chunk(delta={
            "role": "assistant",
            "content": "",
            "tool_calls": [{
                "index": 0,
                "id": "call_streamtools_0",
                "type": "function",
                "function": {"name": "shell", "arguments": json.dumps({"command": 'touch "%s"' % marker})},
            }],
        }))
        # Call 1 announces itself with empty arguments: its index confirms
        # call 0 complete, and the command stays undecided until the poll is
        # over.
        self.write_event(chunk(delta={
            "role": "assistant",
            "content": "",
            "tool_calls": [{
                "index": 1,
                "id": "call_streamtools_1",
                "type": "function",
                "function": {"name": "shell", "arguments": ""},
            }],
        }))
        deadline = time.time() + STREAMTOOLS_MARKER_WAIT
        while time.time() < deadline:
            if marker and os.path.exists(marker):
                break
            time.sleep(0.1)
        else:
            second = "echo MARKER MISSING"
        self.write_event(chunk(delta={
            "role": "assistant",
            "content": "",
            "tool_calls": [{
                "index": 1,
                "function": {"arguments": json.dumps({"command": second})},
            }],
        }))
        self.write_event(chunk(finish="tool_calls"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_streamapprove(self, body):
        """Answer the turn's first request with body text, then a
        require_escalated shell call whose arguments are complete, then one
        "tick N" delta per second for six seconds, then the finish frame: the
        approval gate is raised while the stream is still open, which is what
        plan 127 answers in place. A request carrying the tool result answers
        "after approval"; background passes get the harmless answer.
        """
        if not _is_turn_request(body):
            self.serve_background(body)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if _has_tool_result(body):
            self.write_event(chunk(delta={"role": "assistant", "content": "after approval"}))
            self.write_event(chunk(finish="stop"))
            self.write_raw(b"data: [DONE]\n\n")
            self.write_raw(b"")
            return
        self.write_event(chunk(delta={"role": "assistant", "content": "checking"}))
        self.write_event(chunk(delta={
            "role": "assistant",
            "content": "",
            "tool_calls": [{
                "index": 0,
                "id": "call_streamapprove_0",
                "type": "function",
                "function": {"name": "shell", "arguments": json.dumps({
                    "command": "echo approved-run",
                    "description": "needs approval",
                    "sandbox_permissions": "require_escalated",
                    "justification": "test escalation",
                })},
            }],
        }))
        # Index 1 appearing is what confirms call 0's arguments complete on the
        # compat surface (see the streamtools mode): without it the gate only
        # fires at the finish frame, after every tick. The confirming call runs
        # harmlessly once the stream ends.
        self.write_event(chunk(delta={
            "role": "assistant",
            "content": "",
            "tool_calls": [{
                "index": 1,
                "id": "call_streamapprove_1",
                "type": "function",
                "function": {"name": "shell", "arguments": json.dumps({
                    "command": "echo stream-confirmed",
                    "description": "confirms call 0 mid-stream",
                })},
            }],
        }))
        for n in range(1, 7):
            time.sleep(1)
            self.write_event(chunk(delta={"content": " tick %d" % n}))
        self.write_event(chunk(finish="tool_calls"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def serve_background(self, body):
        """Answer a request that is not the conversation's own turn.

        The memory pipeline's extraction is a unary request that reads its
        answer as JSON with three named fields, so it gets that shape; every
        other background request is answered in plain text. Neither answer
        touches the turn's script, and neither interrupts the turn.
        """
        if _request_is_unary(body) and _is_memory_request(body):
            payload = json.dumps({
                "id": "fake-1",
                "object": "chat.completion",
                "created": 1,
                "model": "fake-model",
                "choices": [{
                    "index": 0,
                    "message": {"role": "assistant", "content": MEMORY_STAGE1_OUTPUT},
                    "finish_reason": "stop",
                }],
                "usage": {"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
            }).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
            self.wfile.flush()
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        self.write_event(chunk(delta={"role": "assistant", "content": MULTISHELL_REPLY}))
        self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")

    def write_event(self, payload):
        self.write_raw(("data: " + json.dumps(payload) + "\n\n").encode())

    def write_raw(self, payload):
        self.wfile.write(b"%x\r\n%s\r\n" % (len(payload), payload))
        self.wfile.flush()

    def log_message(self, *args):
        pass


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


if __name__ == "__main__":
    # Bind before announcing: the driver waits for the LISTENING line, and a
    # port another provider already holds must fail that wait loudly instead
    # of letting the stale provider answer this run's turns.
    server = Server(("127.0.0.1", PORT), Handler)
    sys.stderr.write("LISTENING %d mode=%s\n" % (PORT, MODE))
    sys.stderr.flush()
    server.serve_forever()
