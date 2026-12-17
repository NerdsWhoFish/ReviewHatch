import type { Decision } from './review-api'

export function DecisionBar({ pending, pullRequest, canAskAgent, approveLabel, busy, editing, notes, onSubmit }: {
  pending: boolean
  pullRequest: boolean
  canAskAgent: boolean
  approveLabel: string
  busy: Decision | null
  editing: boolean
  notes: number
  onSubmit: (action: Decision) => void
}) {
  const blocked = busy !== null || editing
  const needsNote = notes === 0
  return (
    <div className="review-actions" role="group" aria-label="Submit review">
      {pending
        ? <>
          <button className="button" type="button" onClick={() => onSubmit('approve')} disabled={blocked}>
            {busy === 'approve' ? (pullRequest ? 'Saving…' : 'Approving…') : approveLabel}
          </button>
          <button className="button button-outline" type="button" onClick={() => onSubmit('request_changes')}
            disabled={blocked || needsNote} aria-describedby={needsNote && !editing ? 'request-changes-hint' : undefined}>
            {busy === 'request_changes' ? 'Sending…' : 'Request changes'}
          </button>
          {canAskAgent && <button className="button button-outline" type="button" onClick={() => onSubmit('ask_agent')}
            disabled={blocked || needsNote} aria-describedby={needsNote && !editing ? 'request-changes-hint' : undefined}>
            {busy === 'ask_agent' ? 'Sending…' : 'Send to agent'}
          </button>}
        </>
        : <button className="button" type="button" onClick={() => onSubmit('feedback')} disabled={blocked || needsNote}>
          {busy === 'feedback' ? 'Sending…' : 'Send feedback'}
        </button>}
      {editing && <small>Save or cancel the open comment first.</small>}
      {!editing && pending && needsNote && <small id="request-changes-hint">Add a comment or general note to request changes or send it to the agent.</small>}
    </div>
  )
}
