import { memo, useEffect, useMemo, useRef, useState } from 'react'
import type { Annotation, Location } from './review-api'
import { selectedRow } from './diff'
import type { LineSelection } from './diff'
import { ReviewScrollbar } from './review-scrollbar'
import type { FileFindings } from './review-findings'
import { LintFindings } from './review-lint'
import { InlineNotes } from './review-inline-notes'
import { SyntaxLimitNotice, SyntaxText, useSyntax } from './syntax'
import { CodeGroup, documentLines, LineNumber, linesPerPage, markdownPath, outlinePart } from './review-lines'
import type { ReviewNotes } from './review-lines'

export const MarkdownReview = memo(function MarkdownReview({ text, wrapLines, annotations, findings, notes, destination, selected }: {
  text: string
  wrapLines: boolean
  annotations: readonly Annotation[]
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
  const shown = lines.slice(start, start + linesPerPage)
  return (
    <div className="diff-frame">
      <div className="file-label">Markdown attachment</div>
      <SyntaxLimitNotice limits={[syntax?.limit]} />
      <LintFindings findings={findings?.unlocated} />
      <CodeGroup className="markdown-lines" groupRef={visible} commenting={notes.canComment}
        label={`Document lines ${start + 1} to ${start + shown.length}`}>
        {page > 0 && <button className="hunk-gap" type="button" onClick={() => setView({ page: page - 1, destination })}>Show preceding lines</button>}
        {shown.map((body, index) => {
          const line = start + index + 1
          const target: Location = { path: markdownPath, side: 'new', line, column: 1 }
          const highlighted = selectedRow(selected, undefined, line)
          return (
            <div key={line} data-comment-row="" data-roving-row="" data-comment-outline={outlinePart(line, first, last)}
              data-line-new={line} tabIndex={-1}>
              <div className="markdown-line" data-selected={highlighted || undefined}
                data-comment-range={(highlighted && selected?.endLine !== undefined) || undefined}>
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
      </CodeGroup>
      <ReviewScrollbar content={visible} label="Scroll attachment horizontally" enabled={!wrapLines} />
    </div>
  )
})
