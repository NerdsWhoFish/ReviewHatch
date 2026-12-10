import assert from 'node:assert/strict'
import test from 'node:test'
import { hunksForDiff, lineCount, linesForDiff } from '../src/diff.ts'

test('modified lines retain independent before and after positions', () => {
  const lines = linesForDiff('a\nremove\nb\n', 'a\nreplace\nextra\nb\n')
  assert.deepEqual(lines.map(({ kind, old, new: next }) => [kind, old, next]), [
    ['context', 1, 1],
    ['remove', 2, undefined],
    ['add', undefined, 2],
    ['add', undefined, 3],
    ['context', 3, 4],
  ])
})

test('empty files, blank lines, CRLF and EOF changes remain distinguishable', () => {
  assert.deepEqual(linesForDiff('', null), [])
  assert.equal(lineCount('\n\nlast'), 3)
  const lines = linesForDiff('one\r\n\r\nmissing', 'one\n\nmissing\n')
  assert.ok(lines.some(line => line.crlf && line.kind === 'remove'))
  assert.ok(lines.some(line => line.noNewline && line.kind === 'remove'))
  assert.ok(lines.some(line => line.text === '' && line.kind === 'add'))
})

test('hunks keep anchored context visible outside the change', () => {
  const before = Array.from({ length: 40 }, (_, index) => `line ${index + 1}\n`).join('')
  const lines = linesForDiff(before, before.replace('line 28\n', 'changed\n'))
  const hunks = hunksForDiff(lines, new Set(['old:5']))
  assert.ok(hunks.some(hunk => hunk.omitted))
  assert.ok(hunks.some(hunk => !hunk.omitted && hunk.lines.some(line => line.old === 5)))
  assert.deepEqual(hunks.flatMap(hunk => hunk.lines), lines)
})
