import React, { useEffect, useId, useMemo, useRef, useState, type CSSProperties } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import LoadingIndicator from '../LoadingIndicator'
import { money, resetCount, signInLink, consoleLink, activityKey, activityReading, mockActivity, type AccountActivity, accountName, accountTrackingKey, ago, availablePercent, buildAccounts, initializeTracking, LimitsDenied, mockLimits, parsePlanOverrides, parseTracking, resetClock, resetSeverity, severityColor, scopedWeekMeters, sortByAvailability, trackedChoice, weeklyMeter, type Account, type AccountTracking, type LimitRow, type Meter } from './limits'
import TokensShell from './TokensShell'
import AuthGate from './AuthGate'
import { LOCAL_PREFS, useTokensSite, type SitePrefs } from './site'
import { useUsageSource } from './source'
import AccountProjects, { type ProjectExpansionProps } from './AccountProjects'
import ActivityGear, { ActivityGearDefs } from './ActivityGear'
import { useProjectUsage } from './projectUsageStore'
import './agents-base.css'
import './LimitsPage.css'

/** Meters change slowly; the collector rereads them every few minutes. */
const REFRESH_MS = 60_000
const TRACKING_KEY = 'd0m1.agents.tracking.v1'
const PLAN_LABELS_KEY = 'd0m1.agents.plan-labels.v1'

function usePlanLabels(prefs: SitePrefs) {
  const [labels, setLabels] = useState(() => {
    try { return parsePlanOverrides(prefs.get(PLAN_LABELS_KEY)) } catch { return {} }
  })
  useEffect(() => prefs.subscribe(PLAN_LABELS_KEY, value => setLabels(parsePlanOverrides(value))), [prefs])
  return labels
}

function readTracking(prefs: SitePrefs, key: string): AccountTracking {
  try { return parseTracking(prefs.get(key)) } catch { return {} }
}

/** Remember every initial choice, so a meter expiring never moves an account out of view. */
function useTracking(accounts: Account[], mock: boolean, prefs: SitePrefs) {
  const key = `${TRACKING_KEY}${mock ? '.mock' : ''}`
  const [stored, setStored] = useState(() => ({ key, choices: readTracking(prefs, key) }))
  const [saveFailed, setSaveFailed] = useState(false)
  const choices = stored.key === key ? stored.choices : readTracking(prefs, key)
  useEffect(() => {
    setStored(previous => {
      const original = previous.key === key ? previous.choices : readTracking(prefs, key)
      const next = initializeTracking(accounts, original)
      return previous.key === key && next === original ? previous : { key, choices: next }
    })
  }, [accounts, key, prefs])
  useEffect(() => {
    if (stored.key !== key) return
    try {
      prefs.set(key, JSON.stringify(stored.choices))
      setSaveFailed(false)
    } catch { setSaveFailed(true) }
  }, [key, stored, prefs])
  useEffect(() => prefs.subscribe(key, value => setStored({ key, choices: parseTracking(value) })), [key, prefs])
  // The server keeps the choices for the desktop app and the owner's other browsers. Each change goes up on its own
  // and the server keeps the rest (until 2026-12-05 each visit sent this browser's whole list, so opening the page in
  // a second browser put back that browser's older list; owner report 2026-12-05). On a visit the server's choices
  // win; before a browser's first sync, its own Other choices go up first (an account in Other is always the owner's
  // choice; a tracked one may only be the default).
  const { loadTracking, saveTracking } = useUsageSource()
  useEffect(() => {
    if (mock || !loadTracking || !saveTracking) return
    let live = true
    const synced = `${key}.synced`
    ;(async () => {
      const server = await loadTracking()
      const local = readTracking(prefs, key)
      let all = server
      let first = true
      try { first = prefs.get(synced) !== '1' } catch { /* storage refused: again next visit */ }
      if (first) {
        const others = Object.fromEntries(Object.entries(local).filter(([k, v]) => v === false && server[k] !== false))
        if (Object.keys(others).length) all = await saveTracking(others)
        try { prefs.set(synced, '1') } catch { /* again next visit */ }
      }
      if (live) setStored(previous => ({ key, choices: { ...(previous.key === key ? previous.choices : local), ...all } }))
    })().catch(() => undefined)
    return () => { live = false }
  }, [key, mock, prefs, loadTracking, saveTracking])
  const setTracked = (account: Account, tracked: boolean) => {
    const changed = { [accountTrackingKey(account)]: tracked }
    setStored(previous => ({ key, choices: { ...(previous.key === key ? previous.choices : readTracking(prefs, key)), ...changed } }))
    if (!mock && saveTracking) saveTracking(changed).catch(() => undefined)
  }
  return { choices, setTracked, saveFailed }
}

type Load =
  | { status: 'loading' }
  | { status: 'ok'; items: LimitRow[]; at: number }
  | { status: 'unauthorized' }
  | { status: 'forbidden' }
  | { status: 'error'; message: string; items?: LimitRow[]; at?: number }

/** A one-second clock for the countdowns. */
function useNow(): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [])
  return now
}

/**
 * How hard each account is working (GET /api/limits/activity), read with the limits every minute. Undefined while
 * unknown, or where the source has none or it fails: the activity gears then stay off rather than read "asleep".
 */
