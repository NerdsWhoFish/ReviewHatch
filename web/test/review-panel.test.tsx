// @vitest-environment happy-dom
import assert from 'node:assert/strict'
import { act } from 'react'
import { afterEach, beforeEach, test, vi } from 'vitest'
import type { Decision, Review } from '../src/review-api.ts'
import { ReviewPanel } from '../src/review-panel.tsx'
import { draftStorageKey } from '../src/review-draft.ts'
import { changeField, jsonResponse, mount, review } from './render-helpers.ts'

const before = Array.from({ length: 40 }, (_, index) => `line ${index + 1}\n`).join('')
const after = before.replace('line 1\n', 'first\n').replace('line 40\n', 'last\n')
const sample = review({ files: [{ path: 'notes.txt', before, after }] })
const storageKey = draftStorageKey(sample.id, sample.revision)

function panel(item: Review, onComplete: (action: Decision) => void = () => {}) {
  return <ReviewPanel review={item} wrapLines onWrapLinesChange={() => {}} sessionLabel="Agent" backTo="#inbox"
    onRefresh={() => {}} onComplete={onComplete} onSelectPRFile={() => {}} onDismissPR={() => {}} />
}

function button(container: Element, name: string | RegExp) {
  const found = Array.from(container.querySelectorAll('button')).find(element =>
    typeof name === 'string' ? element.textContent?.trim() === name || element.getAttribute('aria-label') === name
      : name.test(element.textContent ?? ''))
  if (!found) throw new Error('No button ' + String(name))
  return found
}

async function addInlineComment(container: Element, line: number, body: string) {
  await act(async () => button(container, `Comment on after line ${line}`).click())
  const field = container.querySelector<HTMLTextAreaElement>('#review-note')
  assert.ok(field, 'editor opens')
  await act(async () => changeField(field, body))
  await act(async () => button(container, 'Add comment').click())
}

let fetch: ReturnType<typeof vi.fn>

beforeEach(() => {
  sessionStorage.clear()
  fetch = vi.fn(async () => new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetch)
})

afterEach(() => {
  document.body.replaceChildren()
})

test('approving sends the revision and the drafted comments, then clears the draft', async () => {
  const onComplete = vi.fn()
  const view = await mount(panel(sample, onComplete))
  await addInlineComment(view.container, 2, '  Rename this.  ')
  assert.ok(sessionStorage.getItem(storageKey), 'draft persisted while open')

  await act(async () => button(view.container, 'Approve with notes').click())
  const [url, init] = fetch.mock.calls[0] as [string, RequestInit]
  assert.equal(url, '/api/reviews/review-1/decision')
  assert.deepEqual(JSON.parse(String(init.body)), {
    revision: 'rev-1',
    action: 'approve',
    comments: [{ path: 'notes.txt', side: 'new', line: 2, body: 'Rename this.' }],
  })
  assert.deepEqual(onComplete.mock.calls, [['approve']])
  assert.equal(sessionStorage.getItem(storageKey), null)
  view.unmount()
})

test('blocking decisions wait for agent reviews while the diff and note editor remain usable', async () => {
  const held = {
    ...sample,
    agentReviewPending: true,
    agentReviews: [
      { id: 'check-1', name: 'adversarial', status: 'running' as const },
      { id: 'check-2', name: 'correctness', status: 'denied' as const, reason: 'Handle missing inputs.' },
    ],
  }
  const view = await mount(panel(held))
  assert.equal(button(view.container, 'Approve').disabled, true)
  assert.match(view.container.querySelector('[aria-label="Selected review"]')?.textContent ?? '', /Agent review in progress/)
  assert.match(view.container.querySelector('.agent-review-results')?.textContent ?? '', /Changes requestedHandle missing inputs\./)
  await addInlineComment(view.container, 2, 'A human can draft a note while this runs.')
  assert.equal(button(view.container, 'Request changes').disabled, true)
  assert.equal(fetch.mock.calls.length, 0)

  const skip = button(view.container, 'Skip adversarial')
  skip.focus()
  await act(async () => skip.click())
  const [url, init] = fetch.mock.calls[0] as [string, RequestInit]
  assert.equal(url, '/api/reviews/review-1/agent-reviewers/skip')
  assert.deepEqual(JSON.parse(String(init.body)), { id: 'check-1' })
  assert.equal(document.activeElement?.textContent, 'Agent reviews')

  await view.rerender(panel({
    ...held, agentReviewPending: false,
    agentReviews: [{ id: 'check-1', name: 'adversarial', status: 'skipped' }, held.agentReviews[1]],
  }))
  assert.match(view.container.querySelector('.agent-review-results')?.textContent ?? '', /adversarialSkipped/)
  assert.equal(button(view.container, 'Approve with notes').disabled, false)
  assert.equal(button(view.container, 'Request changes').disabled, false)
  view.unmount()
})

