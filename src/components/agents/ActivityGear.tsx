// How hard an account is working right now, as a gear that heats up (owner direction 2026-11-29, chosen from
// docs/design/activity-options-3.html, "K3 wild tongues"): asleep there is no gear at all, only Zs floating up
// across its space (owner direction 2026-11-30, "Z1 rising Zs" in activity-options-4.html); idling it ticks
// over, grey; one session turns it yellow; two or three, orange, with flames behind it; four or more, red-hot in a
// blaze, with embers and smoke. It turns faster the harder the account works. Hover for the reading.
// The flames' outlines change shape (three hand-drawn poses each) and waver through a slow noise filter; bits of
// flame tear off the tips. With reduced motion everything holds still.
// Gear and fire must read as two things (owner report 2026-11-29: both were one orange): a gear with flames has a
// dark outline, and its flames are a step hotter than it is, yellow on the orange gear and orange on the red one
// ("A2" in docs/design/activity-options-4.html).
import { useEffect, useState, type CSSProperties } from 'react'
import type { ActivityLevel } from './limits'
import './ActivityGear.css'

export interface ActivityGearReading { level: ActivityLevel; load: number; tip: string }

function gearPath(cx: number, cy: number, outer: number, inner: number, teeth: number, hole: number): string {
  let d = ''
  const w = Math.PI / teeth
  for (let i = 0; i < teeth; i++) {
    const a0 = (i / teeth) * 2 * Math.PI
    const corners: [number, number][] = [[inner, a0 - w * 0.6], [outer, a0 - w * 0.32], [outer, a0 + w * 0.32], [inner, a0 + w * 0.6]]
    corners.forEach(([radius, a], j) => {
      d += `${i === 0 && j === 0 ? 'M' : 'L'}${(cx + radius * Math.sin(a)).toFixed(2)} ${(cy - radius * Math.cos(a)).toFixed(2)} `
    })
  }
  return `${d}Z M${cx + hole} ${cy} A${hole} ${hole} 0 1 0 ${cx - hole} ${cy} A${hole} ${hole} 0 1 0 ${cx + hole} ${cy}Z`
}
const GEAR = gearPath(20, 19, 10, 7.6, 8, 3)

// A tongue of flame in a 24 x 32 box, rooted at (12, 32): a body, a curling tip and a small side tongue.
const TONGUE = [
  'M12 32 C5 32 2 27 2 22 C2 17 5 14 7 10 C8 13 9 14 10.5 14.5 C10 9 12 5 16 0 C15.5 5 17.5 8 19.5 12 C21.5 16 22 19 22 22 C22 27 19 32 12 32 Z',
  'M12 32 C5 32 2.5 27 2.5 22.5 C2.5 18 4 14 5 9 C7 12 8.5 13.5 10 13 C9 8 9.5 4 11 -1 C13 4 16.5 7 18.5 11.5 C20.5 15.5 21.5 19 21.5 22 C21.5 27 19 32 12 32 Z',
  'M12 32 C5 32 2 27 2 21.5 C2 17 6 14 8 11 C8.5 13.5 9.5 14.5 11 14 C11 9 13 4.5 14 -0.5 C15 5 17 8.5 19 12.5 C21 16 22 19.5 22 22.5 C22 27 19 32 12 32 Z',
]
// Its hotter heart: a plain teardrop whose tip sways.
const HEART = [
  'M12 32 C6 32 4 27 4 23 C4 17 9 13 12 4 C15 13 20 17 20 23 C20 27 18 32 12 32 Z',
  'M12 32 C6 32 4 27 4.5 23 C5 17 8 12 10 4 C14.5 12 20 17 20 23 C20 27 18 32 12 32 Z',
  'M12 32 C6 32 4 27 4 23 C4 17 10 12 14 4 C15.5 13 19.5 17 19.5 23 C19.5 27 18 32 12 32 Z',
]
const LICK = 'M2 6 C0 4 1 2 2 0 C3 2 4 4 2 6 Z'

/** x, base y, scale, mirrored, seconds per cycle, phase (s), tilt (deg). */
type TongueSpec = [number, number, number, boolean, number, number, number]
const TONGUES: Partial<Record<ActivityLevel, TongueSpec[]>> = {
  medium: [[14.5, 16, 0.33, true, 1, 0.2, -12], [25.5, 16, 0.33, false, 1.1, 0.6, 12], [20, 15, 0.43, false, 0.9, 0, 0]],
  redline: [[13, 22, 0.46, true, 0.6, 0.1, -27], [27, 22, 0.46, false, 0.65, 0.4, 27], [15, 17.5, 0.56, true, 0.55, 0.3, -10], [25, 17.5, 0.56, false, 0.6, 0.05, 10], [20, 16, 0.7, false, 0.5, 0.2, 0]],
}

