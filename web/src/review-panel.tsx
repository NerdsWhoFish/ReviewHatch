import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { Annotation, Decision, FileDiff, Finding, Location, PRGroup, Review, ReviewSource, Side } from './review-api'
import { errorMessage, githubSourceURL, post, request, reviewURL, statusTitle } from './review-api'
import { fileSelections, hunksForDiff, lineCount, reviewDiff, selectedRow } from './diff'
import type { Hunk, Line, LineSelection } from './diff'
import { CodeNavigation } from './code-navigation'
import { FileOutline } from './file-outline'
import { LineCodeActions } from './line-code-actions'
import { CodeSymbols } from './code-symbols'
import type { SymbolAnchor } from './code-symbols'
import { ReviewFileTree } from './review-file-tree'
import { ReviewScrollbar } from './review-scrollbar'
import { buildReviewFileTree, reviewFilesInTreeOrder } from './review-file-order'
import { openSourceTab, ReviewSourceTabs, sourceTabID, sourceTabKey } from './review-source-tabs'
import type { SourceTab } from './review-source-tabs'
import { chooseCommentRange, commentDisplayLocation, validCommentRange } from './review-comment-range'
import { groupFindings } from './review-findings'
import type { FileFindings } from './review-findings'
import { LintFindings } from './review-lint'
import { anchorText, AnnotationCard, commentLocation, CommentEditor, DraftNote, InlineNotes, PostedNotes, sameCommentStart } from './review-inline-notes'
import type { Draft, Editor, NoteActions } from './review-inline-notes'
import { useCommentDrag } from './use-comment-drag'
import { SyntaxLimitNotice, SyntaxText, useSyntax } from './syntax'
import type { SyntaxLines, SyntaxToken } from './syntax-language'
import './review-commenting.css'

interface DraftState {
  comments: Draft[]
  editor: Editor | null
}

type InspectCode = (location: Location, symbol: SymbolAnchor) => void
type ReviewNotes = NoteActions & { drag: ReturnType<typeof useCommentDrag> }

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

function documentLines(text: string): string[] {
  return text.replace(/\r?\n$/, '').split(/\r?\n/)
}

function LineNumber({ target, alternate, label, notes }: { target: Location; alternate?: Location; label: string; notes: ReviewNotes }) {
  if (!notes.canComment) return <span className="line-number comment-gutter">{target.line}</span>
  const { start, move, end, cancel, ignoreClick } = notes.drag
  const editorStart = notes.editor?.target
  const rangeEnd = alternate && editorStart?.path === alternate.path && editorStart.side === alternate.side ? alternate : target
  return (
    <button className="line-number comment-gutter" type="button" aria-label={label}
      onPointerDown={event => {
        const origin = notes.editor?.pickingEnd ? rangeEnd : target
        start(event, origin, origin === target ? alternate : target)
      }} onPointerMove={move} onPointerUp={end}
      onPointerCancel={cancel} onLostPointerCapture={cancel}
      onClick={event => {
        if (!ignoreClick(event.detail)) notes.add(event.shiftKey || notes.editor?.pickingEnd ? rangeEnd : target, event.shiftKey)
      }}>
      {target.line}
    </button>
  )
}

function outlinePart(line: number, first: number, last: number) {
  if (line < first || line > last) return undefined
  if (line === first) return line === last ? 'single' : 'start'
  return line === last ? 'end' : 'middle'
}

function LineRow({ line, path, comments, findings, notes, onInspect, selected, outline, tokens }: {
  line: Line
  path: string
  comments: Annotation[]
  findings?: readonly Finding[]
  notes: ReviewNotes
  onInspect?: InspectCode
  selected: LineSelection | null
  outline: ReturnType<typeof outlinePart>
  tokens?: readonly SyntaxToken[]
}) {
  const side: Side = line.new === undefined ? 'old' : 'new'
  const number = line.new ?? line.old
  const target = { path, side, line: number ?? 1, column: 1 }
  const highlighted = selectedRow(selected, line.old, line.new)
  const before = line.old === undefined ? undefined : { path, side: 'old' as const, line: line.old, column: 1 }
  const after = line.new === undefined ? undefined : { path, side: 'new' as const, line: line.new, column: 1 }

  return (
    <div data-comment-row="" data-comment-outline={outline} tabIndex={highlighted ? -1 : undefined}
      data-line-old={line.old} data-line-new={line.new}>
      <div className="diff-line" data-kind={line.kind} data-selected={highlighted || undefined}
        data-code-path={onInspect ? path : undefined} data-code-side={side} data-code-line={onInspect ? number : undefined}
        data-comment-range={highlighted && selected?.endLine !== undefined || undefined}>
        <LineNumber target={target} alternate={after && before}
          label={`Comment on ${side === 'old' ? 'before' : 'after'} line ${number}`} notes={notes} />
        <span className="line-mark" aria-hidden="true">{line.kind === 'add' ? '+' : line.kind === 'remove' ? '−' : ' '}</span>
        <code>
          <CodeSymbols text={line.text || ' '} tokens={tokens} changes={line.changes}
            onInspect={onInspect && ((column, symbol) => onInspect({ ...target, column }, symbol))} />
        </code>
        {onInspect && <span data-line-actions="" />}
      </div>
      <LintFindings findings={findings} inline />
      {(line.noNewline || line.crlf && line.kind !== 'context') && (
        <div className="line-detail">{line.noNewline ? 'No newline at end of file' : 'CRLF line ending'}</div>
      )}
      <InlineNotes notes={notes} annotations={comments} before={before} after={after} />
    </div>
  )
}

