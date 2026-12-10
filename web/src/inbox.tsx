import { useEffect, useRef, useState } from 'react'
import type { Ref } from 'react'
import type { Item, Mode, Session } from './review-api'
import { errorMessage, post, statusTitle } from './review-api'
import codexMark from './provider-marks/codex.svg'

const reviewTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const nameOrder = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true })

export function compareSessions(a: Session, b: Session) {
  return nameOrder.compare(a.name || a.agent, b.name || b.agent) || a.id.localeCompare(b.id)
}

export function inboxLink(session?: string | null, review?: string | null): string {
  const params = new URLSearchParams()
  if (session) params.set('session', session)
  if (review) params.set('review', review)
  return params.size ? '#' + params : '#inbox'
}

interface SessionLabel {
  name: string
  suffix?: string
}

export function sessionLabels(sessions: Session[]): ReadonlyMap<string, SessionLabel> {
  const groups = new Map<string, Session[]>()
  for (const session of sessions) {
    const name = session.name || session.agent
    const group = groups.get(name) ?? []
    group.push(session)
    groups.set(name, group)
  }
  const labels = new Map<string, SessionLabel>()
  for (const [name, group] of groups) {
    let length = 5
    if (group.length > 1) {
      while (new Set(group.map(session => session.id.slice(-length))).size < group.length) length++
    }
    for (const session of group) {
      labels.set(session.id, { name, suffix: group.length > 1 ? session.id.slice(-length) : undefined })
    }
  }
  return labels
}

export function formatSessionLabel(label: SessionLabel | undefined): string | undefined {
  if (!label) return undefined
  return label.suffix ? label.name + ' · ' + label.suffix : label.name
}

function ProviderMark({ agent }: { agent: string }) {
  if (agent === 'codex') return <img className="rail-icon provider-mark" src={codexMark} alt="Codex" />
  const provider = agent === 'claude' ? 'Claude Code' : agent
  return <span className="rail-icon session-icon" role="img" aria-label={provider} title={provider} />
}

interface InboxNavigation {
  sessions: Session[]
  labels: ReadonlyMap<string, SessionLabel>
  waiting: ReadonlyMap<string, number>
  activeSession: Session | undefined
  totalWaiting: number
  onCloseSession: (session: Session) => void
}

export function InboxSidebar({ sessions, labels, activeSession, waiting, totalWaiting, onCloseSession }: InboxNavigation) {
  return (
    <nav className="inbox-rail" aria-label="Review inbox">
      <div className="rail-home">
        <a className="rail-link" aria-current={!activeSession ? 'page' : undefined} href={inboxLink()}>
          <span className="rail-icon inbox-icon" aria-hidden="true" />
          <span className="rail-name">Inbox</span>
          {totalWaiting > 0 && <span className="rail-count" aria-label={totalWaiting + ' waiting'}>{totalWaiting}</span>}
        </a>
      </div>
      <div className="rail-sessions">
        <h2>Agent sessions</h2>
        <ul className="rail-list">
          {sessions.map(session => {
            const label = labels.get(session.id)
            const count = waiting.get(session.id) ?? 0
            return <li className="rail-session-row" key={session.id}>
              <a className="rail-link" aria-current={session.id === activeSession?.id ? 'page' : undefined}
                href={inboxLink(session.id)} title={formatSessionLabel(label)}>
                <ProviderMark agent={session.agent} />
                <span className="rail-name">{label?.name}</span>
                {label?.suffix && <span className="rail-suffix">{label.suffix}</span>}
                {count > 0 && <span className="rail-count" aria-label={count + ' waiting'}>{count}</span>}
              </a>
              <button type="button" className="rail-close" aria-label={'Close session ' + formatSessionLabel(label)}
                title="Close session" onClick={() => onCloseSession(session)}>×</button>
            </li>
          })}
        </ul>
      </div>
    </nav>
  )
}

export function ConfirmCloseSession({ session, label, onDismiss, onClosed }: {
  session: Session
  label: string
  onDismiss: () => void
  onClosed: () => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    const panel = dialog.current
    if (panel && !panel.open) panel.showModal()
  }, [])

  function dismiss() {
    dialog.current?.close()
    onDismiss()
  }

  async function closeSession() {
    if (saving) return
    setSaving(true)
    setError('')
    try {
      await post('/api/sessions/' + encodeURIComponent(session.id) + '/close', {})
      dialog.current?.close()
      onClosed()
    } catch (cause) {
      setError(errorMessage(cause))
      setSaving(false)
    }
  }

  return (
    <dialog className="session-dialog" ref={dialog} aria-labelledby="close-session-title"
      onCancel={event => { event.preventDefault(); if (!saving) dismiss() }}>
      <h2 id="close-session-title">Close {label}?</h2>
      <p>The session will return when the agent submits another review. Any review already waiting stays in the Inbox.</p>
      {error && <p className="notice" role="alert">{error}</p>}
      <div className="dialog-actions">
        <button className="quiet-button" type="button" autoFocus disabled={saving} onClick={dismiss}>Cancel</button>
        <button className="button" type="button" disabled={saving} onClick={() => void closeSession()}>
          {saving ? 'Closing…' : 'Close session'}
        </button>
      </div>
    </dialog>
  )
}

