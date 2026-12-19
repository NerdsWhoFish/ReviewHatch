// @vitest-environment happy-dom
import assert from 'node:assert/strict'
import { act } from 'react'
import { test, vi } from 'vitest'
import { AgentReviewerSettings } from '../src/agent-reviews.tsx'
import { jsonResponse, mount } from './render-helpers.ts'

test('session toggles post the selected profile and expose a rejected request', async () => {
  const fetch = vi.fn().mockResolvedValueOnce(jsonResponse({ error: 'This chat has closed.' }, 409))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
  const refresh = vi.fn()
  vi.stubGlobal('fetch', fetch)
  const session = {
    id: 'native/codex',
    name: 'My chat',
    mode: 'blocking' as const,
    agent: 'codex',
    agentReviewers: [{ name: 'adversarial', harness: 'codex', enabled: false }],
  }
  const view = await mount(<AgentReviewerSettings session={session} onRefresh={refresh} />)
  const checkbox = view.container.querySelector<HTMLInputElement>('input[type=checkbox]')!
  await act(async () => checkbox.click())
  assert.equal(view.container.querySelector('[role=alert]')?.textContent, 'This chat has closed.')
  assert.equal(checkbox.checked, false)
  await act(async () => checkbox.click())
  const [url, init] = fetch.mock.calls[1] as [string, RequestInit]
  assert.equal(url, '/api/sessions/native%2Fcodex/agent-reviewers')
  assert.deepEqual(JSON.parse(String(init.body)), { name: 'adversarial', enabled: true })
  assert.equal(view.container.querySelector('[role=alert]'), null)
  assert.equal(refresh.mock.calls.length, 2)
  view.unmount()
})
