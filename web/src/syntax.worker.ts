import { highlightSyntax } from './syntax-engine'
import { maxSourceLength } from './syntax-language'
import type { SyntaxRequest } from './syntax-language'

self.addEventListener('message', ({ data }: MessageEvent<SyntaxRequest>) => {
  try {
    self.postMessage(data.source.length <= maxSourceLength ? highlightSyntax(data) : [])
  } catch {
    self.postMessage(null)
  }
})
