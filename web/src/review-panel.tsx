import { useEffect, useMemo, useRef, useState } from 'react'
import type { Annotation, Comment, Decision, FileDiff, Finding, Location, Review, Side } from './review-api'
import { errorMessage, post, request, reviewURL, statusTitle } from './review-api'
import { hunksForDiff, lineCount, linesForDiff } from './diff'
import type { Hunk, Line } from './diff'
import { CodeNavigation } from './code-navigation'
import { CodeSymbols } from './code-symbols'
import type { SymbolAnchor } from './code-symbols'
import { ReviewFileTree } from './review-file-tree'
import { buildReviewFileTree, reviewFilesInTreeOrder } from './review-file-order'
import { SyntaxText, useSyntax } from './syntax'
import type { SyntaxLines, SyntaxToken } from './syntax-language'

interface Draft extends Comment {
  id: string
}

interface Editor {
  target: Location | null
  body: string
  endLine?: number
  id?: string
}

interface DraftState {
  comments: Draft[]
  editor: Editor | null
}

type InspectCode = (location: Location, symbol?: SymbolAnchor) => void

const emptyDraft: DraftState = { comments: [], editor: null }
const markdownPath = 'document.md'
const linesPerPage = 140
const desktopFiles = '(min-width: 48rem)'
const currentFileInset = 48

function isScrollEnd(viewport: Element) {
  return viewport.scrollHeight - viewport.clientHeight - viewport.scrollTop <= 1
}

function useDesktopFiles() {
  const [desktop, setDesktop] = useState(() => window.matchMedia(desktopFiles).matches)
  useEffect(() => {
    const media = window.matchMedia(desktopFiles)
    const update = () => setDesktop(media.matches)
    media.addEventListener('change', update)
    update()
    return () => media.removeEventListener('change', update)
  }, [])
  return desktop
}

function fileHeadingID(path: string): string {
  return 'review-file:' + encodeURIComponent(path)
}

function readDraft(key: string): DraftState {
  try {
    const draft = sessionStorage.getItem(key)
    if (draft) {
      const value: DraftState = JSON.parse(draft)
      if (Array.isArray(value.comments)) return value
    }
  } catch {
    // The current tab still holds drafts if browser storage is unavailable.
  }
  return emptyDraft
}

function anchorText(comment: Comment): string {
  if (!comment.path || !comment.line) return 'General note'
  const range = comment.endLine && comment.endLine > comment.line ? `–${comment.endLine}` : ''
  return `${comment.path}:${comment.line}${range} · ${comment.side === 'old' ? 'Before' : 'After'}`
}

function commentsAt(line: Line, comments: Annotation[]): Annotation[] {
  return comments.filter(comment => comment.line !== undefined
    && (comment.side === 'old' ? comment.line === line.old : comment.line === line.new))
}

function documentLines(text: string): string[] {
  return text.replace(/\r?\n$/, '').split(/\r?\n/)
}

function AnnotationCard({ annotation }: { annotation: Annotation }) {
  const range = annotation.line && annotation.endLine && annotation.endLine > annotation.line
    ? ` · Lines ${annotation.line}–${annotation.endLine}` : ''
  return (
    <div className="annotation" data-author={annotation.author}>
      <span className="annotation-author">{annotation.author === 'agent' ? 'Agent note' : 'Reviewer note'}{range}</span>
      <p>{annotation.body}</p>
    </div>
  )
}

