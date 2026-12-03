import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, type SubagentConfigDetail, type ToolMetaRecord } from '@/lib/api'
import { setLocale } from '@/locales'
import { pickOption, selectedText } from '@/test-utils/formControls'
import { InlineTeleport } from '@/test-utils/portal'

import SubagentConfigDrawer from './SubagentConfigDrawer.vue'

/**
 * The subagent drawer (plan 079): one subagent as this primary agent
 * configures it. These tests hold what the form promises — a built-in's prompt
 * is shown in full and only written when it was rewritten, an effort goes with
 * the model chosen beside it, the tool picker never offers subagent_*, 恢复默认
 * clears the rewrite instead of writing a text, a system subagent has nothing
 * to change, and a refusal leaves the drawer open with the server's words.
 */
function detail(overrides: Partial<SubagentConfigDetail> = {}): SubagentConfigDetail {
  return {
    name: 'explore',
    kind: 'builtin',
    description: 'Read-only investigation: searches the code, finds files and call sites',
    modelProvider: '',
    model: '',
    reasoningEffort: '',
    modelSource: '',
    tools: 'read_only',
    allowedTools: [],
    continuable: false,
    enabled: true,
    promptOverridden: false,
    systemPrompt: 'You are the explore subagent.',
    defaultPrompt: 'You are the explore subagent.',
    ...overrides,
  }
}

function tool(name: string): ToolMetaRecord {
  return { name, description: '', category: 'file', readOnly: true }
}

