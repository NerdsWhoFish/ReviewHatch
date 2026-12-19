import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { Annotation, Comment, Decision, Location, PRGroup, Review } from './review-api'
import { checkStageTitle, errorMessage, githubSourceURL, post, reviewURL, statusTitle } from './review-api'
import { fileSelections, lineCount } from './diff'
import type { LineSelection } from './diff'
import { CodeNavigation } from './code-navigation'
import { FileOutline } from './file-outline'
import { LineCodeActions } from './line-code-actions'
import type { SymbolAnchor } from './code-symbols'
import { ReviewFileTree } from './review-file-tree'
import { buildReviewFileTree, reviewFilesInTreeOrder } from './review-file-order'
import { openSourceTab, ReviewSourceTabs, sourceTabID, sourceTabKey } from './review-source-tabs'
import type { SourceTab } from './review-source-tabs'
import { chooseCommentRange, commentDisplayLocation, validCommentRange } from './review-comment-range'
import { groupFindings } from './review-findings'
import { LintFindings } from './review-lint'
import { ActiveCommentEditor, ActiveEditorContext, anchorText, AnnotationCard, commentLocation, DraftNote, PostedNotes, sameCommentStart } from './review-inline-notes'
import type { ActiveEditor, Draft, Editor, EditorAnchor } from './review-inline-notes'
import { useCommentDrag } from './use-comment-drag'
import { useLatestCallback } from './use-latest-callback'
import { draftStorageKey, useReviewDraft } from './review-draft'
import { fileHeadingID, useCurrentFile, useDesktopFiles } from './use-current-file'
import type { FileJump } from './use-current-file'
import { documentLines, markdownPath } from './review-lines'
import type { ReviewNotes } from './review-lines'
import { ReviewFileSection } from './file-review'
import { MarkdownReview } from './markdown-review'
import { SnapshotSource } from './snapshot-source'
import { GitHubDiscussion, githubDiscussionNotice, PRReviewActions } from './github-discussion'
import { DecisionBar } from './review-decision-bar'
import { AgentReviewResults } from './agent-reviews'
import './review-commenting.css'

const noAnnotations: Annotation[] = []