test('an active reviewer on an already-applied edit does not block human feedback', async () => {
  const view = await mount(panel({
    ...sample, status: 'applied',
    agentReviews: [{ id: 'check-1', name: 'adversarial', status: 'running' }],
  }))
  await addInlineComment(view.container, 2, 'Follow up.')
  assert.equal(button(view.container, 'Send feedback').disabled, false)
  view.unmount()
})

test('request changes needs a note and shows a server rejection', async () => {
  const view = await mount(panel(sample))
  const request = button(view.container, 'Request changes')
  assert.equal(request.disabled, true)
  const hint = view.container.querySelector(`#${request.getAttribute('aria-describedby')}`)
  assert.match(hint?.textContent ?? '', /Add a comment or general note/)

  await addInlineComment(view.container, 3, 'Needs work')
  assert.equal(button(view.container, 'Request changes').disabled, false)
  fetch.mockResolvedValueOnce(jsonResponse({ error: 'request_changes needs a comment' }, 400))
  await act(async () => button(view.container, 'Request changes').click())
  const alert = view.container.querySelector('.review-notes [role="alert"]')
  assert.equal(alert?.textContent, 'request_changes needs a comment')
  assert.ok(sessionStorage.getItem(storageKey), 'draft survives a rejected decision')
  view.unmount()
})

test('a stored draft is restored and malformed entries are dropped', async () => {
  sessionStorage.setItem(storageKey, JSON.stringify({
    comments: [{ id: 'kept', body: 'Restored note' }, { id: 'bad', body: 42 }],
    editor: { target: 'nowhere', body: 'x' },
  }))
  const view = await mount(panel(sample))
  const notes = view.container.querySelector('.review-notes-body')?.textContent ?? ''
  assert.match(notes, /Restored note/)
  assert.equal(view.container.querySelector('#review-note'), null)
  assert.equal(button(view.container, 'Send to agent').disabled, false)
  view.unmount()
})

test('notes are locked while a decision is in flight and only sent notes are cleared', async () => {
  let finish!: (response: Response) => void
  fetch.mockImplementationOnce(() => new Promise<Response>(resolve => { finish = resolve }))
  const view = await mount(panel(sample))
  await addInlineComment(view.container, 2, 'First')
  await act(async () => button(view.container, 'Send to agent').click())

  const gutter = button(view.container, 'Comment on after line 3')
  assert.equal(gutter.getAttribute('aria-disabled'), 'true')
  await act(async () => gutter.click())
  assert.equal(view.container.querySelector('#review-note'), null, 'gutter does not open an editor')
  assert.equal(button(view.container, 'Add note').disabled, true)

  await act(async () => finish(new Response(null, { status: 204 })))
  assert.equal(button(view.container, 'Comment on after line 3').getAttribute('aria-disabled'), null)
  assert.doesNotMatch(view.container.querySelector('.review-notes-body')?.textContent ?? '', /notes\.txt:2/)
  view.unmount()
})

test('an expanded gap stays open after commenting inside it and focus lands on the first revealed line', async () => {
  const view = await mount(panel(sample))
  const gap = button(view.container, /Show 32 unchanged lines/)
  await act(async () => gap.click())
  assert.equal(document.activeElement?.getAttribute('aria-label'), 'Comment on after line 5')

  await addInlineComment(view.container, 20, 'Inside the gap')
  assert.equal(Array.from(view.container.querySelectorAll('.hunk-gap')).length, 0, 'no collapsed gap returns')
  view.unmount()
})

test('each block of code rows is one tab stop with arrow key movement', async () => {
  const view = await mount(panel(sample))
  const groups = view.container.querySelectorAll('[data-comment-group]')
  assert.equal(groups.length, 2)
  for (const group of groups) {
    const stops = group.querySelectorAll('button[tabindex="0"]')
    assert.equal(stops.length, 1)
    assert.match(stops[0].getAttribute('aria-label') ?? '', /^Comment on/)
  }
  const first = groups[0].querySelector<HTMLButtonElement>('button[tabindex="0"]')!
  first.focus()
  await act(async () => first.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true })))
  const next = document.activeElement
  assert.notEqual(next, first)
  assert.equal(next?.getAttribute('tabindex'), '0')
  assert.equal(first.getAttribute('tabindex'), '-1')

  await act(async () => next?.dispatchEvent(new KeyboardEvent('keydown', { key: 'c', bubbles: true })))
  assert.ok(view.container.querySelector('#review-note'), 'C opens a comment on the focused line')
  view.unmount()
})
