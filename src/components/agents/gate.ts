// Visitors the site keeps its ask-me features from (owner direction 6-Dec-2026; who and why is in CLAUDE.md, never in
// shipped code). Their page loads carry the cookie d0m1_ama=off, and the API's refusal (a plain 404, or the older 451)
// sets the same cookie. Pages built only for everyone else (the public prompts insights) check it and render as if the
// feature did not exist: no message, no empty box, no nav link.
import { useSyncExternalStore } from 'react'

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
