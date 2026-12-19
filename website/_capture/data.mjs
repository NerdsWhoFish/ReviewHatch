const stamp = new Date().toISOString()
const retryPath = 'internal/webhook/retry.go'
const testPath = 'internal/webhook/retry_test.go'
const file = (path, before, after) => ({ path, before, after })
const before = `package webhook

import "time"

func retryDelay(attempt int) time.Duration {
	delay := time.Second << attempt
	return delay
}
`
const after = `package webhook

import "time"

const maxDelay = 30 * time.Second

func retryDelay(attempt int) time.Duration {
	if attempt >= 5 {
		return maxDelay
	}
	return time.Second << attempt
}
`
const tests = `package webhook

import (
	"testing"
	"time"
)

func TestRetryDelayCapsBackoff(t *testing.T) {
	if got := retryDelay(100); got != 30*time.Second {
		t.Fatalf("retry delay = %s, want 30s", got)
	}
}
`
const primary = file(retryPath, before, after)
const testFile = file(testPath, null, tests)
const profiles = [
  { name: 'correctness', harness: 'codex', model: 'gpt-5.4', effort: 'medium', enabled: true,
    description: 'Checks failure paths, edge cases, and compatibility.' },
  { name: 'regressions', harness: 'claude', effort: 'high', enabled: true,
    description: 'Checks whether tests exercise the changed behavior.' },
  { name: 'observability', harness: 'codex', effort: 'low', enabled: false,
    description: 'Reviews diagnostic output and telemetry privacy.' },
]
const assignments = [
  { id: 'verdict-a', name: 'correctness', status: 'approved', reason: 'The bound is applied before the shift, so large attempts cannot overflow.' },
  { id: 'verdict-b', name: 'regressions', status: 'running' },
]
const sessions = [
  { id: 'sparrow', agent: 'codex', name: 'Sparrow API', mode: 'blocking', agentReviewers: profiles,
    description: 'Put an upper bound on webhook retry delays.' },
  { id: 'docs', agent: 'claude', name: 'Release docs', mode: 'non-blocking', description: 'Document the webhook delivery policy.' },
  { id: 'sdk', agent: 'codex', name: 'Client SDK', mode: 'non-blocking', description: 'Keep retry behavior consistent across clients.' },
]
const queue = { id: 'webhook-queue', status: 'holding', edits: 2, files: 2, expiresAt: new Date(Date.now() + 900000).toISOString() }
const tasks = [
  { step: 'Reproduce exponential backoff overflow', status: 'completed' },
  { step: 'Add the cap and a regression test', status: 'inProgress' },
  { step: 'Update the delivery guide', status: 'pending' },
]
const review = (id, title, fields = {}) => ({
  id, title, sessionId: 'sparrow', kind: 'edit', status: 'pending', mode: 'blocking',
  revision: '95fbb08d044b60a3d29ee64f89c46c8a4', updatedAt: stamp,
  annotations: [], findings: [], files: [], ...fields,
})
const prTitle = 'Add a maximum webhook retry delay'
const prFields = {
  url: 'https://github.com/example/sparrow/pull/42',
  head: '2a31d20c1cffe7c2ff3aef6808d5cd06', mergeBase: '7392b0ad2f81fdd6cc0b8edb327026aa',
  discussionStatus: 'ready', feedbackAllowed: true, dismissalRevision: 'fixture-pr',
}
export const records = [
  review('retry', 'Cap webhook retry delay', { files: [primary, testFile] }),
  review('reviewers', 'Prevent webhook retry overflow', { files: [primary, testFile], checkStage: 'reviewers', agentReviewPending: true, agentReviews: assignments }),
  review('context', 'Respect the webhook delivery deadline', {
    files: [primary, testFile], annotations: [
      { author: 'agent', id: 'context-note', body: 'The retry cap must stay at 30 seconds to fit the delivery deadline. The regression test uses attempt 100 to cover overflow.' },
    ],
  }),
  review('queued', 'Handle repeat delivery attempts', { checkStage: 'queued', status: 'linting' }),
  review('lint', 'Normalize delivery headers', { checkStage: 'lint', status: 'linting' }),
  review('lsp', 'Pass attempt count to retry scheduler', { checkStage: 'lsp', status: 'linting' }),
  review('applied', 'Add delivery attempt logging', { status: 'applied', mode: 'non-blocking' }),
  review('checks', 'Return a bounded retry duration', {
    files: [file(retryPath, before, after.replace('return maxDelay', 'return attempt'))], status: 'check_failed',
    reason: 'Required checks rejected the proposal before the write.',
    findings: [{ linter: 'gopls', path: retryPath, line: 9, column: 10, rule: 'IncompatibleAssign', severity: 'error',
      message: 'cannot use attempt (variable of type int) as time.Duration value in return statement', blocking: true }],
  }),
  review('navigation', 'Cap webhook retry delay', { files: [primary], navigationPaths: [retryPath] }),
  review('inline', 'Cap webhook retry delay', {
    files: [primary], humanDrafts: [
      { id: 'feedback', path: retryPath, side: 'new', line: 8, endLine: 10, body: 'Please add a test for attempt 5 so the cutoff is explicit.' },
    ],
  }),
  review('branch', 'Review webhook delivery backoff', {
    kind: 'local-change', files: [primary, testFile, file('internal/webhook/policy.go', null, 'package webhook\n\nconst defaultAttempts = 8\n')],
    localChange: { base: 'main', mergeBase: '7392b0ad2f81fdd6cc0b8edb327026aa' },
  }),
  review('question', 'Choose a retry policy', {
    kind: 'question', questions: [
      { id: 'cap', header: 'Retry cap', question: 'How long should we wait between webhook retries?', isOther: true,
        options: [
          { label: '30 seconds', description: 'Retry quickly and keep the delivery deadline predictable.' },
          { label: '60 seconds', description: 'Give a recovering endpoint more time before the next attempt.' },
        ] },
    ],
  }),
  review('markdown', 'Review the webhook rollout plan', {
    sessionId: 'docs', kind: 'markdown', status: 'open',
    markdown: `# Webhook retry rollout

## Why this is changing

The current exponential delay can exceed the delivery deadline
when an endpoint stays unavailable for several attempts.

## Plan

1. Cap the retry delay at 30 seconds.
2. Add a regression test for large attempt counts.
3. Roll out to the staging delivery worker first.

## Verification

- Verify delivery after a temporary endpoint outage.
- Confirm backoff never exceeds the configured cap.
`,
    annotations: [{ id: 'md-a', author: 'human', path: 'document.md', side: 'new', line: 12,
      body: 'Wait for one successful staging delivery before sending production traffic.' }],
  }),
  review('pr', prTitle, {
    sessionId: 'sdk', kind: 'github-pr', files: [primary], pullRequest: { ...prFields, path: retryPath },
    prGroup: { files: [{ id: 'pr', path: retryPath, status: 'pending' }, { id: 'pr-test', path: testPath, status: 'approved' }], pending: 1 },
    annotations: [{ id: 'github-note', author: 'github', username: 'mira-dev', body: 'Can we explain the 30-second cap in the delivery guide?' }],
  }),
  review('pr-test', prTitle, {
    sessionId: 'sdk', kind: 'github-pr', files: [testFile], status: 'approved', pullRequest: { ...prFields, path: testPath },
  }),
]
const scenarios = new Map([
  ['review-inbox', ['retry', 'question', 'reviewers', 'applied', 'markdown', 'pr']],
  ['review-modes', ['retry', 'applied', 'markdown', 'pr']],
  ['edit-queue', ['applied', 'markdown', 'pr']],
  ['agent-reviewers', ['reviewers', 'retry', 'applied']],
  ['reviewer-context', ['context', 'markdown', 'pr']],
  ['required-checks', ['queued', 'lint', 'lsp', 'checks', 'applied']],
  ['code-navigation', ['navigation', 'retry', 'markdown']],
  ['inline-feedback', ['inline', 'question', 'markdown']],
  ['local-changes', ['branch', 'markdown', 'pr']],
  ['github-prs', ['pr', 'markdown', 'retry']],
  ['questions-and-tasks', ['question', 'retry', 'applied']],
  ['markdown-reviews', ['markdown', 'retry', 'pr']],
])

