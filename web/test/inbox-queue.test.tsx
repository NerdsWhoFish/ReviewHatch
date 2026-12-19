// @vitest-environment happy-dom
import assert from 'node:assert/strict'
import { test } from 'vitest'
import { InboxQueue } from '../src/inbox.tsx'
import type { EditQueue, Session } from '../src/review-api.ts'
import { mount } from './render-helpers.ts'

test('the session shows held edit counts before a review exists and reflects resume', async () => {
  const activeSession: Session = { id: 'alpha', agent: 'codex', name: 'Alpha', mode: 'blocking' }
  const queue: EditQueue = { id: 'queue', status: 'holding', edits: 0, files: 0, expiresAt: '2026-12-10T13:00:00Z' }
  const renderQueue = (editQueue?: EditQueue) => <InboxQueue
    navigation={{
      sessions: [activeSession], activeSession: { ...activeSession, editQueue }, labels: new Map(),
      waiting: new Map(), onCloseSession: () => {}, onRefresh: () => {},
    }}
    reviews={[]} recentLimit={0} heading={null} message=""
  />
  const view = await mount(renderQueue(queue))
  const status = () => view.container.querySelector('[aria-label="Edit queue"] [role=status]')?.textContent
  assert.match(status() ?? '', /Edit queue on hold.*0 edits · 0 files/)
  assert.match(status() ?? '', /Edits stay off disk/)
  assert.equal(view.container.querySelector('.queue-empty'), null)

  await view.rerender(renderQueue({ ...queue, edits: 1, files: 2 }))
  assert.match(status() ?? '', /Edit queue on hold.*1 edit · 2 files/)

  await view.rerender(renderQueue({ ...queue, status: 'resuming', edits: 2, files: 3 }))
  assert.match(status() ?? '', /Edit queue resumed.*2 edits · 3 files/)

  await view.rerender(renderQueue())
  assert.equal(status(), undefined)
  assert.match(view.container.querySelector('.queue-empty')?.textContent ?? '', /No reviews to show/)
  view.unmount()
})
