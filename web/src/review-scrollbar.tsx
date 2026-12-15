import { useLayoutEffect, useRef } from 'react'
import type { RefObject } from 'react'

export function ReviewScrollbar({ content, label, enabled }: {
  content: RefObject<HTMLDivElement | null>
  label: string
  enabled: boolean
}) {
  const scrollbar = useRef<HTMLInputElement>(null)

  useLayoutEffect(() => {
    const source = content.current
    const bar = scrollbar.current
    if (!enabled || !source || !bar) return

    const syncBar = () => {
      bar.value = String(source.scrollLeft)
    }
    const syncSource = () => {
      source.scrollLeft = bar.valueAsNumber
    }
    const measure = () => {
      const width = source.clientWidth
      const limit = source.scrollWidth - width
      bar.hidden = width === 0 || limit <= 0
      if (bar.hidden) return
      bar.max = String(limit)
      const thumb = Math.min(width, Math.max(24, width * width / source.scrollWidth))
      bar.style.setProperty('--scroll-thumb-size', `${thumb}px`)
      syncBar()
    }

    let frame = 0
    const schedule = () => {
      if (frame) return
      frame = requestAnimationFrame(() => {
        frame = 0
        measure()
      })
    }
    // Hunk paging can change the width without resizing the scroll container.
    const mutations = new MutationObserver(schedule)
    mutations.observe(source, { childList: true, characterData: true, subtree: true })
    const resize = new ResizeObserver(schedule)
    resize.observe(source)
    source.addEventListener('scroll', syncBar, { passive: true })
    bar.addEventListener('input', syncSource)
    measure()

    return () => {
      if (frame) cancelAnimationFrame(frame)
      mutations.disconnect()
      resize.disconnect()
      source.removeEventListener('scroll', syncBar)
      bar.removeEventListener('input', syncSource)
    }
  }, [content, enabled])

  if (!enabled) return null
  return <input className="review-scrollbar" ref={scrollbar} type="range" min={0} step="any" defaultValue={0} aria-label={label} hidden />
}
