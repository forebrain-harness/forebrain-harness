# 581 记忆召回入口与记忆管理：四份原型评审与重设计方案

- 基线：`7bc1f349`
- 评审对象：
  - `plans/581-memory-recall-tui-prototype.html`
  - `plans/581-memory-recall-web-prototype.html`
  - `plans/581-memory-recall-vscode-prototype.html`
  - `plans/581-memories-panel-prototype.html`
- 结论：**交互骨架可以保留，数据模型、指标定义和管理面的落地方式必须重做**。原型 HTML 不能直接进入开发。

---

## 1. 总结论

四份原型共享的两个边界是对的，应当保留：

1. **只读召回视图与写管理分离**：TUI footer 的 `memories`、web / VS Code composer 的 chip 只查看“本会话召回了什么、模型引用了什么”，不提供编辑、删除、开关；管理动作统一去 `/memories` 面板或记忆管理页。
2. **入口形态**：footer / composer chip → 只读浮层 / overlay → 条目详情 + 管理入口。信息层级清楚，三端可以保持一致。

但四处核心设计不成立，需要推翻重来：

- **“有用”信号重复造轮子**：代码里已经有模型主动输出、引擎解析、持久化并暴露给前端/网关的 `memory_citation` 通道；原型完全忽略它，又设计了一个 `memories_report_usage` 工具，并与它并存。这会造成两个真相来源、双份模型指令、双份校验/展示接线。
- **指标定义会被结构性压低，且文案过度断言**：原型把注入的 `memory_summary.md` 算进召回分母，却没有让模型可上报/可引用摘要；把只返回文件名的 `memories_list` 算作“进入上下文”；把一轮上报与整段会话召回混在一起；把 `used ÷ recalled` 叫“召回率”；把 `3,300 tok per turn` 写成固定值；完全漏掉子代理 worker session。更严重的是把“模型没上报”直接写成“0% 本身就是结论：没有一条改变了做法”，这是无法由数据推出的判断。
- **引用位置不可核验**：现有 citation 只记录路径与行号，注入的 `memory_summary.md` 与 pending 笔记在渲染时没有原文件行号，导致模型无法给出准确范围；原型详情只展示 note 与“行号如有”，没有把 cited 记忆在记忆文件中的准确位置展示出来，用户无法核对“到底引用了哪几行”。重设计必须让 cited 记忆可精准溯源：注入内容带原文件行号，引用必须带范围，详情展示带绝对行号与高亮的源文件窗口。
- **管理面建立在过时现状上**：web 端已经有完整的 `/memories` 与项目空间记忆页（列表、搜索、分页、编辑、清空、删除、核心文件保护），原型却按“web 只有一张文件表”来新建 `MemoriesPanel.vue` 全量重写；同时把 `Global → Shared` 改名词条和“会话态状态”塞进管理面，扩大范围且制造术语不一致。

---

## 2. 逐稿结论

| 原型 | 保留 | 必须修改 / 推翻 |
|---|---|---|
| `581-memory-recall-tui-prototype.html` | footer `memories 3/6`、只读 overlay、召回列表（含 cited 标记）、条目详情、`/memories` 管理指引、空状态、cited 详情的源行号与高亮 | 指标定义、固定 token 数、“按 ⏎ 打开”、与 `/memories` 同名标题、无子代理归属、无快照/截断信息、把 0% 当结论、无实际实时刷新设计；整体仍按 P0-1 至 P0-6 修正 |
| `581-memory-recall-web-prototype.html` | composer chip + 输入框旁只读 popover、条目详情里的理由块、底部管理链接、窄屏布局、cited 详情的源行号与高亮 | 同 TUI 的指标/数据问题；“web 只有一张文件表”的现状判断；`GET /api/sessions/{id}/memories` 路径错误；管理链接指向不明确；fixture 使用真实记忆内容；可访问性与刷新时机未定义 |
| `581-memory-recall-vscode-prototype.html` | 复用 web 组件的方向、`ComposerBar.vue` chips 行位置、只读 popover 视觉、cited 详情的源行号与高亮 | 同 web 的问题；没有说明 VS Code 端管理页命令/本地化/项目作用域如何解析；未验证 webview 能否直接拿项目记忆所需的 project id |
| `581-memories-panel-prototype.html` | 读写分离原则、核心文件只能编辑/清空不能删除、新建只允许笔记、清空分作用域、确认层默认落在“返回” | 用新 `MemoriesPanel.vue` 重写已有 web 管理页；`Global → Shared` 改名混入本期；管理面显示 `in prompt / pending / searchable` 会话态；按 `###` 标题解析冻结指令；低估 TUI 全量 CRUD 与 VS Code 管理页的工程量和规则复用；清全部覆盖范围文案不准确；残留 `This chat` / `chatRows` / `ctxMode` 的旧三视图代码与 fixture |

---

## 3. 必须推翻/修正的设计问题（带源码证据）

### P0-1：已经有结构化“用到的记忆”通道，不要再并存第二个上报工具

现有代码链路是完整的：

- 提示词要求模型在最终回复末尾输出隐藏块 `<oai-mem-citation>`，每行格式为
  `<file>:<line_start>-<line_end>|note=[<how memory was used>]`，并明确“只引用实际用过的记忆文件”。见 `pkg/memory/templates/read_path.md:32-45`。
- 流式过滤与解析：`pkg/memory/citations.go`（`StripAndParseCitations`、`parseCitationEntry`）；模型输出会先被 `memoryCitationLLM` 剥离隐藏标记，再合并到消息的 `MemoryCitation`。见 `pkg/run/memory_llm.go:558-655`。
- 持久化：作为消息 part 类型 `memory_citation` 存入状态库。见 `pkg/state/message_parts.go:19`、`:320-322`、`:398-399`。
- 会话消息 API 已经返回 `memory_citation`。见 `pkg/gateway/api_extra_sessions.go:896`、`:1152-1154`。
- 前端类型定义也已存在，只是还没有任何组件渲染。见 `frontend/src/lib/api.ts:220-233`。

原型中“引擎不知道模型用没用，只能等 recap 猜”的前提不成立。新增 `memories_report_usage` 的代价远大于原型估计：

- 要改安全/权限分类、卡片事实、展示标题、TUI 审批/展示、VS Code 审批文案、工具描述、golden 测试等（参考 `memories_*` 现有接线范围：`pkg/tool/session_tools.go:83-110`、`pkg/tool/card_facts.go`、`pkg/tool/display_header.go`、`pkg/safety/engine.go` 等）。
- 与 `<oai-mem-citation>` 并存时，两个信号都依赖同一个模型自述，没有更客观；模型可能只走其一或两者都报，UI 需要合并去重、处理冲突，还多一套指令成本。

**重设计结论**：

