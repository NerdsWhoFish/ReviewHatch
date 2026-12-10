import { useRef, useState } from 'react'
import type { PointerEvent } from 'react'
import type { Location } from './review-api'
import { chooseCommentRange } from './review-comment-range'

type Range = NonNullable<ReturnType<typeof chooseCommentRange>>

interface Drag {
  pointer: number
  start: Location
  group: Element
}

export function useCommentDrag(lastLine: (location: Location) => number, finish: (range: Range, start: Location) => void) {
  const current = useRef<Drag | null>(null)
  const skipClick = useRef(false)
  const [preview, setPreview] = useState<Range | null>(null)

  function selectionAt(event: PointerEvent<HTMLButtonElement>, drag: Drag) {
    const row = document.elementFromPoint(event.clientX, event.clientY)?.closest<HTMLElement>('[data-comment-row]')
    if (!row || row.closest('[data-comment-group]') !== drag.group) return null
    const line = Number(row.getAttribute(`data-line-${drag.start.side}`))
    return chooseCommentRange(drag.start, { ...drag.start, line }, lastLine(drag.start))
  }

  function start(event: PointerEvent<HTMLButtonElement>, location: Location) {
    skipClick.current = false
    if (current.current || !event.isPrimary || event.button !== 0 || event.shiftKey) return
    const group = event.currentTarget.closest('[data-comment-group]')
    if (!group) return
    event.preventDefault()
    event.currentTarget.focus({ preventScroll: true })
    event.currentTarget.setPointerCapture(event.pointerId)
    current.current = { pointer: event.pointerId, start: location, group }
  }

  function move(event: PointerEvent<HTMLButtonElement>) {
    const drag = current.current
    if (drag?.pointer !== event.pointerId) return
    const range = selectionAt(event, drag)
    setPreview(previous => previous?.target.line === range?.target.line && previous?.endLine === range?.endLine ? previous : range)
  }

  function cancel(event: PointerEvent<HTMLButtonElement>) {
    if (current.current?.pointer !== event.pointerId) return
    current.current = null
    setPreview(null)
  }

  function end(event: PointerEvent<HTMLButtonElement>) {
    const drag = current.current
    if (drag?.pointer !== event.pointerId) return
    const range = selectionAt(event, drag)
    event.preventDefault()
    cancel(event)
    skipClick.current = true
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId)
    }
    if (range) finish(range, drag.start)
  }

  function ignoreClick(detail: number) {
    if (detail === 0) return false
    const ignore = skipClick.current
    skipClick.current = false
    return ignore
  }

  return { preview, start, move, end, cancel, ignoreClick }
}
