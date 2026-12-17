import assert from 'node:assert/strict'
import { test } from 'vitest'
import { emptyDraft, parseDraft } from '../src/review-draft.ts'

test('parseDraft restores a well-formed draft', () => {
  const draft = {
    comments: [
      { id: 'a', body: 'General' },
      { id: 'b', body: 'Inline', path: 'a.go', side: 'new', line: 3, endLine: 5 },
    ],
    editor: { target: { path: 'a.go', side: 'old', line: 2, column: 1 }, body: 'typing', pivot: 2 },
  }
  assert.deepEqual(parseDraft(JSON.stringify(draft)), draft)
})

test('parseDraft drops malformed entries instead of trusting storage', () => {
  const stored = JSON.stringify({
    comments: [
      { id: 'ok', body: 'Keep me' },
      { id: 'no-body' },
      { id: 'blank', body: '   ' },
      { id: 'bad-side', body: 'x', path: 'a.go', side: 'left', line: 3 },
      { id: 'backwards', body: 'x', path: 'a.go', side: 'new', line: 5, endLine: 2 },
      { id: 'partial', body: 'x', path: 'a.go' },
      'string',
      null,
    ],
    editor: { target: { path: 'a.go', side: 'new', line: -1, column: 1 }, body: 'x' },
  })
  assert.deepEqual(parseDraft(stored), { comments: [{ id: 'ok', body: 'Keep me' }], editor: null })
})

test('parseDraft ignores unparsable or wrongly shaped storage', () => {
  for (const text of [null, '', '{', '[]', '"draft"', '{"comments":{}}', '{"editor":null}']) {
    assert.equal(parseDraft(text), emptyDraft, String(text))
  }
})
