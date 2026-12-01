# Plan 421: run-forebrain 验收 harness 不再把验收 TUI 注册进真实 peer 目录（idle peer 列出报障的真正缺陷）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: 基线 dev `27afd5d5`（工作区另有并行 WIP：
> `plans/417/419/420/README`、`pkg/tui/zz_probe_delivery_test.go`，均非本计划所有，不碰）。
> 本计划 in-scope 文件全部在 `.claude/skills/run-forebrain/` 下，用内容锚点核对
> （行号会漂移，内容不符才是 STOP）：
>
> ```bash
> grep -c 'FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$HOME_DIR $launch 2>$WORK/tui.err' .claude/skills/run-forebrain/driver.sh        # 期望 1
> grep -c 'FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$HOME_DIR $BIN 2>$WORK/tui.err' .claude/skills/run-forebrain/mcp_acc.sh         # 期望 1
> grep -c 'DEEPSEEK_API_KEY=$DEEPSEEK_API_KEY FOREBRAIN_HOME=$HOME_DIR $launch 2>$WORK/tui.err' .claude/skills/run-forebrain/p8.sh   # 期望 1
> grep -c 'env = "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=%s" % shlex.quote(HOME_DIR)' .claude/skills/run-forebrain/term_live.py  # 期望 1
> grep -c 'The driver never touches' .claude/skills/run-forebrain/SKILL.md                                                          # 期望 1
> grep -c 'FOREBRAIN_HOME="$HOME_DIR" "$BIN" gateway start' .claude/skills/run-forebrain/model_seed.sh                              # 期望 1
> grep -c 'FOREBRAIN_HOME=<隔离临时home> ./build/bin/forebrain' .forebrain/skills/plan-gated-bugfix/SKILL.md                        # 期望 1
> ```

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: bug（验收 harness 隔离缺口；产品代码零改动）
- **Planned at**: commit `27afd5d5`（dev），2026-12-01
- **Status**: 已实施并真机验收通过（2026-12-01，tech lead APPROVE；worktree 分支待 owner 合并）

## Why this matters（含对 owner 报障的正面回答）

Owner 报障：TUI transcript 里 `peer_list` 列出 `○ proj-8f idle 4h terminal …/T/forebrain-run-mention/proj`，
而 owner 记得「之前已经改过：只有 busy 的 agent 才会注册」，问是否 bug。

**调查结论（全部现场取证，见 Current state）**：

1. **peer_list 列出 idle TUI peer 不是产品 bug，是设计内行为。** 11-29 的改动
   `46022f7c`（fix(peer): remove gateway cross-process/cross-session peer）移除的是
   **gateway** 的注册（让 TUI 无法地址 idle 的 gateway 会话）；**TUI 进程从未按
   busy 门控注册**——idle TUI 注册且被列出是刻意的：`peer_send` 能唤醒 idle 会话
   起新回合（`deliverPrimary` → `surface.Wake`）。跨进程协同 always-on 是 owner
   2026-10-31 裁决。
2. **那条 idle 记录是一个活着的验收遗留进程**：plan 416（composer @/ 选择器，已
   DONE）的真机验收 TUI，tmux `fb-mention`，pid 21875，今晨 07:18 起跑，验收完
   会话没杀。它注册进**真实** peer 目录，因为 run-forebrain harness 只隔离了
   `FOREBRAIN_HOME`，而 peer rendezvous 目录是机器级、故意在 home 之外的
   （`os.UserCacheDir()/forebrain/peers`），harness 启动行没设 `FOREBRAIN_PEERS_DIR`。
3. **真正的缺陷**：run-forebrain skill 的 4 个 TUI 启动点（driver.sh / mcp_acc.sh /
   p8.sh / term_live.py）都缺 peer 目录隔离 → 每次验收 TUI 都出现在用户所有真实
   会话的 peer_list 里（busy 时带任务预览，idle 时挂几小时），还会把验收会话的
   输入当 task 广播给真实会话。SKILL.md 的隔离声明（"never touches ~/.forebrain"）
   只覆盖 home，不覆盖 peer 目录。冷读评审另发现两处同型缺口：model_seed.sh 的
   gateway 播种行（旧二进制窗口）与 plan-gated-bugfix SKILL.md §7 的 fbt 验收配方
   （每次 bugfix 必做），一并修（owner 2026-11-28 常设裁决：预存问题本期一并修复）。

