import assert from 'node:assert/strict'
import { test } from 'vitest'
import { fileSelections, hunksForDiff, lineCount, linesForDiff, reviewDiff, selectedRow } from '../src/diff.ts'

test('reports a bounded inline diff without losing either changed line', () => {
  const long = 'a'.repeat(1025)
  const result = reviewDiff(long + 'b\n', long + 'c\n')
  assert.equal(result.inlineLimited, true)
  assert.deepEqual(result.lines.map(line => line.kind), ['remove', 'add'])
})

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

test('inline highlights cover only diverging characters, including whole Unicode code points', () => {
  const lines = linesForDiff('const retries = 3; // 🧪\n', 'const retries = 5; // ✅\n')
  assert.deepEqual(lines.map(line => line.changes?.map(({ start, end }) => line.text.slice(start, end))), [
    ['3', '🧪'],
    ['5', '✅'],
  ])
})

test('inline highlights align similar lines across an unrelated insertion', () => {
  const lines = linesForDiff('const retries = 3;\nconst timeout = 100;\n',
    'const retries = 5;\nmetrics.record();\nconst timeout = 200;\n')
  assert.deepEqual(lines.map(line => line.changes?.map(({ start, end }) => line.text.slice(start, end))), [
    ['3'], ['1'], ['5'], undefined, ['2'],
  ])
})

test('incidental matching letters do not fragment a renamed part of an identifier', () => {
  const lines = linesForDiff('const previousAccount = getAccount(userId)\n',
    'const currentAccount = getAccount(userId)\n')
  assert.deepEqual(lines.map(line => line.changes?.map(({ start, end }) => line.text.slice(start, end))), [
    ['previous'], ['current'],
  ])
})

test('unrelated replacements and line ending changes retain only the line highlight', () => {
  const lines = linesForDiff('    yellow\nkeep\nreturn status;\r\n', '    crimson\nkeep\nreturn status;\n')
  assert.ok(lines.every(line => line.changes === undefined))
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

test('a gutter drag paints its preview without moving the captured hunk until release', () => {
  const before = Array.from({ length: 50 }, (_, index) => `line ${index + 1}\n`).join('')
  const lines = linesForDiff(before, before.replace('line 16\n', 'replacement\n'))
  const target = { path: 'mixed.txt', side: 'new' as const, line: 13, column: 1 }
  const committed = { ...target, line: 32, endLine: 40 }
  const hunkStart = (selection: Parameters<typeof hunksForDiff>[2]) =>
    hunksForDiff(lines, new Set(), selection).find(hunk => !hunk.omitted && hunk.lines.some(row => row.new === 13))?.key
  const during = fileSelections(target.path, committed, { target, endLine: 18 })
  assert.equal(during.layoutSelection, committed)
  assert.equal(hunkStart(during.layoutSelection), hunkStart(committed))
  assert.ok(selectedRow(during.selected, undefined, 18))
  assert.equal(fileSelections('other.txt', committed, { target, endLine: 18 }).selected, null)
  const released = fileSelections(target.path, { ...target, endLine: 18 }, null)
  assert.notEqual(hunkStart(released.layoutSelection), hunkStart(committed))
})

test('inspecting one line highlights it without moving the hunk containing the symbol menu', () => {
  const before = Array.from({ length: 20 }, (_, index) => `line ${index + 1}\n`).join('')
  const lines = linesForDiff(before, before.replace('line 8\n', 'replacement\n'))
  const selected = { path: 'mixed.txt', side: 'new' as const, line: 6, column: 1 }
  const point = fileSelections(selected.path, selected, null)
  assert.ok(selectedRow(point.selected, undefined, 6))
  assert.deepEqual(hunksForDiff(lines, new Set(), point.layoutSelection), hunksForDiff(lines, new Set()))
})