/** A fixed pseudo-random sequence, so the fire looks the same on every render. */
function rng(seed: number): () => number {
  let s = seed
  return () => (s = (s * 16807) % 2147483647) / 2147483647
}
interface Mote { x: number; y: number; r: number; fill: string; style: CSSProperties }
const vars = (o: Record<string, string>) => o as CSSProperties
function licksOf(count: number, x0: number, x1: number, y0: number, rise: number, seed: number): Mote[] {
  const R = rng(seed)
  return Array.from({ length: count }, () => {
    const d = 0.7 + R() * 0.6
    return {
      x: x0 + R() * (x1 - x0), y: y0 + R() * 5, r: 0, fill: R() > 0.5 ? '#ff9d2e' : '#ffd45c',
      style: vars({ '--d': `${d.toFixed(2)}s`, animationDelay: `${(-R() * d).toFixed(2)}s`, '--rise': `${(-rise * (0.7 + R() * 0.5)).toFixed(1)}px`, '--dx': `${((R() - 0.5) * 5).toFixed(1)}px` }),
    }
  })
}
function embersOf(count: number, x0: number, x1: number, y: number, seed: number): Mote[] {
  const R = rng(seed)
  return Array.from({ length: count }, () => {
    const d = 0.9 + R() * 0.8
    return {
      x: x0 + R() * (x1 - x0), y, r: 0.45 + R() * 0.4, fill: '#ffd27a',
      style: vars({ '--d': `${d.toFixed(2)}s`, animationDelay: `${(-R() * d).toFixed(2)}s`, '--rise': `${(-12 - R() * 8).toFixed(1)}px`, '--dx': `${((R() - 0.5) * 10).toFixed(1)}px` }),
    }
  })
}
const LICKS: Partial<Record<ActivityLevel, Mote[]>> = { medium: licksOf(3, 14, 24, 1, 6, 13), redline: licksOf(7, 8, 30, -6, 9, 13) }
const EMBERS = embersOf(5, 10, 30, 6, 7)

function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState(() => typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches)
  useEffect(() => {
    const query = window.matchMedia?.('(prefers-reduced-motion: reduce)')
    if (!query) return
    const update = () => setReduced(query.matches)
    query.addEventListener('change', update)
    return () => query.removeEventListener('change', update)
  }, [])
  return reduced
}

/** The outline moves between its three poses and back, eased. */
function Morph({ poses, dur, phase, order }: { poses: string[]; dur: number; phase: number; order: number[] }) {
  return <animate attributeName="d" dur={`${dur}s`} begin={`-${phase}s`} repeatCount="indefinite" calcMode="spline" keyTimes="0;.33;.66;1"
    keySplines=".45 0 .55 1;.45 0 .55 1;.45 0 .55 1" values={order.map(i => poses[i]).join(';')} />
}

const about = (k: number) => `translate(12 32) scale(${k}) translate(-12 -32)`
function Tongue({ level, spec, still }: { level: ActivityLevel; spec: TongueSpec; still: boolean }) {
  const [x, base, s, flip, dur, phase, tilt] = spec
  const order = flip ? [0, 2, 1, 0] : [0, 1, 2, 0]
  return (
    <g transform={`translate(${x} ${base}) rotate(${tilt}) scale(${flip ? -s : s} ${s}) translate(-12 -32)`}>
      <path fill={`url(#limits-gear-outer-${level})`} d={TONGUE[0]}>{!still && <Morph poses={TONGUE} dur={dur} phase={phase} order={order} />}</path>
      <path fill="url(#limits-gear-inner)" transform={about(0.6)} d={HEART[0]}>{!still && <Morph poses={HEART} dur={dur * 0.8} phase={phase + 0.2} order={order} />}</path>
      <path fill="url(#limits-gear-core)" transform={about(0.3)} d={HEART[0]}>{!still && <Morph poses={HEART} dur={dur * 0.65} phase={phase + 0.35} order={[0, 1, 2, 0]} />}</path>
    </g>
  )
}

