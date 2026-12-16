<template>
  <div class="flex flex-col gap-4" data-testid="processes-panel">
    <div class="flex flex-wrap items-center gap-2">
      <Input
        v-model="q"
        type="search"
        :placeholder="t('processes.searchPlaceholder')"
        class="forebrain-field h-[34px] w-auto"
        style="max-width: 280px"
        data-testid="processes-search"
      />
      <Button
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-auto gap-1.5 text-xs"
        :disabled="loading"
        data-testid="processes-refresh"
        @click="refresh()"
      >
        <RotateCw class="size-3.5" aria-hidden="true" />{{ t('common.refresh') }}
      </Button>
      <span class="flex-1" />
      <span class="text-xs text-[var(--forebrain-muted-text)]" data-testid="processes-count">
        {{ t('processes.count', { n: runningCount }) }}
      </span>
    </div>

    <!-- A failed read keeps the rows already on screen: a blip must not empty
         the panel. A failed stop reports here without dropping the row. -->
    <p
      v-if="error"
      class="rounded-lg border border-[var(--forebrain-danger)] bg-[var(--forebrain-bg-alt)] px-4 py-3 text-sm text-[var(--forebrain-danger)]"
      role="alert"
      data-testid="processes-error"
    >
      {{ error }}
    </p>
    <p
      v-if="actionError"
      class="rounded-lg border border-[var(--forebrain-danger)] bg-[var(--forebrain-bg-alt)] px-4 py-3 text-sm text-[var(--forebrain-danger)]"
      role="alert"
      data-testid="processes-action-error"
    >
      {{ actionError }}
    </p>

    <div
      v-if="loading && !rows.length"
      class="py-10 text-center text-sm text-[var(--forebrain-muted-text)]"
      data-testid="processes-loading"
    >
      {{ t('common.loading') }}
    </div>
    <div
      v-else-if="!visibleRows.length"
      class="rounded-lg border border-dashed border-[var(--forebrain-divider)] px-4 py-8 text-center text-sm text-[var(--forebrain-muted-text)]"
      data-testid="processes-empty"
    >
      {{ q.trim() ? t('processes.noMatch') : t('processes.empty') }}
    </div>
    <div v-else class="overflow-x-auto rounded-lg border border-[var(--forebrain-divider)]">
      <table class="w-full text-left text-sm">
        <thead class="text-xs text-[var(--forebrain-muted-text)]">
          <tr class="border-b border-[var(--forebrain-divider)]">
            <th class="px-3 py-2 font-medium">{{ t('processes.colCommand') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('processes.colSession') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('processes.colPid') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('processes.colStarted') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('processes.colLog') }}</th>
            <th class="px-3 py-2 text-right font-medium">{{ t('processes.colActions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="row in visibleRows"
            :key="row.id"
            class="border-b border-[var(--forebrain-divider)] last:border-b-0"
            :data-testid="`process-row-${row.id}`"
          >
            <td class="px-3 py-2 font-mono text-[13px] break-all">{{ row.command }}</td>
            <td class="px-3 py-2 text-xs">{{ row.session || '—' }}</td>
            <td class="px-3 py-2 font-mono text-xs">{{ row.pid }}</td>
            <td class="px-3 py-2 text-xs">{{ startedText(row.startedMs) }}</td>
            <td class="px-3 py-2 text-xs">{{ formatBytes(row.logBytes) }}</td>
            <td class="px-3 py-2 text-right">
              <span class="inline-flex items-center gap-1.5">
                <span
                  v-if="stopping[row.id]"
                  class="text-xs text-[var(--forebrain-muted-text)]"
                  :data-testid="`process-stopping-${row.id}`"
                >
                  {{ t('processes.stopping') }}
                </span>
                <RowActions>
                  <RowAction
                    :icon="ScrollText"
                    :label="t('processes.viewLog')"
                    :name="row.command"
                    :data-testid="`process-log-${row.id}`"
                    @click="openLog(row)"
                  />
                  <RowAction
                    :icon="Square"
                    :label="t('processes.stop')"
                    :name="row.command"
                    tone="danger"
                    :disabled="stopping[row.id] || busyStop === row.id"
                    :data-testid="`process-stop-${row.id}`"
                    @click="askStop(row)"
                  />
                </RowActions>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <p class="text-xs text-[var(--forebrain-muted-text)]" data-testid="processes-scope-note">
      {{ t('processes.scopeNote') }}
    </p>

    <ConfirmDialog
      :open="stopTarget !== null"
      :title="t('processes.stopTitle')"
      :message="stopMessage"
      :confirm-label="t('processes.stopConfirm')"
      danger
      @confirm="confirmStop"
      @cancel="stopTarget = null"
    />

    <ForebrainDrawer :open="logTarget !== null" :title="logTitle" :width="720" @close="closeLog">
      <div v-if="logTarget" class="flex flex-col gap-3">
        <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-xs">
          <dt class="text-[var(--forebrain-muted-text)]">{{ t('processes.logCommand') }}</dt>
          <dd class="font-mono break-all">{{ logTarget.command }}</dd>
          <dt class="text-[var(--forebrain-muted-text)]">{{ t('processes.logSession') }}</dt>
          <dd>{{ logTarget.session || '—' }}</dd>
          <dt class="text-[var(--forebrain-muted-text)]">{{ t('processes.logState') }}</dt>
          <dd data-testid="process-log-state">
            {{ log ? (log.running ? t('processes.logRunning') : t('processes.logExited')) : '—' }}
          </dd>
          <dt class="text-[var(--forebrain-muted-text)]">{{ t('processes.logSize') }}</dt>
          <dd>{{ formatBytes(log?.bytes ?? logTarget.logBytes) }}</dd>
          <dt class="text-[var(--forebrain-muted-text)]">{{ t('processes.colLog') }}</dt>
          <dd class="font-mono break-all">{{ logTarget.log }}</dd>
        </dl>

        <div class="flex items-center gap-2">
          <Button
            type="button"
            class="forebrain-btn forebrain-btn-ghost h-auto gap-1.5 text-xs"
            :disabled="logLoading"
            data-testid="process-log-refresh"
            @click="loadLog()"
          >
            <RotateCw class="size-3.5" aria-hidden="true" />{{ t('processes.refreshLog') }}
          </Button>
        </div>

        <p
          v-if="logError"
          class="rounded-lg border border-[var(--forebrain-danger)] bg-[var(--forebrain-bg-alt)] px-4 py-3 text-sm text-[var(--forebrain-danger)]"
          role="alert"
          data-testid="process-log-error"
        >
          {{ logError }}
        </p>
        <p
          v-if="log?.truncated"
          class="text-xs text-[var(--forebrain-muted-text)]"
          data-testid="process-log-truncated"
        >
          {{ t('processes.logTruncated', { lines: log.lines, log: log.log }) }}
        </p>
        <div v-if="logLoading && !log" class="text-sm text-[var(--forebrain-muted-text)]">
          {{ t('common.loading') }}
        </div>
        <pre
          v-else-if="log"
          class="max-h-[60vh] overflow-auto rounded-lg border border-[var(--forebrain-divider)] bg-[var(--forebrain-bg-alt)] p-3 font-mono text-xs whitespace-pre-wrap"
          data-testid="process-log-tail"
        >{{ log.tail || t('processes.logEmpty') }}</pre>
      </div>
    </ForebrainDrawer>
  </div>
</template>

<script setup lang="ts">
/**
 * The processes panel (plan 520), shared by the web page and the VS Code
 * webview: what is running in THIS Forebrain Harness process — the base runner
 * and the pooled project runners, across conversations, subagents included.
 * Another harness process or gateway replica is not reached, and the scope
 * note says so.
 *
 * Only running processes are listed. A stop asks first and the row leaves the
 * list only when the engine's answer says running:false; a 409 (still running
 * after the bounded stop) marks the row stopping; any other failure keeps the
 * row and reports the error. While the page is hidden the poll stops and the
 * next visible moment refreshes at once; a request in flight is never joined
 * by another, and a failed refresh keeps the rows already on screen.
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { RotateCw, ScrollText, Square } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Input } from '@repo/shadcn-vue/components/ui/input'

import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import ForebrainDrawer from '@/components/common/ForebrainDrawer.vue'
import RowAction from '@/components/common/RowAction.vue'
import RowActions from '@/components/common/RowActions.vue'
import { forebrainApi, getErrorMessage, type ProcessLogRecord, type ProcessRecord } from '@/lib/api'
import { formatBytes } from '@/lib/logs'
import { useI18n } from '@/locales'

/** How often the running list is re-read while the page is visible. */
const POLL_INTERVAL_MS = 3000
/** The log detail asks for the engine's default tail (bounded to 2000 lines). */
const LOG_TAIL_LINES = 200

const { t } = useI18n()

const rows = ref<ProcessRecord[]>([])
const loading = ref(false)
const error = ref('')
const actionError = ref('')
const q = ref('')
/** Rows the engine has not confirmed stopped (a 409 or a running:true answer):
 *  they stay listed, marked stopping, until a refresh drops them. */
const stopping = ref<Record<number, boolean>>({})
/** The row whose stop request is in flight right now. */
const busyStop = ref<number | null>(null)

const stopTarget = ref<ProcessRecord | null>(null)

const logTarget = ref<ProcessRecord | null>(null)
const log = ref<ProcessLogRecord | null>(null)
const logLoading = ref(false)
const logError = ref('')

/** How many of the listed rows are running: the count names what is running,
 *  not what the search leaves on screen. */
const runningCount = computed(() => rows.value.filter((row) => row.running === true).length)

const visibleRows = computed(() => {
  const needle = q.value.trim().toLowerCase()
  return rows.value
    .filter((row) => row.running === true)
    .filter((row) => {
      if (!needle) return true
      return (
        row.command.toLowerCase().includes(needle) ||
        (row.session ?? '').toLowerCase().includes(needle)
      )
    })
    .sort((a, b) => a.startedMs - b.startedMs || a.id - b.id)
})

const stopMessage = computed(() =>
  t('processes.stopMessage', { command: stopTarget.value?.command ?? '' }),
)

const logTitle = computed(() =>
  logTarget.value ? t('processes.logTitle', { id: logTarget.value.id }) : '',
)

function startedText(ms: number): string {
  return Number.isFinite(ms) && ms > 0 ? new Date(ms).toLocaleString() : '—'
}

let timer: ReturnType<typeof setInterval> | null = null
let inFlight = false
let disposed = false

/** Read the running list once. Never overlaps; a failure keeps the rows. */
async function refresh(): Promise<void> {
  if (inFlight || disposed) return
  inFlight = true
  loading.value = true
  try {
    const list = await forebrainApi.processesList()
    if (disposed) return
    rows.value = Array.isArray(list) ? list : []
    error.value = ''
    // A stopping row that has left the list is done: forget its mark.
    const present = new Set(rows.value.map((row) => row.id))
    const next: Record<number, boolean> = {}
    for (const [id, mark] of Object.entries(stopping.value)) {
      if (mark && present.has(Number(id))) next[Number(id)] = true
    }
    stopping.value = next
  } catch (cause) {
    if (disposed) return
    // A failed read keeps what is already on screen: a blip must not empty
    // the panel.
    error.value = getErrorMessage(cause)
  } finally {
    inFlight = false
    if (!disposed) loading.value = false
  }
}

function startPolling(): void {
  if (timer !== null || disposed) return
  timer = setInterval(() => {
    if (!document.hidden) void refresh()
  }, POLL_INTERVAL_MS)
}

function stopPolling(): void {
  if (timer !== null) {
    clearInterval(timer)
    timer = null
  }
}

function handleVisibility(): void {
  if (document.hidden) {
    stopPolling()
    return
  }
  void refresh()
  startPolling()
}

function askStop(row: ProcessRecord): void {
  actionError.value = ''
  stopTarget.value = row
}

function statusOf(cause: unknown): number | undefined {
  const err = cause as { status?: number; response?: { status?: number } } | null
  return err?.response?.status ?? err?.status
}

/** Confirm the stop: the engine's answer decides whether the row may go. */
async function confirmStop(): Promise<void> {
  const target = stopTarget.value
  stopTarget.value = null
  if (!target || disposed) return
  actionError.value = ''
  busyStop.value = target.id
  try {
    const answer = await forebrainApi.processStop(target.id)
    if (disposed) return
    if (answer && answer.running === false) {
      rows.value = rows.value.filter((row) => row.id !== target.id)
      const next = { ...stopping.value }
      delete next[target.id]
      stopping.value = next
    } else {
      // The engine did not confirm the stop: keep the row, marked stopping.
      stopping.value = { ...stopping.value, [target.id]: true }
    }
  } catch (cause) {
    if (disposed) return
    if (statusOf(cause) === 409) {
      // Still running after the bounded stop: keep the row, marked stopping.
      stopping.value = { ...stopping.value, [target.id]: true }
    } else {
      actionError.value = getErrorMessage(cause)
    }
  } finally {
    if (!disposed && busyStop.value === target.id) busyStop.value = null
  }
}

async function openLog(row: ProcessRecord): Promise<void> {
  logTarget.value = row
  log.value = null
  logError.value = ''
  await loadLog()
}

async function loadLog(): Promise<void> {
  const target = logTarget.value
  if (!target || disposed) return
  logLoading.value = true
  logError.value = ''
  try {
    const view = await forebrainApi.processLog(target.id, LOG_TAIL_LINES)
    if (disposed || logTarget.value?.id !== target.id) return
    log.value = view
  } catch (cause) {
    if (disposed) return
    logError.value = getErrorMessage(cause)
  } finally {
    if (!disposed) logLoading.value = false
  }
}

function closeLog(): void {
  logTarget.value = null
  log.value = null
  logError.value = ''
}

onMounted(() => {
  document.addEventListener('visibilitychange', handleVisibility)
  void refresh()
  if (!document.hidden) startPolling()
})

onBeforeUnmount(() => {
  disposed = true
  stopPolling()
  document.removeEventListener('visibilitychange', handleVisibility)
})
</script>
