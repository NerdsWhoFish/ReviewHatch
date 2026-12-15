const extensions: Readonly<Record<string, string>> = {
  go: 'go', js: 'javascript', mjs: 'javascript', cjs: 'javascript',
  jsx: 'jsx', ts: 'typescript', mts: 'typescript', cts: 'typescript', tsx: 'tsx',
  py: 'python', sh: 'bash', bash: 'bash', zsh: 'bash', json: 'json',
  yaml: 'yaml', yml: 'yaml', tf: 'hcl', tfvars: 'hcl', tofu: 'hcl', tofuvars: 'hcl', hcl: 'hcl',
  md: 'markdown', markdown: 'markdown', css: 'css',
  html: 'markup', htm: 'markup', xml: 'markup', svg: 'markup',
  sql: 'sql', rs: 'rust', rb: 'ruby', toml: 'toml', java: 'java',
  c: 'c', h: 'c', cpp: 'cpp', cc: 'cpp', cxx: 'cpp', hpp: 'cpp',
  cs: 'csharp', swift: 'swift',
}

export const maxSourceLength = 250_000

export type SyntaxLimit = 'characters' | 'tokens' | 'time'
export type SyntaxResult = { lines?: SyntaxLines; limit?: SyntaxLimit }

export interface SyntaxRequest {
  language: string
  source: string
}

export interface SyntaxToken {
  start: number
  end: number
  kind: string
}

export type SyntaxLines = SyntaxToken[][]

export function syntaxLanguage(path: string): string | undefined {
  const name = path.slice(path.lastIndexOf('/') + 1).toLowerCase()
  if (name === 'dockerfile' || name.startsWith('dockerfile.')) return 'docker'
  if (name === 'gemfile' || name === 'rakefile') return 'ruby'
  const period = name.lastIndexOf('.')
  if (period === -1) return undefined
  const extension = name.slice(period + 1)
  return Object.hasOwn(extensions, extension) ? extensions[extension] : undefined
}
