import { StrictMode, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { compareSessions, ConfirmCloseSession, formatSessionLabel, InboxQueue, InboxSidebar, inboxLink, sessionLabels } from './inbox'
import { sessionsWithInboxActivity } from './inbox-data'
import type { Decision, InboxData, Review, Session } from './review-api'
import { errorMessage, request, reviewURL } from './review-api'
import { ReviewPanel } from './review-panel'
import { QuestionReview } from './question-review'
import { applyTheme } from './appearance'
import { useReviewSound } from './review-sound'
import { useReviewFavicon } from './review-favicon'
import { captureError, startTelemetry } from './telemetry'
import './styles.css'

function readRoute() {
  const params = new URLSearchParams(window.location.hash.slice(1))
  return { reviewID: params.get('review'), sessionID: params.get('session') }
}

function useResource<T>(url: string | null, version: number, discardOnFailure?: (item: T) => boolean) {
  const [snapshot, setSnapshot] = useState<{ url: string; data?: T; error?: string }>()
  useEffect(() => {
    if (url === null) return
    const abort = new AbortController()
    void request<T>(url, { signal: abort.signal }).then(data => {
      if (!abort.signal.aborted) setSnapshot({ url, data })
    }, (cause: unknown) => {
      if (!abort.signal.aborted) setSnapshot(previous => {
        const cached = previous?.url === url ? previous.data : undefined
        return {
          url,
          data: cached !== undefined && discardOnFailure?.(cached) ? undefined : cached,
          error: errorMessage(cause),
        }
      })
    })
    return () => abort.abort()
  }, [url, version, discardOnFailure])
  return snapshot?.url === url ? snapshot : undefined
}

const isQuestion = (item: Review) => item.kind === 'question'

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
  const [closingSession, setClosingSession] = useState<Session | null>(null)
  const [wrapLines, setWrapLines] = useState<boolean>()
  const [notice, setNotice] = useState({ hash: '', message: '' })
  const [connection, setConnection] = useState<'connecting' | 'live' | 'reconnecting'>('connecting')
  const inboxHeading = useRef<HTMLHeadingElement>(null)
  const mainPane = useRef<HTMLElement>(null)
  const previousRoute = useRef(route)
  const reload = () => setVersion(previous => previous + 1)
  const inbox = useResource<InboxData>('/api/inbox', version)
  const review = useResource<Review>(reviewID ? reviewURL(reviewID) : null, version, isQuestion)
  const theme = inbox?.data?.theme
  useReviewSound(Boolean(inbox?.data) && (inbox?.data?.reviewSound ?? true), inbox?.data?.reviews)

  useLayoutEffect(() => {
    if (theme) applyTheme(document.documentElement, theme)
  }, [theme])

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
    let stream: EventSource | undefined
    let lastSignal = 0
    const refresh = () => setVersion(previous => previous + 1)

    function connect() {
      stream?.close()
      lastSignal = Date.now()
      const events = new EventSource('/api/events')
      stream = events
      function alive() {
        lastSignal = Date.now()
        setConnection('live')
      }
      function changed() {
        alive()
        refresh()
      }
      events.addEventListener('changed', changed)
      events.addEventListener('heartbeat', alive)
      events.onopen = changed
      events.onerror = () => { setConnection('reconnecting') }
    }

    function resume() {
      if (document.visibilityState === 'hidden') return
      refresh()
      if (stream?.readyState !== EventSource.OPEN) connect()
    }

    connect()
    const monitor = window.setInterval(() => {
      if (document.visibilityState === 'hidden') return
      if (stream?.readyState !== EventSource.CLOSED && Date.now() - lastSignal < 25_000) return
      setConnection('reconnecting')
      refresh()
      connect()
    }, 2_000)
    window.addEventListener('focus', resume)
    document.addEventListener('visibilitychange', resume)
    return () => {
      window.clearInterval(monitor)
      window.removeEventListener('focus', resume)
      document.removeEventListener('visibilitychange', resume)
      stream?.close()
    }
  }, [])

  const reviews = inbox?.data?.reviews ?? []
  const inboxSessionID = (id: string) => inbox?.data?.sessionAliases?.[id] ?? id
  const activeSessionID = sessionID && inboxSessionID(sessionID)
  const allSessions = sessionsWithInboxActivity(inbox?.data?.sessions ?? [], reviews)
  const waiting = new Map<string, number>()
  for (const item of reviews) {
    if (item.status !== 'pending') continue
    waiting.set(item.sessionId, (waiting.get(item.sessionId) ?? 0) + 1)
  }
  const sessions = allSessions.filter(session => !session.hidden || waiting.has(session.id)).sort(compareSessions)
  useReviewFavicon(waiting.size > 0)
  const activeSession = sessions.find(session => session.id === activeSessionID)
    ?? sessions.find(session => waiting.has(session.id)) ?? sessions[0]
  const labels = sessionLabels(allSessions)
  const navigation = { sessions, labels, activeSession, waiting, onCloseSession: setClosingSession, onRefresh: reload }
  const selected = review?.data?.id === reviewID ? review?.data : undefined
  const current = selected?.status === 'linting' ? undefined : selected
  const reviewSession = current && allSessions.find(session => session.id === inboxSessionID(current.sessionId))
  const backTo = inboxLink(reviewSession?.id ?? activeSession?.id)
  const prRow = current?.pullRequest && reviews.find(item =>
    item.prGroup && (item.id === current.id || item.prGroup.discussionId === current.id
      || item.prGroup.files.some(file => file.id === current.id))
  )
  const prGroup = prRow?.prGroup

  function completeReview(session: string, action: Decision, kind: Review['kind']) {
    if (kind === 'github-pr') {
      if (action === 'approve' || action === 'request_changes') {
        const files = prGroup?.files ?? []
        const index = files.findIndex(file => file.id === current?.id)
        const next = files.slice(index + 1).find(file => file.status === 'pending')
          ?? files.find(file => file.id !== current?.id && file.status === 'pending')
        if (next) window.location.hash = inboxLink(session, next.id)
      }
      return
    }
    const message = action === 'approve' ? 'Approval submitted.'
      : action === 'request_changes' ? 'Changes requested.' : 'Feedback submitted.'
    returnToSession(session, message)
  }

  function returnToSession(session: string, message: string) {
    const hash = inboxLink(session)
    setNotice({ hash, message })
    window.location.hash = hash
  }

  function closeSession() {
    if (closingSession?.id === activeSessionID && !reviewID) window.location.hash = inboxLink()
    setClosingSession(null)
    reload()
  }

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
            {inbox?.data && <InboxQueue navigation={navigation} reviews={reviews} heading={inboxHeading}
              recentLimit={inbox.data.recentActivityLimit ?? 10} message={notice.hash === window.location.hash ? notice.message : ''} />}
            {!inbox?.data && !inbox?.error && <div className="empty-review"><p role="status">Loading inbox…</p></div>}
          </>}
          {reviewID && review?.error && <div className="review-error">
            <a className="back-link" href={backTo}>← Inbox</a>
            <StatusNotice error={review.error} onRetry={reload} />
          </div>}
          {current?.kind === 'question' && <QuestionReview key={current.id} review={current}
            sessionLabel={formatSessionLabel(labels.get(inboxSessionID(current.sessionId)))} backTo={backTo}
            onRefresh={reload} onComplete={action => returnToSession(inboxSessionID(current.sessionId),
              action === 'dismiss' ? 'Question dismissed.' : 'Question resolved in Codex.')} />}
          {current && current.kind !== 'question' && <ReviewPanel key={JSON.stringify([current.id, current.revision])} review={current}
            wrapLines={wrapLines ?? current.wrapLines ?? inbox?.data?.wrapLines ?? true} onWrapLinesChange={setWrapLines}
            sessionLabel={formatSessionLabel(labels.get(inboxSessionID(current.sessionId)))} sessionAgent={reviewSession?.agent} backTo={backTo}
            prGroup={prGroup} prTitle={prRow?.title}
            onSelectPRFile={id => { window.location.hash = inboxLink(inboxSessionID(current.sessionId), id) }}
            onRefresh={reload} onComplete={action => completeReview(inboxSessionID(current.sessionId), action, current.kind)}
            onDismissPR={() => {
              reload()
              returnToSession(inboxSessionID(current.sessionId), 'Pull request review dismissed.')
            }} />}
          {reviewID && !current && !review?.error && <div className="empty-review">
            <a className="back-link" href={backTo}>← Inbox</a>
            <p role="status">{selected ? 'No review available yet.' : 'Opening review…'}</p>
          </div>}
        </main>
      </div>
      {closingSession && <ConfirmCloseSession session={closingSession}
        label={formatSessionLabel(labels.get(closingSession.id)) ?? closingSession.name}
        onDismiss={() => setClosingSession(null)} onClosed={closeSession} />}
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
