<template>
  <!-- One delivered file: its path, the turn's net diff counts and the open
       action. Type/size metadata and download belong to surfaces that ask
       for them, not to every row. -->
  <div class="art" data-testid="artifact-card">
    <span class="art-file-icon" :style="{ color: setiIcon.color }" aria-hidden="true">
      <span class="seti-file-icon">{{ setiIcon.char }}</span>
    </span>
    <div class="m">
      <b :title="label"><span class="art-dir"><bdi>{{ dirLabel }}</bdi></span><span class="art-fn">{{ nameLabel }}</span></b>
    </div>
    <span v-if="artifact.added != null && artifact.deleted != null" class="art-counts">
      <span class="art-added" data-testid="artifact-added">+{{ artifact.added }}</span>
      <span class="art-deleted" data-testid="artifact-deleted">-{{ artifact.deleted }}</span>
    </span>
    <span v-if="artifact.missing" class="badge err" data-testid="artifact-missing">{{ t('chat.artifactMissing') }}</span>
    <span v-else-if="artifact.changed" class="badge warn" data-testid="artifact-changed">{{ t('chat.artifactChanged') }}</span>
    <span class="a">
      <button
        v-if="canPreview"
        type="button"
        class="icon-btn row-act"
        :aria-label="t('chat.artifactPreview', { name: artifact.name })"
        v-tip:top="t('chat.artifactPreview', { name: artifact.name })"
        data-testid="artifact-preview"
        @click="emit('preview', artifact)"
      >
        <Eye aria-hidden="true" />
      </button>
      <a
        v-if="canDownload && artifact.downloadUrl"
        class="icon-btn row-act"
        :href="artifact.downloadUrl"
        download
        :aria-label="t('chat.artifactDownload', { name: artifact.name })"
        v-tip:top="t('chat.artifactDownload', { name: artifact.name })"
        data-testid="artifact-download"
      >
        <Download aria-hidden="true" />
      </a>
    </span>
  </div>
</template>

<script setup lang="ts">
/**
 * A delivered file's row. It is drawn in the turn's delivery group and
 * nowhere else (plan 153 A7, owner 2026-10-27): the card that presented the
 * files names them in its head, and this list is the one place a person sees
 * the files themselves.
 */
import { computed } from 'vue'
import { Download, Eye } from 'lucide-vue-next'
import { useI18n } from '@/locales'
import type { ArtifactView } from '@/lib/artifacts'
import { setiIconForFile, useSetiDark } from '@/lib/setiIcons'

const props = withDefaults(defineProps<{
  artifact: ArtifactView
  /** Whether the download link is offered (local VS Code files do not need it). */
  canDownload?: boolean
}>(), {
  canDownload: true,
})

const emit = defineEmits<{
  /** The reader asked to open the row (a drawer tab on web, host editor/diff on VS Code). */
  (e: 'preview', artifact: ArtifactView): void
}>()

const { t } = useI18n()

/** VS Code Seti file icon theme glyph and official colour for the file's
 *  extension / filename, following html.dark for the colour variant. */
const setiDark = useSetiDark()
const setiIcon = computed(() => setiIconForFile(props.artifact.name || label.value, setiDark.value))

/** The row's label is the path the file is located by (owner 2026-11-19): the
 *  display path, with the name standing in only for a legacy row that never
 *  carried one. The model's semantic title is not a location. */
const label = computed(() => props.artifact.displayPath || props.artifact.name)
/** The directory half keeps the room while the file name stays whole (plan
 *  563): a long path gives way at its head, never at the file the reader opens. */
const cut = computed(() => label.value.lastIndexOf('/'))
const dirLabel = computed(() => (cut.value >= 0 ? label.value.slice(0, cut.value + 1) : ''))
const nameLabel = computed(() => (cut.value >= 0 ? label.value.slice(cut.value + 1) : label.value))

/** Every deliverable whose file is still on disk offers the eye on every
 *  surface; the surface decides how it opens (drawer preview, editor diff or
 *  OS app), not whether a preview kind was registered. */
const canPreview = computed(() => !props.artifact.missing)
</script>

<style scoped>
.art {
  display: flex;
  flex-direction: row;
  align-items: center;
  gap: 8px;
  padding: 4px 0;
  border-top: 1px solid var(--forebrain-divider);
  min-width: 0;
}

.art:first-child {
  border-top: 0;
  padding-top: 2px;
}

.art-file-icon {
  display: grid;
  place-items: center;
  width: 18px;
  height: 20px;
  flex: none;
  font-size: 16px;
  line-height: 1;
}

.m {
  flex: 1;
  min-width: 0;
}

.m b {
  display: flex;
  align-items: baseline;
  min-width: 0;
  font: 600 12.5px/1.4 var(--forebrain-ui-font);
  white-space: nowrap;
}

/* The directory gives way at its head; the file name stays whole. */
.art-dir {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--forebrain-muted-text);
  font-weight: 500;
  direction: rtl;
}

.art-dir bdi {
  direction: ltr;
  unicode-bidi: isolate;
}

.art-fn {
  flex: none;
  color: var(--forebrain-text);
}

/* The turn's own net change to the file, one pair, after the path: additions
   and deletions in the diff's own colours, monospaced so the pair lines up
   across rows, and never squeezing the row's actions. */
.art-counts {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  flex: none;
  font: 600 12px/1.4 ui-monospace, SFMono-Regular, Menlo, monospace;
}

.art-added {
  color: var(--forebrain-success);
}

.art-deleted {
  color: var(--forebrain-danger);
}

.a {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: none;
}

.row-act {
  display: inline-grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 6px;
  color: var(--forebrain-text-2);
  text-decoration: none;
}

.row-act:hover {
  background: var(--forebrain-bg-alt);
  color: var(--forebrain-brand-1);
}

.row-act :deep(svg) {
  width: 14px;
  height: 14px;
}

.badge {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 7px;
  border-radius: 999px;
  font: 500 11px/1 var(--forebrain-ui-font);
  white-space: nowrap;
  flex: none;
}

.badge.warn {
  background: var(--forebrain-warning-soft);
  color: var(--forebrain-warning);
}

.badge.err {
  background: var(--forebrain-surface);
  color: var(--forebrain-danger);
  border: 1px solid var(--forebrain-danger);
}

</style>
