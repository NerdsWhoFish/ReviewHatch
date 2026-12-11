import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { SymbolAnchor } from './code-symbols'
import type { Location, Navigation } from './review-api'
import { errorMessage, post, reviewURL } from './review-api'
import { enabledActions, hoverBlocks, locations } from './navigation-result'
import { WorkspacePreview } from './navigation-preview'

const labels: Record<string, string> = {
  definition: 'Go to definition',
  typeDefinition: 'Go to type definition',
  implementation: 'Implementations',
  references: 'Find references',
  hover: 'Type information',
  codeAction: 'Code actions',
  rename: 'Preview rename',
}

export function CodeNavigation({ id, revision, initial, symbol, onJump, onClose }: {
  id: string
  revision: string
  initial: Location
  symbol: SymbolAnchor
  onJump: (location: Location) => void
  onClose: () => void
}) {
  const { path, side, line, column } = initial
  const [actions, setActions] = useState<string[] | null>(null)
  const [action, setAction] = useState(symbol.lineActions ? 'codeAction' : '')
  const [newName, setNewName] = useState('')
  const [result, setResult] = useState<unknown>(symbol.lineActions)
  const [done, setDone] = useState(!!symbol.lineActions)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [expandedAction, setExpandedAction] = useState<number | null>(null)
  const panel = useRef<HTMLElement>(null)
  const actionRequest = useRef<AbortController | null>(null)
  const previousAction = useRef('')
  const close = useRef(onClose)
  const url = reviewURL(id) + '/navigate'
  const title = symbol.name

  useEffect(() => { close.current = onClose }, [onClose])

  useEffect(() => {
    if (symbol.lineActions) return
    const abort = new AbortController()
    void post<Navigation>(url, { revision, path, side, action: 'capabilities' }, abort.signal)
      .then(reply => {
        if (!abort.signal.aborted) setActions((reply.actions ?? []).filter(name =>
          Object.hasOwn(labels, name) && name !== 'codeAction'))
      })
      .catch((cause: unknown) => { if (!abort.signal.aborted) setError(errorMessage(cause)) })
    return () => abort.abort()
  }, [url, revision, path, side, symbol.lineActions])

  useEffect(() => () => actionRequest.current?.abort(), [])

  function dismiss(restoreFocus: boolean) {
    if (restoreFocus) symbol.element.focus({ preventScroll: true })
    close.current()
  }

  useLayoutEffect(() => {
    const anchor = symbol.element
    const popup = panel.current
    if (!anchor || !popup) return

    function align() {
      if (!anchor || !popup) return
      const target = anchor.getBoundingClientRect()
      const viewport = anchor.closest('.review-area')?.getBoundingClientRect()
      if (!anchor.isConnected || (viewport && (target.bottom < viewport.top || target.top > viewport.bottom))) {
        close.current()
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
      if (event.target instanceof Node && !popup?.contains(event.target) && !anchor?.contains(event.target)) close.current()
    }

    function escape(event: KeyboardEvent) {
      if (event.key !== 'Escape') return
      event.preventDefault()
      anchor?.focus({ preventScroll: true })
      close.current()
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
  }, [symbol])

  useLayoutEffect(() => {
    const popup = panel.current
    if (!popup) return
    const firstAction = popup.querySelector<HTMLButtonElement>('[role=menuitem]')
    const lastAction = previousAction.current && popup.querySelector<HTMLButtonElement>('[data-code-action="' + previousAction.current + '"]')
    const control = action
      ? popup.querySelector<HTMLElement>(action === 'rename' ? 'input' : symbol.lineActions ? '.code-menu-close' : '.code-menu-back')
      : lastAction || firstAction || popup
    control?.focus({ preventScroll: true })
  }, [action, actions, symbol.lineActions])

  async function inspect(method: string) {
    const abort = new AbortController()
    actionRequest.current?.abort()
    actionRequest.current = abort
    setBusy(true)
    setError('')
    setDone(false)
    try {
      const reply = await post<Navigation>(url, {
        revision, path, side, line, column, action: method,
        ...(method === 'rename' ? { newName: newName.trim() } : {}),
      }, abort.signal)
      if (abort.signal.aborted) return
      if (method === 'definition') {
        const targets = locations(reply.result, side)
        if (targets.length === 1) {
          onJump(targets[0])
          return
        }
      }
      setResult(reply.result)
      setDone(true)
    } catch (cause) {
      if (!abort.signal.aborted) setError(errorMessage(cause))
    } finally {
      if (!abort.signal.aborted) setBusy(false)
    }
  }

  function pick(method: string) {
    previousAction.current = method
    setAction(method)
    if (method !== 'rename') void inspect(method)
  }

  function back() {
    actionRequest.current?.abort()
    setAction('')
    setDone(false)
    setBusy(false)
    setError('')
  }

  function menuKeys(event: React.KeyboardEvent<HTMLDivElement>) {
    const items = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('[role=menuitem]'))
    const index = items.findIndex(item => item === document.activeElement)
    const last = items.length - 1
    let next: number
    switch (event.key) {
      case 'ArrowDown': next = (index + 1) % items.length; break
      case 'ArrowUp': next = index <= 0 ? last : index - 1; break
      case 'Home': next = 0; break
      case 'End': next = last; break
      default: return
    }
    event.preventDefault()
    items[next]?.focus()
  }

  const targets = locations(result, side)
  const hover = action === 'hover' ? hoverBlocks(result) : []
  const panelClasses = 'tool-panel code-symbol-popup' + (action ? ' code-symbol-result' : '')
  return createPortal(
    <section className={panelClasses} role="dialog" aria-label={'Actions for ' + title}
      ref={panel} tabIndex={-1}
      onBlur={event => {
        if (event.relatedTarget instanceof Node && !event.currentTarget.contains(event.relatedTarget) &&
          !symbol.element.contains(event.relatedTarget)) dismiss(false)
      }}>
      <div className="code-menu-heading">
        {action && !symbol.lineActions && <button type="button" className="text-button code-menu-back" aria-label="Back to code actions" onClick={back}>‹</button>}
        <div><h3>{action ? labels[action] : title}</h3>
          <p>{side === 'old' ? 'Before' : 'After'} · Line {line}</p></div>
        <button className="text-button code-menu-close" type="button" aria-label="Close code actions" onClick={() => dismiss(true)}>×</button>
      </div>
      {!action && actions && actions.length > 0 && (
        <div className="code-symbol-actions" role="menu" aria-label="Language server actions" onKeyDown={menuKeys}>
          {actions.map(name => <button type="button" className="code-menu-action" role="menuitem" key={name}
            data-code-action={name} onClick={() => pick(name)}>
            <span>{labels[name]}</span><span aria-hidden="true">›</span>
          </button>)}
        </div>
      )}
      {!action && actions === null && !error && <p role="status">Loading code actions…</p>}
      {!action && actions?.length === 0 && <p>No code actions are available here.</p>}
      {action === 'rename' && <form className="tool-controls" onSubmit={event => { event.preventDefault(); void inspect(action) }}>
        <label>New name<input value={newName} onChange={event => setNewName(event.target.value)} required /></label>
        <button className="button" type="submit" disabled={busy || !newName.trim()}>Preview rename</button>
      </form>}
      {busy && <p role="status">Loading {labels[action].toLowerCase()}…</p>}
      {error && <p className="notice" role="alert">{error}</p>}
      {done && (action === 'rename'
        ? <WorkspacePreview value={result} source={{ id, revision, side }} />
        : action === 'codeAction'
        ? <div className="line-action-previews">{enabledActions(result).map((item, index) => <div key={index}>
          <button className="text-button" type="button" aria-expanded={expandedAction === index}
            onClick={() => setExpandedAction(expandedAction === index ? null : index)}>{String(item.title)}</button>
          {expandedAction === index && <WorkspacePreview value={item.edit} source={{ id, revision, side }} />}
        </div>)}</div>
        : hover.length ? <div className="hover-result">{hover.map((block, i) => block.code
          ? <pre key={i}>{block.text}</pre> : <p key={i}>{block.text}</p>)}</div>
        : targets.length > 0
        ? <ul className="navigation-results">{targets.map((location, index) => (
          <li key={[location.path, location.line, location.column, index].join(':')}>
            <button type="button" className="text-button" onClick={() => onJump(location)}>{[location.path, location.line, location.column].join(':')}</button>
          </li>
        ))}</ul>
        : <p role="status">No results in this revision.</p>)}
    </section>,
    document.body,
  )
}