function LineRow({ line, path, comments, onComment, onInspect, selected, tokens }: {
  line: Line
  path: string
  comments: Annotation[]
  onComment?: (location: Location) => void
  onInspect: InspectCode
  selected: Location | null
  tokens?: readonly SyntaxToken[]
}) {
  const side: Side = line.new === undefined ? 'old' : 'new'
  const number = line.new ?? line.old
  const target = { path, side, line: number ?? 1, column: 1 }
  const highlighted = selected?.path === path && (selected.side === 'old' ? selected.line === line.old : selected.line === line.new)
  const before = line.old === undefined ? undefined : { path, side: 'old' as const, line: line.old, column: 1 }
  const after = line.new === undefined ? undefined : { path, side: 'new' as const, line: line.new, column: 1 }

  function inspectSelection(event: React.MouseEvent<HTMLElement>) {
    const selection = window.getSelection()
    if (!selection || selection.isCollapsed || !selection.anchorNode || !event.currentTarget.contains(selection.anchorNode)) return
    const range = selection.getRangeAt(0)
    if (!event.currentTarget.contains(range.startContainer)) return
    const prefix = document.createRange()
    prefix.selectNodeContents(event.currentTarget)
    prefix.setEnd(range.startContainer, range.startOffset)
    onInspect({ ...target, column: prefix.toString().length + 1 })
  }

  return (
    <div tabIndex={highlighted ? -1 : undefined} data-line-old={line.old} data-line-new={line.new}>
      <div className="diff-line" data-kind={line.kind} data-selected={highlighted || undefined}>
        <div className="line-gutter">
          {before && onComment
            ? <button className="line-number" type="button" aria-label={`Comment on before line ${before.line}`} onClick={() => onComment(before)}>{before.line}</button>
            : <span className="line-number">{before?.line}</span>}
          {after && onComment
            ? <button className="line-number" type="button" aria-label={`Comment on after line ${after.line}`} onClick={() => onComment(after)}>{after.line}</button>
            : <span className="line-number">{after?.line}</span>}
        </div>
        <span className="line-mark" aria-hidden="true">{line.kind === 'add' ? '+' : line.kind === 'remove' ? '−' : ' '}</span>
        <code onDoubleClick={inspectSelection}>
          <CodeSymbols text={line.text || ' '} tokens={tokens}
            onInspect={(column, symbol) => onInspect({ ...target, column }, symbol)} />
        </code>
        <button className="inspect-line" type="button" aria-label={`Inspect ${side === 'old' ? 'before' : 'after'} line ${number}`} title="Inspect line" onClick={() => onInspect(target)}>↗</button>
      </div>
      {(line.noNewline || line.crlf && line.kind !== 'context') && (
        <div className="line-detail">{line.noNewline ? 'No newline at end of file' : 'CRLF line ending'}</div>
      )}
      {commentsAt(line, comments).map(annotation => <AnnotationCard key={annotation.id} annotation={annotation} />)}
    </div>
  )
}

function LineHunk({ hunk, path, comments, onComment, onInspect, selected, destination, syntax }: {
  hunk: Hunk
  path: string
  comments: Annotation[]
  onComment?: (location: Location) => void
  onInspect: InspectCode
  selected: Location | null
  destination: Location | null
  syntax: Record<Side, SyntaxLines | undefined>
}) {
  const [view, setView] = useState({ page: 0, destination: null as Location | null })
  const jumpIndex = destination?.path === path && destination !== view.destination
    ? hunk.lines.findIndex(line => line[destination.side] === destination.line) : -1
  const lastPage = Math.ceil(hunk.lines.length / linesPerPage) - 1
  const page = jumpIndex < 0 ? Math.min(view.page, lastPage) : Math.floor(jumpIndex / linesPerPage)
  const start = page * linesPerPage
  const end = Math.min(start + linesPerPage, hunk.lines.length)
  return (
    <div>
      {page > 0 && <button className="hunk-gap" type="button" onClick={() => setView({ destination, page: page - 1 })}>Show preceding lines</button>}
      {hunk.lines.slice(start, end).map((line, index) => (
        <LineRow key={hunk.key + start + index} line={line} path={path} comments={comments} selected={selected}
          onComment={onComment} onInspect={onInspect}
          tokens={line.new === undefined ? syntax.old?.[(line.old ?? 1) - 1] : syntax.new?.[line.new - 1]} />
      ))}
      {page < lastPage && <button className="hunk-gap" type="button" onClick={() => setView({ destination, page: page + 1 })}>Show following lines</button>}
    </div>
  )
}

interface FileReviewProps {
  file: FileDiff
  comments: Annotation[]
  onComment?: (location: Location) => void
  onInspect: InspectCode
  selected: Location | null
  destination: Location | null
}