/** The fire's gradients and its waver filter, once per page: every gear refers to them by id. */
export function ActivityGearDefs() {
  const still = usePrefersReducedMotion()
  return (
    <svg className="limits-gear-defs" width="0" height="0" aria-hidden="true">
      <defs>
        <linearGradient id="limits-gear-outer-medium" x1="0" y1="1" x2="0" y2="0"><stop offset="0" stopColor="#ffec99" /><stop offset=".55" stopColor="#ffc933" /><stop offset="1" stopColor="#ff9c1e" /></linearGradient>
        <linearGradient id="limits-gear-outer-redline" x1="0" y1="1" x2="0" y2="0"><stop offset="0" stopColor="#ffd24a" /><stop offset=".55" stopColor="#ff8a1f" /><stop offset="1" stopColor="#ff4d1f" /></linearGradient>
        <linearGradient id="limits-gear-inner" x1="0" y1="1" x2="0" y2="0"><stop offset="0" stopColor="#fffbe6" /><stop offset="1" stopColor="#ffe680" /></linearGradient>
        <linearGradient id="limits-gear-core" x1="0" y1="1" x2="0" y2="0"><stop offset="0" stopColor="#ffffff" /><stop offset="1" stopColor="#fffbe6" /></linearGradient>
        {/* Slow, smooth noise bends the flames as heat does. */}
        <filter id="limits-gear-waver" x="-40%" y="-40%" width="180%" height="180%">
          <feTurbulence type="fractalNoise" baseFrequency="0.045 0.07" numOctaves="1" seed="4" result="noise">
            {!still && <animate attributeName="baseFrequency" values="0.045 0.07;0.055 0.09;0.04 0.065;0.045 0.07" dur="1.6s" repeatCount="indefinite" />}
          </feTurbulence>
          <feDisplacementMap in="SourceGraphic" in2="noise" scale="3.2" xChannelSelector="R" yChannelSelector="G" />
        </filter>
      </defs>
    </svg>
  )
}

/** The gear for one account; without a reading (activity unknown) it keeps its space, so the names stay aligned. */
export default function ActivityGear({ reading }: { reading?: ActivityGearReading }) {
  const still = usePrefersReducedMotion()
  if (!reading) return <span className="limits-gear limits-gear--none" aria-hidden="true" />
  const { level, load, tip } = reading
  // Seconds per turn: 16 ticking over; from 6.5 (one light session) down to 0.7 at full load.
  const spin = level === 'idling' ? 16 : Math.max(0.7, 6.5 / Math.pow(Math.max(1, load), 1.25))
  const tongues = TONGUES[level]
  return (
    <span className={`limits-gear is-${level}`} title={tip} role="img" aria-label={tip}>
      <svg viewBox="0 0 40 32" aria-hidden="true">
        {tongues && <g className="limits-gear__fire">
          <g filter="url(#limits-gear-waver)">{tongues.map((spec, i) => <Tongue key={i} level={level} spec={spec} still={still} />)}</g>
          {!still && LICKS[level]?.map((m, i) => <g key={i} transform={`translate(${m.x.toFixed(1)} ${m.y.toFixed(1)})`}><path className="limits-gear__lick" d={LICK} fill={m.fill} style={m.style} /></g>)}
        </g>}
        {level !== 'asleep' && <path className="limits-gear__cog" style={vars({ '--gear-spin': `${spin.toFixed(2)}s` })} fillRule="evenodd" d={GEAR} />}
        {level === 'redline' && !still && <>
          {EMBERS.map((m, i) => <circle key={i} className="limits-gear__ember" cx={m.x.toFixed(1)} cy={m.y} r={m.r.toFixed(2)} fill={m.fill} style={m.style} />)}
          {[-1, 0, 1].map(i => <circle key={i} className="limits-gear__smoke" cx={20 + i * 3} cy={-5} r={2} style={vars({ '--dx': `${i * 4}px`, animationDelay: `${(i + 1) * 0.7}s` })} />)}
        </>}
        {/* Asleep: three Zs, one a second, rise from bottom left to top right through the middle of the frame. */}
        {level === 'asleep' && [0, 1, 2].map(i => still
          ? <text key={i} className="limits-gear__z is-still" x={11 + i * 5.5} y={27 - i * 7.5} style={{ fontSize: `${8 + i * 2}px` }}>z</text>
          : <text key={i} className="limits-gear__z" x={11} y={27} style={{ animationDelay: `${i}s`, fontSize: `${9 + i * 1.5}px` }}>z</text>)}
      </svg>
    </span>
  )
}
