import type { SyntaxToken } from './syntax-language'

interface SymbolRange {
  start: number
  end: number
}

const literalKinds = new Set(['comment', 'keyword', 'string', 'number', 'operator', 'punctuation'])

export function codeSymbolRanges(text: string, tokens?: readonly SyntaxToken[]): SymbolRange[] {
  if (text.length > 4096) return []
  const symbols: SymbolRange[] = []
  for (const match of text.matchAll(/[$_\p{ID_Start}][$\p{ID_Continue}]*/gu)) {
    const start = match.index
    const end = start + match[0].length
    if (tokens?.some(token => token.start < end && token.end > start && literalKinds.has(token.kind))) continue
    if (symbols.length === 128) return []
    symbols.push({ start, end })
  }
  return symbols
}
