import assert from 'node:assert/strict'
import test from 'node:test'
import { hunksForDiff, lineCount, linesForDiff, selectedRow } from '../src/diff.ts'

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

test('selected ranges reveal their whole interval and match only the chosen side', () => {
  const selection = { path: 'file', side: 'old' as const, line: 4, endLine: 24, column: 1 }
  assert.equal(selectedRow(selection, undefined, 10), false)
  assert.equal(selectedRow(selection, 24, 26), true)
  assert.equal(selectedRow(selection, 25, 24), false)
  assert.equal(selectedRow({ ...selection, endLine: undefined }, 5, 4), false)
  const before = Array.from({ length: 45 }, (_, index) => `line ${index + 1}\n`).join('')
  const hunks = hunksForDiff(linesForDiff(before, before), new Set(), selection)
  const visible = hunks.filter(hunk => !hunk.omitted).flatMap(hunk => hunk.lines.map(row => row.old))
  for (let line = 4; line <= 24; line++) assert.ok(visible.includes(line))
  assert.ok(!visible.includes(40))
})