function useActivity(mock: boolean, accounts: Account[], reloadKey: number, authKey: string) {
  const source = useUsageSource()
  const [activity, setActivity] = useState<Map<string, AccountActivity>>()
  const mockKeys = mock ? accounts.map(a => a.key).join('\n') : ''
  const mockAccounts = useRef(accounts)
  mockAccounts.current = accounts
  useEffect(() => {
    const index = (list: AccountActivity[]) => new Map(list.map(a => [`${a.provider}|${a.acct}`, a]))
    if (mock) {
      setActivity(mockKeys ? mockActivity(mockAccounts.current, Date.now()) : undefined)
      return
    }
    const fetchActivity = source.fetchActivity
    if (!fetchActivity) return setActivity(undefined)
    let cancelled = false
    const controller = new AbortController()
    const read = () => fetchActivity(AbortSignal.any([controller.signal, AbortSignal.timeout(20_000)]))
      .then(list => { if (!cancelled) setActivity(index(list)) })
      .catch(() => { if (!cancelled) setActivity(undefined) })
    read()
    const timer = window.setInterval(read, REFRESH_MS)
    return () => {
      cancelled = true
      window.clearInterval(timer)
      controller.abort()
    }
  }, [mock, mockKeys, reloadKey, authKey, source])
  return activity
}

/** The owner's limits from the page's source (d0m1.com: GET /api/limits; GitHub Pages: the decrypted owner files). */
function useLimits(mock: boolean, reloadKey: number, authKey: string) {
  const source = useUsageSource()
  const site = useTokensSite()
  const onDenied = useRef(site.onDenied)
  onDenied.current = site.onDenied
  const [load, setLoad] = useState<Load>({ status: 'loading' })
  const [refreshing, setRefreshing] = useState(false)
  useEffect(() => {
    if (mock) {
      setLoad({ status: 'ok', items: mockLimits(Date.now()), at: Date.now() })
      setRefreshing(false)
      return
    }
    const fetchLimits = source.fetchLimits
    if (!fetchLimits) {
      setLoad({ status: 'unauthorized' })
      return
    }
    let cancelled = false
    let controller: AbortController | null = null
    const read = () => {
      if (controller) return
      controller = new AbortController()
      setRefreshing(true)
      fetchLimits(AbortSignal.any([controller.signal, AbortSignal.timeout(30_000)]))
        .then((items) => {
          if (!cancelled) setLoad({ status: 'ok', items, at: Date.now() })
        })
        .catch((err: unknown) => {
          if (cancelled) return
          if (err instanceof LimitsDenied) {
            onDenied.current?.(err.status)
            return setLoad({ status: err.status === 401 ? 'unauthorized' : 'forbidden' })
          }
          const message = err instanceof Error && err.name === 'TimeoutError' ? 'Reading the weekly quota timed out. Try again shortly.'
            : err instanceof Error ? err.message : 'Could not read the limits.'
          // Keep the last good meters on screen under the notice.
          setLoad((prev) => (prev.status === 'ok' || prev.status === 'error' ? { status: 'error', message, items: prev.items, at: prev.at } : { status: 'error', message }))
        })
        .finally(() => {
          controller = null
          if (!cancelled) setRefreshing(false)
        })
    }
    read()
    const timer = window.setInterval(read, REFRESH_MS)
    return () => {
      cancelled = true
      window.clearInterval(timer)
      controller?.abort()
    }
  }, [mock, reloadKey, authKey, source])
  return { load, refreshing }
}

const RESET_DATE = new Intl.DateTimeFormat('en-GB', {
  weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit',
})
const FULL_DATE = new Intl.DateTimeFormat('en-GB', {
  dateStyle: 'medium', timeStyle: 'long',
})
const TIME_ZONE = Intl.DateTimeFormat().resolvedOptions().timeZone

/** Source percentages are used; the gauge deliberately shows the quota still available. */
function WeeklyBar({ meter, label, quota = 'weekly quota', color, trailing }: { meter: Meter & { used: number }; label: string; quota?: string; color?: string; trailing?: React.ReactNode }) {
  const available = availablePercent(meter)
  const percent = Math.round(available)
  const style = { '--meter-color': color ?? severityColor(1 - available / 100) } as CSSProperties
  return (
    <div className={`limits-bar${trailing !== undefined ? ' has-trailing' : ''}`} style={style} title={`${percent}% of the ${quota} available`}>
      <span className="limits-bar__pct">{percent}<span>%</span></span>
      {/* No bar at 0%: an empty bar is noise (owner direction 2026-10-11). */}
      {percent > 0 ? <div className="limits-bar__track" role="progressbar" aria-label={`${label}: ${quota} available`}
        aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent} aria-valuetext={`${percent}% available`}>
        <span className="limits-bar__fill" style={{ width: `${available}%` }} />
      </div> : <span aria-hidden="true" />}
      {trailing}
    </div>
  )
}

/**
 * A model-scoped week (Claude's Fable week) as a small purple battery right of the weekly gauge, filled by what is
 * left: no words or numbers, the figure on hover (owner direction 2026-11-29). Used up: red and empty. Its reset
 * is named only when it differs from the week's. A Claude account without one keeps the space, so gauges align.
 */
