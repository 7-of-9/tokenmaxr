// GET /api/fleet/limits: the owner's limits page's rows, payers included, for
// an enrolled machine's desktop app; nobody else.
import test from 'node:test'
import assert from 'node:assert/strict'
import { memoryStore } from '../../src/lib/tables.js'
import { createInvite, handleEnroll } from '../../src/lib/enroll.js'
import { validateLimit } from '../../src/lib/validate.js'
import { upsertLimits } from '../../src/lib/limits.js'
import { updatePayers } from '../../src/lib/payers.js'
import { handleFleetLimits } from '../../src/lib/fleet-limits.js'
import { KFP } from '../fixtures.js'

async function enroll(store, machineLabel) {
  const { invite } = await createInvite(store, new Date(), 'test')
  const r = await handleEnroll({ method: 'POST', headers: {}, query: {}, body: { invite, machineLabel, kFingerprint: KFP }, now: new Date() }, { store })
  assert.equal(r.status, 200)
  return r.jsonBody
}

const call = (store, token, method = 'GET') =>
  handleFleetLimits({ method, headers: token ? { 'x-d0m1-token': token } : {}, query: {}, params: {}, now: new Date() }, { store, env: {} })

test('an enrolled machine reads every account line with its payer; no one else does', async () => {
  const store = memoryStore()
  await updatePayers(store, c => ({ ...c, payers: { ACME: { name: 'Acme' } } }))
  await updatePayers(store, c => { c.accounts['*|person@example.com'] = 'ACME'; return c })
  const now = Date.now()
  const row = (id, label) => validateLimit({ id, provider: 'anthropic', source: 'claude-code', acct: 'a_00112233445566ff', acctQ: 'recorded',
    window: 'week', plan: 'Max', label, usedPercent: 40, resetsAt: new Date(now + 86_400_000).toISOString(), observedAt: new Date(now).toISOString() }, new Date(now))
  await upsertLimits(store, f => f(), [row('a'.repeat(32), 'person@example.com').value, row('b'.repeat(32), 'other@example.com').value])

  for (const token of [null, 'x'.repeat(43)]) {
    const r = await call(store, token)
    assert.equal(r.status, 401)
    assert.equal(r.headers['Cache-Control'], 'private, no-store')
  }
  const { token, machineId } = await enroll(store, 'studio')
  assert.equal((await call(store, token, 'POST')).status, 405)
  const r = await call(store, token)
  assert.equal(r.status, 200)
  assert.equal(r.headers['Cache-Control'], 'private, no-store')
  const byLabel = Object.fromEntries(r.jsonBody.items.map(i => [i.label, i]))
  assert.deepEqual(byLabel['person@example.com'].payer, { code: 'ACME', name: 'Acme' })
  assert.equal(byLabel['other@example.com'].payer.code, '???')
  assert.equal(byLabel['person@example.com'].usedPercent, 40)

  // A revoked machine is shut out; the others still read.
  const other = await enroll(store, 'mini')
  const machines = store.table('machines')
  const m = await machines.get('m', other.machineId)
  await machines.replace({ ...m, revokedAt: new Date().toISOString() }, m.etag)
  assert.equal((await call(store, other.token)).status, 401)
  assert.equal((await call(store, token)).status, 200)
  assert.ok(machineId)
})
