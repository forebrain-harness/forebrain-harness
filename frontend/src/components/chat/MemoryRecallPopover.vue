<template>
  <!-- The read-only window onto this conversation's memory recall (plan 586):
       what entered the model's context, what the model said it used from that
       set, and where it used it. Nothing here writes: management lives in the
       full pages the footer links to. The panel is anchored inside the chip's
       own relative wrapper, so it opens directly above the chip. -->
  <aside
    :id="id"
    class="memrec"
    role="dialog"
    :aria-label="t('chat.memoryRecallTitle')"
    data-testid="memory-recall-popover"
    @keydown.left.prevent="stepCitation(-1)"
    @keydown.right.prevent="stepCitation(1)"
  >
    <div class="memrec-head" data-testid="memory-recall-head">
      <b class="memrec-title">{{ t('chat.memoryRecallTitle') }}</b>
      <button
        type="button"
        class="forebrain-icon-btn memrec-close"
        :aria-label="t('chat.memoryRecallClose')"
        :title="t('chat.memoryRecallClose')"
        data-testid="memory-recall-close"
        @click="emit('close')"
      >
        <X class="size-3.5" aria-hidden="true" />
      </button>
    </div>

    <!-- The reading, not a formula: how many of the recalled entries the model
         cited, and the share of the recalled set that is. -->
    <div class="memrec-meter" data-testid="memory-recall-meter">
      <div class="memrec-meter-top">
        <b data-testid="memory-recall-cited">{{ counts.cited }}</b>
        <span class="memrec-muted">{{ t('chat.memoryRecallCited') }}</span>
        <span class="memrec-muted">{{ t('chat.memoryRecallMeterRecalled', { recalled: counts.recalled }) }}</span>
        <span class="memrec-pct" data-testid="memory-recall-percent">{{
          t('chat.memoryRecallMeterPercent', { percent: counts.citedPercent })
        }}</span>
      </div>
      <div class="memrec-track" aria-hidden="true"><i :style="{ width: `${counts.citedPercent}%` }" /></div>
    </div>

    <div ref="bodyRef" class="memrec-body">
      <!-- One entry's own page: what it is, where the citation pointed, and
           every record that named it. -->
      <div v-if="active" class="memrec-doc" data-testid="memory-recall-detail">
        <button type="button" class="memrec-back" data-testid="memory-recall-back" @click="leaveEntry">
          <ChevronLeft class="size-3.5" aria-hidden="true" />{{ t('chat.memoryRecallBack') }}
        </button>
        <div class="memrec-path" data-testid="memory-recall-path">{{ active.path }}</div>
        <p class="memrec-meta" data-testid="memory-recall-meta">
          <span>{{ scopeLabel(active) }}</span>
          <span>{{ sourceLabel(active) }}</span>
          <span>{{ t('chat.memoryRecallTokens', { n: active.tokens }) }}</span>
          <span v-if="firstSeenClock(active)">{{ firstSeenClock(active) }}</span>
          <span>{{ agentLabel(active.firstSeen.agent, active.firstSeen.sessionId) }}</span>
        </p>

        <template v-if="activeCitations.length">
          <div class="memrec-src" data-testid="memory-recall-source">
            <div class="memrec-src-head">
              <span>{{ t('chat.memoryRecallSource') }}</span>
              <span v-if="sourceRange" class="memrec-src-range" data-testid="memory-recall-source-range">{{
                rangeLabel(sourceRange.start, sourceRange.end)
              }}</span>
            </div>
            <div v-if="sourceWindow" ref="srcLinesRef" class="memrec-src-lines">
              <div
                v-for="line in sourceWindow.lines"
                :key="line.number"
                class="memrec-src-line"
                :class="{ hit: line.hit }"
                data-testid="memory-recall-source-line"
                :data-line="line.number"
                :data-hit="line.hit ? 'true' : 'false'"
              >
                <span class="memrec-lnum">{{ line.number }}</span>
                <span class="memrec-ltext">{{ line.text }}</span>
              </div>
            </div>
            <div v-else class="memrec-src-empty" data-testid="memory-recall-no-location">{{
              t('chat.memoryRecallNoLocation')
            }}</div>
          </div>

          <div class="memrec-cites">
            <span class="memrec-quote-label">{{ citationsHeading }}</span>
            <button
              v-for="(record, index) in activeCitations"
              :key="`${record.at}-${record.sessionId}-${index}`"
              type="button"
              class="memrec-cite"
              :class="{ on: index === activeCitation }"
              :aria-pressed="index === activeCitation"
              data-testid="memory-recall-citation"
              @click="selectCitation(index)"
            >
              <p class="memrec-meta">
                <span v-if="hasRange(record)">{{ rangeLabel(record.lineStart, record.lineEnd) }}</span>
                <span v-if="clockOf(record.at)">{{ clockOf(record.at) }}</span>
                <span>{{ agentLabel(record.agent, record.sessionId) }}</span>
              </p>
              <q>{{ record.note }}</q>
            </button>
          </div>
        </template>

        <!-- An entry the model did not cite: what it held is shown, and the
             absence of a citation is left as what it is — not a verdict. -->
        <template v-else>
          <blockquote class="memrec-quote" data-testid="memory-recall-excerpt">
            <span class="memrec-quote-label">{{
              active.source === 'injected' ? t('chat.memoryRecallSnapshot') : t('chat.memoryRecallResult')
            }}</span>{{ excerptOf(active) }}
          </blockquote>
          <div class="memrec-notcited" data-testid="memory-recall-not-cited">{{ t('chat.memoryRecallNotCited') }}</div>
        </template>
      </div>

      <!-- The recalled set, grouped by how it arrived: the group heading says
           how, so a row never repeats it. -->
      <template v-else>
        <template v-for="group in groups" :key="group.key">
          <template v-if="group.entries.length">
            <div class="memrec-group" :data-testid="`memory-recall-group-${group.key}`">{{ t(group.label) }}</div>
            <button
              v-for="entry in group.entries"
              :key="entry.id"
              type="button"
              class="memrec-ent"
              data-testid="memory-recall-entry"
              :data-entry-id="entry.id"
              @click="openEntry(entry)"
            >
              <span class="memrec-tag">{{ scopeLabel(entry) }}</span>
              <span class="memrec-ent-copy">
                <span class="memrec-nm" data-testid="memory-recall-entry-path">{{ entry.path }}</span>
                <span v-if="kindLabel(entry)" class="memrec-ds">{{ kindLabel(entry) }}</span>
              </span>
              <span v-if="isCited(recall, entry)" class="memrec-mark" data-testid="memory-recall-entry-cited">{{
                t('chat.memoryRecallCited')
              }}</span>
            </button>
          </template>
        </template>
      </template>
    </div>

    <div class="memrec-foot" data-testid="memory-recall-footer">
      <span class="memrec-links">
        <button
          v-if="surface === 'vscode'"
          type="button"
          class="memrec-link"
          data-testid="memory-recall-manage"
          @click="emit('manage-memory')"
        >{{ t('chat.memoryRecallManage') }}</button>
        <template v-else>
          <button
            v-if="projectLink"
            type="button"
            class="memrec-link"
            data-testid="memory-recall-project"
            @click="emit('project-memory')"
          >{{ t('memories.scopeProject') }}</button>
          <button
            type="button"
            class="memrec-link"
            data-testid="memory-recall-global"
            @click="emit('global-memory')"
          >{{ t('memories.scopeGlobal') }}</button>
        </template>
      </span>
    </div>
  </aside>
