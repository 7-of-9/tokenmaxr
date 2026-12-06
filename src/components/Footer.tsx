import type { ReactNode } from 'react'

// d0m1.com's site footer; tokenmaxr has none (the export replaces d0m1's own). It takes d0m1's props, so the
// shared pages that pass them type-check.
export default function Footer(_props: { onCopyrightClick?: () => void; isLandingPage?: boolean; bar?: boolean; extra?: ReactNode }) {
  return null
}
