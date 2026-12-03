// How hard each account is working right now (the Limits page's activity gears, owner direction 2026-11-29): per
// provider and account, the Claude Code / Codex sessions with usage in the last ten minutes, the tokens per minute
// over those minutes, and when it was last used (within the last six hours). Owner only, like the limits.
// Collectors upload about once a minute, so the reading trails the real thing by a minute or two.
import { json } from './http.js'
import { resolveCtx } from './context.js'
import { ownerDecision } from './auth.js'
import { rowToEvent, mergeEvent } from './merge.js'
import { limiter, deadline } from './pool.js'
import { cachedEventDay, dirtyGens } from './read-cache.js'

const PRIVATE = { 'Cache-Control': 'private, no-store', 'X-Content-Type-Options': 'nosniff' }
const FIELDS = ['kind', 'provider', 'source', 'ts', 'session', 'acct', 'acctQ', 'in', 'cacheW', 'cacheR', 'out']
const DAY = 86_400_000
export const ACTIVE_MS = 10 * 60_000
export const LOOKBACK_MS = 6 * 3_600_000

/** Tokens as the collector weighs them (model.Tokens.Effective): cache reads count a tenth. */
const effective = e => (e.in || 0) + (e.cacheW || 0) + (e.out || 0) + 0.1 * (e.cacheR || 0)

/** Per provider and account: active sessions, tokens per minute (last ten minutes) and last use. */
export function summarizeActivity(events, nowMs) {
  const byAcct = new Map()
  for (const e of events) {
    if (e.kind !== 'usage' || !e.acct || !e.provider) continue
    const ts = Date.parse(e.ts)
    if (!Number.isFinite(ts) || ts < nowMs - LOOKBACK_MS || ts > nowMs + 60_000) continue
    const key = `${e.provider}|${e.acct}`
    let a = byAcct.get(key)
    if (!a) byAcct.set(key, a = { provider: e.provider, acct: e.acct, sessions: new Set(), tokens: 0, last: 0 })
    if (ts > a.last) a.last = ts
    if (ts >= nowMs - ACTIVE_MS) {
      a.sessions.add(e.session || e.id)
      a.tokens += effective(e)
    }
  }
  return [...byAcct.values()].map(a => ({
    provider: a.provider, acct: a.acct, sessions: a.sessions.size,
    tokensPerMin: Math.round(a.tokens / (ACTIVE_MS / 60_000)), lastActiveAt: new Date(a.last).toISOString(),
  }))
}

export async function handleActivity(req, rawCtx) {
  const reply = (status, body) => json(status, body, PRIVATE)
  if (req.method !== 'GET') return reply(405, { error: 'method not allowed' })
  const decision = ownerDecision(req.headers, (rawCtx?.env ?? process.env).AGENTS_OWNER_IDS || '')
  if (decision.status === 401) return reply(401, { error: 'login required' })
  if (decision.status === 403) return reply(403, { error: 'not the owner' })
  const { store, budgetMs } = resolveCtx(rawCtx)
  const now = req.now ?? new Date()
  const nowMs = now.getTime()
  const budget = deadline(Math.min(budgetMs, 15000))
  const read = limiter(4)
  const gens = dirtyGens(store)
  // Event days are dated by the collector's local day: read one either side of the window.
  const dates = []
  for (let t = Date.parse(new Date(nowMs - LOOKBACK_MS - DAY).toISOString().slice(0, 10)); t <= nowMs + DAY; t += DAY) dates.push(new Date(t).toISOString().slice(0, 10))
  const days = await Promise.all(dates.map(date => read(async () => {
    if (budget.expired(1000)) return []
    return cachedEventDay(store, await gens, date, 'usage|activity', nowMs, async () => {
      const rows = await store.table('events').list(date, { select: FIELDS, kind: 'usage' })
      return rows.map(rowToEvent)
    })
  })))
  const unique = new Map()
  for (const e of days.flat()) unique.set(e.id, mergeEvent(unique.get(e.id), e))
  return reply(200, { generatedAt: now.toISOString(), activeMinutes: ACTIVE_MS / 60_000, accounts: summarizeActivity([...unique.values()], nowMs) })
}
