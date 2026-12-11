import type { Location } from './review-api'

export function commentDisplayLocation(start: Location, endLine?: number): Location {
  return { ...start, line: endLine ?? start.line }
}

export function chooseCommentRange(start: Location, end: Location, lastLine: number) {
  if (start.path !== end.path || start.side !== end.side ||
    !validCommentRange(start.line, undefined, lastLine) ||
    !validCommentRange(end.line, undefined, lastLine)) return null
  const target = { ...start, line: Math.min(start.line, end.line) }
  return { target, endLine: start.line === end.line ? undefined : Math.max(start.line, end.line) }
}

export function validCommentRange(line: number, endLine: number | undefined, lastLine: number) {
  const end = endLine ?? line
  return Number.isInteger(line) && Number.isInteger(end) && line >= 1 && end >= line && end <= lastLine
}
