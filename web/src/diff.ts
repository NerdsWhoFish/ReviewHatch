import { diffLines } from 'diff'
import type { Location } from './review-api'

export type LineSelection = Location & { endLine?: number }

export function fileSelections(path: string, committed: LineSelection | null, preview: { target: Location; endLine?: number } | null) {
  const selection = committed?.path === path ? committed : null
  const layoutSelection = selection?.endLine === undefined ? null : selection
  if (!preview) return { layoutSelection, selected: selection }
  const selected = preview.target.path === path ? { ...preview.target, endLine: preview.endLine } : null
  // Rebuilding the hunk would detach the gutter that owns pointer capture.
  return { layoutSelection, selected }
}

// Row numbers belong to different revisions even when they share a visual row.
export function selectedRow(selection: LineSelection | null, oldLine?: number, newLine?: number): boolean {
  if (!selection) return false
  const line = selection.side === 'old' ? oldLine : newLine
  return line !== undefined && line >= selection.line && line <= (selection.endLine ?? selection.line)
}

export interface Line {
  kind: 'context' | 'add' | 'remove'
  old?: number
  new?: number
  text: string
  crlf: boolean
  noNewline: boolean
}

export interface Hunk {
  key: number
  lines: Line[]
  omitted: boolean
}

function tokens(value: string): string[] {
  return value.match(/[^\n]*\n|[^\n]+$/g) ?? []
}

export function lineCount(value: string | null | undefined): number {
  if (!value) return 0
  let lines = Number(!value.endsWith('\n'))
  for (const character of value) {
    if (character === '\n') lines++
  }
  return lines
}

export function linesForDiff(before: string | null, after: string | null): Line[] {
  const oldText = before ?? ''
  const newText = after ?? ''
  const changes = diffLines(oldText, newText, { timeout: 100, maxEditLength: 1500 }) ?? [
    { value: oldText, removed: true, added: false },
    { value: newText, removed: false, added: true },
  ]
  let old = 1
  let next = 1
  return changes.flatMap(({ value, added, removed }) => tokens(value).map(token => ({
    kind: added ? 'add' : removed ? 'remove' : 'context',
    old: added ? undefined : old++,
    new: removed ? undefined : next++,
    text: token.replace(/\r?\n$/, ''),
    crlf: token.endsWith('\r\n'),
    noNewline: !token.endsWith('\n'),
  })))
}

export function hunksForDiff(lines: Line[], anchored: ReadonlySet<string>, selection: LineSelection | null = null): Hunk[] {
  const boundaries: { start: number; end: number }[] = []
  lines.forEach((line, index) => {
    if (line.kind === 'context' && !anchored.has(`old:${line.old}`) && !anchored.has(`new:${line.new}`)
      && !selectedRow(selection, line.old, line.new)) return
    const start = Math.max(0, index - 3)
    const end = Math.min(lines.length, index + 4)
    const previous = boundaries.at(-1)
    if (previous && previous.end >= start) previous.end = end
    else boundaries.push({ start, end })
  })

  const hunks: Hunk[] = []
  let next = 0
  for (const { start, end } of boundaries) {
    if (next < start) hunks.push({ key: next, lines: lines.slice(next, start), omitted: true })
    hunks.push({ key: start, lines: lines.slice(start, end), omitted: false })
    next = end
  }
  if (next < lines.length) hunks.push({ key: next, lines: lines.slice(next), omitted: true })
  return hunks
}
