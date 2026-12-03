// Who pays for each tracked account (owner direction 2026-11-24), shown as a
// short tag beside the account on the owner's agents page. A retired payer's
// accounts are struck through: accounts that are winding down.
//
// One owner-only row on the accounts table (partition "payer", row "config"),
// which the public usage list never reads:
//   { payers:   { ACME: { name: 'ACME' }, HLS: { name: 'Helios', retired: true } },
//     accounts: { 'anthropic|dm@example.com': 'HLS', '*|dm@example.com': 'HLS' } }
// An account key is the provider and the lower-case email; '*' matches every
// provider. Set it with api/scripts/set-payer.js.
import { isStatus } from './tables.js'

const PK = 'payer'
const RK = 'config'
const CODE = /^[A-Z0-9]{2,4}$/
const RETRIES = 6

export const emptyPayers = () => ({ payers: {}, accounts: {} })

export function normalizePayers(raw) {
  const out = emptyPayers()
  if (!raw || typeof raw !== 'object') return out
  for (const [code, p] of Object.entries(raw.payers ?? {})) {
    if (!CODE.test(code) || !p || typeof p !== 'object') continue
    out.payers[code] = { name: typeof p.name === 'string' && p.name.trim() ? p.name.trim() : code, ...(p.retired === true ? { retired: true } : {}) }
  }
  for (const [key, code] of Object.entries(raw.accounts ?? {})) {
    if (typeof code === 'string' && out.payers[code] && /^[^|]+\|.+@.+$/.test(key)) out.accounts[key.toLowerCase()] = code
  }
  return out
}

async function readRow(store) {
  const row = await store.table('accounts').get(PK, RK)
  let config = emptyPayers()
  try { config = normalizePayers(JSON.parse(row?.json ?? '{}')) } catch { /* corrupt: none */ }
  return { row, config }
}

export async function readPayers(store) {
  return (await readRow(store)).config
}

/** { code, name, retired? } for a provider's account email, or null. */
export function payerFor(config, provider, email) {
  const e = (email ?? '').trim().toLowerCase()
  if (!e) return null
  const code = config.accounts[`${provider}|${e}`] ?? config.accounts[`*|${e}`]
  const p = code ? config.payers[code] : undefined
  return p ? { code, ...p } : null
}

/** Shown for an account nobody has named a payer for, once any payer exists (owner direction 2026-11-24). */
export const UNKNOWN_PAYER = Object.freeze({ code: '???', name: 'Payer not set', unknown: true })

/**
 * Limit rows with their account's payer attached. Once any payer is defined,
 * a row with an email but no payer gets UNKNOWN_PAYER, so gaps show; with no
 * payers at all, rows are unchanged.
 */
export function withPayers(items, config) {
  const any = Object.keys(config.payers).length > 0
  return items.map(item => {
    const payer = payerFor(config, item.provider, item.label) ?? (any && item.label?.trim() ? UNKNOWN_PAYER : null)
    return payer ? { ...item, payer } : item
  })
}

/** Applies change(config) -> config under the row's ETag, retrying on a race. */
export async function updatePayers(store, change) {
  const t = store.table('accounts')
  for (let i = 0; i < RETRIES; i++) {
    const { row, config } = await readRow(store)
    const next = normalizePayers(change(structuredClone(config)))
    const entity = { partitionKey: PK, rowKey: RK, json: JSON.stringify(next), updatedAt: new Date().toISOString() }
    try {
      if (row) await t.replace(entity, row.etag)
      else await t.create(entity)
      return next
    } catch (err) {
      if (!isStatus(err, 404, 409, 412)) throw err
    }
  }
  throw new Error('payer config contention')
}
