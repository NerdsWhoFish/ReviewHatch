import { diffChars, diffLines } from 'diff'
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
  changes?: InlineRange[]
}

export interface InlineRange {
  start: number
  end: number
}

interface InlineMatch {
  score: number
  old: InlineRange[]
  new: InlineRange[]
}

const maxInlineLineLength = 1024
const maxInlinePairsPerBlock = 1024
const inlineTimeLimit = 40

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
  return reviewDiff(before, after).lines
}

export function reviewDiff(before: string | null, after: string | null) {
  const oldText = before ?? ''
  const newText = after ?? ''
  const computed = diffLines(oldText, newText, { timeout: 100, maxEditLength: 1500 })
  const changes = computed ?? [
    { value: oldText, removed: true, added: false },
    { value: newText, removed: false, added: true },
  ]
  let old = 1
  let next = 1
  const lines = changes.flatMap(({ value, added, removed }) => tokens(value).map((token): Line => ({
    kind: added ? 'add' : removed ? 'remove' : 'context',
    old: added ? undefined : old++,
    new: removed ? undefined : next++,
    text: token.replace(/\r?\n$/, ''),
    crlf: token.endsWith('\r\n'),
    noNewline: !token.endsWith('\n'),
  })))
  const deadline = performance.now() + inlineTimeLimit
  let inlineLimited = false
  for (let start = 0; start < lines.length;) {
    if (lines[start].kind !== 'remove') {
      start++
      continue
    }
    let middle = start + 1
    while (lines[middle]?.kind === 'remove') middle++
    let end = middle
    while (lines[end]?.kind === 'add') end++
    if (end > middle) {
      if (performance.now() >= deadline) {
        inlineLimited = true
        break
      }
      if ((middle - start) * (end - middle) > maxInlinePairsPerBlock) inlineLimited = true
      else if (highlightBlock(lines.slice(start, middle), lines.slice(middle, end), deadline)) inlineLimited = true
    }
    start = end
  }
  return { lines, lineLimited: computed === undefined, inlineLimited }
}

function similarLineChanges(before: string, after: string): InlineMatch | false | undefined {
  if (before.length > maxInlineLineLength || after.length > maxInlineLineLength) return false
  const length = Math.max(before.replace(/\s/g, '').length, after.replace(/\s/g, '').length)
  if (length < 2) return
  const chunks = diffChars(before, after, { maxEditLength: 96 })
  if (!chunks) return false

  const match: InlineMatch = { score: 0, old: [], new: [] }
  let old = 0
  let next = 0
  let shared = 0
  for (const { value, removed, added } of chunks) {
    if (removed) appendInlineRange(match.old, old, old + value.length, before)
    else if (added) appendInlineRange(match.new, next, next + value.length, after)
    else shared += value.replace(/\s/g, '').length
    if (!added) old += value.length
    if (!removed) next += value.length
  }
  match.score = shared / length
  if (shared >= 2 && match.score >= 0.6) return match
}

function appendInlineRange(ranges: InlineRange[], start: number, end: number, text: string) {
  const previous = ranges.at(-1)
  // Tiny matches inside a renamed word make the replacement harder to read.
  if (previous && /^\p{L}{1,2}$/u.test(text.slice(previous.end, start))) previous.end = end
  else ranges.push({ start, end })
}

function highlightBlock(removed: Line[], added: Line[], deadline: number) {
  const scores = Array.from({ length: removed.length + 1 }, () => new Float64Array(added.length + 1))
  const picks = removed.map(() => new Array<InlineMatch | undefined>(added.length))
  let limited = false
  // Order the pairs so an inserted line cannot shift the remaining matches.
  for (let old = removed.length - 1; old >= 0; old--) {
    for (let next = added.length - 1; next >= 0; next--) {
      if (performance.now() >= deadline) return true
      const match = similarLineChanges(removed[old].text, added[next].text)
      if (match === false) limited = true
      const skip = Math.max(scores[old + 1][next], scores[old][next + 1])
      const pair = match ? match.score + scores[old + 1][next + 1] : 0
      scores[old][next] = Math.max(pair, skip)
      if (match && pair >= skip) picks[old][next] = match
    }
  }

  let old = 0
  let next = 0
  while (old < removed.length && next < added.length) {
    const match = picks[old][next]
    if (match) {
      if (match.old.length) removed[old].changes = match.old
      if (match.new.length) added[next].changes = match.new
      old++
      next++
    } else if (scores[old + 1][next] >= scores[old][next + 1]) old++
    else next++
  }
  return limited
}

// Inclusive before-side line numbers. Omitted lines are context, so both sides
// exist, and these stay valid when a new anchor splits the gap.
export interface LineRange {
  start: number
  end: number
}

export function omittedRange(hunk: Hunk): LineRange | undefined {
  const start = hunk.lines[0]?.old
  const end = hunk.lines.at(-1)?.old
  return start === undefined || end === undefined ? undefined : { start, end }
}

export function hunksForDiff(lines: Line[], anchored: ReadonlySet<string>, selection: LineSelection | null = null,
  expanded: readonly LineRange[] = []): Hunk[] {
  const shown = new Uint8Array(lines.length)
  lines.forEach((line, index) => {
    if (line.kind === 'context' && !anchored.has(`old:${line.old}`) && !anchored.has(`new:${line.new}`)
      && !selectedRow(selection, line.old, line.new)) {
      const old = line.old
      if (old !== undefined && expanded.some(range => old >= range.start && old <= range.end)) shown[index] = 1
      return
    }
    shown.fill(1, Math.max(0, index - 3), Math.min(lines.length, index + 4))
  })

  const hunks: Hunk[] = []
  for (let start = 0; start < lines.length;) {
    let end = start + 1
    while (end < lines.length && shown[end] === shown[start]) end++
    hunks.push({ key: start, lines: lines.slice(start, end), omitted: shown[start] === 0 })
    start = end
  }
  return hunks
}
