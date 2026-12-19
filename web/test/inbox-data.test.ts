import assert from 'node:assert/strict'
import { test } from 'vitest'
import { inboxGroups, sessionsWithInboxActivity } from '../src/inbox-data.ts'
import type { Item, Session } from '../src/review-api.ts'

function review(id: string, status: Item['status'], sessionId = 'alpha', check?: Item['check']): Item {
  return { id, sessionId, status, check, kind: 'edit', revision: '1', title: id, updatedAt: '2026-12-10T12:00:00Z' }
}

test('Inbox merges check failures and other history under the same limit and never caps waiting reviews', () => {
  const reviews = [
    review('checking', 'linting'),
    review('waiting', 'pending'),
    review('lint-rejected', 'denied', 'alpha', 'rejected'),
    review('applied', 'applied', 'beta'),
    review('check-failed', 'check_failed', 'alpha', 'failed'),
  ]
  const alpha = inboxGroups(reviews, 'alpha', 2)
  assert.deepEqual(alpha.waiting.map(item => item.id), ['waiting'])
  assert.deepEqual(alpha.recent.map(item => item.id), ['lint-rejected', 'check-failed'])
  assert.deepEqual(inboxGroups(reviews, 'alpha', 0), { waiting: alpha.waiting, reviewing: [], recent: [] })
  assert.deepEqual(inboxGroups(reviews, undefined, 2), { waiting: [], reviewing: [], recent: [] })
})

test('agent work remains visible without asking for human attention or consuming the history limit', () => {
  const agentReviews = [{ id: 'assignment', name: 'correctness', status: 'running' }] as const
  const reviews = [
    { ...review('held', 'pending'), agentReviewPending: true, agentReviews: [...agentReviews] },
    { ...review('already-applied', 'applied'), agentReviews: [...agentReviews] },
    review('ready', 'pending'),
    review('old', 'applied'),
  ]
  const alpha = inboxGroups(reviews, 'alpha', 0)
  assert.deepEqual(alpha.waiting.map(item => item.id), ['ready'])
  assert.deepEqual(alpha.reviewing.map(item => item.id), ['held', 'already-applied'])
  assert.deepEqual(alpha.recent, [])
})

test('the queued edit remains visible and selectable throughout lint and language server checks', () => {
  const session: Session = { id: 'alpha', name: 'alpha', mode: 'blocking', agent: 'codex' }
  for (const checkStage of ['queued', 'lint', 'lsp'] as const) {
    const item = { ...review('frozen-diff', 'linting'), checkStage }
    assert.deepEqual(sessionsWithInboxActivity([session], [item]), [session])
    assert.deepEqual(inboxGroups([item], session.id, 0), { waiting: [], reviewing: [item], recent: [] })
  }
})

test('compatibility with older brokers hides only sessions with activity known to be exclusively linting', () => {
  const sessions: Session[] = ['alpha', 'beta', 'gamma', 'delta', 'epsilon'].map(id => ({ id, name: id, mode: 'blocking', agent: 'test' }))
  sessions[2].tasks = [{ step: 'Show tasks', status: 'inProgress' }]
  sessions[4].editQueue = { id: 'holding', status: 'holding', edits: 1, files: 2, expiresAt: '2026-12-10T13:00:00Z' }
  const reviews = [
    review('checking', 'linting'),
    review('checking-beta', 'linting', 'beta'),
    review('checking-gamma', 'linting', 'gamma'),
    review('checking-epsilon', 'linting', 'epsilon'),
    review('completed', 'applied', 'beta'),
  ]
  assert.deepEqual(sessionsWithInboxActivity(sessions, reviews).map(session => session.id), ['beta', 'gamma', 'delta', 'epsilon'])
})
