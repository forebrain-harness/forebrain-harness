import { ref, type Ref } from 'vue'
import { SETI_DARK_MAP, SETI_ICON_DEFS, SETI_LIGHT_MAP } from './setiThemeData'
import '@/assets/seti/seti.css'

export interface SetiFileIcon {
  readonly char: string
  readonly color: string
}

/**
 * Extension → VS Code language id for Seti's `languageIds` table (the common
 * languages Seti maps by language rather than file extension). Extensions with
 * an explicit entry in Seti's fileExtensions match there first.
 */
const EXT_LANGUAGE: Readonly<Record<string, string>> = {
  ts: 'typescript', mts: 'typescript', cts: 'typescript', tsx: 'typescriptreact',
  js: 'javascript', mjs: 'javascript', cjs: 'javascript', jsx: 'javascriptreact',
  json: 'json', jsonl: 'jsonl', map: 'json',
  md: 'markdown', markdown: 'markdown',
  html: 'html', htm: 'html',
  css: 'css', less: 'less', scss: 'scss', sass: 'sass',
  yml: 'yaml', yaml: 'yaml',
  go: 'go', py: 'python', rb: 'ruby', rs: 'rust',
  java: 'java', cs: 'csharp', fs: 'fsharp', swift: 'swift', dart: 'dart',
  c: 'c', h: 'c', cpp: 'cpp', cc: 'cpp', cxx: 'cpp', hpp: 'cpp', hxx: 'cpp',
  kt: 'kotlin', kts: 'kotlin', lua: 'lua', r: 'r', jl: 'julia',
  php: 'php', pl: 'perl', sh: 'shellscript', bash: 'shellscript', zsh: 'shellscript',
  ps1: 'powershell', bat: 'bat', cmd: 'bat',
  sql: 'sql', hs: 'haskell', lhs: 'haskell', ex: 'elixir', clj: 'clojure',
  elm: 'elm', ml: 'ocaml', groovy: 'groovy', gradle: 'gradle', tex: 'tex',
  dockerfile: 'dockerfile', env: 'dotenv',
}

const SORTED_EXT_KEYS: Record<'dark' | 'light', readonly string[]> = {
  dark: Object.keys(SETI_DARK_MAP.fileExtensions).sort((a, b) => b.length - a.length),
  light: Object.keys(SETI_LIGHT_MAP.fileExtensions).sort((a, b) => b.length - a.length),
}

/** Bounded lookup cache: icon choice depends only on (dark, filename). */
const lookupCache = new Map<string, SetiFileIcon>()

/**
 * Resolves one filename with VS Code's icon-theme order for Seti:
 * exact fileNames → longest matching fileExtensions suffix (so `x.js.map`
 * beats `.map` via `js.map`) → languageIds (via extension language) → default.
 */
export function setiIconForFile(name: string, dark: boolean): SetiFileIcon {
  const cacheKey = `${dark ? 1 : 0}:${name}`
  const hit = lookupCache.get(cacheKey)
  if (hit) return hit

  const table = dark ? SETI_DARK_MAP : SETI_LIGHT_MAP
  const variant = dark ? 'dark' : 'light'
  const base = (name.trim().split(/[\\/]/).pop() ?? '').toLowerCase()

  let defKey: string | undefined = base ? table.fileNames[base] : undefined
  if (!defKey && base) {
    for (const ext of SORTED_EXT_KEYS[variant]) {
      if (base.endsWith('.' + ext)) {
        defKey = table.fileExtensions[ext]
        break
      }
    }
  }
  if (!defKey && base) {
    const dot = base.lastIndexOf('.')
    const ext = dot >= 0 ? base.slice(dot + 1) : ''
    const lang = EXT_LANGUAGE[ext]
    if (lang) defKey = table.languageIds[lang]
  }
  if (!defKey) defKey = table.file

  const def = SETI_ICON_DEFS[defKey] ?? SETI_ICON_DEFS[table.file]
  const result: SetiFileIcon = { char: def?.char ?? '', color: def?.color ?? '#d4d7d6' }
  if (lookupCache.size >= 500) {
    const oldest = lookupCache.keys().next().value
    if (oldest !== undefined) lookupCache.delete(oldest)
  }
  lookupCache.set(cacheKey, result)
  return result
}

/** Reactive `html.dark` flag (webview host pushes theme via html.dark; web's
 *  chat surface stays light). One shared MutationObserver for all rows. */
const darkClassRef = ref(typeof document !== 'undefined' && document.documentElement.classList.contains('dark'))
let observerStarted = false

export function useSetiDark(): Readonly<Ref<boolean>> {
  if (typeof document !== 'undefined') {
    darkClassRef.value = document.documentElement.classList.contains('dark')
  }
  if (!observerStarted && typeof MutationObserver !== 'undefined' && typeof document !== 'undefined') {
    observerStarted = true
    const obs = new MutationObserver(() => {
      darkClassRef.value = document.documentElement.classList.contains('dark')
    })
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
  }
  return darkClassRef
}
