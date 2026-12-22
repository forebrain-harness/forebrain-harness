<template>
  <!-- The execution plan a turn is working through (plan 563): the web page's
       own plan/task markup, moved off the message body onto the activity line
       unchanged in behaviour. -->
  <div class="space-y-2" data-testid="execution-plan-card" :data-plan-block="blockId">
    <div class="flex items-center gap-2 text-sm font-medium text-[var(--forebrain-text)]">
      <CheckCircle class="size-4 text-[var(--forebrain-brand-1)]" />
      {{ t('chat.progress') }}
    </div>
    <div class="text-sm text-muted-foreground mb-2">{{ t('chat.taskPlan') }}</div>
    <Plan :default-open="true">
      <PlanHeader>
        <div>
          <PlanTitle>{{ t('chat.executionPlan') }}</PlanTitle>
          <p class="text-sm text-muted-foreground mt-1">{{ plan.plan.question }}</p>
        </div>
        <PlanTrigger />
      </PlanHeader>
      <PlanContent>
        <div class="space-y-2">
          <Task v-for="s in plan.plan.steps" :key="s.stepId" :default-open="s.stepId === '1'">
            <TaskTrigger :title="`${s.stepId}. ${s.description}`" />
            <TaskContent>
              <template v-if="Array.isArray(s.parameters?.query) && s.parameters.query.length">
                <TaskItem
                  v-for="(q, qi) in s.parameters.query"
                  :key="`qp-${qi}`"
                  :class="qi < s.parameters.query.length - 1 ? 'line-through text-muted-foreground' : undefined"
                >
                  {{ q }}
                </TaskItem>
              </template>
              <TaskItem v-else>{{ s.description }}</TaskItem>
              <TaskItem v-if="(s.estimatedTime ?? 0) > 0">{{ t('chat.estimate') }}: {{ s.estimatedTime }}s</TaskItem>
            </TaskContent>
          </Task>
        </div>
      </PlanContent>
    </Plan>
  </div>
</template>

<script setup lang="ts">
/** One execution plan block of a conversation turn (plan 563): the same plan
 *  and task cards the message body drew, now on the turn's activity line. */
import { CheckCircle } from 'lucide-vue-next'
import { Plan, PlanContent, PlanHeader, PlanTitle, PlanTrigger } from '@repo/elements/plan'
import { Task, TaskContent, TaskItem, TaskTrigger } from '@repo/elements/task'
import type { PlanBlock } from '@/composables/useChatStream'
import { useI18n } from '@/locales'

defineProps<{
  plan: PlanBlock
  /** The old `data-plan-block` identifier the page wrote per plan block. */
  blockId?: string
}>()

const { t } = useI18n()
</script>
