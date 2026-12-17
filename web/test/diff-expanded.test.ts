import assert from 'node:assert/strict'
import { test } from 'vitest'
import { hunksForDiff, linesForDiff, omittedRange } from '../src/diff.ts'

const before = Array.from({ length: 40 }, (_, index) => `line ${index + 1}\n`).join('')
const after = before.replace('line 1\n', 'first\n').replace('line 40\n', 'last\n')

function shape(hunks: ReturnType<typeof hunksForDiff>) {
  return hunks.map(hunk => [hunk.omitted, hunk.lines[0].old ?? hunk.lines[0].new, hunk.lines.at(-1)?.old ?? hunk.lines.at(-1)?.new])
}

test('an expanded gap stays open when a new anchor splits it', () => {
  const lines = linesForDiff(before, after)
  const collapsed = hunksForDiff(lines, new Set())
  const gap = collapsed.find(hunk => hunk.omitted)
  assert.ok(gap)
  const range = omittedRange(gap)
  assert.deepEqual(range, { start: 5, end: 36 })

  const expanded = hunksForDiff(lines, new Set(), null, [range])
  assert.deepEqual(shape(expanded), [[false, 1, 40]])

  const split = hunksForDiff(lines, new Set(['new:20']), null, [range])
  assert.deepEqual(shape(split), [[false, 1, 40]])
})

test('without the expanded range an anchor reveals only nearby context', () => {
  const lines = linesForDiff(before, after)
  const hunks = hunksForDiff(lines, new Set(['new:20']))
  assert.deepEqual(shape(hunks), [
    [false, 1, 4], [true, 5, 16], [false, 17, 23], [true, 24, 36], [false, 37, 40],
  ])
})

test('expanding part of a gap leaves the rest collapsed', () => {
  const lines = linesForDiff(before, after)
  const hunks = hunksForDiff(lines, new Set(['new:20']), null, [{ start: 24, end: 36 }])
  assert.deepEqual(shape(hunks), [[false, 1, 4], [true, 5, 16], [false, 17, 40]])
})
