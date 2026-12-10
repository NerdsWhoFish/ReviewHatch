import { useEffect, useState } from 'react'
import type { Ref } from 'react'
import type { Item, Mode, Session } from './review-api'
import { errorMessage, post, statusTitle } from './review-api'

const reviewTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export function inboxLink(session?: string | null, review?: string | null): string {
  const params = new URLSearchParams()
  if (session) params.set('session', session)
  if (review) params.set('review', review)
  return params.size ? '#' + params : '#inbox'
}

function sessionName(session: Session) {
  return session.name || session.agent
}

interface InboxNavigation {
  sessions: Session[]
  waiting: ReadonlyMap<string, number>
  activeSession: Session | undefined
  totalWaiting: number
}

export function InboxSidebar({ sessions, activeSession, waiting, totalWaiting }: InboxNavigation) {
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
            const name = sessionName(session)
            const count = waiting.get(session.id) ?? 0
            return <li key={session.id}>
              <a className="rail-link" aria-current={session.id === activeSession?.id ? 'page' : undefined}
                href={inboxLink(session.id)}>
                <span className="rail-icon session-icon" aria-hidden="true" />
                <span className="rail-name" title={name}>{name}</span>
                {count > 0 && <span className="rail-count" aria-label={count + ' waiting'}>{count}</span>}
              </a>
            </li>
          })}
        </ul>
      </div>
    </nav>
  )
}

export function MobileInboxNavigation({ sessions, activeSession, waiting }: InboxNavigation) {
  if (!sessions.length) return null
  return (
    <label className="mobile-inbox-nav">
      <span>Show reviews for</span>
      <select value={activeSession?.id ?? ''} onChange={event => { window.location.hash = inboxLink(event.target.value) }}>
        <option value="">All sessions</option>
        {sessions.map(session => {
          const count = waiting.get(session.id) ?? 0
          return <option key={session.id} value={session.id}>{sessionName(session)}{count > 0 ? ` (${count} waiting)` : ''}</option>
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

function ReviewGroup({ title, items, sessionNames, scope }: {
  title: string
  items: Item[]
  sessionNames: ReadonlyMap<string, string>
  scope?: string
}) {
  if (items.length === 0) return null
  return (
    <section className="queue-group" aria-label={title}>
      <h3>{title} <span>{items.length}</span></h3>
      <ul>
        {items.map(item => {
          const date = new Date(item.updatedAt)
          return <li key={item.id}>
            <a className="queue-item" href={inboxLink(scope, item.id)}>
              <span className="queue-icon" data-kind={item.kind} aria-hidden="true">{item.kind === 'markdown' ? '≡' : '±'}</span>
              <span className="queue-label">
                <strong>{item.title || 'Untitled review'}</strong>
                <span>{!scope && sessionNames.has(item.sessionId) && <>{sessionNames.get(item.sessionId)} <span aria-hidden="true">·</span> </>}
                  {item.kind === 'markdown' ? 'Markdown' : 'Edit'}</span>
              </span>
              <span className="status-badge" data-status={item.status}>{statusTitle(item.status)}</span>
              {!Number.isNaN(date.getTime()) && <time dateTime={item.updatedAt}>{reviewTime.format(date)}</time>}
            </a>
          </li>
        })}
      </ul>
    </section>
  )
}

export function InboxQueue({ navigation, reviews, heading, onRefresh }: {
  navigation: InboxNavigation
  reviews: Item[]
  heading: Ref<HTMLHeadingElement>
  onRefresh: () => void
}) {
  const { activeSession, sessions } = navigation
  const items = activeSession ? reviews.filter(item => item.sessionId === activeSession.id) : reviews
  const names = new Map(sessions.map(session => [session.id, sessionName(session)]))

  return (
    <section className="queue" aria-label="Review queue">
      <header className="queue-header">
        <h2 ref={heading} tabIndex={-1}>{activeSession ? sessionName(activeSession) : 'Inbox'}</h2>
        <MobileInboxNavigation {...navigation} />
        {activeSession && <SessionMode key={activeSession.id} session={activeSession} onRefresh={onRefresh} />}
      </header>
      <ReviewGroup title="Needs review" items={items.filter(item => item.status === 'pending')} sessionNames={names} scope={activeSession?.id} />
      <ReviewGroup title="Recent activity" items={items.filter(item => item.status !== 'pending')} sessionNames={names} scope={activeSession?.id} />
      {items.length === 0 && <p className="queue-empty">{activeSession ? 'No reviews for this session yet.' : 'Agent edits and annotations will appear here.'}</p>}
    </section>
  )
}
