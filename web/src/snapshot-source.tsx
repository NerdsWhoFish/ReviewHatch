import { useEffect, useMemo, useRef, useState } from 'react'
import type { Location, Review, ReviewSource } from './review-api'
import { errorMessage, request, reviewURL } from './review-api'
import { CodeSymbols } from './code-symbols'
import { ReviewScrollbar } from './review-scrollbar'
import { SyntaxLimitNotice, useSyntax } from './syntax'
import { CodeGroup, documentLines, linesPerPage } from './review-lines'
import type { InspectCode } from './review-lines'

export function SnapshotSource({ review, location, onInspect, wrapLines }: {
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
  const shown = lines.slice(start, start + linesPerPage)
  return (
    <section className="diff-frame" aria-label="Snapshot source"
      style={{ '--gutter-digits': String(lines.length || line).length } as React.CSSProperties}>
      <div className="file-label snapshot-file-heading" ref={heading} tabIndex={-1}>
        <code>{path}</code><span className="source-label">{side === 'old' ? 'Before' : 'After'} snapshot</span>
      </div>
      {error && <p className="notice" role="alert">{error}</p>}
      <SyntaxLimitNotice limits={[syntax?.limit]} />
      {!error && content === undefined && <p className="diff-empty" role="status">Loading source…</p>}
      {content !== undefined && <CodeGroup className="diff-content" groupRef={visible} comments={false} commenting={false}
        label={`${path} lines ${start + 1} to ${start + shown.length}`}>
        {page > 0 && <button className="hunk-gap" type="button" onClick={() => setView({ location, page: page - 1 })}>
          Show preceding lines
        </button>}
        {shown.map((body, index) => {
          const number = start + index + 1
          return (
            <div key={number} className="markdown-line source-line" ref={number === line ? selection : null} data-roving-row=""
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
      </CodeGroup>}
      <ReviewScrollbar content={visible} label={`Scroll ${path} horizontally`} enabled={!wrapLines && content !== undefined} />
    </section>
  )
}
