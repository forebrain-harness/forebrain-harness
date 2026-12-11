# Plan 476: 修复 Windows 路径未按 JSON 转义导致的测试失败

## Why this matters

CI run 48473474466（dev `d29c62a1`）在 Windows 上仍有多个失败，其中 `pkg/run` 的 8 个用例
与 `pkg/tool` 的 `TestDeniedRequestPermissionsCapturesRequestedPathsForUI` 有同一条明确错误：
`failed to parse arguments: not valid JSON — invalid character 'U' in string escape code`
（路径 `C:\Users\...` 直接拼进 JSON，`\U` 被当成非法转义）。同类手工 JSON 字符串还可能把
`\t`、`\n` 等路径片段误解为控制字符。目标：所有测试构造的 JSON 参数都经过 JSON 编码，
不再手工拼接 Windows 路径；生产代码不因本计划改变语义。

## Files in scope

- `pkg/run/orchestration_llm_test.go`
- `pkg/run/permissions_test.go`（只检查/修正路径参数拼接）
- `pkg/tool/request_permissions_test.go`
- `pkg/tool/shell_tool_test.go`
- `pkg/tool/shell_output_test.go`
- `pkg/process/run_executor_test.go`
- `pkg/gateway/wsevents_test.go`
- `pkg/gateway/mention_test.go`
- `pkg/gateway/server_test.go`
- `pkg/gateway/skill_versions_test.go`
- `pkg/migrate/workbuddy_assets_test.go`
- 其他扫描发现、确属测试 JSON 构造的 `_test.go`

**Out of scope**: 任何生产 `.go` 文件；非 JSON 拼接的 POSIX 路径语义断言；`continue-on-error`。

## Required approach

1. 扫描 `_test.go` 中手工拼进 JSON 的变量，至少覆盖：
   - `` `{"file_path":"`+path+`"}` ``
   - `` `{"path":"`+path+`"}` ``
   - `` `{"command":"`+command+`"}` ``（命令内包含 Windows 路径）
   - `fmt.Sprintf` 的 JSON 模板中把路径用 `%s` 插入而未用 `%q`/JSON 编码
   - 嵌套 `tool_meta_json`/`arguments` 字符串：先 `json.Marshal` 内层，再 `json.Marshal`/`%q` 外层。
2. 优先用已存在的包内 `quoteJSON` / `escapeJSONPath` 测试 helper；同包没有 helper 时新增一个
   `json.Marshal` 的 `quoteJSON(string) string`（失败 `t.Fatal` 或返回错误，不要忽略错误）。
   不要跨包共享测试 helper。
3. 只改测试参数构造；期待值、断言和生产行为保持字节级一致。
4. 对同一机制中的潜在未失败点一并修正，避免下个 Windows 用例复现。

## Verification

在 Windows 本机、隔离 worktree：

```bash
gofmt -l pkg/run pkg/tool pkg/process pkg/gateway pkg/migrate
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run ./pkg/tool ./pkg/process ./pkg/gateway ./pkg/migrate
CGO_ENABLED=1 go test -tags fts5 -run 'TestEditOutsideWorkspaceAppliesAfterApproval|TestEditOutsideWorkspaceDeniedWhenApprovalsAreOff|TestEditInsideWorkspaceNeedsNoApproval|TestEditInsideAnotherPrimaryWorkspaceStaysRefused|TestEditInsideForebrainHomeAsksOnceAndLetsItsReadThrough|TestEditOutsideWorkspaceFromSubagentAsksForApproval|TestEditFromReadOnlySubagentStaysBlocked|TestToolOrchestrationEmitsSingleToolStepPairForSelfReportingTool|TestDeniedRequestPermissionsCapturesRequestedPathsForUI' ./pkg/run ./pkg/tool
```

要求全部 PASS。若本机因缺少 PDFium 等第三方依赖无法编译，记录确切错误并仅以 `go vet` 与静态扫描报告，不得声称测试通过。

## Done criteria

- 上述定向测试全 PASS（或被证明与本改动无关的环境编译失败）。
- `git diff` 仅测试文件；生产文件零改动。
- `rg` 不再命中把含路径变量直接插入 JSON 字符串的未转义模式（排除已经 `quoteJSON`/`escapeJSONPath`/`json.Marshal` 的）。
- 报告列出全部修改文件和残留风险。

## Implementation Status

**2026-12-10：JSON 转义类完成；完整 Windows 套件仍有非 JSON 路径语义失败。**

- Worktree `.worktrees/475-windows-paths`，分支 `plan-475-windows-paths`，基线 `d29c62a1`；提交 `b56672ec`（11 文件）＋`ffdfb3b4`（migrate fixture 2 文件）。未 push、未 merge。
- 13 个测试文件统一使用 `quoteJSON` / `escapeJSONPath` / `mustJSON` / `testkit.JSONPath`；生产 `.go` 零改动。工作树干净，gofmt 空，`go vet` 五包 exit 0。
- Reviewer 用 `go test -overlay`（主树原生依赖）复核：13 文件全部编译；`TestDeniedRequestPermissionsCapturesRequestedPathsForUI` PASS；`pkg/run` 定向 5/8 PASS，另外 3 个已越过 JSON 解析，停在独立的沙箱临时根/TMPDIR 语义；`pkg/migrate` 失败由 24 降到 7，剩余均为非 JSON 路径语义；网关/终端/shell 抽样通过。
- 全量 Windows CI 仍需推送后验证；`continue-on-error` 未删除。