function LineHunk({ hunk, path, comments, findings, notes, onInspect, selected, destination, syntax }: {
  hunk: Hunk
  path: string
  comments: Annotation[]
  findings?: ReadonlyMap<number, readonly Finding[]>
  notes: ReviewNotes
  onInspect?: InspectCode
  selected: LineSelection | null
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
  const visible = hunk.lines.slice(start, end)
  let first = -1
  let last = -1
  if (selected?.endLine !== undefined) {
    visible.forEach((line, index) => {
      if (!selectedRow(selected, line.old, line.new)) return
      if (first < 0) first = index
      last = index
    })
  }
  return (
    <div data-comment-group="">
      {page > 0 && <button className="hunk-gap" type="button" onClick={() => setView({ destination, page: page - 1 })}>Show preceding lines</button>}
      {visible.map((line, index) => (
        <LineRow key={hunk.key + start + index} line={line} path={path} comments={comments} selected={selected}
          notes={notes} onInspect={onInspect} outline={outlinePart(index, first, last)}
          findings={line.new === undefined ? undefined : findings?.get(line.new)}
          tokens={line.new === undefined ? syntax.old?.[(line.old ?? 1) - 1] : syntax.new?.[line.new - 1]} />
      ))}
      {page < lastPage && <button className="hunk-gap" type="button" onClick={() => setView({ destination, page: page + 1 })}>Show following lines</button>}
    </div>
  )
}

interface FileReviewProps {
  detail?: string
  file: FileDiff
  wrapLines: boolean
  previousPath?: string
  comments: Annotation[]
  findings?: FileFindings
  notes: ReviewNotes
  onInspect?: InspectCode
  selected: LineSelection | null
  layoutSelection: LineSelection | null
  destination: Location | null
}

function FileReview({ file, wrapLines, previousPath, comments, findings, notes, onInspect, selected, layoutSelection, destination }: FileReviewProps) {
  const [expanded, setExpanded] = useState<ReadonlySet<number>>(new Set())
  const { lines, lineLimited, inlineLimited } = useMemo(() => reviewDiff(file.before, file.after), [file.before, file.after])
  const oldSyntax = useSyntax(previousPath ?? file.path, file.before)
  const newSyntax = useSyntax(file.path, file.after)
  const anchors = new Set<string>()
  function anchorRange(start: Location | null | undefined, endLine?: number) {
    if (start?.path !== file.path) return
    anchors.add(`${start.side}:${start.line}`)
    if (endLine !== undefined) anchors.add(`${start.side}:${endLine}`)
  }
  for (const note of comments) anchorRange(commentLocation(note), note.endLine)
  for (const note of notes.drafts) anchorRange(commentLocation(note), note.endLine)
  anchorRange(notes.editor?.target, notes.editor?.endLine)
  anchorRange(destination)
  for (const line of findings?.byLine.keys() ?? []) anchors.add(`new:${line}`)
  const hunks = hunksForDiff(lines, anchors, layoutSelection)
  const visible = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (destination?.path !== file.path) return
    const line = visible.current?.querySelector<HTMLElement>(`[data-line-${destination.side}="${destination.line}"]`)
    const focus = line?.querySelector<HTMLTextAreaElement>('#review-note') ?? line
    focus?.focus({ preventScroll: true })
    line?.scrollIntoView({ block: 'center' })
  }, [file.path, destination])

  return <>
    <div className="diff-content" ref={visible}>
      <SyntaxLimitNotice limits={[oldSyntax?.limit, newSyntax?.limit]} />
      {lineLimited && <p className="review-file-detail" role="status">Showing whole-file changes because the line diff reached its limit.</p>}
      {!lineLimited && inlineLimited && <p className="review-file-detail" role="status">Some inline change highlights were skipped because the diff reached its limit.</p>}
      {hunks.length === 0 && <p className="diff-empty">{file.after === null ? 'Empty file removed.' : 'Empty file.'}</p>}
      {hunks.map(hunk => (
        hunk.omitted && !expanded.has(hunk.key)
          ? <button className="hunk-gap" type="button" key={hunk.key} onClick={() => setExpanded(previous => new Set([...previous, hunk.key]))}>
            Show {hunk.lines.length} unchanged {hunk.lines.length === 1 ? 'line' : 'lines'}
          </button>
          : <LineHunk key={hunk.key} hunk={hunk} path={file.path} comments={comments} selected={selected}
            findings={findings?.byLine} notes={notes} onInspect={onInspect} destination={destination}
            syntax={{ old: oldSyntax?.lines, new: newSyntax?.lines }} />
      ))}
    </div>
    <ReviewScrollbar content={visible} label={`Scroll ${file.path} horizontally`} enabled={!wrapLines} />
  </>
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
      {props.previousPath && props.previousPath !== props.file.path && <p className="review-file-detail">Renamed from <code>{props.previousPath}</code></p>}
      {props.detail && <p className="review-file-detail">{props.detail}</p>}
      <LintFindings findings={props.findings?.unlocated} />
      {ready && <FileReview {...props} />}
    </section>
  )
}

