// /agents: one card per provider account from GET /api/limits (SPEC "Limit snapshots"). Pure, so it is tested
// without a browser. Run: node --experimental-strip-types src/components/agents/limits.test.ts
import type { Provider } from './types'

/** One plan window as the tool last wrote it. */
export interface LimitRow {
  /** Client-resolved identity: a verified adapter has named this account ID. */
  identityAcct?: boolean
  quotaSource?: 'account-api' | 'login-timeline'
  id: string
  provider: Provider
  source: string
  acct: string
  acctQ: string
  plan?: string
  /**
   * session (the 5-hour window), week, extra, plan, or another short token the tool used. Two are not meters:
   * resets (limit resets the account holds: count, kind in scope, first expiry in resetsAt) and credit (the API
   * credit that comes with a plan: remaining and total, expiry in resetsAt).
   */
  window: string
  /** A model the window is limited to, e.g. "Fable". */
  scope?: string
  /** Organisation name. */
  name?: string
  /** Account email (owner-only read). */
  label?: string
  detail?: string
  usedPercent?: number
  resetsAt?: string | null
  /** window "resets": how many unused limit resets the account holds. */
  count?: number
  /** window "credit": what is left and what was granted, in the currency's minor units (cents). */
  remaining?: number
  total?: number
  /** window "credit": ISO 4217 code, e.g. USD. */
  currency?: string
  observedAt: string
  /** ok, full or disabled. Older collectors also wrote "paused" for any limit Claude did not lead with: ignored. */
  status?: string
  /** Hashed organisation (Claude). Absent from older collectors and other providers. */
  org?: string
  /** team, enterprise or personal: one Claude login can be a Team seat and a personal organisation, two accounts. */
  orgKind?: string
  /** Who pays for the account (owner-only): a short code such as ACME; retired payers' accounts are winding down. */
  payer?: Payer
}

export interface Payer { code: string; name: string; retired?: boolean; /** No payer named yet: the code is ???. */ unknown?: boolean }

/** A source refused the owner's limits: 401 not signed in (or locked), 403 not the owner (or the wrong key). */
export class LimitsDenied extends Error {
  readonly status: 401 | 403

  constructor(status: 401 | 403) {
    super(status === 401 ? 'Sign-in required.' : 'Not the owner.')
    this.name = 'LimitsDenied'
    this.status = status
  }
}

export const TOOL_LABEL: Record<string, string> = {
  'claude-code': 'Claude',
  codex: 'Codex',
  'grok-cli': 'Grok',
  cursor: 'Cursor',
  'gemini-cli': 'Gemini',
  antigravity: 'Antigravity',
}

const PROVIDER_ORDER: Provider[] = ['anthropic', 'openai', 'xai', 'cursor', 'google']

export interface Meter {
  key: string
  window: string
  scope?: string
  detail?: string
  /** Percent used at the reading; null when the tool wrote none. */
  used: number | null
  resetsAt: number | null
  observedAt: number
  /** The window has reset since the reading, so the reading no longer says how much is used. */
  lapsed: boolean
  /** Used up and not reset yet. */
  full: boolean
  /**
   * A weekly reset the reading named has passed (owner direction 2026-10-11): the week starts again full, so the meter
   * reads 0% used, resetsAt is the next reset (the passed one a whole number of weeks on) and passedAt is the one that
   * passed. The next reading replaces the projection.
   */
  passedAt?: number
}

export type AccountState = 'ready' | 'blocked' | 'unknown'

/**
 * Limit resets an account holds and has not used: the provider hands them out now and then, and one refills a limit
 * when the owner chooses (Claude's limit resets, Codex's banked resets). One entry per kind.
 */
export interface HeldResets {
  key: string
  /** What it refills as the provider names it ("Full reset", "Weekly", "Fable"); '' when it gave no name. */
  kind: string
  count: number
  /** The reader knows only that one or more is held, not how many (status "some": Claude Code's own record). */
  atLeast: boolean
  /** When the first of them expires; null when the provider gave no date. */
  expiresAt: number | null
  observedAt: number
}

/** The API credit that comes with a plan (Claude: a monthly credit on the linked Console organisation). */
export interface ApiCredit {
  key: string
  /** Minor units (cents). */
  remaining: number
  total: number | null
  currency: string
  /** Unused credit lapses then; the next one is granted. */
  expiresAt: number | null
  observedAt: number
  /**
   * The plan's monthly credit as claude.ai's billing page shows it (scope "monthly", collector 0.4.44): remaining is
   * the month's amount, not what is left of it (the Console keeps that), and expiresAt the next grant.
   */
  monthly: boolean
  /**
   * Monthly, and the collector's profile for the account is not signed in to the Console, so what is left is not
   * known (status "console-signed-out", collector 0.4.49): the page offers the Console sign-in (consoleLink).
   */
  consoleSignedOut: boolean
  /**
   * The machine whose Chrome is signed in to the Console and said what is left (the "left" row's detail, collector
   * 0.4.59); "" for the monthly amount or an older collector's reading.
   */
  machine: string
  /**
   * What is left as the Console says it (scope "left", collector 0.4.49; owner direction 2026-12-06: "I want to know
   * how much is left"): the plan's monthly amount and its next grant, when known.
   */
  plan?: { amount: number; nextGrantAt: number | null }
}

export interface Account {
  key: string
  /** Any reliably attributed snapshot can identify project usage, even without a quota. */
  projectMeterId?: string
  provider: Provider
  tool: string
  email: string
  plan: string
  org: string
  /** team, enterprise or personal; '' for rows from before the collector reported organisations. */
  orgKind: string
  /** The hashed organisation ('' when unknown): a Team or Enterprise organisation's identity, stable across renames. */
  orgId: string
  /** Provider and email (else acct or source): the account's identity before organisations were reported. */
  identity: string
  /** "email · plan", or "email · organisation" without a plan: what tells two accounts of one email apart. */
  label: string
  /** The unscoped 5-hour and weekly windows. */
  session?: Meter
  week?: Meter
  /** Model-scoped windows, e.g. a week limited to one model. */
  scoped: Meter[]
  /** Pay-as-you-go credits past the plan, when the tool reports them. */
  extra?: { enabled: boolean; detail: string }
  /** Unused limit resets it holds, soonest expiry first; empty when none (or none reported). */
  resets: HeldResets[]
  /** The machines that read its resets from the provider's website (Claude), best first; empty when none does. */
  readers: ResetReader[]
  /** Its plan's API credit, while it has not expired. */
  credit?: ApiCredit
  observedAt: number
  state: AccountState
  /** Blocked: the window that blocks (the one that comes back last). */
  blockedBy?: Meter
  /** Who pays for it, when the owner has said. */
  payer?: Payer
  /** The hashed account ('' when unknown): matches the account's usage, e.g. its live activity. */
  acct: string
}