function FileReview({ file, comments, onComment, onInspect, selected, destination }: FileReviewProps) {
  const [expanded, setExpanded] = useState<ReadonlySet<number>>(new Set())
  const lines = useMemo(() => linesForDiff(file.before, file.after), [file.before, file.after])
  const oldSyntax = useSyntax(file.path, file.before)
  const newSyntax = useSyntax(file.path, file.after)
  const anchors = new Set(comments.filter(comment => comment.line !== undefined).map(comment => `${comment.side}:${comment.line}`))
  for (const location of [selected, destination]) {
    if (location?.path === file.path) anchors.add(`${location.side}:${location.line}`)
  }
  const hunks = hunksForDiff(lines, anchors)
  const visible = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (destination?.path !== file.path) return
    const line = visible.current?.querySelector<HTMLElement>(`[data-line-${destination.side}="${destination.line}"]`)
    line?.focus({ preventScroll: true })
    line?.scrollIntoView({ block: 'center' })
  }, [file.path, destination])

  return (
    <div className="diff-content" ref={visible}>
      {hunks.length === 0 && <p className="diff-empty">{file.after === null ? 'Empty file removed.' : 'Empty file.'}</p>}
      {hunks.map(hunk => (
        hunk.omitted && !expanded.has(hunk.key)
          ? <button className="hunk-gap" type="button" key={hunk.key} onClick={() => setExpanded(previous => new Set([...previous, hunk.key]))}>
            Show {hunk.lines.length} unchanged {hunk.lines.length === 1 ? 'line' : 'lines'}
          </button>
          : <LineHunk key={hunk.key} hunk={hunk} path={file.path} comments={comments} selected={selected}
            onComment={onComment} onInspect={onInspect} destination={destination} syntax={{ old: oldSyntax, new: newSyntax }} />
      ))}
    </div>
  )
}

function ReviewFileSection({ active, ...props }: FileReviewProps & { active: boolean }) {
  const [visited, setVisited] = useState(active)
  const section = useRef<HTMLElement>(null)
  const ready = active || visited || typeof IntersectionObserver === 'undefined'
  const heading = fileHeadingID(props.file.path)

  useEffect(() => {
    if (active) {
      setVisited(true)
      return
    }
    if (ready || !section.current) return
    const viewport = section.current.closest('.review-area')
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) {
        setVisited(true)
        observer.disconnect()
      }
    }, { root: viewport, rootMargin: '-20px 0px 260px' })
    observer.observe(section.current)
    return () => observer.disconnect()
  }, [active, ready])

  return (
    <section ref={section} className="diff-frame review-file-section" aria-labelledby={heading} data-review-path={props.file.path}>
      <h3 className="file-label" id={heading} tabIndex={-1}><code>{props.file.path}</code></h3>
      {ready && <FileReview {...props} />}
    </section>
  )
}

function MarkdownReview({ text, annotations, onComment }: {
  text: string
  annotations: Annotation[]
  onComment?: (location: Location) => void
}) {
  const [page, setPage] = useState(0)
  const lines = useMemo(() => documentLines(text), [text])
  const syntax = useSyntax(markdownPath, text)
  const start = page * linesPerPage
  return (
    <div className="diff-frame">
      <div className="file-label">Markdown attachment</div>
      <div className="markdown-lines">
        {page > 0 && <button className="hunk-gap" type="button" onClick={() => setPage(page - 1)}>Show preceding lines</button>}
        {lines.slice(start, start + linesPerPage).map((body, index) => {
          const line = start + index + 1
          return (
            <div key={line}>
              <div className="markdown-line">
                {onComment
                  ? <button className="line-number" type="button" aria-label={`Comment on document line ${line}`}
                    onClick={() => onComment({ path: markdownPath, side: 'new', line, column: 1 })}>{line}</button>
                  : <span className="line-number">{line}</span>}
                <code><SyntaxText text={body || ' '} tokens={syntax?.[line - 1]} /></code>
              </div>
              {annotations.filter(annotation => annotation.line === line).map(annotation => <AnnotationCard key={annotation.id} annotation={annotation} />)}
            </div>
          )
        })}
        {start + linesPerPage < lines.length && <button className="hunk-gap" type="button" onClick={() => setPage(page + 1)}>Show following lines</button>}
      </div>
    </div>
  )
}

