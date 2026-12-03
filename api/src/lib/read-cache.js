// Per-process caches for the owner dashboard's repeated reads (owner report
// 2026-11-20). The Functions host runs in another Azure region from the table
// store, so every byte read is billed as transfer: the project panels used to
// re-read about ten days of raw events per account every few minutes, and
// GET /api/usage the whole rollup partition every 15 s.
//
// Event days: ingest bumps a day's dirtydays gen BEFORE it writes that day's
// events (days.js), so a listing taken just after a bump can miss writes still
// landing. A day is only kept once its last bump is SETTLE_MS old, longer than
// any ingest request can run, and only under that gen: a later ingest bumps it
// and the next read lists the day again. Days still receiving events are read
// every time.
//
// Rollups: a keys-and-gen listing returns each row's ETag; a row is fetched
// again only when its ETag changed. Callers must not mutate what these return.
import { num } from './tables.js'

export const SETTLE_MS = 5 * 60_000
const MAX_EVENT_ROWS = 300_000
const MAX_AGE_MS = 6 * 3_600_000

function cacheOf(store, name, make) {
  let c = store.cache.get(name)
  if (!c) store.cache.set(name, (c = make()))
  return c
}

/** date -> { gen, updatedAt } for every day that has had an ingest. */
export async function dirtyGens(store) {
  const rows = await store.table('dirtydays').list('d', { select: ['gen', 'updatedAt'] })
  return new Map(rows.map(r => [r.rowKey, { gen: num(r.gen), updatedAt: Date.parse(r.updatedAt) || 0 }]))
}

/**
 * One day's events under one filter (`key` names it), from the cache when the
 * day is settled at the same gen, else from `read()`.
 */
export async function cachedEventDay(store, gens, date, key, nowMs, read) {
  const c = cacheOf(store, 'eventDays', () => ({ map: new Map(), rows: 0 }))
  const day = gens.get(date) ?? { gen: 0, updatedAt: 0 }
  const id = `${date}|${key}`
  const hit = c.map.get(id)
  if (hit) {
    c.map.delete(id)
    if (hit.gen === day.gen && nowMs - hit.at < MAX_AGE_MS) {
      c.map.set(id, hit)
      return hit.rows
    }
    c.rows -= hit.rows.length
  }
  const rows = await read()
  if (nowMs - day.updatedAt >= SETTLE_MS && rows.length <= MAX_EVENT_ROWS) {
    c.map.set(id, { gen: day.gen, at: nowMs, rows })
    c.rows += rows.length
    for (const [k, v] of c.map) {
      if (c.rows <= MAX_EVENT_ROWS) break
      c.map.delete(k)
      c.rows -= v.rows.length
    }
  }
  return rows
}

/** Every rollup row from rkGte on, fetching only rows whose ETag changed. */
export async function cachedRollups(store, lim, rkGte) {
  const c = cacheOf(store, 'rollups', () => new Map())
  const table = store.table('rollups')
  const keys = await lim(() => table.list('r', { rkGte, select: ['gen'] }))
  const rows = await Promise.all(keys.map(async k => {
    const hit = c.get(k.rowKey)
    if (hit && hit.etag === k.etag) return hit
    const row = await lim(() => table.get('r', k.rowKey))
    if (row) c.set(k.rowKey, row)
    else c.delete(k.rowKey)
    return row
  }))
  return rows.filter(Boolean)
}
