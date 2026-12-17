// Visitors the site keeps its ask-me features from (owner direction 6-Dec-2026; who and why is in CLAUDE.md, never in
// shipped code). Their page loads carry the cookie d0m1_ama=off, and the API's refusal (a plain 404, or the older 451)
// sets the same cookie. Pages built only for everyone else (the public prompts insights) check it and render as if the
// feature did not exist: no message, no empty box, no nav link.
import { useEffect, useSyncExternalStore } from 'react'

const COOKIE_RE = /(?:^|;\s*)d0m1_ama=off(?:;|$)/
const EVENT = 'd0m1-quiet'
let refused = false

export function gateBlocked(): boolean {
  if (refused) return true
  try {
    return typeof document !== 'undefined' && COOKIE_RE.test(document.cookie)
  } catch {
    return false
  }
}

/** The API refused this visitor (404 or 451): hide those features everywhere on the page, now. */
export function markGateRefused(): void {
  if (refused) return
  refused = true
  if (typeof window !== 'undefined') window.dispatchEvent(new Event(EVENT))
}

function subscribe(listener: () => void) {
  window.addEventListener(EVENT, listener)
  return () => window.removeEventListener(EVENT, listener)
}

export function useGateBlocked(): boolean {
  return useSyncExternalStore(subscribe, gateBlocked, () => false)
}

// Whether the public prompts page is there for this visitor: asked of its API once per page load, and only then is its
// link shown (owner direction 15-Dec-2026: no "Prompts" link for the public while the page is switched off). Until the
// answer comes there is no link, so it never flashes; when the page is switched back on the link returns by itself.
let prompts: 'unknown' | 'on' | 'off' = 'unknown'
let asked = false
const PROMPTS_EVENT = 'd0m1-prompts'
function askPrompts() {
  if (asked || typeof window === 'undefined') return
  asked = true
  fetch('/api/prompt-insights', { headers: { Accept: 'application/json' }, credentials: 'same-origin' })
    .then((r) => { prompts = r.ok ? 'on' : 'off'; if (r.status === 404 || r.status === 451) markGateRefused() })
    .catch(() => { prompts = 'off' })
    .finally(() => window.dispatchEvent(new Event(PROMPTS_EVENT)))
}
function subscribePrompts(listener: () => void) {
  window.addEventListener(PROMPTS_EVENT, listener)
  return () => window.removeEventListener(PROMPTS_EVENT, listener)
}
/** True once the prompts API has answered this visitor with the page; `enabled` false never asks. */
export function usePublicPrompts(enabled: boolean): boolean {
  const state = useSyncExternalStore(subscribePrompts, () => prompts, () => 'unknown' as const)
  useEffect(() => { if (enabled && !gateBlocked()) askPrompts() }, [enabled])
  return enabled && state === 'on'
}