function ScopeBattery({ account, week }: { account: Account; week?: Meter }) {
  const [entry] = scopedWeekMeters(account)
  if (!entry) return <span className="limits-battery limits-battery--none" aria-hidden="true" />
  const left = entry.current ? Math.round(availablePercent(entry.current)) : 100
  const resetsAt = entry.current?.resetsAt
  const differs = resetsAt != null && week?.resetsAt != null && Math.abs(resetsAt - week.resetsAt) > 3_600_000
  const tip = `${entry.meter.scope} · ${left === 0 ? 'used up' : `${left}% left`} this week${differs ? ` · resets ${RESET_DATE.format(new Date(Math.round(resetsAt / 60_000) * 60_000))}` : ''}`
  return (
    <span className={`limits-battery${left === 0 ? ' is-empty' : ''}`} title={tip} role="img" aria-label={tip}>
      <span className="limits-battery__level" style={{ width: `${left}%` }} />
    </span>
  )
}

/** The account's activity gear; hidden (space kept) while its activity is unknown. */
function AccountActivityGear({ account, activity, now, mock }: { account: Account; activity?: Map<string, AccountActivity>; now: number; mock: boolean }) {
  const key = activityKey(account, mock)
  return <ActivityGear reading={activity && key ? activityReading(activity.get(key), now) : undefined} />
}

function ResetCountdown({ meter, now }: { meter: Meter; now: number }) {
  const severity = resetSeverity(meter.resetsAt, now)
  if (meter.resetsAt === null || severity === null) return <div className="limits-reset limits-reset--unknown">Reset time unavailable</div>
  const parts = resetClock(meter.resetsAt - now)
  const units = { d: 'day', h: 'hour', m: 'minute' } as const
  // Tool-displayed reset times have minute precision; avoid displaying :59 from parse-time drift.
  const resetDate = new Date(Math.round(meter.resetsAt / 60_000) * 60_000)
  return (
    <div className="limits-reset" style={{ '--reset-color': severityColor(severity) } as CSSProperties}>
      <span className="limits-reset__label">resets in</span>
      <span className="limits-reset__countdown" aria-label={parts.map(p => `${p.value} ${units[p.unit]}${p.value === 1 ? '' : 's'}`).join(' ')}>
        {parts.map(part => <span className="limits-reset__part" key={part.unit}>
          <strong>{part.value}</strong><span>{part.unit}</span>
        </span>)}
      </span>
      <time className="limits-reset__date" dateTime={new Date(meter.resetsAt).toISOString()} title={FULL_DATE.format(resetDate)}>
        {RESET_DATE.format(resetDate)}
      </time>
    </div>
  )
}

/** A full session window, between the gauge and the weekly reset: how long until the account is back. */
function LimitedFor({ meter, now }: { meter?: Meter; now: number }) {
  if (!meter) return <span className="limits-limited" aria-hidden="true" />
  const parts = meter.resetsAt !== null && meter.resetsAt > now ? resetClock(meter.resetsAt - now) : []
  return (
    <span className="limits-limited is-on" title={meter.resetsAt !== null ? `Session limit lifts at ${FULL_DATE.format(new Date(meter.resetsAt))}` : 'Session limit reached'}>
      limited{parts.length > 0 && <> · back in <span className="limits-limited__clock">{parts.map(part => <span key={part.unit}><strong>{part.value}</strong>{part.unit}</span>)}</span></>}
    </span>
  )
}

/** A Team or Enterprise organisation's name, or any organisation's when there is no plan: with the plan, it tells
 * apart two accounts of one email (a Team seat and a personal plan). A personal organisation's name is the person's. */
function OrgName({ account }: { account: Account }) {
  const named = account.orgKind === 'team' || account.orgKind === 'enterprise' || !account.plan
  return account.org && named ? <span className="limits-line__org">{account.org}</span> : null
}

/** Who pays, as a short tag; a retired payer's account is struck through (owner direction 2026-11-24). */
function PayerTag({ account }: { account: Account }) {
  const payer = account.payer
  if (!payer) return null
  const title = payer.unknown ? 'Payer not set' : `Paid by ${payer.name}${payer.retired ? ' (ending)' : ''}`
  return <span className={`limits-payer${payer.retired ? ' is-retired' : ''}${payer.unknown ? ' is-unknown' : ''}`} title={title}>{payer.code}</span>
}

const DAY_MONTH = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })

/** Where a provider's resets are used. A link cannot choose the account: the page acts for whoever is signed in. */
const RESET_PAGE: Partial<Record<Account['provider'], { url: string; site: string }>> = {
  anthropic: { url: 'https://claude.ai/settings/usage', site: 'claude.ai' },
  openai: { url: 'https://chatgpt.com/codex/settings/usage', site: 'chatgpt.com' },
}

/**
 * Limit resets the account holds and has not used (owner direction 2026-12-03): a square button at the right end of
 * the line, beside the gauge, that opens the provider's usage page in a new tab, where a reset is used. It is never
 * clipped; the first use-by date before it is a note that drops out whole when the line is short. Amber in the last
 * two days; each kind and its own date on hover.
 */
const READ_AT = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })

/** Only the Windows collector registers its tokenmaxr: link so far; elsewhere the note gives the command instead. */
const SIGN_IN_LINKS = typeof navigator !== 'undefined' && /Windows/i.test(navigator.userAgent)

