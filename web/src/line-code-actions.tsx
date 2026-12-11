import { useEffect, useRef, useState, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { post, reviewURL } from './review-api'
import type { Location, Navigation } from './review-api'
import type { SymbolAnchor } from './code-symbols'
import { enabledActions } from './navigation-result'

export function LineCodeActions({ container, id, revision, inspect }: {
  container: RefObject<HTMLElement | null>; id: string; revision: string; inspect: (target: Location, anchor: SymbolAnchor) => void
}) {
  const [row, setRow] = useState<HTMLElement | null>(null)
  const [available, setAvailable] = useState<{ row: HTMLElement; location: Location; actions: Record<string, unknown>[] }>()
  const cache = useRef(new WeakMap<HTMLElement, Record<string, unknown>[]>())
  const unsupported = useRef(new Set<string>())

  useEffect(() => {
    const viewport = container.current
    if (!viewport) return
    const controller = new AbortController()
    function select(event: Event) {
      const target = event.target
      setRow(target instanceof Element ? target.closest<HTMLElement>('[data-code-line]') : null)
    }
    const options = { signal: controller.signal }
    viewport.addEventListener('pointerover', select, options)
    viewport.addEventListener('focusin', select, options)
    viewport.addEventListener('pointerleave', () => setRow(null), options)
    return () => controller.abort()
  }, [container])

  useEffect(() => {
    if (!row) return
    const { codePath, codeLine, codeSide } = row.dataset
    if (!codePath || (codeSide !== 'old' && codeSide !== 'new')) return
    const location = { path: codePath, line: Number(codeLine), side: codeSide, column: 0 } satisfies Location
    const fileKey = codeSide + ':' + codePath
    const cached = cache.current.get(row)
    if (cached || unsupported.current.has(fileKey)) {
      setAvailable({ row, location, actions: cached ?? [] })
      return
    }
    // Each probe starts a server. Wait until the pointer settles.
    const abort = new AbortController()
    const timer = window.setTimeout(() => {
      void post<Navigation>(reviewURL(id) + '/navigate', { revision, ...location, action: 'codeAction' }, abort.signal)
        .then(reply => {
          if (abort.signal.aborted) return
          const actions = enabledActions(reply.result)
          if (reply.actions && !reply.actions.includes('codeAction')) unsupported.current.add(fileKey)
          cache.current.set(row, actions)
          setAvailable({ row, location, actions })
        })
        .catch(() => { /* Availability is optional. Leave failed probes retryable. */ })
    }, 350)
    return () => { window.clearTimeout(timer); abort.abort() }
  }, [id, revision, row])

  const mount = available?.row.querySelector('[data-line-actions]')
  return mount && available && available.actions.length > 0 ? createPortal(
    <button className="line-code-actions" type="button" aria-haspopup="dialog"
      aria-label={'Code actions for line ' + available.location.line}
      onClick={event => inspect(available.location, { element: event.currentTarget, name: 'Line ' + available.location.line, lineActions: available.actions })}>
      Actions
    </button>, mount) : null
}
