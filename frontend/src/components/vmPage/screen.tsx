import { AppWindow, Camera, Play } from 'lucide-react'
import React, { useEffect, useRef, useState } from 'react'
import { VMThumbnail } from '../../types'
import { api } from '../../wails'
import { Tip } from '../../ui/controls'

// The accelerated Linux console may temporarily have only a cached boot frame.
// Keep requests serial and refresh immediately when the management window returns.
export function useVMThumbnail(driverID: string, name: string, running: boolean, thumbnails: boolean): VMThumbnail | null {
  const [thumb, setThumb] = useState<VMThumbnail | null>(null)
  useEffect(() => {
    setThumb(null)
    if (!thumbnails) return
    const linux = driverID === 'community.driver.reims-linux' && running
    let active = true
    let pending = false
    let again = false
    let timer: number | undefined
    const pull = async () => {
      window.clearTimeout(timer)
      if (!active || document.hidden) return
      if (pending) { again = true; return }
      pending = true
      let frame: VMThumbnail | null = null
      try {
        frame = await api.GetVMThumbnail(driverID, name)
      } catch (error) {
        console.warn('[vm] GetVMThumbnail failed:', error)
      }
      pending = false
      if (!active) return
      if (linux && (!frame?.live || !frame.data_url)) {
        setThumb({ live: false, captured_at: 0, data_url: '' })
      } else if (frame?.data_url) {
        setThumb(frame)
      }
      if (running && !document.hidden) {
        const delay = linux ? (frame?.live ? 3000 : 1500) : 15000
        timer = window.setTimeout(pull, again ? 0 : delay)
      }
      again = false
    }
    void pull()
    document.addEventListener('visibilitychange', pull)
    if (linux) window.addEventListener('focus', pull)
    return () => {
      active = false
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', pull)
      window.removeEventListener('focus', pull)
    }
  }, [driverID, name, running, thumbnails])
  return thumb
}

/**
 * The VM's own screen as its picture (as UTM and Parallels do): live while it
 * runs (click to bring its window forward; a camera button copies a
 * screenshot), the last frame dimmed while it is stopped (hover shows a start
 * button), and its macOS version artwork until a frame exists. Each new frame
 * fades in over the previous one.
 */
export const VMScreen: React.FC<{
  thumb: VMThumbnail | null
  art: React.ReactNode
  running: boolean
  startLabel: string
  showLabel: string
  unavailableLabel: string
  shotLabel: string
  onStart?: () => void
  onShow?: () => void
  onScreenshot?: () => void
}> = ({ thumb, art, running, startLabel, showLabel, unavailableLabel, shotLabel, onStart, onShow, onScreenshot }) => {
  const prev = useRef<string>('')
  const shown = thumb?.data_url ?? ''
  const under = prev.current !== shown ? prev.current : ''
  useEffect(() => { prev.current = shown }, [shown])

  // The page's own buttons are the keyboard path; the screen is a pointer shortcut.
  const act = onShow ?? onStart
  const overlay = onShow ? (
    <span className="vm-screen-chip" aria-hidden="true"><AppWindow size={13} /> {showLabel}</span>
  ) : onStart ? (
    <span className="vm-screen-play" aria-hidden="true"><Play size={18} fill="currentColor" /></span>
  ) : null

  return (
    <div
      className={`vm-display-unit${act ? ' is-actionable' : ''}`}
      onClick={act}
      title={onShow ? showLabel : onStart ? startLabel : undefined}
    >
      <div
        className={`vm-screen${running ? ' is-live' : ' is-idle'}`}
        style={shown && under ? { backgroundImage: `url(${under})` } : undefined}
      >
        {shown ? <img key={thumb?.captured_at} className="vm-screen-img" src={shown} alt="" draggable={false} /> : art}
        {running && thumb?.live && <span className="vm-screen-live" aria-hidden="true" />}
        {running && thumb && !shown && <span className="vm-screen-unavailable">{unavailableLabel} · {showLabel}</span>}
        {running && shown && onScreenshot && (
          <Tip label={shotLabel} side="left">
            <button
              type="button"
              className="vm-screen-shot"
              aria-label={shotLabel}
              onClick={(e) => { e.stopPropagation(); onScreenshot() }}
            >
              <Camera size={14} aria-hidden="true" />
            </button>
          </Tip>
        )}
        {overlay}
      </div>
      <div className="vm-display-stand" aria-hidden="true" />
    </div>
  )
}
