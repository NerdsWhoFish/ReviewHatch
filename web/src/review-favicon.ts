import { useEffect } from 'react'

const alertIcon = new URL('./favicon-alert.svg', import.meta.url).href

export function useReviewFavicon(waiting: boolean) {
  useEffect(() => {
    if (!waiting) return
    const icon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
    if (!icon) return
    const normalIcon = icon.href
    const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)')
    let timer: number | undefined

    function update() {
      window.clearInterval(timer)
      if (!icon) return
      icon.href = alertIcon
      if (!reducedMotion.matches) {
        timer = window.setInterval(() => {
          icon.href = icon.href === alertIcon ? normalIcon : alertIcon
        }, 1000)
      }
    }

    update()
    reducedMotion.addEventListener('change', update)
    return () => {
      window.clearInterval(timer)
      reducedMotion.removeEventListener('change', update)
      icon.href = normalIcon
    }
  }, [waiting])
}