修完后：验收 TUI 的注册只落在各自 `$WORK` 下，真实 peer_list 不再出现验收进程；
孤儿 `fb-mention` 清掉，`proj-8f` 行立即消失。**零 Go 源码改动**——产品注册/列出
语义保持不变（行为矩阵见下）。

**Owner 裁决（2026-12-01）**：起草中 owner 曾问「能否只列当前项目的 agent」，
经示例澄清后明确裁决：**保持现状，不改产品语义，需要支持跨项目协作**；只修
run-forebrain 验收 harness 把验收 TUI 注册进真实 peer 目录这一个 bug。因此本计划
是本次报障的唯一修复，产品侧项目过滤提案已被 owner 否决，不再立项。

### 行为变化矩阵

| 场景 | 旧行为 | 新行为 |
|---|---|---|
| driver/mcp_acc/p8/term_live 起的验收 TUI | 注册进真实 `~/Library/Caches/forebrain/peers`，出现在所有真实会话 peer_list（busy 带任务预览，idle 挂数小时） | 注册进 `$WORK/peers`，真实会话不可见 |
| model_seed 的 gateway 播种（复用旧二进制 <46022f7c 时） | 旧二进制 gateway 注册进真实目录 | FB env 指向 `$HOME_DIR/peers`，窗口封死 |
| plan-gated-bugfix §7 fbt 验收配方 | 注册进真实目录 | 注册进隔离 home 下 peers |
| 验收 home 开 CC interop（可达：/config 或 config patch） | 注册进真实 `~/.claude/sessions` | CC env 指向隔离目录；目录不存在则 detection false、开关不出现 |
| 真实用户 TUI 的注册/列出/peer_send（含跨项目、idle 唤醒） | 设计内行为 | **不变**（零 Go 改动；跨项目协作保持，owner 裁决） |
| 孤儿 fb-mention（pid 21875） | idle 记录污染真实 peer_list | 会话杀掉；列出立即消失（Alive 滤死进程），死记录 ≤60s 被清 |

## Current state（证据链，executor 零上下文可读）

### 产品侧语义（只读参考，本计划不改）

- `pkg/process/peers.go:280-341` `StartPeers`：TUI 无条件注册；gateway 在 :288-289
  清 `Deps.Peers`、:323-325 注册前返回（commit `46022f7c`）。
- `pkg/process/peers.go:935-948` `sessionStatus`：run 活→busy，审批停→waiting，
  否则 idle。`:963-1001` `subagentsFor`：只列存活子代理，恒 busy。
- `pkg/process/peer_outbound.go:215-277` `candidates()`：只滤 self 与 `!peer.Alive(rec)`，
  **无 status 过滤**；idle TUI peer 列出是设计内（`peer_inbound.go:675-698`
  `deliverPrimary` → `surface.Wake` 唤醒 idle 会话）。
- `pkg/peer/paths.go:181-190` `fbRegistryDir()`：`os.UserCacheDir()/forebrain/peers`，
  注释明写 machine-wide「so that processes with different FOREBRAIN_HOMEs still
  meet」。隔离机制是 env override（`paths.go:14-25`）：
  `FOREBRAIN_PEERS_DIR`（FB 记录目录）、`FOREBRAIN_PEER_SOCKET_DIR`（FB socket 目录）、
  `FOREBRAIN_PEERS_CC_DIR` / `FOREBRAIN_PEER_CC_SOCKET_DIR`（CC interop 两目录）。
- `pkg/peer/paths.go:53-68` `Enabled()`：测试守卫只认 `testing.Testing()`；
  harness 起的**真二进制**不受守卫保护，必须靠上述 env 隔离。
- 死记录清理：`peers.go:449-450` 每 `peerCleanTicks=60` 个 1s tick（≈60s）跑
  `cleanDeadRecordsLocked`；`candidates()`  meanwhile 用 `peer.Alive` 立即滤掉死进程。

### 现场证据（2026-12-01 本机取证）

- 真实目录 `~/Library/Caches/forebrain/peers/21875.json`：pid 21875、name `proj-8f`
  （cwd base "proj" 派生）、surface tui、status idle、version
  `v0.1.2-0.20261130115038-b95549014445+dirty`（＝plan 416 基线 `b9554901`）、
  cwd `/private/var/folders/kw/…/T/forebrain-run-mention/proj`。
- `ps -p 21875`：进程活着，命令行 `$TMPDIR/forebrain-run-mention/forebrain`；
  tmux `fb-mention` 创建于 07:18:10（与记录 startedAt 一致）；`ps eww` 显示其 env
  只有 `FOREBRAIN_HOME=$TMPDIR/forebrain-run-mention/home`，**无任何 FOREBRAIN_PEERS\*
  变量**。