/**
 * Who reads a Claude account's limit resets from claude.ai, as a button beside the reset button when nobody does,
 * when every reader's sign-in has lapsed, or when its machine has gone quiet; nothing while one reads it (owner
 * direction 2026-12-03: one browser profile per account, spread over the fleet as he likes). The button is the
 * collector's own link: the collector on this computer opens a Chrome window that names the account to sign in as.
 */
function ReaderNote({ account }: { account: Account }) {
  if (account.provider !== 'anthropic' || !account.email || account.readers.some(r => r.state === 'ok')) return null
  const who = account.email
  // The machines in the state that says most (readers come sorted by it), and when they last said so.
  const first = account.readers[0]
  const same = first ? account.readers.filter(r => r.state === first.state) : []
  const on = same.map(r => r.machine).join(', ')
  const when = READ_AT.format(new Date(same.reduce((at, r) => Math.max(at, r.at), 0)))
  const again = 'The collector tries again every 10 minutes.'
  // [text, why, a sign-in click helps, amber]
  // [what the row said before 0.4.59 (kept for reference), why, a sign-in click helps, amber]
  const [, why, , warn]: [string, string, boolean, boolean] = !first
    ? ['sign in', `No collector reads this account's limit resets from claude.ai yet.`, true, false]
    : first.state === 'window-open'
      ? [`sign-in window open on ${on}`, `A sign-in window for ${who} is open on ${on}. Sign in to claude.ai there, then close that whole window: the collector reads the account only after it is closed, within a minute.`, true, false]
      : first.state === 'reading'
        ? [`reading on ${on}…`, `The sign-in window on ${on} was closed; the collector reads the account within a minute.`, false, false]
        : first.state === 'wrong-account'
          ? [`other account on ${on}`, `The sign-in window on ${on} was signed in to another Claude account, not ${who}. Sign out of claude.ai there and sign in as ${who}.`, true, true]
          : first.state === 'blocked'
            ? [`blocked by claude.ai on ${on}`, `At ${when} claude.ai answered the reading on ${on} with its "Just a moment" browser check instead of the usage page. ${again} Opening the window, letting claude.ai show your chats there and closing it again may let the next reading through.`, true, true]
            : first.state === 'error'
              ? [`reading failed on ${on}`, `The reading on ${on} failed at ${when}. ${again} \`tokenmaxr claude-web list\` on ${on} says why.`, true, true]
              : first.state === 'not-signed-in'
                ? [`not signed in on ${on}`, `The sign-in window on ${on} was closed before claude.ai was signed in as ${who}.`, true, true]
                : first.state === 'signed-out'
                  ? ['sign in again', `${on}: signed out of claude.ai as ${who}.`, true, true]
                  : [`not read since ${DAY_MONTH.format(new Date(first.at))}`, `Last read on ${on} at ${READ_AT.format(new Date(first.at))}: is its collector running?`, true, true]
  // The row says only which sign-in is missing (owner direction 2026-12-07, as in the app: "sign in web"); how it
  // stands goes in the note.
  const tone = warn ? ' is-warn' : ''
  const where = `Sign in to claude.ai as ${who} in Chrome on any computer running tokenmaxr (0.4.59 or later, its remote debugging on): one sign-in on any machine counts, and its name then shows under the resets.`
  if (!SIGN_IN_LINKS) {
    const tip = `${why} ${where}`
    return <span className={`limits-reader${tone}`} title={tip} role="note" aria-label={tip}>sign in web</span>
  }
  const tip = `${why} Click to open claude.ai's sign-in in Chrome on this computer (tokenmaxr asks Chrome; Chrome asks before it opens tokenmaxr). ${where}`
  return <a className={`limits-reader is-link${tone}`} href={signInLink(account)} title={tip} aria-label={tip}>sign in web</a>
}

/** The machines a cell's figures come from, in small type under it (owner direction 2026-12-07, as in the app). */
function MachineNote({ on }: { on: string }) {
  if (!on) return null
  return <span className="limits-on" title={on}>{on}</span>
}

/** Where and when claude.ai was read for an account: "STUDIO 5 Dec, 07:36, MINI 5 Dec, 07:10". */
const readOn = (account: Account) =>
  account.readers.filter(r => r.state === 'ok').map(r => `${r.machine} ${READ_AT.format(new Date(r.at))}`).join(', ')

/**
 * A Claude account read from claude.ai that holds no unused reset says so (owner direction 2026-12-05: the sign-in
 * button went and nothing showed in its place, "we need to confirm that explicitly"), quietly, with where and when.
 */
function NoResets({ account }: { account: Account }) {
  if (account.provider !== 'anthropic' || !account.readers.some(r => r.state === 'ok')) return null
  const tip = `No unused limit resets on claude.ai · read on ${readOn(account)}`
  return <span className="limits-resets-none" title={tip} role="note" aria-label={tip}>no resets</span>
}

/**
 * A Claude account's resets as the app shows them (owner direction 2026-12-07: "the purple reset icon and the count,
 * and the green reset icon and the count. Purple is for Fable resets, green is for overall weekly resets ... not even
 * the word reset"): a purple ↻ and the Fable resets held, a green ↻ and every other kind together (the weekly one
 * with the rare full or 5-hour one), each kind and its use-by date on hover, the machines that read claude.ai in small
 * type under it; "sign in web" when no machine reads the account there.
 */
