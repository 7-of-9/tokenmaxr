// Which accounts the owner tracks on the limits page; its "Other" list holds
// the rest (owner direction 2026-12-05: "Make sure that the tokenmaxr UI
// groups the active accounts at the top and the ones that I've moved to the
// other list ... underneath"). The page keeps the choices in the browser
// and, since then, here too, so the desktop app can group its accounts the
// same way (GET /api/fleet/limits returns them).
//
// One owner-only row on the accounts table (partition "tracking", row
// "choices"): { "<the page's accountTrackingKey>": true | false, ... }. The
// keys name accounts by email, as the limit rows' labels do; nothing public
// reads them.
//   GET /api/tracking   the owner's choices: { choices }
//   PUT /api/tracking   { choices } sets those choices, keeping the others,
//                       and answers with them all
// A PUT names only what a page changed (or, once, the Other choices a
// browser held before it first synced): until 2026-12-05 it replaced the
// whole set, so opening the page in a second browser put back that
// browser's own, older list (owner report 2026-12-05).
import { error, json } from './http.js'
import { resolveCtx } from './context.js'
import { ownerDecision } from './auth.js'
import { isStatus } from './tables.js'

const PK = 'tracking'
const RK = 'choices'
const MAX_KEYS = 500
const MAX_KEY = 400
const MAX_JSON = 30000
const RETRIES = 6
const PRIVATE = { 'Cache-Control': 'private, no-store' }

/** The choices kept: string keys of at most MAX_KEY characters with boolean values, at most MAX_KEYS of them. */
export function normalizeTracking(raw) {
  const out = {}
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out
  for (const [key, value] of Object.entries(raw)) {
    if (Object.keys(out).length >= MAX_KEYS) break
    if (typeof value === 'boolean' && key.length > 0 && key.length <= MAX_KEY) out[key] = value
  }
  return out
}

async function readRow(store) {
  const row = await store.table('accounts').get(PK, RK)
  let choices = {}
  try { choices = normalizeTracking(JSON.parse(row?.json ?? '{}')) } catch { /* corrupt: none */ }
  return { row, choices }
}

export async function readTracking(store) {
  return (await readRow(store)).choices
}

/** The choices given, then the stored ones they do not name, within the bounds. */
export function mergeTracking(stored, given) {
  const out = normalizeTracking(given)
  for (const [key, value] of Object.entries(normalizeTracking(stored))) {
    if (Object.keys(out).length >= MAX_KEYS) break
    if (!Object.hasOwn(out, key)) out[key] = value
  }
  return out
}

async function writeTracking(store, given) {
  const t = store.table('accounts')
  for (let i = 0; i < RETRIES; i++) {
    const { row, choices: stored } = await readRow(store)
    const choices = mergeTracking(stored, given)
    if (JSON.stringify(choices).length > MAX_JSON) return null
    const entity = { partitionKey: PK, rowKey: RK, json: JSON.stringify(choices), updatedAt: new Date().toISOString() }
    try {
      if (row) await t.replace(entity, row.etag)
      else await t.create(entity)
      return choices
    } catch (err) {
      if (!isStatus(err, 404, 409, 412)) throw err
    }
  }
  throw new Error('tracking contention')
}

export async function handleTracking(req, rawCtx) {
  const ctx = resolveCtx(rawCtx)
  const d = ownerDecision(req.headers, ctx.env?.AGENTS_OWNER_IDS || '')
  if (d.status === 401) return error(401, 'login required')
  if (d.status === 403) return error(403, 'not the owner')
  if (req.method === 'GET') return json(200, { choices: await readTracking(ctx.store) }, PRIVATE)
  if (req.method !== 'PUT') return error(405, 'method not allowed')
  const raw = req.body?.choices
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return error(400, 'choices must be an object')
  const choices = await writeTracking(ctx.store, raw)
  if (!choices) return error(413, 'too many choices')
  return json(200, { choices }, PRIVATE)
}
