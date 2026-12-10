import { StrictMode, useEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { formatSessionLabel, InboxQueue, InboxSidebar, inboxLink, sessionLabels } from './inbox'
import type { InboxData, Review } from './review-api'
import { errorMessage, request, reviewURL } from './review-api'
import { ReviewPanel } from './review-panel'
import { captureError, startTelemetry } from './telemetry'
import './styles.css'

function readRoute() {
  const params = new URLSearchParams(window.location.hash.slice(1))
  return { reviewID: params.get('review'), sessionID: params.get('session') }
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

function StatusNotice({ error, onRetry }: { error: string; onRetry: () => void }) {
  return (
    <div role="alert" className="notice">
      <p>{error}</p>
      <button type="button" className="text-button" onClick={onRetry}>Try again</button>
    </div>
  )
}

function App() {
  const [route, setRoute] = useState(readRoute)
  const { reviewID, sessionID } = route
  const [version, setVersion] = useState(0)
  const [connection, setConnection] = useState<'connecting' | 'live' | 'reconnecting'>('connecting')
  const inboxHeading = useRef<HTMLHeadingElement>(null)
  const mainPane = useRef<HTMLElement>(null)
  const previousRoute = useRef(route)
  const reload = () => setVersion(previous => previous + 1)
  const inbox = useResource<InboxData>('/api/inbox', version)
  const review = useResource<Review>(reviewID ? reviewURL(reviewID) : null, version)

  useEffect(() => {
    const changed = () => setRoute(readRoute())
    window.addEventListener('hashchange', changed)
    return () => window.removeEventListener('hashchange', changed)
  }, [])

  useEffect(() => {
    if (previousRoute.current === route) return
    mainPane.current?.scrollTo(0, 0)
    if (!route.reviewID) inboxHeading.current?.focus({ preventScroll: true })
    previousRoute.current = route
  }, [route])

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
  const waiting = new Map<string, number>()
  let totalWaiting = 0
  for (const item of reviews) {
    if (item.status !== 'pending') continue
    waiting.set(item.sessionId, (waiting.get(item.sessionId) ?? 0) + 1)
    totalWaiting++
  }
  const activeSession = sessions.find(session => session.id === sessionID)
  const labels = sessionLabels(sessions)
  const navigation = { sessions, labels, activeSession, waiting, totalWaiting }
  const current = review?.data?.id === reviewID ? review?.data : undefined
  const backTo = inboxLink(sessionID)

  return (
    <>
      <header className="topbar">
        <h1><a href={inboxLink()}><span className="brand-mark" aria-hidden="true" />ReviewHatch</a></h1>
        <p className="connection-state" data-state={connection} role="status">
          {connection === 'live' ? 'Live' : connection === 'reconnecting' ? 'Reconnecting' : 'Connecting'}
        </p>
      </header>
      <div className="workspace">
        <InboxSidebar {...navigation} />
        <main className="review-area" ref={mainPane}>
          {!reviewID && <>
            {inbox?.error && <div className="review-error"><StatusNotice error={inbox.error} onRetry={reload} /></div>}
            {inbox?.data && <InboxQueue navigation={navigation} reviews={reviews} heading={inboxHeading} onRefresh={reload} />}
            {!inbox?.data && !inbox?.error && <div className="empty-review"><p role="status">Loading inbox…</p></div>}
          </>}
          {reviewID && review?.error && <div className="review-error">
            <a className="back-link" href={backTo}>← Inbox</a>
            <StatusNotice error={review.error} onRetry={reload} />
          </div>}
          {current && <ReviewPanel key={JSON.stringify([current.id, current.revision])} review={current}
            sessionLabel={formatSessionLabel(labels.get(current.sessionId))} backTo={backTo} onRefresh={reload} />}
          {reviewID && !current && !review?.error && <div className="empty-review">
            <a className="back-link" href={backTo}>← Inbox</a>
            <p role="status">Opening review…</p>
          </div>}
        </main>
      </div>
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