function SnapshotSource({ review, location, onInspect, onClose }: {
  review: Review
  location: Location
  onInspect: InspectCode
  onClose: () => void
}) {
  const { path, side, line } = location
  const [content, setContent] = useState<string>()
  const syntax = useSyntax(path, content)
  const [error, setError] = useState('')
  const selection = useRef<HTMLDivElement>(null)
  const url = reviewURL(review.id) + '/source?' + new URLSearchParams({ revision: review.revision, path, side })

  useEffect(() => {
    const controller = new AbortController()
    void request<{ path: string; content: string }>(url, { signal: controller.signal })
      .then(result => { if (!controller.signal.aborted) setContent(result.content) })
      .catch((cause: unknown) => { if (!controller.signal.aborted) setError(errorMessage(cause)) })
    return () => controller.abort()
  }, [url])

  useEffect(() => {
    selection.current?.focus({ preventScroll: true })
    selection.current?.scrollIntoView({ block: 'center' })
  }, [content, line])

  const lines = content === undefined ? [] : documentLines(content)
  const start = Math.max(0, line - 51)
  return (
    <section className="diff-frame" aria-label="Snapshot source">
      <div className="file-label panel-bar">
        <div><code>{path}</code><span className="source-label">{side === 'old' ? 'Before' : 'After'} snapshot</span></div>
        <button type="button" className="quiet-button" onClick={onClose}>Back to changes</button>
      </div>
      {error && <p className="notice" role="alert">{error}</p>}
      {!error && content === undefined && <p className="diff-empty" role="status">Loading source…</p>}
      {content !== undefined && <div className="diff-content">
        {lines.slice(start, line + 50).map((body, index) => {
          const number = start + index + 1
          return (
            <div key={number} className="markdown-line source-line" ref={number === line ? selection : null}
              tabIndex={number === line ? -1 : undefined} data-selected={number === line || undefined}>
              <span className="line-number">{number}</span>
              <code><CodeSymbols text={body || ' '} tokens={syntax?.[number - 1]}
                onInspect={(column, symbol) => onInspect({ path, side, line: number, column }, symbol)} /></code>
              <button type="button" className="inspect-line" aria-label={`Inspect snapshot line ${number}`}
                onClick={() => onInspect({ path, side, line: number, column: 1 })}>↗</button>
            </div>
          )
        })}
      </div>}
    </section>
  )
}

function Findings({ findings, onJump }: { findings: Finding[]; onJump: (location: Location) => void }) {
  if (findings.length === 0) return null
  return (
    <section className="findings" aria-labelledby="findings-title">
      <h3 id="findings-title">Lint findings</h3>
      <ul>{findings.map(({ linter, path, line, column, rule, severity, message }, index) => (
        <li key={`${linter}:${path}:${line}:${column}:${index}`}>
          <p>{message}</p>
          <small>{[linter, rule, severity].filter(Boolean).join(' · ')}</small>
          {path && line && line > 0 && <button type="button" className="text-button" onClick={() => onJump({
            path, side: 'new', line, column: Math.max(1, column ?? 1),
          })}>{path}:{line}</button>}
        </li>
      ))}</ul>
    </section>
  )
}

