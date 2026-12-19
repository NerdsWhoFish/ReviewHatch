// @vitest-environment happy-dom
import assert from 'node:assert/strict'
import { act } from 'react'
import { beforeEach, test, vi } from 'vitest'
import { ReviewNotifications } from '../src/review-notifications.tsx'
import { mount, review } from './render-helpers.ts'

class BrowserNotification {
  static permission: NotificationPermission = 'granted'
  static requestPermission = vi.fn(async (): Promise<NotificationPermission> => BrowserNotification.permission)
  static delivered: BrowserNotification[] = []
  onclick?: () => void
  close = vi.fn()

  constructor(readonly title: string, readonly options: NotificationOptions) {
    BrowserNotification.delivered.push(this)
  }
}

beforeEach(() => {
  BrowserNotification.permission = 'granted'
  BrowserNotification.requestPermission.mockClear()
  BrowserNotification.delivered.length = 0
  vi.stubGlobal('Notification', BrowserNotification)
  vi.stubGlobal('isSecureContext', true)
  vi.spyOn(document, 'hasFocus').mockReturnValue(false)
  localStorage.clear()
})

test('alerts once for new actionable Inbox work after explicit opt-in', async () => {
  const existing = review({ id: 'existing', title: 'Private title' })
  const question = review({ id: 'question', kind: 'question', title: 'Private question' })
  const session = await mount(<ReviewNotifications reviews={undefined} />)
  try {
    const button = session.container.querySelector('button')!
    await session.rerender(<ReviewNotifications reviews={[existing]} />)
    await session.rerender(<ReviewNotifications reviews={[existing, review({ id: 'before-opt-in' })]} />)
    assert.equal(BrowserNotification.delivered.length, 0)
    assert.equal(button.getAttribute('aria-pressed'), 'false')

    await act(async () => button.click())
    assert.equal(button.getAttribute('aria-pressed'), 'true')
    assert.equal(BrowserNotification.delivered.length, 0)
    assert.equal(BrowserNotification.requestPermission.mock.calls.length, 0)

    await session.rerender(<ReviewNotifications reviews={[existing, { ...question, status: 'linting' }]} />)
    assert.equal(BrowserNotification.delivered.length, 0)
    await session.rerender(<ReviewNotifications reviews={[existing, question]} />)
    assert.equal(BrowserNotification.delivered.length, 1)
    const [notification] = BrowserNotification.delivered
    assert.equal(notification.title, 'ReviewRabbit')
    assert.equal(notification.options.body, 'The Inbox has new items that need your attention.')
    assert.equal(notification.options.tag, 'reviewhatch.inbox:question')
    const focus = vi.spyOn(window, 'focus').mockImplementation(() => {})
    notification.onclick?.()
    assert.equal(focus.mock.calls.length, 1)
    assert.equal(notification.close.mock.calls.length, 1)

    await session.rerender(<ReviewNotifications reviews={undefined} />)
    await session.rerender(<ReviewNotifications reviews={[existing, question]} />)
    assert.equal(BrowserNotification.delivered.length, 1)
    await session.rerender(<ReviewNotifications reviews={[existing, question, review({ id: 'later-review' })]} />)
    assert.equal(BrowserNotification.delivered[1]?.options.tag, 'reviewhatch.inbox:later-review')

    await act(async () => button.click())
    assert.equal(button.getAttribute('aria-pressed'), 'false')
    await session.rerender(<ReviewNotifications reviews={[existing, question, review({ id: 'after-opt-out' })]} />)
    assert.equal(BrowserNotification.delivered.length, 2)
  } finally {
    session.unmount()
  }
})

test('keeps permission-denied users opted out and explains browser settings', async () => {
  BrowserNotification.permission = 'denied'
  const session = await mount(<ReviewNotifications reviews={[]} />)
  try {
    const button = session.container.querySelector('button')!
    assert.equal(BrowserNotification.requestPermission.mock.calls.length, 0)
    await act(async () => button.click())
    assert.equal(BrowserNotification.requestPermission.mock.calls.length, 1)
    assert.equal(button.getAttribute('aria-pressed'), 'false')
    assert.match(session.container.textContent!, /Allow notifications for this site/)
    await session.rerender(<ReviewNotifications reviews={[review()]} />)
    assert.equal(BrowserNotification.delivered.length, 0)
  } finally {
    session.unmount()
  }
})

test('requests permission from the button and remembers successful opt-in after reload', async () => {
  BrowserNotification.permission = 'default'
  BrowserNotification.requestPermission.mockImplementationOnce(async () => {
    BrowserNotification.permission = 'granted'
    return 'granted'
  })
  const first = await mount(<ReviewNotifications reviews={[]} />)
  try {
    const button = first.container.querySelector('button')!
    assert.equal(BrowserNotification.requestPermission.mock.calls.length, 0)
    await act(async () => button.click())
    assert.equal(BrowserNotification.requestPermission.mock.calls.length, 1)
    assert.equal(button.getAttribute('aria-pressed'), 'true')
  } finally {
    first.unmount()
  }
  const second = await mount(<ReviewNotifications reviews={[review()]} />)
  try {
    assert.equal(second.container.querySelector('button')!.getAttribute('aria-pressed'), 'true')
    assert.equal(BrowserNotification.delivered.length, 0)
  } finally {
    second.unmount()
  }
})

test('explains insecure origins and leaves browser permission untouched', async () => {
  vi.stubGlobal('isSecureContext', false)
  const session = await mount(<ReviewNotifications reviews={[]} />)
  try {
    await act(async () => session.container.querySelector('button')!.click())
    assert.match(session.container.textContent!, /localhost or over HTTPS/)
    assert.equal(BrowserNotification.requestPermission.mock.calls.length, 0)
    assert.equal(BrowserNotification.delivered.length, 0)
  } finally {
    session.unmount()
  }
})

test('suppresses focused Inbox notifications without replaying them when focus changes', async () => {
  const grouped = review({
    id: 'pull-request',
    kind: 'github-pr',
    prGroup: { pending: 1, files: [{ id: 'first', path: 'private.txt', status: 'pending' }] },
  })
  const focus = vi.mocked(document.hasFocus)
  focus.mockReturnValue(true)
  const session = await mount(<ReviewNotifications reviews={[]} />)
  try {
    await act(async () => session.container.querySelector('button')!.click())
    await session.rerender(<ReviewNotifications reviews={[grouped]} />)
    assert.equal(BrowserNotification.delivered.length, 0)
    focus.mockReturnValue(false)
    await session.rerender(<ReviewNotifications reviews={[{ ...grouped }]} />)
    assert.equal(BrowserNotification.delivered.length, 0)
    await session.rerender(<ReviewNotifications reviews={[{
      ...grouped,
      prGroup: { pending: 2, files: [
        { id: 'first', path: 'private.txt', status: 'pending' },
        { id: 'second', path: 'private-2.txt', status: 'pending' },
      ] },
    }]} />)
    assert.equal(BrowserNotification.delivered.length, 1)
  } finally {
    session.unmount()
  }
})