- v1 以 `memory_citation` 作为“模型引用/使用了哪些召回记忆”的唯一信号，不再新增 `memories_report_usage`。
- citation 统一使用带准确行号的格式 `path:start-end|note=[...]`，**不再把“无行号引用”作为新引用的正常形态**。注入的摘要与 pending 笔记在渲染时显示原文件行号，模型按行号引用；实际打开或搜索到的文件本来就带行号。
- 解析器对模型漏写行号的记录保持容忍（解析为 `line_start = line_end = 0`，仍可匹配召回条目、计入比例），但详情必须明确显示“未记录位置”，不得伪造高亮；新提示词要求每条引用都带范围。
- 如果后续确实需要 `impact` 分类或工具卡片，应作为**替换** citation 的单一通道立项，而不是并存。
- 理由块直接显示 citation 的 `note`，不再额外设计 `changed-approach / confirmed / prevented-mistake` 三档枚举作为 v1 必选项。

### P0-2：召回集合不能按冻结字符串的 `###` 标题拆分，也没有持久化清单

管理原型（`plans/581-memories-panel-prototype.html:235`）和召回原型都假设“读 `fb_session_prompt_state` 里 `memory_instruction|*` 的冻结文本，按 `### Project memory` / `### Global preferences` / `### <笔记路径>` 拆出条目，不新增记账”。

实际代码中：

- 注入模板由 `pkg/memory/instruction.go` 渲染：`RenderTurnInstruction`（`:106-125`）、`renderRecallSection`（`:146-195`）、`renderPendingNotesSection`（`:253-283`）。摘要正文来自文件，可以包含任意 Markdown（包括 `###` 标题）；pending 笔记正文也直接 `### %s` 拼接（`:279`），同样可能含标题。
- `memory_summary.md` 会按预算截断（`:209` 调 `truncateTextToTokenBudget` → `MiddleTokens`），实际进入上下文的 token 数不一定是预算值。
- pending 笔记先全部拼成一个 body，再对整体做 `MiddleTokens` 截断（`:281`），被截掉/部分截掉的条目无法从最终字符串可靠还原。
- 同一会话可能有多个指令变体（主线程 / 子代理、不同 project key、`ProjectOnly` 等），键由 `memoryInstructionVariantKey` 生成（`pkg/run/memory_llm.go:531-549`）。

**重设计结论**：

- 在渲染记忆指令时同时生成**结构化召回清单**（每个条目：模型可见路径、作用域、类型、来源、实际进入上下文的 token、是否截断、带原文件行号的内容快照或片段），并与冻结指令一起持久化；渲染函数返回值需要从纯字符串扩展为“文本 + 清单”。
- 注入渲染必须给摘要与 pending 笔记的每一行标注**原文件绝对行号**（标记本身不计入条目内容 token）；即使预算截断中间部分，可见行仍保留原文件行号，并插入不可引用的省略标记。pending 笔记改为逐条按原文件行号渲染，不能再整段拼接后再做 `MiddleTokens` 截断而丢失行号映射。
- 清单中的源内容快照用于后续解析引用位置；不能用查看时的当前文件内容替代召回时模型看到的内容。
- 不解析冻结文本还原条目；不按标题猜。
- 按新库设计，不做旧会话迁移、回填或兼容展示；所有新会话都必须在渲染记忆指令时持久化结构化清单。

### P0-3：指标定义与命名不成立

原型定义（TUI 原型 `:111-113`，web `:158-159`，VS Code `:164-165`）：

> 召回 = 这一轮进入上下文的记忆条目……`memories_list`……  
> 有用 = 模型用 `memories_report_usage` 上报且路径落在召回集里  
> 召回率 = 有用 ÷ 召回

问题逐条：

1. **摘要条目无法进入分子**：注入的 `memory_summary.md`（项目和全局各一条）是分母中的两条，但现有提示词把摘要称为“已提供、不要再次打开”（`pkg/memory/templates/read_path.md:14`），citation 例子与路径说明也只列 `MEMORY.md`、`rollout_summaries/...`、`skills/...`（`:45`），且行号范围是必填。原型 fixture 的 6 条召回里正好有 2 条是摘要，其 3 条上报全是已打开文件/笔记，等于把分母上限压到 4/6。评审示例里的“模型全报有用”在这个契约下实际做不到。
2. **`memories_list` 不应计入召回内容**：它的结果只包含路径与类型，没有正文（`pkg/memory/backend.go:105-117` 的 `ListResponse`）。模型只列了目录不代表记忆内容进入上下文。应排除，不进入召回集合，也不在只读入口展示。
3. **`memories_search` 与 `memories_read`**：搜索结果包含匹配内容片段（`pkg/memory/backend.go:158-164`），可以计入召回；按命中路径去重，不按每次查询计数。读取结果有 `Truncated` 字段（`backend.go:437`），需带上截断标记。
4. **“这一轮”与“本会话”混用**：标题写本会话，说明写本轮；用户要评估的是**当前会话**中召回的记忆有多少被实际用到。必须统一为会话级聚合（含子代理 worker session），条目详情里再展示时间、来源代理、消息归属。
5. **“召回率”不是工业界定义的召回率**：`有用 ÷ 召回` 是已召回集合内的采用/精度类指标。产品文案用“被引用占比 / 引用率”，界面直接显示 `M cited / N recalled` 与 `P% cited` 即可，不写计算公式；如需完整定义，放在帮助文档中，不要塞进主面板。
6. **0% 不能下结论**：模型没输出 citation 只能说明“本次没有引用记录”，不能证明“没有帮助”。未引用可能是没用、也可能漏报。文案必须写成“模型未引用任何召回记忆”，并保留漏报可能性说明；去掉“0% 本身就是结论”。
7. **固定 token 数是错的**：预算是项目摘要 1900 + 全局摘要 600 + pending 合计 1200（`pkg/memory/instruction.go:22-30`），上限 3700 而非 3300，且实际值随文件大小/截断变化；此外记忆指令还包括规则文本。数据层应基于实际冻结内容用已有估算器计算单条内容 token；界面不展示会话级 token 汇总或“每次调用/每轮”成本，单条 token 只在条目详情中以明确归属该条目的形式出现（如 `742 tokens`）。

**重设计指标**（建议默认）：

- 统计范围：当前会话主会话 + 其所有后代子代理 worker session（`fb_sessions.parent_session_id`，见 `pkg/state/schema.sql:76,99`；worker 创建于 `pkg/run/subagent.go:2063-2075`）。
- 召回集合：记忆指令清单中的条目（摘要、pending 笔记，按实际注入）+ 所有真实把记忆正文带进上下文的工具结果（`memories_read`、`memories_search`、对记忆根目录执行的通用 `read_file` / `grep`；`memories_list` 排除），按规范化路径去重。
- 引用/采用集合：持久化的 `memory_citation` 条目（主会话 + 子代理消息），按同一规范化路径匹配召回集合；只有匹配到召回条目的引用才保留并计数，同一条目被引用多次只计一次，详情保留所有有效引用记录（代理、时间、准确行号范围、note），并为每条引用解析出源文件行窗口用于高亮。无法匹配召回条目的引用（拼错路径、引用工作区文件或其他未召回内容）属于模型错误引用，由收集器内部识别并丢弃，不进入响应数据、不计入比例、不在任何界面展示；采集缺口必须按本期要求全部修复，不能用过滤掩盖漏账。
- 展示：`M/N` 与百分比；分子叫“被引用”而不是“有用”；分母叫“召回”。N=0 时不显示 chip；M=0 时显示 `0/N` 并附“模型未引用召回记忆，可能未使用或未上报”。