- 起草会话自己的 `peer_list` 亲测返回同一行 `proj-8f idle 5h`（症状复现）。
- 并行 agent forebrain-harness-d5 peer_send 确认：run-mention 不是它的；它自己的
  验收配方内联隔离了 `FOREBRAIN_PEERS_DIR`/`FOREBRAIN_PEER_SOCKET_DIR`（fb-peer-a/b
  两组，tmux fb-a/fb-b，**不动**）。plan 416 已 DONE、worktree 已删 → fb-mention 是孤儿。

### 缺陷落点（6 个启动点，全部只带 home 隔离）

`.claude/skills/run-forebrain/driver.sh:137`（tmux 启动行；`WORK`/`HOME_DIR` 定义在 :12-16）：

```bash
  tmux new-session -d -s "$SESSION" -x 120 -y 40 -c "$PROJ" \
    "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$HOME_DIR $launch 2>$WORK/tui.err; echo EXIT=\$?; exec bash"
```

`.claude/skills/run-forebrain/mcp_acc.sh:105`（独立脚本，镜像 driver 的隔离约定，不 source driver）：

```bash
  tmux new-session -d -s "$SESSION" -x 120 -y 40 -c "$PROJ" \
    "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$HOME_DIR $BIN 2>$WORK/tui.err; echo EXIT=\$?; exec bash"
```

`.claude/skills/run-forebrain/p8.sh:71`（真 DeepSeek provider 版）：

```bash
  tmux new-session -d -s "$SESSION" -x 120 -y 45 -c "$PROJ" \
    "DEEPSEEK_API_KEY=$DEEPSEEK_API_KEY FOREBRAIN_HOME=$HOME_DIR $launch 2>$WORK/tui.err; echo EXIT=\$?; exec bash"
```

`.claude/skills/run-forebrain/term_live.py:130`（Terminal.app 真终端版；`WORK` 定义在 :58，`path()` 是其 join helper）：

```python
    env = "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=%s" % shlex.quote(HOME_DIR)
```

`.claude/skills/run-forebrain/SKILL.md:382-384`（隔离声明只覆盖 home）：

```markdown
- **The driver never touches `~/.forebrain`.** It uses an isolated `FOREBRAIN_HOME`
  under `$TMPDIR/forebrain-run`, so real sessions, history and credentials are
  untouched and `$D reset` is safe.
```

**另外两个启动点（冷读评审发现，一并修）**：

`.claude/skills/run-forebrain/model_seed.sh:44`（driver/mcp_acc/p8 播种模型行时起的
一次性 `gateway start`）：

```bash
  FOREBRAIN_HOME="$HOME_DIR" "$BIN" gateway start </dev/null >"$HOME_DIR/gw-init.log" 2>&1 &
```

当前树构建的二进制 gateway 不注册（`46022f7c`），但三个脚本都是
`[ -x "$BIN" ] || cmd_build`——复用的 `$WORK` 可能留有**早于 46022f7c 的旧二进制**，
其 gateway 会注册。给这一行也内联 FB 两个 env，旧二进制窗口同样封死。

`.forebrain/skills/plan-gated-bugfix/SKILL.md:90-92`（每次 bugfix 必做的 §7 真机验收
配方，只隔离 home）：

```bash
tmux new-session -d -s fbt -x 120 -y 42 \
  'cd <隔离项目目录> && FOREBRAIN_HOME=<隔离临时home> ./build/bin/forebrain; echo EXIT_CODE=$?; sleep 300'
```

不修它，本计划「真实 peer_list 不再出现验收进程」的结论对这条配方不成立。
`.forebrain/skills/.versions/plan-gated-bugfix/v1-v3` 是归档副本，**不碰**。
任务点名的另两个兄弟 skill 干净：tui-render-ab-verify 经 driver.sh 启动
（scripts/drive-card.sh 的 `exec env …` 透传 env），tui-row-edge-audit 只有 capture
解析脚本，无启动点。

### 约定

- 4 个脚本各自独立定义 `WORK`（driver/term_live：`FOREBRAIN_RUN_WORK`，默认
  `$TMPDIR/forebrain-run`；mcp_acc：`FOREBRAIN_MCP_ACC_WORK`；p8：`P8_WORK`），
  隔离 env 一律内联在启动行上——与既有 `FAKE_LLM_KEY=… FOREBRAIN_HOME=…` 同款，
  不引入共享 source 层（脚本间本就互不 source，镜像约定是现状）。
