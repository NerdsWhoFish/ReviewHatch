import { useEffect, useState } from 'react'
import { errorMessage, post, reviewURL } from './review-api'
import type { Location, Navigation, Side } from './review-api'
import { outline } from './navigation-result'

export function FileOutline({ id, revision, path, side, onJump }: {
  id: string; revision: string; path: string; side: Side; onJump: (target: Location) => void
}) {
  const [opened, setOpened] = useState(false)
  const [rows, setRows] = useState<ReturnType<typeof outline>>()
  const [error, setError] = useState('')
  useEffect(() => {
    if (!opened || rows) return
    const abort = new AbortController()
    setError('')
    void post<Navigation>(reviewURL(id) + '/navigate', { revision, path, side, action: 'documentSymbol' }, abort.signal)
      .then(reply => { if (!abort.signal.aborted) setRows(outline(reply.result, path, side)) })
      .catch(cause => { if (!abort.signal.aborted) setError(errorMessage(cause)) })
    return () => abort.abort()
  }, [id, revision, path, side, opened, rows])
  return <details className="file-outline" onToggle={event => setOpened(event.currentTarget.open)}>
    <summary>File outline</summary>
    <p>{path} · {side === 'old' ? 'Before' : 'After'}</p>
    {error ? <p role="alert">{error}</p> : !rows ? <p role="status">Loading symbols…</p>
      : rows.length === 0 ? <p>No symbols in this file.</p>
      : <ul>{rows.map((row, i) => <li key={i} style={{ paddingInlineStart: Math.min(row.depth, 5) * 0.6 + 'rem' }}>
        <button type="button" className="text-button" title={row.detail || row.name} onClick={() => onJump(row.location)}>
          <span>{row.name}</span><small>{row.location.line}</small>
        </button>
      </li>)}</ul>}
  </details>
}