function ClaudeResets({ account, now }: { account: Account; now: number }) {
  const readers = account.readers.filter(r => r.state === 'ok')
  if (readers.length === 0) {
    return <span className="limits-resets-cell"><span className="limits-resets-group"><ReaderNote account={account} /></span></span>
  }
  const fable = account.resets.filter(held => /fable/i.test(held.kind))
  const rest = account.resets.filter(held => !/fable/i.test(held.kind))
  const sum = (list: typeof account.resets) => list.reduce((n, held) => n + held.count, 0)
  const atLeast = rest.some(held => held.atLeast)
  const first = account.resets.map(held => held.expiresAt).filter((at): at is number => at !== null).sort((a, b) => a - b)[0] ?? null
  const soon = first !== null && first - now < 2 * 86_400_000 ? ' is-soon' : ''
  const kinds = account.resets.map(held => [
    held.atLeast ? 'Claude Code reports an unused reset, not how many or of which kind' : `${held.count} ${held.kind || 'limit reset'}`,
    held.expiresAt !== null ? `use by ${RESET_DATE.format(new Date(held.expiresAt))}` : '',
  ].filter(Boolean).join(', ')).join(' · ')
  const page = RESET_PAGE[account.provider]
  const tip = [
    `Fable resets (purple) refill the Fable week; weekly resets (green) refill the whole week`,
    kinds || 'no unused limit resets',
    `read from claude.ai on ${readOn(account)}`,
    page ? `opens ${page.site}: be signed in there as ${account.email || 'this account'} to use one` : '',
  ].filter(Boolean).join(' · ')
  const icon = <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M13 8a5 5 0 1 1-1.5-3.6M13 2.5v3h-3" /></svg>
  const pair = (n: number, kind: string, plus = false) =>
    <span className={`limits-resets__${kind}${n === 0 && !plus ? ' is-zero' : ''}`}>{icon}<strong>{n}{plus ? '+' : ''}</strong></span>
  const body = <>{pair(sum(fable), 'fable')}{pair(sum(rest), 'week', atLeast)}</>
  return <span className="limits-resets-cell">
    <span className="limits-resets-group">
      {page
        ? <a className={`limits-resets is-pair${soon}`} href={page.url} target="_blank" rel="noreferrer noopener" title={tip} aria-label={tip}>{body}</a>
        : <span className={`limits-resets is-pair${soon}`} title={tip} role="img" aria-label={tip}>{body}</span>}
    </span>
    <MachineNote on={readers.map(r => r.machine).join(', ')} />
  </span>
}

function ResetsTag({ account, now }: { account: Account; now: number }) {
  const count = resetCount(account)
  const note = <ReaderNote account={account} />
  if (account.provider === 'anthropic') return <ClaudeResets account={account} now={now} />
  if (count === 0) return <span className="limits-resets-group">{note}<NoResets account={account} /></span>
  const first = account.resets[0].expiresAt
  // Claude Code records only that a reset is held, not how many: "1+".
  const atLeast = account.resets.some(held => held.atLeast)
  const kinds = account.resets.map(held => [
    held.atLeast ? 'Claude Code reports an unused reset, not how many or of which kind' : `${held.count} ${held.kind || 'limit reset'}`,
    held.expiresAt !== null ? `use by ${RESET_DATE.format(new Date(held.expiresAt))}` : '',
  ].filter(Boolean).join(', ')).join(' · ')
  const page = RESET_PAGE[account.provider]
  const tip = [
    atLeast ? `at least ${count} limit reset${count === 1 ? '' : 's'} available` : `${count} limit reset${count === 1 ? '' : 's'} available`,
    kinds,
    page ? `opens ${page.site}: be signed in there as ${account.email || 'this account'} to use one` : '',
    account.readers.some(r => r.state === 'ok') ? `read from claude.ai on ${readOn(account)}` : '',
  ].filter(Boolean).join(' · ')
  const soon = first !== null && first - now < 2 * 86_400_000 ? ' is-soon' : ''
  // Each kind by name when the source names them ("2 Fable · 1 Weekly", "2 Full resets"); else the count alone.
  const named = account.resets.map(held => ({ held, name: held.atLeast ? '' : held.kind.replace(/\s*resets?$/i, '').trim() }))
  const icon = <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M13 8a5 5 0 1 1-1.5-3.6M13 2.5v3h-3" /></svg>
  const body = named.every(({ name }) => name)
    ? <>{icon}{named.map(({ held, name }, i) => <span key={held.key}>{i > 0 && <span className="limits-resets__sep" aria-hidden="true">·</span>}<strong>{held.count}</strong> {name}</span>)}{named.length === 1 && ` reset${count === 1 ? '' : 's'}`}</>
    : <>{icon}<span><strong>{count}{atLeast ? '+' : ''}</strong> reset{count === 1 && !atLeast ? '' : 's'}</span></>
  // The button comes first so that, drawn right to left, it is the date that drops out when both do not fit.
  return <span className="limits-resets-group">
    {page
      ? <a className={`limits-resets${soon}`} href={page.url} target="_blank" rel="noreferrer noopener" title={tip} aria-label={tip}>{body}</a>
      : <span className={`limits-resets${soon}`} title={tip} role="img" aria-label={tip}>{body}</span>}
    {note}
    {first !== null && <span className={`limits-resets-by${soon}`} title={tip} aria-hidden="true">use by {DAY_MONTH.format(new Date(first))}</span>}
  </span>
}