- socket 路径超 103 字节时产品回退 `/tmp/fb-socks-<uid>/<pid>.sock`
  （`paths.go:142-154`）：pid 命名不与真实会话相撞，且**列出由记录目录决定**，
  隔离记录目录即消除污染；socket 回退无需处理。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| shell 语法 | `bash -n .claude/skills/run-forebrain/driver.sh && bash -n .claude/skills/run-forebrain/mcp_acc.sh && bash -n .claude/skills/run-forebrain/p8.sh && bash -n .claude/skills/run-forebrain/model_seed.sh` | exit 0 |
| python 语法 | `python3 -m py_compile .claude/skills/run-forebrain/term_live.py` | exit 0 |
| 验收 run | `FOREBRAIN_RUN_WORK="$TMPDIR/fb-421-verify" FOREBRAIN_RUN_SESSION=fb-421 FOREBRAIN_RUN_PORT=8799 .claude/skills/run-forebrain/driver.sh start hang` | 打印 `started: session=fb-421 …`（内部自动 build ~30s warm＋trust 页自动应答） |
| 停验收 run | 同 env 前缀 `… driver.sh stop` | 打印 `stopped` |
| 记录目录快照 | `ls ~/Library/Caches/forebrain/peers/ \| sort` | 文件名列单（比对用） |

端口 8799 起草时已确认空闲；若被占，换任一空闲端口并全程一致。

## Scope

**In scope**（唯一允许修改的文件）：
- `.claude/skills/run-forebrain/driver.sh`（启动行 1 处）
- `.claude/skills/run-forebrain/mcp_acc.sh`（启动行 1 处）
- `.claude/skills/run-forebrain/p8.sh`（启动行 1 处）
- `.claude/skills/run-forebrain/term_live.py`（env 行 1 处）
- `.claude/skills/run-forebrain/model_seed.sh`（gateway 播种行 1 处，FB 两个 env）
- `.claude/skills/run-forebrain/SKILL.md`（隔离声明 bullet 1 处）
- `.forebrain/skills/plan-gated-bugfix/SKILL.md`（§7 fbt 配方启动行 1 处）
- `plans/421-run-harness-peer-isolation.md`（本文件，收口回填）＋ `plans/README.md`（只追加/更新本计划索引行）

运行时清理（非文件改动，owner 批准本计划即授权）：
- 杀孤儿 tmux 会话 `fb-mention`（pid 21875 的宿主；前置核对见 Step 5）。
- 删除本计划自建的 scratch `$TMPDIR/fb-421-verify`。

**Out of scope**（看起来相关但明确不碰）：
- 一切 Go 源码：`pkg/process/peers.go`、`peer_outbound.go`、`peer_inbound.go`、
  `pkg/peer/*`、`pkg/run/peer_tools.go`——产品注册/列出语义是设计内，不改。
  **特别是 `pkg/process/peer_outbound.go`：并行 agent d5 的 plan 420 已声明要动它。**
- `pkg/tui/zz_probe_delivery_test.go`（d5 的 scratch 探针）、plans/417/419/420。
- tmux `fb-a`/`fb-b`（d5 的在用验收会话，已自带隔离）。
- `.forebrain/skills/.versions/`（归档副本，含 plan-gated-bugfix v1-v3）与
  tui-render-ab-verify / tui-row-edge-audit 两 skill（经 driver 透传或无启动点）。
- 真实 peer 目录里的 dot-tmp 残留文件（`.54251.json.tmp.*` 等）：`ReadRecords`
  只读 `^(\d+)\.json$`，不参与列出，非本 bug。
- 「peer_list 按项目过滤 / 隐藏 idle TUI peer」的产品语义变更：**owner 2026-12-01
  明确否决——需要支持跨项目协作，保持现状**。不立项、不实施。

## Git workflow

- 按 owner 裁决（plan-gated-bugfix）：**直接在当前主树工作区实施，不用 worktree、
  不 commit**；改动留工作区由 owner 审阅。计划文件本身禁止 commit。
- 主树有并行 WIP（d5 等），只改本计划 in-scope 文件；`git status` 里其余改动不碰。

## Steps

### Step 1: 六个启动点补 peer 目录隔离

**4 个 TUI 启动行**（driver.sh:137、mcp_acc.sh:105、p8.sh:71、term_live.py:130）：
在 env 串里、`FOREBRAIN_HOME=…` 之后追加 4 个变量（值一律 `$WORK` 下；
term_live.py 用 `path(WORK, …)`＋`shlex.quote`）：