function MarkdownReview({ text, wrapLines, annotations, findings, notes, destination, selected }: {
  text: string
  wrapLines: boolean
  annotations: Annotation[]
  findings?: FileFindings
  notes: ReviewNotes
  destination: Location | null
  selected: LineSelection | null
}) {
  const [view, setView] = useState({ page: 0, destination: null as Location | null })
  const visible = useRef<HTMLDivElement>(null)
  const lines = useMemo(() => documentLines(text), [text])
  const syntax = useSyntax(markdownPath, text)
  const page = destination?.path === markdownPath && destination !== view.destination
    ? Math.floor((destination.line - 1) / linesPerPage) : view.page
  const start = page * linesPerPage
  const first = selected?.side === 'new' ? Math.max(start + 1, selected.line) : 0
  const last = selected?.side === 'new' ? Math.min(start + linesPerPage, lines.length, selected.endLine ?? 0) : 0
  useEffect(() => {
    if (destination?.path !== markdownPath) return
    const row = visible.current?.querySelector<HTMLElement>(`[data-line-new="${destination.line}"]`)
    const focus = row?.querySelector<HTMLTextAreaElement>('#review-note') ?? row
    focus?.focus({ preventScroll: true })
    row?.scrollIntoView({ block: 'center' })
  }, [destination])
  return (
    <div className="diff-frame">
      <div className="file-label">Markdown attachment</div>
      <SyntaxLimitNotice limits={[syntax?.limit]} />
      <LintFindings findings={findings?.unlocated} />
      <div className="markdown-lines" data-comment-group="" ref={visible}>
        {page > 0 && <button className="hunk-gap" type="button" onClick={() => setView({ page: page - 1, destination })}>Show preceding lines</button>}
        {lines.slice(start, start + linesPerPage).map((body, index) => {
          const line = start + index + 1
          const target: Location = { path: markdownPath, side: 'new', line, column: 1 }
          const highlighted = selectedRow(selected, undefined, line)
          return (
            <div key={line} data-comment-row="" data-comment-outline={outlinePart(line, first, last)}
              data-line-new={line} tabIndex={-1}>
              <div className="markdown-line" data-selected={highlighted || undefined}
                data-comment-range={highlighted && selected?.endLine !== undefined || undefined}>
                <LineNumber target={target} label={`Comment on document line ${line}`} notes={notes} />
                <code><SyntaxText text={body || ' '} tokens={syntax?.lines?.[line - 1]} /></code>
              </div>
              <LintFindings findings={findings?.byLine.get(line)} inline />
              <InlineNotes notes={notes} annotations={annotations} after={target} />
            </div>
          )
        })}
        {start + linesPerPage < lines.length && <button className="hunk-gap" type="button"
          onClick={() => setView({ page: page + 1, destination })}>Show following lines</button>}
      </div>
      <ReviewScrollbar content={visible} label="Scroll attachment horizontally" enabled={!wrapLines} />
    </div>
  )
}

function SnapshotSource({ review, location, onInspect, wrapLines }: {
  review: Review
  location: Location
  onInspect: InspectCode
  wrapLines: boolean
}) {
  const { path, side, line } = location
  const [source, setSource] = useState<ReviewSource>()
  const content = source?.content
  const syntax = useSyntax(path, content)
  const [error, setError] = useState('')
  const [view, setView] = useState<{ location: Location; page: number }>()
  const selection = useRef<HTMLDivElement>(null)
  const heading = useRef<HTMLDivElement>(null)
  const visible = useRef<HTMLDivElement>(null)
  const url = reviewURL(review.id) + '/source?' + new URLSearchParams({ revision: review.revision, path, side })

  useEffect(() => {
    const controller = new AbortController()
    void request<ReviewSource>(url, { signal: controller.signal })
      .then(result => { if (!controller.signal.aborted) setSource(result) })
      .catch((cause: unknown) => { if (!controller.signal.aborted) setError(errorMessage(cause)) })
    return () => controller.abort()
  }, [url])

  useEffect(() => {
    if (!error && content === undefined) return
    const target = selection.current ?? heading.current
    target?.focus({ preventScroll: true })
    target?.scrollIntoView({ block: 'center' })
  }, [content, error, location])

  const lines = useMemo(() => content === undefined ? [] : documentLines(content), [content])
  const lastPage = Math.max(0, Math.ceil(lines.length / linesPerPage) - 1)
  const page = Math.min(lastPage, view?.location === location ? view.page : Math.floor((line - 1) / linesPerPage))
  const start = page * linesPerPage
  return (
    <section className="diff-frame" aria-label="Snapshot source"
      style={{ '--gutter-digits': String(lines.length || line).length } as React.CSSProperties}>
      <div className="file-label snapshot-file-heading" ref={heading} tabIndex={-1}>
        <code>{path}</code><span className="source-label">{side === 'old' ? 'Before' : 'After'} snapshot</span>
      </div>
      {error && <p className="notice" role="alert">{error}</p>}
      <SyntaxLimitNotice limits={[syntax?.limit]} />
      {!error && content === undefined && <p className="diff-empty" role="status">Loading source…</p>}
      {content !== undefined && <div className="diff-content" ref={visible}>
        {page > 0 && <button className="hunk-gap" type="button" onClick={() => setView({ location, page: page - 1 })}>
          Show preceding lines
        </button>}
        {lines.slice(start, start + linesPerPage).map((body, index) => {
          const number = start + index + 1
          return (
            <div key={number} className="markdown-line source-line" ref={number === line ? selection : null}
              tabIndex={number === line ? -1 : undefined} data-selected={number === line || undefined}
              data-code-path={source?.navigationAvailable ? path : undefined} data-code-side={side}
              data-code-line={source?.navigationAvailable ? number : undefined}>
              <span className="line-number">{number}</span>
              <code><CodeSymbols text={body || ' '} tokens={syntax?.lines?.[number - 1]}
                onInspect={source?.navigationAvailable ? (column, symbol) => onInspect({ path, side, line: number, column }, symbol) : undefined} /></code>
              {source?.navigationAvailable && <span data-line-actions="" />}
            </div>
          )
        })}
        {page < lastPage && <button className="hunk-gap" type="button" onClick={() => setView({ location, page: page + 1 })}>
          Show following lines
        </button>}
      </div>}
      <ReviewScrollbar content={visible} label={`Scroll ${path} horizontally`} enabled={!wrapLines && content !== undefined} />
    </section>
  )
}