/** How hard an account is working right now (GET /api/limits/activity, refreshed every minute). */
export interface AccountActivity {
  provider: string
  acct: string
  /** Sessions with usage in the last ten minutes. */
  sessions: number
  tokensPerMin: number
  lastActiveAt: string
}

export type ActivityLevel = 'asleep' | 'idling' | 'low' | 'medium' | 'redline'

/**
 * The activity gear's reading (ActivityGear.tsx): asleep (nothing for 30 minutes or more), idling (used in the last
 * 30 minutes, nothing in the last ten), low (one session), medium (two or three), redline (four or more). `load`
 * sets how fast the gear turns, 0 to 5: the session count, nudged up to most of a step by tokens per minute.
 */
export function activityReading(a: AccountActivity | undefined, now: number): { level: ActivityLevel; load: number; tip: string } {
  const last = a ? Date.parse(a.lastActiveAt) : NaN
  const ago = Number.isFinite(last) ? now - last : Infinity
  if (!a || a.sessions === 0) {
    const mins = Math.round(ago / 60_000)
    const when = !Number.isFinite(ago) ? '' : mins < 60 ? `${Math.max(1, mins)} min ago` : `${Math.round(mins / 60)} h ago`
    if (ago < 30 * 60_000) return { level: 'idling', load: 0.35, tip: `Idling · last used ${when}` }
    return { level: 'asleep', load: 0, tip: when ? `Asleep · last used ${when}` : 'Asleep · not used in the last 6 hours' }
  }
  const s = a.sessions
  const level: ActivityLevel = s >= 4 ? 'redline' : s >= 2 ? 'medium' : 'low'
  const nudge = Math.min(0.9, Math.max(0, a.tokensPerMin / 40_000))
  const rate = a.tokensPerMin >= 1000 ? `${Math.round(a.tokensPerMin / 1000)}k tokens/min` : `${a.tokensPerMin} tokens/min`
  return { level, load: Math.min(5, s + nudge), tip: `${s} session${s === 1 ? '' : 's'} active · ${rate}${level === 'redline' ? ' · redline' : ''}` }
}

/** The key an activity gear reads its activity by ('' when the account is unknown). Test data keys by account. */
export function activityKey(account: Account, mock = false): string {
  const acct = account.acct || (mock ? account.key : '')
  return acct ? `${account.provider}|${acct}` : ''
}

/** Test data for ?mock=1: the mock accounts spread across every level. */
export function mockActivity(accounts: Account[], now: number): Map<string, AccountActivity> {
  const patterns: [number, number, number][] = [[0, 0, 3 * 3_600_000], [3, 61_000, 0], [1, 18_000, 0], [5, 140_000, 0], [0, 0, 12 * 60_000], [2, 9_000, 0]]
  return new Map(accounts.map((account, i) => {
    const [sessions, tokensPerMin, ago] = patterns[i % patterns.length]
    const key = activityKey(account, true)
    return [key, { provider: account.provider, acct: key.slice(account.provider.length + 1), sessions, tokensPerMin, lastActiveAt: new Date(now - ago - 30_000).toISOString() }]
  }))
}

function time(iso?: string | null): number | null {
  // API timestamps carry a timezone; never interpret a zone-less value in the viewer's timezone.
  if (!iso || !/(?:Z|[+-]\d{2}:\d{2})$/i.test(iso)) return null
  const ms = new Date(iso).getTime()
  return Number.isFinite(ms) ? ms : null
}

/**
 * How long a window lasts, by source and window, for a reading that never said when it resets: only where the
 * length is known (Claude Code's 5-hour session and 7-day week). Codex maps windows of other lengths to the same
 * names, so its readings are left alone.
 */
const WEEK_MS = 7 * 86_400_000
const WINDOW_MS: Record<string, number> = {
  'claude-code|session': 5 * 3_600_000,
  'claude-code|week': WEEK_MS,
  'antigravity|session': 5 * 3_600_000,
  'antigravity|week': WEEK_MS,
}

function toMeter(row: LimitRow, now: number): Meter {
  const used = typeof row.usedPercent === 'number' && Number.isFinite(row.usedPercent) && row.usedPercent >= 0 && row.usedPercent <= 100 ? row.usedPercent : null
  const resetsAt = time(row.resetsAt)
  const observedAt = time(row.observedAt) ?? 0
  // Without a reset time, a window has certainly reset once a whole window has passed since the reading:
  // otherwise a full meter would block ("Temporarily limited") for ever.
  const windowKey = `${row.source}|${row.window}`
  const length = Object.hasOwn(WINDOW_MS, windowKey) ? WINDOW_MS[windowKey] : undefined
  const lapsed = resetsAt !== null ? resetsAt <= now : length !== undefined && observedAt > 0 && observedAt + length <= now
  // Only the tool's own word blocks: Claude reports a rounded 100 while still answering, so the percentage never does.
  const hit = row.status === 'full'
  if (lapsed && row.window === 'week' && resetsAt !== null && observedAt > 0) {
    const next = resetsAt + Math.max(1, Math.ceil((now - resetsAt + 1) / WEEK_MS)) * WEEK_MS
    return {
      key: row.id, window: row.window, scope: row.scope || undefined, detail: row.detail || undefined,
      used: 0, resetsAt: next, observedAt, lapsed: false, full: false, passedAt: resetsAt,
    }
  }
  return {
    key: row.id,
    window: row.window,
    scope: row.scope || undefined,
    detail: row.detail || undefined,
    used,
    resetsAt,
    observedAt,
    lapsed,
    full: hit && !lapsed && observedAt > 0,
  }
}

function currentMeter(meter?: Meter): meter is Meter & { used: number } {
  return !!meter && meter.used !== null && Number.isFinite(meter.used) && meter.used >= 0 && meter.used <= 100 &&
    !meter.lapsed && Number.isFinite(meter.observedAt) && meter.observedAt > 0
}

/** Only a usable unscoped weekly reading belongs in the weekly capacity comparison. Zero is valid. */
export function weeklyMeter(account: Account): (Meter & { used: number }) | undefined {
  return currentMeter(account.week) ? account.week : undefined
}

/**
 * An account's model-scoped weekly windows (Claude's Fable week, owner direction 2026-11-28): each with a current
 * reading, or lapsed (its reset has passed since the reading: the window is full again until a new one).
 */