### P0-4：子代理被完全遗漏

原型 fixture 里出现了 `by: 'subagent: verification'`，但没有说明数据如何跨 worker session 聚合。实际每个子代理是独立的 worker session，带 `source = subagent`、`parent_session_id`（`pkg/run/subagent.go:2063-2075`），有自己的记忆指令冻结值、自己的工具调用和 citation 消息。如果只读当前 session 的 prompt state / messages：

- 子代理的召回条目会缺失；
- 子代理引用会被当作 unknown；
- 用户会把主会话的窄集合误认为整个任务真实消耗的记忆。

**重设计结论**：召回与引用收集必须递归/遍历后代 session，并保留归属（main / subagent 名称或 id）；同一路径跨代理去重为一条时，详情里列出每个代理的来源与引用。若子代理项目作用域不同，按实际 project key 区分，不能把两个项目的同名文件合并。

### P0-5：管理面照错了现状，且混入无关改动

- **web 现状**：`/memories` → `frontend/src/views/MemoriesView.vue`（全局作用域），项目空间 `/projects/:id/memory` → `frontend/src/components/project/ProjectMemory.vue`（项目作用域），二者共用 `frontend/src/components/memory/MemoryFilesPanel.vue`。已具备分页、排序、搜索、编辑（FileEditor）、删除、批量删除、核心文件不可删只能编辑/清空、版本提示等能力（`MemoryFilesPanel.vue` 全文；路由 `frontend/src/router/index.ts:82,120-125`）。唯一明显缺口是**没有“新建笔记”入口**（组件内只有编辑现有行）。
- 因此：**不要新建 `MemoriesPanel.vue` 重写**；在现有页面上补“新建笔记”（写入 `notes/<UTC>-<slug>.md`，沿用现有 PUT `/api/memories/file` 与安全规则）和所需导航即可。原管理原型 `:257-258` 的三端同一个 `MemoriesPanel.vue` 不成立：TUI 是 Go TUI 渲染，不可能是 Vue 组件；能复用 Rules/安全约束，不能复用组件。
- **Global → Shared 改名**：管理原型 `:266-267` 把用户面术语从“全局记忆”改成“共享记忆”，但磁盘目录与工具路径仍是 `global/`，现有文案（`frontend/src/locales/index.ts:2477-2497`、审批文案 `chat.approvalMemoryScopeGlobal`）、模型提示词/模板与 golden 测试都基于 global。这个改名不是需求的一部分，且会制造“界面叫 Shared、模型路径写 global”的长期不一致。本期**不做**；三端统一沿用现有“全局记忆 / Global memory”。
- **管理面不应出现会话态**：管理原型在文件行上显示 `in prompt` / `pending` / `searchable`（`:227`、fixture `:294-316`），这是当前会话的召回状态，随会话和指令变体变化，不是记忆库属性。管理面只展示库事实：路径、大小、更新时间、是否核心、预览、作用域。召回状态只在只读入口里展示，正好符合原型自己宣称的“管理面里没有召回率”。
- **TUI `/memories` 现状被低估**：目前只有功能开关和重置选择（`pkg/tui/overlays.go:6005-6045`、`pkg/tui/commands.go:2480-2590`、`pkg/tui/chat_slash.go:1476-1516`），`ResetMemories` 只有 `all bool`（项目 / 全部），没有单独的“清全局”操作，也没有列表/读/写/删记忆文件的服务接口。要按管理原型做完整 CRUD，需要先把网关里已成熟的文件规则抽成共享层（或复制同一实现），包括：
  - 路径限制：`resolveMemoryFilePath` / `resolveMemoryFilePath` 相关规则（`pkg/gateway/memories_api.go:235-350`：禁止绝对路径、越界、隐藏项、符号链接）；
  - 核心文件保护：`memoryCoreFiles` + 删除拒绝（`:232-237`、`:641-690`）；
  - 新建扩展名白名单 `.md/.txt/.json`（`:590-640`）；
  - 2 MiB 读写上限、隐藏目录跳过（`:239-242`、`:352-408`）。
  这些规则不能只写在网关里而让 TUI 另写一套，否则安全边界会漂移。
- **VS Code 管理页**：原型只用一句“命令 `Forebrain: 管理记忆`”带过，但 `editors/vscode/package.json` 里目前没有内存相关命令，`App.vue` 也没有记忆页面；需要补扩展 host 命令/激活、webview 页面或设置页入口、中英文案，以及当前工作区/会话到项目 id 的解析（webview 已有项目列表与 RPC transport，可代理现有 `/api/memories/*`，但作用域选择不是自动的）。这不是一个“直接 import 组件”就能完成的小改动。

### P0-6：接口、安全与隐私

- **路由前缀写错**：原型写 `GET /api/sessions/{id}/memories`，现有会话路由挂在 `/api/chat/sessions` 组下（`pkg/gateway/api_routes.go:162-171`），应使用 `GET /api/chat/sessions/:id/memories`（前端 baseURL 已带 `/api/v1`）。TUI 不经过 HTTP，调用同一个 Go 收集器即可。
- **鉴权与归属**：新端点必须复用现有会话 API 的鉴权/agent 归属约束，只能读本会话及其子代理所属 agent 的记忆；项目 key 从会话记录解析，不能信任查询参数传入任意 project id/路径。引用或工具结果中的路径只能用于匹配清单，不能据此任意读取文件系统。源文件窗口与片段来自召回时的持久化快照/工具结果；如需从当前文件补齐上下文，必须先做根目录内安全解析，且不得改变引用时的行号含义。返回的片段、源窗口行数与条目/引用数量都限制长度。
- **作用域泄漏**：`ProjectOnly` 会话的注入清单不含全局摘要/pending 笔记（`instruction.go:158-170,256-261`）；新入口不得为了展示而额外读取全局文件。确实通过工具读取的条目按实际结果计入。
- **原型 fixture 使用了真实记忆内容**：web/VS Code/TUI 原型与 panel 原型内含工作区真实记忆条目（含用户偏好、路径、提交习惯等）。原型/计划入库前应替换为合成样例，避免把个人/项目记忆内容带进仓库历史。
- **TUI 键盘冲突**：原型说“点它或按 ⏎ 打开”（TUI 原型 `:391`），但 ⏎ 在 composer 是发送消息，焦点在输入区时不能抢占。需要单独的、不冲突的快捷键或 slash 命令，或仅在 footer 获得焦点时打开；具体键位按 TUI 现有输入/面板约定确定。另外浮层标题不能也叫 `Memories`（与 `/memories` 管理面板同名），应改为 `Memory recall`，并用次级标签 `this session` 或紧凑副标题说明范围（依靠留白/位置区分，不使用圆点分隔符）。
- **管理链接目标不明确**：web 端一个“Manage memories”指向哪里？本会话可能同时召回项目与全局条目。默认建议：有项目时进 `/projects/:id/memory`，并在页内提供全局管理入口；或在浮层底部给出两个作用域链接（仅当对应作用域有条目时）。VS Code 的管理页需要作用域切换。TUI 只留一行 `Manage: /memories`。

