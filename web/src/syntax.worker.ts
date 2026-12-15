import { highlightSyntax, SyntaxTokenLimit } from './syntax-engine'
import { maxSourceLength } from './syntax-language'
import type { SyntaxRequest } from './syntax-language'

self.addEventListener('message', ({ data }: MessageEvent<SyntaxRequest>) => {
  try {
    self.postMessage(data.source.length <= maxSourceLength ? { lines: highlightSyntax(data) } : { limit: 'characters' })
  } catch (error) {
    self.postMessage(error instanceof SyntaxTokenLimit ? { limit: 'tokens' } : null)
  }
})
