import { Monitor, Smartphone, Terminal } from 'lucide-react'
import React from 'react'
import { GuestFamily } from '../lib/endpoints'
import { HostIcon } from '../ui/themeVisuals'

const ART_FAMILIES: readonly string[] = ['linux', 'windows', 'android']

/** Whether a family has its own picture here (macOS and unknown families do not). */
export const hasGuestArt = (family: GuestFamily): boolean => ART_FAMILIES.includes(family)

/**
 * A non-macOS guest's icon, replaceable by themes through the guest-* icon
 * names. macOS keeps its version artwork (VersionArt), so this returns null
 * for it and for an unknown family and the caller falls back to that artwork.
 */
const GuestIcon: React.FC<{ family: GuestFamily; size?: number }> = ({ family, size = 15 }) => {
  switch (family) {
    case 'linux':
      return <HostIcon name="guest-linux"><Terminal size={size} aria-hidden="true" /></HostIcon>
    case 'windows':
      return <HostIcon name="guest-windows"><Monitor size={size} aria-hidden="true" /></HostIcon>
    case 'android':
      return <HostIcon name="guest-android"><Smartphone size={size} aria-hidden="true" /></HostIcon>
    default:
      return null
  }
}

/** The sidebar tile or VM screen picture of a guest, or null when the macOS artwork applies. */
export const GuestArt: React.FC<{ family: GuestFamily; shape: 'tile' | 'screen'; className?: string }> = ({ family, shape, className }) => {
  if (!hasGuestArt(family)) return null
  return (
    <span className={`guest-art guest-art-${shape}${className ? ` ${className}` : ''}`} data-guest-family={family} aria-hidden="true">
      {family === 'linux' && shape === 'screen' ? <LinuxDesktop /> : <GuestIcon family={family} size={shape === 'tile' ? 15 : 44} />}
    </span>
  )
}

function LinuxDesktop() {
  const sky = React.useId()
  return (
    <svg width="100%" height="100%" viewBox="0 0 320 200" preserveAspectRatio="xMidYMid slice">
      <defs>
        <linearGradient id={sky} x2=".85" y2="1">
          <stop stopColor="#251459" /><stop offset=".5" stopColor="#983675" /><stop offset="1" stopColor="#ff9345" />
        </linearGradient>
      </defs>
      <path fill={'url(#' + sky + ')'} d="M0 0h320v200H0z" />
      <circle cx="247" cy="79" r="32" fill="#ffd19b" />
      <path fill="#ef765c" d="M0 120 88 67l68 52 72-31 12 4 80-45v153H0" />
      <path fill="#933064" d="M0 74 117 135l89-18 48 7 66-29v105H0" />
      <path fill="#401b54" d="M0 100 95 149l86 19 139-48v80H0" />
      <path fill="#1b1727" d="M0 0h320v10H0z" />
      <path stroke="#fff" strokeWidth="2" d="M7 5h9m133 0h22m126 0h3m3 0h3m3 0h5" />
      <rect x="66" y="44" width="150" height="97" rx="5" fill="#140d21" opacity=".35" />
      <rect x="66" y="40" width="150" height="96" rx="5" fill="#211629" />
      <path fill="#413646" d="M66 53v-8q0-5 5-5h140q5 0 5 5v8" />
      <circle cx="208" cy="46.5" r="3" fill="#ff7652" />
      <path fill="none" stroke="#99d6b5" strokeWidth="2" d="m76 62 4 4-4 4m8-4h27" />
      <path stroke="#ded3ed" strokeWidth="2" d="M117 66h33m-74 9h53m-53 8h23m5 0h14m-42 9h35m-35 9h6" />
      <rect x="101" y="175" width="118" height="21" rx="7" fill="#1a1429" opacity=".85" />
      {['#ef654a', '#57acfc', '#f3ba72', '#6667c9', '#35313e', '#d4d8e4'].map((fill, i) => (
        <rect key={fill} x={107 + i * 19} y="179" width="12" height="13" rx="3" fill={fill} />
      ))}
      <path stroke="white" fill="none" d="m185 183 3 3-3 3m4 0h3" />
    </svg>
  )
}
