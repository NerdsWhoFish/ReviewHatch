import assert from 'node:assert/strict'
import { test } from 'vitest'
import { highlightSyntax } from '../src/syntax-engine.ts'
import { syntaxLanguage } from '../src/syntax-language.ts'

test('maps reviewed paths to Fjord grammars', () => {
  assert.equal(syntaxLanguage('web/main.tsx'), 'tsx')
  assert.equal(syntaxLanguage('infra/modules/storage.TFVARS'), 'hcl')
  assert.equal(syntaxLanguage('containers/Dockerfile.dev'), 'docker')
  assert.equal(syntaxLanguage('README'), undefined)
  assert.equal(syntaxLanguage('unknown.constructor'), undefined)
  assert.deepEqual(highlightSyntax({ language: 'unknown', source: 'text' }), [])
})

test('full snapshots retain independent multiline lexical state and exact columns', () => {
  const before = ['// comment', '/* unchanged line', '    print("Hello 🦉")', '*/', 'type Count int']
  const after = ['// comment', '', '    print("Hello 🦉")', '', 'type Count int']
  const oldRows = highlightSyntax({ language: 'go', source: before.join('\r\n') })
  const newRows = highlightSyntax({ language: 'go', source: after.join('\n') })
  assert.equal(oldRows[2].length, 1)
  assert.equal(oldRows[2][0].kind, 'comment')
  const token = newRows[2].find(token => token.kind === 'string')
  assert.ok(token)
  assert.equal(after[2].slice(token.start, token.end), '"Hello 🦉"')
  assert.equal(newRows[4][0].kind, 'keyword')
})