```
FOREBRAIN_PEERS_DIR=$WORK/peers FOREBRAIN_PEER_SOCKET_DIR=$WORK/socks FOREBRAIN_PEERS_CC_DIR=$WORK/cc-peers FOREBRAIN_PEER_CC_SOCKET_DIR=$WORK/cc-socks
```

- shell 三处：直接内联进 tmux 命令串（shell 变量在双引号内展开，与既有
  `$HOME_DIR` 同款）。
- `term_live.py:130`：
  ```python
  env = "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=%s FOREBRAIN_PEERS_DIR=%s FOREBRAIN_PEER_SOCKET_DIR=%s FOREBRAIN_PEERS_CC_DIR=%s FOREBRAIN_PEER_CC_SOCKET_DIR=%s" % (
      shlex.quote(HOME_DIR), shlex.quote(path(WORK, "peers")), shlex.quote(path(WORK, "socks")),
      shlex.quote(path(WORK, "cc-peers")), shlex.quote(path(WORK, "cc-socks")))
  ```

**model_seed.sh:44**（gateway 播种行）：只加 FB 两个 env（封旧二进制窗口）：

```bash
  FOREBRAIN_HOME="$HOME_DIR" FOREBRAIN_PEERS_DIR="$HOME_DIR/peers" FOREBRAIN_PEER_SOCKET_DIR="$HOME_DIR/socks" "$BIN" gateway start </dev/null >"$HOME_DIR/gw-init.log" 2>&1 &
```

（此处无 `$WORK` 变量，用 `$HOME_DIR` 下子目录，随 home 一起清理。）

**plan-gated-bugfix SKILL.md §7 fbt 配方**：占位符风格同款追加，值挂隔离 home 下：

```bash
tmux new-session -d -s fbt -x 120 -y 42 \
  'cd <隔离项目目录> && FOREBRAIN_HOME=<隔离临时home> FOREBRAIN_PEERS_DIR=<隔离临时home>/peers FOREBRAIN_PEER_SOCKET_DIR=<隔离临时home>/socks FOREBRAIN_PEERS_CC_DIR=<隔离临时home>/cc-peers FOREBRAIN_PEER_CC_SOCKET_DIR=<隔离临时home>/cc-socks ./build/bin/forebrain; echo EXIT_CODE=$?; sleep 300'
```

- CC 两目录**不要预创建**：指向不存在路径时 `ClaudeCodeDetected()` 为 false，
  interop 开关不出现；未来验收若 mkdir 它来测 interop，注册也落在隔离目录内。
  FB 两目录由产品 `Layout.Prepare()` 自动创建，脚本无需 mkdir。

**Verify**:
```bash
grep -c 'FOREBRAIN_PEERS_DIR=' .claude/skills/run-forebrain/driver.sh .claude/skills/run-forebrain/mcp_acc.sh .claude/skills/run-forebrain/p8.sh .claude/skills/run-forebrain/term_live.py .claude/skills/run-forebrain/model_seed.sh .forebrain/skills/plan-gated-bugfix/SKILL.md
```
→ 每文件各 1。`bash -n` ×4（含 model_seed.sh）＋ `py_compile` 全 exit 0。

### Step 2: SKILL.md 隔离声明补全

把 Current state 引的那个 bullet 扩成（保持原句式，追加 peer 目录一句）：

```markdown
- **The driver never touches `~/.forebrain`.** It uses an isolated `FOREBRAIN_HOME`
  under `$TMPDIR/forebrain-run`, so real sessions, history and credentials are
  untouched and `$D reset` is safe. The peer rendezvous directories are isolated
  too (`FOREBRAIN_PEERS_DIR`/`FOREBRAIN_PEER_SOCKET_DIR` under `$WORK`, plus the
  CC pair): they live machine-wide outside `FOREBRAIN_HOME`, so without this an
  acceptance TUI shows up in every real session's `peer_list`.
```

**Verify**: `grep -c 'peer rendezvous directories are isolated' .claude/skills/run-forebrain/SKILL.md` → 1。

### Step 3: 真机验证——修后 driver 起的验收 TUI 不进真实目录

```bash
V="$TMPDIR/fb-421-verify"
mkdir -p "$V"
ls ~/Library/Caches/forebrain/peers/ | sort > "$V/peers-before.txt"
FOREBRAIN_RUN_WORK="$V" FOREBRAIN_RUN_SESSION=fb-421 FOREBRAIN_RUN_PORT=8799 \
  .claude/skills/run-forebrain/driver.sh start hang
```

