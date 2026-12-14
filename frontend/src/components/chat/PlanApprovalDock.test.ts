import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { config, flushPromises, mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'

import { forebrainApi, type ActionRecord, type SessionApprovalRequest } from '@/lib/api'
import { setLocale } from '@/locales'
import { usePendingActions } from '@/composables/usePendingActions'
import { PendingActionsKey } from '@/composables/providePendingActions'
import type { SessionPlan } from '@/composables/useSessionPlans'
import type { ActionRow } from '@/composables/usePendingActions'
import PlanApprovalDock from './PlanApprovalDock.vue'
import tip from '@/directives/tip'

/**
 * The plan approval where the input was (plan 138): the plan and its verdicts
 * replace the composer while the planner waits — the plan itself scrolled and
 * fading, the four verdicts on the tinted footer every approval closes on,
 * keep planning's words required (an empty send stays gray, Esc is the
 * wordless refusal), a review in flight one line and its stop, and the eye
 * opening the whole plan in the drawer's plan tab.
 */
config.global.directives = { tip }

const PLAN_TEXT = '# 计划：退出计划模式的网页审批\n\n1. 先读 README。\n2. 再对照计划逐条检查。\n'

function exitPlanAction(id = 'act-exit'): ActionRow {
  return {
    id,
    kind: 'exit_plan_mode',
    status: 'pending',
    payloadJson: JSON.stringify({ session_id: 's1' }),
    createdAt: 1,
    updatedAt: 1,
  } as ActionRecord
}

/** The dock under the page's own store, with its reads mocked. */
function mountDock(
  record: ActionRow,
  request: Partial<SessionApprovalRequest> = {},
  onOpenPlan?: (plan: SessionPlan) => void,
  extra: { sessionType?: string } = {},
) {
  vi.spyOn(forebrainApi, 'actionsList').mockResolvedValue([record as ActionRecord])
  vi.spyOn(forebrainApi, 'sessionApprovalRequest').mockResolvedValue({
    actionId: record.id,
    kind: 'exit_plan_mode',
    planText: PLAN_TEXT,
    planReviewModels: [],
    planReviews: [],
    planReviewActive: null,
    ...request,
  } as SessionApprovalRequest)
  vi.spyOn(forebrainApi, 'sessionPlans').mockResolvedValue([
    { name: 'plan.md', path: '/w/plans/138.md', updatedAt: 2, markdown: PLAN_TEXT },
  ])
  const store = usePendingActions({ sessionId: ref('s1'), version: ref(0), contextUsedPercent: ref(72) })
  const wrapper = mount(PlanApprovalDock, {
    props: {
      action: record,
      sessionId: 's1',
      ...(onOpenPlan ? { onOpenPlan } : {}),
      ...(extra.sessionType ? { sessionType: extra.sessionType } : {}),
    },
    global: { provide: { [PendingActionsKey]: store } },
    attachTo: document.body,
  })
  return { wrapper, store }
}

describe('PlanApprovalDock', () => {
  beforeAll(() => setLocale('zh'))
  afterAll(() => setLocale('en'))

  it('shows the plan and its choices where the input was', async () => {
    const { wrapper } = mountDock(exitPlanAction())
    await flushPromises()

    const dock = wrapper.get('[data-testid="exit-plan-approval"]')
    // The head names the plan and its file; the body is the plan itself.
    expect(dock.text()).toContain('计划')
    expect(dock.text()).toContain('/w/plans/138.md')
    const planBody = wrapper.get('[data-testid="exit-plan-text"]')
    await vi.waitFor(() => {
      expect(planBody.text()).toContain('再对照计划逐条检查')
    })
    // The four choices in the overlay's order, the clear-context one naming
    // what it frees; the feedback field waits for its own verdict.
    expect(wrapper.get('[data-testid="exit-plan-approve-clear"]').text()).toBe('批准并清空上下文（已用 72%）')
    expect(wrapper.get('[data-testid="exit-plan-approve"]').text()).toBe('批准')
    expect(wrapper.get('[data-testid="exit-plan-keep-planning"]').text()).toBe('继续规划')
    expect(wrapper.find('[data-testid="exit-plan-ask-review"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="exit-plan-feedback"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps keep-planning\'s send gray until there are words; Esc refuses and stops', async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    const deny = vi.spyOn(forebrainApi, 'actionsDeny').mockResolvedValue({} as never)
    const { wrapper } = mountDock(exitPlanAction())
    await flushPromises()

    // The verdict opens the field; an empty send is disabled — the words are
    // required, they are what the planner reads.
    await wrapper.get('[data-testid="exit-plan-keep-planning"]').trigger('click')
    await nextTick()
    const send = wrapper.get('[data-testid="exit-plan-send-feedback"]')
    expect(send.attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="exit-plan-feedback-input"]').setValue('把第二步改成先写测试')
    expect(send.attributes('disabled')).toBeUndefined()

    // Enter sends the words to the planner (a deny with the user's reason).
    await wrapper.get('[data-testid="exit-plan-feedback-input"]').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(deny).toHaveBeenCalledWith('act-exit', { reason: '把第二步改成先写测试' })

    // Esc on the words is the wordless refusal: the stop, not the collapse.
    await wrapper.get('[data-testid="exit-plan-keep-planning"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-feedback-input"]').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(approve).toHaveBeenCalledWith('act-exit', { decision: 'cancel', reason: 'web:cancel' })
    wrapper.unmount()
  })

  it('opens the whole plan in the drawer from the eye', async () => {
    const opened: SessionPlan[] = []
    const { wrapper } = mountDock(exitPlanAction(), {}, (plan) => opened.push(plan))
    await flushPromises()

    await wrapper.get('[data-testid="exit-plan-open-plan"]').trigger('click')
    expect(opened).toHaveLength(1)
    expect(opened[0].path).toBe('/w/plans/138.md')
    wrapper.unmount()
  })

  it('says a review in flight and offers its stop; a picker lists the models', async () => {
    const running = mountDock(exitPlanAction('act-exit'), {
      planReviewActive: { reviewId: 'r1', provider: 'deepseek', model: 'deepseek-v4-flash', agentId: 'agent-r1' },
    })
    await flushPromises()
    expect(running.wrapper.get('[data-testid="exit-plan-approval"]').text()).toContain('正在评审这份计划')
    expect(running.wrapper.get('[data-testid="exit-plan-stop-review"]').text()).toBe('停止')
    running.wrapper.unmount()

    // With reviewers configured, the ask-review verdict is there and its list
    // opens on the footer, the current one marked.
    const withModels = mountDock(exitPlanAction('act-exit'), {
      planReviewModels: [
        { provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { provider: 'zhipuai', model: 'glm-5.3-flash' },
      ],
    })
    await flushPromises()
    await withModels.wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    const models = withModels.wrapper.findAll('[data-testid="plan-review-model"]')
    expect(models.map((m) => m.text())).toEqual(['deepseek/deepseek-v4-flash当前', 'zhipuai/glm-5.3-flash'])
    withModels.wrapper.unmount()
  })

  // Two custom rows of one model are two reviewers, and the card names each by
  // the provider whose data describes it — the label the engine sends — never
  // as 「custom/<model>」 twice (owner 2026-12-14). An offer recorded before the
  // label was carried still reads by its own halves, as it always did.
  it('names a custom reviewer by the provider whose data describes it', async () => {
    const reviewers = [
      { id: 'via-minimax', provider: 'custom', model: 'minimax-m4', label: 'minimax/minimax-m4', current: true },
      { id: 'via-autocode', provider: 'custom', model: 'minimax-m4', label: 'autocode/minimax-m4' },
      { id: 'bare', provider: 'custom', model: 'bare-model', modelName: 'bare-model' },
    ]
    // The review in flight names its reviewer.
    const running = mountDock(exitPlanAction('act-exit'), {
      planReviewActive: { reviewId: 'r1', provider: 'custom', model: 'minimax-m4', label: 'autocode/minimax-m4', agentId: 'agent-r1' },
    })
    await flushPromises()
    expect(running.wrapper.get('[data-testid="exit-plan-approval"]').text()).toContain('autocode/minimax-m4')
    running.wrapper.unmount()

    // The list the ask-review verdict opens.
    const dock = mountDock(exitPlanAction('act-exit'), { planReviewModels: reviewers })
    await flushPromises()
    await dock.wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    const models = dock.wrapper.findAll('[data-testid="plan-review-model"]')
    expect(models.map((m) => m.text())).toEqual(['minimax/minimax-m4当前', 'autocode/minimax-m4', 'custom/bare-model'])
    dock.wrapper.unmount()
  })

  // plan 283: handing the plan to another model is a verdict of its own, and
  // "review it again" continues the reviewer the user already asked. Both rows
  // appear only when the engine says they can, and the picker's caption says
  // which of the two lists is open.
  it('offers the hand-off and the re-review only when the gate allows them', async () => {
    const plain = mountDock(exitPlanAction(), {}, undefined, {})
    await flushPromises()
    expect(plain.wrapper.find('[data-testid="exit-plan-hand-off"]').exists()).toBe(false)
    expect(plain.wrapper.find('[data-testid="exit-plan-review-again"]').exists()).toBe(false)
    plain.wrapper.unmount()

    const allowed = mountDock(exitPlanAction(), {
      handOffAvailable: true,
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
      ],
      previousPlanReview: {
        reviewId: 'plan-review:1',
        agentId: 'agent-r1',
        model: { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
      },
    })
    await flushPromises()
    const acts = allowed.wrapper.findAll('.gate-acts .gate-btn').map((b) => b.text())
    expect(acts).toEqual([
      '批准并清空上下文（已用 72%）',
      '批准',
      '交给其他模型执行',
      '请其他模型评审',
      '请 zhipuai/glm-5.3 再评审',
      '继续规划',
    ])
    allowed.wrapper.unmount()
  })

  it('hands the plan to the row the user picks', async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    const { wrapper } = mountDock(exitPlanAction(), {
      handOffAvailable: true,
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-hand-off"]').trigger('click')
    await nextTick()
    expect(wrapper.get('.xp-pick .cap').text()).toBe('交给哪个模型执行？')
    expect(wrapper.find('.xp-pick .hint').exists()).toBe(false)
    const rows = wrapper.findAll('[data-testid="exit-plan-hand-off-model"]')
    expect(rows).toHaveLength(2)
    await rows[1].trigger('click')
    await flushPromises()
    expect(approve).toHaveBeenCalledWith('act-exit', {
      handOffModel: { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
    })
    wrapper.unmount()
  })

  // plan 289: Esc folds the picker away instead of re-entering
  // toggleModelPicker with the default 'review', which would quietly turn a
  // hand-off into a review. The "no request went out" assertion is what pins
  // the purpose down — seeing .xp-pick disappear is not enough.
  it('Esc closes the hand-off picker without turning it into a review', async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    // This file has no restoreAllMocks between cases: clear the shared spies'
    // history so "no request went out" is about this case alone.
    approve.mockClear()
    review.mockClear()
    const { wrapper, store } = mountDock(exitPlanAction(), {
      handOffAvailable: true,
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
      ],
    })
    await flushPromises()

    await wrapper.get('[data-testid="exit-plan-hand-off"]').trigger('click')
    await nextTick()
    expect(wrapper.get('.xp-pick .cap').text()).toBe('交给哪个模型执行？')
    expect(wrapper.findAll('[data-testid="exit-plan-hand-off-model"]')).toHaveLength(2)

    await wrapper.get('[data-testid="exit-plan-approval"]').trigger('keydown', { key: 'Escape' })
    await nextTick()
    expect(wrapper.findAll('.xp-pick')).toHaveLength(0)
    expect(store.modelPicking.value['act-exit']).toBe(false)

    // Before the user picks again: neither a review nor an approval was sent.
    expect(review).not.toHaveBeenCalled()
    expect(approve).not.toHaveBeenCalled()

    // Re-opening the same list still hands off, and the row reaches
    // actionsApprove — Esc changed neither the purpose nor the verdict.
    await wrapper.get('[data-testid="exit-plan-hand-off"]').trigger('click')
    await nextTick()
    expect(wrapper.get('.xp-pick .cap').text()).toBe('交给哪个模型执行？')
    const rows = wrapper.findAll('[data-testid="exit-plan-hand-off-model"]')
    expect(rows).toHaveLength(2)
    await rows[1].trigger('click')
    await flushPromises()
    expect(approve).toHaveBeenCalledWith('act-exit', {
      handOffModel: { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
    })
    expect(review).not.toHaveBeenCalled()
    wrapper.unmount()

    // Symmetry: closeModelPicker is purpose-agnostic, so Esc also closes the
    // reviewer's list opened with 'review'.
    const reviewDock = mountDock(exitPlanAction(), {
      planReviewModels: [
        { provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { provider: 'zhipuai', model: 'glm-5.3-flash' },
      ],
    })
    await flushPromises()
    await reviewDock.wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    expect(reviewDock.wrapper.findAll('[data-testid="plan-review-model"]')).toHaveLength(2)
    await reviewDock.wrapper.get('[data-testid="exit-plan-approval"]').trigger('keydown', { key: 'Escape' })
    await nextTick()
    expect(reviewDock.wrapper.findAll('.xp-pick')).toHaveLength(0)
    expect(reviewDock.store.modelPicking.value['act-exit']).toBe(false)
    reviewDock.wrapper.unmount()
  })

  it('re-reviews through the previous reviewer without opening the list', async () => {
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    const { wrapper } = mountDock(exitPlanAction(), {
      previousPlanReview: {
        reviewId: 'plan-review:1',
        agentId: 'agent-r1',
        model: { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
      },
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-review-again"]').trigger('click')
    await flushPromises()
    expect(review).toHaveBeenCalledWith('act-exit', { again: true })
    expect(wrapper.find('.xp-pick').exists()).toBe(false)
    wrapper.unmount()
  })

  // plan 153 A9: an office conversation answers its plan in the office's own
  // four words. "Running it" is the plain approval, "revising it" is the same
  // keep-planning refusal coding uses (words required), and "keep the plan
  // only" grants the approval with plan_only — the plan becomes this turn's
  // deliverable and the work does not start.
  it('answers an office plan with its own four verdicts', async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    const { wrapper } = mountDock(exitPlanAction(), {}, undefined, { sessionType: 'office' })
    await flushPromises()

    expect(wrapper.get('.gate-ask .q').text()).toBe('计划写好了，怎么处理？')
    expect(wrapper.get('[data-testid="office-plan-execute"]').text()).toBe('按计划执行')
    expect(wrapper.get('[data-testid="office-plan-revise"]').text()).toBe('修改计划')
    expect(wrapper.get('[data-testid="office-plan-keep-only"]').text()).toBe('只要计划，先不执行')
    // No clear-context verdict and no coding wording: the office dock is its
    // own four, not the coding four with new labels.
    expect(wrapper.find('[data-testid="exit-plan-approve-clear"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="exit-plan-approve"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="exit-plan-keep-planning"]').exists()).toBe(false)

    await wrapper.get('[data-testid="office-plan-keep-only"]').trigger('click')
    await flushPromises()
    expect(approve).toHaveBeenCalledWith('act-exit', { planOnly: true })
    wrapper.unmount()
  })

  it('revises an office plan through the required words, and runs it plainly', async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    const deny = vi.spyOn(forebrainApi, 'actionsDeny').mockResolvedValue({} as never)
    const { wrapper } = mountDock(exitPlanAction(), {}, undefined, { sessionType: 'office' })
    await flushPromises()

    await wrapper.get('[data-testid="office-plan-revise"]').trigger('click')
    await nextTick()
    const send = wrapper.get('[data-testid="exit-plan-send-feedback"]')
    expect(send.attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="exit-plan-feedback-input"]').setValue('分工那一节加上存货监盘')
    await wrapper.get('[data-testid="exit-plan-send-feedback"]').trigger('click')
    await flushPromises()
    expect(deny).toHaveBeenCalledWith('act-exit', { reason: '分工那一节加上存货监盘' })

    // "Run the plan" is the approval without either coding extra.
    await wrapper.get('[data-testid="office-plan-execute"]').trigger('click')
    await flushPromises()
    expect(approve).toHaveBeenCalledWith('act-exit', {})
    wrapper.unmount()
  })

  // plan 310: a row that offers thinking levels opens a second screen before
  // anything is sent; the question names that row and the list is the effort
  // chip's — fixed order, nothing marked as the row's own setting.
  it("offers the picked row's effort levels before it submits", async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    approve.mockClear()
    review.mockClear()
    const { wrapper } = mountDock(exitPlanAction(), {
      handOffAvailable: true,
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        {
          id: 'row-b', provider: 'zhipuai', model: 'glm-5.3',
          efforts: ['none', 'low', 'medium', 'high'], defaultEffort: 'low',
        },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-hand-off"]').trigger('click')
    await nextTick()
    const models = wrapper.findAll('[data-testid="exit-plan-hand-off-model"]')
    expect(models).toHaveLength(2)
    await models[1].trigger('click')
    await nextTick()

    // Nothing went out: the row that offers levels asks which one first.
    expect(approve).not.toHaveBeenCalled()
    expect(review).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="exit-plan-effort-question"]').text()).toBe('zhipuai/glm-5.3 用哪档思考强度？')
    const options = wrapper.findAll('[data-testid="exit-plan-effort-option"]')
    expect(options.map((row) => row.get('.elabel').text())).toEqual(['关闭', '低', '中', '高'])
    // The label is the whole row: no wire id beside it and no setting mark.
    expect(wrapper.findAll('.ev')).toHaveLength(0)
    expect(wrapper.findAll('.etag')).toHaveLength(0)
    wrapper.unmount()
  })

  it('opens on the nearest-to-medium level and shows no setting mark', async () => {
    const { wrapper } = mountDock(exitPlanAction(), {
      handOffAvailable: true,
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        {
          id: 'row-b', provider: 'zhipuai', model: 'glm-5.3',
          efforts: ['low', 'medium', 'high'], defaultEffort: 'medium',
        },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-hand-off"]').trigger('click')
    await nextTick()
    await wrapper.findAll('[data-testid="exit-plan-hand-off-model"]')[1].trigger('click')
    await nextTick()

    const on = wrapper.get('[data-testid="exit-plan-effort-option"].is-on')
    expect(on.get('.elabel').text()).toBe('中')
    expect(on.find('.echk').exists()).toBe(true)
    // Nothing tells the reader the model row configures this level.
    expect(wrapper.findAll('.etag')).toHaveLength(0)
    wrapper.unmount()
  })

  it('opens on the nearest-to-medium level when none is configured', async () => {
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    review.mockClear()
    const { wrapper } = mountDock(exitPlanAction(), {
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'high'] },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    await wrapper.findAll('[data-testid="plan-review-model"]')[1].trigger('click')
    await nextTick()

    const options = wrapper.findAll('[data-testid="exit-plan-effort-option"]')
    expect(options.map((row) => row.get('.elabel').text())).toEqual(['低', '高'])
    expect(options[1].classes()).toContain('is-on')
    expect(wrapper.findAll('.etag')).toHaveLength(0)

    await options[1].trigger('click')
    await flushPromises()
    // The level the screen opened on is the one it sends.
    expect(review).toHaveBeenCalledWith('act-exit', {
      provider: 'zhipuai', model: 'glm-5.3', modelId: 'row-b', effort: 'high',
    })
    wrapper.unmount()
  })

  it('skips the effort step for a row with no levels', async () => {
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    review.mockClear()
    const { wrapper } = mountDock(exitPlanAction(), {
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    await wrapper.findAll('[data-testid="plan-review-model"]')[1].trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="exit-plan-effort-option"]').exists()).toBe(false)
    expect(review).toHaveBeenCalledWith('act-exit', {
      provider: 'zhipuai', model: 'glm-5.3', modelId: 'row-b',
    })
    wrapper.unmount()
  })

  it('Esc from the effort list returns to the models without a request', async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    approve.mockClear()
    review.mockClear()
    const { wrapper, store } = mountDock(exitPlanAction(), {
      handOffAvailable: true,
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'high'], defaultEffort: 'high' },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-hand-off"]').trigger('click')
    await nextTick()
    await wrapper.findAll('[data-testid="exit-plan-hand-off-model"]')[1].trigger('click')
    await nextTick()
    expect(wrapper.findAll('[data-testid="exit-plan-effort-option"]')).toHaveLength(2)

    // One Esc: back to the model list, still a hand-off, nothing sent.
    await wrapper.get('[data-testid="exit-plan-approval"]').trigger('keydown', { key: 'Escape' })
    await nextTick()
    expect(wrapper.findAll('[data-testid="exit-plan-effort-option"]')).toHaveLength(0)
    expect(wrapper.get('.xp-pick .cap').text()).toBe('交给哪个模型执行？')
    expect(store.modelPickPurpose.value['act-exit']).toBe('handoff')
    expect(approve).not.toHaveBeenCalled()
    expect(review).not.toHaveBeenCalled()

    // A second Esc folds the picker away; the hand-off purpose survives, so
    // re-opening and picking still hands off (plan 289).
    await wrapper.get('[data-testid="exit-plan-approval"]').trigger('keydown', { key: 'Escape' })
    await nextTick()
    expect(wrapper.findAll('.xp-pick')).toHaveLength(0)
    expect(approve).not.toHaveBeenCalled()
    expect(review).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('hands the plan over with the effort the user picked', async () => {
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    approve.mockClear()
    const { wrapper } = mountDock(exitPlanAction(), {
      handOffAvailable: true,
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'medium', 'high'], defaultEffort: 'low' },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-hand-off"]').trigger('click')
    await nextTick()
    await wrapper.findAll('[data-testid="exit-plan-hand-off-model"]')[1].trigger('click')
    await nextTick()
    await wrapper.findAll('[data-testid="exit-plan-effort-option"]')[2].trigger('click')
    await flushPromises()
    expect(approve).toHaveBeenCalledWith('act-exit', {
      handOffModel: { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', effort: 'high' },
    })
    wrapper.unmount()
  })

  it('asks for a review with the effort the user picked', async () => {
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    review.mockClear()
    const { wrapper } = mountDock(exitPlanAction(), {
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'medium', 'high'], defaultEffort: 'medium' },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    await wrapper.findAll('[data-testid="plan-review-model"]')[1].trigger('click')
    await nextTick()
    // Confirming the screen's own default sends that level, not the empty one.
    await wrapper.findAll('[data-testid="exit-plan-effort-option"]')[1].trigger('click')
    await flushPromises()
    expect(review).toHaveBeenCalledWith('act-exit', {
      provider: 'zhipuai', model: 'glm-5.3', modelId: 'row-b', effort: 'medium',
    })
    wrapper.unmount()
  })

  // The reviewer the install configured is the row the picker opens on, and
  // Enter takes it — the terminal's cursor and Enter, on the card (plan 320).
  // The level screen is one more Enter, on the level that screen opened on.
  it('opens on the configured reviewer and takes it on Enter', async () => {
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    review.mockClear()
    const { wrapper } = mountDock(exitPlanAction(), {
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', preferred: true },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    // The mark is the configured reviewer's alone: the list still draws every
    // row, and the one in force keeps just its own chip.
    const rows = wrapper.findAll('[data-testid="plan-review-model"]')
    expect(rows.map((row) => row.classes('is-on'))).toEqual([false, true])
    expect(review).not.toHaveBeenCalled()

    await wrapper.get('.xp-pick').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(review).toHaveBeenCalledWith('act-exit', {
      provider: 'zhipuai', model: 'glm-5.3', modelId: 'row-b',
    })
    wrapper.unmount()

    // A row that offers levels: Enter opens the second screen, and the second
    // Enter sends the level it opened on.
    const leveled = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    leveled.mockClear()
    const second = mountDock(exitPlanAction(), {
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', preferred: true,
          efforts: ['low', 'high'], defaultEffort: 'high' },
      ],
    })
    await flushPromises()
    await second.wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    await second.wrapper.get('.xp-pick').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(second.wrapper.get('[data-testid="exit-plan-effort-question"]').text())
      .toContain('zhipuai/glm-5.3')
    expect(leveled).not.toHaveBeenCalled()
    await second.wrapper.get('.xp-pick').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(leveled).toHaveBeenCalledWith('act-exit', {
      provider: 'zhipuai', model: 'glm-5.3', modelId: 'row-b', effort: 'high',
    })
    second.wrapper.unmount()
  })

  // Nothing marked leaves the click path alone: Enter submits nothing, the way
  // it never did (plan 320).
  it('takes nothing on Enter when no reviewer is configured', async () => {
    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    review.mockClear()
    const { wrapper } = mountDock(exitPlanAction(), {
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3' },
      ],
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('[data-testid="plan-review-model"]').map((row) => row.classes('is-on')))
      .toEqual([false, false])
    await wrapper.get('.xp-pick').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(review).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('does not send effort when the review is asked again', async () => {

    const review = vi.spyOn(forebrainApi, 'actionPlanReview').mockResolvedValue(true)
    review.mockClear()
    const { wrapper } = mountDock(exitPlanAction(), {
      previousPlanReview: {
        reviewId: 'plan-review:1',
        agentId: 'agent-r1',
        model: { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'high'], defaultEffort: 'high' },
      },
    })
    await flushPromises()
    await wrapper.get('[data-testid="exit-plan-review-again"]').trigger('click')
    await flushPromises()
    expect(review).toHaveBeenCalledWith('act-exit', { again: true })
    wrapper.unmount()
  })

  // The level names are i18n's, not the template's: the Chinese prototype is a
  // prototype, and an English reader must see English (owner 2026-11-15).
  it('names the levels in the interface language', async () => {
    setLocale('en')
    try {
      const { wrapper } = mountDock(exitPlanAction(), {
        planReviewModels: [
          { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
          { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'high'], defaultEffort: 'high' },
        ],
      })
      await flushPromises()
      await wrapper.get('[data-testid="exit-plan-ask-review"]').trigger('click')
      await nextTick()
      await wrapper.findAll('[data-testid="plan-review-model"]')[1].trigger('click')
      await nextTick()

      expect(wrapper.get('[data-testid="exit-plan-effort-question"]').text())
        .toBe('Which reasoning effort should zhipuai/glm-5.3 use?')
      const options = wrapper.findAll('[data-testid="exit-plan-effort-option"]')
      // The English label is the wire value the request carries (owner 2026-12-02).
      expect(options.map((row) => row.get('.elabel').text())).toEqual(['low', 'high'])
      expect(wrapper.findAll('.etag')).toHaveLength(0)
      expect(wrapper.get('[data-testid="exit-plan-effort-back"]').text()).toContain('Back to models')
      wrapper.unmount()
    } finally {
      setLocale('zh')
    }
  })

  // The picker is opened by a click whose button unmounts, so focus falls to
  // the body; the dock reads Esc through a bubbling keydown on its own panel,
  // where focus has to be for the key to arrive. The container therefore takes
  // the keyboard on both screens (AskTabs' card root does the same).
  it('keeps the picker focused so its own Esc is reachable on both screens', async () => {
    const { wrapper } = mountDock(exitPlanAction(), {
      handOffAvailable: true,
      planReviewModels: [
        { id: 'row-a', provider: 'deepseek', model: 'deepseek-v4-flash', current: true },
        { id: 'row-b', provider: 'zhipuai', model: 'glm-5.3', efforts: ['low', 'high'], defaultEffort: 'high' },
      ],
    })
    await flushPromises()
    expect(document.activeElement).toBe(document.body)

    await wrapper.get('[data-testid="exit-plan-hand-off"]').trigger('click')
    await flushPromises()
    const pick = wrapper.get('.xp-pick')
    expect(document.activeElement).toBe(pick.element)

    // The model -> effort step repaints the same container: the click that
    // moved to the level screen unmounted the row it was made on, and focus is
    // back inside the panel so a second Esc still arrives.
    await wrapper.findAll('[data-testid="exit-plan-hand-off-model"]')[1].trigger('click')
    await flushPromises()
    // The row configures a level, so its list is the two it offers (nothing
    // else to duplicate it).
    expect(wrapper.findAll('[data-testid="exit-plan-effort-option"]')).toHaveLength(2)
    expect(document.activeElement).toBe(wrapper.get('.xp-pick').element)

    // …and answering it hands the plan over, unchanged by the focus handling.
    await wrapper.get('[data-testid="exit-plan-effort-back"]').trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('.xp-pick').element)
    wrapper.unmount()
  })

  // plan 382: a plan resubmitted after a review delivered itself carries that
  // review's conclusion line, because the review stayed keyed to the approval
  // the delivery closed. The line sits between the plan and the question, under
  // the model that wrote it.
  it('shows the latest review verdict a re-submitted plan answers', async () => {
    const { wrapper } = mountDock(exitPlanAction(), {
      latestReviewVerdict: {
        provider: 'openai',
        model: 'gpt-5.1',
        line: '**Verdict: approve with changes** — one test needs its expected output pinned.',
      },
    })
    await flushPromises()

    const verdict = wrapper.get('[data-testid="exit-plan-review-verdict"]')
    expect(verdict.get('.cap').text()).toBe('openai/gpt-5.1 的评审结论')
    await vi.waitFor(() => {
      expect(verdict.text()).toContain('Verdict: approve with changes')
      expect(verdict.text()).toContain('one test needs its expected output pinned')
    })
    wrapper.unmount()
  })

  it('shows no verdict line when the conversation has no review', async () => {
    const { wrapper } = mountDock(exitPlanAction())
    await flushPromises()
    expect(wrapper.find('[data-testid="exit-plan-review-verdict"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('leaves a coding plan on the four verdicts it always had', async () => {
    const { wrapper } = mountDock(exitPlanAction(), {}, undefined, { sessionType: 'coding' })
    await flushPromises()

    expect(wrapper.get('.gate-ask .q').text()).toBe('要开始执行吗？')
    expect(wrapper.get('[data-testid="exit-plan-approve-clear"]').text()).toBe('批准并清空上下文（已用 72%）')
    expect(wrapper.get('[data-testid="exit-plan-approve"]').text()).toBe('批准')
    expect(wrapper.get('[data-testid="exit-plan-keep-planning"]').text()).toBe('继续规划')
    expect(wrapper.find('[data-testid="office-plan-execute"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="office-plan-keep-only"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