export function scopedWeekMeters(account: Account): { meter: Meter; current: (Meter & { used: number }) | undefined }[] {
  return account.scoped
    .filter(m => m.window === 'week' && !!m.scope && (currentMeter(m) || m.lapsed))
    .map(m => ({ meter: m, current: currentMeter(m) ? m : undefined }))
}

/** The share of the weekly quota still available, 0-100 (0 once the week is full). */
export function availablePercent(meter: Meter & { used: number }): number {
  return meter.full ? 0 : 100 - Math.min(100, Math.max(0, meter.used))
}

/**
 * The reset countdown always to the minute, with no zero days, so a reset a few hours away reads as soon:
 * "2d 6h 12m", "6h 29m", "29m" (owner direction 2026-10-11).
 */
export function resetClock(ms: number): { value: number; unit: 'd' | 'h' | 'm' }[] {
  if (!Number.isFinite(ms)) return []
  const m = Math.max(0, Math.ceil(ms / 60_000))
  const d = Math.floor(m / 1440)
  const h = Math.floor((m % 1440) / 60)
  const parts: { value: number; unit: 'd' | 'h' | 'm' }[] = []
  if (d) parts.push({ value: d, unit: 'd' })
  if (d || h) parts.push({ value: h, unit: 'h' })
  parts.push({ value: m % 60, unit: 'm' })
  return parts
}

/**
 * A provider's accounts most usable first (owner direction 2026-10-11): those with quota left, most available first
 * (a week whose reset has passed is full); then those with none left, soonest reset first; then those without a
 * weekly reading.
 */
export function sortByAvailability(accounts: Account[]): Account[] {
  const rank = (a: Account) => {
    const week = weeklyMeter(a)
    if (!week) return { group: 2, key: 0 }
    const left = availablePercent(week)
    if (left > 0) return { group: 0, key: -left }
    return { group: 1, key: week.resetsAt ?? Number.MAX_SAFE_INTEGER }
  }
  return accounts
    .map((account, i) => ({ account, i, r: rank(account) }))
    .sort((x, y) => x.r.group - y.r.group || x.r.key - y.r.key || x.i - y.i)
    .map((x) => x.account)
}

/** Browser-local choices; both true and false are explicit, durable decisions. */
export type AccountTracking = Record<string, boolean>

/** Owner-supplied, browser-local clarifications, bound to the source label they clarify. */
export type AccountPlanOverrides = Record<string, { name: string; reportedPlan: string }>

/** A Team or Enterprise organisation is named in an account's identity; a personal one is the person's own. */
function namedKind(kind: string): boolean {
  return kind === 'team' || kind === 'enterprise'
}

/** A Team or Enterprise organisation's identity in keys: its hash, else (older rows) its name. */
function orgIdentity(account: Pick<Account, 'orgId' | 'org'>): string {
  return account.orgId || account.org.trim().toLowerCase()
}

/**
 * No machine, plan, row ID or meter timestamp is part of an account's tracking identity. The organisation's kind
 * (and a Team or Enterprise organisation's hash) is: one email can be a Team seat and a personal plan.
 */
export function accountTrackingKey(account: Account): string {
  const email = account.email.trim().toLowerCase()
  if (account.identity.startsWith(`${account.provider}|account:`)) return JSON.stringify([account.provider, 'account', account.key])
  const base = [account.provider, email ? 'email' : 'account', email || account.key]
  if (!email || !account.orgKind) return JSON.stringify(base)
  const org = namedKind(account.orgKind) ? orgIdentity(account) : ''
  return JSON.stringify(org ? [...base, account.orgKind, org] : [...base, account.orgKind])
}

/**
 * Keys a choice may have been saved under before, newest first: a Team or Enterprise organisation by name (before
 * its hash was used), then the email alone (before organisations were reported), or for an account with no email
 * its pre-organisation identity.
 */
function earlierTrackingKeys(account: Account): string[] {
  if (account.identity.startsWith(`${account.provider}|account:`) && account.email) {
    return [JSON.stringify([account.provider, 'email', account.email.trim().toLowerCase()])]
  }
  if (!account.orgKind) return []
  const email = account.email.trim().toLowerCase()
  if (!email) return [JSON.stringify([account.provider, 'account', account.identity])]
  const keys: string[] = []
  const name = account.org.trim().toLowerCase()
  if (namedKind(account.orgKind) && name && account.orgId) keys.push(JSON.stringify([account.provider, 'email', email, account.orgKind, name]))
  keys.push(JSON.stringify([account.provider, 'email', email]))
  return keys
}

/** A saved choice: under today's key, else under an earlier one (earlierTrackingKeys). */
function saved<T>(store: Record<string, T>, account: Account): T | undefined {
  for (const key of [accountTrackingKey(account), ...earlierTrackingKeys(account)]) {
    if (Object.hasOwn(store, key)) return store[key]
  }
  return undefined
}

/** What a screen reader names an account by: its label, and a Team or Enterprise organisation's name. */
export function accountName(account: Account): string {
  const org = namedKind(account.orgKind) && account.org && !account.label.includes(account.org) ? account.org : ''
  return [account.label || account.tool, org].filter(Boolean).join(' · ')
}

/**
 * Whether an account is tracked: the saved choice (see saved), else tracked. A new account always lands in its
 * provider's box (owner direction 2026-11-02): right after a login switch the collector reports the plan before its
 * first weekly reading, and that moment must not decide where the account lives.
 */
export function trackedChoice(choices: AccountTracking, account: Account): boolean {
  const choice = saved(choices, account)
  return typeof choice === 'boolean' ? choice : true
}

/** Recover valid choices from storage, without treating malformed entries as unchecked accounts. */
export function parseTracking(raw: string | null): AccountTracking {
  if (!raw) return {}
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    return Object.fromEntries(Object.entries(parsed).filter(([key, value]) => key.length > 0 && typeof value === 'boolean'))
  } catch { return {} }
}

/** No account-specific identities or plan guesses are bundled with the application. */
export function parsePlanOverrides(raw: string | null): AccountPlanOverrides {
  if (!raw) return {}
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    const entries: [string, { name: string; reportedPlan: string }][] = []
    for (const [key, value] of Object.entries(parsed)) {
      if (!key || !value || typeof value !== 'object' || Array.isArray(value)) continue
      const { name, reportedPlan } = value as Record<string, unknown>
      if (typeof name !== 'string' || typeof reportedPlan !== 'string' || !name.trim() ||
        name.length > 80 || reportedPlan.length > 80 || [...name + reportedPlan].some(char => char.charCodeAt(0) < 32 || char.charCodeAt(0) === 127)) continue
      entries.push([key, { name: name.trim(), reportedPlan: reportedPlan.trim() }])
    }
    return Object.fromEntries(entries)
  } catch { return {} }
}

