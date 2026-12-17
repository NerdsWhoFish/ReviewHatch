import assert from 'node:assert/strict'
import { test } from 'vitest'
import { applyTheme, watchPendingReviews } from '../src/appearance.ts'

test('only newly pending review IDs trigger a chime', () => {
  const observe = watchPendingReviews()
  const old = { id: 'existing', status: 'pending' }
  const fresh = { id: 'new', status: 'pending' }
  assert.equal(observe(undefined), false)
  assert.equal(observe([old]), false)
  assert.equal(observe([old, { ...fresh, status: 'linting' }]), false)
  assert.equal(observe([old, fresh]), true)
  assert.equal(observe([old, fresh]), false)
  assert.equal(observe(undefined), false)
  assert.equal(observe([fresh]), false)
  assert.equal(observe([]), false)
  assert.equal(observe([old, fresh]), false)
  assert.equal(observe([fresh, { id: 'another', status: 'pending' }]), true)
})

test('switching themes removes old overrides and ignores unsupported colors', () => {
  const colors = new Map<string, string>()
  const dataset = { theme: '' }
  const root = {
    dataset,
    style: {
      setProperty: (property: string, value: string) => colors.set(property, value),
      removeProperty: (property: string) => colors.delete(property),
    },
  } as unknown as HTMLElement
  applyTheme(root, {
    base: 'alucard',
    colors: { accent: '#123456', background: 'url(https://example.invalid)', unknown: '#abcdef' },
  })
  assert.equal(dataset.theme, 'alucard')
  assert.deepEqual([...colors], [['--accent', '#123456']])
  applyTheme(root, { base: 'dracula' })
  assert.equal(dataset.theme, 'dracula')
  assert.equal(colors.size, 0)
})
