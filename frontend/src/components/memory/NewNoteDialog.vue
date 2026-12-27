<template>
  <ForebrainModal :open="open" size="md" :title="t('memories.newNoteTitle')" @close="close">
    <div class="flex flex-col gap-3" data-testid="memories-new-note-dialog">
      <label class="block">
        <span class="mb-1 block text-[12px] text-[var(--forebrain-text-2)]">{{ t('memories.newNoteTitleField') }}</span>
        <Input v-model="title" type="text" class="forebrain-field h-9" data-testid="new-note-title" />
      </label>
      <label class="block">
        <span class="mb-1 block text-[12px] text-[var(--forebrain-text-2)]">{{ t('memories.newNoteContentField') }}</span>
        <Textarea v-model="content" rows="8" class="forebrain-field min-h-0 w-full" data-testid="new-note-content" />
      </label>
    </div>
    <template #footer>
      <div class="flex justify-end gap-2">
        <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs" data-testid="new-note-cancel" @click="close">
          {{ t('common.cancel') }}
        </Button>
        <Button
          type="button"
          class="forebrain-btn forebrain-btn-primary h-auto text-xs"
          :disabled="!title.trim()"
          data-testid="new-note-create"
          @click="create"
        >
          {{ t('memories.newNoteCreate') }}
        </Button>
      </div>
    </template>
  </ForebrainModal>
</template>

<script setup lang="ts">
/**
 * The New note dialog both memory pages share: a title and the note's text,
 * and nothing else — the path is the page's business (it stamps and slugs the
 * title into `extensions/ad_hoc/notes/`), so no path input exists to mistype,
 * and no core file is ever a choice here. A close (Escape, the X, Cancel)
 * empties the form, so a reopened dialog starts clean instead of carrying a
 * half-written note nobody remembers.
 */
import { ref, watch } from 'vue'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Input } from '@repo/shadcn-vue/components/ui/input'
import { Textarea } from '@repo/shadcn-vue/components/ui/textarea'
import ForebrainModal from '@/components/common/ForebrainModal.vue'
import { useI18n } from '@/locales'

const props = defineProps<{ open: boolean }>()

const emit = defineEmits<{
  close: []
  /** A filled form: the page turns it into a note file at the library's path. */
  submit: [input: { title: string; content: string }]
}>()

const { t } = useI18n()

const title = ref('')
const content = ref('')

// An open starts empty and a close leaves nothing behind.
watch(
  () => props.open,
  (open) => {
    if (open) {
      title.value = ''
      content.value = ''
    }
  },
)

function close(): void {
  title.value = ''
  content.value = ''
  emit('close')
}

function create(): void {
  const clean = title.value.trim()
  if (!clean) return
  emit('submit', { title: clean, content: content.value })
  title.value = ''
  content.value = ''
}
</script>