function mountDrawer(props: Record<string, unknown> = {}): VueWrapper {
  return mount(SubagentConfigDrawer, {
    props: { open: true, agentId: 'main', name: 'explore', mode: 'edit', ...props },
    // The drawer's selects are the library's, whose items render through a
    // portal: attached to the document, the shared `pickOption` reaches them
    // the way a person's clicks would.
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

enableAutoUnmount(afterEach)

async function openDrawer(props: Record<string, unknown> = {}): Promise<VueWrapper> {
  const wrapper = mountDrawer(props)
  await flushPromises()
  return wrapper
}

describe('SubagentConfigDrawer', () => {
  beforeAll(() => setLocale('zh'))

  beforeEach(() => {
    vi.spyOn(forebrainApi, 'subagentConfig').mockResolvedValue(detail())
    // One list for every picker (plan 266): the install's rows, by id, each with
    // the endpoint it calls.
    vi.spyOn(forebrainApi, 'llmModelChoices').mockResolvedValue([
      {
        id: 'm-deepseek',
        provider: 'deepseek',
        providerName: '深度求索',
        model: 'deepseek-v4',
        baseUrl: 'https://api.deepseek.com',
        apiPath: '/chat/completions',
        endpoint: 'https://api.deepseek.com/chat/completions',
        label: 'deepseek/deepseek-v4',
        efforts: ['low', 'medium', 'high'],
        supportsImages: false,
      },
      {
        id: 'm-openai',
        provider: 'openai',
        providerName: 'OpenAI',
        model: 'gpt-5.4',
        baseUrl: 'https://api.openai.com/v1',
        apiPath: '/chat/completions',
        endpoint: 'https://api.openai.com/v1/chat/completions',
        label: 'openai/gpt-5.4',
        efforts: ['low', 'high'],
        supportsImages: true,
      },
    ])
    vi.spyOn(forebrainApi, 'toolsPage').mockResolvedValue({
      rows: [tool('read_file'), tool('subagent_run'), tool('grep')],
      categories: ['file'],
      total: 3,
      page: 1,
      pageSize: 100,
    })
    vi.spyOn(forebrainApi, 'updateSubagentConfig').mockResolvedValue({ name: 'explore' })
    vi.spyOn(forebrainApi, 'createSubagentConfig').mockResolvedValue({ name: 'db-migrator' })
    vi.spyOn(forebrainApi, 'updateSharedSubagent').mockResolvedValue({ rows: [], types: [] })
    vi.spyOn(forebrainApi, 'createSharedSubagent').mockResolvedValue({ rows: [], types: [] })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('shows a built-in as its model and level alone, with no prompt field', async () => {
    // A built-in's entry is a pin (P5): the prompt rewrite and its badge
    // retire, so the drawer offers the model and the level and nothing else.
    vi.mocked(forebrainApi.subagentConfig).mockResolvedValue(
      detail({ systemPrompt: 'You are the explore subagent.', defaultPrompt: 'You are the explore subagent.' }),
    )
    const wrapper = await openDrawer()

    expect(wrapper.find('.forebrain-drawer-head b').text()).toBe('编辑内置子代理 explore')
    expect(wrapper.find('[data-testid="subagent-prompt"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subagent-overridden"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subagent-restore"]').exists()).toBe(false)
  })

  it('hides the effort while the model follows the primary agent', async () => {
    vi.mocked(forebrainApi.subagentConfig).mockResolvedValue(
      detail({ modelProvider: 'deepseek', model: 'm-deepseek', reasoningEffort: 'high', modelSource: 'agent' }),
    )
    const wrapper = await openDrawer()

    // Queried afresh each time: the drawer's contents are re-rendered by every
    // change, so a wrapper held across one would point at a stale element.
    const effort = () => wrapper.find('[data-testid="subagent-effort"]')
    expect(selectedText(effort().element as HTMLElement)).toBe('高')

    await pickOption(wrapper.find('[data-testid="subagent-model"]').element as HTMLElement, '跟随主代理（deepseek/deepseek-v4）')

    // Following the primary agent takes the effort with it: no model, no level
    // field at all.
    expect(effort().exists()).toBe(false)
    expect(wrapper.find('[data-testid="subagent-model"]').exists()).toBe(true)
  })

  // A level is required, so it is never sent beside no model (the store refuses
  // that): following the primary agent clears it.
  it('clears the level when the model is cleared', async () => {
    vi.mocked(forebrainApi.subagentConfig).mockResolvedValue(
      detail({ modelProvider: 'deepseek', model: 'm-deepseek', reasoningEffort: 'high', modelSource: 'agent' }),
    )
    const wrapper = await openDrawer()

    await pickOption(wrapper.find('[data-testid="subagent-model"]').element as HTMLElement, '跟随主代理（deepseek/deepseek-v4）')
    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    expect(forebrainApi.updateSubagentConfig).toHaveBeenCalledWith('main', 'explore', {
      model: '',
      reasoningEffort: '',
    })
  })

  it('offers a chosen tool set without the subagent_* family', async () => {
    vi.mocked(forebrainApi.subagentConfig).mockResolvedValue(
      detail({ name: 'db-migrator', kind: 'custom', defaultPrompt: undefined, systemPrompt: 'Migrate the database.' }),
    )
    const wrapper = await openDrawer({ name: 'db-migrator' })

    expect(wrapper.find('[data-testid="subagent-picker"]').exists()).toBe(false)
    await wrapper.find('[role="radio"][value="pick"]').trigger('click')
    await flushPromises()

    const picker = wrapper.find('[data-testid="subagent-picker"]')
    expect(picker.exists()).toBe(true)
    expect(picker.findAll('.sa-chk span').map((name) => name.text())).toEqual(['read_file', 'grep'])
    expect(picker.text()).not.toContain('subagent_run')
    expect(picker.find('[data-testid="subagent-pick-note"]').text()).toContain('已选 0 个')
  })

  it('opens a subagent that already picks its tools with that set chosen', async () => {
    vi.mocked(forebrainApi.subagentConfig).mockResolvedValue(
      detail({ name: 'db-migrator', kind: 'custom', defaultPrompt: undefined, tools: 'pick', allowedTools: ['grep'] }),
    )
    const wrapper = await openDrawer({ name: 'db-migrator' })
    await flushPromises()

    const picker = wrapper.find('[data-testid="subagent-picker"]')
    expect(picker.exists()).toBe(true)
    expect(picker.find('[data-testid="subagent-pick-note"]').text()).toContain('已选 1 个')
    const chosen = wrapper
      .findAll('.sa-chk')
      .filter((cell) => cell.find('[role="checkbox"]').attributes('aria-checked') === 'true')
    expect(chosen.map((cell) => cell.text())).toEqual(['grep'])

    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    expect(forebrainApi.updateSubagentConfig).toHaveBeenCalledWith(
      'main',
      'db-migrator',
      expect.objectContaining({ tools: 'pick', allowedTools: ['grep'] }),
    )
  })

  it("clears a custom subagent rewrite rather than writing it back, once 恢复默认 is pressed", async () => {
    vi.mocked(forebrainApi.subagentConfig).mockResolvedValue(
      detail({ kind: 'custom', promptOverridden: true, systemPrompt: 'MY OWN SCOUT', defaultPrompt: 'THE HARNESS ONE' }),
    )
    const wrapper = await openDrawer()

    expect(wrapper.find('[data-testid="subagent-overridden"]').text()).toBe('已改写')
    await wrapper.find('[data-testid="subagent-restore"]').trigger('click')

    expect((wrapper.find('[data-testid="subagent-prompt"]').element as HTMLTextAreaElement).value).toBe('THE HARNESS ONE')
    expect(wrapper.find('[data-testid="subagent-overridden"]').exists()).toBe(false)

    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    // The custom body is written whole: the fields the restore did not touch
    // ride along as the record held them.
    expect(forebrainApi.updateSubagentConfig).toHaveBeenCalledWith('main', 'explore', {
      description: 'Read-only investigation: searches the code, finds files and call sites',
      model: '',
      reasoningEffort: '',
      systemPrompt: 'THE HARNESS ONE',
      tools: 'read_only',
      allowedTools: [],
      continuable: false,
    })
    expect(wrapper.emitted('saved')).toEqual([['explore']])
  })

  it('writes a built-in as its model and level alone', async () => {
    const wrapper = await openDrawer()

    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    // The pin is all a built-in's write carries (P5): the prompt and the
    // switch are retired, and the gateway refuses them.
    expect(forebrainApi.updateSubagentConfig).toHaveBeenCalledWith('main', 'explore', {
      model: '',
      reasoningEffort: '',
    })
  })

  it('draws a system subagent with nothing to change and one way out', async () => {
    vi.mocked(forebrainApi.subagentConfig).mockResolvedValue(
      detail({ name: 'goal-evaluator', kind: 'system', tools: 'read_only', enabled: null, systemPrompt: 'You check whether the objective is met.' }),
    )
    const wrapper = await openDrawer({ name: 'goal-evaluator', mode: 'view' })

    expect(wrapper.find('.forebrain-drawer-head b').text()).toBe('查看系统子代理 goal-evaluator')
    expect(wrapper.findAll('input').every((input) => input.attributes('readonly') !== undefined)).toBe(true)
    // The model dropdown is the library's trigger, and it is off: nothing here is
    // this page's to change. A system subagent follows the primary agent, so it
    // has no level field to draw.
    const triggers = wrapper.findAll('[data-testid="subagent-model"], [data-testid="subagent-effort"]')
    expect(triggers).toHaveLength(1)
    expect(triggers.every((trigger) => trigger.attributes('disabled') !== undefined)).toBe(true)
    expect(wrapper.find('textarea').attributes('readonly')).toBeDefined()
    expect((wrapper.find('[data-testid="subagent-prompt"]').element as HTMLTextAreaElement).value).toBe('You check whether the objective is met.')
    // 何时调用 and the tool tier are the harness's facts about it.
    expect((wrapper.find('[data-testid="subagent-when"]').element as HTMLInputElement).value).toBe('/goal 每轮结束后')
    expect((wrapper.find('[data-testid="subagent-tools-fixed"]').element as HTMLInputElement).value).toBe('只读（内置，不能改）')
    expect(wrapper.find('[data-testid="subagent-note"]').text()).toBe('系统子代理只能查看。')

    const foot = wrapper.find('.forebrain-drawer-foot')
    expect(foot.findAll('button').map((button) => button.text())).toEqual(['关闭'])
  })

  it('keeps the drawer open and shows the server text when a create is refused', async () => {
    vi.mocked(forebrainApi.createSubagentConfig).mockRejectedValue(
      new Error('a subagent named "explore" is already configured for this agent'),
    )
    const wrapper = await openDrawer({ mode: 'create', name: undefined })

    expect(wrapper.find('.forebrain-drawer-head b').text()).toBe('新建子代理')
    await wrapper.find('[data-testid="subagent-name"]').setValue('explore')
    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    const block = wrapper.find('[data-testid="subagent-error"]')
    expect(block.text()).toContain('没有保存：')
    expect(block.text()).toContain('a subagent named "explore" is already configured for this agent')
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.find('.forebrain-drawer').exists()).toBe(true)
    // The form is still there, and the save can be tried again.
    expect((wrapper.find('[data-testid="subagent-name"]').element as HTMLInputElement).value).toBe('explore')
    expect(wrapper.find('[data-testid="subagent-save"]').attributes('disabled')).toBeUndefined()
  })

  it('refuses a name the server would refuse, before anything is sent', async () => {
    const wrapper = await openDrawer({ mode: 'create', name: undefined })

    await wrapper.find('[data-testid="subagent-name"]').setValue('DB_Migrator')
    expect(wrapper.find('[data-testid="subagent-name-invalid"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="subagent-save"]').attributes('disabled')).toBeDefined()

    await wrapper.find('[data-testid="subagent-name"]').setValue('db-migrator')
    expect(wrapper.find('[data-testid="subagent-name-invalid"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subagent-save"]').attributes('disabled')).toBeUndefined()
  })

  // A name means two different things (owner 2026-11-22): this agent's own
  // entry is a subagent_type the model dispatches (dashes only), while a shared
  // definition is a definition id and follows the primary agent's rule, so an
  // underscore is legal there and nowhere else.
  it('judges a name by the scope it is written to', async () => {
    const agentScope = await openDrawer({ mode: 'create', name: undefined })
    await agentScope.find('[data-testid="subagent-name"]').setValue('my_agent')
    expect(agentScope.find('[data-testid="subagent-name-invalid"]').exists()).toBe(true)
    expect(agentScope.find('[data-testid="subagent-save"]').attributes('disabled')).toBeDefined()

    vi.spyOn(forebrainApi, 'fetchSharedSubagents').mockResolvedValue({ rows: [], types: [] })
    const sharedScope = await openDrawer({ scope: 'global', agentId: undefined, name: undefined, mode: 'create' })
    await sharedScope.find('[data-testid="subagent-name"]').setValue('my_agent')
    expect(sharedScope.find('[data-testid="subagent-name-invalid"]').exists()).toBe(false)
    expect(sharedScope.find('[data-testid="subagent-save"]').attributes('disabled')).toBeUndefined()
    // Each scope names its own rule, so the help a reader sees matches the
    // check that judged the name.
    expect(sharedScope.find('[data-testid="subagent-name"]').attributes('placeholder')).toContain('repo_scout')
    expect(agentScope.find('[data-testid="subagent-name"]').attributes('placeholder')).toContain('db-migrator')
  })

  it('writes the preselected level for a model with no stored one', async () => {
    vi.mocked(forebrainApi.subagentConfig).mockResolvedValue(
      detail({ modelProvider: 'deepseek', model: 'm-deepseek', reasoningEffort: '', modelSource: 'agent' }),
    )
    const wrapper = await openDrawer()

    // A subagent's level is required: opening the row wrote the level the model
    // opens on (nearest medium) into the form, so that is what the save carries.
    expect(selectedText(wrapper.find('[data-testid="subagent-effort"]').element as HTMLElement)).toBe('中')

    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    expect(forebrainApi.updateSubagentConfig).toHaveBeenCalledWith('main', 'explore', {
      model: 'm-deepseek',
      reasoningEffort: 'medium',
    })
  })

  it('keeps the run mode a boolean although the select speaks in words', async () => {
    const wrapper = await openDrawer({ mode: 'create', name: undefined })

    await wrapper.find('[data-testid="subagent-name"]').setValue('db-migrator')
    await pickOption(wrapper.find('[data-testid="subagent-mode"]').element as HTMLElement, '完成即结束')

    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    // The option's own value is the word `off`; the form field — and the body
    // the server reads — stay boolean.
    expect(forebrainApi.createSubagentConfig).toHaveBeenCalledWith(
      'main',
      expect.objectContaining({ name: 'db-migrator', continuable: false }),
    )
  })

  // The install-wide scope (plan 314): the same form, a different registry. It
  // reads the definition from the registry's own list — the prompt included,
  // because the save writes every visible field — and its writes go to the
  // shared endpoints, never to an agent's.
  it('edits a shared definition through the global endpoints', async () => {
    vi.spyOn(forebrainApi, 'fetchSharedSubagents').mockResolvedValue({
      rows: [
        {
          ...detail({ name: 'repo-auditor', kind: 'shared', description: '审查一个仓库区域', systemPrompt: '你审查仓库。' }),
          defaultPrompt: undefined,
        },
      ],
      types: [],
    })
    const wrapper = await openDrawer({ scope: 'global', agentId: undefined, name: 'repo-auditor', mode: 'edit' })

    expect(wrapper.find('.forebrain-drawer-head b').text()).toBe('编辑共享子代理 repo-auditor')
    expect((wrapper.find('[data-testid="subagent-prompt"]').element as HTMLTextAreaElement).value).toBe('你审查仓库。')
    expect(wrapper.find('[data-testid="subagent-note"]').text()).toContain('所有主代理共用')

    await wrapper.find('[data-testid="subagent-description"]').setValue('审查仓库的改动')
    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    expect(forebrainApi.updateSubagentConfig).not.toHaveBeenCalled()
    expect(forebrainApi.updateSharedSubagent).toHaveBeenCalledWith(
      'repo-auditor',
      expect.objectContaining({ description: '审查仓库的改动', systemPrompt: '你审查仓库。' }),
    )
  })

  it('creates a shared definition through the global create', async () => {
    vi.spyOn(forebrainApi, 'fetchSharedSubagents').mockResolvedValue({ rows: [], types: [] })
    const wrapper = await openDrawer({ scope: 'global', agentId: undefined, name: undefined, mode: 'create' })

    expect(wrapper.find('.forebrain-drawer-head b').text()).toBe('新建共享子代理')
    await wrapper.find('[data-testid="subagent-name"]').setValue('repo-scout')
    await wrapper.find('[data-testid="subagent-description"]').setValue('finds files')
    await wrapper.find('[data-testid="subagent-prompt"]').setValue('You find files.')
    await wrapper.find('[data-testid="subagent-save"]').trigger('click')
    await flushPromises()

    expect(forebrainApi.createSubagentConfig).not.toHaveBeenCalled()
    expect(forebrainApi.createSharedSubagent).toHaveBeenCalledWith(
      expect.objectContaining({ name: 'repo-scout', description: 'finds files', systemPrompt: 'You find files.' }),
    )
  })
})