---

## 4. 重设计方案

### 4.1 产品边界

- **只读入口**：TUI footer `memories`、web / VS Code composer chip；只做查看：召回清单、引用记录、条目详情、引用占比、管理入口。默认界面只给最少必要信息，不写计算公式、不展示会话级 token/成本汇总，也不重复解释显而易见的关系。没有任何开关、编辑、删除、清空。
- **界面原则（三端一致）**：极简、少废话、文案说人话，不向用户暴露底层实现细节（工具名、内部字段、组件名、存储结构、接口路径）；不使用中点之类的符号分隔信息，改用留白、分行、标签、必要时用逗号。此原则同时约束产品已有的 TUI、Web、VS Code 界面改动，而不仅是原型。
- **管理面**：
  - web：沿用 `/memories`（全局）与项目空间记忆页（项目），共享 `MemoryFilesPanel`，补“新建笔记”；
  - TUI：把 `/memories` 升级为管理面板（设置开关 + 作用域浏览/编辑/删除/新建笔记/按作用域重置）；
  - VS Code：新增独立的记忆管理命令/页面，复用现有前端 `MemoryFilesPanel` 与 API，支持当前项目/全局两个作用域。
- **术语**：本期沿用「全局记忆 / Global memory」与「项目记忆」；不使用 Shared 作为用户面名称，不修改 `global/` 工具路径和模型提示词。

### 4.2 数据模型

按新库设计：可以新增表或字段，不迁移或兼容旧会话；所有新会话创建后，召回清单与引用记录必须完整写入。不为缺失清单保留降级界面或旧数据回填逻辑。

#### 召回条目（recalled entry）

由两部分合成，按模型可见路径 + 作用域去重：

| 字段 | 说明 |
|---|---|
| `scope` | `project` / `global` |
| `scope_key` | 内部区分同一会话树中不同项目作用域（不直接展示原始 key） |
| `path` | 模型可见路径：`memory_summary.md`、`global/memory_summary.md`、`notes/<file>`、`global/notes/<file>`、`MEMORY.md`、`rollout_summaries/...` 等 |
| `kind` | `summary` / `note` / `file` |
| `source` | `injected` / `read` / `search`（`list` 不计入） |
| `via` | `memory_summary` / `pending_notes` / `memories_read` / `memories_search` / 通用只读工具 / 子代理等（内部字段，不直接展示） |
| `tokens` | 该条目实际进入上下文的估算内容 token（注入按渲染后包含的部分；工具结果按返回内容，若接口不提供则估算）；仅在条目详情中作为单条信息展示，不做会话级汇总 |
| `truncated` | 注入被预算截断或工具返回 `Truncated` |
| `excerpt` | 冻结快照或工具结果中的片段，仅用于展示，限长 |
| `source_lines` | 用于精准溯源的源文件行快照：行号与对应文本，来自召回时的注入快照、工具读取结果或搜索上下文；带起始行号，按长度上限保存 |
| `first_seen` | 时间 + 所属 session（main/subagent 归属） |

- **注入部分**：`RenderTurnInstruction` 在渲染时产出 manifest（每个 scope 的 summary 一条、每个实际注入的 pending note 一条），记录实际包含的 token 与截断状态、片段、带原文件行号的源行快照；`memoryInstructionLLM` 冻结文本后按相同 variant 键持久化该清单。新库所有会话都必须写入清单，不保留无清单的旧会话分支。
- **工具取回部分**：从持久化消息中 `memories_read` / `memories_search` 的真实结果提取路径、内容片段与行号锚点（`ReadResponse.StartLineNumber`、`SearchMatch.ContentStartLineNumber` / `MatchLineNumber`、`Content`、`Truncated`），保留源行快照；不根据查询词猜路径；`memories_list` 不计入召回。通用 `read_file` / `grep` 等只读工具如果实际读取了记忆根目录下的文件，也属于召回，必须同样记录路径、行号、内容片段与截断状态，不能只统计 `memories_*` 工具。
- **去重**：所有来源统一走一个路径规范化函数，以所属 session 的项目作用域根目录为基准，保留 `global/` 前缀，清理 `./`、绝对路径、反斜杠以及工具已支持的 `projects/<key>/...` 别名，不做大小写折叠；同路径多次出现合并，保留首次时间与来源列表。注入清单、工具结果和 citation 匹配必须使用同一个规范化函数，否则绝对路径读取与相对路径 citation 会天然失配。

#### 引用条目（used/cited）

- 来源：主会话与所有后代子代理会话消息上的 `memory_citation` 条目（`path`、`line_start`、`line_end`、`note` + 消息归属/时间/代理）。
- 匹配：按同一规范化函数处理后的路径与召回条目匹配；只有匹配成功的引用才记为被引用；同一路径多次引用合并计数 1 次，保留全部有效引用记录。同一条目有多条引用时每条独立保留范围与 note，供详情逐个切换高亮。多条引用合并时按引用所属 session 的作用域归属，不能把不同项目作用域下的同名 `MEMORY.md` 混成一条。
- 错误引用过滤：模型输出不经过召回集校验，可能写错路径或引用从未召回的条目。收集器在规范化后按“所属作用域 + 路径必须存在于召回集合”校验，匹配不到的任何引用都在内部直接丢弃，不构造明细、不进入响应、不计数、不向用户提示；不尝试读取该路径的磁盘文件，也不为它生成高亮或附加状态。该过滤只处理模型错误引用，不承担采集缺口兜底；采集缺口必须按下方“采集完整性要求”全部修复。
- citation 格式与提示词（与 `pkg/memory/templates/read_path.md:45` 对应）：
  - 所有新引用统一使用 `path:start-end|note=[...]`，范围是记忆文件中的绝对行号，禁止省略行号；摘要与 pending 笔记也按渲染时显示的原文件行号引用。
  - 注入渲染在摘要与 pending 笔记每行前显示原文件行号（例如 `12| 内容`），并明确行号只是定位标记；截断时保留绝对行号并标记省略行，模型不得引用未显示的行。`read_path.md` 写入同一说明，并删除“摘要已提供、不可再次打开”导致的“摘要不能引用”歧义。
  - 解析器 `parseCitationEntry` 保持对异常无行号引用的容错：接受 `path|note=[...]` 并把范围记为 0，但记录为“无位置”状态；REST/网关/TUI 收集器返回原始范围与位置状态，不把它伪装成整篇引用。
  - 源位置解析：对每条引用，从对应召回条目的源行快照中按绝对行号截取“引用范围前后各 2 行”的有界窗口，返回窗口内每行的绝对行号、文本与高亮范围；快照缺失、范围非法或超出快照时返回明确的不可用状态，前端显示“location not recorded”且不高亮。
  - 需要更新 `pkg/memory/citations_test.go`、`pkg/run/memory_llm_test.go`、`pkg/run/llm_middleware_test.go` 中固定 citation 契约的用例。

