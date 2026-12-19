import { useCallback, useEffect, useRef, useState } from 'react'
import type { Location } from './review-api'
import type { Draft, Editor } from './review-inline-notes'

export interface DraftState {
  comments: Draft[]
  editor: Editor | null
}

export const emptyDraft: DraftState = { comments: [], editor: null }

type Fields = Record<string, unknown>

const isObject = (value: unknown): value is Fields => typeof value === 'object' && value !== null && !Array.isArray(value)
const isLine = (value: unknown): value is number => Number.isSafeInteger(value) && (value as number) > 0
const optional = <T>(value: unknown, check: (value: unknown) => value is T) => value === undefined || check(value)
const isSide = (value: unknown): value is Location['side'] => value === 'old' || value === 'new'
const isString = (value: unknown): value is string => typeof value === 'string'
const isBoolean = (value: unknown): value is boolean => typeof value === 'boolean'

function isLocation(value: unknown): value is Location {
  return isObject(value) && isString(value.path) && value.path !== '' && isSide(value.side)
    && isLine(value.line) && Number.isSafeInteger(value.column)
}

function isDraft(value: unknown): value is Draft {
  if (!isObject(value) || !isString(value.id) || !isString(value.body) || !value.body.trim()) return false
  const anchored = value.path !== undefined || value.side !== undefined || value.line !== undefined
  if (!anchored) return value.endLine === undefined
  return isString(value.path) && value.path !== '' && isSide(value.side) && isLine(value.line)
    && optional(value.endLine, isLine) && (value.endLine === undefined || value.endLine >= value.line)
}

function isEditor(value: unknown): value is Editor {
  return isObject(value) && isString(value.body) && (value.target === null || isLocation(value.target))
    && optional(value.endLine, isLine) && optional(value.id, isString) && optional(value.pivot, isLine)
    && optional(value.pickingEnd, isBoolean)
}

// Session storage is writable by any script on the origin and older builds.
export function parseDraft(text: string | null): DraftState {
  if (!text) return emptyDraft
  try {
    const value: unknown = JSON.parse(text)
    if (!isObject(value) || !Array.isArray(value.comments)) return emptyDraft
    return {
      comments: value.comments.filter(isDraft),
      editor: isEditor(value.editor) ? value.editor : null,
    }
  } catch {
    return emptyDraft
  }
}

export function draftStorageKey(id: string, revision: string) {
  return `reviewhatch:draft:${JSON.stringify([id, revision])}`
}

function readDraft(key: string): DraftState {
  try {
    return parseDraft(sessionStorage.getItem(key))
  } catch {
    // The current tab still holds drafts if browser storage is unavailable.
    return emptyDraft
  }
}

export function useReviewDraft(storageKey: string, savedComments?: Draft[]) {
  const savedIDs = useRef(new Set(savedComments?.map(note => note.id)))
  const [draft, setDraft] = useState(() => {
    const local = readDraft(storageKey)
    if (!savedComments?.length) return local
    const comments = new Map(local.comments.map(note => [note.id, note]))
    for (const note of savedComments) comments.set(note.id, note)
    return { ...local, comments: Array.from(comments.values()) }
  })
  useEffect(() => {
    try {
      const comments = draft.comments.filter(note => !savedIDs.current.has(note.id))
      if (comments.length > 0 || draft.editor !== null) sessionStorage.setItem(storageKey, JSON.stringify({ ...draft, comments }))
      else sessionStorage.removeItem(storageKey)
    } catch {
      // Browser storage is optional. Drafts survive live refreshes in memory.
    }
  }, [draft, storageKey])
  // A decision may navigate away before the effect above sees the empty draft.
  const forget = useCallback(() => {
    try {
      sessionStorage.removeItem(storageKey)
    } catch {
      // Browser storage is optional.
    }
  }, [storageKey])
  const markSaved = useCallback((id: string) => { savedIDs.current.add(id) }, [])
  return [draft, setDraft, forget, markSaved] as const
}