等到 `started:` 后（driver 内部完成 build/serve/trust/composer）：

```bash
ls "$V/peers/"*.json | wc -l                    # 期望：1（验收 TUI 的记录；同目录伴随一个 <pid>.<hash>.key 属正常）
cat "$V/peers/"*.json | python3 -c 'import json,sys; r=json.load(sys.stdin); print(r["cwd"], r["forebrain"]["surface"])'
# 期望：cwd 以 /fb-421-verify/proj 结尾，surface=tui
ls ~/Library/Caches/forebrain/peers/ | grep -E '^[0-9]+\.json$' | sort > "$V/peers-after.txt"
grep -E '^[0-9]+\.json$' "$V/peers-before.txt" | sort > "$V/peers-before-json.txt"
comm -13 "$V/peers-before-json.txt" "$V/peers-after.txt"
# 期望：无输出（真实目录零新增记录）。删除行属正常噪音（真实会话退出/死记录被清），
# 不算失败；瞬时 .tmp 侧车已被 grep 滤掉。
```

注意：`peers-before.txt` 快照也要按同样 `grep -E '^[0-9]+\.json$'` 过滤后再比
（上面第二条命令已做）。断言只针对**新增**——与 STOP 条件一致。

再停掉并清理：

```bash
FOREBRAIN_RUN_WORK="$V" FOREBRAIN_RUN_SESSION=fb-421 FOREBRAIN_RUN_PORT=8799 \
  .claude/skills/run-forebrain/driver.sh stop
rm -rf "$V"
```

**Verify**: 上面三条断言全过；`tmux has-session -t fb-421` 返回非 0（会话已停）。
注意：`driver.sh start` 内部的 `model_seed.sh` 会起一次 `gateway start`——gateway
不注册（46022f7c），真实目录 diff 为空同时证明了这一点。

### Step 4: 反证（可选但推荐，证明断言有鉴别力）

不修启动行、直接用旧 env 起一次同样的验收 run 会污染真实目录——**不要真做**
（会再次污染）。鉴别力已由现场证据提供：pid 21875 的 env 无 FOREBRAIN_PEERS_DIR
且其记录在真实目录（Current state）。executor 只需确认 Step 3 的 `$V/peers/`
记录确实存在（证明验收 TUI 真的注册了，而不是没起 peer 服务导致假绿）。

### Step 5: 清理孤儿 fb-mention，proj-8f 行消失

**pid 从记录文件读，不硬编码**（重启/pid 复用会漂移）：

```bash
PID=$(python3 -c 'import json; print(json.load(open("'"$HOME"'/Library/Caches/forebrain/peers/21875.json"))["pid"])' 2>/dev/null || echo 21875)
```

（记录文件名 21875.json 是起草时现场；执行时若该文件已不在，用
`grep -l 'forebrain-run-mention' ~/Library/Caches/forebrain/peers/*.json` 重新定位，
找不到则说明记录已被清掉，跳过杀进程、直接验证 peer_list。）

前置核对（全部满足才杀）：

```bash
tmux list-panes -t fb-mention -F '#{pane_pid} #{pane_tty}'
ps -p "$PID" -o pid,ppid,tty,command | grep -F 'forebrain-run-mention/forebrain'  # 期望命中
# 硬关联：forebrain 的 PPID（或 tty）必须等于 fb-mention 的 pane_pid（或 pane_tty）——
# pane_pid 是 zsh wrapper，forebrain 是其子进程；只名字对上不够，防会话名复用杀错。
```

并确认无活 agent 认领（起草时 d5 已 peer_send 否认；plan 416 已 DONE。执行时若
peer_list 出现新 agent 且其 task 明确涉及 run-mention，先 peer_send 问）。
分支：若 pid 已死但 fb-mention 会话仍在（pane 里 `exec bash`），核对 pane 命令行
确属 run-mention 后仍可杀（清孤儿 shell）。

```bash
tmux kill-session -t fb-mention
```

**预期（冷读评审修正）**：tmux kill-session 发 SIGHUP，而交互 TUI 只 notify
`os.Interrupt`（cmd/forebrain/interactive.go:222、pkg/tui/run.go:78），SIGHUP 走
Go 默认终止、**不跑注册自清**——`<pid>.json` 大概率仍在。这是常态，不是失败：
任一活 forebrain 进程的 `cleanDeadRecordsLocked`（peers.go:449-450，每 60 个 1s
tick）会在 ≤60s 内清掉死记录；而 `candidates()` 的 `peer.Alive` 已**立即**把它
滤出列出。

