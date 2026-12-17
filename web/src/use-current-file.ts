import { useCallback, useEffect, useRef, useState } from 'react'
import type { RefObject } from 'react'

const desktopFiles = '(min-width: 48rem)'
const currentFileInset = 48

export interface FileJump {
  path: string
  focus: boolean
}

export function fileHeadingID(path: string): string {
  return 'review-file:' + encodeURIComponent(path)
}

function isScrollEnd(viewport: Element) {
  return viewport.scrollHeight - viewport.clientHeight - viewport.scrollTop <= 1
}

export function useDesktopFiles() {
  const [desktop, setDesktop] = useState(() => window.matchMedia(desktopFiles).matches)
  useEffect(() => {
    const media = window.matchMedia(desktopFiles)
    const update = () => setDesktop(media.matches)
    media.addEventListener('change', update)
    update()
    return () => media.removeEventListener('change', update)
  }, [])
  return desktop
}

// Tracks which file section sits under the header while the review scrolls.
export function useCurrentFile({ contents, desktop, paused, jump, onCurrent }: {
  contents: RefObject<HTMLElement | null>
  desktop: boolean
  paused: boolean
  jump: FileJump | null
  onCurrent: (path: string | undefined) => void
}) {
  // A jump to a short last file cannot reach the guide line; keep it selected.
  const clamped = useRef(false)

  useEffect(() => {
    const element = contents.current
    const viewport = element?.closest('.review-area')
    const sections = element?.querySelectorAll<HTMLElement>('[data-review-path]')
    if (!desktop || paused || !element || !viewport || !sections?.length) return

    let frame = 0
    function update() {
      frame = 0
      if (!viewport || !sections) return
      const bounds = viewport.getBoundingClientRect()
      const guide = bounds.top + currentFileInset
      const last = sections[sections.length - 1]
      if (isScrollEnd(viewport)) {
        if (clamped.current) return
        if (viewport.scrollTop > 0 && last.getBoundingClientRect().top < bounds.bottom) {
          onCurrent(last.dataset.reviewPath)
          return
        }
      } else {
        clamped.current = false
      }
      for (let i = sections.length - 1; i >= 0; i--) {
        if (i === 0 || sections[i].getBoundingClientRect().top <= guide) {
          onCurrent(sections[i].dataset.reviewPath)
          return
        }
      }
    }
    function schedule() {
      if (!frame) frame = window.requestAnimationFrame(update)
    }

    viewport.addEventListener('scroll', schedule, { passive: true })
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(schedule)
    observer?.observe(element)
    observer?.observe(viewport)
    schedule()
    return () => {
      viewport.removeEventListener('scroll', schedule)
      observer?.disconnect()
      window.cancelAnimationFrame(frame)
    }
  }, [contents, desktop, paused, onCurrent])

  useEffect(() => {
    if (!jump) return
    const heading = document.getElementById(fileHeadingID(jump.path))
    const section = heading?.closest('section')
    if (!section) return
    if (jump.focus) heading?.focus({ preventScroll: true })
    const viewport = section.closest('.review-area')
    function align() {
      section?.scrollIntoView({ block: 'start' })
      if (!desktop || !section || !viewport) return
      const guide = viewport.getBoundingClientRect().top + currentFileInset
      clamped.current = isScrollEnd(viewport) && section.getBoundingClientRect().top > guide
    }
    align()
    if (!desktop || typeof ResizeObserver === 'undefined' || !section.parentElement) return
    // A nearby diff opening during the jump can move the target.
    const observer = new ResizeObserver(align)
    const manual = new AbortController()
    const stop = () => {
      observer.disconnect()
      manual.abort()
    }
    for (const type of ['wheel', 'pointerdown', 'keydown']) {
      viewport?.addEventListener(type, stop, { signal: manual.signal })
    }
    observer.observe(section.parentElement)
    const timer = window.setTimeout(stop, 350)
    return () => {
      window.clearTimeout(timer)
      stop()
    }
  }, [desktop, jump])

  return useCallback(() => { clamped.current = false }, [])
}