function githubDiscussionNotice(status: NonNullable<Review['pullRequest']>['discussionStatus']) {
  switch (status) {
    case 'loading': return 'Loading GitHub discussion…'
    case 'stale': return 'GitHub discussion could not be refreshed. Showing previously loaded comments.'
    case 'unavailable': return 'GitHub discussion is unavailable.'
    default: return undefined
  }
}

function PRReviewActions({ review, prGroup, onSelectPRFile, onDismissPR, onRefresh, disabled = false }: Pick<ReviewPanelProps,
  'review' | 'prGroup' | 'onSelectPRFile' | 'onDismissPR' | 'onRefresh'> & { disabled?: boolean }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const revision = review.pullRequest?.dismissalRevision
  const files = prGroup?.files ?? []

  async function dismiss() {
    if (busy || !revision) return
    setError('')
    setBusy(true)
    try {
      await post(reviewURL(review.id) + '/dismiss-pr', { revision })
      onDismissPR()
    } catch (cause) {
      setError(errorMessage(cause))
      onRefresh()
    } finally {
      setBusy(false)
    }
  }

  return <>
    <div className="pr-review-actions">
      {files.length > 0 && <div className="file-picker">
        <label htmlFor="pr-review-file">PR files <span>{prGroup?.pending} of {files.length} waiting</span></label>
        <select id="pr-review-file" value={review.id} disabled={busy || disabled}
          onChange={event => onSelectPRFile(event.target.value)}>
          {prGroup?.discussionId && <option value={prGroup.discussionId}>GitHub discussion</option>}
          {files.map(file => <option key={file.id} value={file.id}>
            {file.path} · {statusTitle(file.status, undefined, 'github-pr')}
          </option>)}
        </select>
      </div>}
      {revision && <button className="button button-outline" type="button" disabled={busy || disabled} onClick={() => void dismiss()}>
        {busy ? 'Dismissing…' : 'Dismiss PR review'}
      </button>}
    </div>
    {error && <p className="notice" role="alert">{error}</p>}
  </>
}

function GitHubDiscussion(props: ReviewPanelProps) {
  const { review, sessionLabel, backTo } = props
  const title = useRef<HTMLHeadingElement>(null)
  useEffect(() => { title.current?.focus({ preventScroll: true }) }, [])
  const pr = review.pullRequest
  const url = githubSourceURL(pr?.url)
  const notice = githubDiscussionNotice(pr?.discussionStatus)
  return (
    <article className="review" aria-label="GitHub discussion">
      <header className="review-header">
        <div className="review-links"><a className="back-link" href={backTo}>← Inbox</a></div>
        <div className="review-meta">
          {sessionLabel && <span>{sessionLabel}</span>}
          {pr && <span>Head <code title={pr.head}>{pr.head.slice(0, 12)}</code></span>}
          {url && <a className="review-github-link" href={url} target="_blank" rel="noreferrer">View pull request</a>}
        </div>
        <h2 ref={title} tabIndex={-1}>{props.prTitle ?? review.title}</h2>
        <PRReviewActions {...props} />
      </header>
      <section className="review-notes review-discussion" aria-label="Imported GitHub comments">
        {notice && <p className="review-hint" role="status">{notice}</p>}
        <PostedNotes annotations={review.annotations} />
        {!notice && review.annotations.length === 0 && <p className="review-hint">No unresolved threads or PR-wide comments.</p>}
      </section>
    </article>
  )
}

type ReviewPanelProps = {
  review: Review
  wrapLines: boolean
  onWrapLinesChange: (wrap: boolean) => void
  sessionLabel: string | undefined
  sessionAgent?: string
  backTo: string
  onRefresh: () => void
  onComplete: (action: Decision) => void
  prGroup?: PRGroup
  prTitle?: string
  onSelectPRFile: (id: string) => void
  onDismissPR: () => void
}

