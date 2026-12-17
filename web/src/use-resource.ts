import { useEffect, useState } from 'react'
import { errorMessage, request } from './review-api'

// Failed refreshes keep the last good data unless discardOnFailure drops it.
export function useResource<T>(url: string | null, version: number, discardOnFailure?: (item: T) => boolean) {
  const [snapshot, setSnapshot] = useState<{ url: string; data?: T; error?: string }>()
  useEffect(() => {
    if (url === null) return
    const abort = new AbortController()
    void request<T>(url, { signal: abort.signal }).then(data => {
      if (!abort.signal.aborted) setSnapshot({ url, data })
    }, (cause: unknown) => {
      if (!abort.signal.aborted) setSnapshot(previous => {
        const cached = previous?.url === url ? previous.data : undefined
        return {
          url,
          data: cached !== undefined && discardOnFailure?.(cached) ? undefined : cached,
          error: errorMessage(cause),
        }
      })
    })
    return () => abort.abort()
  }, [url, version, discardOnFailure])
  return snapshot?.url === url ? snapshot : undefined
}
