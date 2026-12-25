# Plan 578: 集成文档的端口与鉴权段改回与代码一致，过期的网关调用点台账重算

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- docs/integration/batch-tasks.md docs/gateway-callsites.md`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: docs
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

`docs/integration/batch-tasks.md` 是仓里唯一一份给**外部调用方**看的集成指南（631 行），里面两处与代码矛盾：

1. 网关默认地址写成 `http://127.0.0.1:8787`（`:7`、`:57`、`:75`、`:101`、`:597`），
   而代码默认是 `127.0.0.1:6060`（`pkg/home/seed.go:85`、`pkg/config/load.go:748`、
   `pkg/gateway/http_server.go:65,238,625,671`，其它文档也都是 6060）。
2. §2 写了 `gateway.auth.mode: token  # none | token`，但 `pkg/config/config.go:13-19` 的
   `GatewayAuth` 只有 `Token` 一个字段，注释明确写着「`no authentication` mode is gone，空令牌是
   配置错误而不是关掉鉴权的开关」（owner 2026-10-31，plan 206）。跟着文档写 `mode: none` 的人
   会以为关掉了鉴权，实际什么也没发生。

另一份 `docs/gateway-callsites.md` 是 2026-08-30 生成的「待删代码调用点」台账，表里 9 个文件有 8 个
已经不存在（`post_turn_runtime.go`、`supervised_run.go`、`auto_compact.go`、`approval_ws.go`、
`network_approval.go`、`run_input.go`、`run_cancel.go`、`channels_bind.go`），只剩
`slash_handlers.go` 还在。台账现状是误导：读者分不清哪些已删、哪些还开着。

## Current state

- `docs/integration/batch-tasks.md:7`：

```
- 默认网关地址：`http://127.0.0.1:8787`（由 `gateway.http_addr` 配置）
```

- `docs/integration/batch-tasks.md:52-70`（§2 鉴权段的开头）：

```yaml
gateway:
  http_addr: 127.0.0.1:8787
  auth:
    mode: token            # none | token
    token: ${FOREBRAIN_GATEWAY_TOKEN}
```

```
`mode: token` 时，每个请求必须带下面任意一种凭据（决策点是
`pkg/gateway/controlplane.go` 的 `authorizeControlPlane`，HTTP 中间件与 websocket 握手用的是
同一个函数）：

