import { useEffect, useRef, useState } from 'react'
import type { Ref } from 'react'
import type { EditQueue, Item, Session, SessionTask } from './review-api'
import { checkStageTitle, errorMessage, post, readableState, statusTitle } from './review-api'
import { inboxGroups } from './inbox-data'
import { SessionMenu } from './session-menu'
import { ProviderMark } from './provider-mark'
import { AgentReviewerSettings, AgentReviewSummary } from './agent-reviews'

const reviewTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const nameOrder = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true })
const itemKinds = {
  edit: { label: 'Edit', icon: '±' },
  markdown: { label: 'Markdown', icon: '≡' },
  question: { label: 'Question', icon: '?' },
  'github-pr': { label: 'Pull request', icon: '#' },
  'local-change': { label: 'Local change', icon: '±' },
} satisfies Record<Item['kind'], { label: string; icon: string }>

function itemKind(kind: string) {
  return Object.hasOwn(itemKinds, kind) ? itemKinds[kind as Item['kind']] : { label: readableState(kind), icon: '•' }
}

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

interface InboxNavigation {
  sessions: Session[]
  labels: ReadonlyMap<string, SessionLabel>
  waiting: ReadonlyMap<string, number>
  activeSession: Session | undefined
  onCloseSession: (session: Session) => void
  onRefresh: () => void
}