/**
 * Set defaults once, so every account has an explicit, durable choice. A later lapse, refresh, or temporary
 * disappearance never changes a saved choice. A choice saved under an earlier key (the email alone, before
 * organisations were reported) carries over to each of its organisations' accounts, and stays, for older pages.
 */
export function initializeTracking(accounts: Account[], choices: AccountTracking): AccountTracking {
  let result = choices
  for (const account of accounts) {
    const key = accountTrackingKey(account)
    if (Object.hasOwn(result, key) && typeof result[key] === 'boolean') continue
    if (result === choices) result = { ...choices }
    result[key] = trackedChoice(choices, account)
  }
  return result
}

/** The newest reading of a window. */
function newest(meters: Meter[]): Meter | undefined {
  return meters.reduce<Meter | undefined>((best, m) => (!best || m.observedAt > best.observedAt ? m : best), undefined)
}

/** An internal tier code (default_raven) names no plan. */
function planName(plan?: string): string {
  const p = (plan || '').trim()
  return p.toLowerCase().startsWith('default_') ? '' : p
}

/** The newest row of a list, by reading time. */
function newestRow(rows: LimitRow[]): LimitRow | undefined {
  return rows.reduce<LimitRow | undefined>((best, r) => (!best || (time(r.observedAt) ?? 0) > (time(best.observedAt) ?? 0) ? r : best), undefined)
}

/** Windows that are not meters: they never become a gauge or block an account. */
const SIDE_WINDOWS = new Set(['plan', 'extra', 'resets', 'credit'])

/**
 * The newest reading of each kind of reset, leaving out kinds with none left and ones that have expired. A reading
 * that only says "one or more" (Claude Code's own record) gives way to an exact list (the Claude website's, which
 * names each kind), whichever is newer: the list is what the provider's own page shows.
 */
function heldResets(rows: LimitRow[], now: number): HeldResets[] {
  const byKind = new Map<string, LimitRow>()
  const exact = rows.some((row) => row.window === 'resets' && row.status !== 'some' && row.status !== 'removed' && (row.scope || '').trim() !== '')
  for (const row of rows) {
    if (row.window !== 'resets' || row.scope === READER_SCOPE || (exact && row.status === 'some')) continue
    const kind = (row.scope || '').trim()
    const held = byKind.get(kind)
    if (!held || (time(row.observedAt) ?? 0) > (time(held.observedAt) ?? 0)) byKind.set(kind, row)
  }
  return [...byKind]
    .map(([kind, row]) => ({
      key: row.id,
      // Codex names its resets in detail ("Full reset"); a snapshot that sorts them by kind uses scope.
      kind: kind || (row.detail || '').trim(),
      atLeast: row.status === 'some',
      count: typeof row.count === 'number' && Number.isInteger(row.count) && row.count > 0 ? row.count : 0,
      expiresAt: time(row.resetsAt),
      observedAt: time(row.observedAt) ?? 0,
    }))
    .filter((held) => held.count > 0 && (held.expiresAt === null || held.expiresAt > now))
    .sort((a, b) => (a.expiresAt ?? Infinity) - (b.expiresAt ?? Infinity) || a.kind.localeCompare(b.kind))
}

/**
 * A machine that reads an account's limit resets from the Claude website (a collector's own browser profile signed
 * in to it): its "resets" row with scope "reader", the machine's label in detail, and its last attempt's outcome in
 * status. ok: read within READER_STALE_MS; signed-out: the profile's sign-in has lapsed; stale: no attempt for longer
 * (the machine is off, or its collector stopped). A machine that no longer reads it says "removed" and is left out.
 * Since collector 0.4.38 a sign-in started from this page's button says, until it reads the line, how it stands
 * (owner report 2026-12-05: signed in, refreshed, and the line still said "sign in", with no way to see why):
 * window-open (the reading waits for the window to be closed), reading (closed, about to be read), wrong-account
 * (signed in to another account), blocked (claude.ai answered the reading with its "Just a moment" browser check),
 * error (another failure), not-signed-in (closed before claude.ai was signed in). A status no collector sends yet
 * counts as error.
 */
export type ReaderState = 'ok' | 'window-open' | 'reading' | 'wrong-account' | 'blocked' | 'error' | 'not-signed-in' | 'signed-out' | 'stale'

export interface ResetReader {
  machine: string
  state: ReaderState
  at: number
}

/** The reader states, the one that says most about an account first. */
const READER_RANK: Record<ReaderState, number> = {
  ok: 0, 'window-open': 1, reading: 2, 'wrong-account': 3, blocked: 4, error: 5, 'not-signed-in': 6, 'signed-out': 7, stale: 8,
}

/** A reader reads hourly; three hours without an attempt means it has stopped. */
export const READER_STALE_MS = 3 * 60 * 60 * 1000
export const READER_SCOPE = 'reader'

function resetReaders(rows: LimitRow[], now: number): ResetReader[] {
  const byMachine = new Map<string, LimitRow>()
  for (const row of rows) {
    if (row.window !== 'resets' || row.scope !== READER_SCOPE) continue
    const machine = (row.detail || '').trim()
    const held = byMachine.get(machine)
    if (!held || (time(row.observedAt) ?? 0) > (time(held.observedAt) ?? 0)) byMachine.set(machine, row)
  }
  return [...byMachine]
    // A window closed before the sign-in was done says nothing (collector 0.4.44 sends 'removed'; older ones still
    // send 'not-signed-in'): the account shows as one nobody reads (owner report 2026-12-05).
    .filter(([, row]) => row.status !== 'removed' && row.status !== 'not-signed-in')
    .map(([machine, row]): ResetReader => {
      const at = time(row.observedAt) ?? 0
      const status = (row.status || 'ok') as ReaderState
      const state: ReaderState = now - at > READER_STALE_MS ? 'stale' : status !== 'stale' && Object.hasOwn(READER_RANK, status) ? status : 'error'
      return { machine: machine || 'a machine', state, at }
    })
    .sort((a, b) => READER_RANK[a.state] - READER_RANK[b.state] || b.at - a.at)
}

/**
 * The account's API credit: what the Console says is left (scope "left") when it has said it, unless a collector's
 * profile has been signed out of the Console since and no machine has said what is left for three hours (another
 * machine that reads the account may still be signed in there); else the newest other reading (the plan's monthly
 * amount). None once it has expired (the next grant arrives with the next reading). When the newest word on what is
 * left is a machine's Console saying it is no longer this account's (status "console-signed-out" on a "left" row,
 * collector 0.4.59), and no machine's Console has read it since, the page asks for the Console sign-in.
 */
