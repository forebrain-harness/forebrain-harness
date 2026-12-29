<template>
  <div v-if="loading && !rows.length" class="py-10 text-center text-sm text-[var(--forebrain-muted-text)]">{{ t('common.loading') }}</div>
  <div v-else-if="!rows.length" class="rounded-lg border border-dashed border-[var(--forebrain-divider)] px-4 py-8 text-center text-sm text-[var(--forebrain-muted-text)]">
    {{ t('memories.emptyFiles') }}
  </div>
  <template v-else>
    <DataTable
      :columns="columns"
      :rows="rows"
      :row-key="(row) => row.path"
      :row-attrs="(row) => ({ 'data-memory-file': row.path })"
      :sorting="{ key: sort, order }"
      @update:sorting="sortBy($event.key, $event.order)"
    >
      <template #header-select>
        <Checkbox
          :model-value="allSelected"
          :aria-label="t('memories.selectAll')"
          data-testid="memories-select-all"
          @update:model-value="(checked) => toggleAll(checked === true)"
        />
      </template>
      <template #cell-select="{ row }">
        <Checkbox
          :model-value="selected.has(row.path)"
          :aria-label="t('memories.selectFile', { path: row.path })"
          @update:model-value="(checked) => toggleSelect(row.path, checked === true)"
        />
      </template>
      <template #cell-path="{ row }">
        <div class="flex min-w-0 items-center gap-1.5">
          <span class="forebrain-cell-1 font-mono" v-tip:top.trunc="row.path">{{ row.path }}</span>
          <BadgeComponent v-if="row.core" variant="gray" class="shrink-0" v-tip:top="t('memories.coreFileHint')">
            {{ t('memories.coreBadge') }}
          </BadgeComponent>
        </div>
      </template>
      <template #cell-preview="{ row }">
        <span class="forebrain-cell-1" v-tip:top.trunc="previewOf(row)">{{ previewOf(row) }}</span>
      </template>
      <template #cell-created="{ row }">{{ formatDateTime(row.createdAt) }}</template>
      <template #cell-updated="{ row }">{{ formatDateTime(row.updatedAt) }}</template>
      <template #cell-actions="{ row }">
        <RowActions>
          <RowAction
            :icon="Pencil"
            :label="t('common.edit')"
            :name="row.path"
            :data-testid="`memories-edit-${row.path}`"
            @click="openEditor(row)"
          />
          <RowAction
            v-if="!row.core"
            :icon="Trash2"
            :label="t('common.delete')"
            :name="row.path"
            tone="danger"
            :data-testid="`memories-delete-${row.path}`"
            @click="deleteOne(row)"
          />
          <RowActionSlot v-else />
        </RowActions>
      </template>
    </DataTable>

    <!-- Editor -->
    <ForebrainModal :open="editing !== null" size="xl" @close="closeEditor">
      <template #title>
        <span class="font-mono">{{ editing?.path }}</span>
      </template>
      <div data-testid="memories-editor">
        <p class="mb-2 text-[11px] text-[var(--forebrain-muted-text)]">{{ t('memories.updatedAtLabel', { time: formatDateTime(editing?.updatedAt ?? 0) }) }}</p>
        <p v-if="editing?.core" class="mb-2 text-[12px] text-[var(--forebrain-muted-text)]">{{ t('memories.coreFileHint') }}</p>
        <FileEditor
          v-if="!loadingEditor"
          :key="editorKey"
          :path="editing?.path ?? ''"
          height="440px"
          v-model="draft"
          @dirty="dirty = $event"
        />
        <div v-else class="min-h-[240px] rounded-lg border border-[var(--forebrain-divider)] bg-[var(--forebrain-code-bg)] p-3 text-[12px] text-[var(--forebrain-muted-text)]">
          {{ t('common.loading') }}
        </div>
        <p v-if="editorError" class="mt-2 text-[12px] text-[var(--forebrain-danger)]">{{ editorError }}</p>
        <div class="mt-3 flex items-center gap-2 border-t border-[var(--forebrain-divider)] pt-3">
          <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs text-[var(--forebrain-danger)]" :disabled="saving" data-testid="memories-editor-delete" @click="deleteFromEditor">
            {{ editing?.core ? t('memories.emptyContent') : t('memories.deleteFile') }}
          </Button>
          <span class="flex-1" />
          <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs" :disabled="saving" @click="closeEditor">{{ t('common.cancel') }}</Button>
          <Button type="button" class="forebrain-btn forebrain-btn-primary h-auto text-xs" :disabled="saving || !dirty" data-testid="memories-editor-save" @click="saveEditor">
            {{ saving ? t('common.loading') : t('common.save') }}
          </Button>
        </div>
      </div>
    </ForebrainModal>
  </template>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, ref, watch } from 'vue'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Checkbox } from '@repo/shadcn-vue/components/ui/checkbox'
