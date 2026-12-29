<template>
  <ForebrainModal :open="open" size="md" :title="t('memories.newNoteTitle')" @close="close">
    <div class="flex flex-col gap-3" data-testid="memories-new-note-dialog">
      <p v-if="error" class="text-[12px] text-[var(--forebrain-danger)]" role="alert" data-testid="new-note-error">{{ error }}</p>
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
        <Button
          type="button"
          class="forebrain-btn forebrain-btn-ghost h-auto text-xs"
          :disabled="creating"
          data-testid="new-note-cancel"
          @click="close"
        >
          {{ t('common.cancel') }}
        </Button>
        <Button
          type="button"
          class="forebrain-btn forebrain-btn-primary h-auto text-xs"
          :disabled="creating || !title.trim()"
          data-testid="new-note-create"
          @click="create"
        >
          {{ creating ? t('common.loading') : t('memories.newNoteCreate') }}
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
 * half-written note nobody remembers. A submit leaves the note in the form:
 * the page closes the dialog once the note has landed, so a write that fails
 * keeps the draft and says why through `error` inside this dialog, where the
 * writer can read it, instead of on the page behind the mask.
 */
import { ref, watch } from 'vue'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Input } from '@repo/shadcn-vue/components/ui/input'
import { Textarea } from '@repo/shadcn-vue/components/ui/textarea'
import ForebrainModal from '@/components/common/ForebrainModal.vue'
import { useI18n } from '@/locales'

const props = withDefaults(defineProps<{ open: boolean; creating?: boolean; error?: string }>(), {
  creating: false,
  error: '',
})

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
  // A write in the air keeps the dialog up: closing it would hide a failure
  // and with it the note that was typed.
  if (props.creating) return
  title.value = ''
  content.value = ''
  emit('close')
}

function create(): void {
  if (props.creating) return
  const clean = title.value.trim()
  if (!clean) return
  // The note stays in the form until the page says it landed: a failed write
  // must not cost the draft.
  emit('submit', { title: clean, content: content.value })
}
</script>
