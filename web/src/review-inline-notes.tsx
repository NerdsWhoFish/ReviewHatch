import { useEffect } from 'react'
import type { ReactNode, RefObject } from 'react'
import type { Annotation, Comment, Location } from './review-api'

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

export function rowInCommentRange(editor: Editor | null, ...anchors: (Location | undefined)[]) {
  const start = editor?.target
  const end = editor?.endLine
  return Boolean(start && end && anchors.some(anchor => anchor?.path === start.path && anchor.side === start.side
    && anchor.line >= start.line && anchor.line <= end))
}

export function AnnotationCard({ note, draft, children }: {
  note: Comment & Pick<Annotation, 'author'>
  draft?: boolean
  children?: ReactNode
}) {
  const side = note.side === 'old' ? 'Before' : 'After'
  const lines = note.endLine && note.line && note.endLine > note.line
    ? `lines ${note.line}–${note.endLine}` : `line ${note.line}`
  return (
    <div className="annotation" data-author={note.author}>
      <span className="annotation-author">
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
  const matches = (location: Location | null) => sameCommentStart(location, before) || sameCommentStart(location, after)
  const posted = annotations.filter(note => matches(commentLocation(note)))
  const drafts = notes.drafts.filter(note => matches(commentLocation(note)))
  const editing = notes.canComment && notes.editor?.target && matches(notes.editor.target)
  if (!posted.length && !drafts.length && !editing) return null
  return (
    <div className="inline-notes">
      {posted.map(note => <AnnotationCard key={note.id} note={note} />)}
      {drafts.filter(note => !editing || note.id !== notes.editor?.id)
        .map(note => <DraftNote key={note.id} draft={note} notes={notes} />)}
      {editing && notes.form(notes.editor?.target?.side === 'old' ? after : before)}
    </div>
  )
}

export function CommentEditor({ editor, field, lastLine, alternate, notice, onChange, onAlternate, onSubmit, onCancel }: {
  editor: Editor
  field: RefObject<HTMLTextAreaElement | null>
  lastLine: number
  alternate?: Location
  notice: string
  onChange: (patch: Partial<Editor>) => void
  onAlternate: (target: Location) => void
  onSubmit: (event: React.SubmitEvent<HTMLFormElement>) => void
  onCancel: () => void
}) {
  const target = editor.target
  useEffect(() => { field.current?.focus() }, [field])

  return (
    <form className={'note-form' + (target ? ' inline-comment-editor' : '')} onSubmit={onSubmit}>
      <strong>{target ? anchorText({ ...target, endLine: editor.endLine, body: '' }) : 'General note'}</strong>
      {target && <div className="range-option">
        <label>End line
          <input type="number" min={target.line} max={lastLine} step={1} value={editor.endLine ?? ''}
            placeholder={String(target.line)} onChange={event => onChange({
              endLine: event.target.value === '' ? undefined : event.target.valueAsNumber,
              pivot: target.line,
              pickingEnd: false,
            })} />
        </label>
        <button type="button" className="quiet-button" aria-pressed={Boolean(editor.pickingEnd)}
          aria-describedby={editor.pickingEnd ? undefined : 'comment-range-hint'}
          onClick={() => onChange({ pickingEnd: !editor.pickingEnd })}>Select end line</button>
        {alternate && editor.endLine === undefined && <button type="button" className="text-button" onClick={() => onAlternate(alternate)}>
          Use {alternate.side === 'old' ? 'before' : 'after'} line {alternate.line}
        </button>}
        {editor.pickingEnd
          ? <small role="status">Choose another line number on this side.</small>
          : <small className="comment-range-hint" id="comment-range-hint">Shift-click another line number to select a range.</small>}
      </div>}
      {notice && <p className="notice" role="alert">{notice}</p>}
      <label htmlFor="review-note">Comment</label>
      <textarea id="review-note" ref={field} rows={3} required value={editor.body}
        onChange={event => onChange({ body: event.target.value })} />
      <div className="draft-controls">
        <button type="submit" className="button">{editor.id ? 'Save comment' : 'Add comment'}</button>
        <button type="button" className="quiet-button" onClick={onCancel}>Cancel</button>
      </div>
    </form>
  )
}
