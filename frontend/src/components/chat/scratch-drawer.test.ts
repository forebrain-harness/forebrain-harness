import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import tip from '@/directives/tip'
import { config } from '@vue/test-utils'
import { setLocale } from '@/locales'
import SubagentConversation from './SubagentConversation.vue'
import type { SubagentTranscript } from '@/composables/useChatStream'

config.global.directives = { tip }

vi.mock('@/composables/providePendingActions', () => ({
  injectPendingActions: () => null,
}))

describe('scratch', () => {
  it('reviewer tool card title', () => {
    setLocale('zh')
    const record = {
      agentId: 'plan-review-e2e-1',
      agentType: 'plan-reviewer',
      task: 'review the plan against the README',
      status: 'running',
      blocks: [
        { kind: 'prompt', text: 'review the plan against the README' },
        {
          kind: 'tool',
          step: {
            stepId: 'call-e2e-review-read',
            toolName: 'read',
            cardFacts: {
              v: 1,
              tool: 'read',
              status: 'running',
              action: 'Reading',
              target: 'README.md',
            },
            status: 'running',
          },
        },
      ],
    } as unknown as SubagentTranscript
    const wrapper = mount(SubagentConversation, { props: { record } })
    expect(wrapper.find('.ttl .verb').text()).toBe('正在读取')
    expect(wrapper.find('.ttl .tgt').text()).toBe('README.md')
  })
})
