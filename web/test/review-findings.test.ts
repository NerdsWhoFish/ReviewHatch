import assert from 'node:assert/strict'
import { test } from 'vitest'
import { groupFindings } from '../src/review-findings.ts'

test('groups lint findings by proposed line or fallback and deduplicates blocked reports', () => {
  const files = new Map([
    ['first.go', { new: 80 }],
    ['second.go', { new: 1 }],
    ['removed.go', { new: 0 }],
  ])
  const warning = { linter: 'go-lint', path: 'first.go', line: 55, column: 3, severity: 'warning', message: 'Improve this.' }
  const blocked = { ...warning, blocking: true }
  const differentColumn = { ...warning, column: 4 }
  const lastLine = { ...warning, path: 'second.go', line: 1 }
  const fileOnly = { ...warning, line: undefined }
  const missingLine = { ...warning, line: 81 }
  const removed = { ...warning, path: 'removed.go', line: 1 }
  const missingFile = { ...warning, path: 'third.go' }
  const global = { ...warning, path: undefined }
  const groups = groupFindings([
    warning, blocked, warning, differentColumn, lastLine, fileOnly, missingLine, removed, missingFile, global,
  ], files)

  assert.deepEqual(groups.byFile.get('first.go')?.byLine.get(55), [blocked, differentColumn])
  assert.deepEqual(groups.byFile.get('first.go')?.unlocated, [fileOnly, missingLine])
  assert.deepEqual(groups.byFile.get('second.go')?.byLine.get(1), [lastLine])
  assert.deepEqual(groups.byFile.get('removed.go')?.unlocated, [removed])
  assert.deepEqual(groups.unlocated, [missingFile, global])
})
