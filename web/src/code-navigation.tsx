import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { SymbolAnchor } from './code-symbols'
import type { Location, Navigation } from './review-api'
import { errorMessage, post, reviewURL } from './review-api'

const labels: Record<string, string> = {
  definition: 'Definition',
  declaration: 'Declaration',
  typeDefinition: 'Type definition',
  implementation: 'Implementation',
  references: 'References',
  hover: 'Hover information',
  documentSymbol: 'Outline',
  workspaceSymbol: 'Workspace symbols',
  documentHighlight: 'Highlights',
  codeAction: 'Fix previews',
  rename: 'Rename preview',
  inlayHint: 'Inlay hints',
}

function record(value: unknown): Record<string, unknown> | undefined {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
    ? value as Record<string, unknown>
    : undefined
}

function asLocation(value: unknown, side: Location['side']): Location | undefined {
  const item = record(value)
  if (!item) return
  const target = item.path ?? item.targetUri ?? item.uri
  const range = record(item.targetSelectionRange ?? item.range)
  const start = record(range?.start)
  const line = typeof item.line === 'number' ? item.line : typeof start?.line === 'number' ? start.line + 1 : undefined
  const column = typeof item.column === 'number' ? item.column : typeof start?.character === 'number' ? start.character + 1 : 1
  if (typeof target !== 'string' || !line) return
  return { path: target, line, column, side }
}

function resultText(result: unknown): string {
  if (typeof result === 'string') return result
  const item = record(result)
  if (item?.contents !== undefined) {
    return (Array.isArray(item.contents) ? item.contents : [item.contents])
      .map(entry => typeof entry === 'string' ? entry : String(record(entry)?.value ?? ''))
      .filter(Boolean)
      .join('\n\n')
  }
  return JSON.stringify(result, null, 2) ?? ''
}

