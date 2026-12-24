<template>
  <div class="bench-card chg-card">
    <div class="bench-card-head">
      <span class="bench-card-title"><FileDiff class="size-3.5" aria-hidden="true" />{{ t('chat.changesTitle') }}</span>
      <span class="bench-sub">{{ t('chat.changesCount', { count: files.length }) }}</span>
    </div>

    <p v-if="!sessionId" class="bench-hint">{{ t('chat.changesEmpty') }}</p>
    <p v-else-if="loading" class="bench-hint">{{ t('common.loading') }}</p>
    <p v-else-if="error" class="bench-hint bench-hint--error">{{ error }}</p>
    <template v-else-if="files.length">
      <div v-for="file in files" :key="file.path" class="chg-row" :data-path="file.path">
        <span class="chg-path font-mono" :title="file.path">{{ shownPath(file.path) }}</span>
        <div class="chg-meta">
          <span v-if="file.created" class="chg-badge">{{ t('chat.changesNew') }}</span>
          <span v-else class="chg-stats font-mono">+{{ file.added }} −{{ file.removed }}</span>
          <div class="chg-acts">
            <Button
              v-if="!file.created"
              type="button"
              class="forebrain-btn h-auto text-xs"
              :data-testid="`chg-diff-${file.path}`"
              @click="openDiff(file.path)"
            >
              {{ t('chat.changesDiff') }}
            </Button>
            <Button
              type="button"
              class="forebrain-btn h-auto text-xs"
              :data-testid="`chg-edit-${file.path}`"
              @click="openEdit(file.path)"
            >
              {{ t('chat.changesEdit') }}
            </Button>
            <Button
              type="button"
              class="forebrain-btn h-auto text-xs"
              :data-testid="`chg-revert-${file.path}`"
              @click="askRevert(file)"
            >
              {{ t('chat.changesRevert') }}
            </Button>
          </div>
        </div>
      </div>
      <div v-if="gaps.length" data-testid="changes-gaps">
        <div class="cap">{{ t('chat.changesGapsTitle', { n: gaps.length }) }}</div>
        <ul class="chg-gaps-list">
          <li v-for="g in gaps" :key="g.path" class="font-mono">{{ g.path }}</li>
        </ul>
      </div>
      <p class="bench-hint">{{ t('chat.changesFootnote') }}</p>
    </template>
    <p v-else class="bench-hint">{{ t('chat.changesEmpty') }}</p>
  </div>

  <!-- Compare: the conversation's unified diff for one file, in the one
       diff style every surface draws (plan 137); the modal's own body
       scrolls, so the panel is not bounded a second time. -->
  <ForebrainModal :open="diffOpen" size="xl" :title="diffTitle" @close="diffOpen = false">
    <p v-if="diffLoading" class="bench-hint">{{ t('common.loading') }}</p>
    <p v-else-if="diffError" class="bench-hint bench-hint--error">{{ diffError }}</p>
    <DiffBlock v-else :rows="diffRows" :max-height="null" class="chg-diff-block" />
  </ForebrainModal>

  <!-- Edit: the shared file editor. -->
  <FileEditDialog :open="editOpen" :scope="scope" :path="editPath" @close="editOpen = false" @saved="onEdited" />

  <!-- Revert: a destructive confirmation. -->
  <ConfirmDialog
    :open="revertTarget !== null"
    :title="revertTitle"
    :message="revertError ? revertMessage + '\n' + revertError : revertMessage"
    :confirm-label="t('chat.changesRevertAction')"
    danger
    @confirm="confirmRevert"
    @cancel="closeRevert"
  />
</template>

<script setup lang="ts">
/**
 * The workbench's changed-files tab: the files this conversation changed with
 * a file tool, each offering compare, edit and revert. Its data is plan 033's
 * rewind ledger — the same one "rewind to here" reads — and a revert restores
 * the file before the conversation first wrote it, dropping it from the list.
 */
import { computed, ref, toRef, watch } from 'vue'
import { FileDiff } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'

import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import ForebrainModal from '@/components/common/ForebrainModal.vue'
import DiffBlock from '@/components/chat/DiffBlock.vue'
import FileEditDialog from '@/components/workbench/FileEditDialog.vue'
import { useWorkspaceTree } from '@/composables/useWorkspaceTree'
import { getErrorMessage, forebrainApi, type RewindChangedFile, type SavepointGap, type WorkspaceScope } from '@/lib/api'
import { displayPathOf } from '@/lib/artifacts'
import { parseUnifiedDiff } from '@/lib/unifiedDiff'
import { useI18n } from '@/locales'

const props = withDefaults(defineProps<{ scope: WorkspaceScope; streaming?: boolean; rootPath?: string }>(), {
  streaming: false,
  rootPath: '',
})
const { t } = useI18n()
const { refresh: refreshTree } = useWorkspaceTree(toRef(props, 'scope'))

