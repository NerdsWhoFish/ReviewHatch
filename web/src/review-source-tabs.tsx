import type { KeyboardEvent } from 'react'
import type { Location } from './review-api'
import './review-source-tabs.css'

export interface SourceTab {
  location: Location
  pinned: boolean
}

export function sourceTabKey(location: Location) {
  return JSON.stringify([location.path, location.side])
}

export function sourceTabID(key: string | null) {
  return 'review-view-' + encodeURIComponent(key ?? 'changes')
}

export function openSourceTab(tabs: SourceTab[], location: Location) {
  const key = sourceTabKey(location)
  if (tabs.some(tab => sourceTabKey(tab.location) === key)) {
    return tabs.map(tab => sourceTabKey(tab.location) === key ? { ...tab, location } : tab)
  }
  return [...tabs.filter(tab => tab.pinned), { location, pinned: false }]
}

function tabKeys(event: KeyboardEvent<HTMLDivElement>) {
  const tabs = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('[role=tab]'))
  const current = tabs.findIndex(tab => tab === document.activeElement)
  const last = tabs.length - 1
  let next: number
  switch (event.key) {
    case 'ArrowRight': next = (current + 1) % tabs.length; break
    case 'ArrowLeft': next = current <= 0 ? last : current - 1; break
    case 'Home': next = 0; break
    case 'End': next = last; break
    default: return
  }
  event.preventDefault()
  tabs[next]?.focus()
}

export function ReviewSourceTabs({ tabs, selected, onSelect, onPin, onClose }: {
  tabs: SourceTab[]
  selected: string | null
  onSelect: (key: string | null) => void
  onPin: (key: string) => void
  onClose: (key: string) => void
}) {
  if (tabs.length === 0) return null
  const active = tabs.find(tab => sourceTabKey(tab.location) === selected)
  return (
    <div className="review-view-bar">
      <div className="review-view-tabs" role="tablist" aria-label="Review views" onKeyDown={tabKeys}>
        <button type="button" role="tab" id={sourceTabID(null)} aria-controls="review-changes-view"
          aria-selected={selected === null} tabIndex={selected === null ? 0 : -1} onClick={() => onSelect(null)}>Changes</button>
        {tabs.map(({ location, pinned }) => {
          const key = sourceTabKey(location)
          const side = location.side === 'old' ? 'Before' : 'After'
          const label = location.path.split('/').at(-1) ?? location.path
          return (
            <button type="button" role="tab" key={key} id={sourceTabID(key)} aria-controls="review-snapshot-view"
              aria-selected={selected === key} tabIndex={selected === key ? 0 : -1} title={location.path}
              aria-label={`${location.path}, ${side} snapshot${pinned ? ', pinned' : ', preview'}`}
              data-preview={!pinned || undefined} onClick={() => onSelect(key)} onDoubleClick={() => onPin(key)}>
              <span>{label}</span><small>{side}</small>
            </button>
          )
        })}
      </div>
      {selected !== null && active && <div className="review-view-actions">
        {!active.pinned && <button className="text-button" type="button" onClick={() => onPin(selected)}>Pin tab</button>}
        <button className="text-button" type="button" onClick={() => onClose(selected)} aria-label="Close source tab">Close</button>
      </div>}
    </div>
  )
}
