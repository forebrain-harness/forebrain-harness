import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import { forebrainApi, type LlmModelChoice } from '@/lib/api'
import { setLocale } from '@/locales'

import SuggestionSettingsPage from './SuggestionSettingsPage.vue'

/**
 * The editor's next-step suggestion page (plan 453): the idle composer's
 * prediction, configured on the editor's own settings tab. The page owns the
 * form — the webview has no SettingsView to load it — so it reads the stored
 * values itself and draws the block that writes them.
 */
describe('SuggestionSettingsPage', () => {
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
  ]

  beforeAll(() => setLocale('zh'))

  beforeEach(() => {
    vi.spyOn(forebrainApi, 'settings').mockResolvedValue({
      values: {
        'agents.prompt_suggestion.model': 'llm-row-1',
        'agents.prompt_suggestion.reasoning_effort': 'low',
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

  it('loads the stored row and draws the model row', async () => {
    const wrapper = mount(SuggestionSettingsPage)
    await flushPromises()
    await wrapper.vm.$nextTick()

    expect(wrapper.find('[data-testid="suggestion-settings-page"]').exists()).toBe(true)
    expect(wrapper.find('[data-group="prompt-suggestion-model"]').exists()).toBe(true)
    // The stored row is echoed, and the level it opens on is written into the
    // draft.
    expect((wrapper.find('[data-prompt-suggestion-effort]').element as HTMLSelectElement).value).toBe('low')
  })
})