import { Pencil, Trash2 } from 'lucide-vue-next'
import BadgeComponent from '@/components/common/BadgeComponent.vue'
import DataTable, { type DataColumn } from '@/components/common/DataTable.vue'
import ForebrainModal from '@/components/common/ForebrainModal.vue'
import RowAction from '@/components/common/RowAction.vue'
import RowActions from '@/components/common/RowActions.vue'
import RowActionSlot from '@/components/common/RowActionSlot.vue'
import forebrainApi, { getErrorMessage, type MemoryFileRecord } from '@/lib/api'
import { formatDateTime } from '@/lib/time'
import { useI18n } from '@/locales'

const FileEditor = defineAsyncComponent(() => import('@/components/editor/FileEditor.vue'))

/**
 * The memory file table both memory surfaces share: the primary agent's page
 * (scope=global) and the project space tab (scope=project). It draws one page
 * of rows and nothing else — the search box, the bulk buttons and the pager
 * belong to the page, because the two surfaces word and place them their own
 * way.
 *
 * Core files are editable but never deletable (the row keeps its hole so the
 * icons line up), and the row's 删除 acts at once: clearing a core file's
 * content and deleting a file both leave a version behind, so the page is told
 * to reload rather than the row being dropped from a list this table does not
 * own.
 */
const props = defineProps<{
  scope: 'global' | 'project'
  projectId?: string
  /** The rows of the page this table draws. */
  rows: MemoryFileRecord[]
  loading: boolean
  /** The column the server ordered by, and that column's direction. */
  sort: string
  order: 'asc' | 'desc'
  /** The paths ticked for a bulk delete; the page owns the set. */
  selected: Set<string>
}>()

const emit = defineEmits<{
  sort: [key: string, order: 'asc' | 'desc']
  'update:selected': [selected: Set<string>]
  /** After an edit or a delete the list the page holds is one row out of date. */
  reload: []
  /** What the write just did, for the page's one notice line. */
  notice: [text: string]
  error: [text: string]
}>()

const { t } = useI18n()

const saving = ref(false)
const editing = ref<MemoryFileRecord | null>(null)
const draft = ref('')
// The editor stays read-only until the file's current bytes arrive: editing
// into a stale draft would silently save the old content over the user's.
const loadingEditor = ref(false)
const editorError = ref('')
// True once the open file differs from the bytes it was loaded with; saving is
// refused otherwise, so an untouched file is never rewritten.
const dirty = ref(false)
// Remounting the editor re-baselines it for each newly opened file.
const editorKey = ref(0)

const allSelected = computed(() => props.rows.length > 0 && props.rows.every((file) => props.selected.has(file.path)))

/**
 * The table's columns, at the design's widths: the content line takes the room
 * the others leave. Created and updated sort, because the memory listing is one
 * of the three endpoints that read `sort` — the newest first on the first click.
 */
const columns: DataColumn[] = [
  { id: 'select', header: '', size: 40, minSize: 40 },
  { id: 'path', header: t('memories.colFile'), size: 300 },
  { id: 'preview', header: t('memories.colContent'), cellClass: 'text-[var(--forebrain-text-2)]' },
  {
    id: 'created',
    header: t('memories.colCreated'),
    size: 150,
    enableSorting: true,
    sortDescFirst: true,
    cellClass: 'forebrain-num font-mono text-[var(--forebrain-text-2)]',
  },
  {
    id: 'updated',
    header: t('memories.colUpdated'),
    size: 150,
    enableSorting: true,
    sortDescFirst: true,
    cellClass: 'forebrain-num font-mono text-[var(--forebrain-text-2)]',
  },
  { id: 'actions', header: t('memories.colActions'), size: 88, headerClass: 'text-center', cellClass: 'text-right' },
]

