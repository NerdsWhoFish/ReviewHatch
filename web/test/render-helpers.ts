import { act } from 'react'
import type { ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import type { FileDiff, Review } from '../src/review-api.ts'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

export async function mount(element: ReactNode) {
  const container = document.createElement('div')
  document.body.append(container)
  const root = createRoot(container)
  await act(async () => root.render(element))
  return {
    container,
    rerender: (next: ReactNode) => act(async () => root.render(next)),
    unmount: () => {
      act(() => root.unmount())
      container.remove()
    },
  }
}

export function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

export function review(overrides: Partial<Review> = {}): Review {
  return {
    id: 'review-1',
    sessionId: 'session-1',
    revision: 'rev-1',
    title: 'Change things',
    kind: 'edit',
    status: 'pending',
    updatedAt: '2026-12-17T10:00:00Z',
    files: [],
    annotations: [],
    findings: [],
    ...overrides,
  }
}

function numbered(count: number, changedEvery: number, label: string): string {
  return Array.from({ length: count }, (_, index) => {
    const line = index + 1
    return line % changedEvery === 0 ? `${label} line ${line}\n` : `shared line ${line}\n`
  }).join('')
}

export function largeReview({ files, lines }: { files: number; lines: number }): Review {
  const diffs: FileDiff[] = Array.from({ length: files }, (_, index) => ({
    path: `src/file-${index}.txt`,
    before: numbered(lines, 12, 'before'),
    after: numbered(lines, 12, 'after'),
  }))
  return review({ files: diffs })
}

// The prototype setter bypasses React's value tracker, so onChange fires.
export function changeField(field: HTMLTextAreaElement | HTMLInputElement, value: string) {
  const prototype = Object.getPrototypeOf(field) as object
  Object.getOwnPropertyDescriptor(prototype, 'value')?.set?.call(field, value)
  field.dispatchEvent(new Event('input', { bubbles: true }))
}