</template>

<script setup lang="ts">
/**
 * The read-only memory-recall popover both chat surfaces mount (plan 586). It
 * draws the collector's own answer (pkg/memory/recall.go): the recalled set
 * grouped by how it arrived, which entries the model cited, and — for a cited
 * entry — the exact lines the citation names, highlighted inside the snapshot
 * the session was actually shown. A citation the collector could not place
 * has no highlight, and says so instead of inventing one.
 *
 * It holds no management action of any kind: the footer's links leave for the
 * pages that do that work (Web: the project and global memory pages; VS Code:
 * the settings tab's Memories page).
 */
import { computed, nextTick, ref, watch } from 'vue'
import { ChevronLeft, X } from 'lucide-vue-next'

import type { CitationRecord, MemoryRecall, RecalledEntry } from '@/lib/api'
import { citationSource, citationsOf, excerptOf, hasCitationRange, isCited, recallClock } from '@/lib/memoryRecall'
import { useI18n, type I18nKey } from '@/locales'

const props = withDefaults(defineProps<{
  id?: string
  recall: MemoryRecall
  /** Which surface's management links the footer carries. */
  surface?: 'web' | 'vscode'
  /** Web only: the conversation has a project, so its memory page can open. */
  projectLink?: boolean
}>(), {
  id: 'memory-recall-dialog',
  surface: 'web',
  projectLink: true,
})

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'project-memory'): void
  (e: 'global-memory'): void
  (e: 'manage-memory'): void
}>()

const { t } = useI18n()

const counts = computed(() => props.recall.counts)

