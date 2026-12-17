import { useCallback, useLayoutEffect, useRef } from 'react'

// Stable identity lets memoized rows skip renders; calls see current state.
export function useLatestCallback<A extends unknown[], R>(callback: (...args: A) => R): (...args: A) => R {
  const latest = useRef(callback)
  useLayoutEffect(() => { latest.current = callback })
  return useCallback((...args: A) => latest.current(...args), [])
}