- 请求头 `Authorization: Bearer <token>`
- 请求头 `X-API-Key: <token>`
- 网页登录后浏览器自动携带的会话 cookie —— **只对同源请求有效**，写操作还会校验 `Origin`
```

- `pkg/config/config.go:13-19`（权威语义）：

```go
// GatewayAuth holds the token every control-plane request has to carry. Token
// is the only authentication the gateway has: the owner decision (plan 206) is
// that the "no authentication" mode is gone, so an empty token is a
// misconfiguration rather than a way to turn authentication off.
type GatewayAuth struct {
	Token string `yaml:"token,omitempty" json:"token,omitempty"`
}
```

- `docs/gateway-callsites.md:1-5`（台账头）与表格 19 行；其中只有 `server.go` 与
  `slash_handlers.go` 两个文件还存在。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| 端口核对 | `grep -rn "127.0.0.1:6060" pkg/home/seed.go pkg/config/load.go` | 各命中 1 处 |
| 旧地址清查 | `grep -rn "8787" docs/integration/batch-tasks.md` | 修完后无输出 |
| 鉴权字段核对 | `grep -n "type GatewayAuth" -A3 pkg/config/config.go` | 只有 Token 一个字段 |
| 台账重算 | `grep -rn "func .*Handle[A-Za-z]*Slash" pkg/gateway` | 列出仍在的符号 |

## Scope

**In scope**:
- `docs/integration/batch-tasks.md`
- `docs/gateway-callsites.md`

**Out of scope**:
- 一切 `.go` 文件与 `pkg/` 下的代码注释。
- 文档站（独立仓库 `forebrain-harness.github.io`，不在本仓库里）。
- `docs/zh/**`（`docs/integration/batch-tasks.md` 没有中文镜像，先 `ls docs/zh` 确认；若有同名文件，写进报告）。

## Git workflow

- Worktree: `.worktrees/578-docs-integration-freshness`，从 `dev` HEAD 建。
- 两个文件各一个提交；不要 push。

## Steps

### Step 1: 端口改成 6060

`docs/integration/batch-tasks.md` 里把全部 `8787` 改成 `6060`（`:7`、`:57`、`:75`、`:101`、`:597` 及
任何 `grep` 命中的其它位置）。不要改文档结构，只换数字。

**Verify**: `grep -rn "8787" docs/integration/batch-tasks.md` → 无输出；
`grep -c "6060" docs/integration/batch-tasks.md` → 与改动前的命中数一致

### Step 2: 鉴权段按代码重写

把 §2 的 yaml 块改成（去掉 `mode:`）：

```yaml
gateway:
  http_addr: 127.0.0.1:6060
  auth:
    token: ${FOREBRAIN_GATEWAY_TOKEN}
```

并把紧接的一句「`mode: token` 时，每个请求必须带……」改成「网关没有「关闭鉴权」的模式：`token` 为空
就是配置错误（请求一律 401），每个请求必须带下面任意一种凭据（……）」。三条凭据清单保持原样
（它们与 `authorizeControlPlane` 一致：`Authorization: Bearer`、`X-API-Key`、同源会话 cookie +
写操作校验 `Origin`）。

**Verify**: `grep -n "auth:" -A3 docs/integration/batch-tasks.md | head` → 只剩 `token:` 一行；
`grep -n "mode:" docs/integration/batch-tasks.md` → 无输出（若别处真有 `mode:`，确认那不是这条鉴权说明）

### Step 3: 重算 `docs/gateway-callsites.md`

对表里每一行执行两步核实：文件是否存在（`ls pkg/gateway/<文件>`）；符号是否还在
（`grep -rn "<符号>" pkg/gateway`）。然后：

- 只保留仍然存在的行（按现状预计只剩 `server.go` 与 `slash_handlers.go` 相关的几行）；
- 表头「生成依据」那一行把日期改成当天（`2026-12-25` 或你实际执行的日期）；
- 在文件开头加一句现状说明：「本表只列**仍然存在**的待删调用点；已删文件的行在 2026-12-25 重算时移除。」
- 若一行都不剩，就删除整个文件并在报告里说明。

**Verify**: 对表里留下的每个文件：
`for f in $(grep -o '`[a-z_]*\.go`' docs/gateway-callsites.md | tr -d '`' | sort -u); do test -f pkg/gateway/$f || echo "MISSING $f"; done` → 无输出

## Test plan

文档计划没有自动化测试：判据是上面的 `grep` / `test -f` 命令，以及人工复读一遍改过的两段。

## Done criteria

- [ ] `grep -rn "8787" docs/integration/batch-tasks.md` 无输出
- [ ] `grep -n "mode: token" docs/integration/batch-tasks.md` 无输出
- [ ] 台账里提到的每个 `.go` 文件在 `pkg/gateway/` 下存在（上面那条循环无输出）
- [ ] `git status` 只有 scope 内 2 个文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `pkg/config/config.go` 的 `GatewayAuth` 里出现了 `Mode` 字段（说明代码追回了文档，那就不是文档问题）。
- `docs/integration/batch-tasks.md` 里写的默认端口在实际代码默认值里也不是 6060（先核 `pkg/home/seed.go`）。
- 发现 `docs/zh/` 下有同名文件的镜像需要同步（它在 scope 外，报告即可）。

## Maintenance notes

- 这两份文件都不在文档站里，改完不需要同步外部仓库。
- 评审重点：§2 重写后有没有把「空 token = 配置错误」这个语义写反；台账重算时有没有误删仍然存在的行。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: `qkey/kmodel_latest@default`, isolated worktree
  `.worktrees/578-docs-integration-freshness`, branch
  `578-docs-integration-freshness` from `26983161`, two commits `4a1bd443`
  (`docs/integration/batch-tasks.md`) and `61a1e464` (`docs/gateway-callsites.md`);
  rebased onto `dev` `c5a35f7c` → `783804d3`, `58fa7734`; 2 files, +10/−22.
  Landed on `dev` by `git merge --ff-only` (`c5a35f7c..58fa7734`); worktree and
  branch removed; not pushed. `scripts/check-commit-message.sh` passed on both
  messages.
- **Checks re-run by the reviewer in the worktree**:
  `grep -rn "8787" docs/integration/batch-tasks.md` no output ·
  `grep -n "mode: token" docs/integration/batch-tasks.md` no output ·
  the plan's `test -f pkg/gateway/<file>` loop over every `*.go` named in the
  ledger prints nothing (only `server.go` and `slash_handlers.go` remain).
- **Noted, left as found**: the ledger's 「调用点」 column still carries the
  2026-08-30 wording, which has drifted — `AttachREST` is now called from
  `pkg/appserver/appserver.go:132` and `pkg/gateway/serve_run.go:359`,
  `HandleChatWS` is routed in `pkg/gateway/controlplane.go:471`. The plan scoped
  this change to removing dead rows; correcting that column is a separate call.
- `docs/zh/` does not exist in this repository, so no Chinese mirror needed
  synchronising.
