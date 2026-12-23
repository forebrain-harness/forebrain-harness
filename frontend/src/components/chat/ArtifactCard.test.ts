import { afterEach, beforeAll, describe, expect, it } from 'vitest'
import { config, mount } from '@vue/test-utils'
import tip from '@/directives/tip'

import { setLocale } from '@/locales'
import { humanSize, type ArtifactView } from '@/lib/artifacts'
import ArtifactCard from './ArtifactCard.vue'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { readFileSync } from 'node:fs'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { fileURLToPath } from 'node:url'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { dirname, join } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const read = (rel: string): string => readFileSync(join(here, rel), 'utf8')

config.global.directives = { tip }

function artifactOf(overrides: Partial<ArtifactView> = {}): ArtifactView {
  return {
    sessionId: 'session-1',
    id: 'art-1',
    origin: 'model',
    name: 'Q3 经营分析报告.docx',
    title: 'Q3 经营分析报告.docx',
    kind: 'document',
    preview: 'docx',
    size: 253952,
    missing: false,
    changed: false,
    downloadUrl: '/api/chat/sessions/session-1/artifacts/art-1/content?disposition=attachment',
    contentUrl: '/api/chat/sessions/session-1/artifacts/art-1/content?disposition=inline',
    ...overrides,
  }
}