/**
 * The plan's API credit: what is left, with the grant and its expiry on hover (owner direction 2026-12-03). What is
 * left comes from the Console (collector 0.4.49; owner direction 2026-12-06: "I want to know how much is left"); until
 * the collector's profile is signed in there, the month's amount shows with a link that opens the Console's sign-in.
 */
function CreditTag({ account }: { account: Account }) {
  const credit = account.credit
  if (!credit) {
    // A Claude account with no reading of its credit at all: the Console is where it is read.
    return account.provider === 'anthropic' && account.email
      ? <ConsoleSignIn account={account} why={`No machine's Chrome is signed in to the Claude Console (platform.claude.com) for this account, where what is left of the plan's API credit is read.`} />
      : null
  }
  const amount = money(credit.remaining, credit.currency)
  const date = (at: number | null) => at !== null ? RESET_DATE.format(new Date(at)) : ''
  // A monthly credit read from claude.ai's billing page is the month's amount, not what is left (owner report
  // 2026-12-05: "Billing has got the monthly credit dollar amount ... $200. Why doesn't that show in the UI?").
  const tip = credit.monthly
    ? [
        `API credit · ${amount} a month, from the plan`,
        credit.expiresAt !== null ? `next granted ${date(credit.expiresAt)}` : '',
        credit.consoleSignedOut ? 'what is left of it is on the Claude Console, which the collector is not signed in to' : '',
      ].filter(Boolean).join(' · ')
    : [
        `API credit · ${amount}${credit.total !== null ? ` of ${money(credit.total, credit.currency)}` : ''} left`,
        credit.expiresAt !== null ? `expires ${date(credit.expiresAt)}` : '',
        credit.plan ? `${money(credit.plan.amount, credit.currency)} a month from the plan${credit.plan.nextGrantAt !== null ? `, next granted ${date(credit.plan.nextGrantAt)}` : ''}` : '',
        `read ${READ_AT.format(new Date(credit.observedAt))}`,
      ].filter(Boolean).join(' · ')
  const tag = <span className={`limits-credit${credit.remaining === 0 ? ' is-spent' : ''}`} title={tip} role="img" aria-label={tip}>
    <span>API</span>{amount}{credit.monthly ? '/mo' : <span>left</span>}
  </span>
  if (!credit.consoleSignedOut) {
    return credit.machine ? <span className="limits-cell">{tag}<MachineNote on={credit.machine} /></span> : tag
  }
  return <ConsoleSignIn account={account} why={`What is left of the plan's ${amount} a month is only on the Claude Console (platform.claude.com), which no machine's Chrome is signed in to for this account.`} />
}

/**
 * The Console sign-in the API cell asks for (owner direction 2026-12-07: "on the column where you show APIs, if I'm not
 * signed in, you need to say sign in console"): one sign-in in Chrome on any machine counts.
 */
function ConsoleSignIn({ account, why }: { account: Account; why: string }) {
  const who = account.email || 'this account'
  const where = `Sign in to the Console as ${who} in Chrome on any computer running tokenmaxr (0.4.59 or later, its remote debugging on): what is left then shows here within minutes, with that machine's name under it.`
  if (!SIGN_IN_LINKS || !account.acct) {
    const tip = `${why} ${where}`
    return <span className="limits-reader" title={tip} role="note" aria-label={tip}>sign in console</span>
  }
  const tip = `${why} Click to open the Console's sign-in in Chrome on this computer (Chrome asks before it opens tokenmaxr). ${where}`
  return <a className="limits-reader is-link" href={consoleLink(account)} title={tip} aria-label={tip}>sign in console</a>
}

const emailClass = (account: Account) => `limits-line__email${account.payer?.retired ? ' is-retired' : ''}`

/** A click anywhere on a row that is not a control opens or closes its projects (owner direction 2026-11-02). */
function rowToggle(onToggle: () => void) {
  return (event: React.MouseEvent<HTMLElement>) => {
    if ((event.target as Element).closest('input, label, button, a')) return
    if (window.getSelection()?.toString()) return
    onToggle()
  }
}

/** The square plus at the start of a row that opens its projects; a minus while open (owner direction 2026-11-02). */
function ProjectToggle({ expanded, panelId, name, onToggle }: { expanded: boolean; panelId: string; name: string; onToggle: () => void }) {
  return (
    <button type="button" className="limits-toggle" aria-expanded={expanded} aria-controls={panelId}
      aria-label={`${expanded ? 'Hide' : 'Show'} projects for ${name}`} title={expanded ? 'Hide projects' : 'Show projects'} onClick={onToggle}>
      <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false">
        <path className="limits-toggle__h" d="M3.5 8h9" />
        <path className="limits-toggle__v" d="M8 3.5v9" />
      </svg>
    </button>
  )
}

/** One dense line, like Other's: the projects toggle, identity and its notes,
 * the available-quota gauge, then the weekly reset countdown. */
