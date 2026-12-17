import assert from 'node:assert/strict'
import { test } from 'vitest'
import { editContext, editFiles, enabledActions, hoverBlocks, locations, outline, outlineKind } from '../src/navigation-result.ts'

const range = { start: { line: 0, character: 2 }, end: { line: 0, character: 5 } }
const edit = { range, newText: 'next' }

test('rename and action previews preserve both workspace edit representations and UTF-16 ranges', () => {
  const changes = { changes: { 'main.go': [edit] } }
  const documentChanges = { documentChanges: [{ textDocument: { uri: 'main.go' }, edits: [edit] }] }
  const preview = editFiles(documentChanges)
  assert.deepEqual(preview, editFiles(changes))
  assert.deepEqual(editContext(['🦉old()'], preview.files.get('main.go')![0]), { before: '🦉old()', after: '🦉next()' })
  assert.deepEqual(enabledActions([{ title: 'Command' }, { title: 'Disabled', edit: changes, disabled: {} },
    { title: 'Fix', edit: documentChanges }]).map(action => action.title), ['Fix'])
})

test('hover renders plaintext, fenced markdown and legacy marked strings as content', () => {
  assert.deepEqual(hoverBlocks({ contents: [{ language: 'go', value: 'type T struct{}' }, 'Details'] }),
    [{ code: true, text: 'type T struct{}' }, { code: false, text: 'Details' }])
  assert.deepEqual(hoverBlocks({ contents: { kind: 'markdown', value: '```go\nfunc F()\n```\nDocs' } }),
    [{ code: true, text: 'func F()' }, { code: false, text: 'Docs' }])
  assert.deepEqual(hoverBlocks({ contents: { kind: 'plaintext', value: 'var s Sample' } }), [{ code: true, text: 'var s Sample' }])
})

test('links and both native outline shapes retain path, side and selection range', () => {
  const target = { path: 'target.go', side: 'old', line: 1, column: 3 }
  assert.deepEqual(locations({ targetUri: 'target.go', targetSelectionRange: range }, 'old'), [target])
  const rows = outline([{ name: 'A', kind: 23, range, children: [{ name: 'B', kind: 6, selectionRange: range }] },
    { name: 'C', location: { uri: 'target.go', range } }], 'entry.go', 'old')
  assert.deepEqual(rows.map(row => [row.name, row.depth, row.location.path]), [['A', 0, 'entry.go'], ['B', 1, 'entry.go'], ['C', 0, 'target.go']])
  assert.deepEqual(rows.map(row => outlineKind(row.kind).label), ['Struct', 'Method', 'Symbol'])
})
