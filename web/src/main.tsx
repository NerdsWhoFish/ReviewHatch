import { StrictMode, useEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import type { InboxData, Item, Mode, Review, Session } from './review-api'
import { errorMessage, post, request, reviewURL, statusTitle } from './review-api'
import { ReviewPanel } from './review-panel'
import { captureError, startTelemetry } from './telemetry'
import './styles.css'

function selectedID(): string | null {
  return new URLSearchParams(window.location.hash.slice(1)).get('review')
}

function linkToReview(id: string): string {
  return '#review=' + encodeURIComponent(id)
}

function useResource<T>(url: string | null, version: number) {
  const [snapshot, setSnapshot] = useState<{ url: string; data?: T; error?: string }>()
  useEffect(() => {
    if (url === null) return
    const abort = new AbortController()
    void request<T>(url, { signal: abort.signal }).then(data => {
      if (!abort.signal.aborted) setSnapshot({ url, data })
    }, (cause: unknown) => {
      if (!abort.signal.aborted) setSnapshot(previous => ({
        url,
        data: previous?.url === url ? previous.data : undefined,
        error: errorMessage(cause),
      }))
    })
    return () => abort.abort()
  }, [url, version])
  return snapshot?.url === url ? snapshot : undefined
}

function ReviewLink({ item, selected }: { item: Item; selected: boolean }) {
  return (
    <a href={linkToReview(item.id)} aria-current={selected ? 'page' : undefined} className="inbox-item">
      <span className="item-title">{item.title || 'Untitled review'}</span>
      <span className="item-summary">
        <span>{item.kind === 'markdown' ? 'Markdown' : 'Edit'}</span>
        <span className="status-badge" data-status={item.status}>{statusTitle(item.status)}</span>
      </span>
    </a>
  )
}

function SessionGroup({ session, reviews, selected, onRefresh }: {
  session: Session
  reviews: Item[]
  selected: string | null
  onRefresh: () => void
}) {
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
    <section className="session" aria-label={session.name || session.agent}>
      <div className="session-header">
        <h3>{session.name || session.agent}</h3>
        {session.agent && session.agent !== session.name && <small>{session.agent}</small>}
        <label className="mode-label">Review mode
          <select value={requested ?? session.mode} disabled={saving} onChange={event => void changeMode(event.target.value as Mode)}>
            <option value="blocking">Blocking</option>
            <option value="non-blocking">Non-blocking</option>
          </select>
        </label>
      </div>
      {error && <p role="alert" className="notice">{error}</p>}
      {reviews.length === 0
        ? <p className="session-empty">No submissions yet.</p>
        : <ul className="session-items">
          {reviews.map(item => <li key={item.id}><ReviewLink item={item} selected={selected === item.id} /></li>)}
        </ul>}
    </section>
  )
}

function StatusNotice({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div role="alert" className="notice">
      <p>{error}</p>
      <button type="button" className="text-button" onClick={onRetry}>Try again</button>
    </div>
  )
}

function App() {
  const [selected, setSelected] = useState(selectedID)
  const [version, setVersion] = useState(0)
  const [connection, setConnection] = useState<'connecting' | 'live' | 'reconnecting'>('connecting')
  const inboxHeading = useRef<HTMLHeadingElement>(null)
  const previousSelection = useRef(selected)
  const reload = () => setVersion(previous => previous + 1)
  const inbox = useResource<InboxData>('/api/inbox', version)
  const review = useResource<Review>(selected ? reviewURL(selected) : null, version)

  useEffect(() => {
    const changed = () => setSelected(selectedID())
    window.addEventListener('hashchange', changed)
    return () => window.removeEventListener('hashchange', changed)
  }, [])

  useEffect(() => {
    if (!selected && previousSelection.current) inboxHeading.current?.focus()
    previousSelection.current = selected
  }, [selected])

  useEffect(() => {
    const events = new EventSource('/api/events')
    const changed = () => setVersion(previous => previous + 1)
    events.addEventListener('changed', changed)
    events.onopen = () => { setConnection('live'); changed() }
    events.onerror = () => setConnection('reconnecting')
    return () => events.close()
  }, [])

  const sessions = inbox?.data?.sessions ?? []
  const reviews = inbox?.data?.reviews ?? []
  const grouped = new Map<string, Item[]>()
  for (const item of reviews) {
    const group = grouped.get(item.sessionId) ?? []
    group.push(item)
    grouped.set(item.sessionId, group)
  }
  const waiting = reviews.filter(item => item.status === 'pending').length
  const current = review?.data?.id === selected ? review?.data : undefined

  return (
    <>
      <header className="topbar">
        <h1><a href="#inbox"><span className="brand-mark" aria-hidden="true" />ReviewHatch</a></h1>
        <p className="connection-state" data-state={connection} role="status">
          {connection === 'live' ? 'Live' : connection === 'reconnecting' ? 'Reconnecting' : 'Connecting'}
        </p>
      </header>
      <main className="workspace" data-review-open={selected !== null}>
        <nav className="inbox" id="inbox" aria-label="Review inbox">
          <div className="inbox-heading">
            <h2 ref={inboxHeading} tabIndex={-1}>Inbox</h2>
            {waiting > 0 && <span className="waiting-count">{waiting} waiting</span>}
          </div>
          {inbox?.error && <StatusNotice error={inbox.error} onRetry={reload} />}
          {!inbox?.data && !inbox?.error && <p role="status" className="inbox-empty">Loading agent sessions…</p>}
          {inbox?.data && sessions.length === 0 && <p className="inbox-empty">No agent sessions yet. They’ll appear here when they connect.</p>}
          {sessions.map(session => <SessionGroup key={session.id} session={session} reviews={grouped.get(session.id) ?? []}
            selected={selected} onRefresh={reload} />)}
        </nav>
        <div className="review-area">
          {selected && review?.error && <div className="review-error">
            <a className="back-link" href="#inbox">← Inbox</a>
            <StatusNotice error={review.error} onRetry={reload} />
          </div>}
          {current && <ReviewPanel key={JSON.stringify([current.id, current.revision])} review={current}
            session={sessions.find(session => session.id === current.sessionId)} onRefresh={reload} />}
          {selected && !current && !review?.error && <div className="empty-review">
            <a className="back-link" href="#inbox">← Inbox</a>
            <p role="status">Opening review…</p>
          </div>}
          {!selected && <div className="empty-review">
            <h2>{reviews.length > 0 ? 'Select a review to begin' : 'No reviews yet'}</h2>
            <p>{reviews.length > 0 ? 'Open an item from the Inbox.' : 'Agent edits and annotations will appear in the Inbox.'}</p>
          </div>}
        </div>
      </main>
    </>
  )
}

const root = document.getElementById('root')
if (root === null) throw new Error('ReviewHatch root element is missing')

void startTelemetry()
createRoot(root, {
  onCaughtError: error => captureError(error, 'app.render'),
  onUncaughtError: error => captureError(error, 'app.render'),
  onRecoverableError: error => captureError(error, 'app.render'),
}).render(<StrictMode><App /></StrictMode>)
