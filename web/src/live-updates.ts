export type ConnectionState = 'connecting' | 'live' | 'reconnecting'

export const reconnectBase = 2_000
export const reconnectCap = 60_000
const staleAfter = 25_000
const watchInterval = 2_000

// Equal jitter: half the window is fixed so retries never bunch at zero.
export function reconnectDelay(failures: number, random: () => number = Math.random): number {
  const window = Math.min(reconnectCap, reconnectBase * 2 ** Math.max(0, failures - 1))
  return window / 2 + random() * (window / 2)
}

export function watchLiveUpdates({ url = '/api/events', onChange, onState }: {
  url?: string
  onChange: () => void
  onState: (state: ConnectionState) => void
}): () => void {
  let stream: EventSource | undefined
  let lastSignal = 0
  let failures = 0
  let retry: ReturnType<typeof setTimeout> | undefined
  const visible = () => document.visibilityState !== 'hidden'

  function connect() {
    clearTimeout(retry)
    retry = undefined
    stream?.close()
    lastSignal = Date.now()
    const events = new EventSource(url)
    stream = events
    function alive() {
      lastSignal = Date.now()
      failures = 0
      onState('live')
    }
    function changed() {
      alive()
      onChange()
    }
    events.addEventListener('changed', changed)
    events.addEventListener('heartbeat', alive)
    events.onopen = changed
    events.onerror = () => {
      onState('reconnecting')
      if (events.readyState === EventSource.CLOSED) reconnectLater()
    }
  }

  function reconnectLater() {
    if (retry !== undefined || !visible()) return
    failures++
    retry = setTimeout(() => {
      retry = undefined
      onChange()
      connect()
    }, reconnectDelay(failures))
  }

  function resume() {
    if (!visible()) return
    onChange()
    if (stream?.readyState !== EventSource.OPEN) connect()
  }

  connect()
  const monitor = setInterval(() => {
    if (!visible()) return
    if (stream?.readyState !== EventSource.CLOSED && Date.now() - lastSignal < staleAfter) return
    onState('reconnecting')
    reconnectLater()
  }, watchInterval)
  window.addEventListener('focus', resume)
  document.addEventListener('visibilitychange', resume)
  return () => {
    clearInterval(monitor)
    clearTimeout(retry)
    window.removeEventListener('focus', resume)
    document.removeEventListener('visibilitychange', resume)
    stream?.close()
  }
}
