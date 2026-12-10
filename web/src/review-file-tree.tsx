import type { CSSProperties } from 'react'
import { useMemo } from 'react'
import type { FileDiff } from './review-api'
import './review-file-tree.css'

type FileNode = { kind: 'file'; name: string; path: string; change: 'Added' | 'Modified' | 'Removed' }
type FolderNode = { kind: 'folder'; name: string; path: string; children: Node[] }
type Node = FileNode | FolderNode

const compareNames = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

function buildTree(files: FileDiff[]): Node[] {
  const root: Node[] = []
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
    const change = file.before === null ? 'Added' : file.after === null ? 'Removed' : 'Modified'
    children.push({ kind: 'file', path: file.path, name, change })
  }

  function sort(nodes: Node[]) {
    nodes.sort((a, b) => a.kind === b.kind ? compareNames.compare(a.name, b.name) : a.kind === 'folder' ? -1 : 1)
    for (const node of nodes) if (node.kind === 'folder') sort(node.children)
  }
  sort(root)
  return root
}

function FileName({ name }: { name: string }) {
  const dot = name.lastIndexOf('.')
  return <span className="review-tree-file-label">
    <span className="review-tree-name">{dot > 0 ? name.slice(0, dot) : name}</span>
    {dot > 0 && <span className="review-tree-extension">{name.slice(dot)}</span>}
  </span>
}

export function ReviewFileTree({ files, selectedPath, onSelect }: {
  files: FileDiff[]
  selectedPath: string
  onSelect: (path: string) => void
}) {
  const tree = useMemo(() => buildTree(files), [files])

  function renderNodes(nodes: Node[], depth = 0) {
    const indent = { '--file-depth': Math.min(depth, 6) } as CSSProperties
    return nodes.map(node => node.kind === 'folder'
      ? <li key={'folder:' + node.path}>
        <details open>
          <summary className="review-tree-row" style={indent} title={node.path}>
            <span className="review-tree-chevron" aria-hidden="true" />
            <span className="review-tree-folder" aria-hidden="true" />
            <span className="review-tree-name">{node.name}</span>
          </summary>
          <ul>{renderNodes(node.children, depth + 1)}</ul>
        </details>
      </li>
      : <li key={'file:' + node.path}>
        <button className="review-tree-row review-tree-file" style={indent} type="button"
          aria-current={node.path === selectedPath ? 'location' : undefined}
          aria-label={node.path} aria-description={node.change} onClick={() => onSelect(node.path)} title={node.path}>
          <FileName name={node.name} />
          <abbr className="review-tree-change" data-change={node.change} title={node.change}>{node.change[0]}</abbr>
        </button>
      </li>)
  }

  return (
    <nav className="review-file-tree" aria-label="Changed files">
      <h3>Changed files <span>{files.length}</span></h3>
      <ul>{renderNodes(tree)}</ul>
    </nav>
  )
}
