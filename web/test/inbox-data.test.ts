import assert from 'node:assert/strict'
import test from 'node:test'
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
  const all = inboxGroups(reviews, undefined, 2)
  assert.deepEqual(all.waiting.map(item => item.id), ['waiting'])
  assert.deepEqual(all.recent.map(item => item.id), ['lint-rejected', 'applied'])
  assert.deepEqual(inboxGroups(reviews, 'alpha', 2).recent.map(item => item.id), ['lint-rejected', 'check-failed'])
  assert.deepEqual(inboxGroups(reviews, undefined, 0), { waiting: all.waiting, recent: [] })
})

test('compatibility with older brokers hides only sessions with activity known to be exclusively linting', () => {
  const sessions: Session[] = ['alpha', 'beta', 'gamma', 'delta'].map(id => ({ id, name: id, mode: 'blocking', agent: 'test' }))
  sessions[2].tasks = [{ step: 'Show tasks', status: 'inProgress' }]
  const reviews = [
    review('checking', 'linting'),
    review('checking-beta', 'linting', 'beta'),
    review('checking-gamma', 'linting', 'gamma'),
    review('completed', 'applied', 'beta'),
  ]
  assert.deepEqual(sessionsWithInboxActivity(sessions, reviews).map(session => session.id), ['beta', 'gamma', 'delta'])
})