/**
 * The grey 内容 line: the listing answers each file's first non-empty line
 * beside its name and times (plan 073), so the table never asks for a body of
 * its own.
 */
function previewOf(file: MemoryFileRecord): string {
  return file.preview?.trim() || '—'
}

function sortBy(key: string, order: 'asc' | 'desc'): void {
  emit('sort', key, order)
}

function toggleSelect(path: string, checked: boolean): void {
  const next = new Set(props.selected)
  if (checked) {
    next.add(path)
  } else {
    next.delete(path)
  }
  emit('update:selected', next)
}

function toggleAll(checked: boolean): void {
  emit('update:selected', checked ? new Set(props.rows.map((file) => file.path)) : new Set<string>())
}

// Which open is the live one: a read that answers after another file was
// opened, after a close, or after a scope switch belongs to nobody and is
// dropped instead of landing in this editor's draft.
let openSeq = 0

/** True while an answer still belongs to the file the editor has open. */
function editorAnswerIsLive(seq: number, scope: 'global' | 'project', projectId: string | undefined, path: string): boolean {
  return seq === openSeq && props.scope === scope && props.projectId === projectId && editing.value?.path === path
}

// Another scope or another project is another set of files: the open file and
// any read still in flight for the old one go with it, so a draft is never
// saved under a scope it was not read from.
watch([() => props.scope, () => props.projectId], () => {
  openSeq += 1
  if (saving.value) return
  editing.value = null
})

async function openEditor(file: MemoryFileRecord) {
  if (saving.value) return
  const seq = ++openSeq
  const { scope, projectId } = props
  const path = file.path
  editing.value = file
  draft.value = ''
  editorError.value = ''
  dirty.value = false
  loadingEditor.value = true
  try {
    const data = await forebrainApi.memoryFileRead(scope, path, projectId)
    if (!editorAnswerIsLive(seq, scope, projectId, path)) return
    draft.value = data.content
  } catch (e: unknown) {
    if (!editorAnswerIsLive(seq, scope, projectId, path)) return
    editorError.value = getErrorMessage(e)
  } finally {
    if (editorAnswerIsLive(seq, scope, projectId, path)) {
      loadingEditor.value = false
      editorKey.value += 1
    }
  }
}

/** The modal's own close paths (X, Esc, a mask press): a save or delete in
 *  flight keeps the panel up; a finished save or delete drops its own editor
 *  by assigning editing directly. */
function closeEditor() {
  if (saving.value) return
  editing.value = null
}

async function saveEditor() {
  const file = editing.value
  if (!file) return
  const { scope, projectId } = props
  saving.value = true
  editorError.value = ''
  try {
    await forebrainApi.memoryFileWrite(scope, file.path, draft.value, projectId)
    emit('notice', t('memories.savedFile', { path: file.path }))
    // The saving guard refuses the modal's own close; this finished save drops its own editor.
    editing.value = null
    emit('reload')
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}

async function deleteFromEditor() {
  const file = editing.value
  if (!file) return
  saving.value = true
  editorError.value = ''
  try {
    if (file.core) {
      // A core file can be cleared but never removed.
      await forebrainApi.memoryFileWrite(props.scope, file.path, '', props.projectId)
      emit('notice', t('memories.emptiedFile', { path: file.path }))
    } else {
      const res = await forebrainApi.memoryFilesDelete(props.scope, [file.path], props.projectId)
      const refused = res.results.filter((row) => !row.ok)
      emit(
        'notice',
        refused.length
          ? refused.map((row) => `${row.path}: ${row.error ?? ''}`).join('; ')
          : t('memories.deletedFile', { path: file.path }),
      )
    }
    // The saving guard refuses the modal's own close; this finished delete drops its own editor.
    editing.value = null
    emit('reload')
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}

async function deleteOne(file: MemoryFileRecord) {
  try {
    const res = await forebrainApi.memoryFilesDelete(props.scope, [file.path], props.projectId)
    const refused = res.results.filter((row) => !row.ok)
    emit(
      'notice',
      refused.length
        ? refused.map((row) => `${row.path}: ${row.error ?? ''}`).join('; ')
        : t('memories.deletedFile', { path: file.path }),
    )
    emit('reload')
  } catch (e: unknown) {
    emit('error', getErrorMessage(e))
  }
}
</script>
