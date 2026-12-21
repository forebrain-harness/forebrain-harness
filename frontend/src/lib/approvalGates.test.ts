import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import { setLocale } from '@/locales'
import { approvalFacts, approvalFamily, approvalQuestion, mcpFieldLabel, parseApprovalPayload } from './approvalGates'

/**
 * The family a pending approval belongs to decides the question it asks and
 * the facts it shows. These tests pin the engine's evaluation order — a
 * sandbox-denied retry can be a shell action, a read that asks is the
 * protected read — and every fact
 * string exactly, because the card's copy is the contract: a fact line that
 * drifts says something the engine never said.
 */
describe('approvalGates', () => {
  beforeAll(() => setLocale('zh'))
  afterAll(() => setLocale('en'))

  it('settles families in the engine\'s order, sandbox before kind', () => {
    // A sandbox-denied retry is not a plain command, whatever its kind path
    // would say — including the path-scoped variant.
    expect(approvalFamily('shell', { approval_reason: 'sandbox_denied' })).toBe('shell_outside_sandbox')
    expect(approvalFamily('shell', { sandbox_permissions: 'require_escalated' })).toBe('shell_outside_sandbox')
    // A read-only worker's elevation keeps the command in the sandbox: it is
    // a plain command card with one more fact, not a sandbox question.
    expect(approvalFamily('shell', { profile_elevation: true })).toBe('shell')
    // A read that asks is the protected-path read, and the engine says which
    // reads those are by tagging the payload — not by which tool ran. `lsp`
    // reads through the same authorizeRead (pkg/tool/search.go) and asks the
    // same question; an ordinary read never parks the run at all.
    const protectedRead = {
      force_tool_approval: true, approval_reason: 'protected_path',
      file_path: 'forebrain.yaml', resolved_file_path: '/h/.forebrain/forebrain.yaml',
    }
    expect(approvalFamily('read_file', protectedRead)).toBe('protected_read')
    expect(approvalFamily('lsp', protectedRead)).toBe('protected_read')
    // A plain read and a file-less symbol lookup are built-in tools with a
    // question of their own, not the two-choice card.
    expect(approvalFamily('read_file', {})).toBe('builtin_tool')
    expect(approvalFamily('process', { action: 'kill', id: 3 })).toBe('builtin_tool')
    expect(approvalFamily('write_file', {})).toBe('file_write')
    expect(approvalFamily('edit_file', {})).toBe('file_edit')
    expect(approvalFamily('apply_patch', {})).toBe('apply_patch')
    expect(approvalFamily('request_permissions', {})).toBe('request_permissions')
    expect(approvalFamily('web_search', {})).toBe('web_search')
    expect(approvalFamily('memories_add_ad_hoc_note', {})).toBe('memory_note')
    expect(approvalFamily('mcp__github__create_issue', {})).toBe('mcp_tool')
    expect(approvalFamily('shell', {})).toBe('shell')
    expect(approvalFamily('enter_plan_mode', {})).toBe('enter_plan_mode')
    expect(approvalFamily('exit_plan_mode', {})).toBe('exit_plan_mode')
    expect(approvalFamily('web_fetch', {})).toBe('web_fetch')
    // A question is not an approval; a caller that lands here with one gets
    // the two-choice card, never a card pretending to know more.
    expect(approvalFamily('user_interaction', {})).toBe('fallback')
    expect(approvalFamily('lsp', {})).toBe('builtin_tool')
  })

  it('gives every built-in tool a card of its own; only a name that is neither built-in nor MCP falls back', () => {
    // The closed set of tools the source registers (pkg/tool registry.go,
    // registerSessionAndMemoryTools; pkg/run capture.go, skills.go,
    // subagent.go, peer_tools.go). pkg/tui's
    // TestEveryBuiltInToolHasAnApprovalTitle reads the registry itself and
    // checks this file names each one, so the list cannot quietly fall
    // behind a new tool.
    const builtIn = [
      'context_budget', 'edit_file', 'enter_plan_mode', 'exit_plan_mode', 'intermediate_tool',
      'memories_add_ad_hoc_note', 'memories_list', 'memories_read', 'memories_search', 'present_files',
      'process', 'read_file', 'request_permissions', 'retrieve_output', 'session_todo', 'shell',
      'web_fetch', 'web_search', 'write_file', 'lsp', 'capture', 'skill', 'skill_publish',
      'list_usable_models', 'peer_list', 'peer_send', 'subagent_run', 'subagent_fanout', 'subagent_send',
      'subagent_continue', 'subagent_close', 'subagent_wait', 'subagent_status', 'subagent_list', 'apply_patch',
    ]
    for (const kind of builtIn) {
      expect(approvalFamily(kind, {}), kind).not.toBe('fallback')
    }
    expect(approvalFamily('mcp__github__create_issue', {})).toBe('mcp_tool')
    expect(approvalFamily('some_third_party_tool', {})).toBe('fallback')
  })

  it('counts written lines the way every surface does: a trailing newline is not a line', () => {
    expect(approvalFacts('file_write', { content: 'a\nb\n', existing_lines: 0 }).facts).toEqual(['2 行'])
    expect(approvalFacts('file_write', { content: '', existing_lines: 0 }).facts).toEqual(['0 行'])
  })

  it('says a new file as a count and an overwrite as a delta', () => {
    expect(approvalFacts('file_write', { content: 'x\n'.repeat(96), existing_lines: 0 }).facts).toEqual(['96 行'])
    expect(approvalQuestion('file_write', 'write_file', { existing_lines: 0 })).toBe('要新建这个文件吗？')
    expect(approvalFacts('file_write', { content: 'x\n'.repeat(12), existing_lines: 3 }).facts).toEqual(['+12 −3 行'])
    expect(approvalQuestion('file_write', 'write_file', { existing_lines: 41 })).toBe('要覆盖这个文件吗？')
    // The panel belongs to the overwrite: every line added, the new file's own
    // numbers. A new file has no panel — its size is the fact line (①).
    expect(approvalFacts('file_write', { content: 'a\nb', existing_lines: 0 }).diff).toEqual([])
    expect(approvalFacts('file_write', { content: 'a\nb', existing_lines: 2 }).diff).toEqual([
      { mark: '+', line: 1, text: 'a' },
      { mark: '+', line: 2, text: 'b' },
    ])
  })

  it('draws the edit the engine diffed, and the old texts only when it could not', () => {
    // The payload the engine writes (pkg/tool/file_tools.go via pkg/event.Build):
    // its own line counts and the first hunk of its unified diff. The card draws
    // those rows, so both surfaces describe one edit the same way.
    const engineDiffed = approvalFacts('file_edit', {
      file_path: 'a.go', resolved_file_path: '/w/a.go',
      old_string: 'a\nb\nc', new_string: 'a\nB\nc',
      added_lines: 1, removed_lines: 1,
      unified_diff: '@@ -1,3 +1,3 @@\n a\n-b\n+B\n c',
    })
    expect(engineDiffed.facts).toEqual(['+1 −1 行'])
    expect(engineDiffed.added).toBe(1)
    expect(engineDiffed.removed).toBe(1)
    // The hunk's own counters number the rows; the @@ header itself is not one.
    expect(engineDiffed.diff).toEqual([
      { mark: ' ', line: 1, text: 'a' },
      { mark: '-', line: 2, text: 'b' },
      { mark: '+', line: 2, text: 'B' },
      { mark: ' ', line: 3, text: 'c' },
    ])
    expect(approvalQuestion('file_edit', 'edit_file', {})).toBe('要改这个文件吗？')

    // A historical action has neither field: the two texts are all there is, and
    // the card falls back to them without throwing. No numbers exist for the
    // fallback shape, so its rows carry none.
    const historical = approvalFacts('file_edit', { file_path: 'a.go', old_string: 'one\ntwo', new_string: 'one\nnew\nextra' })
    expect(historical.facts).toEqual(['+3 −2 行'])
    expect(historical.diff).toEqual([
      { mark: '-', line: null, text: 'one' },
      { mark: '-', line: null, text: 'two' },
      { mark: '+', line: null, text: 'one' },
      { mark: '+', line: null, text: 'new' },
      { mark: '+', line: null, text: 'extra' },
    ])

    // A written 0 is the engine saying nothing changed — a fact, not a missing
    // value, so the card reads 0/0 rather than falling back to the texts and
    // printing NaN.
    const noop = approvalFacts('file_edit', { old_string: 'x', new_string: 'x', added_lines: 0, removed_lines: 0, unified_diff: '' })
    expect(noop.facts).toEqual(['+0 −0 行'])
    expect(noop.added).toBe(0)
    expect(noop.removed).toBe(0)
    expect(noop.facts.join(' ')).not.toContain('NaN')
  })

  it('counts a patch from its resolved paths and body, lists its files, shows one hunk', () => {
    const payload = {
      apply_patch: true,
      resolved_paths: ['/w/pkg/a.go', '/w/pkg/b.go', '/w/frontend/c.ts'],
      patch: '*** Begin Patch\n*** Update File: pkg/a.go\n@@\n ctx\n-old\n+new\n ctx\n*** Update File: pkg/b.go\n@@\n-old2\n+new2\n',
    }
    const facts = approvalFacts('apply_patch', payload)
    // One line of facts, the way the prototype prints them (:3503).
    expect(facts.facts).toEqual(['3 个文件 +2 −2'])
    expect(approvalQuestion('apply_patch', 'apply_patch', payload)).toBe('要应用这个补丁吗？')
    // Several files: one row each, with its own verb and counts, read from the
    // patch body itself; the representative hunk carries no numbers — the
    // patch's bare @@ has none to give.
    expect(facts.patchFiles).toEqual([
      { verb: 'updated', path: 'pkg/a.go', added: 1, deleted: 1 },
      { verb: 'updated', path: 'pkg/b.go', added: 1, deleted: 1 },
    ])
    expect(facts.diff).toEqual([
      { mark: ' ', line: null, text: ' ctx' },
      { mark: '-', line: null, text: 'old' },
      { mark: '+', line: null, text: 'new' },
      { mark: ' ', line: null, text: ' ctx' },
    ])
    // Eight body rows is all a patch card shows; the bound belongs to the
    // caller and did not move when the reader learned a second bound.
    const wide = approvalFacts('apply_patch', {
      apply_patch: true,
      patch: '*** Begin Patch\n*** Update File: pkg/a.go\n@@\n' + Array.from({ length: 20 }, (_, i) => `+row-${i}`).join('\n'),
    })
    expect(wide.diff).toHaveLength(8)
    expect(wide.diff![0]).toEqual({ mark: '+', line: null, text: 'row-0' })
    expect(wide.diff![7]).toEqual({ mark: '+', line: null, text: 'row-7' })
    // One file only: no file rows, the hunk stands for the patch.
    const single = approvalFacts('apply_patch', {
      apply_patch: true,
      patch: '*** Begin Patch\n*** Update File: only.go\n@@\n-a\n+b\n',
    })
    expect(single.patchFiles).toBeUndefined()
  })

  it('says what the one dangerous rule does, and nothing when the engine named no rule', () => {
    // The payload carries the rule the engine matched; the sentence is that
    // conclusion, with no path and no consequence invented around it.
    expect(approvalFacts('shell', {
      command: 'rm -rf build/ && go build ./...', approval_reason: 'dangerous_shell_syntax', dangerous_rule: 'forced_rm',
    }).facts).toEqual(['强制删除文件（rm -f），引擎把这类命令列为危险命令'])
    // A command the engine's own parser could not read (it gives up on `*`) is
    // not "no rule": it is whatever the engine answered. Nothing is re-derived
    // here, so the glob never reaches the card.
    const glob = approvalFacts('shell', { command: 'rm -f *.log', dangerous_rule: 'forced_rm' })
    expect(glob.facts).toEqual(['强制删除文件（rm -f），引擎把这类命令列为危险命令'])
    expect(glob.facts.join(' ')).not.toContain('*.log')
    // A rule this build has no sentence for shows no line: the card does not
    // paraphrase a rule it does not know.
    expect(approvalFacts('shell', { command: 'x', dangerous_rule: 'something_new' }).facts).toEqual([])
    // Complex parsing with no dangerous rule names none, so the card has none.
    expect(approvalFacts('shell', { command: 'mvn clean verify', approval_reason: 'unknown_shell_command' }).facts).toEqual([])
    expect(approvalQuestion('shell', 'shell', {})).toBe('要运行这条命令吗？')
  })

  it('says the sandbox boundary plus the reason the sandbox gave, verbatim', () => {
    // The denial may be about the network as readily as about the filesystem,
    // so the card quotes the engine instead of asserting which one it was.
    expect(approvalFacts('shell_outside_sandbox', {
      approval_reason: 'sandbox_denied',
      sandbox_denial_reason: 'listen tcp 127.0.0.1:0: bind: operation not permitted',
      justification: 'This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?',
    }).facts).toEqual([
      '这条命令被拦下了',
      'listen tcp 127.0.0.1:0: bind: operation not permitted',
    ])
    expect(approvalFacts('shell_outside_sandbox', { approval_reason: 'sandbox_denied' }).facts).toEqual(['这条命令被拦下了'])
    // The scoped retry the engine writes: the scope it would gain, and — since
    // the engine also names the denial it is retrying — no second sentence.
    const scoped = {
      approval_reason: 'sandbox_denied',
      scoped_sandbox_retry: true,
      sandbox_denial_reason: 'write outside project roots',
      additional_permissions: {
        file_system: { entries: [{ path: { type: 'path', path: '/tmp/out' }, access: 'write' }] },
      },
      justification: 'This command was blocked from writing to /tmp/out. Allow it to write only there?',
    }
    expect(approvalFacts('shell_outside_sandbox', scoped).facts).toEqual(['可写 /tmp/out'])
    // …and the network the sandbox removed is asked for alone, the same way.
    const networkScoped = {
      approval_reason: 'sandbox_denied',
      scoped_sandbox_retry: true,
      sandbox_denial_reason: 'dial tcp 93.184.216.34:443: connect: operation not permitted',
      additional_permissions: { network: { enabled: true } },
      justification: 'This command was blocked from reaching the network. Allow it to reach the network only?',
    }
    expect(approvalFacts('shell_outside_sandbox', networkScoped).facts).toEqual(['可访问网络'])
    expect(approvalQuestion('shell_outside_sandbox', 'shell', { approval_reason: 'sandbox_denied' })).toBe('这条命令被拦下了，要以完全访问运行吗？')
  })

  it('reads a permission entry\'s location out of the object the engine marshals', () => {
    // The wire shape (pkg/safety/permission_types.go FileSystemPermissionEntry):
    // path is an object, and a deny entry or a missing_path_behavior is what
    // makes the whole profile marshal as entries[]. Reading the entry's path
    // object as a string is what used to print a stringified object instead.
    const payload = {
      request_permissions: true,
      permissions: {
        file_system: {
          entries: [
            { path: { type: 'path', path: '~/notes' }, access: 'read' },
            { path: { type: 'path', path: '/tmp/out' }, access: 'write' },
            { path: { type: 'path', path: '/etc/shadow' }, access: 'deny' },
          ],
          glob_scan_max_depth: 4,
        },
        network: { enabled: true },
      },
    }
    const facts = approvalFacts('request_permissions', payload)
    // A deny entry grants nothing, so it has no line; the network grant has no
    // host list on the wire, so it is stated as the one thing it is.
    expect(facts.facts).toEqual(['可读 ~/notes', '可写 /tmp/out', '可访问网络'])
    expect(facts.facts.join(' ')).not.toContain('[object Object]')
    expect(facts.permissions).toEqual([{ access: 'read', path: '~/notes' }, { access: 'write', path: '/tmp/out' }])
    expect(facts.network).toBe(true)
    expect(approvalQuestion('request_permissions', 'request_permissions', payload)).toBe('要给它这些权限吗？')

    // A glob pattern and a named location each read as themselves.
    const named = approvalFacts('request_permissions', {
      permissions: {
        file_system: {
          entries: [
            { path: { type: 'glob_pattern', pattern: 'src/**/*.ts' }, access: 'read' },
            { path: { type: 'special', value: { kind: 'project_roots', subpath: 'frontend' } }, access: 'write' },
            { path: { type: 'special', value: { kind: 'tmpdir' } }, access: 'read' },
          ],
        },
      },
    })
    expect(named.facts).toEqual(['可读 src/**/*.ts', '可写 project_roots/frontend', '可读 tmpdir'])
    expect(named.network).toBeUndefined()

    // The legacy read/write arrays the same profile still marshals for plain
    // paths keep working, and an entry whose location cannot be read drops out
    // instead of printing an empty line.
    expect(approvalFacts('request_permissions', {
      permissions: { file_system: { read: ['/a'], write: ['/b'] } },
    }).facts).toEqual(['可读 /a', '可写 /b'])
    expect(approvalFacts('request_permissions', {
      permissions: { file_system: { entries: [{ path: { type: 'special', value: {} }, access: 'read' }] } },
    }).facts).toEqual([])
  })

  it('shows the model\'s own reason for plan mode, and nothing when it wrote none', () => {
    expect(approvalFacts('enter_plan_mode', { reason: '改动跨三个包，先写计划再动手' }).facts)
      .toEqual(['改动跨三个包，先写计划再动手'])
    expect(approvalFacts('enter_plan_mode', { reason: '   ' }).facts).toEqual([])
    expect(approvalQuestion('enter_plan_mode', 'enter_plan_mode', {})).toBe('要进入计划模式吗？')
  })

  it('labels an MCP call\'s first scalar inputs, one line each and never a wall', () => {
    const payload = {
      repo: 'unionj-cloud/forebrain-harness',
      title: 'cookie login still 401',
      body: 'x'.repeat(500),
      labels: ['bug'],
      nested: { x: 1 },
    }
    const facts = approvalFacts('mcp_tool', payload)
    // Key order, so the same call always reads the same; three lines at most,
    // under the labels the keys read as rather than the keys themselves.
    expect(facts.facts.map((line) => line.split(':')[0])).toEqual(['Body', 'Repo', 'Title'])
    expect(facts.facts[0]).toBe(`Body: ${'x'.repeat(160)}…`)
    expect(facts.facts[1]).toBe('Repo: unionj-cloud/forebrain-harness')
    expect(facts.facts[2]).toBe('Title: cookie login still 401')
    // A multi-line value is its first line, collapsed and trimmed.
    const multi = approvalFacts('mcp_tool', {
      patch: '*** Begin Patch\n*** Update File: a.go\n@@\n-old\n+new\n',
      notes: '  two   spaces\nand a second line',
    })
    expect(multi.facts).toEqual(['Notes: two spaces', 'Patch: *** Begin Patch'])
    expect(multi.facts.some((line) => line.includes('\n'))).toBe(false)
    expect(approvalQuestion('mcp_tool', 'mcp__github__create_issue', payload)).toBe('要调用 github 的 create_issue 吗？')
  })

  it('labels a key as words, snake_case and camelCase alike, as the terminal does', () => {
    // pkg/tool readableFieldLabel: the same key reads the same on both surfaces.
    expect(mcpFieldLabel('task_id')).toBe('Task id')
    expect(mcpFieldLabel('resumedAgentId')).toBe('Resumed agent id')
    expect(mcpFieldLabel('HTTPStatus')).toBe('HTTP status')
    expect(mcpFieldLabel('repo')).toBe('Repo')
    expect(mcpFieldLabel('  ')).toBe('Value')
  })

  it('quotes the search and its cap, falling back to the tool default', () => {
    expect(approvalFacts('web_search', { query: '  forebrain harness  ' }).facts).toEqual(['“forebrain harness” 最多 5 条'])
    expect(approvalFacts('web_search', { query: 'q', results_limit: 10 }).facts).toEqual(['“q” 最多 10 条'])
    // The tool's own ceiling: the card never promises more than one call can ask.
    expect(approvalFacts('web_search', { query: 'q', results_limit: 25 }).facts).toEqual(['“q” 最多 10 条'])
    expect(approvalQuestion('web_search', 'web_search', {})).toBe('要我搜一下公开网络吗？')
  })

  it('shows a memory note\'s file and scope beside its own scrollable body', () => {
    const project = approvalFacts('memory_note', { filename: 'note.md', note: '# body', scope: 'project' })
    expect(project.facts).toEqual(['note.md 项目记忆'])
    expect(project.bodyMarkdown).toBe('# body')
    const global = approvalFacts('memory_note', { filename: 'n.md', note: 'x', scope: 'global' })
    expect(global.facts).toEqual(['n.md 全局记忆'])
    // The scope defaults to the project's own memory.
    expect(approvalFacts('memory_note', { filename: 'n.md' }).facts).toEqual(['n.md 项目记忆'])
    expect(approvalQuestion('memory_note', 'memories_add_ad_hoc_note', {})).toBe('要我把这条记进长期记忆吗？')
  })

  it('asks about publishing a skill, with the note as its one fact', () => {
    // A publish is its own family: the two-choice fallback would ask a
    // question about nothing, and the note is what the reader is accepting
    // besides the next version (plan 425 D6).
    expect(approvalFamily('skill_publish', {})).toBe('skill_publish')
    expect(approvalQuestion('skill_publish', 'skill_publish', { name: 'run-forebrain' }))
      .toBe('要将 run-forebrain 发布为新版本吗？')
    expect(approvalFacts('skill_publish', { name: 'run-forebrain', note: 'fix driver' }).facts).toEqual(['fix driver'])
    // The engine's effect sentence leads, and the note follows it.
    const withRationale = approvalFacts('skill_publish', {
      name: 'run-forebrain',
      note: 'fix driver',
      justification: 'It takes effect in the next session: this conversation keeps loading the copy it started with.',
    })
    expect(withRationale.facts).toEqual([
      'It takes effect in the next session: this conversation keeps loading the copy it started with.',
      'fix driver',
    ])
    // An older engine that sent no note draws no fact row.
    expect(approvalFacts('skill_publish', { name: 'run-forebrain' }).facts).toEqual([])
  })

  it('shows the protected read\'s path and the engine\'s reason, for any reading tool', () => {
    expect(approvalFacts('protected_read', { file_path: 'forebrain.yaml', resolved_file_path: '~/.forebrain/forebrain.yaml' }).facts)
      .toEqual(['~/.forebrain/forebrain.yaml'])
    expect(approvalQuestion('protected_read', 'read_file', {})).toBe('这是 Forebrain 自己的配置文件，要读吗？')
    // An `lsp` read falls through the same authorizeRead, so it asks the same
    // question with the same facts — the reason first, then the file.
    const lsp = approvalFacts('protected_read', {
      operation: 'workspace_symbols',
      file_path: '~/.forebrain/forebrain.yaml',
      resolved_file_path: '/home/u/.forebrain/forebrain.yaml',
      force_tool_approval: true,
      approval_reason: 'protected_path',
      justification: 'Reading /home/u/.forebrain/forebrain.yaml is inside Forebrain\'s own home.',
    })
    expect(lsp.facts).toEqual([
      'Reading /home/u/.forebrain/forebrain.yaml is inside Forebrain\'s own home.',
      '/home/u/.forebrain/forebrain.yaml',
    ])
    expect(lsp.rationale).toBe('Reading /home/u/.forebrain/forebrain.yaml is inside Forebrain\'s own home.')
  })

  it('leads every family with the engine\'s own sentence, once', () => {
    // A plan-mode command the engine could not prove read-only: the sentence
    // the user is being asked about is the whole point of the prompt.
    const planMode = approvalFacts('shell', {
      command: 'python3 script.py',
      force_tool_approval: true,
      approval_reason: 'plan_mode_unproven_command',
      justification: 'Plan mode is active: this command could not be proven read-only.',
    })
    expect(planMode.facts).toEqual(['Plan mode is active: this command could not be proven read-only.'])
    // A family that already says it does not say it twice.
    const dangerous = approvalFacts('shell', {
      command: 'rm -f /tmp/x', dangerous_rule: 'forced_rm', justification: '强制删除文件（rm -f），引擎把这类命令列为危险命令',
    })
    expect(dangerous.facts).toEqual(['强制删除文件（rm -f），引擎把这类命令列为危险命令'])
    // The sandbox branch renders the payload's own reason, so its rationale
    // slot stays empty rather than restating it in a second sentence.
    expect(approvalFacts('shell_outside_sandbox', {
      sandbox_denial_reason: 'write outside roots',
      justification: 'This command was blocked: write outside roots. Allow it to run with full access?',
    }).rationale).toBeUndefined()
    // An escalation the engine never refused has no denial reason to render, so
    // the sentence the model wrote for it is all the card has to go on — and
    // nothing on the card claims the sandbox blocked a command it never ran.
    expect(approvalFacts('shell_outside_sandbox', {
      sandbox_permissions: 'require_escalated',
      justification: 'Installing dependencies writes outside the project, so ask before doing it.',
    }).facts).toEqual(['Installing dependencies writes outside the project, so ask before doing it.'])
  })

  it('asks a page-changing browser action about one action on one site', () => {
    const payload = { action: 'click', url: 'https://github.com/login', summary: 'click e12', rule_content: 'domain:github.com' }
    expect(approvalFamily('browser_act', payload)).toBe('browser_act')
    const facts = approvalFacts('browser_act', payload)
    expect(facts.family).toBe('browser_act')
    expect(facts.facts).toEqual(['动作：click', '站点：https://github.com/login'])
    expect(approvalQuestion('browser_act', 'browser_act', payload)).toBe('要让它在你的浏览器里执行这一步吗？')
    // The read tool and the evaluate tool keep their own questions.
    expect(approvalFamily('browser', {})).toBe('builtin_tool')
    expect(approvalQuestion('builtin_tool', 'browser_evaluate', {})).toBe('要在页面里运行这段 JavaScript 吗？')
  })

  it('adds the fetch\'s routing facts only when the payload carries them', () => {
    // A plain fetch says nothing extra: the card's own lines cover it.
    expect(approvalFacts('web_fetch', { url: 'https://example.org/page' }).facts).toEqual([])
    expect(approvalFacts('web_fetch', {
      url: 'https://example.org/page',
      routed_provider: 'deepseek',
      allow_private_ip: true,
    }).facts).toEqual(['由 deepseek 在服务端取回', '私网地址已放开'])
    // Each fact stands on its own: an empty provider is not a provider.
    expect(approvalFacts('web_fetch', { routed_provider: '' }).facts).toEqual([])
    expect(approvalFacts('web_fetch', { allow_private_ip: true }).facts).toEqual(['私网地址已放开'])
    // The family stays the fetch gate's own, so the card keeps its shape.
    expect(approvalFamily('web_fetch', { routed_provider: 'deepseek' })).toBe('web_fetch')
  })

  it('gives the fallback the engine\'s reason and nothing it invented', () => {
    // The reason is the only thing this card can honestly say: it has no rule of
    // its own to quote. With none in the payload it says nothing extra.
    expect(approvalFacts('fallback', { justification: 'you asked' }).facts).toEqual(['you asked'])
    expect(approvalFacts('fallback', {}).facts).toEqual([])
    expect(approvalQuestion('fallback', 'lsp', {})).toBe('要允许这次调用吗？')
  })

  it('parses the engine\'s payload and survives one it cannot parse', () => {
    expect(parseApprovalPayload('{"command":"ls"}')).toEqual({ command: 'ls' })
    expect(parseApprovalPayload('not json')).toEqual({})
    expect(parseApprovalPayload('[1,2]')).toEqual({})
  })
})
