import { useId, useRef, useState } from 'react'
import type { AgentReview, Session } from './review-api'
import { errorMessage, post, reviewURL } from './review-api'
import './agent-reviews.css'

const statusLabels = {
  queued: 'Queued',
  running: 'Reviewing',
  approved: 'Approved',
  denied: 'Changes requested',
  skipped: 'Skipped',
} satisfies Record<AgentReview['status'], string>

function maySkip(assignment: AgentReview) {
  return assignment.status === 'queued' || assignment.status === 'running'
}

function harnessLabel(harness: string) {
  if (harness === 'codex') return 'Codex'
  if (harness === 'claude') return 'Claude Code'
  return harness
}

export function AgentReviewerSettings({ session, onRefresh }: { session: Session; onRefresh: () => void }) {
  const settingsId = useId()
  const [saving, setSaving] = useState<{ name: string; enabled: boolean } | null>(null)
  const [error, setError] = useState('')
  const reviewers = session.agentReviewers ?? []

  async function toggle(name: string, enabled: boolean) {
    if (saving) return
    setSaving({ name, enabled })
    setError('')
    try {
      await post('/api/sessions/' + encodeURIComponent(session.id) + '/agent-reviewers', { name, enabled })
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      onRefresh()
      setSaving(null)
    }
  }

  if (!reviewers.length) return null
  return (
    <details className="agent-reviewer-settings">
      <summary>Agent reviewers <span>{reviewers.filter(reviewer => reviewer.enabled).length} enabled</span></summary>
      <fieldset aria-label="Agent reviewers for this chat">
        {reviewers.map(reviewer => {
          const rowId = `${settingsId}-${reviewer.name}`
          const nameId = `${rowId}-name`
          const metadataId = `${rowId}-metadata`
          const descriptionId = `${rowId}-description`
          const metadata = [harnessLabel(reviewer.harness), reviewer.model, reviewer.effort && `${reviewer.effort} effort`]
            .filter(Boolean).join(' · ')
          return (
            <label key={reviewer.name} className="agent-reviewer-choice">
              <input type="checkbox" checked={saving?.name === reviewer.name ? saving.enabled : reviewer.enabled}
                aria-labelledby={nameId} aria-describedby={reviewer.description ? `${metadataId} ${descriptionId}` : metadataId}
                aria-disabled={Boolean(saving) || undefined} onChange={event => void toggle(reviewer.name, event.target.checked)} />
              <span className="agent-reviewer-copy">
                <span className="agent-reviewer-profile">
                  <span id={nameId}>{reviewer.name}</span>
                  <span id={metadataId} className="agent-reviewer-metadata">{metadata}</span>
                </span>
                {reviewer.description && <span id={descriptionId} className="agent-reviewer-description">{reviewer.description}</span>}
              </span>
            </label>
          )
        })}
      </fieldset>
      {saving && <p className="agent-reviewer-feedback" role="status">Saving {saving.name}…</p>}
      {error && <p className="notice" role="alert">{error}</p>}
    </details>
  )
}

export function AgentReviewSummary({ assignments }: { assignments: AgentReview[] }) {
  return (
    <span className="agent-review-summary">
      {assignments.map(assignment => (
        <span key={assignment.id} className="agent-review-chip" data-reviewer-status={assignment.status}>
          {assignment.name} · {statusLabels[assignment.status]}
        </span>
      ))}
    </span>
  )
}

export function AgentReviewResults({ reviewID, assignments, onRefresh }: {
  reviewID: string
  assignments: AgentReview[]
  onRefresh: () => void
}) {
  const title = useId()
  const heading = useRef<HTMLHeadingElement>(null)
  const [skipping, setSkipping] = useState('')
  const [error, setError] = useState('')
  const settled = assignments.filter(assignment => !maySkip(assignment)).length

  async function skip(id: string, control: HTMLButtonElement) {
    if (skipping) return
    setSkipping(id)
    setError('')
    try {
      await post(reviewURL(reviewID) + '/agent-reviewers/skip', { id })
      if (document.activeElement === control || document.activeElement === document.body) {
        heading.current?.focus({ preventScroll: true })
      }
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      onRefresh()
      setSkipping('')
    }
  }

  return (
    <section className="agent-review-results" aria-labelledby={title}>
      <div className="agent-review-results-header">
        <h3 id={title} ref={heading} tabIndex={-1}>Agent reviews</h3>
        <span role="status">{settled} of {assignments.length} finished</span>
      </div>
      <ul role="list">
        {assignments.map(assignment => (
          <li key={assignment.id} className="agent-review-result" data-reviewer-status={assignment.status}>
            <div className="agent-review-result-copy">
              <strong>{assignment.name}</strong>
              <span className="agent-review-verdict">{statusLabels[assignment.status]}</span>
              {assignment.reason && <p className="agent-review-reason">{assignment.reason}</p>}
            </div>
            {maySkip(assignment) && <button type="button" className="quiet-button" aria-label={'Skip ' + assignment.name}
              aria-disabled={Boolean(skipping) || undefined} onClick={event => void skip(assignment.id, event.currentTarget)}>
              {skipping === assignment.id ? 'Skipping…' : 'Skip'}
            </button>}
          </li>
        ))}
      </ul>
      {error && <p className="notice" role="alert">{error}</p>}
    </section>
  )
}
