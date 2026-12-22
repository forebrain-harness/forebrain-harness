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

  it('draws the file, its kind and its size the way the engine words them', () => {
    const wrapper = mount(ArtifactCard, { props: { artifact: artifactOf() } })

    expect(wrapper.get('.m b').text()).toBe('Q3 经营分析报告.docx')
    expect(wrapper.get('.m > span').text()).toBe('文档 248.0 KB')
    // The glyph is the kind's own: a document, not a generic file.
    expect(wrapper.find('.art-file-icon svg').exists()).toBe(true)
  })

  it('passes the filename through so code and PDF rows do not share one glyph', () => {
    const code = mount(ArtifactCard, { props: { artifact: artifactOf({ name: 'App.vue', kind: 'text' }) } })
    const pdf = mount(ArtifactCard, { props: { artifact: artifactOf({ name: 'report.pdf', kind: 'text' }) } })
    expect(code.get('.art-file-icon svg').attributes('class')).not.toBe(pdf.get('.art-file-icon svg').attributes('class'))
    expect(code.get('.art-file-icon svg').attributes('class')).toContain('file-code2')
    expect(pdf.get('.art-file-icon svg').attributes('class')).toContain('book-text')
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

  it('offers the preview only for a file that says how it is previewed', () => {
    const previewable = mount(ArtifactCard, { props: { artifact: artifactOf() } })
    expect(previewable.find('[data-testid="artifact-preview"]').exists()).toBe(true)

    // psd / cad and the rest of the download-only kinds carry no preview.
    const downloadOnly = mount(ArtifactCard, { props: { artifact: artifactOf({ preview: '', kind: 'design' }) } })
    expect(downloadOnly.find('[data-testid="artifact-preview"]').exists()).toBe(false)
    expect(downloadOnly.get('.m > span').text()).toBe('设计稿 248.0 KB')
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
