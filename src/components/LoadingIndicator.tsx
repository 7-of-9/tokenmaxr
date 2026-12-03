import type { ReactNode } from 'react'
import './LoadingIndicator.css'

/** The Projects loading ring, scoped so other pages' global .spinner rules cannot recolor it. */
export default function LoadingIndicator({ label = 'Loading…', detail, inline = false, quiet = true }: {
  /** quiet (the default, owner direction 2026-11-27: the ring alone) keeps the label for screen readers only. */
  label?: string; detail?: ReactNode; inline?: boolean; quiet?: boolean
}) {
  return (
    <span className={`site-loading${inline ? ' site-loading--inline' : ''}`} role="status">
      <span className="site-loading__spinner" aria-hidden="true" />
      <span className="site-loading__copy">
        <span className={`site-loading__label${quiet ? ' site-loading__label--quiet' : ''}`}>{label}</span>
        {detail && <span className="site-loading__detail">{detail}</span>}
      </span>
    </span>
  )
}
