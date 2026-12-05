// GET /api/fleet/limits (SPEC "Limit snapshots"): the owner's limits page's
// rows, for an enrolled machine's desktop app (owner direction 2026-12-05:
// "Everything I see on the web, I want to see in the desktop app as well").
//
// The same answer as GET /api/limits (handleLimits): every account's plan
// windows with the account email and its payer. An enrolled machine already
// opens the same rows, emails included, from every machine's owner.json with
// the fleet key; this adds the payers, which only this server keeps, and
// readings as fresh as the last upload, and the owner's choice of which
// accounts the page tracks (tracking.js; the rest are in its "Other" list),
// so the app groups them the same way. Authorised by the machine's own
// token (X-D0M1-Token), like the fleet's GitHub share; a revoked machine is
// shut out. Nothing here is logged.
import { error, json } from './http.js'
import { resolveCtx } from './context.js'
import { machineFromToken } from './auth.js'
import { readLimits } from './limits.js'
import { readPayers, withPayers } from './payers.js'
import { readTracking } from './tracking.js'

const PRIVATE = { 'Cache-Control': 'private, no-store' }

function priv(res) {
  return { ...res, headers: { ...res.headers, ...PRIVATE } }
}

export async function handleFleetLimits(req, rawCtx) {
  if (req.method !== 'GET') return priv(error(405, 'method not allowed'))
  const ctx = resolveCtx(rawCtx)
  const machine = await machineFromToken(ctx.store, req.headers)
  if (!machine) return priv(error(401, 'bad token'))
  const [items, payers, tracking] = await Promise.all([readLimits(ctx.store, req.now ?? new Date()), readPayers(ctx.store), readTracking(ctx.store)])
  return json(200, { items: withPayers(items, payers), tracking }, PRIVATE)
}
handleFleetLimits.responseHeaders = PRIVATE