#### 召回采集完整性核实结论与强制修复（2026-12-27）

以下均为源码确认的本期采集缺口，不是允许保留给界面展示的正常状态。它们必须在阶段 A 修复并通过对应用例，否则功能不得进入联调验收。

- **子代理 citation 与主会话隔离，必须递归收集**：citation 剥离与解析发生在各 worker 自己的模型调用上，隐藏块被移除后主会话只拿到可见文本（`pkg/run/memory_llm.go:590-623`）；worker 会话通过 `parent_session_id` 挂在主会话下（`pkg/run/subagent.go:2063-2074`）。现有会话消息接口只读取被请求 session 的消息并解析其 citation（`pkg/gateway/api_extra_sessions.go:860-864,1152-1154`）。收集器必须递归读取所有后代子代理会话的召回与 citation，并与主会话一起匹配；不得假定子代理内容会出现在主会话文本或 citation 中。
- **通用只读工具能直接读取记忆根目录，必须统一记账**：默认工具注册会把项目和全局记忆根目录加入 `AdditionalReadRoots`（`pkg/tool/registry.go:106-119`），模型可以用 `read_file` / `grep` 读取记忆文件。本期保留通用工具读取能力，但必须在统一的工具结果/记忆访问层记录对记忆根目录的真实读取：抽取实际路径、返回内容片段、行号锚点与截断状态，写入同一召回记录；收集器不能只解析 `memories_read` / `memories_search`，也不能等出现引用才补记召回。
- **路径形态可能不一致，必须共享规范化函数**：`memories_read` 返回的 `ReadResponse.Path` 直接回显调用方传入的路径（`pkg/memory/backend.go:437`），工具也明确接受绝对路径和 `./` 等写法（`pkg/memory/instruction.go:67-74`、`pkg/tool/session_tools.go:1350-1381` 还会重试 `projects/<key>/...` 等别名）；提示词却要求 citation 使用相对路径。注入清单、所有工具结果（含通用 `read_file` / `grep`）和 citation 匹配必须共用同一个规范化函数，以所属 session 的项目作用域根目录为基准，覆盖绝对路径、相对路径、`./`、反斜杠与 `projects/<key>/...` 别名，保留 `global/`，不做大小写折叠。不得依赖模型把路径写成某一种形态。
- **模型可能输出不属于召回集的路径，必须内部过滤**：citation 解析器只校验格式，不检查路径存在或是否属于召回集合（`pkg/memory/citations.go:250-274`），解析成功后直接合并进消息（`pkg/run/memory_llm.go:631-642`）；提示词要求模型自行判断哪些记忆文件被使用（`pkg/memory/templates/read_path.md:32-47`）。收集器必须在匹配阶段以“所属作用域 + 规范化路径存在于召回集合”为唯一准入条件，把拼错路径、工作区文件或未召回内容的引用在内部丢弃；丢弃发生在响应构造之前，对用户完全透明。

#### 采集完整性要求（本期强制）

1. 注入的摘要与 pending 笔记必须产生结构化清单并持久化，逐条记录实际进入上下文的内容、截断状态与带原文件行号的快照。
2. 所有把记忆正文带回上下文的工具结果都必须进入召回集合：`memories_read`、`memories_search`、对记忆根目录的通用 `read_file` / `grep`。`memories_list` 只有路径和类型，不计入。
3. 收集范围覆盖主会话与全部后代子代理会话；每个条目的作用域归属按产生它的 session 解析。
4. 注入清单、工具结果与 citation 匹配使用同一个路径规范化函数。
5. 上述任一采集路径漏记都视为缺陷，必须修复到测试可证明“实际进入模型上下文的记忆内容都在召回集合中”；不得用界面提示、额外分区或“未知引用”兜底。

#### 会话树与子代理

- 从顶层会话沿 `fb_sessions.parent_session_id` 收集后代会话（只取同一 agent 的会话），逐个读取其 prompt state 清单、所有记忆读取结果（含通用只读工具对记忆根目录的读取）与 citation。
- 每个条目保留归属信息；同路径跨代理合并计数，详情显示各代理来源。
- 单条 token 估算保留在条目上，用于详情展示；不在界面汇总为会话成本，避免把多次注入误加为“每轮成本”。

#### 汇总指标

- `recalled_count`：去重后的召回条目数（含注入摘要与 pending 笔记，排除 `memories_list` 与目录）。
- `cited_count`：匹配到召回集合的被引用条目数；不属于召回集的模型引用在内部过滤后不参与任何计数。
- 展示比例：`cited_count / recalled_count`；头部只显示 `M cited / N recalled` 与 `P% cited`（中文界面可用“已引用 M / 召回 N”和“被引用占比 P%”），配一条细线比例条。不显示 `cited ÷ recalled = ...` 之类的公式说明，不显示子代理计数串，不显示会话级 token 汇总。
- 所有明细与计数只包含有效条目与有效引用；响应结构不设置承载不属于召回集引用的字段。
- token 估算：接口可返回每条召回内容的估算 token 供详情使用；主面板不做总量/成本展示。单条详情若显示，必须明确是该条目内容的估算 token（如 `742 tokens`），不再出现未定义的会话级 `1,410`、`2,064` 等数字。

### 4.3 后端接口 / 共享收集器

- Go 侧新增一个共享收集器（放在能同时读取会话存储与记忆根目录的包内），输入：session id（及 store / agent roots），输出：结构化召回 + 引用 + 归属 + 单条 token 估算。读取规则与路径校验与现有 `pkg/gateway/memories_api.go` 保持一致。
- gateway 暴露 `GET /api/chat/sessions/:id/memories`：
  - 复用现有会话鉴权与 agent 作用域；
  - 由 session 记录解析 project key；
  - 响应至少包含 `recalled`（含每条内容估算 token 与源行快照）、`cited`（仅含匹配到召回集合的引用，带 note、绝对行号范围、代理、时间及解析出的源行窗口）、`counts`、`sessions`（参与聚合的 main/子代理）；
  - 收集器在构造响应前完成引用准入校验：不属于召回集合的引用直接丢弃，不新增响应字段、错误状态或界面分区；该过滤不得跳过召回采集完整性修复；
  - 源行窗口字段至少包含：`path`、`line_start`、`line_end`、`window_start`、`window_end`、`lines`（每行 `number` + `text`）、`available`/`unavailable_reason`；窗口大小固定上限，范围越界或快照缺失时 `available=false`，不得猜测或高亮。
  - 所有 `excerpt`、源行文本限长并按纯文本返回；不提供任意文件读取参数；源行来自召回快照而非请求时任意读盘。