function AccountLine({ account, now, onTrack, expansion }: { account: Account; now: number; onTrack: (account: Account, tracked: boolean) => void; expansion: ProjectExpansionProps }) {
  const [expanded, setExpanded] = useState(false)
  const panelId = useId()
  const supportsProjects = expansion.usage.supported
  const week = weeklyMeter(account)
  const observedAt = week?.observedAt ?? account.observedAt
  const oldReading = now - observedAt >= 86_400_000
  return (
    <li className={`limits-account${week?.full ? ' is-full' : ''}`}>
      <div className={`limits-line${supportsProjects ? ' has-toggle' : ''}`} onClick={supportsProjects ? rowToggle(() => setExpanded(value => !value)) : undefined}>
        {supportsProjects && <ProjectToggle expanded={expanded} panelId={panelId} name={account.label ? accountName(account) : 'unknown account'} onToggle={() => setExpanded(value => !value)} />}
        <div className="limits-line__who">
        <span className="limits-track">
          <input type="checkbox" checked onChange={() => onTrack(account, false)} aria-label={`Track ${account.tool} ${account.label ? accountName(account) : 'unknown account'}`} />
          <AccountActivityGear account={account} activity={expansion.activity} now={now} mock={expansion.mock} />
          <span className={emailClass(account)} title={accountName(account)}>{account.email || 'Unknown account'}</span>
        </span>
        <PayerTag account={account} />
        <span className="limits-plan">{account.plan || 'Plan unavailable'}</span>
        <CreditTag account={account} />
        <OrgName account={account} />
        <span className={`limits-reading${oldReading ? ' is-old' : ''}`} title={`Reading from ${FULL_DATE.format(new Date(observedAt))}`}>
          read {ago(observedAt, now)}
        </span>
        {week?.passedAt !== undefined && <span className="limits-fresh" title={`The weekly reset the last reading named passed at ${FULL_DATE.format(new Date(week.passedAt))}: a full week since`}>
          reset {RESET_DATE.format(new Date(Math.round(week.passedAt / 60_000) * 60_000))} · full
        </span>}
        {week?.detail && <span className="limits-line__detail">{week.detail}</span>}
        <ResetsTag account={account} now={now} />
      </div>
      {week ? <>
        <WeeklyBar meter={week} label={accountName(account)} trailing={account.provider === 'anthropic' ? <ScopeBattery account={account} week={week} /> : undefined} />
        <LimitedFor meter={account.blockedBy?.window === 'session' ? account.blockedBy : undefined} now={now} />
        <ResetCountdown meter={week} now={now} />
      </> : <div className="limits-no-reading">{account.week?.lapsed ? 'Reset passed · awaiting a new reading' : 'No weekly reading available'}</div>}
      </div>
      {supportsProjects && expanded && <div id={panelId} className="limits-projects" role="region" aria-label={`Project usage for ${accountName(account)}`}>
        <AccountProjects accountKey={account.key} resetsAt={account.week?.resetsAt} {...expansion} />
      </div>}
    </li>
  )
}

/** One box per tool (Claude, Codex, …), its accounts one line each. */
function ProviderBox({ tool, accounts, now, onTrack, expansion }: { tool: string; accounts: Account[]; now: number; onTrack: (account: Account, tracked: boolean) => void; expansion: ProjectExpansionProps }) {
  return (
    <section className="limits-box" aria-label={tool}>
      <header className="limits-box__head">
        <h2 className="limits-box__title">{tool}</h2>
      </header>
      <ul className="limits-lines">
        {sortByAvailability(accounts).map((account) => (
          <AccountLine key={account.key} account={account} now={now} onTrack={onTrack} expansion={expansion} />
        ))}
      </ul>
    </section>
  )
}

function OtherAccountLine({ account, now, onTrack, expansion }: { account: Account; now: number; onTrack: (account: Account, tracked: boolean) => void; expansion: ProjectExpansionProps }) {
  const [expanded, setExpanded] = useState(false)
  const panelId = useId()
  const supportsProjects = expansion.usage.supported
  return <li>
    <div className={`limits-unmetered__line${supportsProjects ? ' has-toggle' : ''}`} onClick={supportsProjects ? rowToggle(() => setExpanded(value => !value)) : undefined}>
      {supportsProjects && <ProjectToggle expanded={expanded} panelId={panelId} name={account.label ? accountName(account) : 'unknown account'} onToggle={() => setExpanded(value => !value)} />}
      <span className="limits-track">
        <input type="checkbox" checked={false} onChange={() => onTrack(account, true)} aria-label={`Track ${account.tool} ${account.label ? accountName(account) : 'unknown account'}`} />
        <span className="limits-unmetered__tool">{account.tool}</span>
        <span className={emailClass(account)} title={accountName(account)}>{account.email || 'Unknown account'}</span>
      </span>
      <PayerTag account={account} />
      <span className="limits-plan">{account.plan || 'Plan unavailable'}</span>
      <CreditTag account={account} />
      <OrgName account={account} />
      <ResetsTag account={account} now={now} />
      <span className="limits-unmetered__reason">{weeklyMeter(account) ? 'Not tracked' : account.week?.lapsed ? 'Awaiting a new reading' : 'No weekly reading'}</span>
    </div>
    {supportsProjects && expanded && <div id={panelId} className="limits-projects" role="region" aria-label={`Project usage for ${accountName(account)}`}>
      <AccountProjects accountKey={account.key} resetsAt={account.week?.resetsAt} {...expansion} />
    </div>}
  </li>
}

