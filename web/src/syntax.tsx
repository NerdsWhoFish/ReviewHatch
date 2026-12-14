import { useEffect, useState } from 'react'
import type { ReactNode } from 'react'
import type { InlineRange } from './diff'
import { maxSourceLength, syntaxLanguage } from './syntax-language'
import type { SyntaxLines, SyntaxRequest, SyntaxToken } from './syntax-language'
import { captureError } from './telemetry'
import './syntax.css'

const workerTimeLimit = 3_000
let pendingSyntax = Promise.resolve()

function runWorker(input: SyntaxRequest, signal: AbortSignal): Promise<SyntaxLines | undefined> {
  if (signal.aborted) return Promise.resolve(undefined)
  return new Promise(resolve => {
    let worker: Worker
    try {
      worker = new Worker(new URL('./syntax.worker.ts', import.meta.url), { type: 'module' })
    } catch {
      captureError(new Error('Syntax worker could not start'), 'syntax.highlight')
      resolve(undefined)
      return
    }
    const stop = () => finish()
    const timer = setTimeout(() => fail('Syntax worker timed out'), workerTimeLimit)

    function finish(lines?: SyntaxLines) {
      clearTimeout(timer)
      signal.removeEventListener('abort', stop)
      worker.terminate()
      resolve(lines)
    }

    function fail(message: string) {
      captureError(new Error(message), 'syntax.highlight')
      finish()
    }

    signal.addEventListener('abort', stop, { once: true })
    worker.onmessage = (event: MessageEvent<SyntaxLines | null>) => {
      if (event.data === null) fail('Syntax worker could not tokenize source')
      else finish(event.data)
    }
    worker.onerror = () => fail('Syntax worker failed')
    try {
      worker.postMessage(input)
    } catch {
      fail('Syntax worker could not accept its input')
    }
  })
}

export function useSyntax(path: string, source: string | null | undefined, enabled = true) {
  const [result, setResult] = useState<{ path: string; source: string; lines: SyntaxLines }>()
  useEffect(() => {
    const language = syntaxLanguage(path)
    if (!enabled || !language || !source || source.length > maxSourceLength) return
    const controller = new AbortController()
    // Scrolling into many files should not start a worker for each file at once.
    const job = pendingSyntax.then(() => runWorker({ language, source }, controller.signal))
    pendingSyntax = job.then(() => undefined)
    void job.then(lines => {
      if (!controller.signal.aborted && lines) setResult({ path, source, lines })
    })
    return () => controller.abort()
  }, [path, source, enabled])
  return enabled && result?.path === path && result.source === source ? result.lines : undefined
}

export function SyntaxText({ text, tokens, changes, start = 0, end = text.length }: {
  text: string
  tokens?: readonly SyntaxToken[]
  changes?: readonly InlineRange[]
  start?: number
  end?: number
}) {
  let tokenIndex = 0
  function syntaxPart(from: number, to: number): ReactNode {
    if (!tokens?.length) return text.slice(from, to)
    const parts: ReactNode[] = []
    let column = from
    while (tokenIndex < tokens.length && tokens[tokenIndex].start < to) {
      const token = tokens[tokenIndex]
      if (token.end > column) {
        const left = Math.max(column, token.start)
        const right = Math.min(to, token.end)
        if (left > column) parts.push(text.slice(column, left))
        parts.push(<span className={'syntax-' + token.kind} key={left}>{text.slice(left, right)}</span>)
        column = right
      }
      if (token.end > to) break
      tokenIndex++
    }
    if (column < to) parts.push(text.slice(column, to))
    return parts
  }

  if (!changes?.length) return <>{syntaxPart(start, end)}</>
  const parts: ReactNode[] = []
  let column = start
  for (const change of changes) {
    const left = Math.max(start, change.start)
    const right = Math.min(end, change.end)
    if (left >= right) continue
    if (left > column) parts.push(syntaxPart(column, left))
    parts.push(<span className="diff-change" key={left}>{syntaxPart(left, right)}</span>)
    column = right
  }
  if (column < end) parts.push(syntaxPart(column, end))
  return <>{parts}</>
}