function apiCredit(rows: LimitRow[], now: number): ApiCredit | undefined {
  const credits = rows.filter((r) => r.window === 'credit')
  const monthly = newestRow(credits.filter((r) => r.scope === 'monthly'))
  const left = newestRow(credits.filter((r) => r.scope === 'left'))
  const signedOutSince = !!monthly && monthly.status === 'console-signed-out' && (time(monthly.observedAt) ?? 0) - (time(left?.observedAt) ?? 0) > READER_STALE_MS
  const leftGone = !!left && left.status === 'console-signed-out'
  const shown = (!signedOutSince && !leftGone && left && creditOf(left, now)) || creditOf(newestRow(credits.filter((r) => r.scope !== 'left')), now)
  if (!shown) return undefined
  if (leftGone || signedOutSince) shown.consoleSignedOut = true
  if (!shown.monthly && monthly && typeof monthly.remaining === 'number' && Number.isFinite(monthly.remaining) && monthly.remaining > 0) {
    const next = time(monthly.resetsAt)
    shown.plan = { amount: monthly.remaining, nextGrantAt: next !== null && next > now ? next : null }
  }
  return shown
}

function creditOf(row: LimitRow | undefined, now: number): ApiCredit | undefined {
  if (!row || typeof row.remaining !== 'number' || !Number.isFinite(row.remaining) || row.remaining < 0) return undefined
  const expiresAt = time(row.resetsAt)
  if (expiresAt !== null && expiresAt <= now) return undefined
  return {
    key: row.id,
    remaining: row.remaining,
    total: typeof row.total === 'number' && Number.isFinite(row.total) && row.total >= row.remaining ? row.total : null,
    currency: /^[A-Z]{3}$/.test(row.currency || '') ? row.currency as string : 'USD',
    expiresAt,
    observedAt: time(row.observedAt) ?? 0,
    monthly: row.scope === 'monthly',
    consoleSignedOut: row.scope === 'monthly' && row.status === 'console-signed-out',
    machine: row.scope === 'left' ? (row.detail || '').trim() : '',
  }
}

/** How many unused resets an account holds, over every kind. */
export function resetCount(account: Account): number {
  return account.resets.reduce((sum, held) => sum + held.count, 0)
}

/**
 * The collector's sign-in link for a Claude account (collector 0.4.35): the system hands it to tokenmaxr on this
 * computer, which opens a Chrome window of its own that names the account to sign in as. The account hash picks the
 * collector profile that already reads the account; the email names it on the page. The organisation's hash and kind
 * name this line, on which the collector (0.4.38 or later) reports how the sign-in stands until it reads it.
 */
export function signInLink(account: Pick<Account, 'email' | 'acct'> & Partial<Pick<Account, 'orgId' | 'orgKind'>>): string {
  const q = new URLSearchParams()
  if (account.email) q.set('email', account.email)
  if (account.acct) q.set('acct', account.acct)
  if (account.acct && account.orgId && account.orgKind) {
    q.set('org', account.orgId)
    q.set('kind', account.orgKind)
  }
  return `tokenmaxr://claude-sign-in?${q.toString()}`
}

/**
 * The collector's Console sign-in link for a Claude account (collector 0.4.49): tokenmaxr on this computer opens the
 * account's own window with a tab on the Console's sign-in page, so it can read what is left of the plan's API credit
 * (or, since collector 0.4.52, when no profile here reads the account, a window on the Console's sign-in page alone: a
 * Console sign-in counts on any computer). The same query as signInLink.
 */
export function consoleLink(account: Pick<Account, 'email' | 'acct'> & Partial<Pick<Account, 'orgId' | 'orgKind'>>): string {
  return signInLink(account).replace('tokenmaxr://claude-sign-in?', 'tokenmaxr://claude-console?')
}

/** Minor units as money: 19999 USD is $199.99; whole amounts drop the cents ($200). */
export function money(minor: number, currency: string): string {
  const whole = minor % 100 === 0
  try {
    return new Intl.NumberFormat('en-US', { style: 'currency', currency, minimumFractionDigits: whole ? 0 : 2, maximumFractionDigits: whole ? 0 : 2 }).format(minor / 100)
  } catch {
    return `${(minor / 100).toFixed(whole ? 0 : 2)} ${currency}`
  }
}

function toAccount(rows: LimitRow[], now: number): Account {
  const head = newestRow(rows) as LimitRow
  // The identity comes from organisation-aware rows when there are any: an older collector's row attached to this
  // account (attachLegacy) does not decide it.
  const aware = rows.filter((r) => r.orgKind)
  const idRow = newestRow(aware) ?? head
  const email = (idRow.label || head.label || '').trim()
  const metered = rows.filter((r) => !SIDE_WINDOWS.has(r.window) && r.status !== 'disabled').map((r) => toMeter(r, now))
  const session = newest(metered.filter((m) => m.window === 'session' && !m.scope))
  const week = newest(metered.filter((m) => m.window === 'week' && !m.scope))
  // The newest reading per scoped window: two machines (or an older collector) may report the same one.
  const byScope = new Map<string, Meter>()
  for (const m of metered) {
    if (!m.scope && (m.window === 'session' || m.window === 'week')) continue
    const key = `${m.window}|${m.scope ?? ''}`
    const held = byScope.get(key)
    if (!held || m.observedAt > held.observedAt) byScope.set(key, m)
  }
  const scoped = [...byScope.values()].sort((a, b) => (a.scope || a.window).localeCompare(b.scope || b.window))
  const extraRow = newestRow(rows.filter((r) => r.window === 'extra'))
  // Windows can arrive in any order, including snapshots from before an upgrade/downgrade.
  const plan = planName(newestRow(rows.filter((r) => !!planName(r.plan)))?.plan)
  const org = [...aware, ...rows].map((r) => (r.name || '').trim()).find(Boolean) ?? ''
  const orgKind = idRow.orgKind || ''
  const orgId = aware.map((r) => r.org || '').find(Boolean) ?? ''

  // A full scoped window blocks one model, not the account.
  const blocking = [session, week].filter((m): m is Meter => !!m && m.full)
  const blockedBy = blocking.reduce<Meter | undefined>((last, m) => (!last || (m.resetsAt ?? Infinity) > (last.resetsAt ?? Infinity) ? m : last), undefined)
  const state: AccountState = blockedBy ? 'blocked' : [session, week].some(currentMeter) ? 'ready' : 'unknown'

  return {
    key: groupKey(idRow),
    acct: idRow.acct || head.acct || '',
    projectMeterId: rows.find(r => r.id === week?.key && ['recorded', 'session', 'timeline', 'bounded'].includes(r.acctQ))?.id ??
      newestRow(rows.filter(r => r.acct && ['recorded', 'session', 'timeline', 'bounded'].includes(r.acctQ)))?.id ?? head.id,
    provider: head.provider,
    tool: TOOL_LABEL[head.source] ?? head.source,
    email,
    plan,
    org,
    orgKind,
    orgId,
    identity: identityOf(idRow),
    label: [email, plan || org].filter(Boolean).join(' · '),
    session,
    week,
    scoped,
    extra: extraRow ? { enabled: extraRow.status !== 'disabled', detail: (extraRow.detail || '').trim() } : undefined,
    resets: heldResets(rows, now),
    readers: resetReaders(rows, now),
    credit: apiCredit(rows, now),
    observedAt: Math.max(...rows.map((r) => time(r.observedAt) ?? 0)),
    state,
    blockedBy,
    payer: newestRow(rows.filter((r) => r.payer))?.payer,
  }
}