export function InboxSidebar({ sessions, labels, activeSession, waiting, onCloseSession, onRefresh }: InboxNavigation) {
  return (
    <nav className="inbox-rail" aria-label="Agent sessions">
      <div className="rail-sessions">
        <h2>Agent sessions</h2>
        <ul className="rail-list">
          {sessions.map(session => {
            const label = labels.get(session.id)
            const count = waiting.get(session.id) ?? 0
            const name = formatSessionLabel(label) ?? session.name
            const title = session.description ? name + '\n' + session.description : name
            const blocking = session.mode === 'blocking'
            const link = <a className="rail-link" aria-current={session.id === activeSession?.id ? 'page' : undefined}
              aria-description={blocking ? 'Blocking' : 'Non-blocking'}
              href={inboxLink(session.id)} title={title} aria-keyshortcuts={session.hidden ? undefined : 'Shift+F10'}>
              <ProviderMark agent={session.agent} />
              <span className="rail-session-copy">
                <span className="rail-session-label">
                  <span className="rail-name">{label?.name}</span>
                  {blocking && <span className="rail-mode" aria-hidden="true" title="Blocking">✋</span>}
                  {label?.suffix && <span className="rail-suffix">{label.suffix}</span>}
                </span>
                {session.description && <span className="rail-description">{session.description}</span>}
              </span>
              {count > 0 && <span className="rail-count" aria-label={count + ' waiting'}>{count}</span>}
            </a>
            return <li key={session.id}>
              {session.hidden ? link : <SessionMenu session={session} label={name} onRefresh={onRefresh} onClose={onCloseSession}>
                {link}
              </SessionMenu>}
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
      <p>The session stays visible while a review needs your decision. It returns when the agent submits another review.</p>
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

function ReviewGroup({ title, items, scope }: {
  title: string
  items: Item[]
  scope?: string
}) {
  if (items.length === 0) return null
  return (
    <section className="queue-group" aria-label={title}>
      <h3>{title} <span>{items.length}</span></h3>
      <ul>
        {items.map(item => {
          const date = new Date(item.updatedAt)
          const kind = itemKind(item.kind)
          return <li key={item.id}>
            <a className="queue-item" href={inboxLink(scope, item.id)}>
              <span className="queue-icon" data-kind={item.kind} aria-hidden="true">{kind.icon}</span>
              <span className="queue-label">
                <strong>{item.title || 'Untitled review'}</strong>
                <span>{item.subagent && <>Subagent {item.subagent} <span aria-hidden="true">·</span> </>}
                  {kind.label}
                  {item.prGroup && (item.prGroup.files.length
                    ? ` · ${item.prGroup.files.length} ${item.prGroup.files.length === 1 ? 'file' : 'files'}${item.prGroup.pending ? ` · ${item.prGroup.pending} waiting` : ''}`
                    : ' · GitHub discussion')}</span>
                {item.workingDirectory && <span className="queue-working-directory">
                  Different working directory <code>{item.workingDirectory}</code>
                </span>}
                {item.check === 'failed' && item.reason && <span>{item.reason}</span>}
                {item.status === 'pending' && item.detached && <span>Hook ended</span>}
                {item.agentReviews?.length ? <AgentReviewSummary assignments={item.agentReviews} /> : null}
              </span>
              <span className="status-badge" data-status={item.status}>
                {checkStageTitle(item.checkStage) ?? (item.agentReviewPending ? 'Agent review'
                  : item.handoff === 'unconfirmed' ? 'Application unconfirmed' : statusTitle(item.status, item.check, item.kind))}
              </span>
              {!Number.isNaN(date.getTime()) && <time dateTime={item.updatedAt}>{reviewTime.format(date)}</time>}
            </a>
          </li>
        })}
      </ul>
    </section>
  )
}

const taskStates = {
  pending: { label: 'Pending', mark: '○' },
  inProgress: { label: 'In progress', mark: '◐' },
  completed: { label: 'Completed', mark: '✓' },
} as const

function taskState(status: string) {
  return Object.hasOwn(taskStates, status) ? taskStates[status as SessionTask['status']] : { label: readableState(status), mark: '•' }
}

function AgentTasks({ tasks }: { tasks: SessionTask[] }) {
  const complete = tasks.filter(task => task.status === 'completed').length
  return (
    <section className="queue-group agent-tasks" aria-labelledby="agent-tasks-title">
      <h3 id="agent-tasks-title">Tasks <span>{complete} of {tasks.length} completed</span></h3>
      <ol role="list">
        {tasks.map(({ step, status }, index) => (
          <li key={index} data-task-state={status}>
            <span className="task-mark" aria-hidden="true">{taskState(status).mark}</span>
            <span className="task-step">{step}</span>
            <span className="task-state">{taskState(status).label}</span>
          </li>
        ))}
      </ol>
    </section>
  )
}

function EditQueueStatus({ queue }: { queue: EditQueue }) {
  const holding = queue.status === 'holding'
  return (
    <section className="queue-group edit-queue" aria-label="Edit queue">
      <div role="status">
        <h3>
          {holding ? 'Edit queue on hold' : 'Edit queue resumed'}
          <span>{queue.edits} {queue.edits === 1 ? 'edit' : 'edits'} · {queue.files} {queue.files === 1 ? 'file' : 'files'}</span>
        </h3>
        {holding && <p>Edits stay off disk until the agent resumes the queue and the batch clears review.</p>}
      </div>
    </section>
  )
}

export function InboxQueue({ navigation, reviews, recentLimit, heading, message }: {
  navigation: InboxNavigation
  reviews: Item[]
  recentLimit: number
  heading: Ref<HTMLHeadingElement>
  message: string
}) {
  const { activeSession, labels } = navigation
  const { waiting, reviewing, recent } = inboxGroups(reviews, activeSession?.id, recentLimit)
  const label = activeSession && (formatSessionLabel(labels.get(activeSession.id)) ?? activeSession.name)

  return (
    <section className="queue" aria-label="Review queue">
      <header className="queue-header">
        <div className="queue-heading">
          <h2 ref={heading} tabIndex={-1}>{label ?? 'Agent sessions'}</h2>
          {activeSession?.description && <p className="session-description">{activeSession.description}</p>}
        </div>
        <div className="mobile-session-controls">
          <MobileInboxNavigation {...navigation} />
          {activeSession && !activeSession.hidden && <SessionMenu key={activeSession.id} session={activeSession}
            label={label ?? activeSession.name} onRefresh={navigation.onRefresh} onClose={navigation.onCloseSession} />}
        </div>
      </header>
      {message && <p className="confirmation" role="status">{message}</p>}
      {activeSession && !activeSession.hidden && <AgentReviewerSettings key={activeSession.id}
        session={activeSession} onRefresh={navigation.onRefresh} />}
      {activeSession?.editQueue && <EditQueueStatus queue={activeSession.editQueue} />}
      {activeSession?.tasks?.length ? <AgentTasks tasks={activeSession.tasks} /> : null}
      <ReviewGroup title="Needs review" items={waiting} scope={activeSession?.id} />
      <ReviewGroup title="Checks and agent reviews" items={reviewing} scope={activeSession?.id} />
      <ReviewGroup title="Recent activity" items={recent} scope={activeSession?.id} />
      {!activeSession?.editQueue && waiting.length === 0 && reviewing.length === 0 && recent.length === 0
        && <p className="queue-empty">{activeSession ? 'No reviews to show for this session.' : 'Agent edits and annotations will appear here.'}</p>}
    </section>
  )
}
