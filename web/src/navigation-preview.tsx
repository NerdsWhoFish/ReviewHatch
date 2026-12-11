import { useEffect, useState } from 'react'
import type { ReviewSource, Side } from './review-api'
import { errorMessage, request, reviewURL } from './review-api'
import { editContext, editFiles, type PreviewEdit } from './navigation-result'

export interface SnapshotIdentity { id: string; revision: string; side: Side }

function FilePreview({ source, path, edits }: { source: SnapshotIdentity; path: string; edits: PreviewEdit[] }) {
  const [lines, setLines] = useState<string[]>()
  const [error, setError] = useState('')
  const url = reviewURL(source.id) + '/source?' + new URLSearchParams({ revision: source.revision, side: source.side, path })
  useEffect(() => {
    const abort = new AbortController()
    void request<ReviewSource>(url, { signal: abort.signal })
      .then(file => { if (!abort.signal.aborted) setLines(file.content.split(/\r?\n/)) })
      .catch(cause => { if (!abort.signal.aborted) setError(errorMessage(cause)) })
    return () => abort.abort()
  }, [url])
  return <div className="edit-preview">
    {error && <p role="alert">{error}</p>}
    {!lines && !error && <p role="status">Loading snapshot…</p>}
    {edits.map((edit, index) => {
      const context = lines && editContext(lines, edit)
      return <div key={index}>
        <small>Line {edit.start.line + 1}, column {edit.start.character + 1}</small>
        {context ? <><div className="preview-version">Before</div><pre aria-label="Original line">{context.before}</pre>
          <div className="preview-version">After</div><pre aria-label="Proposed line">{context.after}</pre></>
          : <pre aria-label="Replacement">{edit.text || 'Delete selected text'}</pre>}
      </div>
    })}
  </div>
}

export function WorkspacePreview({ value, source }: { value: unknown; source: SnapshotIdentity }) {
  const { files, operations } = editFiles(value)
  const [expanded, setExpanded] = useState<string | null | undefined>()
  const opened = expanded === undefined ? files.keys().next().value : expanded
  if (!files.size && !operations.length) return <p>No source edits to preview.</p>
  return <div className="workspace-preview">
    {operations.map((operation, i) => <p key={i}>{operation}</p>)}
    {Array.from(files, ([path, edits]) => <div key={path}>
      <button type="button" className="text-button" aria-expanded={opened === path}
        onClick={() => setExpanded(opened === path ? null : path)}>{path} · {edits.length} {edits.length === 1 ? 'edit' : 'edits'}</button>
      {opened === path && <FilePreview path={path} edits={edits} source={source} />}
    </div>)}
  </div>
}