describe('ArtifactCard', () => {
  beforeAll(() => setLocale('zh'))
  afterEach(() => setLocale('zh'))

  it('draws only the file path and counts — no kind label, no size and no second line', () => {
    const wrapper = mount(ArtifactCard, { props: { artifact: artifactOf({ added: 2, deleted: 1 }) } })

    expect(wrapper.get('.m b').text()).toBe('Q3 经营分析报告.docx')
    expect(wrapper.find('.m > span').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('文档')
    expect(wrapper.text()).not.toContain('248.0 KB')
    expect(wrapper.get('.art-file-icon').attributes('style')).toBeTruthy()
    expect(wrapper.get('.seti-file-icon').text()).toBeTruthy()
  })

  it('draws VS Code Seti glyphs with Seti colours, different types using different glyphs', () => {
    const code = mount(ArtifactCard, { props: { artifact: artifactOf({ name: 'extension.ts' }) } })
    const pdf = mount(ArtifactCard, { props: { artifact: artifactOf({ name: 'report.pdf' }) } })
    const img = mount(ArtifactCard, { props: { artifact: artifactOf({ name: 'photo.png' }) } })
    const gCode = code.get('.seti-file-icon').text()
    const gPdf = pdf.get('.seti-file-icon').text()
    const gImg = img.get('.seti-file-icon').text()
    expect(new Set([gCode, gPdf, gImg]).size).toBe(3)
    expect(new Set([
      (code.get('.art-file-icon').element as HTMLElement).style.color,
      (pdf.get('.art-file-icon').element as HTMLElement).style.color,
      (img.get('.art-file-icon').element as HTMLElement).style.color,
    ]).size).toBe(3)
  })

  it('Seti colour variant follows live html.dark toggles (dark #E0A7 light Seti colors switch)', async () => {
    document.documentElement.classList.add('dark')
    try {
      const wrapper = mount(ArtifactCard, { props: { artifact: artifactOf({ name: 'report.pdf' }) } })
      const darkColor = (wrapper.get('.art-file-icon').element as HTMLElement).style.color
      expect(darkColor).toBeTruthy()
      document.documentElement.classList.remove('dark')
      await new Promise((r) => setTimeout(r, 20))
      await wrapper.vm.$nextTick()
      const lightColor = (wrapper.get('.art-file-icon').element as HTMLElement).style.color
      expect(lightColor).not.toBe(darkColor)
      wrapper.unmount()
    } finally {
      document.documentElement.classList.remove('dark')
    }
  })

  it('uses Seti glyphs keyed by file name rather than the broad engine kind', () => {
    const vueFile = mount(ArtifactCard, { props: { artifact: artifactOf({ name: 'App.vue', kind: 'text' }) } })
    const pdf = mount(ArtifactCard, { props: { artifact: artifactOf({ name: 'report.pdf', kind: 'text' }) } })
    expect(vueFile.get('.seti-file-icon').text()).not.toBe(pdf.get('.seti-file-icon').text())
    // .pdf wins Seti's PDF glyph even when the row kind says text.
    expect(pdf.get('.seti-file-icon').text()).toBe('\uE06D')
  })

  // The row's label is the path the file is located by (owner 2026-11-19):
  // the display path, not the model's semantic title.
  it('labels the row by its display path, tipped with the whole path', () => {
    const artifact = artifactOf({
      title: '本季度经营结论的语义化标题',
      displayPath: 'deliverables/Q3 经营分析报告.docx',
    })
    const wrapper = mount(ArtifactCard, { props: { artifact } })

    const label = wrapper.get('.m b')
    expect(label.text()).toBe('deliverables/Q3 经营分析报告.docx')
    expect(label.attributes('title')).toBe('deliverables/Q3 经营分析报告.docx')
    expect(wrapper.text()).not.toContain('本季度经营结论的语义化标题')
  })

  it('falls back to the name when the row carries no display path', () => {
    const wrapper = mount(ArtifactCard, { props: { artifact: artifactOf({ displayPath: undefined, title: '毛利表' }) } })
    expect(wrapper.get('.m b').text()).toBe('Q3 经营分析报告.docx')
  })

  // The turn's own counts ride the row: green additions, red deletions, both
  // as one pair — and nothing at all when the turn did not count the file.
  it('shows the turn diff counts as a styled pair when the file was counted', () => {
    const wrapper = mount(ArtifactCard, { props: { artifact: artifactOf({ added: 5, deleted: 3 }) } })

    const added = wrapper.get('[data-testid="artifact-added"]')
    const deleted = wrapper.get('[data-testid="artifact-deleted"]')
    expect(added.text()).toBe('+5')
    expect(deleted.text()).toBe('-3')
    expect(added.classes()).toContain('art-added')
    expect(deleted.classes()).toContain('art-deleted')
  })

  it('renders no count placeholders when the file was not counted', () => {
    const wrapper = mount(ArtifactCard, { props: { artifact: artifactOf() } })
    expect(wrapper.find('[data-testid="artifact-added"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="artifact-deleted"]').exists()).toBe(false)
  })

  it('sizes a file as pkg/tool/artifacts.go HumanSize does', () => {
    expect(humanSize(0)).toBe('0 B')
    expect(humanSize(999)).toBe('999 B')
    expect(humanSize(1024)).toBe('1.0 KB')
    expect(humanSize(253952)).toBe('248.0 KB')
    expect(humanSize(3416064)).toBe('3.3 MB')
    expect(humanSize(1610612736)).toBe('1.5 GB')
  })

  it('offers the eye for every non-missing deliverable even without a preview kind, and can hide download', async () => {
    const previewable = mount(ArtifactCard, { props: { artifact: artifactOf() } })
    expect(previewable.find('[data-testid="artifact-preview"]').exists()).toBe(true)

    // psd / 7z / .map rows may lack a registered preview kind, but still open.
    const mapRow = artifactOf({ name: 'extension.js.map', preview: '', kind: 'other' })
    const wrapper = mount(ArtifactCard, { props: { artifact: mapRow, canDownload: false } })
    expect(wrapper.find('[data-testid="artifact-download"]').exists()).toBe(false)
    await wrapper.get('[data-testid="artifact-preview"]').trigger('click')
    expect(wrapper.emitted('preview')?.[0]).toEqual([mapRow])
  })

  it('never previews a file whose bytes are gone', () => {
    const wrapper = mount(ArtifactCard, { props: { artifact: artifactOf({ missing: true }) } })
    expect(wrapper.find('[data-testid="artifact-preview"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="artifact-download"]').attributes('href')).toContain('disposition=attachment')
  })

  it('marks a deleted file and a changed one, one at a time', () => {
    const missing = mount(ArtifactCard, { props: { artifact: artifactOf({ missing: true }) } })
    expect(missing.get('[data-testid="artifact-missing"]').text()).toBe('已删除')
    expect(missing.find('[data-testid="artifact-changed"]').exists()).toBe(false)

    const changed = mount(ArtifactCard, { props: { artifact: artifactOf({ changed: true }) } })
    expect(changed.get('[data-testid="artifact-changed"]').text()).toBe('已改动')

    const plain = mount(ArtifactCard, { props: { artifact: artifactOf() } })
    expect(plain.find('[data-testid="artifact-missing"]').exists()).toBe(false)
    expect(plain.find('[data-testid="artifact-changed"]').exists()).toBe(false)
  })

  it('keeps the file name whole while a long directory gives way, and keeps the full path in the title (plan 563)', () => {
    const artifact = artifactOf({ displayPath: 'editors/vscode/webview/src/components/App.vue' })
    const wrapper = mount(ArtifactCard, { props: { artifact } })
    expect(wrapper.get('.art-dir').text()).toBe('editors/vscode/webview/src/components/')
    expect(wrapper.get('.art-fn').text()).toBe('App.vue')
    expect(wrapper.get('.m b').attributes('title')).toBe('editors/vscode/webview/src/components/App.vue')
    expect(wrapper.get('.m b').text()).toBe('editors/vscode/webview/src/components/App.vue')
  })

  it('never wraps the row’s actions onto a row of their own, whatever the viewport', () => {
    const source = read('ArtifactCard.vue')
    expect(source).not.toContain('flex-wrap: wrap')
    expect(source).not.toContain('max-width: 680px')
  })

  it('downloads by the attachment link the row carries, and asks to preview that row', async () => {
    const artifact = artifactOf()
    const wrapper = mount(ArtifactCard, { props: { artifact } })

    const link = wrapper.get('[data-testid="artifact-download"]')
    expect(link.attributes('href')).toBe(artifact.downloadUrl)
    expect(link.attributes('download')).toBeDefined()

    await wrapper.get('[data-testid="artifact-preview"]').trigger('click')
    expect(wrapper.emitted('preview')?.[0]).toEqual([artifact])
  })
})
