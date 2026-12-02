<template>
  <!-- One model, one row (plan 422): the name and its badges, the provider, the
       address on one line, and what the row calls with. No protocol chip: the
       address already says where a request goes, and every word for it
       (原生协议, 自定义协议, the path names) was that fact a second time
       (owner 2026-12-02). Nothing is cut off at 340px, and nothing scrolls
       sideways. -->
  <div class="mrow" :data-testid="`models-row-${row.id}`">
    <button type="button" class="mrow-main" :data-testid="`models-edit-${row.id}`" @click="emit('edit', row)">
      <span class="mrow-t">
        <span class="mrow-name">{{ row.modelName || row.model }}</span>
        <span v-if="row.isDefault" class="tag tag-def">{{ t('models.defaultBadge') }}</span>
        <span v-if="owners.length" class="tag" :title="owners.join(t('models.pinJoin'))">{{ t('models.pinnedBadge') }}</span>
      </span>
      <span class="mrow-sub">{{ row.providerName || row.provider }}</span>
      <span class="mrow-addr" :title="row.endpoint || row.baseUrl">{{ row.endpoint || row.baseUrl }}</span>
      <span class="mrow-cred">
        <span v-if="accountName" class="mono">{{ accountName }}</span>
        <span v-else-if="keyMask" class="mono">{{ keyMask }}</span>
        <span v-if="!accountName && !keyMask" class="tag tag-warn">
          {{ row.loginBacked ? t('models.stateMissing') : t('models.keyUnsetBadge') }}
        </span>
      </span>
    </button>

    <DropdownMenu>
      <DropdownMenuTrigger as-child>
        <button
          type="button"
          class="mrow-more"
          aria-haspopup="menu"
          :aria-label="t('models.rowMore', { name: row.modelName || row.model })"
          :data-testid="`models-more-${row.id}`"
        >
          <MoreHorizontal class="ic" aria-hidden="true" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent class="fh-menu" align="end" :aria-label="t('models.rowActions', { name: row.modelName || row.model })">
        <DropdownMenuItem v-if="!row.isDefault" :data-testid="`models-set-default-${row.id}`" @select="emit('set-default', row)">
          {{ t('models.setDefault') }}
        </DropdownMenuItem>
        <DropdownMenuItem :data-testid="`models-menu-edit-${row.id}`" @select="emit('edit', row)">
          {{ t('models.edit') }}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" :data-testid="`models-remove-${row.id}`" @select="emit('remove', row)">
          {{ t('models.delete') }}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  </div>
</template>

<script setup lang="ts">
/**
 * One row of the models page. The whole row opens the editor; the ⋯ at its end
 * holds the three things a row can do. The default row has two of them — it is
 * already the default.
 */
import { computed } from 'vue'
import { MoreHorizontal } from 'lucide-vue-next'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@repo/shadcn-vue/components/ui/dropdown-menu'

import type { LlmModelRow } from '@/lib/api'
import { refusedOwners } from '@/lib/modelPins'
import { t } from '@/locales'

const props = defineProps<{
  row: LlmModelRow
}>()

const emit = defineEmits<{
  edit: [row: LlmModelRow]
  'set-default': [row: LlmModelRow]
  remove: [row: LlmModelRow]
}>()

/** Who holds this row, in the page's words: the same list the refusal names. */
const owners = computed(() => refusedOwners(t, props.row.defaultFor, props.row.pinnedBy))

/** Who the row's sign-in is signed in as — the account's name alone, with no
 *  word about where it came from and no dot (owner 2026-12-01). The list is
 *  told who this machine stored a login for and never whether it still works
 *  (owner 2026-12-02), so a named account is the whole fact a row can show. */
const accountName = computed(() => (props.row.loginBacked ? (props.row.sourceAccount?.name ?? '') : ''))

/** The key as the page may show it: the mask and the last four characters,
 *  never a whole key. */
const keyMask = computed(() => {
  if (props.row.loginBacked || !props.row.apiKeySet) return ''
  return `Key ${'•'.repeat(12)}${props.row.apiKeyLast4 ?? ''}`
})
</script>