const sessionId = computed(() => String(props.scope.sessionId ?? '').trim())
const files = ref<RewindChangedFile[]>([])
const gaps = ref<SavepointGap[]>([])
const loading = ref(false)
const error = ref('')
const revertError = ref('')

const diffOpen = ref(false)
const diffPath = ref('')
const diffText = ref('')
const diffLoading = ref(false)
const diffError = ref('')

const editOpen = ref(false)
const editPath = ref('')

const revertTarget = ref<RewindChangedFile | null>(null)

const diffTitle = computed(() => t('chat.changesDiffTitle', { path: diffPath.value }))
const diffRows = computed(() => (diffText.value ? parseUnifiedDiff(diffText.value) : []))

const revertTitle = computed(() => {
  const file = revertTarget.value
  return file ? t('chat.changesRevertTitle', { name: basename(file.path) }) : ''
})
const revertMessage = computed(() => {
  const file = revertTarget.value
  if (!file) return ''
  const body = file.created ? t('chat.changesRevertNewBody') : t('chat.changesRevertBody')
  return `${file.path}\n${body}`
})

function basename(path: string): string {
  const slash = path.lastIndexOf('/')
  return slash >= 0 ? path.slice(slash + 1) : path
}

/** Project-relative display path when the file sits under the project root;
 *  the full path stays on the row's title and data-path. */
function shownPath(p: string): string {
  return displayPathOf({ path: p }, props.rootPath)
}

let generation = 0
async function load() {
  const sid = sessionId.value
  if (!sid) {
    files.value = []
    gaps.value = []
    return
  }
  const gen = ++generation
  loading.value = true
  error.value = ''
  try {
    const res = await forebrainApi.sessionFileChanges(sid)
    if (gen === generation) {
      files.value = res.files
      gaps.value = res.gaps
    }
  } catch (cause) {
    if (gen === generation) {
      files.value = []
      gaps.value = []
      error.value = getErrorMessage(cause)
    }
  } finally {
    if (gen === generation) loading.value = false
  }
}

async function openDiff(path: string) {
  const sid = sessionId.value
  if (!sid) return
  diffPath.value = path
  diffText.value = ''
  diffError.value = ''
  diffOpen.value = true
  diffLoading.value = true
  try {
    const res = await forebrainApi.sessionFileChangeDiff(sid, path)
    diffText.value = res.diff
  } catch (cause) {
    diffError.value = getErrorMessage(cause)
  } finally {
    diffLoading.value = false
  }
}

function openEdit(path: string) {
  editPath.value = path
  editOpen.value = true
}

function askRevert(file: RewindChangedFile) {
  revertError.value = ''
  revertTarget.value = file
}

function closeRevert() {
  revertTarget.value = null
  revertError.value = ''
}

async function confirmRevert() {
  const file = revertTarget.value
  const sid = sessionId.value
  if (!file || !sid) return
  try {
    await forebrainApi.sessionFileChangeRevert(sid, file.path)
    revertError.value = ''
    revertTarget.value = null
    await load()
    await refreshTree()
  } catch (cause) {
    // The dialog stays open with the error inline, so a failed revert can be
    // retried instead of silently vanishing from the list.
    revertError.value = getErrorMessage(cause)
  }
}

async function onEdited() {
  editOpen.value = false
  await load()
  await refreshTree()
}

watch(sessionId, () => void load(), { immediate: true })
// A turn's writes land while the workbench is open: reload when streaming
// ends, the moment the new ledger rows are readable.
watch(
  () => props.streaming,
  (now, prev) => {
    if (prev && !now) void load()
  },
)
</script>

<style scoped>
.bench-card {
  display: grid;
  gap: 8px;
  padding: 12px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 10px;
  background: var(--forebrain-surface);
}
.bench-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.bench-card-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 600;
  color: var(--forebrain-text);
}
.bench-sub {
  font-size: 11.5px;
  color: var(--forebrain-muted-text);
}
.chg-row {
  display: grid;
  gap: 4px;
  padding: 8px 0;
  border-top: 1px solid var(--forebrain-divider);
}
.chg-row:first-of-type {
  border-top: 0;
}
.chg-path {
  font-size: 12.5px;
  color: var(--forebrain-text);
  overflow-wrap: anywhere;
}
.chg-meta {
  display: flex;
  align-items: center;
  gap: 6px;
}
.chg-stats {
  font-size: 11.5px;
  color: var(--forebrain-muted-text);
  font-variant-numeric: tabular-nums;
}
.chg-badge {
  font-size: 11px;
  font-weight: 500;
  padding: 1px 8px;
  border-radius: 999px;
  color: var(--forebrain-warning);
  background: var(--forebrain-warning-soft);
  border: 1px solid var(--forebrain-warning-soft);
}
.chg-acts {
  display: flex;
  gap: 4px;
  margin-left: auto;
}
.chg-diff-block {
  border-radius: 6px;
}
.bench-hint {
  font-size: 12px;
  color: var(--forebrain-muted-text);
  margin: 0;
}
.bench-hint--error {
  color: var(--forebrain-danger);
}
</style>