```bash
sleep 65
ls ~/Library/Caches/forebrain/peers/"$PID".json 2>/dev/null   # 期望：不存在
```

仍在则报告（不手动 rm 真实目录文件）。

**Verify**: 起草会话（或任一真实会话）重跑 `peer_list` → 不再出现 `proj-8f`
（kill 后立即成立，不必等文件清理）；`tmux has-session -t fb-mention` 非 0。
fb-a/fb-b 仍在（不碰）。

### Step 6: 收口

- 本文件 Status 改「已实施并真机验收通过（日期）」，追加「验收记录」节
  （Step 3/5 的实际输出摘录）。
- `plans/README.md` 本计划索引行更新为 DONE＋验收日期（只动本计划行）。
- 报告：根因链、4+1 文件改动清单、验证证据、遗留限制；改动留工作区不 commit。

## Test plan

无 Go 测试（零源码改动）。回归面＝harness 自身：

- Step 3 是端到端真机验证：修后 driver 全流程（build→serve→trust→composer）仍工作，
  且注册落在 `$WORK/peers`、真实目录零新增。
- 既有真实会话互见不受影响：Step 5 的 peer_list 仍列出 d5 等真实 peer（产品零改动，
  语义不变）。
- mcp_acc.sh / p8.sh / term_live.py 三处与 driver.sh 是同构一行改，语法检查覆盖；
  不为它们各起一次真机 run：p8 要真 API key，term_live 要 Terminal.app GUI，
  mcp_acc 虽用 fake provider 但其验收流程（MCP 握手）与本缺陷无关——隔离机制
  与 driver 完全同构（同一 env 串约定），driver 的真机 run 已证明该机制生效。
  若 owner 要求全量真机，另说。

## Done criteria（机器可查，全须成立）

- [ ] 4 个 TUI 启动行＋fbt 配方 grep `FOREBRAIN_PEERS_DIR=` 各 1 命中，且同串含
      `FOREBRAIN_PEER_SOCKET_DIR=`、`FOREBRAIN_PEERS_CC_DIR=`、`FOREBRAIN_PEER_CC_SOCKET_DIR=`；
      model_seed.sh 含 FB 两个 env
- [ ] `bash -n` ×4、`python3 -m py_compile term_live.py` 全 exit 0
- [ ] run-forebrain SKILL.md grep `peer rendezvous directories are isolated` 1 命中
- [ ] Step 3 真机：`$V/peers/*.json` 恰 1 个且 cwd 在 scratch 下；真实目录
      `comm -13` 新增为空；stop 后 fb-421 会话不存在；scratch 已删
- [ ] `tmux has-session -t fb-mention` 非 0；真实会话 peer_list 无 proj-8f；
      死记录 ≤65s 内被清（仍在则已报告）
- [ ] `git status --porcelain` 中本计划新增改动仅限 in-scope 7 文件＋plans/421＋
      plans/README.md 本计划行（并行 WIP 原样）
- [ ] 零 Go 源码改动：`git status --porcelain -- pkg/ cmd/ frontend/ editors/` 无本计划新增项
- [ ] plans/README.md 本计划行 DONE＋日期

## STOP conditions

- drift check 任一锚点内容不符（行号漂移不算）→ 停，报告。
- Step 3 真实目录出现新增 `<pid>.json` → env 未生效或产品语义与计划假设不符
  （关键假设：「FB 记录目录完全由 FOREBRAIN_PEERS_DIR 决定」）→ 停，带证据报告，
  不去改 Go 源码。
- `$V/peers/` 为空且验收 TUI 确在跑 → peer 服务没起（可能 binary 太旧或平台守卫），
  断言假绿 → 停，查 `$V/tui.err`。
- fb-mention 的 pane 进程不是 run-mention binary，或有活 agent 认领 → 不杀，报告。
- 需要动 out-of-scope 文件（尤其 peer_outbound.go——d5 plan 420 在用）→ 停，
  peer_send 协调。
- 同一验证失败两次且无明确新证据 → 停，报告。

## Maintenance notes

