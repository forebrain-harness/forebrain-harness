import { afterEach, beforeAll, describe, expect, it } from 'vitest'
import { config, mount } from '@vue/test-utils'
import tip from '@/directives/tip'

import { setLocale } from '@/locales'
import DiffBlock from './DiffBlock.vue'
import type { DiffRow } from '@/lib/unifiedDiff'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { readFileSync } from 'node:fs'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { fileURLToPath } from 'node:url'
// @ts-expect-error this package has no @types/node; Vitest runs the file in Node.
import { dirname, join } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const read = (rel: string): string => readFileSync(join(here, rel), 'utf8')

config.global.directives = { tip }

const rows: DiffRow[] = [
  { mark: ' ', line: 10, text: 'context' },
  { mark: '-', line: 11, text: 'gone' },
  { mark: '+', line: 11, text: 'here' },
  { mark: '…', line: null, text: '' },
  { mark: '+', line: 30, text: 'far' },
]

describe('DiffBlock', () => {
  beforeAll(() => setLocale('zh'))
  afterEach(() => setLocale('zh'))

  it('marks added and removed rows with the bar classes and keeps the fold plain', () => {
    const wrapper = mount(DiffBlock, { props: { rows } })
    const marks = wrapper.findAll('.dr')
    expect(marks.map((row) => row.classes())).toEqual([
      ['dr'], ['dr', 'del'], ['dr', 'add'], ['dr', 'gap'], ['dr', 'add'],
    ])
    // The line-number column is the new file’s for context and added rows,
    // the old file’s for removed ones; the fold carries none.
    expect(marks.map((row) => row.find('.g').text())).toEqual(['10', '11', '11', '', '30'])
    expect(marks[3]!.find('.t').text()).toBe('⋯')
  })

  it('says 新增 / 删除 for screen readers ahead of the marked text', () => {
    const wrapper = mount(DiffBlock, { props: { rows } })
    const sr = wrapper.findAll('.sr-only').map((span) => span.text())
    expect(sr).toEqual(['删除', '新增', '新增'])
  })

  it('draws its rows on the named diff tokens in both themes, never a hardcoded colour (plan 563)', () => {
    const source = read('DiffBlock.vue')
    expect(source).not.toMatch(/#[0-9a-fA-F]{3,6}/)
    for (const token of ['--forebrain-diff-surface', '--forebrain-diff-gutter', '--forebrain-diff-add-bg', '--forebrain-diff-add-bar', '--forebrain-diff-del-bg', '--forebrain-diff-del-bar', '--forebrain-diff-del-ink']) {
      expect(source, token).toContain(`var(${token})`)
    }
    const css = read('../../assets/main.css')
    const light = css.slice(css.indexOf(':root {'), css.indexOf('html.dark {'))
    const dark = css.slice(css.indexOf('html.dark {'), css.indexOf('/* Dark brand families'))
    for (const token of ['--forebrain-diff-surface', '--forebrain-diff-add-bg', '--forebrain-diff-del-bg', '--forebrain-diff-del-ink']) {
      expect(light, `light ${token}`).toContain(`${token}:`)
      expect(dark, `dark ${token}`).toContain(`${token}:`)
    }
  })

  it('draws a new file as plain code: no add rows, no bars, numbers kept', () => {
    const wrapper = mount(DiffBlock, { props: { rows, plain: true } })
    expect(wrapper.findAll('.dr.add')).toHaveLength(0)
    expect(wrapper.findAll('.dr.del')).toHaveLength(0)
    // The fold flattens with everything else, the way the prototype’s plain
    // path re-marks every row: a created file is one hunk and has no fold.
    expect(wrapper.findAll('.dr.gap')).toHaveLength(0)
    expect(wrapper.findAll('.g').map((g) => g.text())).toEqual(['10', '11', '11', '', '30'])
    expect(wrapper.text()).toContain('here')
  })
})
