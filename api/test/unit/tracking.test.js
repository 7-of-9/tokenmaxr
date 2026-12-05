// The limits page's tracked / Other choices: kept for the owner, read by the
// enrolled machines with the limit rows; nobody else sees or sets them.
import test from 'node:test'
import assert from 'node:assert/strict'
import { memoryStore } from '../../src/lib/tables.js'
import { handleTracking, mergeTracking, normalizeTracking } from '../../src/lib/tracking.js'
import { handleFleetLimits } from '../../src/lib/fleet-limits.js'
import { createInvite, handleEnroll } from '../../src/lib/enroll.js'
import { principal, KFP } from '../fixtures.js'
import { OWNER_IDS } from '../scenario.js'

const env = { AGENTS_OWNER_IDS: OWNER_IDS }
const owner = { 'x-ms-client-principal': principal('github', 'test-owner') }
const stranger = { 'x-ms-client-principal': principal('github', 'someone') }
const call = (store, method, headers, body) => handleTracking({ method, headers, query: {}, params: {}, body }, { store, env })

test('the owner saves and reads the choices; nobody else does', async () => {
  const store = memoryStore()
  const choices = { '["anthropic","email","one@example.com","personal"]': true, '["anthropic","email","two@example.com","personal"]': false }
  assert.equal((await call(store, 'GET', {})).status, 401)
  assert.equal((await call(store, 'PUT', stranger, { choices })).status, 403)
  assert.deepEqual((await call(store, 'GET', owner)).jsonBody, { choices: {} })
  const put = await call(store, 'PUT', owner, { choices: { ...choices, bad: 'yes', '': true } })
  assert.equal(put.status, 200)
  assert.deepEqual(put.jsonBody.choices, choices)
  assert.deepEqual((await call(store, 'GET', owner)).jsonBody, { choices })
  assert.equal((await call(store, 'PUT', owner, { choices: [] })).status, 400)
  // A save names what changed and keeps the rest: a second browser's page
  // does not put back its own older list (owner report 2026-12-05).
  const moved = await call(store, 'PUT', owner, { choices: { '["anthropic","email","one@example.com","personal"]': false } })
  assert.deepEqual(moved.jsonBody.choices, { ...choices, '["anthropic","email","one@example.com","personal"]': false })
  await call(store, 'PUT', owner, { choices: { '["anthropic","email","one@example.com","personal"]': true } })
  assert.deepEqual((await call(store, 'GET', owner)).jsonBody, { choices })
  assert.equal((await call(store, 'POST', owner, { choices })).status, 405)

  // An enrolled machine gets them with the limit rows.
  const { invite } = await createInvite(store, new Date(), 'test')
  const enrolled = await handleEnroll({ method: 'POST', headers: {}, query: {}, body: { invite, machineLabel: 'STUDIO', kFingerprint: KFP }, now: new Date() }, { store })
  const r = await handleFleetLimits({ method: 'GET', headers: { 'x-d0m1-token': enrolled.jsonBody.token }, query: {}, params: {}, now: new Date() }, { store, env: {} })
  assert.equal(r.status, 200)
  assert.deepEqual(r.jsonBody.tracking, choices)
})

test('choices are bounded', () => {
  const many = Object.fromEntries(Array.from({ length: 600 }, (_, i) => [`k${i}`, true]))
  assert.equal(Object.keys(normalizeTracking(many)).length, 500)
  assert.deepEqual(normalizeTracking({ ['x'.repeat(401)]: true, ok: false }), { ok: false })
  assert.deepEqual(normalizeTracking(null), {})
  // A merge keeps what is given first, then as many of the stored as fit.
  const full = Object.fromEntries(Array.from({ length: 500 }, (_, i) => [`k${i}`, true]))
  const merged = mergeTracking(full, { k3: false, fresh: false })
  assert.equal(Object.keys(merged).length, 500)
  assert.equal(merged.k3, false)
  assert.equal(merged.fresh, false)
})
