import { beforeAll, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import tip from '@/directives/tip'
import type { LlmModelRow } from '@/lib/api'
import { setLocale } from '@/locales'
import ModelsTable from './ModelsTable.vue'

/**
 * The model cell reads the vendor listing's display name when the row carries
 * one, and the wire id otherwise — the same rule every model label follows.
 * The row's identity (data-model-row) stays the row id either way.
 */

beforeAll(() => {
  setLocale('en')
})

function row(overrides: Partial<LlmModelRow> = {}): LlmModelRow {
  return {
    id: 'r1',
    provider: 'qodercn',
    providerName: 'Qoder',
    custom: false,
    model: 'gfmodel',
    baseUrl: 'https://gateway.qoder.com.cn',
    apiPath: '/algo/api/v2/service/pro/sse/agent_chat_generation',
    urlVerbatim: false,
    subagentAllowed: false,
    protocol: 'chat/completions',
    endpoint: 'https://gateway.qoder.com.cn/algo/api/v2/service/pro/sse/agent_chat_generation',
    apiKeySet: false,
    loginBacked: true,
    caps: {},
    effortsKnown: false,
    catalogCaps: {},
    isDefault: false,
    createdAt: 0,
    ...overrides,
  }
}

function mountTable(rows: LlmModelRow[]) {
  return mount(ModelsTable, {
    props: { rows },
    global: { directives: { tip } },
  })
}

describe('ModelsTable', () => {
  it('shows the vendor listing display name in the model cell', () => {
    const wrapper = mountTable([row({ modelName: 'GLM-5.3-Flash' })])
    const cell = wrapper.get('[data-testid="models-cell-model"]')
    expect(cell.text()).toBe('GLM-5.3-Flash')
    expect(wrapper.find('[data-model-row="r1"]').exists()).toBe(true)
  })

  it('keeps the wire id when the listing named none', () => {
    const wrapper = mountTable([row()])
    expect(wrapper.get('[data-testid="models-cell-model"]').text()).toBe('gfmodel')
  })

  it('marks a row a setting pins, and names the owners in the title', () => {
    const wrapper = mountTable([
      row({ id: 'pinned', model: 'pinned-model', pinnedBy: [{ kind: 'plan_review' }, { kind: 'subagent', name: 'explore' }] }),
      row({ id: 'plain', model: 'plain-model' }),
    ])
    const badge = wrapper.find('[data-testid="models-cell-pinned"]')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toBe('Referenced')
    expect(badge.attributes('title')).toBe('plan review, subagent explore')
    // The plain row draws no badge.
    expect(wrapper.findAll('[data-testid="models-cell-pinned"]')).toHaveLength(1)
  })
})
// The key cell of a sign-in row is the account's own name and nothing else
// (owner 2026-12-01): no 「账号登录」 prefix, the plan in parentheses, no dot.
describe('ModelsTable account name', () => {
  it('shows the source account alone, its detail in parentheses', () => {
    const wrapper = mountTable([
      row({ source: 'chatgpt', sourceAccount: { name: 'dev@example.test', detail: 'plus' } }),
    ])
    const cell = wrapper.get('[data-testid="models-cell-account-name"]').text()
    expect(cell).toBe('dev@example.test（plus）')
    expect(wrapper.find('[data-testid="models-cell-account"]').exists()).toBe(false)
  })

  it('says Not signed in when the sign-in row names no account', () => {
    const wrapper = mountTable([row({ source: 'chatgpt' })])
    expect(wrapper.find('[data-testid="models-cell-account-name"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="models-cell-account"]').text()).toBe('Not signed in')
  })
})