/** Provider and email (else acct, else source): an account before organisations were reported. */
function identityOf(row: LimitRow): string {
  if (row.identityAcct && row.acct) return `${row.provider}|account:${row.acct}`
  return `${row.provider}|${(row.label || '').trim().toLowerCase() || row.acct || row.source}`
}

/**
 * An account is a provider and email, and, once the collector reports it, the organisation's kind and a Team or
 * Enterprise organisation's hash: a Team seat and the same person's personal plan are two accounts. Rows from
 * before organisations were reported have no kind and still merge across machines by email.
 */
function groupKey(row: LimitRow): string {
  const kind = row.orgKind || ''
  if (!kind) return identityOf(row)
  const org = namedKind(kind) ? (row.org || (row.name || '').trim().toLowerCase()) : ''
  return `${identityOf(row)}|${kind}${org ? `|${org}` : ''}`
}

interface AwareGroup {
  key: string
  kind: string
  rows: LimitRow[]
  accts: Set<string>
  plans: Set<string>
  names: Set<string>
}

/**
 * Where an older collector's row (no organisation) belongs while machines run mixed versions: the
 * organisation-aware account of the same provider and acct (one login) whose plan it names, and for a Team or
 * Enterprise organisation whose name it names too (an older collector stamped both from the login). It is left out
 * when that account has a reading of the same window as new or newer, or when it is a bare plan row that adds
 * nothing to the login's organisation-aware accounts, or a row without a reading of its own (extra usage, a plan, no
 * reset) that matches none of them. Returns the account key to add it to, '' to leave it out, or
 * undefined: it matches no organisation and keeps a line of its own.
 */
function attachLegacy(row: LimitRow, groups: AwareGroup[]): string | undefined {
  if (!row.acct) return undefined
  const mine = groups.filter((g) => g.rows[0].provider === row.provider && g.accts.has(row.acct))
  if (!mine.length) return undefined
  // A reading taken outside the login (the Claude website's reset list and the plan's API credit, for an account
  // Claude Code is not signed in to on that machine) names the organisation by its hash only: it joins the login's
  // account of that organisation (owner report 2026-12-05: the API credit sat on a line of its own, apart from the
  // same account's resets).
  if ((row.window === 'resets' || row.window === 'credit') && row.org) {
    const same = mine.find((g) => g.rows.some((r) => r.org === row.org))
    if (same) return same.key
  }
  const plan = planName(row.plan).toLowerCase()
  const name = (row.name || '').trim().toLowerCase()
  if (row.window === 'plan' && !plan && !name) return ''
  const match = mine.find((g) =>
    (plan ? g.plans.has(plan) : !!name && g.names.has(name)) && (!namedKind(g.kind) || (!!name && g.names.has(name))))
  // A row with no reading of its own (extra usage, a plan, anything without a reset) that matches none of the
  // login's organisations is an old collector's leftover: its id is never written again, so it would stay forever.
  if (!match) return row.window === 'plan' || row.window === 'extra' || !row.resetsAt ? '' : undefined
  const at = time(row.observedAt) ?? 0
  const newer = match.rows.some((r) => r.window === row.window && (r.scope || '') === (row.scope || '') && (time(r.observedAt) ?? 0) >= at)
  return newer ? '' : match.key
}

/** One account per provider, email and organisation, in a fixed provider order so cards never reshuffle as states change. */
export function buildAccounts(items: LimitRow[], now: number, planOverrides: AccountPlanOverrides = {}): Account[] {
  const verified = new Set(items.filter(item => item.quotaSource === 'account-api' && item.acct).map(item => `${item.provider}|${item.acct}`))
  items = items.map(item => verified.has(`${item.provider}|${item.acct}`) ? { ...item, identityAcct: true } : item)
  // A collector cannot label a logged-out account from the current login.
  // Recover its label from another row with the same provider/account hash.
  // Conflicting labels are ambiguous; never guess or merge by matching quota.
  const labels = new Map<string, Map<string, string>>()
  for (const item of items) {
    const email = item.label?.trim()
    if (!item.acct || !email) continue
    const key = `${item.provider}|${item.acct}`
    const known = labels.get(key) ?? new Map<string, string>()
    known.set(email.toLowerCase(), email)
    labels.set(key, known)
  }
  items = items.map(item => {
    if (item.label?.trim() || !item.acct) return item
    const known = labels.get(`${item.provider}|${item.acct}`)
    return known?.size === 1 ? { ...item, label: [...known.values()][0] } : item
  })
  // Once an updated collector is present, legacy Codex meters cannot be
  // trusted: they may contain another login's quota from a resumed thread.
  // Keep their account identities, but require a newly attributed meter.
  if (items.some(item => item.source === 'codex' && item.quotaSource)) {
    items = items.map(item => item.source === 'codex' && !item.quotaSource && item.window !== 'plan'
      ? { ...item, window: 'plan', plan: undefined, usedPercent: undefined, resetsAt: null, status: undefined }
      : item)
  }
  const groups = new Map<string, LimitRow[]>()
  const add = (key: string, row: LimitRow) => {
    const list = groups.get(key)
    if (list) list.push(row)
    else groups.set(key, [row])
  }
  for (const item of items) if (item.orgKind) add(groupKey(item), item)
  const aware: AwareGroup[] = [...groups].map(([key, rows]) => ({
    key,
    kind: rows[0].orgKind || '',
    rows,
    accts: new Set(rows.map((r) => r.acct).filter(Boolean)),
    plans: new Set(rows.map((r) => planName(r.plan).toLowerCase()).filter(Boolean)),
    names: new Set(rows.map((r) => (r.name || '').trim().toLowerCase()).filter(Boolean)),
  }))
  const attached: [string, LimitRow][] = []
  for (const item of items) {
    if (item.orgKind) continue
    const to = attachLegacy(item, aware)
    if (to === '') continue
    if (to === undefined) add(groupKey(item), item)
    else attached.push([to, item])
  }
  for (const [key, row] of attached) add(key, row)
  const rank = (p: Provider) => {
    const i = PROVIDER_ORDER.indexOf(p)
    return i < 0 ? PROVIDER_ORDER.length : i
  }
  const accounts = [...groups.values()]
    .map((rows) => {
      const account = toAccount(rows, now)
      const override = saved(planOverrides, account)
      // A later, more specific provider report wins over a clarification of an older label.
      if (override && planName(override.reportedPlan).toLowerCase() === account.plan.toLowerCase()) {
        return { ...account, plan: override.name, label: [account.email, override.name].filter(Boolean).join(' · ') }
      }
      return account
    })
  // An older collector's line beside the same email's organisation-aware ones says which plan it is, or that its
  // organisation is unknown, so no two lines read the same.
  const withOrgs = new Set(accounts.filter((a) => a.orgKind && a.email).map((a) => `${a.provider}|${a.email.toLowerCase()}`))
  for (const account of accounts) {
    if (account.orgKind || !account.email || !withOrgs.has(`${account.provider}|${account.email.toLowerCase()}`)) continue
    account.label = [account.email, account.plan || account.org || 'organisation unknown'].join(' · ')
    if (accounts.some((a) => a !== account && a.provider === account.provider && a.label === account.label)) account.label += ' · organisation unknown'
  }
  return accounts.sort((a, b) => rank(a.provider) - rank(b.provider) || a.email.localeCompare(b.email) || a.tool.localeCompare(b.tool) ||
    a.label.localeCompare(b.label) || a.orgKind.localeCompare(b.orgKind) || a.key.localeCompare(b.key))
}

