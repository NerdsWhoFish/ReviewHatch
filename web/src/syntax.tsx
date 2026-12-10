import { useEffect, useState } from 'react'
import type { ReactNode } from 'react'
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

export function SyntaxText({ text, tokens }: { text: string; tokens?: readonly SyntaxToken[] }) {
  if (!tokens?.length) return <>{text}</>
  const parts: ReactNode[] = []
  let column = 0
  for (const token of tokens) {
    if (token.start > column) parts.push(text.slice(column, token.start))
    parts.push(<span className={'syntax-' + token.kind} key={token.start}>{text.slice(token.start, token.end)}</span>)
    column = token.end
  }
  if (column < text.length) parts.push(text.slice(column))
  return <>{parts}</>
}
