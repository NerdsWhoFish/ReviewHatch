import { useEffect, useRef, useState } from 'react'
import type { Review } from './review-api'
import { errorMessage, githubSourceURL, post, reviewURL, statusTitle } from './review-api'
import { PostedNotes } from './review-inline-notes'
import type { ReviewPanelProps } from './review-panel'

export function githubDiscussionNotice(status: NonNullable<Review['pullRequest']>['discussionStatus']) {
  switch (status) {
    case 'loading': return 'Loading GitHub discussion…'
    case 'stale': return 'GitHub discussion could not be refreshed. Showing previously loaded comments.'
    case 'unavailable': return 'GitHub discussion is unavailable.'
    default: return undefined
  }
}

export function PRReviewActions({ review, prGroup, onSelectPRFile, onDismissPR, onRefresh, disabled = false }: Pick<ReviewPanelProps,
  'review' | 'prGroup' | 'onSelectPRFile' | 'onDismissPR' | 'onRefresh'> & { disabled?: boolean }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const revision = review.pullRequest?.dismissalRevision
  const files = prGroup?.files ?? []

  async function dismiss() {
    if (busy || !revision) return
    setError('')
    setBusy(true)
    try {
      await post(reviewURL(review.id) + '/dismiss-pr', { revision })
      onDismissPR()
    } catch (cause) {
      setError(errorMessage(cause))
      onRefresh()
    } finally {
      setBusy(false)
    }
  }

  return <>
    <div className="pr-review-actions">
      {files.length > 0 && <div className="file-picker">
        <label htmlFor="pr-review-file">PR files <span>{prGroup?.pending} of {files.length} waiting</span></label>
        <select id="pr-review-file" value={review.id} disabled={busy || disabled}
          onChange={event => onSelectPRFile(event.target.value)}>
          {prGroup?.discussionId && <option value={prGroup.discussionId}>GitHub discussion</option>}
          {files.map(file => <option key={file.id} value={file.id}>
            {file.path} · {statusTitle(file.status, undefined, 'github-pr')}
          </option>)}
        </select>
      </div>}
      {revision && <button className="button button-outline" type="button" disabled={busy || disabled} onClick={() => void dismiss()}>
        {busy ? 'Dismissing…' : 'Dismiss PR review'}
      </button>}
    </div>
    {error && <p className="notice" role="alert">{error}</p>}
  </>
}

export function GitHubDiscussion(props: ReviewPanelProps) {
  const { review, sessionLabel, backTo } = props
  const title = useRef<HTMLHeadingElement>(null)
  useEffect(() => { title.current?.focus({ preventScroll: true }) }, [])
  const pr = review.pullRequest
  const url = githubSourceURL(pr?.url)
  const notice = githubDiscussionNotice(pr?.discussionStatus)
  return (
    <article className="review" aria-label="GitHub discussion">
      <header className="review-header">
        <div className="review-links"><a className="back-link" href={backTo}>← Inbox</a></div>
        <div className="review-meta">
          {sessionLabel && <span>{sessionLabel}</span>}
          {pr && <span>Head <code title={pr.head}>{pr.head.slice(0, 12)}</code></span>}
          {url && <a className="review-github-link" href={url} target="_blank" rel="noreferrer">View pull request</a>}
        </div>
        <h2 ref={title} tabIndex={-1}>{props.prTitle ?? review.title}</h2>
        <PRReviewActions {...props} />
      </header>
      <section className="review-notes review-discussion" aria-label="Imported GitHub comments">
        {notice && <p className="review-hint" role="status">{notice}</p>}
        <PostedNotes annotations={review.annotations} />
        {!notice && review.annotations.length === 0 && <p className="review-hint">No unresolved threads or PR-wide comments.</p>}
      </section>
    </article>
  )
}
