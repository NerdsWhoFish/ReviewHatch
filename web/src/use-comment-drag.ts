import { useMemo, useRef, useState } from 'react'
import type { PointerEvent } from 'react'
import type { Location } from './review-api'
import { chooseCommentRange } from './review-comment-range'
import { useLatestCallback } from './use-latest-callback'

type Range = NonNullable<ReturnType<typeof chooseCommentRange>>

interface Drag {
  pointer: number
  start: Location
  alternate?: Location
  group: Element
}

export interface CommentDragHandlers {
  start: (event: PointerEvent<HTMLButtonElement>, location: Location, alternate?: Location) => void
  move: (event: PointerEvent<HTMLButtonElement>) => void
  end: (event: PointerEvent<HTMLButtonElement>) => void
  cancel: (event: PointerEvent<HTMLButtonElement>) => void
  ignoreClick: (detail: number) => boolean
}

export function useCommentDrag(lastLine: (location: Location) => number, finish: (range: Range, start: Location) => void) {
  const current = useRef<Drag | null>(null)
  const skipClick = useRef(false)
  const [preview, setPreview] = useState<Range | null>(null)
  const latestLastLine = useLatestCallback(lastLine)
  const latestFinish = useLatestCallback(finish)

  const handlers = useMemo<CommentDragHandlers>(() => {
    function selectionAt(event: PointerEvent<HTMLButtonElement>, drag: Drag) {
      const row = document.elementFromPoint(event.clientX, event.clientY)?.closest<HTMLElement>('[data-comment-row]')
      if (!row || row.closest('[data-comment-group]') !== drag.group) return null
      const start = row.hasAttribute(`data-line-${drag.start.side}`) ? drag.start : drag.alternate
      if (!start) return null
      const line = Number(row.getAttribute(`data-line-${start.side}`))
      const range = chooseCommentRange(start, { ...start, line }, latestLastLine(start))
      return range && { start, range }
    }

    function cancel(event: PointerEvent<HTMLButtonElement>) {
      if (current.current?.pointer !== event.pointerId) return
      current.current = null
      setPreview(null)
    }

    return {
      start(event, location, alternate) {
        skipClick.current = false
        if (current.current || !event.isPrimary || event.button !== 0 || event.shiftKey) return
        const group = event.currentTarget.closest('[data-comment-group]')
        if (!group) return
        event.preventDefault()
        event.currentTarget.focus({ preventScroll: true })
        event.currentTarget.setPointerCapture(event.pointerId)
        current.current = { pointer: event.pointerId, start: location, alternate, group }
      },
      move(event) {
        const drag = current.current
        if (drag?.pointer !== event.pointerId) return
        const range = selectionAt(event, drag)?.range ?? null
        setPreview(previous => previous?.target.side === range?.target.side && previous?.target.line === range?.target.line
          && previous?.endLine === range?.endLine ? previous : range)
      },
      cancel,
      end(event) {
        const drag = current.current
        if (drag?.pointer !== event.pointerId) return
        const selected = selectionAt(event, drag)
        event.preventDefault()
        cancel(event)
        skipClick.current = true
        if (event.currentTarget.hasPointerCapture(event.pointerId)) {
          event.currentTarget.releasePointerCapture(event.pointerId)
        }
        if (selected) latestFinish(selected.range, selected.start)
      },
      ignoreClick(detail) {
        if (detail === 0) return false
        const ignore = skipClick.current
        skipClick.current = false
        return ignore
      },
    }
  }, [latestFinish, latestLastLine])

  return { preview, handlers }
}
