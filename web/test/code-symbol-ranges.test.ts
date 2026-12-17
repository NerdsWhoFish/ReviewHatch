import assert from 'node:assert/strict'
import { test } from 'vitest'
import { codeSymbolRanges } from '../src/code-symbol-ranges.ts'

test('symbol ranges keep UTF-16 columns and skip styled literals and comments', () => {
  const text = '🦉 print("text") // comment'
  const symbols = codeSymbolRanges(text, [
    { start: 9, end: 15, kind: 'string' },
    { start: 17, end: text.length, kind: 'comment' },
  ])
  assert.deepEqual(symbols, [{ start: 3, end: 8 }])
  assert.equal(text.slice(symbols[0].start, symbols[0].end), 'print')
  assert.deepEqual(codeSymbolRanges('café $prix'), [{ start: 0, end: 4 }, { start: 5, end: 10 }])
})

test('oversized and unusually dense lines stay plain without creating buttons', () => {
  assert.deepEqual(codeSymbolRanges('identifier'.repeat(500)), [])
  assert.deepEqual(codeSymbolRanges('value '.repeat(129)), [])
})
