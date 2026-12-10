import { useEffect, useId, useRef, useState } from 'react'
import type { KeyboardEvent, ReactNode } from 'react'
import type { Mode, Session } from './review-api'
import { errorMessage, post } from './review-api'

const modes = [['blocking', 'Blocking'], ['non-blocking', 'Non-blocking']] as const

export function SessionMenu({ session, label, onRefresh, onClose, children }: {
  session: Session
  label: string
  onRefresh: () => void
  onClose: (session: Session) => void
  children?: ReactNode
}) {
  const id = useId()
  const popup = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const invoker = useRef<HTMLElement>(null)
  const placement = useRef<{ x: number; y: number } | null>(null)
  const [open, setOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  function align() {
    const menu = popup.current
    const from = invoker.current
    if (!menu || !from || !menu.matches(':popover-open')) return
    const anchor = from.getBoundingClientRect()
    const { width, height } = menu.getBoundingClientRect()
    const margin = 8
    const x = placement.current?.x ?? anchor.right - width
    const y = placement.current?.y ?? anchor.bottom + 4
    const bottom = window.innerHeight - margin
    const above = (placement.current?.y ?? anchor.top) - height - 4
    menu.style.left = Math.max(margin, Math.min(x, document.documentElement.clientWidth - width - margin)) + 'px'
    menu.style.top = Math.max(margin, Math.min(y + height > bottom && above >= margin ? above : y, bottom - height)) + 'px'
  }

  useEffect(() => {
    const menu = popup.current
    if (!menu) return
    function toggled() {
      setOpen(menu?.matches(':popover-open') ?? false)
    }
    menu.addEventListener('toggle', toggled)
    return () => menu.removeEventListener('toggle', toggled)
  }, [])

  useEffect(() => {
    if (!open || !popup.current) return
    const resize = new ResizeObserver(align)
    resize.observe(popup.current)
    window.addEventListener('resize', align)
    document.addEventListener('scroll', align, true)
    return () => {
      resize.disconnect()
      window.removeEventListener('resize', align)
      document.removeEventListener('scroll', align, true)
    }
  }, [open])

  function dismiss(restore: boolean) {
    if (popup.current?.matches(':popover-open')) popup.current.hidePopover()
    if (restore) invoker.current?.focus({ preventScroll: true })
  }

  function show(from: HTMLElement, point: { x: number; y: number } | null = null, last = false) {
    const menu = popup.current
    if (!menu) return
    invoker.current = from
    placement.current = point
    setError('')
    if (!menu.matches(':popover-open')) menu.showPopover({ source: from })
    align()
    const items = menu.querySelectorAll<HTMLButtonElement>('button[role]')
    items[last ? items.length - 1 : 0]?.focus({ preventScroll: true })
  }

  function menuKeys(event: KeyboardEvent<HTMLDivElement>) {
    const items = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('button[role]')]
    const index = items.findIndex(item => item === document.activeElement)
    switch (event.key) {
      case 'ArrowDown':
        items[(index + 1) % items.length]?.focus()
        break
      case 'ArrowUp':
        items[(index + items.length - 1) % items.length]?.focus()
        break
      case 'Home':
        items[0]?.focus()
        break
      case 'End':
        items.at(-1)?.focus()
        break
      case 'Tab':
        dismiss(true)
        return
      case 'Escape':
        dismiss(true)
        event.stopPropagation()
        break
      default:
        return
    }
    event.preventDefault()
  }

  async function changeMode(mode: Mode) {
    if (saving) return
    if (mode === session.mode) {
      dismiss(true)
      return
    }
    setSaving(true)
    setError('')
    try {
      await post('/api/sessions/' + encodeURIComponent(session.id) + '/mode', { mode })
      onRefresh()
      if (popup.current?.matches(':popover-open')) dismiss(true)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className={children ? 'rail-session-row' : 'mobile-session-menu'}
      onContextMenu={event => {
        if (!(event.target instanceof Element) || popup.current?.contains(event.target)) return
        const from = event.target.closest('a,button') ?? trigger.current
        if (!(from instanceof HTMLElement)) return
        event.preventDefault()
        show(from, event.clientX || event.clientY ? { x: event.clientX, y: event.clientY } : null)
      }}
      onKeyDown={event => {
        if (event.key !== 'ContextMenu' && !(event.shiftKey && event.key === 'F10')) return
        if (!(event.target instanceof HTMLElement) || popup.current?.contains(event.target)) return
        event.preventDefault()
        show(event.target)
      }}>
      {children}
      <button type="button" className="session-menu-trigger" ref={trigger}
        aria-label={'Actions for ' + label} aria-haspopup="menu" aria-expanded={open} aria-controls={id}
        title="Session actions" onClick={event => open ? dismiss(true) : show(event.currentTarget)}
        onKeyDown={event => {
          if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
          event.preventDefault()
          show(event.currentTarget, null, event.key === 'ArrowUp')
        }}>
        <span aria-hidden="true">···</span>
      </button>
      <div className="session-menu" popover="auto" ref={popup}>
        <div role="menu" aria-label={'Actions for ' + label} id={id} onKeyDown={menuKeys}>
          <div role="group" aria-label="Review mode">
            <p aria-hidden="true" className="session-menu-heading">Review mode</p>
            {modes.map(([mode, name]) => (
              <button type="button" tabIndex={-1} role="menuitemradio" aria-checked={mode === session.mode} key={mode}
                aria-disabled={saving || undefined} onClick={() => void changeMode(mode)}>
                <span aria-hidden="true" className="session-menu-mark">{mode === session.mode ? '✓' : ''}</span>{name}
              </button>
            ))}
          </div>
          <div role="separator" className="session-menu-divider" />
          <button type="button" tabIndex={-1} className="session-menu-close" role="menuitem" aria-disabled={saving || undefined}
            onClick={() => {
              if (saving) return
              dismiss(true)
              onClose(session)
            }}>
            <span aria-hidden="true" className="session-menu-mark">×</span>Close session
          </button>
        </div>
        {saving && <p role="status" className="session-menu-status">Saving review mode…</p>}
        {error && <p role="alert" className="notice">{error}</p>}
      </div>
    </div>
  )
}
