/**
 * Regression guard for plan 562: `:global(.dark) .foo` in a scoped style block
 * compiles to bare `.dark { ... }`, which matches vue-stream-markdown's
 * `.stream-markdown.dark` root and paints message-card prose the wrong colour.
 * Assert the compiled selectors stay scoped to `html.dark`, and that the old
 * #FDA29B ink cannot return.
 */
import { compileStyle } from 'vue/compiler-sfc'
import { describe, expect, it } from 'vitest'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { readFileSync } from 'node:fs'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { fileURLToPath } from 'node:url'

const read = (name: string) => readFileSync(fileURLToPath(new URL(name, import.meta.url)), 'utf8')

function compiledStyles(file: string): string {
  const source = read(file)
  const blocks = [...source.matchAll(/<style\s+scoped>([\s\S]*?)<\/style>/g)].map((m) => m[1]!)
  return blocks
    .map((style) => compileStyle({
      source: style,
      filename: file,
      id: 'data-v-test',
      scoped: true,
    }).code)
    .join('\n')
}

describe('scoped dark-theme message colours', () => {
  const darkScoped = [
    ['AutoContinueBanner.vue', 'html.dark .auto-continue-banner[data-v-test]'],
    ['PaidTierBanner.vue', 'html.dark .paid-tier-banner[data-v-test]'],
    ['PeerDrawer.vue', 'html.dark .peer-tree .file.clash[data-v-test]'],
  ] as const

  for (const [file, selector] of darkScoped) {
    it(`${file} keeps its dark override on html.dark`, () => {
      const css = compiledStyles(file)
      expect(css.replace(/\s+/g, ' ')).toContain(selector)
      expect(css).not.toMatch(/(^|[},])\s*\.dark\s*\{/)
    })
  }

  it('PeerDeliveryCard has no bare .dark rule and no #FDA29B ink', () => {
    expect(read('PeerDeliveryCard.vue').toLowerCase()).not.toContain('#fda29b')
    expect(compiledStyles('PeerDeliveryCard.vue')).not.toMatch(/(^|[},])\s*\.dark\s*\{/)
  })

  it('defines the fog-blue message ink for the VS Code webview only', () => {
    const css = read('../../assets/main.css')
    expect(css).toContain('--forebrain-message-text-2: #4B5F78')
    expect(css).toContain('--forebrain-message-text-2: #A9BDD4')
    expect(css).toMatch(/\.wv-app\s*\{\s*--forebrain-message-text-2:/)
    expect(css).toMatch(/html\.dark \.wv-app\s*\{\s*--forebrain-message-text-2:/)
    const thinking = read('ThinkingCard.vue')
    expect(thinking).toContain('color: var(--forebrain-message-text-2, var(--forebrain-muted-text))')
    expect(thinking).toMatch(/\.think-body :deep\(\.stream-markdown\)\s*\{[^}]*color:\s*var\(--forebrain-message-text-2/)
  })
})
