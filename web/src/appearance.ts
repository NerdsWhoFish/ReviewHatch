import type { Item } from './review-api'

const themeColors = {
  background: '--background',
  foreground: '--ink',
  muted: '--muted',
  surface: '--paper',
  header: '--chrome',
  sidebar: '--sidebar',
  raised: '--raised',
  accent: '--accent',
  accent_text: '--accent-ink',
  selection: '--selected',
  warning: '--warm',
  error: '--danger',
  success: '--success',
  comment: '--token-comment',
  keyword: '--token-keyword',
  string: '--token-string',
  number: '--token-number',
  function: '--token-function',
  type: '--token-type',
  property: '--token-property',
  operator: '--token-operator',
  punctuation: '--token-punctuation',
  tag: '--token-tag',
} as const

export interface ThemeSettings {
  base: 'dracula' | 'alucard' | 'reviewrabbit' | 'reviewhatch'
  colors?: Record<string, string>
}

export function applyTheme(root: HTMLElement, theme: ThemeSettings) {
  root.dataset.theme = theme.base
  for (const [key, property] of Object.entries(themeColors)) {
    const value = theme.colors?.[key]
    if (value && /^#[0-9a-f]{6}$/i.test(value)) root.style.setProperty(property, value)
    else root.style.removeProperty(property)
  }
}

export function watchPendingReviews() {
  let seen: Set<string> | undefined
  return (reviews: readonly Pick<Item, 'id' | 'status' | 'prGroup' | 'agentReviewPending'>[] | undefined) => {
    if (!reviews) return
    const waiting = reviews.flatMap(review => review.agentReviewPending ? [] : review.prGroup?.files ?? [review])
      .filter(review => review.status === 'pending')
    if (!seen) {
      seen = new Set(waiting.map(review => review.id))
      return
    }
    let fresh: string | undefined
    for (const { id } of waiting) {
      if (!seen.has(id)) fresh ??= id
      seen.add(id)
    }
    return fresh
  }
}
