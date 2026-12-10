import type { Finding } from './review-api'

export interface FileFindings {
  byLine: Map<number, Finding[]>
  unlocated: Finding[]
}

export function findingKey(finding: Finding): string {
  return JSON.stringify([
    finding.linter, finding.path ?? '', finding.line ?? 0, finding.column ?? 0,
    finding.rule ?? '', finding.severity ?? '', finding.message,
  ])
}

export function groupFindings(
  findings: readonly Finding[],
  files: ReadonlyMap<string, { new: number }>,
): { byFile: Map<string, FileFindings>; unlocated: Finding[] } {
  const unique = new Map<string, Finding>()
  for (const finding of findings) {
    const key = findingKey(finding)
    const existing = unique.get(key)
    if (!existing || finding.blocking && !existing.blocking) unique.set(key, finding)
  }

  const byFile = new Map<string, FileFindings>()
  const unlocated: Finding[] = []
  for (const finding of unique.values()) {
    const { path, line } = finding
    const length = path ? files.get(path) : undefined
    if (!path || !length) {
      unlocated.push(finding)
      continue
    }

    const group = byFile.get(path) ?? { byLine: new Map<number, Finding[]>(), unlocated: [] }
    byFile.set(path, group)
    if (line === undefined || !Number.isSafeInteger(line) || line < 1 || line > length.new) {
      group.unlocated.push(finding)
      continue
    }
    const row = group.byLine.get(line) ?? []
    row.push(finding)
    group.byLine.set(line, row)
  }
  return { byFile, unlocated }
}
