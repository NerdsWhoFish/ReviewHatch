import assert from 'node:assert/strict'
import { test } from 'vitest'
import { chooseCommentRange, commentDisplayLocation, validCommentRange } from '../src/review-comment-range.ts'
import type { Location } from '../src/review-api.ts'

const first: Location = { path: 'main.go', side: 'old', line: 2, column: 1 }
const last = { ...first, line: 5 }

test('notes display at the inclusive end on the selected side without moving the stored start', () => {
  for (const [start, end] of [[first, last], [last, first]] as const) {
    const range = chooseCommentRange(start, end, 5)!
    assert.deepEqual(commentDisplayLocation(range.target, range.endLine), last)
    assert.deepEqual(range.target, first)
  }
  assert.deepEqual(commentDisplayLocation(first), first)
})

test('line ranges keep their version and normalize reversed selections', () => {
  for (const [start, end] of [[first, last], [last, first]] as const) {
    assert.deepEqual(chooseCommentRange(start, end, 5), { target: first, endLine: 5 })
  }
  assert.deepEqual(chooseCommentRange(first, first, 5), { target: first, endLine: undefined })
})

test('line ranges stay on one version of one file and within its bounds', () => {
  assert.equal(chooseCommentRange(first, { ...last, side: 'new' }, 5), null)
  assert.equal(chooseCommentRange(first, { ...last, path: 'other.go' }, 5), null)
  assert.equal(chooseCommentRange(first, last, 4), null)
  assert.equal(validCommentRange(2, 1, 5), false)
  assert.equal(validCommentRange(2, 2.5, 5), false)
  assert.equal(validCommentRange(0, undefined, 5), false)
  assert.equal(validCommentRange(5, undefined, 5), true)
})
