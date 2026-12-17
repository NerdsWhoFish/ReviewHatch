// @vitest-environment happy-dom
import { act, Profiler } from 'react'
import { createRoot } from 'react-dom/client'
import { test } from 'vitest'
import type { Review } from '../src/review-api.ts'
import { ReviewPanel } from '../src/review-panel.tsx'
import { changeField, largeReview } from './render-helpers.ts'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// Measures React work per keystroke in an open inline comment on a large diff.
test('typing in an inline comment', async () => {
  const review: Review = largeReview({ files: 4, lines: 1500 })
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  const commits: number[] = []
  await act(async () => root.render(
    <Profiler id="review" onRender={(_id, _phase, duration) => { commits.push(duration) }}>
      <ReviewPanel review={review} wrapLines onWrapLinesChange={() => {}} sessionLabel={undefined} backTo="#inbox"
        onRefresh={() => {}} onComplete={() => {}} onSelectPRFile={() => {}} onDismissPR={() => {}} />
    </Profiler>,
  ))
  const rows = container.querySelectorAll('[data-comment-row]').length
  const gutter = container.querySelector<HTMLButtonElement>('button[aria-label="Comment on after line 25"]')
  if (!gutter) throw new Error('gutter missing')
  await act(async () => gutter.click())
  const field = container.querySelector<HTMLTextAreaElement>('#review-note')
  if (!field) throw new Error('editor missing')

  commits.length = 0
  const text = 'This needs a closer look.'
  const started = performance.now()
  for (let index = 1; index <= text.length; index++) {
    await act(async () => changeField(field, text.slice(0, index)))
  }
  const elapsed = performance.now() - started
  const total = commits.reduce((sum, value) => sum + value, 0)
  console.log(JSON.stringify({
    rows, keystrokes: text.length,
    reactMsPerKeystroke: Number((total / text.length).toFixed(2)),
    wallMsPerKeystroke: Number((elapsed / text.length).toFixed(2)),
  }))
  act(() => root.unmount())
})
