import type { CSSProperties } from 'react'
import { useEffect, useLayoutEffect, useRef } from 'react'
import type { ReviewFileNode } from './review-file-order'
import './review-file-tree.css'

function FileName({ name }: { name: string }) {
  const dot = name.lastIndexOf('.')
  return <span className="review-tree-file-label">
    <span className="review-tree-name">{dot > 0 ? name.slice(0, dot) : name}</span>
    {dot > 0 && <span className="review-tree-extension">{name.slice(dot)}</span>}
  </span>
}

export function ReviewFileTree({ tree, count, selectedPath, onSelect }: {
  tree: ReviewFileNode[]
  count: number
  selectedPath: string
  onSelect: (path: string) => void
}) {
  const rail = useRef<HTMLUListElement>(null)

  useLayoutEffect(() => {
    const navigator = rail.current?.closest<HTMLElement>('.review-file-navigator')
    const viewport = navigator?.closest<HTMLElement>('.review-area')
    if (!navigator || !viewport) return
    let frame = 0
    let previous = -1
    function measure() {
      frame = 0
      if (!viewport || !navigator) return
      const height = Math.floor(viewport.getBoundingClientRect().bottom - navigator.getBoundingClientRect().top)
      if (height === previous) return
      previous = height
      navigator.style.setProperty('--rail-room', height + 'px')
    }
    function schedule() {
      if (!frame) frame = window.requestAnimationFrame(measure)
    }
    // The rail starts below the review heading, then sticks as it scrolls away.
    measure()
    viewport.addEventListener('scroll', schedule, { passive: true })
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(schedule)
    observer?.observe(viewport)
    const heading = viewport.querySelector('.review-header')
    if (heading) observer?.observe(heading)
    return () => {
      viewport.removeEventListener('scroll', schedule)
      observer?.disconnect()
      window.cancelAnimationFrame(frame)
      navigator.style.removeProperty('--rail-room')
    }
  }, [])

  useEffect(() => {
    const viewport = rail.current
    const row = viewport?.querySelector('[aria-current="location"]')
    if (!viewport || !row) return
    for (let node = row.parentElement; node && node !== viewport; node = node.parentElement) {
      if (node instanceof HTMLDetailsElement) node.open = true
    }
    const bounds = viewport.getBoundingClientRect()
    const target = row.getBoundingClientRect()
    if (target.top < bounds.top) viewport.scrollTop += target.top - bounds.top
    else if (target.bottom > bounds.bottom) viewport.scrollTop += target.bottom - bounds.bottom
  }, [selectedPath])

  function renderNodes(nodes: ReviewFileNode[], depth = 0) {
    const indent = { '--file-depth': Math.min(depth, 6) } as CSSProperties
    return nodes.map(node => {
      if (node.kind === 'folder') return <li key={'folder:' + node.path}>
        <details open>
          <summary className="review-tree-row" style={indent} title={node.path}>
            <span className="review-tree-chevron" aria-hidden="true" />
            <span className="review-tree-folder" aria-hidden="true" />
            <span className="review-tree-name">{node.name}</span>
          </summary>
          <ul>{renderNodes(node.children, depth + 1)}</ul>
        </details>
      </li>
      const { path, before, after } = node.file
      const change = before === null ? 'Added' : after === null ? 'Removed' : 'Modified'
      return <li key={'file:' + path}>
        <button className="review-tree-row review-tree-file" style={indent} type="button"
          aria-current={path === selectedPath ? 'location' : undefined}
          aria-label={path} aria-description={change} onClick={() => onSelect(path)} title={path}>
          <FileName name={node.name} />
          <abbr className="review-tree-change" data-change={change} title={change}>{change[0]}</abbr>
        </button>
      </li>
    })
  }

  return (
    <nav className="review-file-tree" aria-label="Changed files">
      <h3>Changed files <span>{count}</span></h3>
      <ul ref={rail}>{renderNodes(tree)}</ul>
    </nav>
  )
}