- TUI 直接调用共享收集器（读同一状态库与根目录），不经过 gateway；gateway 端点与 TUI 输出同一结构，避免两套口径。
- 刷新时机：gateway 端点按需计算；前端在会话加载、一次 run 完成后、打开浮层时重新请求；TUI 在会话载入、回合结束、打开浮层时刷新 footer 计数。切到会话中途时允许显示上次快照；不要为此新增 websocket 事件类型。

### 4.4 三端只读入口

**TUI**

- footer 增加 `memories M/N`（仅当 N>0），位置在现有 model/effort/directory/peer 与右侧 token 统计之间的既有 footer 布局内，窄宽度时可省略计数或整段省略；点击区域复用 `peerCount` 的 cell span / viewportClick 机制（`pkg/tui/render.go:4615`、`pkg/tui/reducer.go:7390-7420,8242-8251`）。
- 打开一个与 `/memories` 区分标题的只读 overlay：主标题 `Memory recall`，次级标签 `this session`（用间距/位置区分，不用圆点分隔）。键盘入口用不冲突的快捷键或 slash 命令（实现前对照 TUI 现有绑定，不能占用 composer 的 Enter）。
- overlay 内容：
  - 头部：`M cited / N recalled` 与 `P% cited`，配一条细线比例条。不显示计算公式、子代理计数、会话级 token 汇总或“每次调用”成本。
  - 不使用 `Recalled` / `Cited` 标签页组件，面板主体直接展示召回列表：按 `Brought in automatically` 与 `Looked up by the model` 分组，分组标题已经说明来源，列表行不再重复 `auto` / `looked up`；行内只保留作用域标签、短路径、自动带入条目的类型（summary/note）、部分内容提示与 `cited` 标记。被引用条目的详情已经包含全部引用记录与准确位置，无需再设单独的 Cited 列表；不属于召回集的模型引用不会进入数据，界面不设置对应分区或提示。不把工具名或内部字段暴露给用户，不显示 token 列。
  - 条目详情：作用域、来源、首次出现、归属代理（用留白/分行/必要时逗号组织，不用圆点串接）；单条内容 token 仅在明确归属该条目时显示（如 `742 tokens`）。被引用条目详情先显示源文件窗口：绝对行号栏、上下文行、引用范围高亮、左上角范围标签（如 `lines 12-18`）；下方列出该条目的全部引用记录（范围、时间、代理、note），多条引用可点击或左右键切换，切换后源窗口高亮同步更新。若引用无位置或快照不可用，显示 `Location not recorded` 与 `No highlight available.`，不伪造范围。未引用条目才回退展示快照/工具结果片段与“未引用”说明；底部只保留管理入口 `Manage in /memories`，放在快捷键行末尾，不再单独占一行，不写 `Read only` 之类重复声明。
  - 面板底部快捷键行沿用 TUI slash 命令面板的 `panelBuilder.hint` 风格：小写、短语间单空格、faint（`panelHintStyle`）；列表用 `↑/↓ to navigate enter to open esc to close`，详情用 `←/→ citation esc to go back`（单条引用时只保留 `esc to go back`）。不使用 `⏎`、多空格对齐或正文亮度。
  - 空状态：N=0 时 chip 隐藏，面板不出现；M=0 时显示 `0 cited / N recalled`、`0% cited` 与一句 `The model cited no memory.`（辅以 `It may be unused — or simply not reported.`），不把 0% 写成结论。
- 不出现管理动作；不显示 `memories_list` 作为召回条目。

**Web**

- 在现有 web chat composer chip 行加只读 chip + popover（组件放 `frontend/src/components/chat/` 供 VS Code 复用；VS Code 的 ComposerBar 已复用前端组件）。
- 交互、精准溯源视图与 TUI 同一数据契约：cited 条目详情先显示源文件窗口与准确范围高亮，多条引用可点击切换；无位置/快照不可用时诚实显示不可用状态，不高亮；未引用条目保留片段与未引用说明；不属于召回集的模型引用不进入数据，不在界面出现。
- 关闭按钮使用 Web 现有 `.forebrain-icon-btn` 与 X 图标（不使用文字 `Esc`），同时支持 Esc 关闭；补齐焦点管理、`aria-expanded`/dialog 语义；popover 锚定在 composer 上方，宽度不超过 composer，列表在浮层内部滚动，移动端窄宽布局保持不遮挡输入框。
- 视觉与组件样式沿用 Web 现有设计系统：`--forebrain-*` token、系统无衬线字体、白色平面表面、hairline 分隔、`--forebrain-brand-1` 品牌蓝、`.forebrain-chip-btn` 与 `--forebrain-shadow-pop` 浮层阴影；不使用衬线字体或暖色编辑风格。
- 底部管理链接：有项目作用域时指向 `/projects/:id/memory`，并在有全局条目时提供 `/memories` 次级链接；无项目作用域时指向 `/memories`；文案明确“Manage memories”。不在 popover 内嵌入管理操作。
- 文案与视觉与 TUI 同一极简标准：头部只给 `M cited / N recalled` 与 `P% cited`（或等价中文）加细线比例条；不写公式说明，不展示会话级 token/成本汇总，不堆叠重复提示，不使用中点分隔信息。

**VS Code**

- 在 `editors/vscode/webview/src/components/ComposerBar.vue` 的 chips 行放同一个只读 chip/popover 组件，数据走现有 webview RPC transport 调同一 API。文案、布局与精准溯源视图与 Web/TUI 一致：cited 详情展示源行窗口与准确高亮，多条引用可切换；无位置/快照缺失诚实提示。整体极简、无公式、无会话级 token 汇总、无圆点分隔符，不暴露内部工具名或字段。
- 视觉与组件样式沿用 VS Code webview 现有设计系统：`--forebrain-*` token（含深色模式）、系统无衬线字体、`.wv-composer` 的 chip 尺寸、`.wv-icon-btn` 图标按钮；关闭按钮使用 `.wv-icon-btn` 与 X 图标（不使用文字 `Esc`）。popover 锚定在 composer 上方，`width:min(420px,100%)`、限制最大高度并让列表内部滚动，避免在窄侧栏中遮挡或裁切。
- 管理页入口：扩展 `package.json` 新增命令（例如 `forebrain.openMemory`）与激活逻辑，打开独立 webview 页面/设置页；页面复用 `frontend/src/components/memory/MemoryFilesPanel.vue` 及 `/api/memories/*`，提供“当前项目 / 全局”作用域切换。当前项目 id 由现有项目列表/活动会话解析；无项目时只显示全局并说明原因。补齐 `package.nls` 文案。

### 4.5 三端管理面

