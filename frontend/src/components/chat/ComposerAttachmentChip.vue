<template>
  <!-- One attachment waiting in the composer, all three kinds alike (a picked
       file, an upload, a workspace image): a 26px chip on the alt surface with
       its mark, name and remove button. The mark is the thumbnail when the
       file is a picture the panel can draw — pressing it opens the shared
       preview — and the file's glyph otherwise, never a broken image. -->
  <span
    class="inline-flex h-[26px] max-w-full items-center gap-1.5 rounded-md border border-border bg-[var(--forebrain-bg-alt)] py-0 pl-1 pr-1 font-mono text-[11.5px] text-[var(--forebrain-text-2)] transition-colors hover:border-[var(--forebrain-divider-strong)] hover:text-[var(--forebrain-text)]"
  >
    <button
      v-if="showImage"
      type="button"
      class="relative flex size-[18px] shrink-0 cursor-pointer items-center justify-center overflow-hidden rounded-sm border-0 bg-transparent p-0 text-muted-foreground transition-opacity hover:opacity-85"
      :aria-label="previewLabel || `Preview ${name}`"
      @click="emit('preview')"
    >
      <img :src="previewUrl" :alt="name" class="size-full object-cover" @error="broken = true">
    </button>
    <span v-else class="flex size-[18px] shrink-0 items-center justify-center text-muted-foreground" aria-hidden="true">
      <ImageIcon v-if="kind === 'image'" class="size-3.5" />
      <Paperclip v-else class="size-3.5" />
    </span>

    <span class="min-w-0 max-w-[150px] truncate" v-tip:top.trunc="tip || name">{{ name }}</span>

    <button
      type="button"
      class="inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-sm border-0 bg-transparent p-0 text-muted-foreground hover:bg-accent hover:text-[var(--forebrain-text)]"
      :aria-label="`${removeLabel} ${name}`"
      @click="emit('remove')"
    >
      <X class="size-3" aria-hidden="true" />
    </button>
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
}>(), {
  kind: 'file',
  previewUrl: '',
  previewLabel: '',
  tip: '',
})

const emit = defineEmits<{
  (e: 'preview'): void
  (e: 'remove'): void
}>()

const broken = ref(false)
const showImage = computed(() => props.kind === 'image' && Boolean(props.previewUrl) && !broken.value)
</script>