export type ReviewPanelProps = {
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

function useEditorAnchor(editor: Editor | null): EditorAnchor | null {
  const open = editor !== null
  const target = editor?.target ?? null
  const endLine = editor?.endLine
  const id = editor?.id
  const pivot = editor?.pivot
  const pickingEnd = editor?.pickingEnd
  return useMemo(() => open ? { target, endLine, id, pivot, pickingEnd } : null, [open, target, endLine, id, pivot, pickingEnd])
}

function FileReviewPanel(props: ReviewPanelProps) {
  const { review, sessionLabel, sessionAgent, backTo, onRefresh, onComplete, wrapLines, onWrapLinesChange } = props
  const [draft, setDraft, forgetDraft, markDraftSaved] = useReviewDraft(draftStorageKey(review.id, review.revision), review.humanDrafts)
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
  const annotations = review.annotations ?? noAnnotations
  const annotationsByPath = useMemo(() => {
    const byPath = new Map<string, Annotation[]>()
    for (const note of annotations) {
      if (note.path) byPath.set(note.path, [...byPath.get(note.path) ?? [], note])
    }
    return byPath
  }, [annotations])
  const lineAnnotations = useMemo(() => annotations.filter(note => note.line !== undefined), [annotations])
  const [path, setPath] = useState<string | undefined>(() => draft.editor?.target?.path ?? files[0]?.path)
  const desktop = useDesktopFiles()
  const [fileJump, setFileJump] = useState<FileJump | null>(null)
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
  const [draftError, setDraftError] = useState('')
  const [savingNote, setSavingNote] = useState(false)
  const noteWrite = useRef(false)
  const notesPanel = useRef<HTMLElement>(null)
  const editorField = useRef<HTMLTextAreaElement>(null)
  const title = useRef<HTMLHeadingElement>(null)
  const source = useRef<HTMLDivElement>(null)
  const changesScroll = useRef<number | null>(null)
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
  const waitingForReviewers = pending && (review.checkStage === 'reviewers' || review.agentReviewPending === true)
  const approveLabel = isPullRequest ? 'Mark reviewed'
    : review.kind === 'local-change' ? 'Approve change'
    : review.detached ? 'Send approval' : draft.comments.length ? 'Approve with notes' : 'Approve'
  const canSendFeedback = isPullRequest ? pullRequest?.feedbackAllowed === true
    : ['open', 'released', 'applied', 'apply_failed', 'approved', 'denied'].includes(review.status)
  const historical = isPullRequest && ['approved', 'denied'].includes(review.status) && !canSendFeedback
  const advisoryFailure = review.localChange?.toolError ?? pullRequest?.toolError
    ?? (isPullRequest && review.check === 'failed' ? review.reason : undefined)
  const applicationFiles = review.application?.files ?? []
  const partialWriteFailure = review.status === 'released' && review.application?.failed === true
  const showApplicationFiles = applicationFiles.length > 0
    && (review.status === 'apply_failed' || applicationFiles.some(file => !file.applied))
  const discussionNotice = githubDiscussionNotice(pullRequest?.discussionStatus)
  const canComment = pending || canSendFeedback
  const canSubmit = canComment && !(pending && review.kind === 'edit' && review.mode === 'non-blocking')
  const hasDenialFeedback = review.kind === 'edit'
    && review.agentReviews?.some(result => result.status === 'denied' && Boolean(result.reason?.trim())) === true
  const locked = busy !== null || savingNote
  const queuedDecision = busy === 'approve' || busy === 'request_changes'
  const displayedStatus = busy === 'approve' ? 'approved' : busy === 'request_changes' ? 'denied' : review.status
  const displayedLabel = busy === 'approve' ? (isPullRequest ? 'Marked reviewed' : 'Approved')
    : busy === 'request_changes' ? 'Changes requested'
    : checkStageTitle(review.checkStage) ?? (waitingForReviewers ? 'Agent review in progress'
    : review.handoff === 'unconfirmed' ? 'Application unconfirmed' : statusTitle(displayedStatus, undefined, review.kind))
  const { preview, handlers: drag } = useCommentDrag(lastLine, finishCommentDrag)
  const releaseFileJump = useCurrentFile({ contents: source, desktop, paused: Boolean(snapshot), jump: fileJump, onCurrent: setPath })

  useEffect(() => { (editorField.current ?? title.current)?.focus({ preventScroll: true }) }, [])

  useLayoutEffect(() => {
    if (activeSource !== null || changesScroll.current === null) return
    const viewport = source.current?.closest('.review-area')
    if (viewport) viewport.scrollTop = changesScroll.current
    changesScroll.current = null
  }, [activeSource])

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
    if (locked) return
    if (editor?.body.trim()) {
      if (editor.target) revealComment(editor.target, editor.endLine)
      else editorField.current?.focus()
      return
    }
    setNoteError('')
    setDraft(previous => ({ ...previous, editor: next }))
    if (next.target) revealComment(next.target, next.endLine)
    else notesPanel.current?.scrollIntoView({ block: 'nearest' })
  }

  function commentOn(target: Location | null, extend = false) {
    if (!canComment || locked) return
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
      releaseFileJump()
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
      notesPanel.current?.querySelector<HTMLButtonElement>('.panel-bar button')?.focus({ preventScroll: true })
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
    releaseFileJump()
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

  async function persistDraftNote(id: string, comment: Comment | null) {
    if (review.kind !== 'edit') return true
    if (noteWrite.current) return false
    noteWrite.current = true
    setSavingNote(true)
    setDraftError('')
    try {
      await post(reviewURL(review.id) + '/draft-note', { revision: review.revision, id, comment })
      markDraftSaved(id)
      return true
    } catch (cause) {
      setDraftError(errorMessage(cause))
      return false
    } finally {
      noteWrite.current = false
      setSavingNote(false)
    }
  }

  async function saveEditor(event: React.SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (locked || !editor?.body.trim()) return
    const target = editor.target
    if (target && !validCommentRange(target.line, editor.endLine, lastLine(target))) {
      setNoteError('Choose an end line on the same side of this file.')
      return
    }
    // LAN access can use HTTP, where randomUUID is unavailable.
    const id = editor.id ?? (crypto.randomUUID?.() ?? Array.from(crypto.getRandomValues(new Uint8Array(16)),
      value => value.toString(16).padStart(2, '0')).join(''))
    const comment: Comment = {
      body: editor.body.trim(),
      ...(target ? {
        path: target.path, side: target.side, line: target.line,
        endLine: editor.endLine === target.line ? undefined : editor.endLine,
      } : {}),
    }
    if (review.kind === 'edit' && !editor.id) updateEditor({ id })
    if (!await persistDraftNote(id, comment)) return
    const next = { id, ...comment }
    focusNoteControl(target)
    if (target) setSelection({ ...target, endLine: editor.endLine })
    setDraft(previous => ({
      editor: null,
      comments: previous.comments.some(note => note.id === id)
        ? previous.comments.map(note => note.id === id ? next : note) : [...previous.comments, next],
    }))
  }

  function editComment(comment: Draft) {
    const target = commentLocation(comment)
    edit({ target, body: comment.body, id: comment.id, endLine: comment.endLine, pivot: target?.line })
  }

  async function removeComment(id: string) {
    if (locked || !await persistDraftNote(id, null)) return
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

  function switchSide(target: Location) {
    updateEditor({ target, pivot: target.line, pickingEnd: false })
    revealComment(target)
  }

  async function submit(action: Decision) {
    if (!canSubmit || busy || editing || waitingForReviewers || noteWrite.current) return
    const submitted = draft.comments
    if (action !== 'approve' && submitted.length === 0 && !(action === 'request_changes' && hasDenialFeedback)) return
    setError('')
    setBusy(action)
    try {
      await post(reviewURL(review.id) + '/decision', {
        revision: review.revision,
        action,
        comments: submitted.map(({ path, side, line, endLine, body }) => ({ path, side, line, endLine, body })),
      })
      if (action !== 'ask_agent') forgetDraft()
      setDraft(previous => ({ ...previous, comments: previous.comments.filter(note => !submitted.includes(note)) }))
      onRefresh()
      if (action !== 'ask_agent') onComplete(action)
    } catch (cause) {
      setError(errorMessage(cause))
      onRefresh()
    } finally {
      setBusy(null)
    }
  }

  const add = useLatestCallback(commentOn)
  const select = useLatestCallback(revealComment)
  const editDraft = useLatestCallback(editComment)
  const remove = useLatestCallback(removeComment)
  const inspectCode = useLatestCallback(inspect)
  const changeEditor = useLatestCallback(updateEditor)
  const alternateEditor = useLatestCallback(switchSide)
  const submitEditor = useLatestCallback(saveEditor)
  const cancelEditor = useLatestCallback(closeEditor)
  const editorAnchor = useEditorAnchor(editor)
  const notes = useMemo<ReviewNotes>(() => ({
    drafts: draft.comments, editor: editorAnchor, canComment, locked, sessionAgent, add, select, edit: editDraft, remove, drag,
  }), [draft.comments, editorAnchor, canComment, locked, sessionAgent, add, select, editDraft, remove, drag])
  const activeEditor = useMemo<ActiveEditor | null>(() => canComment && editor ? {
    editor, field: editorField, notice: noteError || draftError, saving: savingNote, onChange: changeEditor, onAlternate: alternateEditor,
    onSubmit: submitEditor, onCancel: cancelEditor,
  } : null, [canComment, editor, noteError, draftError, savingNote, changeEditor, alternateEditor, submitEditor, cancelEditor])
  const inlineDrafts = draft.comments.filter(note => commentLocation(note) !== null)
  const markdownSelection = fileSelections(markdownPath, selection, preview).selected
  return (
    <ActiveEditorContext value={activeEditor}>
    <article className="review" aria-label="Selected review" data-nowrap={!wrapLines || undefined}
      style={{ '--gutter-digits': gutterDigits } as React.CSSProperties}>
      <LineCodeActions container={source} id={review.id} revision={review.revision} inspect={inspectCode} />
      <header className="review-header">
        <div className="review-links">
          <a className="back-link" href={backTo}>← Inbox</a>
          {canComment && <button className="text-button notes-link" type="button" onClick={() => notesPanel.current?.focus()}>Review notes ↓</button>}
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
        {partialWriteFailure && <p className="notice" role="status">A write in this batch failed. The remaining writes are unconfirmed.</p>}
        {review.handoff === 'unconfirmed' && !partialWriteFailure
          && <p className="review-reason">The hook did not confirm whether this edit was applied.</p>}
        {review.application?.inputChanged && <p className="notice" role="status">The edit input changed after review.</p>}
        {showApplicationFiles && (
          <ul className="review-reason">
            {applicationFiles.map(file => (
              <li key={file.path}><code>{file.path}</code> · {file.applied ? 'Matches the reviewed change' : 'Does not match the reviewed change'}</li>
            ))}
          </ul>
        )}
        {isPullRequest && <PRReviewActions {...props} disabled={busy !== null} />}
        {review.agentReviews?.length ? <AgentReviewResults reviewID={review.id}
          assignments={review.agentReviews} onRefresh={onRefresh} /> : null}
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
            {snapshot && <SnapshotSource key={sourceTabKey(snapshot)} review={review} location={snapshot} onInspect={inspectCode} wrapLines={wrapLines} />}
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
            ? <MarkdownReview text={review.markdown ?? ''} wrapLines={wrapLines} annotations={lineAnnotations}
              findings={findings.byFile.get(markdownPath)} notes={notes} destination={destination}
              selected={markdownSelection} />
            : file && (desktop ? files : [file]).map(candidate => (
              <ReviewFileSection key={candidate.path} file={candidate} wrapLines={wrapLines}
                previousPath={pullRequest?.previousPath}
                active={candidate.path === file.path || candidate.path === destination?.path}
                comments={annotationsByPath.get(candidate.path) ?? noAnnotations}
                findings={findings.byFile.get(candidate.path)}
                detail={review.localChange?.notes?.[candidate.path]}
                notes={notes} onInspect={navigationPaths.has(candidate.path) ? inspectCode : undefined}
                {...fileSelections(candidate.path, selection, preview)} destination={destination} />
            ))}
          </div>
        </div>

        <aside className="review-side">
          {inspector && <CodeNavigation key={JSON.stringify([inspector.location, inspector.symbol.name])}
            id={review.id} revision={review.revision} initial={inspector.location} symbol={inspector.symbol}
            onJump={jump} onClose={() => setInspector(null)} />}
          <section className="review-notes" aria-label="Review notes" ref={notesPanel} tabIndex={-1}>
          <div className="panel-bar">
            <h3>Review notes</h3>
            {canComment && <button type="button" className="quiet-button" disabled={locked} onClick={() => commentOn(null)}>Add note</button>}
          </div>
          <div className="review-notes-body" role="region" aria-label="Notes and drafts" tabIndex={0}>
            {historical && <p className="review-hint" role="status">Feedback is closed for this historical review.</p>}
            {discussionNotice && <p className="review-hint" role="status">{discussionNotice}</p>}
            <PostedNotes annotations={annotations.filter(note => !note.line)} sessionAgent={sessionAgent} />
            {draft.comments.filter(note => commentLocation(note) === null && note.id !== editor?.id)
              .map(note => <DraftNote key={note.id} draft={note} notes={notes} />)}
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
              : <ActiveCommentEditor />)}
            {isPullRequest && !canComment && editor?.body && <AnnotationCard draft select={revealComment} note={{
              author: 'human', body: editor.body, path: editor.target?.path, side: editor.target?.side,
              line: editor.target?.line, endLine: editor.endLine,
            }} />}
            {canComment && !editor && draft.comments.length === 0 && annotations.length === 0
              && <p className="review-hint">Select a line number to leave an inline note.</p>}
          </div>
          {error && <p className="notice" role="alert">{error}</p>}
          {draftError && !editor && <p className="notice" role="alert">{draftError}</p>}
          {canSubmit && <DecisionBar pending={pending} pullRequest={isPullRequest} canAskAgent={!isPullRequest || canSendFeedback}
            approveLabel={approveLabel} busy={busy} editing={editing} notes={draft.comments.length}
            hasDenialFeedback={hasDenialFeedback} waitingForReviewers={waitingForReviewers} savingNote={savingNote}
            onSubmit={action => void submit(action)} />}
          </section>
        </aside>
      </div>
    </article>
    </ActiveEditorContext>
  )
}