/**
 * The two groups, each with the heading that already says how its entries
 * arrived. Inside each group the cited entries come first and the uncited
 * ones after, each half keeping the collector's order (Array.sort is stable);
 * filter gives a fresh array per group so props.recall is never mutated. This
 * matches the TUI recall list's order on both surfaces that mount this panel.
 */
const groups = computed<Array<{ key: string; label: I18nKey; entries: RecalledEntry[] }>>(() => [
  {
    key: 'injected',
    label: 'chat.memoryRecallGroupInjected',
    entries: props.recall.recalled
      .filter((entry) => entry.source === 'injected')
      .sort((a, b) => Number(isCited(props.recall, b)) - Number(isCited(props.recall, a))),
  },
  {
    key: 'looked-up',
    label: 'chat.memoryRecallGroupLookedUp',
    entries: props.recall.recalled
      .filter((entry) => entry.source !== 'injected')
      .sort((a, b) => Number(isCited(props.recall, b)) - Number(isCited(props.recall, a))),
  },
])

/**
 * The collector numbers recalled entries by position (r1..rN, ordered by
 * scope then path), so a refresh that brings an earlier entry in shifts every
 * later number. The open entry is therefore held by what it is — its scope
 * and its path — never by that position number.
 */
function entryKey(entry: RecalledEntry): string {
  return `${entry.scope}|${entry.path}`
}

const activeKey = ref<string | null>(null)
const active = computed<RecalledEntry | null>(
  () => props.recall.recalled.find((entry) => entryKey(entry) === activeKey.value) ?? null,
)
const activeCitations = computed<CitationRecord[]>(() => (active.value ? citationsOf(props.recall, active.value) : []))
const activeCitation = ref(0)
const activeRecord = computed<CitationRecord | null>(() => activeCitations.value[activeCitation.value] ?? null)
const sourceWindow = computed(() =>
  active.value && activeRecord.value ? citationSource(active.value, activeRecord.value) : null,
)
/** The range the Source head names: what the citation itself declared, which
 *  is the range its citation card names too. The window the record carries is
 *  that range intersected with the lines the session was shown, and it decides
 *  only which rows highlight and which rows draw. */
const sourceRange = computed(() =>
  sourceWindow.value && activeRecord.value && hasRange(activeRecord.value)
    ? { start: activeRecord.value.lineStart, end: activeRecord.value.lineEnd }
    : null,
)

/** The scrolling list and the scrolling source box inside a document: opening
 *  a file starts at the top, going back returns the list to where it was, and
 *  stepping citations puts the source back at the head of its window. */
const bodyRef = ref<HTMLElement | null>(null)
const srcLinesRef = ref<HTMLElement | null>(null)
let savedListScrollTop = 0

// Another entry is another document: its first citation is the one on show.
watch(activeKey, () => {
  activeCitation.value = 0
})
// The same entry can come back with fewer citations: keep the chosen one
// while it still exists and fall back to the first when it does not.
watch(activeCitations, (citations) => {
  if (activeCitation.value >= citations.length) activeCitation.value = 0
})
// An entry that left the recalled set leaves no selection behind, so a later
// set carrying the same file does not reopen it by surprise.
watch(active, (entry) => {
  if (!entry && activeKey.value !== null) activeKey.value = null
})

const citationsHeading = computed(() => {
  const total = activeCitations.value.length
  return total > 1 ? t('chat.memoryRecallCitedTimes', { count: total }) : t('chat.memoryRecallCitedOnce')
})

function openEntry(entry: RecalledEntry): void {
  savedListScrollTop = bodyRef.value?.scrollTop ?? 0
  activeKey.value = entryKey(entry)
  void nextTick(() => {
    if (bodyRef.value) bodyRef.value.scrollTop = 0
  })
}

function leaveEntry(): void {
  activeKey.value = null
  void nextTick(() => {
    if (bodyRef.value) bodyRef.value.scrollTop = savedListScrollTop
  })
}

/** One citation on show: a click and an arrow key land in the same place —
 *  the source box starts at the head of its window. */
function selectCitation(index: number): void {
  activeCitation.value = index
  void nextTick(() => {
    if (srcLinesRef.value) srcLinesRef.value.scrollTop = 0
  })
}

/** Left/right move between the citations a cited entry carries, keeping the
 *  highlighted range in step with the record on show. */
function stepCitation(delta: number): void {
  const total = activeCitations.value.length
  if (!active.value || total < 2) return
  selectCitation(((activeCitation.value + delta) % total + total) % total)
}

function scopeLabel(entry: RecalledEntry): string {
  return entry.scope === 'global'
    ? t('chat.memoryRecallScopeGlobal')
    : t('chat.memoryRecallScopeProject')
}

