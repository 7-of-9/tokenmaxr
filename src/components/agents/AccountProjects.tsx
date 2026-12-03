import LoadingIndicator from '../LoadingIndicator'
import { formatProjectShare, isProjectRange, PROJECT_RANGES, type ProjectUsage } from './projectUsage'
import type { ProjectExpansionProps } from './projectUsageStore'
import { formatCompact } from './usage'

export type { ProjectExpansionProps } from './projectUsageStore'

const DATE = new Intl.DateTimeFormat('en-GB', { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', timeZoneName: 'short' })

/** Kept separate so the same real API response can be checked in rendered tests. */
export function ProjectUsageTable({ data }: { data: ProjectUsage }) {
  // Only what changes how the numbers read.
  const caveats = [
    data.projected && 'reset projected',
    data.totals.estimatedTokens > 0 && `${formatCompact(data.totals.estimatedTokens)} estimated`,
    data.totals.uncertainTokens > 0 && `${formatCompact(data.totals.uncertainTokens)} excluded, account unclear`,
    data.undecryptablePrompts > 0 && 'some names unreadable',
    data.timingLimited && 'untimed events excluded',
  ].filter((note): note is string => typeof note === 'string')
  const scope = data.scope
  const scoped = scope ? ' has-scope' : ''
  return <>
    {data.projects.length ? <div className="limits-projects__table" role="table" aria-label="Recorded tokens by project. Share is of this account's recorded tokens, not its quota.">
      {/* The visible headings sit on the panel's title line (AccountProjects); these name the columns for readers. */}
      <div className="limits-projects__sr" role="row">
        <span role="columnheader">Project</span><span role="columnheader">Share</span>{scope && <span role="columnheader">{scope} tokens</span>}<span role="columnheader">Tokens</span>
      </div>
      {data.projects.map(project => {
        const scopeTokens = project.scopeTokens ?? 0
        return <div key={project.key} className={`limits-projects__row${scoped}`} role="row">
          <span className="limits-projects__name" role="rowheader" title={project.path || undefined}>{project.name}</span>
          {/* The gauge's own columns: its percentage, its bar and, on a Claude account, the slot under its battery. */}
          <span className="limits-projects__gauge" role="presentation">
            <span className="limits-projects__pct" role="cell">{formatProjectShare(project.percent)}</span>
            <span className="limits-projects__bar" aria-hidden="true"><span style={{ width: `${Math.min(100, Math.max(0, project.percent))}%` }} /></span>
            {scope && <span className="limits-projects__scope" role="cell"
              title={scopeTokens > 0 ? `${scopeTokens.toLocaleString('en-GB')} ${scope} tokens · ${formatProjectShare(project.tokens ? 100 * scopeTokens / project.tokens : 0)} of this project's` : `No ${scope} tokens`}>
              {scopeTokens > 0 ? formatCompact(scopeTokens) : ''}
            </span>}
          </span>
          <span className="limits-projects__tokens" role="cell" title={`${project.tokens.toLocaleString('en-GB')} tokens`}>{formatCompact(project.tokens)}</span>
        </div>
      })}
    </div> : <p className="limits-projects__empty">No usage recorded in this period.</p>}
    {caveats.length > 0 && <p className="limits-projects__note">{caveats.join(' · ')}</p>}
  </>
}

const UNAVAILABLE = {
  'reset-unavailable': 'No weekly reset known. Choose a time period.',
  'account-unavailable': 'Account not identified yet.',
  'organisation-unavailable': 'Usage can’t be split between this login’s organisations.',
} as const

/** One account's panel, from the page's preloaded store. */
export default function AccountProjects({ accountKey, resetsAt, mock, usage }: ProjectExpansionProps & { accountKey: string; resetsAt?: number | null }) {
  if (!mock && !usage.supported) return <p className="limits-projects__note">Not available from this data source.</p>
  const load = usage.get(accountKey)
  const data = load?.status === 'ok' && load.data.available ? load.data : null
  const hasRows = !!data && data.projects.length > 0
  const scope = hasRows ? data.scope : undefined
  const scopeTotal = data?.totals.scopeTokens ?? 0
  // One title line (owner direction 2026-11-29): the period is the panel's title, and the columns' headings and
  // the period's total sit on the same line, on the account row's own columns, so nothing is said twice. An
  // account with a model-scoped week (Claude's Fable) has that model's tokens in a purple column under its battery.
  return <>
    <div className={`limits-projects__row limits-projects__head${scope ? ' has-scope' : ''}`}>
      <span className="limits-projects__name">
        <label className="limits-projects__filter">
          <select aria-label="Project usage period" value={usage.range(accountKey)} onChange={event => {
            if (isProjectRange(event.target.value)) usage.select(accountKey, event.target.value)
          }}>
            {PROJECT_RANGES.map(([range, label]) => <option key={range} value={range} disabled={range === 'reset' && !resetsAt}>{label}</option>)}
          </select>
        </label>
        {load?.status === 'ok' && load.stale && <LoadingIndicator label="Updating" inline quiet />}
      </span>
      {hasRows && <span className="limits-projects__gauge" aria-hidden="true">
        <span className="limits-projects__pct">Share</span>
        {scope && <span className="limits-projects__scope"
          title={scopeTotal > 0 ? `${scope} · ${scopeTotal.toLocaleString('en-GB')} tokens in this period, ${formatProjectShare(data.totals.tokens ? 100 * scopeTotal / data.totals.tokens : 0)} of the total` : `${scope} · no tokens in this period`}>{scope}</span>}
      </span>}
      {data && data.totals.tokens > 0 && <span className="limits-projects__tokens limits-projects__total" title={`${data.totals.tokens.toLocaleString('en-GB')} tokens · ${DATE.format(new Date(data.since))} – ${DATE.format(new Date(data.until))}`}>{formatCompact(data.totals.tokens)}<span> tokens</span></span>}
    </div>
    <div className="limits-projects__body" aria-live="polite" aria-busy={!load || load.status === 'loading'}>
    {!load || load.status === 'loading' ? <LoadingIndicator label="Loading project usage" inline quiet /> :
    load.status === 'error' ? <div className="limits-projects__error" role="alert">
    <p>{load.message}</p><button type="button" className="agents-btn" onClick={() => usage.retry(accountKey)}>Try again</button>
    </div> : !load.data.available ? <p className="limits-projects__note">{UNAVAILABLE[load.data.reason]}</p> :
    <ProjectUsageTable data={load.data} />}
    </div>
  </>
}
