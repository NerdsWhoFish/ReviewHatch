import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { errorMessage, post, reviewURL } from './review-api'
import type { Location, Navigation, Side } from './review-api'
import { outline, outlineKind } from './navigation-result'

export function FileOutline({ id, revision, path, side, visible, selection, onJump }: {
  id: string
  revision: string
  path: string
  side: Side
  visible: boolean
  selection: Location | null
  onJump: (target: Location) => void
}) {
  const [opened, setOpened] = useState(true)
  const [attempt, setAttempt] = useState(0)
  const cache = useRef(new Map<string, ReturnType<typeof outline>>())
  const [response, setResponse] = useState<{ key: string; rows?: ReturnType<typeof outline>; error?: string }>()
  const key = JSON.stringify([id, revision, side, path])
  const rows = cache.current.get(key) ?? (response?.key === key ? response.rows : undefined)
  const error = response?.key === key ? response.error : undefined

  useEffect(() => {
    if (!visible || !opened || cache.current.has(key)) return
    const abort = new AbortController()
    // Scrolling past a file should not cold-start its language server.
    const timer = window.setTimeout(() => {
      void post<Navigation>(reviewURL(id) + '/navigate', { revision, path, side, action: 'documentSymbol' }, abort.signal)
        .then(reply => {
          if (abort.signal.aborted) return
          const symbols = outline(reply.result, path, side)
          cache.current.set(key, symbols)
          setResponse({ key, rows: symbols })
        })
        .catch(cause => { if (!abort.signal.aborted) setResponse({ key, error: errorMessage(cause) }) })
    }, 120)
    return () => { window.clearTimeout(timer); abort.abort() }
  }, [attempt, id, key, opened, path, revision, side, visible])

  if (!visible) return null
  return <section className="file-outline" aria-label="File outline">
    <h3><button type="button" className="outline-toggle" aria-expanded={opened} aria-controls="review-outline-list"
      onClick={() => setOpened(!opened)}>
      <span className="review-tree-chevron" aria-hidden="true" />File outline
      {rows && <span className="outline-count" aria-label={rows.length + ' symbols'}>{rows.length}</span>}
    </button></h3>
    <div id="review-outline-list" hidden={!opened}>
      <div className="outline-file"><code title={path}>{path.split('/').at(-1)}</code><span>{side === 'old' ? 'Before' : 'After'}</span></div>
      {error ? <div className="outline-status" role="status">
        {error} <button type="button" onClick={() => { setResponse(undefined); setAttempt(value => value + 1) }}>Retry</button>
      </div> : !rows ? <p className="outline-status" role="status">Loading symbols…</p>
        : !rows.length ? <p className="outline-status">No symbols in this file.</p>
        : <ul className="outline-symbols" style={{ '--outline-min-rows': Math.min(rows.length, 4) } as CSSProperties}>{rows.map((row, index) => {
          const kind = outlineKind(row.kind)
          const target = row.location
          const active = selection?.path === target.path && selection.side === target.side &&
            selection.line === target.line && selection.column === target.column
          return <li key={index}>
            <button type="button" className="outline-symbol" aria-current={active ? 'location' : undefined} data-nested={row.depth > 0 || undefined}
              style={{ '--outline-depth': Math.min(4, row.depth) } as CSSProperties}
              aria-label={kind.label + ' ' + row.name + ', line ' + target.line}
              title={[kind.label + ' ' + row.name, row.detail, 'Line ' + target.line].filter(Boolean).join(' · ')}
              onClick={() => onJump(target)}>
              <span className="outline-kind" data-tone={kind.tone} aria-hidden="true">{kind.mark}</span>
              <span className="outline-name">{row.name}</span>
              <span className="outline-line" aria-hidden="true">L{target.line}</span>
            </button>
          </li>
        })}</ul>}
    </div>
  </section>
}