function sourceLabel(entry: RecalledEntry): string {
  return entry.source === 'injected'
    ? t('chat.memoryRecallSourceInjected')
    : t('chat.memoryRecallSourceLookedUp')
}

/** The kind only where the row would otherwise say nothing about the entry:
 *  an automatically brought-in summary or note. */
function kindLabel(entry: RecalledEntry): string {
  if (entry.source !== 'injected') return ''
  return entry.kind === 'summary' || entry.kind === 'note' ? entry.kind : ''
}

function agentLabel(agent: string, sessionId: string): string {
  if (agent !== 'subagent') return t('chat.memoryRecallAgentMain')
  const name = (props.recall.sessions ?? []).find((session) => session.id === sessionId)?.name ?? ''
  return name ? t('chat.memoryRecallAgentSubagentNamed', { name }) : t('chat.memoryRecallAgentSubagent')
}

function firstSeenClock(entry: RecalledEntry): string {
  return recallClock(entry.firstSeen?.at ?? '')
}

function clockOf(at: string): string {
  return recallClock(at)
}

function hasRange(record: CitationRecord): boolean {
  return hasCitationRange(record)
}

function rangeLabel(start: number, end: number): string {
  return start === end
    ? t('chat.memoryRecallLine', { n: start })
    : t('chat.memoryRecallLines', { start, end })
}
</script>

<style scoped>
/* Anchored to the chip's own wrapper: 4px above it, right edges flush. The
   width is the design's 420px, clamped to the room a narrow composer or a VS
   Code sidebar actually has, and the body scrolls inside it. */
