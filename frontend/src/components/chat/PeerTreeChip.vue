<template>
  <!-- The footer's ⇄ N, the same glyph and count the terminal draws, and the
       roster it opens: the chip is the terminal's segment made clickable, and
       the panel's rows are the peer_list card's own. -->
  <div v-if="count > 0" ref="rootRef" class="relative" @keydown.esc="close(true)">
    <!-- The tip and the accessible name are the crowd button's own sentence:
         the glyph says what the count is to a reader who knows the footer. -->
    <button
      ref="chipRef"
      type="button"
      class="forebrain-chip-btn peer-tree-chip"
      v-tip:top="t('chat.peerCrowdAria', { count })"
      :aria-label="t('chat.peerCrowdAria', { count })"
      aria-haspopup="dialog"
      :aria-expanded="open"
      data-testid="peer-tree-chip"
      @click="open = !open"
    >
      <span>⇄ {{ count }}</span>
    </button>
    <!-- max-w-[calc(100vw-5rem)]: the chip sits left of the send button, so its
         right edge is about 60px from the viewport's; the shared popover's
         100vw-2rem would push a 360px panel's left edge off a narrow sidebar. -->
    <div
      v-if="open"
      class="forebrain-chip-menu right-0 w-[360px] max-w-[calc(100vw-5rem)] peer-tree-menu"
      role="dialog"
      :aria-label="head"
      data-testid="peer-tree-panel"
    >
      <div class="peer-tree-head">{{ head }}</div>
      <PeerRosterCard :answer="roster" />
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The composer footer's ⇄ N and the same-tree agents behind it (plan 465). The
 * count is the directory's own same-tree roster — the list GET /api/peers
 * already carries — so the chip and the panel are one source: when the roster
 * empties, the chip goes with the panel. The rows are PeerRosterCard's, the
 * head is the engine's card word for a peer_list answer, and nothing here says
 * anything the terminal's footer does not: this is the same segment, made
 * clickable, on the panel the webview draws.
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import PeerRosterCard from './PeerRosterCard.vue'
import { injectPeerDirectory } from '@/composables/providePeerDirectory'
import type { ReadableAnswer } from '@/composables/useChatStream'
import { useI18n } from '@/locales'
import { headerActionWord } from '@/locales/toolHeader'

const { t, locale } = useI18n()

// The page's directory, or nothing at all where no page provides one: a card
// mounted outside a conversation (a test harness, a story) draws no chip,
// which is the state the footer had before this.
const directory = injectPeerDirectory()

const peers = computed(() => directory?.value.sameTree ?? [])
const count = computed(() => peers.value.length)

const head = computed(() => headerActionWord('Listed agents', locale.value))

/**
 * The panel's rows, in the shape a peer_list answer carries. The identity
 * block (mark, tone) is the engine's own derivation, so a row wears the same
 * block here as in the drawer; every row is same-tree by construction.
 */
const roster = computed<ReadableAnswer>(() => ({
  rows: [],
  peers: peers.value.map((row) => ({
    name: row.name,
    kind: row.kind,
    status: row.status,
    task: row.task,
    sameTree: true,
    mark: row.mark,
    tone: row.tone,
  })),
}))

const open = ref(false)
const rootRef = ref<HTMLElement | null>(null)
const chipRef = ref<HTMLElement | null>(null)

/** close shuts the panel; a reader who pressed Esc gets the chip back. */
function close(refocus: boolean) {
  open.value = false
  if (refocus) chipRef.value?.focus()
}

// The chip is the panel's only opener, so an empty roster takes both: the
// panel cannot outlive the count it drew.
watch(count, (n) => {
  if (n === 0) close(false)
})

function onDocPointerDown(event: PointerEvent) {
  if (open.value && rootRef.value && !rootRef.value.contains(event.target as Node)) open.value = false
}

onMounted(() => document.addEventListener('pointerdown', onDocPointerDown))
onUnmounted(() => document.removeEventListener('pointerdown', onDocPointerDown))
</script>

<style scoped>
.peer-tree-menu { padding: 0; }           /* 行用 PeerRosterCard 自己的 9px 11px */
.peer-tree-head { padding: 9px 11px 0; font-size: 12px; color: var(--forebrain-text-2); }
.peer-tree-chip { font-variant-numeric: tabular-nums; }
</style>