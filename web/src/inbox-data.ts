import type { Item, Session } from './review-api'

export function hasActiveAgentReviews(item: Item) {
  return item.agentReviewPending === true
    || item.agentReviews?.some(review => review.status === 'queued' || review.status === 'running') === true
}

export function hasActiveReviewPipeline(item: Item) {
  return Boolean(item.checkStage) || hasActiveAgentReviews(item)
}

export function sessionsWithInboxActivity(sessions: Session[], reviews: Item[]) {
  const checking = new Set<string>()
  const visible = new Set<string>()
  for (const item of reviews) (item.status === 'linting' && !item.checkStage ? checking : visible).add(item.sessionId)
  return sessions.filter(session => !checking.has(session.id) || visible.has(session.id)
    || session.tasks?.length || session.agentReviewers?.length || session.editQueue)
}

export function inboxGroups(reviews: Item[], scope: string | undefined, recentLimit: number) {
  const waiting: Item[] = []
  const reviewing: Item[] = []
  const recent: Item[] = []
  // Preserve the broker's ordering for sub-millisecond timestamps.
  for (const item of reviews) {
    if ((item.status === 'linting' && !item.checkStage) || item.sessionId !== scope) continue
    if (item.status === 'pending' && !item.checkStage && !item.agentReviewPending) waiting.push(item)
    else if (hasActiveReviewPipeline(item)) reviewing.push(item)
    else if (recent.length < recentLimit) recent.push(item)
  }
  return { waiting, reviewing, recent }
}
