// GET / PUT /api/fleet/dictation/status (SPEC "Dictations"): each enrolled
// machine reports how its dictation upload stands (counts only), and the
// collector's app shows every machine's (owner direction 2026-12-07: "make
// the GUI actually show me how many voice transcripts it's uploaded into
// Azure Storage ... I want to see them working").
//
// The report holds counts, a state word, the dictation app's name and when
// the last dictation went up: no word of any dictation, no stem, no path.
// Machine token only, like the fleet shares; every answer private.
import { error, json } from './http.js'
import { resolveCtx } from './context.js'
import { machineFromToken } from './auth.js'
import { FLEET_SECRETS } from './fleet-github.js'

const PK = 'dictation-status'
const PRIVATE = { 'Cache-Control': 'private, no-store' }
export const DICTATION_STATES = ['no-settings', 'source', 'off', 'no-archive', 'sending', 'up-to-date', 'battery', 'denied', 'failed']
const COUNTS = ['uploaded', 'waiting', 'tooLarge']
const MAX_COUNT = 10_000_000
const APP_RE = /^[a-z][a-z0-9-]{0,23}$/
// How far ahead of the server's clock a machine's lastSentAt may be.
const SKEW_MS = 5 * 60 * 1000

function priv(res) {
  return { ...res, headers: { ...res.headers, ...PRIVATE } }
}

// -> { report } or { problem }.
export function parseReport(body, now) {
  if (!body || typeof body !== 'object' || Array.isArray(body)) return { problem: 'body must be a JSON object' }
  const report = {}
  for (const k of COUNTS) {
    const v = body[k] ?? 0
    if (!Number.isInteger(v) || v < 0 || v > MAX_COUNT) return { problem: `${k} must be a whole number from 0 to ${MAX_COUNT}` }
    report[k] = v
  }
  if (!DICTATION_STATES.includes(body.state)) return { problem: `state must be one of ${DICTATION_STATES.join(', ')}` }
  report.state = body.state
  const app = body.app ?? ''
  if (app !== '' && (typeof app !== 'string' || !APP_RE.test(app))) return { problem: 'app malformed' }
  report.app = app
  const last = body.lastSentAt ?? ''
  if (last !== '') {
    const t = typeof last === 'string' && last.length <= 40 ? Date.parse(last) : NaN
    if (!Number.isFinite(t) || t > now.getTime() + SKEW_MS) return { problem: 'lastSentAt must be an RFC 3339 time, not in the future' }
    report.lastSentAt = new Date(t).toISOString()
  } else {
    report.lastSentAt = ''
  }
  return { report }
}

export async function handleFleetDictationStatus(req, rawCtx) {
  if (!['GET', 'PUT'].includes(req.method)) return priv(error(405, 'method not allowed'))
  const { store } = resolveCtx(rawCtx)
  const machine = await machineFromToken(store, req.headers)
  if (!machine) return priv(error(401, 'bad token'))
  const t = store.table(FLEET_SECRETS)

  if (req.method === 'PUT') {
    const { report, problem } = parseReport(req.body, req.now)
    if (problem) return priv(error(400, problem))
    const updatedAt = req.now.toISOString()
    await t.upsertMerge({ partitionKey: PK, rowKey: machine.machineId, ...report, updatedAt })
    return json(200, { updatedAt }, PRIVATE)
  }

  // Every enrolled machine's report, under the machine's own label; a
  // revoked machine's is left out.
  const [reports, machines] = await Promise.all([
    t.list(PK),
    store.table('machines').list('m', { select: ['label', 'revokedAt'] }),
  ])
  const live = new Map(machines.filter((m) => !m.revokedAt).map((m) => [m.rowKey, m.label || m.rowKey]))
  const out = reports
    .filter((r) => live.has(r.rowKey))
    .map((r) => ({
      id: r.rowKey,
      label: live.get(r.rowKey),
      state: r.state,
      app: r.app || '',
      uploaded: r.uploaded ?? 0,
      waiting: r.waiting ?? 0,
      tooLarge: r.tooLarge ?? 0,
      lastSentAt: r.lastSentAt || '',
      updatedAt: r.updatedAt,
    }))
    .sort((a, b) => a.label.localeCompare(b.label))
  return json(200, { machines: out }, PRIVATE)
}
handleFleetDictationStatus.responseHeaders = PRIVATE