- **Web（演进而不是重写）**
  - `MemoriesView.vue` 与 `ProjectMemory.vue` 保持现有页面结构和作用域分工；`MemoryFilesPanel.vue` 增加“新建笔记”按钮/模态框，提交到 `PUT /api/memories/file?scope=...&path=notes/<UTC>-<slug>.md`（或现有 API 对应路径），沿用扩展名白名单与核心文件不可删规则；不新增通用文件创建。
  - 页面顶部/底部提供作用域说明与跳转；清空仍用现有 `/api/memories/reset` 的 `scope=global`（全局页）和 `scope=project`（项目页），不合并成新的“清全部”按钮。
  - 不使用 `in prompt` / `pending` 等会话态标记。
- **TUI `/memories`**
  - 从当前两行面板升级为管理面板：保留功能开关与重置，增加作用域切换（项目/全局）、文件列表（路径/大小/更新时间/核心标记/预览）、查看、编辑（核心文件可编辑/清空，笔记可编辑/删除）、新建笔记、并按作用域确认重置。
  - 先抽取共享记忆文件规则/操作服务（从 `pkg/gateway/memories_api.go` 的路径校验、核心文件识别、扩展名白名单、大小限制、列表/读写/删除逻辑抽出），TUI 与网关共同调用，避免两套安全规则漂移。
  - 重置操作补齐全局作用域（现有 `ResetMemories(ctx, all bool)` 需要扩展为作用域参数，并保持“全部”确认文案准确说明会清掉所有项目与全局）；默认确认落在“返回”。
  - 管理面板与只读召回面板是两个独立入口与标题，互不复用对方的控件。
- **VS Code 管理页**：见 4.4；页面事实字段与 web 一致，不含会话态，支持新建笔记与作用域重置；错误/空状态与 web 对齐。
- **三端管理面共同点**：只展示记忆库事实（路径、大小、更新时间、是否核心、预览、作用域），不展示任何会话状态；文案极简、说人话，不暴露内部实现细节；不使用中点分隔信息；核心文件可编辑/清空不可单删、笔记可编辑/删除的规则在文案中用一句平实说明即可，不堆叠提示。

### 4.6 界面文案与信息密度规范（三端通用）

- **原则**：极简、有清晰的视觉层级、文案说人话、少说废话。先问“这条信息是否帮助用户判断记忆是否被用到”，不满足就不放。禁止向用户暴露底层实现细节（工具名、接口路径、内部字段、组件名、存储结构）。
- **分隔符**：禁用中点作为信息分隔符。元信息通过标签、分行、留白或短语表达；确需行内连接时用逗号或自然语句（如 `summary, partial`、`Manage in /memories`）。分组标题已说明的信息不在每行重复（如分组已是 `Looked up by the model`，行内不再写 `looked up`）。
- **删废话**：界面不写 `read only` / `Read only` 这类重复声明，只读边界通过不提供编辑、删除、开关等操作体现；不用 `Recalled` / `Cited` 标签页分割列表，被引用标记与详情直接融入召回列表；已有标题说明的信息不在列表行重复。
- **比例展示**：只显示 `M cited / N recalled` 与 `P% cited`（或等价中文）加细线比例条。不写 `cited ÷ recalled = ...`，不写 `main + N subagent`，不写未定义含义的 token 汇总（如 `≈1,410 tokens per call`、`content ≈2,064 tokens`）。
- **token**：只允许在条目详情中显示该条目内容的估算 token，并让归属明确（例如 `742 tokens`，上下文为条目详情）；会话级成本/汇总不展示。
- **位置与高亮**：引用位置用平实标签 `line N` / `lines N-M`；源窗口只显示带绝对行号的原文与少量上下文，高亮仅覆盖引用范围。缺位置或快照不可用时写 `Location not recorded` / `No highlight available.`，禁止猜测行号或用整篇高亮冒充；不向用户解释快照、行号映射、内部字段等实现。
- **已有界面的连带要求**：实现本需求时触碰到的 TUI、Web、VS Code 记忆相关界面，同步清理重复说明、术语堆叠与无意义提示，遵循同一极简风格；不改变既有功能与安全规则。
- **管理入口与只读入口**：只读入口不得出现编辑/删除/开关/清空；管理入口不显示“是否在当前会话被召回/被引用”。

### 4.7 安全与隐私清单

- 新端点遵守现有会话 API 鉴权中间件与 agent 归属；按会话记录解析项目 key，不信任 query。
- 路径仅用于匹配清单；不根据 citation / 工具入参直接 `os.ReadFile` 任意路径；需要读取内容时在对应 memory root 内用现有安全解析规则（禁止绝对路径、`..`、隐藏项、符号链接）。
- 引用溯源只从召回时持久化的源行快照解析；快照不包含的范围不得通过任意读盘补齐。响应仅返回引用范围前后固定上下文的窗口，不返回整份文件；行号必须是绝对行号，越界/非法范围直接判为不可用。
- 响应限长：条目数、excerpt 长度、源窗口行数、citation 条数都设上限；展示时前端/TUI 均按纯文本转义，TUI 额外清理控制字符，避免记忆文件内容破坏终端渲染。
- `ProjectOnly` 会话不额外读取全局摘要/笔记；只反映实际注入与工具取回的内容。
- 原型与 fixture 中的真实记忆内容（个人偏好、路径、提交习惯等）替换为合成样例后再提交到仓库；本文件和后续计划不引用真实记忆正文。

---

## 5. 四份原型的具体改法

三份召回原型的“不属于召回集的引用”分区、提示与对应代码路径必须彻底删除；该类引用只在收集器内部过滤，任何终端、网页或编辑器界面都不展示。

1. **TUI 召回原型**
   - 保留 footer chip、只读 overlay、召回列表与详情结构，不再使用 Recalled / Cited 标签页。
   - 改定义与文案：会话级聚合、包含子代理、`memories_list` 不进分母、注入摘要可引用、未引用不等于没用；头部只写 `M cited / N recalled` 与 `P% cited`，不写公式，不用中点分隔，文案极简。
   - 改 token 行为：去掉 `3,300 tok per turn` 与会话级 token 汇总；单条内容估算 token 仅在详情中明确归属该条目时显示；截断只在条目上做简短标记。
   - 改入口：去掉“按 ⏎ 打开”；补非冲突键位/命令说明；标题与 `/memories` 区分（`Memory recall` + `this session` 次级标签）。
   - 详情改为 cited 条目先显示带绝对行号的源文件窗口与准确范围高亮，多条引用可点击/左右键切换；下方为引用记录（范围/note/代理/时间）；无位置时诚实显示不可用状态；未引用条目展示片段；元信息用分行/留白/标签组织，不用圆点分隔。
