import type { Item, Session } from './review-api'

export function sessionsWithInboxActivity(sessions: Session[], reviews: Item[]) {
  const checking = new Set<string>()
  const visible = new Set<string>()
  for (const item of reviews) (item.status === 'linting' ? checking : visible).add(item.sessionId)
  return sessions.filter(session => !checking.has(session.id) || visible.has(session.id) || session.tasks?.length)
}

export function inboxGroups(reviews: Item[], scope: string | undefined, recentLimit: number) {
  const waiting: Item[] = []
  const recent: Item[] = []
  // Preserve the broker's ordering for sub-millisecond timestamps.
  for (const item of reviews) {
    if (item.status === 'linting' || (scope && item.sessionId !== scope)) continue
    if (item.status === 'pending') waiting.push(item)
    else if (recent.length < recentLimit) recent.push(item)
  }
  return { waiting, recent }
}
