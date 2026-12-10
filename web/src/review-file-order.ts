import type { FileDiff } from './review-api'

interface FileNode {
  kind: 'file'
  name: string
  file: FileDiff
}

interface FolderNode {
  kind: 'folder'
  name: string
  path: string
  children: ReviewFileNode[]
}

export type ReviewFileNode = FileNode | FolderNode

const names = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

export function buildReviewFileTree(files: readonly FileDiff[]): ReviewFileNode[] {
  const root: ReviewFileNode[] = []
  const folders = new Map<string, FolderNode>()

  for (const file of files) {
    const parts = file.path.split('/')
    const name = parts.pop() ?? file.path
    let children = root
    let path = ''
    for (const part of parts) {
      path = path ? path + '/' + part : part
      let folder = folders.get(path)
      if (!folder) {
        folder = { kind: 'folder', name: part, path, children: [] }
        folders.set(path, folder)
        children.push(folder)
      }
      children = folder.children
    }
    children.push({ kind: 'file', name, file })
  }

  function sort(nodes: ReviewFileNode[]) {
    nodes.sort((a, b) => a.kind === b.kind
      ? names.compare(a.name, b.name) || a.name.localeCompare(b.name)
      : a.kind === 'folder' ? -1 : 1)
    for (const node of nodes) if (node.kind === 'folder') sort(node.children)
  }
  sort(root)
  return root
}

export function reviewFilesInTreeOrder(nodes: readonly ReviewFileNode[]): FileDiff[] {
  return nodes.flatMap(node => node.kind === 'folder' ? reviewFilesInTreeOrder(node.children) : [node.file])
}
