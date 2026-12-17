// @vitest-environment happy-dom
import assert from 'node:assert/strict'
import { afterEach, beforeEach, test, vi } from 'vitest'
import { reconnectBase, reconnectCap, reconnectDelay, watchLiveUpdates } from '../src/live-updates.ts'
import type { ConnectionState } from '../src/live-updates.ts'

class FakeEventSource extends EventTarget {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSED = 2
  static opened: FakeEventSource[] = []
  readyState = FakeEventSource.CONNECTING
  onopen: (() => void) | null = null
  onerror: (() => void) | null = null
  constructor(readonly url: string) {
    super()
    FakeEventSource.opened.push(this)
  }
  close() { this.readyState = FakeEventSource.CLOSED }
  open() {
    this.readyState = FakeEventSource.OPEN
    this.onopen?.()
  }
  reject() {
    this.readyState = FakeEventSource.CLOSED
    this.onerror?.()
  }
}

beforeEach(() => {
  FakeEventSource.opened = []
  vi.useFakeTimers()
  vi.stubGlobal('EventSource', FakeEventSource)
})

afterEach(() => {
  vi.useRealTimers()
})

test('reconnectDelay grows exponentially with jitter and stops at the cap', () => {
  assert.equal(reconnectDelay(1, () => 0), reconnectBase / 2)
  assert.equal(reconnectDelay(1, () => 1), reconnectBase)
  assert.equal(reconnectDelay(4, () => 0), reconnectBase * 4)
  assert.equal(reconnectDelay(4, () => 1), reconnectBase * 8)
  assert.equal(reconnectDelay(30, () => 1), reconnectCap)
  assert.equal(reconnectDelay(30, () => 0), reconnectCap / 2)
})

test('a rejected stream backs off, then resets after a live connection', () => {
  vi.spyOn(Math, 'random').mockReturnValue(1)
  const states: ConnectionState[] = []
  const onChange = vi.fn()
  const stop = watchLiveUpdates({ onChange, onState: state => states.push(state) })
  const latest = () => FakeEventSource.opened.at(-1)!

  latest().reject()
  vi.advanceTimersByTime(reconnectBase - 1)
  assert.equal(FakeEventSource.opened.length, 1)
  vi.advanceTimersByTime(1)
  assert.equal(FakeEventSource.opened.length, 2)

  latest().reject()
  vi.advanceTimersByTime(reconnectBase * 2 - 1)
  assert.equal(FakeEventSource.opened.length, 2, 'second retry waits twice as long')
  vi.advanceTimersByTime(1)
  assert.equal(FakeEventSource.opened.length, 3)

  latest().open()
  assert.equal(states.at(-1), 'live')
  latest().reject()
  vi.advanceTimersByTime(reconnectBase)
  assert.equal(FakeEventSource.opened.length, 4, 'success resets the backoff')

  const refreshes = onChange.mock.calls.length
  stop()
  vi.advanceTimersByTime(reconnectCap * 2)
  assert.equal(FakeEventSource.opened.length, 4)
  assert.equal(latest().readyState, FakeEventSource.CLOSED)
  assert.equal(onChange.mock.calls.length, refreshes)
})

test('a server that keeps refusing is retried at most once per cap', () => {
  vi.spyOn(Math, 'random').mockReturnValue(1)
  const stop = watchLiveUpdates({ onChange: () => {}, onState: () => {} })
  for (let attempt = 0; attempt < 12; attempt++) {
    FakeEventSource.opened.at(-1)!.reject()
    vi.advanceTimersByTime(reconnectCap)
  }
  const before = FakeEventSource.opened.length
  FakeEventSource.opened.at(-1)!.reject()
  vi.advanceTimersByTime(reconnectCap - 1)
  assert.equal(FakeEventSource.opened.length, before)
  stop()
})
