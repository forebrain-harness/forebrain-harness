<template>
  <!-- The memory library, drawn the way VS Code's settings editor draws a page
       (plan 588): a search box and the scope tabs in the head, the page's own
       actions under them, then one row per file. The library is all this page
       manages — no session recall state — and the scopes never mix: a project
       with no memory scope of its own says so and shows the global one. -->
  <div class="fhs" data-testid="memories-settings-page">
    <div class="page">
      <div class="wide-head">
        <div class="search">
          <Search class="ic" aria-hidden="true" />
          <input
            v-model="q"
            type="search"
            :placeholder="t('memories.searchPlaceholder')"
            :aria-label="t('memories.searchPlaceholder')"
            data-testid="memories-search"
          />
          <button v-if="q" type="button" class="clr" :aria-label="t('common.cancel')" data-testid="memories-clear-search" @click="q = ''">
            <X class="ic" aria-hidden="true" />
          </button>
        </div>
        <div class="scopetabs" role="tablist">
          <button
            v-if="hasProjectScope"
            type="button"
            role="tab"
            class="scopetab"
            :aria-selected="scope === 'project'"
            data-testid="memories-scope-project"
            @click="pickScope('project')"
          >
            {{ t('memories.scopeProject') }}
          </button>
          <button
            type="button"
            role="tab"
            class="scopetab"
            :aria-selected="scope === 'global'"
            data-testid="memories-scope-global"
            @click="pickScope('global')"
          >
            {{ t('memories.scopeGlobal') }}
          </button>
        </div>
      </div>

      <div class="page-actions">
        <button type="button" class="btn btn-primary" :disabled="creating" data-testid="memories-new-note" @click="newNoteOpen = true">
          <Plus class="ic" aria-hidden="true" />{{ t('memories.newNote') }}
        </button>
        <span class="grow" />
        <button type="button" class="btn btn-danger-text" data-testid="memories-reset-all" @click="resetOpen = true">
          {{ t('memories.resetAll') }}
        </button>
      </div>

      <div class="wide-body">
        <!-- A project without its own memory scope shares none: the global one
             is what this page lists, and the row above says so. -->
        <p v-if="!hasProjectScope" class="fhint" data-testid="memories-no-project-scope">{{ t('memories.noProjectScope') }}</p>
        <p v-if="notice" class="fhint" data-testid="memories-notice">{{ notice }}</p>
        <p v-if="pageError" class="ferr" data-testid="memories-page-error">{{ pageError }}</p>

        <div class="group">
          <span class="gname">{{ t('memories.filesGroup') }}</span>
          <span class="gcount">{{ countText }}</span>
        </div>

        <div v-if="loading && !rows.length" class="state" data-testid="memories-loading">
          <span class="spin" aria-hidden="true" />{{ t('memories.readingFiles') }}
        </div>
        <div v-else-if="error" class="state" data-testid="memories-error">
          <div class="lead">{{ error }}</div>
          <div class="acts">
            <button type="button" class="btn" data-testid="memories-retry" @click="refresh">{{ t('models.retry') }}</button>
          </div>
        </div>
        <div v-else-if="!rows.length" class="state" data-testid="memories-empty">
          <div class="lead">{{ t('memories.emptyFiles') }}</div>
        </div>
        <template v-else>
          <div v-for="row in rows" :key="row.path" class="mrow" data-testid="memories-row" :data-memory-file="row.path">
            <button type="button" class="mrow-main" :data-testid="`memories-open-${row.path}`" @click="openFile(row)">
              <span class="mrow-t">
                <span class="mrow-addr">{{ row.path }}</span>
                <span v-if="row.core" class="tag tag-plain" data-testid="memories-core-tag">{{ t('memories.coreBadge') }}</span>
              </span>
              <span v-if="row.preview" class="mrow-sub">{{ row.preview }}</span>
              <span class="mrow-meta">
                <span class="mrow-sub">{{ t('memories.updatedAtLabel', { time: formatDateTime(row.updatedAt) }) }}</span>
                <span class="mrow-sub">{{ sizeLabel(row.sizeBytes) }}</span>
              </span>
            </button>
            <button
              type="button"
              class="mrow-more"
              :aria-label="t('memories.openFile', { path: row.path })"
              :title="t('memories.openFile', { path: row.path })"
              :data-testid="`memories-eye-${row.path}`"
              @click="openFile(row)"
            >
              <Eye class="ic" aria-hidden="true" />
            </button>
          </div>
          <!-- A real library outgrows one page of fifty: the rest is one
               explicit ask away, and the count above already says how much. -->
          <div v-if="loading" class="state" data-testid="memories-loading-more">
            <span class="spin" aria-hidden="true" />{{ t('models.loadingMore') }}
          </div>
          <div v-else-if="hasMore" class="state">
            <button type="button" class="btn" data-testid="memories-load-more" @click="loadMore">{{ t('memories.loadMore') }}</button>
          </div>
        </template>
      </div>

      <!-- The viewer/editor: one file's text, savable only once it differs
           from what was read. A core file clears, a note deletes; nothing
           here offers to remove a core file. -->
      <ForebrainModal :open="editing !== null" size="xl" @close="closeEditor">
        <template #title>
          <span class="fhs inline"><span class="mono">{{ editing?.path }}</span></span>
        </template>
        <div class="fhs inline" data-testid="memories-editor">
          <p v-if="editing?.core" class="fhint">{{ t('memories.coreFileHint') }}</p>
          <p v-if="editorError" class="ferr" data-testid="memories-editor-error">{{ editorError }}</p>
          <div class="field">
            <span class="flabel">{{ editing?.path }}</span>
            <textarea
              v-model="draft"
              class="input"
              rows="16"
              :disabled="loadingEditor"
              data-testid="memories-editor-text"
              aria-label="Markdown"
            />
          </div>
        </div>
        <template #footer>
          <div class="fhs inline fh-dialog-acts">
            <button
              v-if="editing?.core"
              type="button"
              class="btn btn-danger"
              :disabled="saving"
              data-testid="memories-editor-clear"
              @click="clearCore"
            >
              {{ t('memories.emptyContent') }}
            </button>
            <button v-else type="button" class="btn btn-danger" :disabled="saving" data-testid="memories-editor-delete" @click="deleteNote">
              {{ t('memories.deleteFile') }}
            </button>
            <span class="grow" />
            <button type="button" class="btn" data-testid="memories-editor-cancel" @click="closeEditor">{{ t('common.cancel') }}</button>
            <button
              type="button"
              class="btn btn-primary"
              :disabled="saving || !dirty"
              data-testid="memories-editor-save"
              @click="saveEditor"
            >
              {{ saving ? t('common.loading') : t('common.save') }}
            </button>
          </div>
        </template>
      </ForebrainModal>

      <!-- The New note dialog: a title and the text; the path is the page's
           rule (the library's note directory, a UTC stamp and a slug), and a
           core file is never a thing this creates. -->
      <ForebrainModal :open="newNoteOpen" size="md" :title="t('memories.newNoteTitle')" @close="closeNewNote">
        <div class="fhs inline" data-testid="memories-new-note-dialog">
          <p v-if="pageError" class="ferr">{{ pageError }}</p>
          <div class="field">
            <label class="flabel" for="memories-new-note-title">{{ t('memories.newNoteTitleField') }}</label>
            <input id="memories-new-note-title" v-model="noteTitle" class="input" type="text" data-testid="new-note-title" />
          </div>
          <div class="field">
            <label class="flabel" for="memories-new-note-content">{{ t('memories.newNoteContentField') }}</label>
            <textarea id="memories-new-note-content" v-model="noteContent" class="input" rows="10" data-testid="new-note-content" />
          </div>
        </div>
        <template #footer>
          <div class="fhs inline fh-dialog-acts">
            <button type="button" class="btn" data-testid="new-note-cancel" @click="closeNewNote">{{ t('common.cancel') }}</button>
            <button
              type="button"
              class="btn btn-primary"
              :disabled="creating || !noteTitle.trim()"
              data-testid="new-note-create"
              @click="createNote"
            >
              {{ creating ? t('common.loading') : t('memories.newNoteCreate') }}
            </button>
          </div>
        </template>
      </ForebrainModal>

      <!-- The reset asks, and names the one scope it will clear: the tab on
           screen. The answer to 「取消」 holds the focus first, so Enter where
           the hands already are does not destroy a library. -->
      <ForebrainModal :open="resetOpen" size="sm" :title="t('memories.resetAllTitle')" @close="resetOpen = false">
        <div class="fhs inline" data-testid="memories-reset-dialog">
          <p>{{ scope === 'project' ? t('memories.resetProjectHint') : t('memories.resetGlobalHint') }}</p>
          <p v-if="resetError" class="ferr" data-testid="memories-reset-error">{{ resetError }}</p>
        </div>
        <template #footer>
          <div class="fhs inline fh-dialog-acts">
            <button ref="resetCancelRef" type="button" class="btn" data-testid="memories-reset-cancel" @click="resetOpen = false">
              {{ t('common.cancel') }}
            </button>
            <button type="button" class="btn btn-danger" :disabled="resetting" data-testid="memories-reset-confirm" @click="resetScope">
              {{ t('memories.resetAllConfirm') }}
            </button>
          </div>
        </template>
      </ForebrainModal>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The memory library as a settings page (plan 588): the same endpoints the
 * web's memory pages read, in the editor tab's own language — `.fhs` rows, a
 * search the server answers, fifty rows a page. The scopes never mix: the
 * project tab exists only for a project with a memory scope of its own, and
 * the reset names the one scope it is about to clear.
 */
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { Eye, Plus, Search, X } from 'lucide-vue-next'

import ForebrainModal from '@/components/common/ForebrainModal.vue'
import { useServerList } from '@/composables/useServerList'
import { nextFreeNotePath } from '@/lib/memoryNotePath'
import { formatDateTime } from '@/lib/time'
import { forebrainApi, getErrorMessage, type MemoryFileRecord } from '@/lib/api'
import { t } from '@/locales'

import './settings.css'

const props = withDefaults(
  defineProps<{
    /** The project whose memory the project tab manages; empty is no project. */
    projectId?: string
    /** Whether that project has a memory scope of its own. */
    hasProjectScope?: boolean
  }>(),
  { projectId: '', hasProjectScope: false },
)

/** The scope on screen; a project without its own scope never leaves global. */
const scope = ref<'project' | 'global'>(props.hasProjectScope ? 'project' : 'global')

const projectIdOf = computed(() => (scope.value === 'project' ? props.projectId : undefined))

/** A scope and the project it names, as one comparable value: the library on
 *  screen. Two scopes never share it, and neither do two projects. */
function libraryKey(scope: 'project' | 'global', projectId?: string): string {
  return scope === 'project' ? `project|${projectId ?? ''}` : 'global'
}

const scopeContext = computed(() => libraryKey(scope.value, props.projectId))

const { rows, total, page, q, loading, error, reload, hasMore, filters } = useServerList<MemoryFileRecord>(
  (query) => forebrainApi.memoryFilesPage(query),
  {
    // The gateway caps a page at fifty; a real library pages past it.
    pageSize: 50,
    append: true,
    sort: 'updated',
    order: 'desc',
    filters: props.hasProjectScope ? { scope: 'project', projectId: props.projectId } : { scope: 'global' },
  },
)

/** What the box says is what the count line reports on: the rows the server
 *  sent for it, against the whole scope. */
const countText = computed(() =>
  q.value.trim()
    ? t('models.groupCountFiltered', { shown: rows.value.length, total: total.value })
    : t('models.groupCount', { n: total.value }),
)

/** The server-list filters that name the library on screen. */
function scopeFilters(): Record<string, unknown> {
  return scope.value === 'project' ? { scope: 'project', projectId: props.projectId } : { scope: 'global' }
}

/** A tab picked by hand outranks the workspace's late answer: once a scope is
 *  chosen there, no arriving project target moves it. */
let userPickedScope = false

function pickScope(next: 'project' | 'global'): void {
  if (next === 'project' && !props.hasProjectScope) return
  userPickedScope = true
  if (next === scope.value) return
  scope.value = next
  filters.value = scopeFilters()
}

// The page can mount before the window's target resolves (the host loads the
// project list asynchronously and names the project later): follow the props
// that name the project instead of keeping the first read. Assigning the
// filters is what asks the server — the list's own watch reloads on it — so a
// change is one read, never two.
watch(
  () => [props.hasProjectScope, props.projectId] as const,
  ([hasProjectScope]) => {
    if (!hasProjectScope) scope.value = 'global'
    else if (!userPickedScope) scope.value = 'project'
    const next = scopeFilters()
    if (next.scope !== filters.value.scope || String(next.projectId ?? '') !== String(filters.value.projectId ?? '')) {
      filters.value = next
    }
  },
)

function refresh(): void {
  void reload()
}

function loadMore(): void {
  if (loading.value || !hasMore.value) return
  page.value += 1
}

const notice = ref('')
const pageError = ref('')

onMounted(() => {
  void reload()
})

function sizeLabel(bytes: number): string {
  if (bytes < 1024) return t('memories.sizeB', { n: bytes })
  return t('memories.sizeKb', { n: Math.round((bytes / 1024) * 10) / 10 })
}

// ---- the viewer/editor ----

const editing = ref<MemoryFileRecord | null>(null)
const draft = ref('')
/** The bytes the draft started from: saving is refused until they differ. */
const loaded = ref('')
const loadingEditor = ref(false)
const editorError = ref('')
const saving = ref(false)

/** The library and the file the open editor was read from: a save or a delete
 *  writes here, never to whatever library the page shows later. */
const openedContext = ref<{ scope: 'project' | 'global'; projectId?: string; path: string } | null>(null)
/** The newest read's number: an answer older than it is dropped instead of
 *  landing in whichever editor is open now. */
let openSeq = 0

const dirty = computed(() => editing.value !== null && !loadingEditor.value && draft.value !== loaded.value)

async function openFile(row: MemoryFileRecord): Promise<void> {
  if (saving.value) return
  const context = { scope: scope.value, projectId: projectIdOf.value, path: row.path }
  const seq = ++openSeq
  openedContext.value = context
  editing.value = row
  editorError.value = ''
  draft.value = ''
  loaded.value = ''
  loadingEditor.value = true
  try {
    const answer = await forebrainApi.memoryFileRead(context.scope, context.path, context.projectId)
    if (seq !== openSeq || editing.value?.path !== row.path) return
    draft.value = answer.content
    loaded.value = answer.content
  } catch (cause) {
    if (seq !== openSeq || editing.value?.path !== row.path) return
    editorError.value = getErrorMessage(cause)
  } finally {
    if (seq === openSeq) loadingEditor.value = false
  }
}

/** Put the editor away and drop any read still on its way. */
function resetEditor(): void {
  openSeq += 1
  editing.value = null
  openedContext.value = null
  draft.value = ''
  loaded.value = ''
  editorError.value = ''
  loadingEditor.value = false
}

function closeEditor(): void {
  if (saving.value) return
  resetEditor()
}

async function saveEditor(): Promise<void> {
  const context = openedContext.value
  if (!context || editing.value?.path !== context.path || !dirty.value || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFileWrite(context.scope, context.path, draft.value, context.projectId)
    resetEditor()
    notice.value = t('memories.savedFile', { path: context.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}

async function clearCore(): Promise<void> {
  const row = editing.value
  const context = openedContext.value
  if (!row || !row.core || !context || context.path !== row.path || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFileWrite(context.scope, context.path, '', context.projectId)
    resetEditor()
    notice.value = t('memories.emptiedFile', { path: context.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}

async function deleteNote(): Promise<void> {
  const row = editing.value
  const context = openedContext.value
  if (!row || row.core || !context || context.path !== row.path || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFilesDelete(context.scope, [context.path], context.projectId)
    resetEditor()
    notice.value = t('memories.deletedFile', { path: context.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}

// ---- the New note dialog ----

const newNoteOpen = ref(false)
const creating = ref(false)
const noteTitle = ref('')
const noteContent = ref('')

function closeNewNote(): void {
  if (creating.value) return
  newNoteOpen.value = false
  noteTitle.value = ''
  noteContent.value = ''
}

/** A 404 on the read names a free path; any other answer is no answer, and
 * the note fails loudly rather than landing on an unread file. */
async function pathTaken(path: string): Promise<boolean> {
  try {
    await forebrainApi.memoryFileRead(scope.value, path, projectIdOf.value)
    return true
  } catch (cause) {
    const status = (cause as { response?: { status?: number } }).response?.status
    if (status === 404) return false
    throw cause
  }
}

async function createNote(): Promise<void> {
  const title = noteTitle.value.trim()
  if (!title || creating.value) return
  creating.value = true
  pageError.value = ''
  try {
    const path = await nextFreeNotePath(title, new Date(), pathTaken)
    await forebrainApi.memoryFileWrite(scope.value, path, noteContent.value, projectIdOf.value)
    newNoteOpen.value = false
    noteTitle.value = ''
    noteContent.value = ''
    notice.value = t('memories.createdNote', { path })
    await reload()
  } catch (cause) {
    pageError.value = getErrorMessage(cause)
  } finally {
    creating.value = false
  }
}

// ---- the reset ----

const resetOpen = ref(false)
const resetting = ref(false)
/** A failed reset says so inside the dialog that asked, not on the page
 *  behind its mask. */
const resetError = ref('')
const resetCancelRef = ref<HTMLButtonElement | null>(null)

// The dialog's first stop is Cancel: Enter where the hands already are must
// not be the key that clears a scope.
watch(resetOpen, (open) => {
  resetError.value = ''
  if (!open) return
  void nextTick(() => resetCancelRef.value?.focus())
})

async function resetScope(): Promise<void> {
  if (resetting.value) return
  resetting.value = true
  resetError.value = ''
  pageError.value = ''
  try {
    if (scope.value === 'project') {
      await forebrainApi.resetMemories({ scope: 'project', projectId: props.projectId })
    } else {
      await forebrainApi.resetMemories({ scope: 'global' })
    }
    resetOpen.value = false
    notice.value = t('memories.resetDone')
    await reload()
  } catch (cause) {
    resetError.value = getErrorMessage(cause)
  } finally {
    resetting.value = false
  }
}

// A new library on screen leaves nothing of the last one behind: no notice
// from the old scope, no reset dialog naming it, and no editor that could
// still be saved into it.
watch(scopeContext, () => {
  notice.value = ''
  pageError.value = ''
  resetOpen.value = false
  const opened = openedContext.value
  if (opened && libraryKey(opened.scope, opened.projectId) !== scopeContext.value) closeEditor()
})
</script>
