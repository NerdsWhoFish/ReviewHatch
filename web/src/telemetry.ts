type Operation =
  | 'app.render'
  | 'inbox.load'
  | 'inbox.notification'
  | 'review.load'
  | 'review.decision'
  | 'review.agent_reviewer_skip'
  | 'question.answer'
  | 'session.mode'
  | 'session.agent_reviewers'
  | 'session.close'
  | 'syntax.highlight'
  | 'navigation.inspect'
  | 'review.pr.dismiss'
  | 'source.load'

interface Settings {
  enabled: boolean
  version: string
  environment: string
}

const path = '/api/telemetry'
const operations: Operation[] = [
  'app.render', 'inbox.load', 'inbox.notification', 'review.load', 'review.decision',
  'session.mode', 'session.agent_reviewers', 'review.agent_reviewer_skip', 'navigation.inspect', 'source.load',
  'session.close', 'syntax.highlight', 'question.answer', 'review.pr.dismiss',
]
let telemetry: { captureError(error: unknown, operation?: string): void } | undefined

export async function startTelemetry() {
  try {
    const response = await fetch(path, { signal: AbortSignal.timeout(5000) })
    if (!response.ok) return
    const config = await response.json() as Settings
    if (!config.enabled) return
    const { initializeTelemetry } = await import('@nerdswhofish/browser-telemetry')
    telemetry = initializeTelemetry({
      url: new URL(path, location.origin).href,
      local: true,
      app: { name: 'reviewhatch', version: config.version, environment: config.environment },
      routes: ['/', '/api/inbox', '/api/events', path],
      operations,
    })
  } catch {
    // The review UI is usable when optional telemetry cannot start.
  }
}

export function captureError(error: unknown, operation: Operation) {
  telemetry?.captureError(error, operation)
}

export function captureRequestError(url: string, error: unknown) {
  const pathname = url.split('?')[0]
  if (pathname.endsWith('/dismiss-pr')) {
    captureError(error, 'review.pr.dismiss')
    return
  }
  if (pathname.endsWith('/agent-reviewers/skip')) {
    captureError(error, 'review.agent_reviewer_skip')
    return
  }
  if (pathname.endsWith('/agent-reviewers')) {
    captureError(error, 'session.agent_reviewers')
    return
  }
  const operation: Operation = pathname === '/api/inbox' ? 'inbox.load'
    : pathname.endsWith('/answer') ? 'question.answer'
      : pathname.endsWith('/decision') ? 'review.decision'
      : pathname.endsWith('/mode') ? 'session.mode'
        : pathname.endsWith('/close') ? 'session.close'
        : pathname.endsWith('/navigate') ? 'navigation.inspect'
          : pathname.endsWith('/source') ? 'source.load'
            : 'review.load'
  captureError(error, operation)
}
