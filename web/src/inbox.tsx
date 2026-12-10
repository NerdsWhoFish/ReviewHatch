import { useEffect, useState } from 'react'
import type { Ref } from 'react'
import type { Item, Mode, Session } from './review-api'
import { errorMessage, post, statusTitle } from './review-api'
import codexMark from './provider-marks/codex.svg'

const reviewTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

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
}

export function InboxSidebar({ sessions, labels, activeSession, waiting, totalWaiting }: InboxNavigation) {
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
            return <li key={session.id}>
              <a className="rail-link" aria-current={session.id === activeSession?.id ? 'page' : undefined}
                href={inboxLink(session.id)} title={formatSessionLabel(label)}>
                <ProviderMark agent={session.agent} />
                <span className="rail-name">{label?.name}</span>
                {label?.suffix && <span className="rail-suffix">{label.suffix}</span>}
                {count > 0 && <span className="rail-count" aria-label={count + ' waiting'}>{count}</span>}
              </a>
            </li>
          })}
        </ul>
      </div>
    </nav>
  )
}

export function MobileInboxNavigation({ sessions, labels, activeSession, waiting }: InboxNavigation) {
  if (!sessions.length) return null
  return (
    <label className="mobile-inbox-nav">
      <span>Show reviews for</span>
      <select value={activeSession?.id ?? ''} onChange={event => { window.location.hash = inboxLink(event.target.value) }}>
        <option value="">All sessions</option>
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
              <span className="queue-icon" data-kind={item.kind} aria-hidden="true">{item.kind === 'markdown' ? '≡' : '±'}</span>
              <span className="queue-label">
                <strong>{item.title || 'Untitled review'}</strong>
                <span>{name && <>{name} <span aria-hidden="true">·</span> </>}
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
  const { activeSession, labels } = navigation
  const items = activeSession ? reviews.filter(item => item.sessionId === activeSession.id) : reviews

  return (
    <section className="queue" aria-label="Review queue">
      <header className="queue-header">
        <h2 ref={heading} tabIndex={-1}>{activeSession ? formatSessionLabel(labels.get(activeSession.id)) : 'Inbox'}</h2>
        <MobileInboxNavigation {...navigation} />
        {activeSession && <SessionMode key={activeSession.id} session={activeSession} onRefresh={onRefresh} />}
      </header>
      <ReviewGroup title="Needs review" items={items.filter(item => item.status === 'pending')} labels={labels} scope={activeSession?.id} />
      <ReviewGroup title="Recent activity" items={items.filter(item => item.status !== 'pending')} labels={labels} scope={activeSession?.id} />
      {items.length === 0 && <p className="queue-empty">{activeSession ? 'No reviews for this session yet.' : 'Agent edits and annotations will appear here.'}</p>}
    </section>
  )
}
