import { useRef } from 'react'
import type { ReactNode, RefObject } from 'react'
import type { Location } from './review-api'
import type { SymbolAnchor } from './code-symbols'
import type { NoteActions } from './review-inline-notes'
import type { CommentDragHandlers } from './use-comment-drag'
import { useRovingFocus } from './roving-focus'

export type InspectCode = (location: Location, symbol: SymbolAnchor) => void
export type ReviewNotes = NoteActions & { drag: CommentDragHandlers }

export const markdownPath = 'document.md'
export const linesPerPage = 140

export function documentLines(text: string): string[] {
  return text.replace(/\r?\n$/, '').split(/\r?\n/)
}

export function outlinePart(line: number, first: number, last: number) {
  if (line < first || line > last) return undefined
  if (line === first) return line === last ? 'single' : 'start'
  return line === last ? 'end' : 'middle'
}

export function LineNumber({ target, alternate, label, notes }: { target: Location; alternate?: Location; label: string; notes: ReviewNotes }) {
  if (!notes.canComment) return <span className="line-number comment-gutter">{target.line}</span>
  const { start, move, end, cancel, ignoreClick } = notes.drag
  const editorStart = notes.editor?.target
  const rangeEnd = alternate && editorStart?.path === alternate.path && editorStart.side === alternate.side ? alternate : target
  const locked = notes.locked
  return (
    <button className="line-number comment-gutter" type="button" aria-label={label} tabIndex={-1}
      aria-disabled={locked || undefined}
      onPointerDown={event => {
        if (locked) return
        const origin = notes.editor?.pickingEnd ? rangeEnd : target
        start(event, origin, origin === target ? alternate : target)
      }} onPointerMove={move} onPointerUp={end}
      onPointerCancel={cancel} onLostPointerCapture={cancel}
      onClick={event => {
        if (locked || ignoreClick(event.detail)) return
        notes.add(event.shiftKey || notes.editor?.pickingEnd ? rangeEnd : target, event.shiftKey)
      }}>
      {target.line}
    </button>
  )
}

// One tab stop per block of code rows; arrow keys move inside it.
export function CodeGroup({ className, label, commenting, children, comments = true, groupRef }: {
  className?: string
  label: string
  commenting: boolean
  children: ReactNode
  comments?: boolean
  groupRef?: RefObject<HTMLDivElement | null>
}) {
  const own = useRef<HTMLDivElement>(null)
  const group = groupRef ?? own
  useRovingFocus(group)
  return (
    <div className={className} ref={group} role="group" aria-label={label}
      data-comment-group={comments ? '' : undefined}
      aria-description={'Arrow keys move between line numbers and symbols.'
        + (commenting ? ' Press C to comment on the focused line.' : '')}>
      {children}
    </div>
  )
}
