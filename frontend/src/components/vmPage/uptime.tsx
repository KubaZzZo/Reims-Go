import React, { useEffect, useRef, useState } from 'react'
import { formatUptime } from '../../lib/format'
import type { Locale } from '../../types'

// Ignore rounding jitter in whole-second samples. Re-anchor after sleep or a restart.
export function uptimeOrigin(origin: number, sample: number, now: number) {
  return Math.abs(now - origin - sample * 1000) >= 1500 ? now - sample * 1000 : origin
}

export const VMUptime: React.FC<{ seconds: number; locale: Locale }> = ({ seconds, locale }) => {
  const origin = useRef(performance.now() - seconds * 1000)
  const [elapsed, setElapsed] = useState(seconds)
  useEffect(() => {
    origin.current = uptimeOrigin(origin.current, seconds, performance.now())
  }, [seconds])
  useEffect(() => {
    let timer: number
    const tick = () => {
      window.clearTimeout(timer)
      if (document.hidden) return
      const ms = Math.max(0, performance.now() - origin.current)
      setElapsed(Math.floor(ms / 1000))
      timer = window.setTimeout(tick, Math.ceil(1000 - ms % 1000))
    }
    tick()
    document.addEventListener('visibilitychange', tick)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', tick)
    }
  }, [])
  return <span className="vm-hero-uptime">· {formatUptime(elapsed, locale)}</span>
}
