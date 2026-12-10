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
  base: 'dracula' | 'alucard' | 'reviewhatch'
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
  return (reviews: readonly { id: string; status: string }[] | undefined) => {
    if (!reviews) return false
    const waiting = reviews.filter(review => review.status === 'pending')
    if (!seen) {
      seen = new Set(waiting.map(review => review.id))
      return false
    }
    let fresh = false
    for (const { id } of waiting) {
      if (!seen.has(id)) fresh = true
      seen.add(id)
    }
    return fresh
  }
}