function OtherAccounts({ accounts, now, onTrack, expansion }: { accounts: Account[]; now: number; onTrack: (account: Account, tracked: boolean) => void; expansion: ProjectExpansionProps }) {
  return (
    <details className="limits-unmetered">
      <summary>Other <span className="limits-unmetered__count">{accounts.length}</span></summary>
      <p className="limits-unmetered__hint">Tick an account to track it above.</p>
      <ul className="limits-lines">
        {accounts.map(account => <OtherAccountLine key={account.key} account={account} now={now} onTrack={onTrack} expansion={expansion} />)}
      </ul>
    </details>
  )
}

const LimitsPage = () => {
  const [searchParams] = useSearchParams()
  const mock = searchParams.get('mock') === '1'
  const site = useTokensSite()
  const owner = site.useOwner()
  const [reloadKey, setReloadKey] = useState(0)
  const { load, refreshing } = useLimits(mock, reloadKey, owner.key)

  const items = load.status === 'ok' || load.status === 'error' ? load.items : undefined
  const now = useNow()
  const prefs = site.prefs ?? LOCAL_PREFS
  const planLabels = usePlanLabels(prefs)
  const accounts = useMemo(() => (items ? buildAccounts(items, now, planLabels) : []), [items, now, planLabels])
  const { choices, setTracked, saveFailed } = useTracking(accounts, mock, prefs)
  const usage = useProjectUsage(accounts, mock, reloadKey, owner.key)
  const activity = useActivity(mock, accounts, reloadKey, owner.key)
  const expansion: ProjectExpansionProps = { mock, usage, activity }
  const isTracked = (account: Account) => trackedChoice(choices, account)
  const tracked = accounts.filter(isTracked)
  const other = accounts.filter(account => !isTracked(account))
  // Accounts arrive in provider order, so the boxes keep it.
  const byTool = useMemo(() => {
    const groups = new Map<string, Account[]>()
    for (const a of accounts.filter(account => trackedChoice(choices, account))) groups.set(a.tool, [...(groups.get(a.tool) ?? []), a])
    return [...groups]
  }, [accounts, choices])

  const crumbs = [{ label: 'tokens', to: site.home }, { label: 'agents' }]
  const gate = site.agentsGate
  const forbidden = load.status === 'forbidden' && owner.status !== 'visitor'
  if (owner.status === 'visitor' || load.status === 'unauthorized' || load.status === 'forbidden') return (
    <TokensShell crumbs={crumbs}>
      <AuthGate title={forbidden ? gate.forbiddenTitle : gate.title} description={gate.description} forbidden={forbidden} hint={gate.hint}>
        {gate.SignIn && !forbidden ? <gate.SignIn /> : undefined}
      </AuthGate>
    </TokensShell>
  )

  return (
    <TokensShell crumbs={crumbs} className="agents-gh limits-page">
      {mock && (
        <div className="agents-testdata" role="status">
          Test data: every account on this page is synthetic, for previewing the layout. None of it is real.
        </div>
      )}
      <ActivityGearDefs />

      <div className={`${site.sheet ? 'agents-panel ' : ''}agents-sheet`}>
        <div className="agents-sheet__scroll">
          {(load.status === 'loading' || (refreshing && !items)) && <LoadingIndicator label={owner.status === 'checking' ? 'Checking your sign-in' : 'Loading weekly quota'} quiet />}

          {items && (
            <>
              <div className="limits-top">
                <div aria-live="polite">
                  <h1 className="limits-headline">
                    Weekly quota
                  </h1>
                </div>
                <button type="button" className="agents-btn" disabled={refreshing} onClick={() => setReloadKey((key) => key + 1)}>
                  {refreshing ? <LoadingIndicator label="Refreshing" inline quiet /> : 'Refresh'}
                </button>
              </div>

              {load.status === 'error' && (
                <div className="agents-notice" role="alert">
                  <p>Showing the last good meters. {load.message}</p>
                </div>
              )}
              {saveFailed && <p className="agents-notice" role="status">Your selection could not be saved in this browser.</p>}
              {accounts.length === 0 ? (
                <p className="agents-empty">No accounts yet. The collector reports each signed-in tool’s plan and meters.</p>
              ) : (
                <div className="limits-boxes">
                  {byTool.map(([tool, list]) => (
                    <ProviderBox key={tool} tool={tool} accounts={list} now={now} onTrack={setTracked} expansion={expansion} />
                  ))}
                </div>
              )}
              {accounts.length > 0 && tracked.length === 0 && <p className="limits-sub">Choose accounts from Other to track their weekly quota.</p>}
              {other.length > 0 && <OtherAccounts accounts={other} now={now} onTrack={setTracked} expansion={expansion} />}
            </>
          )}

          {load.status === 'error' && !items && !refreshing && (
            <div className="agents-notice" role="alert">
              <p>{load.message}</p>
              <button type="button" className="agents-btn" onClick={() => setReloadKey((key) => key + 1)}>
                Try again
              </button>
            </div>
          )}
        </div>
      </div>

      <footer className="agents-foot">
        <span>Times in {TIME_ZONE}</span>
        <span> · </span>
        <Link to={site.home}>Token usage</Link>
      </footer>
    </TokensShell>
  )
}

export default LimitsPage