export interface CountdownPart {
  value: number
  unit: 'day' | 'hour' | 'minute' | 'second'
}

/** The two largest adjacent units; invalid timestamps have no countdown. */
export function countdownParts(ms: number): CountdownPart[] {
  if (!Number.isFinite(ms)) return []
  const s = Math.max(0, Math.floor(ms / 1000))
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = s % 60
  if (d > 0) return [{ value: d, unit: 'day' }, { value: h, unit: 'hour' }]
  if (h > 0) return [{ value: h, unit: 'hour' }, { value: m, unit: 'minute' }]
  if (m > 0) return [{ value: m, unit: 'minute' }, { value: sec, unit: 'second' }]
  return [{ value: sec, unit: 'second' }]
}

/** "2d 4h", "3h 07m", "12m 05s", "45s": the two largest units, for a reset that is coming. */
export function countdown(ms: number): string {
  const parts = countdownParts(ms)
  if (!parts.length) return '—'
  return parts.map(({ value, unit }, i) => `${i && unit !== 'hour' ? String(value).padStart(2, '0') : value}${unit[0]}`).join(' ')
}

/** Badness, not availability: green at 0, amber at 0.5, red at 1. */
export function severityColor(ratio: number): string {
  if (!Number.isFinite(ratio)) return 'rgb(139, 148, 158)'
  const value = Math.min(1, Math.max(0, ratio))
  const stops = [[57, 211, 83], [224, 173, 67], [239, 68, 68]]
  const step = value < 0.5 ? 0 : 1
  const blend = value * 2 - step
  const rgb = stops[step].map((channel, i) => Math.round(channel + (stops[step + 1][i] - channel) * blend))
  return `rgb(${rgb.join(', ')})`
}

/** A weekly reset that is close is green; a full seven days away is red. */
export function resetSeverity(resetsAt: number | null, now: number): number | null {
  if (resetsAt === null || !Number.isFinite(resetsAt) || !Number.isFinite(now)) return null
  return Math.min(1, Math.max(0, (resetsAt - now) / (7 * 86_400_000)))
}

/** "just now", "4 min ago", "3 h ago", "12 Sept". */
export function ago(ms: number, now: number): string {
  const diff = now - ms
  if (diff < 60_000) return 'just now'
  if (diff < 3_600_000) return `${Math.round(diff / 60_000)} min ago`
  if (diff < 86_400_000) return `${Math.round(diff / 3_600_000)} h ago`
  return new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' }).format(new Date(ms))
}

/** A reset moment: "15:20" today, "Thu 15:20" in the coming week, "12 Oct" further out or past. */
export function clock(ms: number, now: number): string {
  const at = new Date(ms)
  const hm = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' }).format(at)
  if (new Date(now).toDateString() === at.toDateString()) return hm
  if (ms > now && ms - now < 6 * 86_400_000) return `${new Intl.DateTimeFormat('en-GB', { weekday: 'short' }).format(at)} ${hm}`
  return new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' }).format(at)
}

/**
 * Synthetic accounts for ?mock=1, relative to now: one blocked on its session, one on its week, one ready, one stale,
 * and one email that is both a Team seat and a personal Max plan (with a row from before organisations were reported).
 */
