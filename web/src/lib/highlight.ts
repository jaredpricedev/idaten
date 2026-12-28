// Syntax highlighting, loaded the first time a code block with a known language appears.
import { create } from 'zustand'
import type { HLJSApi, LanguageFn } from 'highlight.js'

export const useHighlight = create<{ hljs: HLJSApi | null }>(() => ({ hljs: null }))
const alias: Record<string, string> = { sh: 'bash', shell: 'bash', zsh: 'bash', console: 'bash', yml: 'yaml', js: 'javascript', jsx: 'javascript', ts: 'typescript', tsx: 'typescript', py: 'python', golang: 'go', toml: 'ini', conf: 'ini', cfg: 'ini', html: 'xml', svg: 'xml', docker: 'dockerfile', containerfile: 'dockerfile', postgres: 'pgsql', postgresql: 'pgsql', psql: 'pgsql', patch: 'diff', rs: 'rust', ps1: 'powershell', make: 'makefile', md: 'markdown', logs: 'accesslog', rb: 'ruby', kt: 'kotlin', cs: 'csharp', 'c++': 'cpp', h: 'c', jsonc: 'json', groovy: 'groovy', jenkinsfile: 'groovy', promql: 'pgsql' }
const load: Record<string, () => Promise<{ default: LanguageFn }>> = {
  bash: () => import('highlight.js/lib/languages/bash'), yaml: () => import('highlight.js/lib/languages/yaml'), json: () => import('highlight.js/lib/languages/json'), go: () => import('highlight.js/lib/languages/go'),
  python: () => import('highlight.js/lib/languages/python'), javascript: () => import('highlight.js/lib/languages/javascript'), typescript: () => import('highlight.js/lib/languages/typescript'), sql: () => import('highlight.js/lib/languages/sql'),
  pgsql: () => import('highlight.js/lib/languages/pgsql'), diff: () => import('highlight.js/lib/languages/diff'), dockerfile: () => import('highlight.js/lib/languages/dockerfile'), ini: () => import('highlight.js/lib/languages/ini'),
  xml: () => import('highlight.js/lib/languages/xml'), css: () => import('highlight.js/lib/languages/css'), java: () => import('highlight.js/lib/languages/java'), rust: () => import('highlight.js/lib/languages/rust'),
  nginx: () => import('highlight.js/lib/languages/nginx'), makefile: () => import('highlight.js/lib/languages/makefile'), markdown: () => import('highlight.js/lib/languages/markdown'), http: () => import('highlight.js/lib/languages/http'),
  powershell: () => import('highlight.js/lib/languages/powershell'), properties: () => import('highlight.js/lib/languages/properties'), accesslog: () => import('highlight.js/lib/languages/accesslog'), ruby: () => import('highlight.js/lib/languages/ruby'),
  groovy: () => import('highlight.js/lib/languages/groovy'), kotlin: () => import('highlight.js/lib/languages/kotlin'), csharp: () => import('highlight.js/lib/languages/csharp'), cpp: () => import('highlight.js/lib/languages/cpp'), c: () => import('highlight.js/lib/languages/c'),
}
const LABEL: Record<string, string> = { bash: 'Shell', yaml: 'YAML', json: 'JSON', go: 'Go', python: 'Python', javascript: 'JavaScript', typescript: 'TypeScript', sql: 'SQL', pgsql: 'PostgreSQL', diff: 'Diff', dockerfile: 'Dockerfile', ini: 'INI', xml: 'XML', css: 'CSS', java: 'Java', rust: 'Rust', nginx: 'nginx', makefile: 'Makefile', markdown: 'Markdown', http: 'HTTP', powershell: 'PowerShell', properties: 'Properties', accesslog: 'Log', ruby: 'Ruby', groovy: 'Groovy', kotlin: 'Kotlin', csharp: 'C#', cpp: 'C++', c: 'C' }
export const languages = Object.entries(LABEL).map(([id, label]) => ({ id, label }))
const canon = (l: string) => { l = l.toLowerCase(); return Object.hasOwn(alias, l) ? alias[l] : l }
export const languageLabel = (l: string) => (l.toLowerCase() === 'toml' ? 'TOML' : Object.hasOwn(LABEL, canon(l)) ? LABEL[canon(l)] : l)

const busy = new Set<string>()
/** Highlighted HTML, or null while the language loads (subscribers of useHighlight are told when it is ready) or when it is unknown. */
export function highlight(code: string, lang: string): string | null {
  const l = canon(lang); if (!Object.hasOwn(load, l) || code.length > 60000) return null
  const { hljs } = useHighlight.getState()
  if (hljs?.getLanguage(l)) return hljs.highlight(code, { language: l, ignoreIllegals: true }).value
  if (!busy.has(l)) { busy.add(l); void Promise.all([import('highlight.js/lib/core'), load[l]()]).then(([core, def]) => { core.default.registerLanguage(l, def.default); useHighlight.setState({ hljs: Object.assign(Object.create(core.default), {}) as HLJSApi }) }).catch(() => busy.delete(l)) }
  return null
}
