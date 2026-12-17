import { useEffect, useLayoutEffect } from 'react'
import type { RefObject } from 'react'

export const rovingItem = 'button.comment-gutter, button.code-symbol'
export const rovingRow = '[data-roving-row]'

function items(row: Element): HTMLElement[] {
  return Array.from(row.querySelectorAll<HTMLElement>(rovingItem)).filter(item => item.closest(rovingRow) === row)
}

function rows(group: HTMLElement): Element[] {
  return Array.from(group.querySelectorAll(rovingRow)).filter(row => items(row).length > 0)
}

function moveTo(group: HTMLElement, item: HTMLElement | undefined) {
  if (!item) return
  for (const stop of group.querySelectorAll<HTMLElement>('[tabindex="0"]')) {
    if (stop !== item && stop.matches(rovingItem)) stop.tabIndex = -1
  }
  item.tabIndex = 0
  item.focus()
  item.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}

function targetIn(event: KeyboardEvent, row: Element | null) {
  const target = event.target
  if (!(target instanceof HTMLElement) || !target.matches(rovingItem) || !row) return
  const list = items(row)
  return { target, list, index: list.indexOf(target) }
}

// Items render tabIndex -1. React keeps our DOM value until that prop changes.
export function useRovingFocus(group: RefObject<HTMLElement | null>) {
  useLayoutEffect(() => {
    const element = group.current
    if (!element) return
    const stops = Array.from(element.querySelectorAll<HTMLElement>('[tabindex="0"]')).filter(stop => stop.matches(rovingItem))
    if (stops.length === 1) return
    for (const stop of stops) stop.tabIndex = -1
    const first = element.querySelector<HTMLElement>(rovingItem)
    if (first) first.tabIndex = 0
  })

  useEffect(() => {
    const element = group.current
    if (!element) return
    const controller = new AbortController()
    element.addEventListener('focusin', event => {
      const target = event.target
      if (target instanceof HTMLElement && target.matches(rovingItem) && target.tabIndex !== 0) {
        for (const stop of element.querySelectorAll<HTMLElement>('[tabindex="0"]')) {
          if (stop.matches(rovingItem)) stop.tabIndex = -1
        }
        target.tabIndex = 0
      }
    }, { signal: controller.signal })
    element.addEventListener('keydown', event => {
      if (event.altKey || event.metaKey) return
      const row = event.target instanceof Element ? event.target.closest(rovingRow) : null
      const current = targetIn(event, row)
      if (!current || !row) return
      const { list, index } = current
      const all = rows(element)
      const position = all.indexOf(row)
      const sibling = (offset: number) => {
        const next = all[position + offset]
        if (!next) return undefined
        const candidates = items(next)
        return candidates[Math.min(index, candidates.length - 1)]
      }
      let next: HTMLElement | undefined
      switch (event.key) {
        case 'ArrowDown': next = sibling(1); break
        case 'ArrowUp': next = sibling(-1); break
        case 'ArrowRight': next = list[index + 1]; break
        case 'ArrowLeft': next = list[index - 1]; break
        case 'Home': next = event.ctrlKey ? items(all[0])[0] : list[0]; break
        case 'End': next = event.ctrlKey ? items(all[all.length - 1]).at(-1) : list.at(-1); break
        case 'c':
        case 'C': {
          if (event.ctrlKey || event.shiftKey) return
          const gutter = list.find(item => item.matches('button.comment-gutter'))
          if (!gutter || gutter.getAttribute('aria-disabled') === 'true') return
          event.preventDefault()
          gutter.click()
          return
        }
        default: return
      }
      event.preventDefault()
      moveTo(element, next)
    }, { signal: controller.signal })
    return () => controller.abort()
  }, [group])
}

// Focus the first control in a revealed or jumped-to row, or the row itself.
export function focusRow(row: HTMLElement | null | undefined) {
  if (!row) return
  const target = row.querySelector<HTMLElement>(rovingItem) ?? row
  if (target === row && !row.hasAttribute('tabindex')) row.tabIndex = -1
  target.focus({ preventScroll: true })
  row.scrollIntoView({ block: 'nearest' })
}
