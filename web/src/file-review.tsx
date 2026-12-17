import { memo, useEffect, useMemo, useRef, useState } from 'react'
import type { Annotation, FileDiff, Finding, Location, Side } from './review-api'
import { hunksForDiff, omittedRange, reviewDiff, selectedRow } from './diff'
import type { Hunk, Line, LineRange, LineSelection } from './diff'
import { CodeSymbols } from './code-symbols'
import { ReviewScrollbar } from './review-scrollbar'
import type { FileFindings } from './review-findings'
import { LintFindings } from './review-lint'
import { commentLocation, InlineNotes } from './review-inline-notes'
import { SyntaxLimitNotice, useSyntax } from './syntax'
import type { SyntaxLines, SyntaxToken } from './syntax-language'
import { CodeGroup, LineNumber, linesPerPage, outlinePart } from './review-lines'
import type { InspectCode, ReviewNotes } from './review-lines'
import { focusRow } from './roving-focus'
import { fileHeadingID } from './use-current-file'

const LineRow = memo(function LineRow({ line, path, comments, findings, notes, onInspect, highlighted, ranged, outline, tokens }: {
  line: Line
  path: string
  comments: readonly Annotation[]
  findings?: readonly Finding[]
  notes: ReviewNotes
  onInspect?: InspectCode
  highlighted: boolean
  ranged: boolean
  outline: ReturnType<typeof outlinePart>
  tokens?: readonly SyntaxToken[]
}) {
  const side: Side = line.new === undefined ? 'old' : 'new'
  const number = line.new ?? line.old
  const target = { path, side, line: number ?? 1, column: 1 }
  const before = line.old === undefined ? undefined : { path, side: 'old' as const, line: line.old, column: 1 }
  const after = line.new === undefined ? undefined : { path, side: 'new' as const, line: line.new, column: 1 }

  return (
    <div data-comment-row="" data-roving-row="" data-comment-outline={outline} tabIndex={highlighted ? -1 : undefined}
      data-line-old={line.old} data-line-new={line.new}>
      <div className="diff-line" data-kind={line.kind} data-selected={highlighted || undefined}
        data-code-path={onInspect ? path : undefined} data-code-side={side} data-code-line={onInspect ? number : undefined}
        data-comment-range={(highlighted && ranged) || undefined}>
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
})

function lineLabel(line: Line | undefined) {
  return line?.new ?? line?.old ?? 0
}

const LineHunk = memo(function LineHunk({ hunk, path, comments, findings, notes, onInspect, selected, destination, syntax }: {
  hunk: Hunk
  path: string
  comments: readonly Annotation[]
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
  const ranged = selected?.endLine !== undefined
  let first = -1
  let last = -1
  if (ranged) {
    visible.forEach((line, index) => {
      if (!selectedRow(selected, line.old, line.new)) return
      if (first < 0) first = index
      last = index
    })
  }
  return (
    <CodeGroup label={`${path} lines ${lineLabel(visible[0])} to ${lineLabel(visible.at(-1))}`} commenting={notes.canComment}>
      {page > 0 && <button className="hunk-gap" type="button" onClick={() => setView({ destination, page: page - 1 })}>Show preceding lines</button>}
      {visible.map((line, index) => (
        <LineRow key={hunk.key + start + index} line={line} path={path} comments={comments}
          highlighted={selectedRow(selected, line.old, line.new)} ranged={ranged}
          notes={notes} onInspect={onInspect} outline={outlinePart(index, first, last)}
          findings={line.new === undefined ? undefined : findings?.get(line.new)}
          tokens={line.new === undefined ? syntax.old?.[(line.old ?? 1) - 1] : syntax.new?.[line.new - 1]} />
      ))}
      {page < lastPage && <button className="hunk-gap" type="button" onClick={() => setView({ destination, page: page + 1 })}>Show following lines</button>}
    </CodeGroup>
  )
})

export interface FileReviewProps {
  detail?: string
  file: FileDiff
  wrapLines: boolean
  previousPath?: string
  comments: readonly Annotation[]
  findings?: FileFindings
  notes: ReviewNotes
  onInspect?: InspectCode
  selected: LineSelection | null
  layoutSelection: LineSelection | null
  destination: Location | null
}

const FileReview = memo(function FileReview({ file, wrapLines, previousPath, comments, findings, notes, onInspect, selected, layoutSelection, destination }: FileReviewProps) {
  const [expanded, setExpanded] = useState<readonly LineRange[]>([])
  const revealed = useRef<number | undefined>(undefined)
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
  const hunks = hunksForDiff(lines, anchors, layoutSelection, expanded)
  const syntax = useMemo(() => ({ old: oldSyntax?.lines, new: newSyntax?.lines }), [oldSyntax?.lines, newSyntax?.lines])
  const visible = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (destination?.path !== file.path) return
    const line = visible.current?.querySelector<HTMLElement>(`[data-line-${destination.side}="${destination.line}"]`)
    const focus = line?.querySelector<HTMLTextAreaElement>('#review-note') ?? line
    focus?.focus({ preventScroll: true })
    line?.scrollIntoView({ block: 'center' })
  }, [file.path, destination])

  useEffect(() => {
    const line = revealed.current
    revealed.current = undefined
    if (line !== undefined) focusRow(visible.current?.querySelector<HTMLElement>(`[data-line-old="${line}"]`))
  }, [expanded])

  function reveal(hunk: Hunk) {
    const range = omittedRange(hunk)
    if (!range) return
    revealed.current = range.start
    setExpanded(previous => [...previous, range])
  }

  return <>
    <div className="diff-content" ref={visible}>
      <SyntaxLimitNotice limits={[oldSyntax?.limit, newSyntax?.limit]} />
      {lineLimited && <p className="review-file-detail" role="status">Showing whole-file changes because the line diff reached its limit.</p>}
      {!lineLimited && inlineLimited && <p className="review-file-detail" role="status">Some inline change highlights were skipped because the diff reached its limit.</p>}
      {hunks.length === 0 && <p className="diff-empty">{file.after === null ? 'Empty file removed.' : 'Empty file.'}</p>}
      {hunks.map(hunk => (
        hunk.omitted
          ? <button className="hunk-gap" type="button" key={hunk.key} onClick={() => reveal(hunk)}>
            Show {hunk.lines.length} unchanged {hunk.lines.length === 1 ? 'line' : 'lines'}
          </button>
          : <LineHunk key={hunk.key} hunk={hunk} path={file.path} comments={comments} selected={selected}
            findings={findings?.byLine} notes={notes} onInspect={onInspect} destination={destination}
            syntax={syntax} />
      ))}
    </div>
    <ReviewScrollbar content={visible} label={`Scroll ${file.path} horizontally`} enabled={!wrapLines} />
  </>
})

export const ReviewFileSection = memo(function ReviewFileSection({ active, ...props }: FileReviewProps & { active: boolean }) {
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
})