export function inbox(scenario) {
  const selected = scenarios.get(scenario) ?? scenarios.get('review-inbox')
  const shown = sessions.map(session => {
    if (session.id !== 'sparrow') return session
    if (scenario === 'edit-queue') return { ...session, editQueue: queue }
    if (scenario === 'questions-and-tasks') return { ...session, tasks }
    return session
  })
  return { sessions: shown, reviews: selected.map(id => records.find(record => record.id === id)),
    recentActivityLimit: 10, reviewSound: false, theme: { base: 'dracula' } }
}

function documentSymbol(name, kind, line, character) {
  return { name, kind, selectionRange: { start: { line, character } } }
}

export function navigation({ action, side, path, line }) {
  const earlier = side === 'old'
  if (action === 'documentSymbol') {
    if (path === testPath) return { result: [documentSymbol('TestRetryDelayCapsBackoff', 12, 7, 5)] }
    return { result: [
      ...(earlier ? [] : [documentSymbol('maxDelay', 14, 4, 6)]),
      documentSymbol('retryDelay', 12, earlier ? 4 : 6, 5),
    ] }
  }
  if (action === 'capabilities') return { actions: ['hover'] }
  if (action === 'hover') {
    const declaration = !earlier && (line === 5 || line === 9)
      ? 'const maxDelay time.Duration = 30 * time.Second'
      : 'func retryDelay(attempt int) time.Duration'
    return { result: { contents: { kind: 'markdown', value: '```go\n' + declaration + '\n```' } } }
  }
  return { result: [] }
}
