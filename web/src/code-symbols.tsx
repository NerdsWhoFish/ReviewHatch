import type { ReactNode } from 'react'
import { codeSymbolRanges } from './code-symbol-ranges'
import type { InlineRange } from './diff'
import type { SyntaxToken } from './syntax-language'
import { SyntaxText } from './syntax'

export interface SymbolAnchor {
  element: HTMLButtonElement
  name: string
  lineActions?: Record<string, unknown>[]
}

export function CodeSymbols({ text, tokens, changes, onInspect }: {
  text: string
  tokens?: readonly SyntaxToken[]
  changes?: readonly InlineRange[]
  onInspect?: (column: number, symbol: SymbolAnchor) => void
}) {
  if (!onInspect) return <SyntaxText text={text} tokens={tokens} changes={changes} />
  const symbols = codeSymbolRanges(text, tokens)
  if (!symbols.length) return <SyntaxText text={text} tokens={tokens} changes={changes} />

  function fragment(start: number, end: number) {
    return <SyntaxText text={text} tokens={tokens} changes={changes} start={start} end={end} />
  }

  const parts: ReactNode[] = []
  let offset = 0
  for (const { start, end } of symbols) {
    if (start > offset) parts.push(<span key={offset}>{fragment(offset, start)}</span>)
    const name = text.slice(start, end)
    parts.push(<button key={start} type="button" className="code-symbol" aria-haspopup="dialog" tabIndex={-1}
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
