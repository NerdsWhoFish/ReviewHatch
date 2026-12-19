import { createContext, useContext, useEffect } from 'react'
import type { ReactNode, RefObject } from 'react'
import type { Annotation, Comment, Location } from './review-api'
import { githubSourceURL } from './review-api'
import { commentDisplayLocation } from './review-comment-range'
import { ProviderMark } from './provider-mark'

export interface Draft extends Comment {
  id: string
}

export interface Editor {
  target: Location | null
  body: string
  endLine?: number
  id?: string
  pivot?: number
  pickingEnd?: boolean
}

// Rows see where the editor is, not its text, so typing skips them.
export type EditorAnchor = Omit<Editor, 'body'>

export interface NoteActions {
  drafts: readonly Draft[]
  editor: EditorAnchor | null
  canComment: boolean
  // A decision is being sent; notes added now would not be part of it.
  locked: boolean
  sessionAgent?: string
  add: (location: Location, extend?: boolean) => void
  select: (location: Location, endLine?: number) => void
  edit: (draft: Draft) => void
  remove: (id: string) => void
}

type EditorProps = Parameters<typeof CommentEditor>[0]
export type ActiveEditor = Omit<EditorProps, 'alternate'>

export const ActiveEditorContext = createContext<ActiveEditor | null>(null)

export function ActiveCommentEditor({ alternate }: { alternate?: Location }) {
  const editor = useContext(ActiveEditorContext)
  return editor && <CommentEditor {...editor} alternate={alternate} />
}

export function anchorText(comment: Comment): string {
  if (!comment.path || !comment.line) return 'General note'
  const range = comment.endLine && comment.endLine > comment.line ? `–${comment.endLine}` : ''
  return `${comment.path}:${comment.line}${range} · ${comment.side === 'old' ? 'Before' : 'After'}`
}

export function commentLocation(comment: Comment): Location | null {
  return comment.path && comment.side && comment.line
    ? { path: comment.path, side: comment.side, line: comment.line, column: 1 }
    : null
}

export function sameCommentStart(a: Location | undefined | null, b: Location | undefined | null) {
  return Boolean(a && b && a.path === b.path && a.side === b.side && a.line === b.line)
}

export function AnnotationCard({ note, sessionAgent, draft, select, children }: {
  note: Omit<Annotation, 'id'>
  sessionAgent?: string
  draft?: boolean
  select?: NoteActions['select']
  children?: ReactNode
}) {
  const side = note.side === 'old' ? 'Before' : 'After'
  const start = commentLocation(note)
  const lines = note.endLine && note.line && note.endLine > note.line
    ? `lines ${note.line}–${note.endLine}` : `line ${note.line}`
  const source = note.author === 'github' ? githubSourceURL(note.sourceUrl) : undefined
  const githubAuthor = note.username ? '@' + note.username : 'GitHub user unavailable'
  const author = note.author === 'github' ? githubAuthor
    : note.author === 'agent' ? 'Agent note' : 'Reviewer note'
  return (
    <div className="annotation" data-author={note.author}>
      <span className="annotation-author">
        {note.author === 'agent' && <ProviderMark agent={sessionAgent} />}
        {source ? <a href={source} target="_blank" rel="noreferrer" aria-label={`Open GitHub comment by ${author}`}>{author}</a> : author}
        {draft && ' · Draft'}
        {start && select && <> · <button type="button" className="annotation-anchor" aria-label={'Select ' + anchorText(note)}
          onClick={() => select(start, note.endLine)}>{side} {lines}</button></>}
      </span>
      {note.originalLocation && <p className="annotation-location">{note.originalLocation}</p>}
      <p>{note.body}</p>
      {children}
    </div>
  )
}

export function PostedNotes({ annotations, sessionAgent, select }: {
  annotations: Annotation[]
  sessionAgent?: string
  select?: NoteActions['select']
}) {
  const groups = new Map<string, Annotation[]>()
  for (const note of annotations) {
    const key = note.author === 'github' && note.threadId ? 'thread:' + note.threadId : 'note:' + note.id
    const thread = groups.get(key)
    if (thread) thread.push(note)
    else groups.set(key, [note])
  }
  return Array.from(groups, ([key, thread]) => {
    const cards = thread.map(note => <AnnotationCard key={note.id} note={note} sessionAgent={sessionAgent} select={select} />)
    return key.startsWith('thread:') ? <div key={key} className="github-thread" role="group" aria-label="GitHub review thread">{cards}</div> : cards
  })
}