export function CodeNavigation({ id, revision, initial, symbol, onJump, onClose }: {
  id: string
  revision: string
  initial: Location
  symbol?: SymbolAnchor
  onJump: (location: Location) => void
  onClose: () => void
}) {
  const { path, side, line, column } = initial
  const [actions, setActions] = useState<string[] | null>(null)
  const [action, setAction] = useState('')
  const [newName, setNewName] = useState('')
  const [queryColumn, setQueryColumn] = useState(column)
  const [result, setResult] = useState<unknown>()
  const [done, setDone] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const panel = useRef<HTMLElement>(null)
  const request = useRef<AbortController | null>(null)
  const url = reviewURL(id) + '/navigate'

  useEffect(() => {
    const abort = new AbortController()
    void post<Navigation>(url, { revision, path, side, line, column, action: 'capabilities' }, abort.signal)
      .then((reply) => {
        if (abort.signal.aborted) return
        const available = (reply.actions ?? []).filter(name => Object.hasOwn(labels, name))
        setActions(available)
        setAction(available.includes('definition') ? 'definition' : available[0] ?? '')
      })
      .catch((cause: unknown) => { if (!abort.signal.aborted) setError(errorMessage(cause)) })
    return () => abort.abort()
  }, [url, revision, path, side, line, column])

  useEffect(() => () => request.current?.abort(), [])
  useEffect(() => { panel.current?.focus({ preventScroll: Boolean(symbol) }) }, [symbol])

  function dismiss(restoreFocus: boolean) {
    if (restoreFocus) symbol?.element.focus({ preventScroll: true })
    onClose()
  }

  useLayoutEffect(() => {
    const anchor = symbol?.element
    const popup = panel.current
    if (!anchor || !popup) return

    function align() {
      if (!anchor || !popup) return
      const target = anchor.getBoundingClientRect()
      const viewport = anchor.closest('.review-area')?.getBoundingClientRect()
      if (!anchor.isConnected || (viewport && (target.bottom < viewport.top || target.top > viewport.bottom))) {
        onClose()
        return
      }
      const margin = 8
      const { width, height } = popup.getBoundingClientRect()
      const below = target.bottom + margin
      const above = target.top - height - margin
      const top = below + height > window.innerHeight - margin && above >= margin ? above : below
      popup.style.top = Math.max(margin, Math.min(top, window.innerHeight - height - margin)) + 'px'
      popup.style.left = Math.max(margin, Math.min(target.left, window.innerWidth - width - margin)) + 'px'
    }

    function outside(event: PointerEvent) {
      if (event.target instanceof Node && !popup?.contains(event.target) && !anchor?.contains(event.target)) onClose()
    }

    function escape(event: KeyboardEvent) {
      if (event.key !== 'Escape') return
      event.preventDefault()
      anchor?.focus({ preventScroll: true })
      onClose()
    }

    align()
    const resize = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(align)
    resize?.observe(popup)
    window.addEventListener('resize', align)
    document.addEventListener('scroll', align, true)
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      resize?.disconnect()
      window.removeEventListener('resize', align)
      document.removeEventListener('scroll', align, true)
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [symbol, onClose])

  async function inspect(method: string, character: number) {
    if (!method || busy) return
    const abort = new AbortController()
    request.current = abort
    setBusy(true)
    setError('')
    setDone(false)
    try {
      const reply = await post<Navigation>(url, {
        revision, path, side, line, column: character, action: method,
        ...(method === 'rename' ? { newName: newName.trim() } : {}),
      }, abort.signal)
      if (abort.signal.aborted) return
      setResult(reply.result)
      setDone(true)
    } catch (cause) {
      if (!abort.signal.aborted) setError(errorMessage(cause))
    } finally {
      if (!abort.signal.aborted) setBusy(false)
    }
  }

  function submit(event: React.SubmitEvent) {
    event.preventDefault()
    void inspect(action, symbol ? column : queryColumn)
  }

  const entries = Array.isArray(result) ? result : [result]
  const locations = entries.map(entry => asLocation(entry, side)).filter(entry => entry !== undefined)
  const summary = resultText(result)
  const content = (
    <section className={symbol ? 'tool-panel code-symbol-popup' : 'tool-panel'}
      aria-label={symbol ? 'Code actions for ' + symbol.name : 'Code inspector'} role={symbol ? 'dialog' : undefined}
      ref={panel} tabIndex={-1}>
      <div className="panel-bar">
        <h3>{symbol?.name ?? 'Code inspector'}</h3>
        <button className="quiet-button" type="button" onClick={() => dismiss(true)}>Close</button>
      </div>
      <p className="anchor-label">{path} · {side === 'old' ? 'Before' : 'After'} line {line}</p>
      {actions === null && !error && <p role="status">Checking language-server capabilities…</p>}
      {actions?.length === 0 && <p>No language-server actions are available for this line.</p>}
      {actions && actions.length > 0 && (
        symbol
          ? <>
            <div className="code-symbol-actions">
              {actions.map(name => <button className="quiet-button" type="button" key={name} disabled={busy}
                onClick={() => {
                  setAction(name)
                  if (name === 'rename') {
                    setDone(false)
                    setError('')
                  } else void inspect(name, column)
                }}>{labels[name]}</button>)}
            </div>
            {action === 'rename' && <form className="tool-controls" onSubmit={submit}>
              <label>New name<input value={newName} onChange={event => setNewName(event.target.value)} required /></label>
              <button className="button" type="submit" disabled={busy || !newName.trim()}>Preview rename</button>
            </form>}
            {busy && <p role="status">Inspecting…</p>}
          </>
          : <form className="tool-controls" onSubmit={submit}>
            <label>Action
              <select value={action} onChange={event => { setAction(event.target.value); setDone(false) }}>
                {actions.map(name => <option key={name} value={name}>{labels[name]}</option>)}
              </select>
            </label>
            <label>Column<input type="number" min="1" value={queryColumn} onChange={event => setQueryColumn(Number(event.target.value))} required /></label>
            {action === 'rename' && (
              <label>New name<input value={newName} onChange={event => setNewName(event.target.value)} required /></label>
            )}
            <button className="button" type="submit" disabled={busy}>{busy ? 'Inspecting…' : 'Inspect'}</button>
          </form>
      )}
      {error && <p className="notice" role="alert">{error}</p>}
      {done && (locations.length > 0
        ? <ul className="navigation-results">{locations.map((location, index) => (
          <li key={`${location.path}:${location.line}:${location.column}:${index}`}>
            <button type="button" className="text-button" onClick={() => onJump(location)}>{location.path}:{location.line}:{location.column}</button>
          </li>
        ))}</ul>
        : result == null || entries.length === 0 || !summary
          ? <p role="status">No results in this revision.</p>
          : <pre className="navigation-output">{summary}</pre>)}
    </section>
  )
  return symbol ? createPortal(content, document.body) : content
}
