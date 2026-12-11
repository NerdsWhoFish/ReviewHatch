import type { ReactNode } from 'react'
import { codeSymbolRanges } from './code-symbol-ranges'
import type { SyntaxToken } from './syntax-language'
import { SyntaxText } from './syntax'

export interface SymbolAnchor {
  element: HTMLButtonElement
  name: string
  lineActions?: Record<string, unknown>[]
}

export function CodeSymbols({ text, tokens, onInspect }: {
  text: string
  tokens?: readonly SyntaxToken[]
  onInspect?: (column: number, symbol: SymbolAnchor) => void
}) {
  if (!onInspect) return <SyntaxText text={text} tokens={tokens} />
  const symbols = codeSymbolRanges(text, tokens)
  if (!symbols.length) return <SyntaxText text={text} tokens={tokens} />

  function fragment(start: number, end: number) {
    const styles = tokens?.filter(token => token.start < end && token.end > start).map(token => ({
      kind: token.kind,
      start: Math.max(start, token.start) - start,
      end: Math.min(end, token.end) - start,
    }))
    return <SyntaxText text={text.slice(start, end)} tokens={styles} />
  }

  const parts: ReactNode[] = []
  let offset = 0
  for (const { start, end } of symbols) {
    if (start > offset) parts.push(<span key={offset}>{fragment(offset, start)}</span>)
    const name = text.slice(start, end)
    parts.push(<button key={start} type="button" className="code-symbol" aria-haspopup="dialog"
      aria-label={'Inspect ' + name} onClick={event => {
        const selection = window.getSelection()
        const container = event.currentTarget.closest('code')
        if (event.detail && selection?.anchorNode && !selection.isCollapsed && container?.contains(selection.anchorNode)) return
        onInspect(start + 1, { element: event.currentTarget, name })
      }}>
      {fragment(start, end)}
    </button>)
    offset = end
  }
  if (offset < text.length) parts.push(<span key={offset}>{fragment(offset, text.length)}</span>)
  return <>{parts}</>
}
