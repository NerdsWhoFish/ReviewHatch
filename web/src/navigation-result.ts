import type { Location, Side } from './review-api'

function record(value: unknown): Record<string, unknown> | undefined {
  if (value && typeof value === 'object' && !Array.isArray(value)) return value as Record<string, unknown>
}

interface Position { line: number; character: number }

function position(value: unknown): Position | undefined {
  const item = record(value)
  const line = item?.line, character = item?.character
  if (typeof line === 'number' && Number.isSafeInteger(line) && line >= 0 &&
    typeof character === 'number' && Number.isSafeInteger(character) && character >= 0) return { line, character }
}

export function locations(value: unknown, side: Side): Location[] {
  const result: Location[] = []
  for (const entry of Array.isArray(value) ? value : [value]) {
    const item = record(entry)
    const path = item?.targetUri ?? item?.uri ?? item?.path
    const start = position(record(item?.targetSelectionRange ?? item?.range)?.start)
    if (typeof path !== 'string') continue
    if (start) result.push({ path, side, line: start.line + 1, column: start.character + 1 })
    else if (typeof item?.line === 'number' && Number.isSafeInteger(item.line) && item.line >= 1) {
      result.push({ path, side, line: item.line, column: typeof item.column === 'number' && item.column >= 1 ? item.column : 1 })
    }
  }
  return result
}

export function outline(value: unknown, path: string, side: Side) {
  const rows: { name: string; detail: string; kind: number; location: Location; depth: number }[] = []
  function visit(items: unknown, depth: number) {
    if (!Array.isArray(items)) return
    for (const item of items.map(record)) {
      if (!item || typeof item.name !== 'string') continue
      const [location] = locations(item.location ?? { uri: path, range: item.selectionRange ?? item.range }, side)
      if (location) rows.push({ name: item.name, detail: String(item.detail ?? item.containerName ?? ''),
        kind: typeof item.kind === 'number' ? item.kind : 0, location, depth })
      visit(item.children, depth + 1)
    }
  }
  visit(value, 0)
  return rows
}

// Indices match the language server protocol's SymbolKind values.
const symbolKinds = [
  ['Symbol', '·', ''], ['File', 'F', ''], ['Module', 'M', 'type'], ['Namespace', 'N', 'type'],
  ['Package', 'P', 'type'], ['Class', 'C', 'type'], ['Method', 'm', 'call'], ['Property', 'p', 'field'],
  ['Field', 'f', 'field'], ['Constructor', '+', 'call'], ['Enum', 'E', 'type'], ['Interface', 'I', 'type'],
  ['Function', 'ƒ', 'call'], ['Variable', 'v', 'field'], ['Constant', 'c', 'value'], ['String', 's', 'value'],
  ['Number', '#', 'value'], ['Boolean', 'b', 'value'], ['Array', '[]', 'type'], ['Object', '{}', 'type'],
  ['Key', 'k', 'field'], ['Null', '∅', 'value'], ['Enum member', 'e', 'value'], ['Struct', 'S', 'type'],
  ['Event', '!', 'call'], ['Operator', '±', 'call'], ['Type parameter', 'T', 'type'],
]

export function outlineKind(value: number) {
  const [label, mark, tone] = symbolKinds[value] ?? symbolKinds[0]
  return { label, mark, tone }
}

export interface PreviewEdit { start: Position; end: Position; text: string }

export function editFiles(value: unknown) {
  const files = new Map<string, PreviewEdit[]>()
  function add(path: unknown, edits: unknown) {
    if (typeof path !== 'string' || !Array.isArray(edits)) return
    const group = files.get(path) ?? []
    for (const entry of edits.map(record)) {
      const range = record(entry?.range)
      const start = position(range?.start)
      const end = position(range?.end)
      if (start && end && typeof entry?.newText === 'string') group.push({ start, end, text: entry.newText })
    }
    if (group.length) files.set(path, group)
  }
  const edit = record(value)
  for (const [path, edits] of Object.entries(record(edit?.changes) ?? {})) add(path, edits)
  const operations: string[] = []
  for (const change of Array.isArray(edit?.documentChanges) ? edit.documentChanges : []) {
    const item = record(change)
    if (item?.kind === 'rename') operations.push('Rename ' + item.oldUri + ' to ' + item.newUri)
    else if (item?.kind === 'create') operations.push('Create ' + item.uri)
    else if (item?.kind === 'delete') operations.push('Delete ' + item.uri)
    else add(record(item?.textDocument)?.uri, item?.edits)
  }
  return { files, operations }
}

export function editContext(lines: string[], edit: PreviewEdit) {
  const { start, end, text } = edit
  const first = lines[start.line], last = lines[end.line]
  if (first === undefined || last === undefined || start.character > first.length || end.character > last.length ||
      end.line < start.line || (start.line === end.line && end.character < start.character)) return
  return {
    before: lines.slice(start.line, end.line + 1).join('\n'),
    after: first.slice(0, start.character) + text + last.slice(end.character),
  }
}

export function enabledActions(value: unknown) {
  return (Array.isArray(value) ? value : []).map(record).filter((action): action is Record<string, unknown> => {
    if (!action || typeof action.title !== 'string' || action.disabled) return false
    const { files, operations } = editFiles(action.edit)
    return files.size > 0 || operations.length > 0
  })
}

export function hoverBlocks(value: unknown) {
  const contents = record(value)?.contents ?? value
  const blocks: { code: boolean; text: string }[] = []
  for (const entry of Array.isArray(contents) ? contents : [contents]) {
    const item = record(entry)
    const text = typeof entry === 'string' ? entry : item?.value
    if (typeof text !== 'string' || !text) continue
    if (item?.language || item?.kind === 'plaintext') {
      blocks.push({ code: true, text })
      continue
    }
    let code = false
    let lines: string[] = []
    for (const line of text.split(/\r?\n/)) {
      if (/^\s*`{3,}/.test(line)) {
        if (lines.length && lines.join('\n').trim()) blocks.push({ code, text: lines.join('\n') })
        lines = []
        code = !code
      } else lines.push(line)
    }
    if (lines.length && lines.join('\n').trim()) blocks.push({ code, text: lines.join('\n') })
  }
  return blocks
}
