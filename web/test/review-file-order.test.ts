import assert from 'node:assert/strict'
import { test } from 'vitest'
import { buildReviewFileTree, reviewFilesInTreeOrder } from '../src/review-file-order.ts'

test('review files follow the folder-first natural order of the tree', () => {
  const paths = ['README.md', 'src/file10.go', 'src/file2.go', 'src/nested/main.go', 'docs/start.md', 'a.go']
  const files = paths.map(path => ({ path, before: null, after: path }))
  const tree = buildReviewFileTree(files)

  assert.deepEqual(tree.map(node => node.name), ['docs', 'src', 'a.go', 'README.md'])
  assert.deepEqual(reviewFilesInTreeOrder(tree).map(file => file.path),
    ['docs/start.md', 'src/nested/main.go', 'src/file2.go', 'src/file10.go', 'a.go', 'README.md'])
  assert.deepEqual(files.map(file => file.path), paths)
})