- 未来给 harness 加新的 TUI 启动点（新脚本/新 launch 行）必须带上这 4 个 env——
  run-forebrain SKILL.md 的隔离 bullet 是提醒落点。已知启动点共 6 处：
  driver.sh / mcp_acc.sh / p8.sh / term_live.py / model_seed.sh（FB 对）/
  plan-gated-bugfix SKILL.md §7 fbt 配方；reviewer 审 harness 改动时盯这一条。
- 产品侧若将来把 rendezvous 目录挪进 FOREBRAIN_HOME（推翻 paths.go:181 的
  machine-wide 裁决），本隔离仍无害（env override 优先），但 SKILL.md 措辞要同步。
- 跨项目列出是 owner 确认的必需能力（2026-12-01 裁决「需要支持跨项目协作」）；
  idle TUI peer 列出 likewise 设计内。后续不得以「名单噪音」为由再提产品侧过滤。
- 验收完杀 tmux 会话是 harness 使用纪律（`$D stop`）；本计划修后即使忘杀，也不再
  污染真实 peer_list（隔离兜底），但孤儿进程仍耗资源，SKILL.md 既有 stop/reset
  指引不变。

## Implementation Status

**VERDICT: APPROVE**（tech lead 复核，2026-12-01）。

- **执行者**：alibaba/deepseek-v4.1-flash-1017（owner 审批时指定），worktree
  `.worktrees/run-harness-peer-isolation`，分支同名，起点 `27afd5d5`，单提交
  `1275ff9e fix(skills): isolate peer rendezvous dirs in acceptance harness launches`
  （7 files +12/−7）。**未 push；已按 owner 指令 ff-only 落 dev `27afd5d5..1275ff9e`
  （2026-12-01），worktree 与同名分支已删**。
- **任务完成度**：Step 1–5 全 done（执行者真机跑通＋评审方独立复跑）；Step 6 由
  评审方按派发指令代为收口（本节＋README 行）。

### 评审方亲跑的验证（不信任报告，全部独立复跑）

- scope：`git diff --stat 27afd5d5..HEAD` = 7 个 in-scope 文件 +12/−7；
  `git status --porcelain` 净；`-- pkg/ cmd/ frontend/ editors/` 零改动。全 diff
  逐行读过，与计划目标形状逐字吻合。
- grep 判据：6 文件 `FOREBRAIN_PEERS_DIR=` 各 1；driver/mcp_acc/p8/term_live/fbt
  五处四 env 同串共现各 1；model_seed FB 对 1；SKILL.md 隔离 bullet 1。
- 语法：`bash -n` ×4 exit 0；`py_compile term_live.py` exit 0。
- **真机独立复跑**（评审方自己的 scratch `$TMPDIR/fb-421-review`、会话 fb-421r、
  端口 8801）：`driver.sh start hang` → `started:`；`$V/peers/*.json` 恰 1 个
  （cwd=…/fb-421-review/proj、surface=tui）；真实目录 `comm -13` 新增为空；
  `stop` → `stopped`、`has-session` exit 1；scratch 已删。
- 运行时终态：`tmux has-session -t fb-mention` exit 1（孤儿已杀）；fb-a/fb-b 仍在
  （d5 的，未碰）；`21875.json` 已不存在（死记录被活进程清掉）；评审方自己的
  `peer_list` 无 proj-8f、d5 正常可见（跨项目语义未动，零 Go 改动）。

### 偏差与判断（均已在派发简报或本节记录）

1. 计划「Git workflow」节（主树实施、不 commit）被 owner 的派发手令覆盖：
   worktree＋分支提交。合并方式待 owner 指令。
2. worktree 构建接线：`third_party/libtokenizers`、`third_party/pdfium` 从主树
   symlink（gitignored，未提交）；主树无 pdfium-fonts 目录故未链；无需
   PKG_CONFIG_PATH，cgo 构建直接过。
3. 执行者留下一个预存孤儿未清：run-mention 的 `fake_provider.py reply 8771`
   （pid 21864，PPID 1）。评审方核实其 env `FOREBRAIN_RUN_WORK=…forebrain-run-mention`、
   端口无消费者后 kill（owner 2026-11-28 常设裁决：预存问题本期一并修复）；
   8771 已释放。
4. 计划 Step 6 文案「4+1 文件」为旧数（实为 7 文件），纯措辞瑕疵，计划正文留痕不改。

### 遗留

- 已落 dev（`1275ff9e`）：主树 skill 即修复版，后续会话与新起的验收 run 直接生效。
- 真实 peer 目录里两个历史 dot-tmp 残留文件不参与列出（ReadRecords 只读
  `^(\d+)\.json$`），非缺陷，未动。