export function mockLimits(now: number): LimitRow[] {
  const at = (ms: number) => new Date(now + ms).toISOString()
  const MIN = 60_000
  const H = 60 * MIN
  const D = 24 * H
  const row = (r: Partial<LimitRow> & Pick<LimitRow, 'id' | 'provider' | 'source' | 'window'>): LimitRow => ({
    acct: '',
    acctQ: 'unknown',
    observedAt: at(-4 * MIN),
    status: 'ok',
    ...r,
  })
  return [
    row({ id: 'm1', provider: 'anthropic', source: 'claude-code', window: 'session', label: 'owner@example.com', plan: 'Max (20x)', usedPercent: 100, status: 'full', resetsAt: at(2 * H + 14 * MIN) }),
    row({ id: 'm2', provider: 'anthropic', source: 'claude-code', window: 'week', label: 'owner@example.com', plan: 'Max (20x)', usedPercent: 64, resetsAt: at(3 * D + 5 * H) }),
    row({ id: 'm3', provider: 'anthropic', source: 'claude-code', window: 'week', scope: 'Fable', label: 'owner@example.com', plan: 'Max (20x)', usedPercent: 81, resetsAt: at(3 * D + 5 * H) }),
    row({ id: 'm4', provider: 'anthropic', source: 'claude-code', window: 'session', label: 'work@example.org', name: 'Example Org', usedPercent: 22, resetsAt: at(3 * H) }),
    row({ id: 'm5', provider: 'anthropic', source: 'claude-code', window: 'week', label: 'work@example.org', name: 'Example Org', usedPercent: 100, status: 'full', resetsAt: at(1 * D + 9 * H) }),
    row({ id: 'm6', provider: 'anthropic', source: 'claude-code', window: 'extra', label: 'work@example.org', status: 'disabled', detail: 'out of credits' }),
    // Used up when read three days ago; its reset passed an hour ago, so it is full again.
    row({ id: 'm18', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000f1', label: 'spare@example.com', plan: 'Max (20x)', usedPercent: 100, status: 'full', resetsAt: at(-1 * H), observedAt: at(-3 * D) }),
    // Held resets and the plan's API credit: not meters, shown as tags beside the plan.
    row({ id: 'm19', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'Fable', label: 'owner@example.com', plan: 'Max (20x)', count: 2, resetsAt: at(96 * D), status: undefined }),
    row({ id: 'm23', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'Weekly', label: 'owner@example.com', plan: 'Max (20x)', count: 1, resetsAt: at(8 * D), status: undefined }),
    row({ id: 'm24', provider: 'anthropic', source: 'claude-code', window: 'resets', acct: 'a_00000000000000f1', label: 'spare@example.com', plan: 'Max (20x)', count: 1, status: 'some' }),
    // Who reads Claude resets from claude.ai: the owner's account on two machines, the work account's sign-in lapsed.
    row({ id: 'm25', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'Studio PC', label: 'owner@example.com', plan: 'Max (20x)', count: 0, status: 'ok', observedAt: at(-20 * MIN) }),
    row({ id: 'm26', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'MacBook', label: 'owner@example.com', plan: 'Max (20x)', count: 0, status: 'ok', observedAt: at(-50 * MIN) }),
    row({ id: 'm27', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'MacBook', label: 'work@example.org', name: 'Example Org', count: 0, status: 'signed-out', observedAt: at(-30 * MIN) }),
    // The plan's API credit: what the Console says is left, beside the month's amount from claude.ai (collector 0.4.49).
    row({ id: 'm20', provider: 'anthropic', source: 'claude-code', window: 'credit', scope: 'left', detail: 'Studio PC', label: 'owner@example.com', plan: 'Max (20x)', remaining: 8412, total: 20000, currency: 'USD', resetsAt: at(9 * D), status: undefined }),
    row({ id: 'm32', provider: 'anthropic', source: 'claude-code', window: 'credit', scope: 'monthly', label: 'owner@example.com', plan: 'Max (20x)', remaining: 20000, total: 20000, currency: 'USD', resetsAt: at(9 * D), status: undefined, observedAt: at(-20 * MIN) }),
    row({ id: 'm21', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'Weekly', label: 'work@example.org', name: 'Example Org', count: 2, resetsAt: at(20 * H), status: undefined }),
    row({ id: 'm22', provider: 'openai', source: 'codex', window: 'resets', detail: 'Full reset', label: 'owner@example.com', plan: 'Pro', count: 2, resetsAt: at(9 * D + 15 * H), status: undefined }),
    row({ id: 'm7', provider: 'openai', source: 'codex', window: 'session', label: 'owner@example.com', plan: 'Pro', usedPercent: 9, resetsAt: at(4 * H) }),
    row({ id: 'm8', provider: 'openai', source: 'codex', window: 'week', label: 'owner@example.com', plan: 'Pro', usedPercent: 37, resetsAt: at(5 * D) }),
    row({ id: 'm9', provider: 'openai', source: 'codex', window: 'week', label: 'side@example.net', plan: 'Plus', usedPercent: 88, resetsAt: at(-2 * D), observedAt: at(-9 * D) }),
    row({ id: 'm10', provider: 'xai', source: 'grok-cli', window: 'plan', label: 'owner@example.com', plan: 'SuperGrok Heavy', status: undefined }),
    row({ id: 'm11', provider: 'cursor', source: 'cursor', window: 'plan', label: 'owner@example.com', status: undefined }),
    row({ id: 'm12', provider: 'anthropic', source: 'claude-code', window: 'session', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Example Team', plan: 'Team', org: 'a_00000000000000e1', orgKind: 'team', usedPercent: 31, resetsAt: at(3 * H + 40 * MIN) }),
    row({ id: 'm13', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Example Team', plan: 'Team', org: 'a_00000000000000e1', orgKind: 'team', usedPercent: 58, resetsAt: at(2 * D + 7 * H) }),
    row({ id: 'm14', provider: 'anthropic', source: 'claude-code', window: 'session', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Sam Example', plan: 'Max (20x)', org: 'a_00000000000000e2', orgKind: 'personal', usedPercent: 12, resetsAt: at(1 * H + 5 * MIN) }),
    row({ id: 'm15', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Sam Example', plan: 'Max (20x)', org: 'a_00000000000000e2', orgKind: 'personal', usedPercent: 23, resetsAt: at(5 * D + 2 * H) }),
    row({ id: 'm17', provider: 'anthropic', source: 'claude-code', window: 'plan', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Sam Example', plan: 'Max (20x)', org: 'a_00000000000000e2', orgKind: 'personal', status: undefined }),
    // Sign-ins under way (collector 0.4.38): a window open for the Team seat, and the personal plan's reading
    // stopped by claude.ai's browser check.
    row({ id: 'm28', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'Studio PC', acct: 'a_00000000000000d1', label: 'both@example.dev', org: 'a_00000000000000e1', orgKind: 'team', count: 0, status: 'window-open', observedAt: at(-4 * MIN) }),
    row({ id: 'm29', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'MacBook', acct: 'a_00000000000000d1', label: 'both@example.dev', org: 'a_00000000000000e2', orgKind: 'personal', count: 0, status: 'blocked', observedAt: at(-12 * MIN) }),
    // Read from claude.ai, no unused reset held: the line says "no resets" (owner direction 2026-12-05).
    row({ id: 'm30', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000c1', label: 'quiet@example.com', plan: 'Max (5x)', usedPercent: 26, status: 'ok', resetsAt: at(10 * H), observedAt: at(-23 * H) }),
    row({ id: 'm31', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'Studio PC', acct: 'a_00000000000000c1', label: 'quiet@example.com', count: 0, status: 'ok', observedAt: at(-7 * MIN) }),
    // Its profile is not signed in to the Console: the month's amount, and a link to sign in there.
    row({ id: 'm33', provider: 'anthropic', source: 'claude-code', window: 'credit', scope: 'monthly', acct: 'a_00000000000000c1', label: 'quiet@example.com', remaining: 20000, total: 20000, currency: 'USD', resetsAt: at(9 * D), status: 'console-signed-out', observedAt: at(-7 * MIN) }),
    // The Team seat's week written by an older collector before organisations were reported: the Team account
    // has a newer reading of it, so it is not shown.
    row({ id: 'm16', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Example Team', plan: 'Team', usedPercent: 97, resetsAt: at(1 * D), observedAt: at(-2 * D) }),
  ]
}
