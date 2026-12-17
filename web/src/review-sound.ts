import { useEffect, useRef, useState } from 'react'
import { watchPendingReviews } from './appearance'
import type { Item } from './review-api'

function ding(context: AudioContext) {
  const now = context.currentTime
  const envelope = context.createGain()
  envelope.gain.setValueAtTime(.001, now)
  envelope.gain.exponentialRampToValueAtTime(.14, now + .012)
  envelope.gain.exponentialRampToValueAtTime(.001, now + .34)
  envelope.connect(context.destination)

  for (const frequency of [784, 1175]) {
    const tone = context.createOscillator()
    tone.frequency.value = frequency
    tone.connect(envelope)
    tone.start(now)
    tone.stop(now + .35)
    tone.onended = () => { tone.disconnect(); envelope.disconnect() }
  }
}

export function useReviewSound(enabled: boolean, reviews: readonly Item[] | undefined) {
  const audio = useRef<AudioContext>(null)
  const [observe] = useState(() => watchPendingReviews())
  useEffect(() => {
    if (!enabled || typeof AudioContext === 'undefined') return
    const activate = () => {
      try {
        const context = audio.current ?? (audio.current = new AudioContext())
        if (context.state === 'suspended') void context.resume().catch(() => undefined)
      } catch {
        // Optional audio must not interfere with review actions.
      }
    }
    window.addEventListener('click', activate, true)
    window.addEventListener('keydown', activate, true)
    return () => {
      window.removeEventListener('click', activate, true)
      window.removeEventListener('keydown', activate, true)
    }
  }, [enabled])

  useEffect(() => {
    const fresh = observe(reviews?.flatMap(item => item.prGroup
      ? item.prGroup.files.map(({ id, status }) => ({ id, status }))
      : [{ id: item.id, status: item.status }]))
    if (fresh && enabled && audio.current?.state === 'running') ding(audio.current)
  }, [enabled, observe, reviews])

  useEffect(() => () => {
    void audio.current?.close().catch(() => undefined)
    audio.current = null
  }, [])
}
