import { captureRequestError } from './telemetry'
import type { ThemeSettings } from './appearance'

export type Side = 'old' | 'new'
export type Mode = 'blocking' | 'non-blocking'
export type Decision = 'approve' | 'request_changes' | 'feedback' | 'ask_agent'

const checkStages = {
  queued: 'Queued',
  lint: 'Linting',
  lsp: 'Checking language servers',
  reviewers: 'AI review',
} as const

export type CheckStage = keyof typeof checkStages

export function checkStageTitle(stage?: CheckStage) {
  return stage ? checkStages[stage] : undefined
}

export interface SessionTask {
  step: string
  status: 'pending' | 'inProgress' | 'completed'
}

export interface EditQueue {
  id: string
  status: 'holding' | 'resuming'
  edits: number
  files: number
  expiresAt: string
}

export interface AgentReviewer {
  name: string
  description?: string
  harness: string
  model?: string
  effort?: string
  enabled: boolean
}

export interface AgentReview {
  id: string
  name: string
  status: 'queued' | 'running' | 'approved' | 'denied' | 'skipped'
  reason?: string
  turns?: number
}

export interface Session {
  id: string
  agent: string
  name: string
  description?: string
  mode: Mode
  hidden?: boolean
  capabilities?: string[]
  tasks?: SessionTask[]
  agentReviewers?: AgentReviewer[]
  editQueue?: EditQueue
}

const statuses = {
  linting: 'Linting',
  pending: 'Needs review',
  approved: 'Approval recorded',
  released: 'Released',
  applied: 'Applied',
  resolved: 'Resolved',
  denied: 'Denied',
  stale: 'Stale',
  cancelled: 'Cancelled',
  dismissed: 'Dismissed',
  check_failed: 'Check failed',
  open: 'Open',
  apply_failed: 'Apply failed',
} as const

export type Status = keyof typeof statuses

export interface Item {
  id: string
  sessionId: string
  workingDirectory?: string
  revision: string
  title: string
  subagent?: string
  kind: 'edit' | 'markdown' | 'question' | 'github-pr' | 'local-change'
  status: Status
  mode?: Mode
  checkStage?: CheckStage
  detached?: boolean
  check?: 'rejected' | 'failed'
  reason?: string
  deliveryStatus?: string
  handoff?: 'unconfirmed'
  updatedAt: string
  prGroup?: PRGroup
  agentReviews?: AgentReview[]
  agentReviewPending?: boolean
}

export interface PRGroup {
  pending: number
  files: { id: string; path: string; status: Status }[]
  discussionId?: string
}

export interface InboxData {
  sessions: Session[]
  sessionAliases?: Record<string, string>
  reviews: Item[]
  recentActivityLimit: number
  reviewSound?: boolean
  wrapLines?: boolean
  theme?: ThemeSettings
}

export interface FileDiff {
  path: string
  before: string | null
  after: string | null
}

export interface Comment {
  path?: string
  side?: Side
  line?: number
  endLine?: number
  body: string
}

export interface Annotation extends Comment {
  id: string
  author: 'agent' | 'human' | 'github'
  username?: string
  sourceUrl?: string
  threadId?: string
  originalLocation?: string
}

export interface Finding {
  linter: string
  path?: string
  line?: number
  column?: number
  rule?: string
  severity?: string
  message: string
  blocking?: boolean
}

export interface Review extends Item {
  files: FileDiff[]
  application?: {
    files?: { path: string; applied: boolean }[]
    inputChanged?: boolean
    failed?: boolean
  }
  localChange?: {
    base: string
    mergeBase: string
    notes?: Record<string, string>
    toolError?: string
  }
  pullRequest?: {
    url: string
    head: string
    mergeBase: string
    path: string
    previousPath?: string
    limitation?: string
    discussionStatus?: 'loading' | 'ready' | 'stale' | 'unavailable'
    discussionOnly?: boolean
    feedbackAllowed?: boolean
    dismissalRevision?: string
    toolError?: string
  }
  navigationPaths?: string[]
  navigationLimited?: boolean
  wrapLines?: boolean
  markdown?: string
  questions?: AgentQuestion[]
  answerStatus?: 'awaiting_confirmation'
  questionReplies?: QuestionReply[]
  annotations: Annotation[]
  humanDrafts?: (Comment & { id: string })[]
  findings: Finding[]
}

export interface AgentQuestion {
  id: string
  header: string
  question: string
  options?: { label: string; description: string }[]
  isOther?: boolean
}

export interface QuestionReply {
  id: string
  header: string
  question: string
  answer: string
}

export interface ReviewSource {
  path: string
  content: string
  navigationAvailable?: boolean
}

export interface Location {
  path: string
  side: Side
  line: number
  column: number
}

export interface Navigation {
  actions?: string[]
  result?: unknown
}

export function statusTitle(status: Status, check?: Item['check'], kind?: Item['kind']): string {
  if (kind === 'github-pr') {
    if (status === 'approved') return 'Reviewed'
    if (status === 'denied') return 'Changes requested'
    if (status === 'stale') return 'Superseded'
  } else {
    if (check === 'rejected') return 'Lint rejected'
    if (check === 'failed') return 'Check failed'
  }
  return Object.hasOwn(statuses, status) ? statuses[status] : readableState(status)
}

// Newer brokers can send states this build does not know yet.
export function readableState(value: unknown): string {
  const words = typeof value === 'string' ? value.replace(/([a-z])([A-Z])/g, '$1 $2').replaceAll(/[_-]+/g, ' ').trim().toLowerCase() : ''
  return words ? words[0].toUpperCase() + words.slice(1) : 'Unknown'
}

export function githubSourceURL(value?: string): string | undefined {
  if (!value) return undefined
  try {
    const url = new URL(value)
    if (url.protocol === 'https:' && url.host === 'github.com' && !url.username && !url.password
      && /^\/[^/]+\/[^/]+\/pull\/\d+(?:\/files)?\/?$/.test(url.pathname)) return url.href
  } catch {
    return undefined
  }
}

export function reviewURL(id: string): string {
  return '/api/reviews/' + encodeURIComponent(id)
}

export async function request<T>(url: string, options?: RequestInit): Promise<T> {
  // The broker can wait 30 seconds for a slot before a five-minute request.
  const timeout = AbortSignal.timeout(url.endsWith('/navigate') ? 340_000 : 12_000)
  const signal = options?.signal ? AbortSignal.any([options.signal, timeout]) : timeout
  const response = await fetch(url, { ...options, signal }).catch((cause: unknown) => {
    if (!options?.signal?.aborted) captureRequestError(url, cause)
    throw cause
  })
  if (!response.ok) {
    if (response.status >= 500) captureRequestError(url, new Error('Browser API request failed'))
    const detail: unknown = await response.json().catch(() => undefined)
    const description = typeof detail === 'object' && detail !== null && 'error' in detail && typeof detail.error === 'string'
      ? detail.error
      : `Request failed (HTTP ${response.status}).`
    throw new Error(description)
  }
  if (response.status === 204) return undefined as T
  return await response.json().catch((cause: unknown) => {
    captureRequestError(url, cause)
    throw cause
  }) as T
}

export async function post<T>(url: string, data: unknown, signal?: AbortSignal): Promise<T> {
  return request<T>(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data), signal })
}

export function errorMessage(cause: unknown): string {
  if (cause instanceof Error && cause.name !== 'TypeError') return cause.message
  return 'Could not reach ReviewRabbit. Check your connection and try again.'
}
