import { describe, expect, it } from 'vitest'
import { setiIconForFile } from './setiIcons'

describe('Seti file icon resolution (VS Code Seti parity)', () => {
  it('matches exact fileNames before extensions: README gets Seti info icon, not markdown', () => {
    const readme = setiIconForFile('docs/README.md', true)
    const md = setiIconForFile('notes.md', true)
    expect(readme.char).not.toBe(md.char)
    expect(readme.char).toBe('\uE04D')
    expect(readme.color).toBe('#519aba')
  })

  it('matches longest compound fileExtensions before languageIds: js.map gets JavaScript icon', () => {
    const jsMap = setiIconForFile('editors/vscode/dist/extension.js.map', true)
    const js = setiIconForFile('extension.js', true)
    expect(jsMap.char).toBe(js.char)
    expect(jsMap.color).toBe(js.color)
    expect(js.color).toBe('#cbcb41')
  })

  it('resolves common languages via languageIds and uses Seti dark/light official colours', () => {
    const tsDark = setiIconForFile('src/extension.ts', true)
    const tsLight = setiIconForFile('src/extension.ts', false)
    const tsAgain = setiIconForFile('src/other.ts', true)
    expect(tsDark.char).toBe(tsAgain.char)
    expect(tsDark.color).not.toBe(tsLight.color)
    expect(tsDark.char).not.toBe(setiIconForFile('a.json', true).char)
    expect(tsDark.char).not.toBe(setiIconForFile('main.go', true).char)
    expect(tsDark.char).not.toBe(setiIconForFile('app.vue', true).char)
  })

  it('falls back to the Seti default file icon for unknown extensions and covers office/pdf/archive', () => {
    const fallbackDark = setiIconForFile('unknown.zzz', true)
    const fallbackLight = setiIconForFile('unknown.zzz', false)
    expect(fallbackDark.color).toBe('#d4d7d6')
    expect(fallbackLight.color).not.toBe(fallbackDark.color)
    for (const name of ['a.pdf', 'b.zip', 'c.docx', 'd.xlsx', 'e.mp4', 'f.svg']) {
      const icon = setiIconForFile(name, true)
      expect(icon.char.length).toBeGreaterThan(0)
      expect(icon.color).toMatch(/^#[0-9a-f]{6}$/)
    }
  })
})
