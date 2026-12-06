import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, onMounted } from 'vue'

import { forebrainApi, type LlmModelChoice } from '@/lib/api'
import { setLocale } from '@/locales'
import { useSettingsForm } from './form/useSettingsForm'
import PromptSuggestionModelGroup from './PromptSuggestionModelGroup.vue'

/** The idle composer's next-step suggestion block (plan 453): one global row —
 * a configured model row and a thinking level — saved through the settings
 * interface as the two `agents.prompt_suggestion.*` paths, and nothing else. */
describe('PromptSuggestionModelGroup', () => {
  const rows: LlmModelChoice[] = [
    {
      id: 'llm-row-1',
      provider: 'openai',
      providerName: 'OpenAI',
      model: 'gpt-main',
      baseUrl: 'https://api.openai.test/v1',
      apiPath: '/chat/completions',
      endpoint: 'https://api.openai.test/v1/chat/completions',
      label: 'openai/gpt-main',
      efforts: ['low', 'high'],
      defaultEffort: 'low',
      supportsImages: false,
    },
    // A row the API says can turn thinking off, and one it says nothing about:
    // the picker is the answer's, never a list of its own (plan 319).
    {
      id: 'llm-row-off',
      provider: 'openai',
      providerName: 'OpenAI',
      model: 'gpt-off',
      baseUrl: 'https://api.openai.test/v1',
      apiPath: '/chat/completions',
      endpoint: 'https://api.openai.test/v1/chat/completions',
      label: 'openai/gpt-off',
      efforts: ['none', 'high', 'xhigh'],
      defaultEffort: '',
      supportsImages: false,
    },
    {
      id: 'llm-row-plain',
      provider: 'openai',
      providerName: 'OpenAI',
      model: 'gpt-plain',
      baseUrl: 'https://api.openai.test/v1',
      apiPath: '/chat/completions',
      endpoint: 'https://api.openai.test/v1/chat/completions',
      label: 'openai/gpt-plain',
      efforts: [],
      defaultEffort: '',
      supportsImages: false,
    },
  ]

  beforeEach(() => {
    setLocale('zh')
    vi.spyOn(forebrainApi, 'settings').mockResolvedValue({
      values: {
        'agents.prompt_suggestion.model': 'llm-row-1',
        'agents.prompt_suggestion.reasoning_effort': '',
      },
      secrets: {},
      meta: { approvalPresetsVisible: true, claudeCodeAvailable: false, builtinHandoffPrompt: 'builtin prompt' },
    })
    vi.spyOn(forebrainApi, 'llmModelChoices').mockResolvedValue(rows)
    vi.spyOn(forebrainApi, 'saveSettings').mockResolvedValue({ saved: true, applies: 'next_turn' })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  /** Mounts the block with the page's own form behind it, as SettingsView does. */
  async function mountGroup() {
    const Host = defineComponent({
      components: { UnderTest: PromptSuggestionModelGroup },
      setup() {
        const form = useSettingsForm()
        onMounted(() => void form.load())
        return { form }
      },
      template: '<UnderTest :form="form" />',
    })
    const wrapper = mount(Host)
    await flushPromises()
    await wrapper.vm.$nextTick()
    return wrapper
  }

  it('draws the two rows, each labelled with its subject', async () => {
    const wrapper = await mountGroup()
    expect(wrapper.find('[data-group="prompt-suggestion-model"] h3').text()).toBe('下一步推荐')
    // The block is drawn bare, so the row labels carry the subject: the page
    // already has two rows called 「使用的模型」.
    expect(wrapper.text()).toContain('下一步推荐 · 使用的模型')
    expect(wrapper.text()).toContain('下一步推荐 · 思考强度')
    // The stored row is echoed, and the level it opens on is written into the
    // draft — so the bar offers to save a stored empty level.
    expect((wrapper.find('[data-prompt-suggestion-effort]').element as HTMLSelectElement).value).toBe('low')
    expect(wrapper.find('.ps__tray').classes()).toContain('ps__tray--open')
  })

  it('choosing a model writes the row id and preselects its level', async () => {
    const wrapper = await mountGroup()
    await wrapper.find('[data-prompt-suggestion-effort]').setValue('high')
    expect((wrapper.find('[data-prompt-suggestion-effort]').element as HTMLSelectElement).value).toBe('high')

    // The clear x answers "": no model, so no level field either.
    await wrapper.find('[data-goal-evaluator-clear]').trigger('click')
    expect(wrapper.find('[data-prompt-suggestion-effort]').exists()).toBe(false)

    await wrapper.find('[data-goal-evaluator-model]').trigger('click')
    await wrapper.find('[data-goal-evaluator-option="llm-row-1"]').trigger('click')
    expect((wrapper.find('[data-prompt-suggestion-effort]').element as HTMLSelectElement).value).toBe('low')
  })

  it('saves the row id and the level as exactly the two prompt-suggestion paths', async () => {
    // Nothing configured yet, so both paths are what the save carries.
    vi.mocked(forebrainApi.settings).mockResolvedValue({
      values: { 'agents.prompt_suggestion.model': '', 'agents.prompt_suggestion.reasoning_effort': '' },
      secrets: {},
      meta: { approvalPresetsVisible: true, claudeCodeAvailable: false, builtinHandoffPrompt: 'builtin prompt' },
    })
    const wrapper = await mountGroup()
    // The menu opens on mount (the prototype's state), so the row is one click.
    await wrapper.find('[data-goal-evaluator-option="llm-row-1"]').trigger('click')
    await wrapper.find('[data-prompt-suggestion-effort]').setValue('high')
    await wrapper.find('[data-prompt-suggestion-save]').trigger('click')
    await flushPromises()
    expect(forebrainApi.saveSettings).toHaveBeenCalledWith(
      {
        'agents.prompt_suggestion.model': 'llm-row-1',
        'agents.prompt_suggestion.reasoning_effort': 'high',
      },
      {},
    )
    expect(wrapper.find('[data-prompt-suggestion-saved]').exists()).toBe(true)
  })

  it('keeps the draft and shows a refusal in the gateway\'s own words', async () => {
    vi.mocked(forebrainApi.saveSettings).mockRejectedValue({
      response: { status: 400, data: { path: 'agents.prompt_suggestion.model', message: '这个设置项要选一个已配置的模型' } },
    })
    const wrapper = await mountGroup()
    await wrapper.find('[data-prompt-suggestion-effort]').setValue('high')
    await wrapper.find('[data-prompt-suggestion-save]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[role="alert"]').text()).toBe('这个设置项要选一个已配置的模型')
    expect((wrapper.find('[data-prompt-suggestion-effort]').element as HTMLSelectElement).value).toBe('high')
    expect(wrapper.find('.ps__tray').classes()).toContain('ps__tray--open')
  })

  it('restores the row\'s own default level with 「恢复为模型默认」', async () => {
    // Stored as the level the block opens on, so resetting leaves nothing to save.
    vi.mocked(forebrainApi.settings).mockResolvedValue({
      values: {
        'agents.prompt_suggestion.model': 'llm-row-1',
        'agents.prompt_suggestion.reasoning_effort': 'low',
      },
      secrets: {},
      meta: { approvalPresetsVisible: true, claudeCodeAvailable: false, builtinHandoffPrompt: 'builtin prompt' },
    })
    const wrapper = await mountGroup()
    await wrapper.find('[data-prompt-suggestion-effort]').setValue('high')
    await wrapper.find('[data-prompt-suggestion-reset]').trigger('click')
    expect((wrapper.find('[data-prompt-suggestion-effort]').element as HTMLSelectElement).value).toBe('low')
    // Back at the stored level: nothing left to save.
    expect(wrapper.find('.ps__tray').classes()).not.toContain('ps__tray--open')
  })

  /** One save's effort select, as the values a reader can pick. */
  function effortValues(wrapper: Awaited<ReturnType<typeof mountGroup>>): string[] {
    return wrapper
      .find('[data-prompt-suggestion-effort]')
      .findAll('option')
      .map((option) => (option.element as HTMLOptionElement).value)
  }

  // The levels are the chosen row's own answer — the API's list, in the API's
  // order — and every one of them is a level the form can store (plan 319).
  it('offers the levels the chosen row answers, Off only where it lists it', async () => {
    const wrapper = await mountGroup()
    // The first row has two levels and no off switch: exactly those two, and no
    // invented "none".
    expect(effortValues(wrapper)).toEqual(['low', 'high'])

    // The menu opens on mount (the prototype's state), so the row is one click.
    await wrapper.find('[data-goal-evaluator-option="llm-row-off"]').trigger('click')
    // This row does list `none`: it is offered as one of its levels.
    expect(effortValues(wrapper)).toEqual(['none', 'high', 'xhigh'])

    await wrapper.find('[data-goal-evaluator-model]').trigger('click')
    await wrapper.find('[data-goal-evaluator-option="llm-row-plain"]').trigger('click')
    // A row with no levels answers an empty list: the field is not drawn at all.
    expect(wrapper.find('[data-prompt-suggestion-effort]').exists()).toBe(false)
  })

  // A level is the model row's, so the row says which setting comes first
  // rather than offering levels nothing can back.
  it('waits for a model, and says so', async () => {
    vi.mocked(forebrainApi.settings).mockResolvedValue({
      values: { 'agents.prompt_suggestion.model': '', 'agents.prompt_suggestion.reasoning_effort': '' },
      secrets: {},
      meta: { approvalPresetsVisible: true, claudeCodeAvailable: false, builtinHandoffPrompt: 'builtin prompt' },
    })
    const wrapper = await mountGroup()
    expect(wrapper.find('[data-prompt-suggestion-effort]').exists()).toBe(false)
    expect(wrapper.find('[data-prompt-suggestion-hint]').text()).toBe('先指定模型再选思考强度')
  })
})