.memrec {
  position: absolute;
  right: 0;
  bottom: calc(100% + 4px);
  width: min(420px, calc(100vw - 3rem));
  max-height: min(64vh, 460px);
  display: flex;
  flex-direction: column;
  background: var(--forebrain-surface);
  border: 1px solid var(--forebrain-divider);
  border-radius: 10px;
  box-shadow: var(--forebrain-shadow-pop);
  overflow: hidden;
  z-index: 20;
  text-align: left;
}
.memrec-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 8px 10px 14px;
  border-bottom: 1px solid var(--forebrain-divider);
}
.memrec-title {
  min-width: 0;
  flex: 1;
  font-size: 14px;
  font-weight: 600;
  line-height: 1.35;
  color: var(--forebrain-text);
}
.memrec-close {
  flex: none;
}
.memrec-meter {
  flex: none;
  padding: 11px 14px;
  border-bottom: 1px solid var(--forebrain-divider);
}
.memrec-meter-top {
  display: flex;
  align-items: baseline;
  gap: 6px;
  flex-wrap: wrap;
}
.memrec-meter-top b {
  font-size: 18px;
  font-weight: 600;
  line-height: 1.25;
  font-variant-numeric: tabular-nums;
}
.memrec-muted {
  font-size: 12px;
  color: var(--forebrain-text-2);
}
.memrec-pct {
  margin-left: auto;
  font-size: 12px;
  font-weight: 600;
  color: var(--forebrain-brand-1);
  font-variant-numeric: tabular-nums;
}
.memrec-track {
  height: 4px;
  border-radius: 999px;
  background: var(--forebrain-button-alt-bg);
  margin-top: 8px;
  overflow: hidden;
}
.memrec-track i {
  display: block;
  height: 100%;
  border-radius: 999px;
  background: var(--forebrain-brand-1);
}
.memrec-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
}
.memrec-group {
  padding: 11px 14px 4px;
  font-size: 12px;
  font-weight: 600;
  color: var(--forebrain-text-2);
}
.memrec-ent {
  display: grid;
  grid-template-columns: 50px minmax(0, 1fr) auto;
  gap: 9px;
  align-items: start;
  width: 100%;
  text-align: left;
  padding: 8px 14px;
  border-top: 1px solid var(--forebrain-divider);
  background: transparent;
  cursor: pointer;
}
.memrec-ent:hover {
  background: var(--forebrain-bg-alt);
}
.memrec-tag {
  padding-top: 1px;
  font-size: 10.5px;
  line-height: 1.6;
  letter-spacing: 0.04em;
  color: var(--forebrain-muted-text);
  text-transform: uppercase;
}
.memrec-ent-copy {
  min-width: 0;
}
.memrec-nm {
  display: block;
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--forebrain-text);
  white-space: normal;
  overflow-wrap: anywhere;
}
.memrec-ds {
  display: flex;
  flex-wrap: wrap;
  gap: 0 8px;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--forebrain-muted-text);
}
.memrec-mark {
  margin-top: 2px;
  padding: 1px 7px;
  border: 1px solid var(--forebrain-brand-border);
  border-radius: 999px;
  background: var(--forebrain-brand-soft);
  color: var(--forebrain-brand-1);
  font-size: 10.5px;
  font-weight: 600;
  line-height: 1.5;
  white-space: nowrap;
}
.memrec-foot {
  flex: none;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 14px;
  border-top: 1px solid var(--forebrain-divider);
  font-size: 12px;
  color: var(--forebrain-muted-text);
}
.memrec-links {
  margin-left: auto;
  display: flex;
  gap: 12px;
}
.memrec-link {
  color: var(--forebrain-brand-1);
  font-weight: 500;
  background: transparent;
  cursor: pointer;
}
.memrec-link:hover {
  text-decoration: underline;
}
.memrec-doc {
  padding: 11px 14px 9px;
}
.memrec-back {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  color: var(--forebrain-text-2);
  margin-bottom: 11px;
  background: transparent;
  cursor: pointer;
}
.memrec-back:hover {
  color: var(--forebrain-text);
}
.memrec-path {
  font: 11.5px/1.55 var(--forebrain-mono-font);
  color: var(--forebrain-text);
  word-break: break-all;
  margin-bottom: 3px;
}
.memrec-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 2px 10px;
  font-size: 11.5px;
  line-height: 1.6;
  color: var(--forebrain-muted-text);
  margin: 0 0 11px;
}
.memrec-src {
  border: 1px solid var(--forebrain-divider);
  border-radius: 8px;
  background: var(--forebrain-code-bg);
  margin: 0 0 13px;
  overflow: hidden;
}
.memrec-src-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 11px;
  border-bottom: 1px solid var(--forebrain-divider);
  background: var(--forebrain-code-surface);
  font-size: 11.5px;
  font-weight: 600;
  color: var(--forebrain-text-2);
}
.memrec-src-range {
  font-weight: 500;
  color: var(--forebrain-brand-1);
  font-variant-numeric: tabular-nums;
}
.memrec-src-lines {
  padding: 7px 0;
  max-height: 190px;
  overflow: auto;
  font: 11.5px/1.75 var(--forebrain-mono-font);
}
.memrec-src-line {
  display: flex;
  gap: 10px;
  padding-right: 11px;
  border-left: 2px solid transparent;
}
.memrec-lnum {
  flex: 0 0 30px;
  text-align: right;
  color: var(--forebrain-muted-text);
  user-select: none;
  font-variant-numeric: tabular-nums;
}
.memrec-ltext {
  flex: 1;
  min-width: 0;
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--forebrain-text-2);
}
.memrec-src-line.hit {
  background: var(--forebrain-brand-soft);
  border-left-color: var(--forebrain-brand-1);
}
.memrec-src-line.hit .memrec-lnum,
.memrec-src-line.hit .memrec-ltext {
  color: var(--forebrain-text);
  font-weight: 600;
}
.memrec-src-empty {
  padding: 10px 11px;
  font-size: 11.5px;
  color: var(--forebrain-muted-text);
}
.memrec-quote {
  border: 1px solid var(--forebrain-divider);
  border-radius: 8px;
  padding: 10px 11px;
  margin: 0 0 13px;
  font-size: 12.5px;
  line-height: 1.7;
  color: var(--forebrain-text-2);
  white-space: pre-wrap;
  word-break: break-word;
  background: var(--forebrain-bg-alt);
}
.memrec-quote-label {
  display: block;
  margin-bottom: 4px;
  font-size: 11px;
  font-weight: 600;
  color: var(--forebrain-text-2);
}
.memrec-cites {
  border-top: 1px solid var(--forebrain-divider);
  padding-top: 10px;
}
.memrec-cite {
  display: block;
  width: 100%;
  text-align: left;
  font-size: 12.5px;
  line-height: 1.65;
  color: var(--forebrain-text-2);
  margin-bottom: 8px;
  padding: 8px 10px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 8px;
  background: var(--forebrain-surface);
  cursor: pointer;
}
.memrec-cite:hover {
  background: var(--forebrain-bg-alt);
}
.memrec-cite.on {
  background: var(--forebrain-brand-soft);
  border-color: var(--forebrain-brand-border);
}
.memrec-cite .memrec-meta {
  margin: 0 0 2px;
  color: var(--forebrain-muted-text);
  font-size: 11.5px;
}
.memrec-cite q {
  quotes: "\201C" "\201D";
  color: var(--forebrain-text);
}
.memrec-notcited {
  font-size: 12px;
  line-height: 1.65;
  color: var(--forebrain-muted-text);
  border-top: 1px solid var(--forebrain-divider);
  padding-top: 10px;
}
</style>