export function ReviewPanel({ review, sessionLabel, backTo, onRefresh, onComplete }: {
  review: Review
  sessionLabel: string | undefined
  backTo: string
  onRefresh: () => void
  onComplete: (action: Decision) => void
}) {
  const storageKey = `reviewhatch:draft:${JSON.stringify([review.id, review.revision])}`
  const [draft, setDraft] = useState(() => readDraft(storageKey))
  const tree = useMemo(() => buildReviewFileTree(review.files ?? []), [review.files])
  const files = useMemo(() => reviewFilesInTreeOrder(tree), [tree])
  const annotations = review.annotations ?? []
  const [path, setPath] = useState<string | undefined>(() => files[0]?.path)
  const desktop = useDesktopFiles()
  const [fileJump, setFileJump] = useState<{ path: string; focus: boolean } | null>(null)
  const [selection, setSelection] = useState<Location | null>(null)
  const [destination, setDestination] = useState<Location | null>(null)
  const [snapshot, setSnapshot] = useState<Location | null>(null)
  const [inspector, setInspector] = useState<{ location: Location; symbol?: SymbolAnchor } | null>(null)
  const [busy, setBusy] = useState<Decision | null>(null)
  const [error, setError] = useState('')
  const notes = useRef<HTMLElement>(null)
  const editorField = useRef<HTMLTextAreaElement>(null)
  const title = useRef<HTMLHeadingElement>(null)
  const source = useRef<HTMLDivElement>(null)
  const clampedFileJump = useRef(false)
  const file = files.find(candidate => candidate.path === path) ?? files[0]
  const editor = draft.editor
  const editing = editor !== null
  const pending = review.kind === 'edit' && review.status === 'pending'
  const canSendFeedback = ['open', 'released', 'applied', 'apply_failed'].includes(review.status)
  const canComment = pending || canSendFeedback

  useEffect(() => {
    try {
      if (draft.comments.length > 0 || draft.editor !== null) sessionStorage.setItem(storageKey, JSON.stringify(draft))
      else sessionStorage.removeItem(storageKey)
    } catch {
      // Browser storage is optional. Drafts survive live refreshes in memory.
    }
  }, [draft, storageKey])

  useEffect(() => { title.current?.focus({ preventScroll: true }) }, [])

  useEffect(() => {
    if (editing) editorField.current?.focus()
  }, [editing])

  useEffect(() => {
    const contents = source.current
    const viewport = contents?.closest('.review-area')
    const sections = contents?.querySelectorAll<HTMLElement>('[data-review-path]')
    if (!desktop || snapshot || !contents || !viewport || !sections?.length) return

    let frame = 0
    function update() {
      frame = 0
      if (!viewport || !sections) return
      const bounds = viewport.getBoundingClientRect()
      const guide = bounds.top + currentFileInset
      const last = sections[sections.length - 1]
      if (isScrollEnd(viewport)) {
        if (clampedFileJump.current) return
        if (viewport.scrollTop > 0 && last.getBoundingClientRect().top < bounds.bottom) {
          setPath(last.dataset.reviewPath)
          return
        }
      } else {
        clampedFileJump.current = false
      }
      for (let i = sections.length - 1; i >= 0; i--) {
        if (i === 0 || sections[i].getBoundingClientRect().top <= guide) {
          setPath(sections[i].dataset.reviewPath)
          return
        }
      }
    }
    function schedule() {
      if (!frame) frame = window.requestAnimationFrame(update)
    }

    viewport.addEventListener('scroll', schedule, { passive: true })
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(schedule)
    observer?.observe(contents)
    observer?.observe(viewport)
    schedule()
    return () => {
      viewport.removeEventListener('scroll', schedule)
      observer?.disconnect()
      window.cancelAnimationFrame(frame)
    }
  }, [desktop, snapshot])

  useEffect(() => {
    if (!fileJump) return
    const heading = document.getElementById(fileHeadingID(fileJump.path))
    const section = heading?.closest('section')
    if (!section) return
    if (fileJump.focus) heading?.focus({ preventScroll: true })
    const viewport = section.closest('.review-area')
    function align() {
      section?.scrollIntoView({ block: 'start' })
      if (!desktop || !section || !viewport) return
      const guide = viewport.getBoundingClientRect().top + currentFileInset
      clampedFileJump.current = isScrollEnd(viewport) && section.getBoundingClientRect().top > guide
    }
    align()
    if (!desktop || typeof ResizeObserver === 'undefined' || !section.parentElement) return
    // A nearby diff opening during the jump can move the target.
    const observer = new ResizeObserver(align)
    const manual = new AbortController()
    const stop = () => {
      observer.disconnect()
      manual.abort()
    }
    for (const type of ['wheel', 'pointerdown', 'keydown']) {
      viewport?.addEventListener(type, stop, { signal: manual.signal })
    }
    observer.observe(section.parentElement)
    const timer = window.setTimeout(stop, 350)
    return () => {
      window.clearTimeout(timer)
      stop()
    }
  }, [desktop, fileJump])

  function selectFile(next: string, focus: boolean) {
    setPath(next)
    setSelection(null)
    setDestination(null)
    setSnapshot(null)
    setInspector(null)
    setFileJump({ path: next, focus })
  }

  function edit(next: Editor) {
    if (editor?.body.trim()) {
      editorField.current?.focus()
      return
    }
    setDraft(previous => ({ ...previous, editor: next }))
    if (editing) editorField.current?.focus()
    notes.current?.scrollIntoView({ block: 'nearest' })
  }

  function commentOn(target: Location | null) {
    if (!canComment) return
    if (target) setSelection(target)
    edit({ target, body: editor?.body ?? '' })
  }

  function inspect(target: Location, symbol?: SymbolAnchor) {
    setSelection(target)
    setInspector({ location: target, symbol })
  }

  function jump(location: Location) {
    if (inspector?.symbol) setInspector(null)
    clampedFileJump.current = false
    const target = files.find(candidate => candidate.path === location.path)
    if (!target || (location.side === 'old' ? target.before : target.after) === null) {
      setSnapshot(location)
      return
    }
    setSnapshot(null)
    setPath(location.path)
    setSelection(location)
    setDestination({ ...location })
  }

  function saveEditor(event: React.SubmitEvent) {
    event.preventDefault()
    if (!editor?.body.trim()) return
    const target = editor.target
    const next: Draft = {
      id: editor.id ?? crypto.randomUUID(),
      body: editor.body.trim(),
      ...(target ? { path: target.path, side: target.side, line: target.line, endLine: editor.endLine } : {}),
    }
    setDraft(previous => ({
      editor: null,
      comments: editor.id ? previous.comments.map(comment => comment.id === next.id ? next : comment) : [...previous.comments, next],
    }))
  }

  function editComment(comment: Draft) {
    const target = comment.path && comment.side && comment.line
      ? { path: comment.path, side: comment.side, line: comment.line, column: 1 }
      : null
    edit({ target, body: comment.body, id: comment.id, endLine: comment.endLine })
  }

  async function submit(action: Decision) {
    if (busy || editing) return
    setError('')
    setBusy(action)
    try {
      await post(reviewURL(review.id) + '/decision', {
        revision: review.revision,
        action,
        comments: draft.comments.map(({ path, side, line, endLine, body }) => ({ path, side, line, endLine, body })),
      })
      try {
        sessionStorage.removeItem(storageKey)
      } catch {
        // Browser storage is optional.
      }
      setDraft(emptyDraft)
      onRefresh()
      onComplete(action)
    } catch (cause) {
      setError(errorMessage(cause))
      onRefresh()
    } finally {
      setBusy(null)
    }
  }

  const targetFile = files.find(candidate => candidate.path === editor?.target?.path)
  const lastLine = editor?.target?.path === markdownPath && review.kind === 'markdown'
    ? documentLines(review.markdown ?? '').length
    : lineCount(editor?.target?.side === 'old' ? targetFile?.before : targetFile?.after)
  return (
    <article className="review" aria-label="Selected review">
      <header className="review-header">
        <div className="review-links">
          <a className="back-link" href={backTo}>← Inbox</a>
          {canComment && <button className="text-button notes-link" type="button" onClick={() => notes.current?.focus()}>Review notes ↓</button>}
        </div>
        <div className="review-meta">
          {sessionLabel && <span>{sessionLabel}</span>}
          {review.subagent && <span>Subagent · {review.subagent}</span>}
          <span className="status-badge" data-status={review.status}>{statusTitle(review.status)}</span>
          {review.deliveryStatus && <span className="delivery">Feedback {review.deliveryStatus.replaceAll('_', ' ')}</span>}
        </div>
        <h2 ref={title} tabIndex={-1}>{review.title || 'Untitled review'}</h2>
        {review.reason && <p className="review-reason">{review.reason}</p>}
      </header>

      <div className={desktop && file ? 'review-layout has-file-tree' : 'review-layout'}>
        {file && (desktop
          ? <ReviewFileTree tree={tree} count={files.length} selectedPath={file.path} onSelect={next => selectFile(next, true)} />
          : <div className="file-picker review-file-picker">
            <label htmlFor="review-file">Files changed <span>{files.length}</span></label>
            <select id="review-file" value={snapshot ? '' : file.path} onChange={event => selectFile(event.target.value, false)}>
              {snapshot && <option value="" disabled>Snapshot source</option>}
              {files.map(candidate => <option key={candidate.path}>{candidate.path}</option>)}
            </select>
          </div>)}
        <div className="review-source" ref={source}>
          <Findings findings={review.findings ?? []} onJump={jump} />
          {snapshot
            ? <SnapshotSource key={JSON.stringify([snapshot.path, snapshot.side])} review={review} location={snapshot}
              onInspect={inspect} onClose={() => setSnapshot(null)} />
            : review.kind === 'markdown'
            ? <MarkdownReview text={review.markdown ?? ''} annotations={annotations.filter(comment => comment.line !== undefined)}
              onComment={canComment ? commentOn : undefined} />
            : file && (desktop ? files : [file]).map(candidate => (
              <ReviewFileSection key={candidate.path} file={candidate}
                active={candidate.path === file.path || candidate.path === destination?.path}
                comments={annotations.filter(comment => comment.path === candidate.path)}
                onComment={canComment ? commentOn : undefined} onInspect={inspect} selected={selection} destination={destination} />
            ))}
        </div>

        <aside className="review-side">
          {inspector && <CodeNavigation key={JSON.stringify([inspector.location, inspector.symbol?.name])}
            id={review.id} revision={review.revision} initial={inspector.location} symbol={inspector.symbol}
            onJump={jump} onClose={() => setInspector(null)} />}
          <section className="review-notes" aria-label="Review notes" ref={notes} tabIndex={-1}>
          <div className="panel-bar">
            <h3>Review notes</h3>
            {canComment && <button type="button" className="quiet-button" onClick={() => commentOn(null)}>Add note</button>}
          </div>
          {annotations.filter(annotation => !annotation.line).map(annotation => <AnnotationCard key={annotation.id} annotation={annotation} />)}
          {draft.comments.length > 0 && <ul className="draft-list">{draft.comments.map(comment => (
            <li key={comment.id}>
              <small className="anchor-label">{anchorText(comment)}</small>
              <p>{comment.body}</p>
              {canComment && <div className="draft-controls">
                <button type="button" className="text-button" onClick={() => editComment(comment)}>Edit</button>
                <button type="button" className="text-button" onClick={() => setDraft(previous => ({
                  ...previous, comments: previous.comments.filter(candidate => candidate.id !== comment.id),
                }))}>Remove</button>
              </div>}
            </li>
          ))}</ul>}
          {editor && canComment && (
            <form className="note-form" onSubmit={saveEditor}>
              <strong>{editor.target ? anchorText({ ...editor.target, body: '' }) : 'General note'}</strong>
              {editor.target !== null && <div className="range-option">
                {review.kind === 'edit' && <button type="button" className="text-button" onClick={() => { if (editor.target) inspect(editor.target) }}>Inspect line</button>}
                <label>End line
                  <input type="number" min={editor.target.line} max={Math.max(editor.target.line, lastLine)} value={editor.endLine ?? ''}
                    placeholder={String(editor.target.line)} onChange={event => setDraft(previous => ({
                      ...previous, editor: { ...editor, endLine: event.target.value === '' ? undefined : Number(event.target.value) },
                    }))} />
                </label>
              </div>}
              <label htmlFor="review-note">Comment</label>
              <textarea id="review-note" ref={editorField} rows={4} required value={editor.body}
                onChange={event => setDraft(previous => ({ ...previous, editor: { ...editor, body: event.target.value } }))} />
              <div className="draft-controls">
                <button type="submit" className="button">{editor.id ? 'Save comment' : 'Add comment'}</button>
                <button type="button" className="quiet-button" onClick={() => setDraft(previous => ({ ...previous, editor: null }))}>Cancel</button>
              </div>
            </form>
          )}
          {canComment && !editor && draft.comments.length === 0 && annotations.length === 0 && <p className="review-hint">Select a line number to leave an inline note.</p>}
          {error && <p className="notice" role="alert">{error}</p>}
          {canComment && <div className="review-actions" aria-label="Submit review">
            {pending
              ? <>
                <button className="button" type="button" onClick={() => void submit('approve')} disabled={busy !== null || editing}>{busy === 'approve' ? 'Approving…' : draft.comments.length ? 'Approve with notes' : 'Approve'}</button>
                <button className="button button-outline" type="button" onClick={() => void submit('request_changes')} disabled={busy !== null || editing}>{busy === 'request_changes' ? 'Sending…' : 'Request changes'}</button>
              </>
              : <button className="button" type="button" onClick={() => void submit('feedback')} disabled={busy !== null || editing || draft.comments.length === 0}>{busy === 'feedback' ? 'Sending…' : 'Send feedback'}</button>}
            {editing && <small>Save or cancel the open comment first.</small>}
          </div>}
          </section>
        </aside>
      </div>
    </article>
  )
}
