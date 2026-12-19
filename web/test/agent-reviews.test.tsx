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

test('reviewer toggles describe their own profile when names share suffixes', async () => {
  const session = {
    id: 'native/codex',
    name: 'My chat',
    mode: 'blocking' as const,
    agent: 'codex',
    agentReviewers: [
      { name: 'audit', description: 'Check accepted ADRs.', harness: 'codex', model: 'gpt-6.2-sol', effort: 'medium', enabled: false },
      { name: 'audit-metadata', harness: 'claude', enabled: true },
    ],
  }
  const view = await mount(<AgentReviewerSettings session={session} onRefresh={() => {}} />)
  const checkboxes = [...view.container.querySelectorAll<HTMLInputElement>('input[type=checkbox]')]
  const referencedText = (checkbox: HTMLInputElement, attribute: string) =>
    checkbox.getAttribute(attribute)?.split(' ').map(id => document.getElementById(id)?.textContent)
  assert.deepEqual(checkboxes.map(checkbox => referencedText(checkbox, 'aria-labelledby')), [['audit'], ['audit-metadata']])
  assert.deepEqual(checkboxes.map(checkbox => referencedText(checkbox, 'aria-describedby')), [
    ['Codex · gpt-6.2-sol · medium effort', 'Check accepted ADRs.'],
    ['Claude Code'],
  ])
  const ids = [...view.container.querySelectorAll('[id]')].map(element => element.id)
  assert.equal(new Set(ids).size, ids.length)
  view.unmount()
})
