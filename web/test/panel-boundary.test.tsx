// @vitest-environment happy-dom
import assert from 'node:assert/strict'
import { act, createRef } from 'react'
import { test, vi } from 'vitest'
import { PanelBoundary } from '../src/panel-boundary.tsx'
import { InboxQueue } from '../src/inbox.tsx'
import type { Item, Session, SessionTask } from '../src/review-api.ts'
import { mount } from './render-helpers.ts'

let broken = true
function Fragile() {
  if (broken) throw new Error('render failed')
  return <p>Recovered</p>
}

test('a failing panel shows a fallback and recovers on retry or a new key', async () => {
  vi.spyOn(console, 'error').mockImplementation(() => {})
  broken = true
  const view = await mount(<PanelBoundary label="This review" resetKey="a"><Fragile /></PanelBoundary>)
  assert.match(view.container.querySelector('[role="alert"]')?.textContent ?? '', /This review could not be displayed/)

  broken = false
  await act(async () => view.container.querySelector('button')?.click())
  assert.equal(view.container.textContent, 'Recovered')

  broken = true
  await view.rerender(<PanelBoundary label="This review" resetKey="b"><Fragile /></PanelBoundary>)
  assert.ok(view.container.querySelector('[role="alert"]'))
  broken = false
  await view.rerender(<PanelBoundary label="This review" resetKey="c"><Fragile /></PanelBoundary>)
  assert.equal(view.container.textContent, 'Recovered')
  view.unmount()
})

test('the queue renders item kinds, statuses and task states this build does not know', async () => {
  const session: Session = {
    id: 's1', agent: 'codex', name: 'Agent', mode: 'blocking', hidden: true,
    tasks: [{ step: 'Ship it', status: 'blockedOnHuman' as SessionTask['status'] }],
  }
  const item = {
    id: 'r1', sessionId: 's1', revision: '1', title: 'Future thing', kind: 'plan', status: 'handoff_unconfirmed',
    updatedAt: '2026-12-17T10:00:00Z',
  } as unknown as Item
  const navigation = {
    sessions: [session], labels: new Map([['s1', { name: 'Agent' }]]), waiting: new Map(), activeSession: session,
    onCloseSession: () => {}, onRefresh: () => {},
  }
  const view = await mount(<InboxQueue navigation={navigation} reviews={[item]} recentLimit={10} heading={createRef()} message="" />)
  const text = view.container.textContent ?? ''
  assert.match(text, /Future thing/)
  assert.match(text, /Plan/)
  assert.match(text, /Handoff unconfirmed/)
  assert.match(text, /Blocked on human/)
  view.unmount()
})
