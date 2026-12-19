import { useEffect, useState } from 'react'
import { watchPendingReviews } from './appearance'
import type { Item } from './review-api'
import { captureError } from './telemetry'

const preferenceKey = 'reviewhatch.browser-notifications'
const notificationIcon = new URL('./favicon.svg', import.meta.url).href

function readPreference() {
  try {
    return window.localStorage.getItem(preferenceKey) === 'on'
  } catch {
    return false
  }
}

export function ReviewNotifications({ reviews }: { reviews: readonly Item[] | undefined }) {
  const [enabled, setEnabled] = useState(readPreference)
  const [requesting, setRequesting] = useState(false)
  const [message, setMessage] = useState('')
  const [observe] = useState(() => watchPendingReviews())

  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (event.key === preferenceKey || event.key === null) setEnabled(readPreference())
    }
    window.addEventListener('storage', onStorage)
    return () => window.removeEventListener('storage', onStorage)
  }, [])

  useEffect(() => {
    const fresh = observe(reviews)
    if (!fresh || !enabled || !window.isSecureContext || window.Notification?.permission !== 'granted') return
    if (document.visibilityState === 'visible' && document.hasFocus()) return

    try {
      const notification = new window.Notification('ReviewRabbit', {
        body: 'The Inbox has new items that need your attention.',
        icon: notificationIcon,
        tag: `reviewhatch.inbox:${fresh}`,
      })
      notification.onclick = () => {
        window.focus()
        notification.close()
      }
    } catch {
      captureError(new Error('Browser notification delivery failed.'), 'inbox.notification')
      setMessage('Your browser could not show an Inbox notification.')
    }
  }, [enabled, observe, reviews])

  function savePreference(value: boolean) {
    setEnabled(value)
    try {
      if (value) window.localStorage.setItem(preferenceKey, 'on')
      else window.localStorage.removeItem(preferenceKey)
    } catch {
      setMessage('This setting will last until you reload the Inbox.')
    }
  }

  async function toggle() {
    setMessage('')
    if (enabled) {
      savePreference(false)
      return
    }
    if (!window.isSecureContext) {
      setMessage('Open the Inbox on localhost or over HTTPS to enable notifications.')
      return
    }
    if (typeof window.Notification !== 'function') {
      setMessage('This browser does not support Inbox notifications.')
      return
    }

    setRequesting(true)
    try {
      const permission = window.Notification.permission === 'granted'
        ? 'granted' : await window.Notification.requestPermission()
      if (permission === 'granted') savePreference(true)
      else if (permission === 'denied') setMessage('Allow notifications for this site in your browser settings.')
      else setMessage('Notification permission was not granted.')
    } catch {
      captureError(new Error('Browser notification permission request failed.'), 'inbox.notification')
      setMessage('Your browser could not request notification permission.')
    } finally {
      setRequesting(false)
    }
  }

  return (
    <div className="notification-setting">
      <button type="button" className="quiet-button notification-toggle" aria-pressed={enabled}
        disabled={requesting} onClick={() => void toggle()}>Notifications</button>
      <p className="notification-status" role="status">{message}</p>
    </div>
  )
}
