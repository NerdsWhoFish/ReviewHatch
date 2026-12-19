import type { Decision } from './review-api'

export function DecisionBar({ pending, pullRequest, canAskAgent, approveLabel, busy, editing, notes, waitingForReviewers, savingNote, hasDenialFeedback, onSubmit }: {
  pending: boolean
  pullRequest: boolean
  canAskAgent: boolean
  approveLabel: string
  busy: Decision | null
  editing: boolean
  notes: number
  waitingForReviewers?: boolean
  savingNote?: boolean
  hasDenialFeedback?: boolean
  onSubmit: (action: Decision) => void
}) {
  const blocked = busy !== null || editing || waitingForReviewers === true || savingNote === true
  const needsNote = notes === 0
  const needsNoteHint = pending && needsNote && !editing && !waitingForReviewers && (!hasDenialFeedback || canAskAgent)
  return (
    <div className="review-actions" role="group" aria-label="Submit review">
      {pending
        ? <>
          <button className="button" type="button" onClick={() => onSubmit('approve')} disabled={blocked}>
            {busy === 'approve' ? (pullRequest ? 'Saving…' : 'Approving…') : approveLabel}
          </button>
          <button className="button button-outline" type="button" onClick={() => onSubmit('request_changes')}
            disabled={blocked || (needsNote && !hasDenialFeedback)}
            aria-describedby={needsNoteHint && !hasDenialFeedback ? 'request-changes-hint' : undefined}>
            {busy === 'request_changes' ? 'Sending…' : 'Request changes'}
          </button>
          {canAskAgent && <button className="button button-outline" type="button" onClick={() => onSubmit('ask_agent')}
            disabled={blocked || needsNote} aria-describedby={needsNoteHint ? 'request-changes-hint' : undefined}>
            {busy === 'ask_agent' ? 'Sending…' : 'Send to agent'}
          </button>}
        </>
        : <button className="button" type="button" onClick={() => onSubmit('feedback')} disabled={blocked || needsNote}>
          {busy === 'feedback' ? 'Sending…' : 'Send feedback'}
        </button>}
      {waitingForReviewers && <small>Review actions are available once the agent reviews finish.</small>}
      {!waitingForReviewers && editing && <small>Save or cancel the open comment first.</small>}
      {needsNoteHint && <small id="request-changes-hint">{hasDenialFeedback
        ? 'Add a comment or general note to send a question to the agent.'
        : 'Add a comment or general note to request changes or send it to the agent.'}</small>}
    </div>
  )
}