export function ReviewPanel(props: ReviewPanelProps) {
  return props.review.pullRequest?.discussionOnly ? <GitHubDiscussion {...props} /> : <FileReviewPanel {...props} />
}

function FileReviewPanel(props: ReviewPanelProps) {
  const { review, sessionLabel, sessionAgent, backTo, onRefresh, onComplete, wrapLines, onWrapLinesChange } = props
  const storageKey = `reviewhatch:draft:${JSON.stringify([review.id, review.revision])}`
  const [draft, setDraft] = useState(() => readDraft(storageKey))
  const tree = useMemo(() => buildReviewFileTree(review.files ?? []), [review.files])
  const files = useMemo(() => reviewFilesInTreeOrder(tree), [tree])
  const navigationPaths = useMemo(() => new Set(review.navigationPaths), [review.navigationPaths])
  const fileLengths = useMemo(() => new Map(files.map(file => [
    file.path, { old: lineCount(file.before), new: lineCount(file.after) },
  ])), [files])
  const markdownLength = useMemo(() => documentLines(review.markdown ?? '').length, [review.markdown])
  const findings = useMemo(() => groupFindings(review.findings ?? [],
    review.kind === 'markdown' ? new Map([[markdownPath, { new: markdownLength }]]) : fileLengths,
  ), [fileLengths, markdownLength, review.findings, review.kind])
  const gutterDigits = String(Math.max(markdownLength, ...Array.from(fileLengths.values(), size => Math.max(size.old, size.new)))).length
  const annotations = review.annotations ?? []
  const [path, setPath] = useState<string | undefined>(() => draft.editor?.target?.path ?? files[0]?.path)
  const desktop = useDesktopFiles()
  const [fileJump, setFileJump] = useState<{ path: string; focus: boolean } | null>(null)
  const [selection, setSelection] = useState<LineSelection | null>(() => draft.editor?.target
    ? { ...draft.editor.target, endLine: draft.editor.endLine } : null)
  const [destination, setDestination] = useState<Location | null>(() => draft.editor?.target
    ? commentDisplayLocation(draft.editor.target, draft.editor.endLine) : null)
  const [sourceTabs, setSourceTabs] = useState<SourceTab[]>([])
  const [activeSource, setActiveSource] = useState<string | null>(null)
  const [inspector, setInspector] = useState<{ location: Location; symbol: SymbolAnchor } | null>(null)
  const [busy, setBusy] = useState<Decision | null>(null)
  const [error, setError] = useState('')
  const [noteError, setNoteError] = useState('')
  const notes = useRef<HTMLElement>(null)
  const editorField = useRef<HTMLTextAreaElement>(null)
  const title = useRef<HTMLHeadingElement>(null)
  const source = useRef<HTMLDivElement>(null)
  const changesScroll = useRef<number | null>(null)
  const clampedFileJump = useRef(false)
  const snapshot = sourceTabs.find(tab => sourceTabKey(tab.location) === activeSource)?.location
  const file = files.find(candidate => candidate.path === path) ?? files[0]
  const editor = draft.editor
  const editing = editor !== null
  const isPullRequest = review.kind === 'github-pr'
  const pullRequest = isPullRequest ? review.pullRequest : undefined
  const showFileTree = !props.prGroup
  const showFileNavigator = file && (showFileTree || navigationPaths.has(file.path))
  const pullRequestURL = githubSourceURL(pullRequest?.url)
  const pending = (review.kind === 'edit' || review.kind === 'local-change' || isPullRequest) && review.status === 'pending'
  const approveLabel = isPullRequest ? 'Mark reviewed'
    : review.kind === 'local-change' ? 'Approve change'
    : review.detached ? 'Send approval' : draft.comments.length ? 'Approve with notes' : 'Approve'
  const canSendFeedback = isPullRequest ? pullRequest?.feedbackAllowed === true
    : ['open', 'released', 'applied', 'apply_failed', 'approved', 'denied'].includes(review.status)
  const historical = isPullRequest && ['approved', 'denied'].includes(review.status) && !canSendFeedback
  const advisoryFailure = review.localChange?.toolError ?? pullRequest?.toolError
    ?? (isPullRequest && review.check === 'failed' ? review.reason : undefined)
  const discussionNotice = githubDiscussionNotice(pullRequest?.discussionStatus)
  const canComment = pending || canSendFeedback
  const queuedDecision = busy === 'approve' || busy === 'request_changes'
  const displayedStatus = busy === 'approve' ? 'approved' : busy === 'request_changes' ? 'denied' : review.status
  const displayedLabel = busy === 'approve' ? (isPullRequest ? 'Marked reviewed' : 'Approved')
    : busy === 'request_changes' ? 'Changes requested' : statusTitle(displayedStatus, undefined, review.kind)
  const drag = useCommentDrag(lastLine, finishCommentDrag)

  useEffect(() => {
    try {
      if (draft.comments.length > 0 || draft.editor !== null) sessionStorage.setItem(storageKey, JSON.stringify(draft))
      else sessionStorage.removeItem(storageKey)
    } catch {
      // Browser storage is optional. Drafts survive live refreshes in memory.
    }
  }, [draft, storageKey])

  useEffect(() => { (editorField.current ?? title.current)?.focus({ preventScroll: true }) }, [])

  useLayoutEffect(() => {
    if (activeSource !== null || changesScroll.current === null) return
    const viewport = source.current?.closest('.review-area')
    if (viewport) viewport.scrollTop = changesScroll.current
    changesScroll.current = null
  }, [activeSource])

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
    changesScroll.current = null
    setActiveSource(null)
    setInspector(null)
    setFileJump({ path: next, focus })
  }

  function edit(next: Editor) {
    if (editor?.body.trim()) {
      if (editor.target) revealComment(editor.target, editor.endLine)
      else editorField.current?.focus()
      return
    }
    setNoteError('')
    setDraft(previous => ({ ...previous, editor: next }))
    if (next.target) revealComment(next.target, next.endLine)
    else notes.current?.scrollIntoView({ block: 'nearest' })
  }

  function commentOn(target: Location | null, extend = false) {
    if (!canComment) return
    if (target && editor?.target && (extend || editor.pickingEnd)) {
      const start = { ...editor.target, line: editor.pivot ?? editor.target.line }
      const range = chooseCommentRange(start, target, lastLine(target))
      if (!range) {
        revealComment(editor.target, editor.endLine)
        setNoteError('Choose an end line on the same side of this file.')
        return
      }
      updateEditor({ ...range, pivot: start.line, pickingEnd: false })
      revealComment(range.target, range.endLine)
      return
    }
    edit({ target, body: '', pivot: target?.line })
  }

  function finishCommentDrag(range: NonNullable<ReturnType<typeof chooseCommentRange>>, start: Location) {
    if (!range.endLine) {
      commentOn(start)
      return
    }
    const active = editor?.target
    if (active && sameCommentStart(start, { ...active, line: editor.pivot ?? active.line })) {
      updateEditor({ ...range, pivot: start.line, pickingEnd: false })
      revealComment(range.target, range.endLine)
      return
    }
    edit({ ...range, body: '', pivot: start.line })
  }

  function revealComment(start: Location, endLine?: number) {
    const target = commentDisplayLocation(start, endLine)
    changesScroll.current = null
    setActiveSource(null)
    if (review.kind === 'edit' || review.kind === 'local-change' || isPullRequest) {
      clampedFileJump.current = false
      setPath(target.path)
    }
    setSelection({ ...start, endLine })
    setDestination(target)
  }

  function lastLine(target: Location): number {
    return review.kind === 'markdown' ? markdownLength : fileLengths.get(target.path)?.[target.side] ?? 0
  }

  function updateEditor(patch: Partial<Editor>) {
    setNoteError('')
    setDraft(previous => ({
      ...previous, editor: previous.editor ? { ...previous.editor, ...patch } : null,
    }))
  }

  function focusNoteControl(target: Location | null) {
    if (!target) {
      notes.current?.querySelector<HTMLButtonElement>('.panel-bar button')?.focus({ preventScroll: true })
      return
    }
    editorField.current?.closest('[data-line-old], [data-line-new]')
      ?.querySelector<HTMLButtonElement>('.comment-gutter')?.focus({ preventScroll: true })
  }

  function inspect(target: Location, symbol: SymbolAnchor) {
    setSelection(target)
    setInspector({ location: target, symbol })
  }

  function jump(location: Location) {
    setInspector(null)
    clampedFileJump.current = false
    const target = files.find(candidate => candidate.path === location.path)
    if (!target || (location.side === 'old' ? target.before : target.after) === null) {
      viewSource(sourceTabKey(location))
      setSourceTabs(tabs => openSourceTab(tabs, location))
      return
    }
    changesScroll.current = null
    setActiveSource(null)
    setPath(location.path)
    setSelection(location)
    setDestination({ ...location })
  }

  function viewSource(key: string | null) {
    if (activeSource === null && key !== null) {
      changesScroll.current = source.current?.closest('.review-area')?.scrollTop ?? null
    }
    setInspector(null)
    setActiveSource(key)
  }

  function pinSource(key: string) {
    setSourceTabs(tabs => tabs.map(tab => sourceTabKey(tab.location) === key ? { ...tab, pinned: true } : tab))
  }

  function closeSource(key: string) {
    viewSource(null)
    setSourceTabs(tabs => tabs.filter(tab => sourceTabKey(tab.location) !== key))
    if (sourceTabs.length > 1) document.getElementById(sourceTabID(null))?.focus({ preventScroll: true })
    else title.current?.focus({ preventScroll: true })
  }

  function saveEditor(event: React.SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!editor?.body.trim()) return
    const target = editor.target
    if (target && !validCommentRange(target.line, editor.endLine, lastLine(target))) {
      setNoteError('Choose an end line on the same side of this file.')
      return
    }
    const next: Draft = {
      id: editor.id ?? crypto.randomUUID(),
      body: editor.body.trim(),
      ...(target ? {
        path: target.path, side: target.side, line: target.line,
        endLine: editor.endLine === target.line ? undefined : editor.endLine,
      } : {}),
    }
    focusNoteControl(target)
    if (target) setSelection({ ...target, endLine: editor.endLine })
    setDraft(previous => ({
      editor: null,
      comments: editor.id ? previous.comments.map(comment => comment.id === next.id ? next : comment) : [...previous.comments, next],
    }))
  }

  function editComment(comment: Draft) {
    const target = commentLocation(comment)
    edit({ target, body: comment.body, id: comment.id, endLine: comment.endLine, pivot: target?.line })
  }

  function removeComment(id: string) {
    setDraft(previous => ({ ...previous, comments: previous.comments.filter(note => note.id !== id) }))
  }

  function closeEditor() {
    if (editor?.target) {
      const end = commentDisplayLocation(editor.target, editor.endLine)
      setSelection(null)
      window.requestAnimationFrame(() => {
        const file = review.kind === 'markdown' ? source.current
          : document.getElementById(fileHeadingID(end.path))?.closest('.review-file-section')
        file?.querySelector<HTMLButtonElement>(`[data-line-${end.side}="${end.line}"] .comment-gutter`)
          ?.focus({ preventScroll: true })
      })
    } else {
      focusNoteControl(null)
    }
    setNoteError('')
    setDraft(previous => ({ ...previous, editor: null }))
  }

  function form(alternate?: Location) {
    if (!canComment || !editor) return null
    return (
      <CommentEditor editor={editor} field={editorField} notice={noteError} alternate={alternate}
        onChange={updateEditor}
        onAlternate={target => {
          updateEditor({ target, pivot: target.line, pickingEnd: false })
          revealComment(target)
        }} onSubmit={saveEditor} onCancel={closeEditor} />
    )
  }

  async function submit(action: Decision) {
    if (busy || editing) return
    const submitted = draft.comments
    setError('')
    setBusy(action)
    try {
      await post(reviewURL(review.id) + '/decision', {
        revision: review.revision,
        action,
        comments: submitted.map(({ path, side, line, endLine, body }) => ({ path, side, line, endLine, body })),
      })
      if (action === 'ask_agent') {
        setDraft(previous => ({ ...previous, comments: previous.comments.filter(note => !submitted.includes(note)) }))
        onRefresh()
        return
      }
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

  const noteActions: ReviewNotes = {
    drafts: draft.comments, editor, canComment, sessionAgent, add: commentOn, select: revealComment,
    edit: editComment, remove: removeComment, form, drag,
  }
  const inlineDrafts = draft.comments.filter(note => commentLocation(note) !== null)
  return (
    <article className="review" aria-label="Selected review" data-nowrap={!wrapLines || undefined}
      style={{ '--gutter-digits': gutterDigits } as React.CSSProperties}>
      <LineCodeActions container={source} id={review.id} revision={review.revision} inspect={inspect} />
      <header className="review-header">
        <div className="review-links">
          <a className="back-link" href={backTo}>← Inbox</a>
          {canComment && <button className="text-button notes-link" type="button" onClick={() => notes.current?.focus()}>Review notes ↓</button>}
        </div>
        <div className="review-meta">
          {sessionLabel && <span>{sessionLabel}</span>}
          {review.subagent && <span>Subagent · {review.subagent}</span>}
          <span className="status-badge" data-status={displayedStatus} role="status">
            {displayedLabel}{queuedDecision ? ' · Saving…' : ''}
          </span>
          {isPullRequest && <span>Local review</span>}
          {review.localChange && <span>Compared with <code>{review.localChange.base}</code> at <code>{review.localChange.mergeBase.slice(0, 12)}</code></span>}
          {pullRequestURL && <a className="review-github-link" href={pullRequestURL} target="_blank" rel="noreferrer">View pull request</a>}
          {review.deliveryStatus && <span className="delivery" role="status">Feedback {review.deliveryStatus.replaceAll('_', ' ')}</span>}
          {(file || review.kind === 'markdown') && <button className="text-button" type="button" aria-pressed={wrapLines}
            onClick={() => onWrapLinesChange(!wrapLines)}>Wrap lines</button>}
        </div>
        <h2 ref={title} tabIndex={-1}>{props.prTitle ?? (review.title || 'Untitled review')}</h2>
        {review.reason && review.reason !== advisoryFailure && <p className="review-reason" role={pending && review.detached ? 'status' : undefined}>{review.reason}</p>}
        {isPullRequest && <PRReviewActions {...props} disabled={busy !== null} />}
      </header>

      <div className={desktop && showFileNavigator ? 'review-layout has-file-tree' : 'review-layout'} data-source-open={snapshot ? '' : undefined}>
        {showFileNavigator && <div className="review-file-navigator">
          {desktop ? showFileTree && <ReviewFileTree tree={tree} count={files.length} selectedPath={file.path} onSelect={next => selectFile(next, true)} />
          : showFileTree && !snapshot && <div className="file-picker review-file-picker">
            <label htmlFor="review-file">Files changed <span>{files.length}</span></label>
            <select id="review-file" value={file.path} onChange={event => selectFile(event.target.value, false)}>
              {files.map(candidate => <option key={candidate.path}>{candidate.path}</option>)}
            </select>
          </div>}
          <FileOutline id={review.id} revision={review.revision} path={file.path} side={file.after === null ? 'old' : 'new'}
            visible={!snapshot && navigationPaths.has(file.path)} selection={selection} onJump={jump} />
        </div>}
        <div className="review-source" ref={source}>
          <ReviewSourceTabs tabs={sourceTabs} selected={activeSource} onSelect={viewSource} onPin={pinSource} onClose={closeSource} />
          {sourceTabs.length > 0 && <div id="review-snapshot-view" role="tabpanel" hidden={!snapshot}
            aria-labelledby={snapshot ? sourceTabID(activeSource) : undefined}>
            {snapshot && <SnapshotSource key={sourceTabKey(snapshot)} review={review} location={snapshot} onInspect={inspect} wrapLines={wrapLines} />}
          </div>}
          <div className="review-changes" id="review-changes-view" hidden={Boolean(snapshot)}
            role={sourceTabs.length ? 'tabpanel' : undefined} aria-labelledby={sourceTabs.length ? sourceTabID(null) : undefined}>
            {advisoryFailure && <p className="notice review-advisory" role="status">{advisoryFailure}</p>}
            {review.navigationLimited && <p className="review-file-detail" role="status">Code navigation may be incomplete. Some supporting source was skipped when preparing this snapshot.</p>}
            <LintFindings findings={findings.unlocated} />
            {pullRequest && !file && <section className="diff-frame review-file-section" aria-label="Changed file">
              <h3 className="file-label"><code>{pullRequest.path}</code></h3>
              <p className="diff-empty">{pullRequest.limitation || 'The diff is unavailable for this file.'}</p>
            </section>}
            {review.kind === 'markdown'
            ? <MarkdownReview text={review.markdown ?? ''} wrapLines={wrapLines} annotations={annotations.filter(comment => comment.line !== undefined)}
              findings={findings.byFile.get(markdownPath)} notes={noteActions} destination={destination}
              selected={fileSelections(markdownPath, selection, drag.preview).selected} />
            : file && (desktop ? files : [file]).map(candidate => (
              <ReviewFileSection key={candidate.path} file={candidate} wrapLines={wrapLines}
                previousPath={pullRequest?.previousPath}
                active={candidate.path === file.path || candidate.path === destination?.path}
                comments={annotations.filter(comment => comment.path === candidate.path)}
                findings={findings.byFile.get(candidate.path)}
                detail={review.localChange?.notes?.[candidate.path]}
                notes={noteActions} onInspect={navigationPaths.has(candidate.path) ? inspect : undefined}
                {...fileSelections(candidate.path, selection, drag.preview)} destination={destination} />
            ))}
          </div>
        </div>

        <aside className="review-side">
          {inspector && <CodeNavigation key={JSON.stringify([inspector.location, inspector.symbol.name])}
            id={review.id} revision={review.revision} initial={inspector.location} symbol={inspector.symbol}
            onJump={jump} onClose={() => setInspector(null)} />}
          <section className="review-notes" aria-label="Review notes" ref={notes} tabIndex={-1}>
          <div className="panel-bar">
            <h3>Review notes</h3>
            {canComment && <button type="button" className="quiet-button" onClick={() => commentOn(null)}>Add note</button>}
          </div>
          <div className="review-notes-body" role="region" aria-label="Notes and drafts" tabIndex={0}>
            {historical && <p className="review-hint" role="status">Feedback is closed for this historical review.</p>}
            {discussionNotice && <p className="review-hint" role="status">{discussionNotice}</p>}
            <PostedNotes annotations={annotations.filter(note => !note.line)} sessionAgent={sessionAgent} />
            {draft.comments.filter(note => commentLocation(note) === null && note.id !== editor?.id)
              .map(note => <DraftNote key={note.id} draft={note} notes={noteActions} />)}
            {inlineDrafts.length > 0 && <ul className="draft-list">
              {inlineDrafts.map(note => <li key={note.id}>
                <button type="button" className="text-button" onClick={() => {
                  const target = commentLocation(note)
                  if (target) revealComment(target, note.endLine)
                }}>{anchorText(note)}</button>
              </li>)}
            </ul>}
            {canComment && editor && (editor.target
              ? <button className="text-button" type="button" onClick={() => { if (editor.target) revealComment(editor.target, editor.endLine) }}>Return to open comment</button>
              : form())}
            {isPullRequest && !canComment && editor?.body && <AnnotationCard draft select={revealComment} note={{
              author: 'human', body: editor.body, path: editor.target?.path, side: editor.target?.side,
              line: editor.target?.line, endLine: editor.endLine,
            }} />}
            {canComment && !editor && draft.comments.length === 0 && annotations.length === 0
              && <p className="review-hint">Select a line number to leave an inline note.</p>}
          </div>
          {error && <p className="notice" role="alert">{error}</p>}
          {canComment && <div className="review-actions" aria-label="Submit review">
            {pending
              ? <>
                <button className="button" type="button" onClick={() => void submit('approve')} disabled={busy !== null || editing}>{busy === 'approve' ? (isPullRequest ? 'Saving…' : 'Approving…') : approveLabel}</button>
                <button className="button button-outline" type="button" onClick={() => void submit('request_changes')} disabled={busy !== null || editing}>{busy === 'request_changes' ? 'Sending…' : 'Request changes'}</button>
                {(!isPullRequest || canSendFeedback) && <button className="button button-outline" type="button" onClick={() => void submit('ask_agent')} disabled={busy !== null || editing || draft.comments.length === 0}>{busy === 'ask_agent' ? 'Sending…' : 'Send to agent'}</button>}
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
