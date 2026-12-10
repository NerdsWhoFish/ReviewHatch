import { StrictMode, useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import './styles.css'

type Health = 'pending' | 'reachable' | 'unreachable'

const messages: Record<Health, string> = {
  pending: 'Checking connection',
  reachable: 'Server reachable',
  unreachable: 'Server unreachable',
}

async function checkHealth(signal: AbortSignal): Promise<Health> {
  const response = await fetch('/api/health', { signal })
  if (!response.ok) return 'unreachable'

  const data: unknown = await response.json()
  return data !== null && typeof data === 'object' && 'status' in data && data.status === 'ok'
    ? 'reachable'
    : 'unreachable'
}

function App() {
  const [health, setHealth] = useState<Health>('pending')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const request = new AbortController()
    const signal = AbortSignal.any([request.signal, AbortSignal.timeout(5000)])

    void checkHealth(signal).then(
      (result) => { if (!request.signal.aborted) setHealth(result) },
      () => { if (!request.signal.aborted) setHealth('unreachable') },
    )
    return () => request.abort()
  }, [attempt])

  function checkAgain() {
    if (health === 'pending') return
    setHealth('pending')
    setAttempt((previous) => previous + 1)
  }

  return (
    <main className="workspace">
      <h1>ReviewHatch</h1>
      <section className="connection" aria-labelledby="connection-title" data-health={health}>
        <div>
          <h2 id="connection-title">Local connection</h2>
          <p className="health" role="status"><span className="signal" aria-hidden="true" />{messages[health]}</p>
          {health === 'unreachable' && <p className="detail">Check that the ReviewHatch server is running.</p>}
          <code>GET /api/health</code>
        </div>
        <button type="button" aria-disabled={health === 'pending'} onClick={checkAgain}>Check again</button>
      </section>
    </main>
  )
}

const root = document.getElementById('root')
if (root === null) throw new Error('ReviewHatch root element is missing')

createRoot(root).render(<StrictMode><App /></StrictMode>)