export function MobileInboxNavigation({ sessions, labels, activeSession, waiting }: InboxNavigation) {
  if (!sessions.length) return null
  return (
    <label className="mobile-inbox-nav">
      <span>Show reviews for</span>
      <select value={activeSession?.id ?? ''} onChange={event => { window.location.hash = inboxLink(event.target.value) }}>
        <option value="">All sessions</option>
        {activeSession?.hidden && <option value={activeSession.id}>{formatSessionLabel(labels.get(activeSession.id))}</option>}
        {sessions.map(session => {
          const count = waiting.get(session.id) ?? 0
          const label = labels.get(session.id)
          return <option key={session.id} value={session.id}>
            {label?.suffix && label.suffix + ' · '}{label?.name}{count > 0 ? ` (${count} waiting)` : ''}
          </option>
        })}
      </select>
    </label>
  )
}

function SessionMode({ session, onRefresh }: { session: Session; onRefresh: () => void }) {
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [requested, setRequested] = useState<Mode | null>(null)

  async function changeMode(mode: Mode) {
    if (saving) return
    setSaving(true)
    setRequested(mode)
    setError('')
    try {
      await post('/api/sessions/' + encodeURIComponent(session.id) + '/mode', { mode })
      onRefresh()
    } catch (cause) {
      setError(errorMessage(cause))
      setRequested(null)
    } finally {
      setSaving(false)
    }
  }

  useEffect(() => {
    if (requested === session.mode) setRequested(null)
  }, [session.mode, requested])

  return (
    <div className="session-mode">
      <label className="mode-label">Review mode
        <select value={requested ?? session.mode} disabled={saving} onChange={event => void changeMode(event.target.value as Mode)}>
          <option value="blocking">Blocking</option>
          <option value="non-blocking">Non-blocking</option>
        </select>
      </label>
      {error && <p role="alert" className="notice">{error}</p>}
    </div>
  )
}

function ReviewGroup({ title, items, labels, scope }: {
  title: string
  items: Item[]
  labels: ReadonlyMap<string, SessionLabel>
  scope?: string
}) {
  if (items.length === 0) return null
  return (
    <section className="queue-group" aria-label={title}>
      <h3>{title} <span>{items.length}</span></h3>
      <ul>
        {items.map(item => {
          const date = new Date(item.updatedAt)
          const name = scope ? undefined : formatSessionLabel(labels.get(item.sessionId))
          return <li key={item.id}>
            <a className="queue-item" href={inboxLink(scope, item.id)}>
              <span className="queue-icon" data-kind={item.kind} aria-hidden="true">{item.kind === 'question' ? '?' : item.kind === 'markdown' ? '≡' : '±'}</span>
              <span className="queue-label">
                <strong>{item.title || 'Untitled review'}</strong>
                <span>{name && <>{name} <span aria-hidden="true">·</span> </>}
                  {item.subagent && <>Subagent {item.subagent} <span aria-hidden="true">·</span> </>}
                  {item.kind === 'question' ? 'Question' : item.kind === 'markdown' ? 'Markdown' : 'Edit'}</span>
              </span>
              <span className="status-badge" data-status={item.status}>{statusTitle(item.status, item.check)}</span>
              {!Number.isNaN(date.getTime()) && <time dateTime={item.updatedAt}>{reviewTime.format(date)}</time>}
            </a>
          </li>
        })}
      </ul>
    </section>
  )
}

function isAutomaticCheck(item: Item) {
  return item.status === 'linting' || item.status === 'check_failed' || Boolean(item.check)
}

export function InboxQueue({ navigation, reviews, recentLimit, heading, onRefresh, message }: {
  navigation: InboxNavigation
  reviews: Item[]
  recentLimit: number
  heading: Ref<HTMLHeadingElement>
  onRefresh: () => void
  message: string
}) {
  const { activeSession, labels } = navigation
  const items = activeSession ? reviews.filter(item => item.sessionId === activeSession.id) : reviews
  const waiting = items.filter(item => item.status === 'pending')
  const recent = items.filter(item => item.status !== 'pending' && item.status !== 'linting').slice(0, recentLimit)
  const checks = [...items.filter(item => item.status === 'linting'), ...recent.filter(isAutomaticCheck)]

  return (
    <section className="queue" aria-label="Review queue">
      <header className="queue-header">
        <h2 ref={heading} tabIndex={-1}>{activeSession ? formatSessionLabel(labels.get(activeSession.id)) : 'Inbox'}</h2>
        <div className="mobile-session-controls">
          <MobileInboxNavigation {...navigation} />
          {activeSession && !activeSession.hidden && <button className="quiet-button" type="button" onClick={() => navigation.onCloseSession(activeSession)}>Close session</button>}
        </div>
        {activeSession && <SessionMode key={activeSession.id} session={activeSession} onRefresh={onRefresh} />}
      </header>
      {message && <p className="confirmation" role="status">{message}</p>}
      <ReviewGroup title="Needs review" items={waiting} labels={labels} scope={activeSession?.id} />
      <ReviewGroup title="Automatic checks" items={checks} labels={labels} scope={activeSession?.id} />
      <ReviewGroup title="Recent activity" items={recent.filter(item => !isAutomaticCheck(item))} labels={labels} scope={activeSession?.id} />
      {waiting.length === 0 && checks.length === 0 && recent.length === 0 && <p className="queue-empty">{activeSession ? 'No reviews to show for this session.' : 'Agent edits and annotations will appear here.'}</p>}
    </section>
  )
}
