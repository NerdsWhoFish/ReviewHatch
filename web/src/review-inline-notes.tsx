import { useEffect } from 'react'
import type { ReactNode, RefObject } from 'react'
import type { Annotation, Comment, Location } from './review-api'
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

export interface NoteActions {
  drafts: readonly Draft[]
  editor: Editor | null
  canComment: boolean
  sessionAgent?: string
  add: (location: Location, extend?: boolean) => void
  edit: (draft: Draft) => void
  remove: (id: string) => void
  form: (alternate?: Location) => ReactNode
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

export function rowInCommentRange(editor: Pick<Editor, 'target' | 'endLine'> | null, ...anchors: (Location | undefined)[]) {
  const start = editor?.target
  const end = editor?.endLine
  return Boolean(start && end && anchors.some(anchor => anchor?.path === start.path && anchor.side === start.side
    && anchor.line >= start.line && anchor.line <= end))
}

export function AnnotationCard({ note, sessionAgent, draft, children }: {
  note: Comment & Pick<Annotation, 'author'>
  sessionAgent?: string
  draft?: boolean
  children?: ReactNode
}) {
  const side = note.side === 'old' ? 'Before' : 'After'
  const lines = note.endLine && note.line && note.endLine > note.line
    ? `lines ${note.line}–${note.endLine}` : `line ${note.line}`
  return (
    <div className="annotation" data-author={note.author}>
      <span className="annotation-author">
        {note.author === 'agent' && <ProviderMark agent={sessionAgent} />}
        {note.author === 'agent' ? 'Agent note' : 'Reviewer note'}{draft && ' · Draft'}{note.line ? ` · ${side} ${lines}` : ''}
      </span>
      <p>{note.body}</p>
      {children}
    </div>
  )
}

export function DraftNote({ draft, notes }: { draft: Draft; notes: NoteActions }) {
  return (
    <AnnotationCard note={{ ...draft, author: 'human' }} draft>
      {notes.canComment && <div className="draft-controls">
        <button type="button" className="text-button" onClick={() => notes.edit(draft)}>Edit</button>
        <button type="button" className="text-button" onClick={() => notes.remove(draft.id)}>Remove</button>
      </div>}
    </AnnotationCard>
  )
}

export function InlineNotes({ notes, annotations, before, after }: {
  notes: NoteActions
  annotations: Annotation[]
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
      {posted.map(note => <AnnotationCard key={note.id} note={note} sessionAgent={notes.sessionAgent} />)}
      {drafts.map(note => <DraftNote key={note.id} draft={note} notes={notes} />)}
      {editing && notes.form(notes.editor?.target?.side === 'old' ? after : before)}
    </div>
  )
}

export function CommentEditor({ editor, field, alternate, notice, onChange, onAlternate, onSubmit, onCancel }: {
  editor: Editor
  field: RefObject<HTMLTextAreaElement | null>
  alternate?: Location
  notice: string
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
      <textarea id="review-note" ref={field} rows={3} required value={editor.body}
        aria-describedby={target ? 'comment-composer-anchor' : undefined}
        onChange={event => onChange({ body: event.target.value })} />
      {editor.pickingEnd && <small className="comment-composer-status" role="status">Choose another line number on this side.</small>}
      <div className="comment-composer-footer">
        {target && <div className="comment-composer-tools">
          <button type="button" className="quiet-button" aria-pressed={Boolean(editor.pickingEnd)}
            onClick={() => onChange({ pickingEnd: !editor.pickingEnd })}>{hasRange ? 'Change end line' : 'Select end line'}</button>
          {alternate && !hasRange && <button type="button" className="text-button" onClick={() => onAlternate(alternate)}>
            Use {alternate.side === 'old' ? 'before' : 'after'} line {alternate.line}
          </button>}
        </div>}
        <div className="comment-composer-actions">
          <button type="button" className="text-button" onClick={onCancel}>Cancel</button>
          <button type="submit" className="button">{editor.id ? 'Save comment' : 'Add comment'}</button>
        </div>
      </div>
    </form>
  )
}
