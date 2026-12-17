// @vitest-environment happy-dom
import assert from 'node:assert/strict'
import { act } from 'react'
import { beforeEach, test, vi } from 'vitest'
import { useResource } from '../src/use-resource.ts'
import { jsonResponse, mount } from './render-helpers.ts'

type Data = { name: string; question?: boolean }
let seen: ReturnType<typeof useResource<Data>>

function Probe({ url, version, discard }: { url: string | null; version: number; discard?: (item: Data) => boolean }) {
  seen = useResource<Data>(url, version, discard)
  return null
}

let fetch: ReturnType<typeof vi.fn>
beforeEach(() => {
  seen = undefined
  fetch = vi.fn()
  vi.stubGlobal('fetch', fetch)
})

test('a new URL aborts the pending request and ignores its late reply', async () => {
  let late!: (response: Response) => void
  fetch.mockImplementationOnce(() => new Promise<Response>(resolve => { late = resolve }))
  fetch.mockResolvedValueOnce(jsonResponse({ name: 'second' }))
  const view = await mount(<Probe url="/api/one" version={0} />)
  const firstSignal = (fetch.mock.calls[0][1] as RequestInit).signal
  await view.rerender(<Probe url="/api/two" version={0} />)
  assert.equal(firstSignal?.aborted, true)
  assert.deepEqual(seen, { url: '/api/two', data: { name: 'second' } })
  await act(async () => late(jsonResponse({ name: 'first' })))
  assert.deepEqual(seen, { url: '/api/two', data: { name: 'second' } })
  view.unmount()
})

test('a failed refresh keeps cached data unless the caller discards it', async () => {
  fetch.mockResolvedValueOnce(jsonResponse({ name: 'cached' }))
  fetch.mockResolvedValueOnce(jsonResponse({ error: 'Broker restarting' }, 503))
  const view = await mount(<Probe url="/api/inbox" version={0} />)
  await view.rerender(<Probe url="/api/inbox" version={1} />)
  assert.deepEqual(seen, { url: '/api/inbox', data: { name: 'cached' }, error: 'Broker restarting' })

  fetch.mockResolvedValueOnce(jsonResponse({ name: 'question', question: true }))
  fetch.mockResolvedValueOnce(jsonResponse({ error: 'gone' }, 404))
  const discard = (item: Data) => item.question === true
  await view.rerender(<Probe url="/api/q" version={1} discard={discard} />)
  await view.rerender(<Probe url="/api/q" version={2} discard={discard} />)
  assert.deepEqual(seen, { url: '/api/q', data: undefined, error: 'gone' })
  view.unmount()
})

test('a null URL makes no request', async () => {
  const view = await mount(<Probe url={null} version={0} />)
  assert.equal(fetch.mock.calls.length, 0)
  assert.equal(seen, undefined)
  view.unmount()
})