export function DraftNote({ draft, notes }: { draft: Draft; notes: NoteActions }) {
  return (
    <AnnotationCard note={{ ...draft, author: 'human' }} draft select={notes.select}>
      {notes.canComment && <div className="draft-controls">
        <button type="button" className="text-button" disabled={notes.locked} onClick={() => notes.edit(draft)}>Edit</button>
        <button type="button" className="text-button" disabled={notes.locked} onClick={() => notes.remove(draft.id)}>Remove</button>
      </div>}
    </AnnotationCard>
  )
}

export function InlineNotes({ notes, annotations, before, after }: {
  notes: NoteActions
  annotations: readonly Annotation[]
  before?: Location
  after?: Location
}) {
  const matches = (start: Location | null, endLine?: number) => {
    if (!start) return false
    const location = commentDisplayLocation(start, endLine)
    return sameCommentStart(location, before) || sameCommentStart(location, after)
  }
  const posted = annotations.filter(note => matches(commentLocation(note), note.endLine))
  const drafts = notes.drafts.filter(note => (!notes.canComment || note.id !== notes.editor?.id)
    && matches(commentLocation(note), note.endLine))
  const editing = notes.canComment && notes.editor?.target && matches(notes.editor.target, notes.editor.endLine)
  if (!posted.length && !drafts.length && !editing) return null
  return (
    <div className="inline-notes">
      <PostedNotes annotations={posted} sessionAgent={notes.sessionAgent} select={notes.select} />
      {drafts.map(note => <DraftNote key={note.id} draft={note} notes={notes} />)}
      {editing && <ActiveCommentEditor alternate={notes.editor?.target?.side === 'old' ? after : before} />}
    </div>
  )
}

export function CommentEditor({ editor, field, alternate, notice, saving, onChange, onAlternate, onSubmit, onCancel }: {
  editor: Editor
  field: RefObject<HTMLTextAreaElement | null>
  alternate?: Location
  notice: string
  saving?: boolean
  onChange: (patch: Partial<Editor>) => void
  onAlternate: (target: Location) => void
  onSubmit: (event: React.SubmitEvent<HTMLFormElement>) => void
  onCancel: () => void
}) {
  const target = editor.target
  const hasRange = target !== null && editor.endLine !== undefined && editor.endLine > target.line
  useEffect(() => { field.current?.focus() }, [field])

  return (
    <form className={'note-form' + (target ? ' inline-comment-editor' : '')} onSubmit={onSubmit}>
      <div className="comment-composer-heading">
        <label htmlFor="review-note">{target ? 'Comment' : 'General note'}</label>
        {target && <span className="comment-composer-anchor" id="comment-composer-anchor">
          {target.side === 'old' ? 'Before' : 'After'} · {hasRange ? 'Lines ' + target.line + '–' + editor.endLine : 'Line ' + target.line}
        </span>}
      </div>
      {notice && <p className="notice" role="alert">{notice}</p>}
      <textarea id="review-note" ref={field} rows={3} required readOnly={saving} value={editor.body}
        aria-describedby={target ? 'comment-composer-anchor' : undefined}
        onChange={event => onChange({ body: event.target.value })} />
      {editor.pickingEnd && <small className="comment-composer-status" role="status">Choose another line number on this side.</small>}
      <div className="comment-composer-footer">
        {target && <div className="comment-composer-tools">
          <button type="button" className="quiet-button" aria-pressed={Boolean(editor.pickingEnd)}
            disabled={saving}
            onClick={() => onChange({ pickingEnd: !editor.pickingEnd })}>{hasRange ? 'Change end line' : 'Select end line'}</button>
          {alternate && !hasRange && <button type="button" className="text-button" disabled={saving} onClick={() => onAlternate(alternate)}>
            Use {alternate.side === 'old' ? 'before' : 'after'} line {alternate.line}
          </button>}
        </div>}
        <div className="comment-composer-actions">
          <button type="button" className="text-button" disabled={saving} onClick={onCancel}>Cancel</button>
          <button type="submit" className="button" disabled={saving}>{saving ? 'Saving…' : editor.id ? 'Save comment' : 'Add comment'}</button>
        </div>
      </div>
    </form>
  )
}
