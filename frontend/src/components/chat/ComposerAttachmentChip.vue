<template>
  <!-- One attachment waiting in the composer, all three kinds alike (a picked
       file, an upload, a workspace image): a 32px chip on the alt surface with
       a 24px mark, its name and remove button. The mark is the thumbnail when
       the file is a picture the panel can draw, pressing it opens the shared
       preview, and it is the file's glyph otherwise, never a broken image.
       With `measure` the chip is an inert copy the fold measurement reads. -->
  <span
    class="att-chip inline-flex h-8 max-w-full items-center gap-[7px] rounded-lg border border-[var(--forebrain-divider)] bg-[var(--forebrain-bg-alt)] py-0 pl-1 pr-[5px] font-mono text-[11.5px] leading-none text-[var(--forebrain-text-2)] transition-colors hover:border-[var(--forebrain-divider-strong)] hover:text-[var(--forebrain-text)]"
    :aria-hidden="measure ? 'true' : undefined"
  >
    <template v-if="measure">
      <span class="flex size-6 shrink-0 items-center justify-center overflow-hidden rounded-[5px]" />
      <span class="min-w-0 max-w-[158px] truncate">{{ name }}</span>
      <span class="inline-flex size-4 shrink-0" />
    </template>
    <template v-else>
      <button
        v-if="showImage"
        type="button"
        class="att-thumb relative flex size-6 shrink-0 cursor-pointer items-center justify-center overflow-hidden rounded-[5px] border-0 bg-transparent p-0 text-muted-foreground transition-opacity hover:opacity-85"
        :aria-label="previewLabel || `Preview ${name}`"
        @click="emit('preview')"
      >
        <img :src="previewUrl" :alt="name" class="size-full object-cover" @error="broken = true">
      </button>
      <span v-else class="flex size-6 shrink-0 items-center justify-center text-muted-foreground" aria-hidden="true">
        <ImageIcon v-if="kind === 'image'" class="size-3.5" />
        <Paperclip v-else class="size-3.5" />
      </span>

      <span class="min-w-0 max-w-[158px] truncate" v-tip:top.trunc="tip || name">{{ name }}</span>

      <button
        type="button"
        class="att-x inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-sm border-0 bg-transparent p-0 text-muted-foreground hover:bg-[var(--forebrain-button-alt-hover-bg)] hover:text-[var(--forebrain-text)]"
        :aria-label="`${removeLabel} ${name}`"
        @click="emit('remove')"
      >
        <X class="size-[11px]" aria-hidden="true" />
      </button>
    </template>
  </span>
</template>

<script setup lang="ts">
import { Image as ImageIcon, Paperclip, X } from 'lucide-vue-next'
import { computed, ref } from 'vue'

const props = withDefaults(defineProps<{
  name: string
  kind?: 'image' | 'file'
  /** An address the chip can draw; pressing the thumbnail asks for the whole
   *  picture through `preview`. Empty when the bytes are not available. */
  previewUrl?: string
  previewLabel?: string
  /** Hover text when it should say more than the visible name (a full path). */
  tip?: string
  removeLabel: string
  /** Draw an inert copy with no controls, for the fold measurement to read. */
  measure?: boolean
}>(), {
  kind: 'file',
  previewUrl: '',
  previewLabel: '',
  tip: '',
  measure: false,
})

const emit = defineEmits<{
  (e: 'preview'): void
  (e: 'remove'): void
}>()

const broken = ref(false)
const showImage = computed(() => props.kind === 'image' && Boolean(props.previewUrl) && !broken.value)
</script>

<style scoped>
.att-thumb:focus-visible { outline: 2px solid var(--forebrain-brand-1); outline-offset: 2px; }
.att-x:focus-visible { outline: 2px solid var(--forebrain-brand-1); outline-offset: 1px; }
@media (prefers-reduced-motion: reduce) {
  .att-chip { transition: none; }
}
</style>