2. **Web 召回原型**
   - 保留 popover/chip 视觉与只读边界。
   - 改 fixture 为合成数据；改定义/文案/token 行为；改接口为 `/api/chat/sessions/:id/memories`；管理链接按作用域明确跳转。
   - 文案极简：头部 `M cited / N recalled` 与 `P% cited` 加细线比例条，不写公式、不显示会话级 token 汇总、不用中点分隔；不重复解释显而易见的关系。
   - 补精准溯源详情（源行窗口、绝对行号、范围高亮、多条引用切换、无位置回退）、焦点/键盘/aria 与刷新时机说明；删除“web 只有一张文件表”“0% 本身就是结论”等不成立表述。
3. **VS Code 召回原型**
   - 与 web 共用同一套修订后的数据契约、精准溯源详情与文案：极简、无公式、无会话级 token 汇总、无圆点分隔、不暴露内部实现细节；改接口路径与 fixture。
   - 增加一行真实的 VS Code 集成说明：chip 在 `ComposerBar.vue`，管理入口为扩展命令 + 独立页面（不是一句“直接复用组件”）；说明项目作用域解析与无项目状态。
4. **管理面板原型**
   - 删除“新建 `MemoriesPanel.vue` 重写 web”的方案，改为“web 现有页面 + 小补丁（新建笔记）”；TUI `/memories` 独立升级；VS Code 新增管理页面。
   - 删除 `Global → Shared` 改名与相关中英文文案改动，统一沿用“全局记忆”。
   - 删除管理面上的 `in prompt / pending / searchable` 和 `This chat` 残留代码/fixture；管理面只显示库事实。
   - 删除按 `###` 标题解析冻结指令的“不新增记账”方案，改为渲染时持久化结构化清单。
   - 校准重置说明：清共享、清项目、清全部的实际范围；TUI 不再写 `(p + s) files here` 这类只描述当前两端文件的文案；补 TUI `ResetMemories` 作用域扩展与共享文件服务的前置说明。
   - 改接口为 `/api/chat/sessions/:id/memories`；fixture 换成合成内容。
   - 管理面文案同样极简、说人话，不暴露实现细节，不用中点分隔信息。

---

## 6. 建议实施顺序（供后续拆计划）

1. **阶段 A：引擎、采集完整性修复与收集器**
   - 记忆指令渲染返回结构化清单并随冻结值持久化（`pkg/memory/instruction.go`、`pkg/run/memory_llm.go`、状态存储新 key）；注入摘要与 pending 笔记带原文件绝对行号，截断保留行号映射与源行快照。
   - 提示词要求所有引用带绝对行号范围，摘要/pending 笔记同样引用；摘要路径与行号成为可引用契约；解析器容错模型漏写行号但不作为新引用正常形态；更新契约测试。
   - 在统一的工具结果/记忆访问层记录所有把记忆正文带入上下文的读取：保留 `read_file` / `grep` 对记忆根目录的读取能力，同时抽取真实路径、行号锚点、内容片段与截断状态写入召回记录；不能只统计 `memories_*`。
   - 统一路径规范化函数，覆盖注入清单、`memories_read` / `memories_search`、通用 `read_file` / `grep` 对记忆根目录的读取以及 citation 匹配；覆盖绝对路径、相对路径、`./`、反斜杠与 `projects/<key>/...` 别名。
   - 共享收集器解析每条 citation 的源行窗口（绝对行号、上下文、高亮范围、可用状态），递归聚合所有后代子代理 session 的召回与 citation（按引用所属 session 的作用域匹配）；只保留匹配召回集合的引用，不属于召回集的模型引用在构造响应前内部丢弃，不新增响应字段或 UI 状态；暴露 `GET /api/chat/sessions/:id/memories`。
2. **阶段 B：只读召回入口**
   - TUI footer chip + 只读 overlay（依赖 A），含 cited 精准溯源源窗口、多条引用切换与不可用回退。
   - web / VS Code 共享只读 chip/popover（依赖 A），含同一精准溯源视图。
3. **阶段 C：管理面**
   - 抽取共享记忆文件服务（来自 gateway 现有规则）。
   - web `MemoryFilesPanel` 补“新建笔记”与导航。
   - TUI `/memories` 管理面板升级（依赖共享文件服务、重置作用域参数）。
   - VS Code 记忆管理命令 + 页面 + 本地化（依赖共享 API 与前端组件）。
4. **阶段 D：验收**
   - 采集完整性是本期硬门禁；以下采集相关用例全部通过前，不得进入阶段 B 联调验收。
   - 用一条含项目摘要、全局摘要、pending 笔记、`memories_read`、`memories_search`、`memories_list` 的会话验证分母和引用匹配。
   - 验证注入摘要与 pending 笔记的模型引用带原文件绝对行号，三端详情展示的源窗口行号与文件一致、仅引用范围高亮；源文件变化后仍按召回快照展示且不漂移。
   - 验证同一条目多条引用可逐个切换高亮、无行号的异常引用显示不可用且不伪造高亮、截断内容不出现越界或错位高亮。
   - 用含子代理 worker session 的会话验证召回与 citation 递归聚合、归属和作用域隔离；确认只查主会话会漏掉 worker citation 与 worker 召回条目。
   - 用绝对路径、`./`、`projects/<key>/...`、反斜杠等别名读取记忆并引用相对路径，验证全部收敛为同一条召回；验证通用 `read_file` / `grep` 读取记忆根目录也会进入召回分母。
   - 验证模型引用不属于召回集的路径（未召回记忆、工作区文件、拼写错误路径）时，收集器内部丢弃该引用：API 响应不包含该引用，三端不出现任何条目或提示，`cited` 与比例不变。
   - 验证空召回、全未引用、含被过滤错误引用的会话、核心文件保护、清空三档的 UI 与 API。
   - 文案验收：确认三端界面无中点分隔符、无计算公式说明、无会话级 token 汇总、无内部工具名/字段暴露；详情中的单条 token 有明确归属；触碰到的既有记忆界面同步保持极简风格。

---

## 7. 需要 owner 确认的四个决策（带推荐）

1. **“用到的记忆”信号**：推荐 v1 复用并小幅扩展现有 `memory_citation`（不新增 `memories_report_usage`）。若必须做 `present_files` 风格工具，应同时停用 citation 指令并让工具成为唯一通道，另列成本与改动范围。
2. **指标名称**：推荐 UI 用“被引用占比 / 引用率”，直接显示 `M cited / N recalled` 与 `P% cited` 表达口径，主面板不写计算公式（完整定义放帮助文档），避免与工业界“召回率”混淆；若必须保留“召回率”字样，需同时附未引用说明与口径帮助，不在主面板写公式。
3. **精准溯源口径**：推荐注入摘要与 pending 笔记时按原文件绝对行号逐行渲染，引用统一 `path:start-end`，详情从召回快照解析并高亮准确范围；模型漏写行号的异常引用只匹配条目不显示高亮。备选是让模型引用原句文本再由后端匹配定位，但匹配歧义、重复句和改写会导致定位不可靠，不推荐。
4. **作用域改名**：推荐本期不改 `Global → Shared`，三端沿用“全局记忆 / Global memory”；改名作为独立需求单独立项，且不改磁盘/工具路径 `global/`。
