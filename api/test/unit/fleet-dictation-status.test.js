// GET / PUT /api/fleet/dictation/status: each machine's dictation counts,
// for the collector's app. Counts only, enrolled machines only, private.
import test from 'node:test'
import assert from 'node:assert/strict'
import { createHarness } from '../harness.js'
import { client } from '../scenario.js'
import { memoryStore } from '../../src/lib/tables.js'
import { createInvite, handleEnroll } from '../../src/lib/enroll.js'
import { runHandler } from '../../src/lib/http.js'
import { FLEET_SECRETS } from '../../src/lib/fleet-github.js'
import { handleFleetDictationStatus, parseReport } from '../../src/lib/fleet-dictation-status.js'
import { KFP } from '../fixtures.js'

const NOW = new Date('2026-12-07T11:00:00Z')

async function enroll(store, machineLabel) {
  const { invite } = await createInvite(store, new Date(), 'test')
  const r = await handleEnroll({ method: 'POST', headers: {}, query: {}, body: { invite, machineLabel, kFingerprint: KFP }, now: new Date() }, { store })
  assert.equal(r.status, 200)
  return r.jsonBody
}

const call = (store, method, token, body, now = NOW) =>
  handleFleetDictationStatus({ method, headers: token ? { 'x-d0m1-token': token } : {}, query: {}, params: {}, body, now }, { store, env: {} })

const isPrivate = (r) => assert.equal(r.headers['Cache-Control'], 'private, no-store')

test('parseReport takes counts, a state, the app and the last upload, and nothing else', () => {
  const { report } = parseReport({ uploaded: 12, waiting: 3, tooLarge: 1, state: 'sending', app: 'whispertyping', lastSentAt: '2026-12-07T10:59:00Z', words: 'never' }, NOW)
  assert.deepEqual(report, { uploaded: 12, waiting: 3, tooLarge: 1, state: 'sending', app: 'whispertyping', lastSentAt: '2026-12-07T10:59:00.000Z' })
  assert.deepEqual(parseReport({ state: 'off' }, NOW).report, { uploaded: 0, waiting: 0, tooLarge: 0, state: 'off', app: '', lastSentAt: '' })
  for (const bad of [null, [], 'x', {}, { state: 'busy' }, { state: 'sending', uploaded: -1 }, { state: 'sending', uploaded: 1.5 },
    { state: 'sending', waiting: 1e9 }, { state: 'sending', app: 'Whisper Typing' }, { state: 'sending', app: 3 },
    { state: 'sending', lastSentAt: 'yesterday' }, { state: 'sending', lastSentAt: '2026-12-08T00:00:00Z' }]) {
    assert.ok(parseReport(bad, NOW).problem, JSON.stringify(bad))
  }
})

test('machines report, and every enrolled machine reads all reports under their labels', async () => {
  const store = memoryStore()
  const a = await enroll(store, 'studio')
  const b = await enroll(store, 'mini')
  const c = await enroll(store, 'tower')

  for (const method of ['GET', 'PUT']) {
    const r = await call(store, method, null, { state: 'off' })
    assert.equal(r.status, 401)
    isPrivate(r)
  }
  const del = await call(store, 'DELETE', a.token)
  assert.equal(del.status, 405)
  isPrivate(del)

  const empty = await call(store, 'GET', a.token)
  assert.equal(empty.status, 200)
  isPrivate(empty)
  assert.deepEqual(empty.jsonBody, { machines: [] })

  const put = await call(store, 'PUT', b.token, { uploaded: 40, waiting: 7, state: 'sending', app: 'whispertyping', lastSentAt: '2026-12-07T10:58:00Z' })
  assert.equal(put.status, 200)
  isPrivate(put)
  assert.equal((await call(store, 'PUT', a.token, { state: 'off' })).status, 200)
  const later = new Date(NOW.getTime() + 60_000)
  assert.equal((await call(store, 'PUT', b.token, { uploaded: 47, waiting: 0, state: 'up-to-date', app: 'whispertyping', lastSentAt: '2026-12-07T11:00:30Z' }, later)).status, 200)
  assert.equal((await call(store, 'PUT', c.token, { state: 'nope' })).status, 400)

  const got = await call(store, 'GET', c.token)
  assert.equal(got.status, 200)
  assert.deepEqual(got.jsonBody.machines, [
    { id: b.machineId, label: 'mini', state: 'up-to-date', app: 'whispertyping', uploaded: 47, waiting: 0, tooLarge: 0, lastSentAt: '2026-12-07T11:00:30.000Z', updatedAt: later.toISOString() },
    { id: a.machineId, label: 'studio', state: 'off', app: '', uploaded: 0, waiting: 0, tooLarge: 0, lastSentAt: '', updatedAt: NOW.toISOString() },
  ])

  // Stored beside the fleet shares, one row per machine, counts only.
  const rows = [...store._tables.get(FLEET_SECRETS).values()].map(({ entity }) => entity)
  assert.deepEqual(rows.map((r) => r.partitionKey + '/' + r.rowKey).sort(), [`dictation-status/${a.machineId}`, `dictation-status/${b.machineId}`].sort())
  assert.ok(rows.every((r) => !('words' in r)))

  // A revoked machine's report is left out.
  const machines = store.table('machines')
  const row = await machines.get('m', b.machineId)
  await machines.replace({ ...row, revokedAt: NOW.toISOString() }, row.etag)
  assert.deepEqual((await call(store, 'GET', a.token)).jsonBody.machines.map((m) => m.label), ['studio'])
})

test('the answers runHandler makes itself are private too', async () => {
  const store = memoryStore()
  const { token } = await enroll(store, 'studio')
  const bad = await runHandler(handleFleetDictationStatus, { method: 'PUT', headers: { 'x-d0m1-token': token }, readBody: async () => '{nope' }, { store, env: {} })
  assert.equal(bad.status, 400)
  isPrivate(bad)
})

test('GET and PUT /api/fleet/dictation/status over HTTP through the harness', async () => {
  const store = memoryStore()
  const server = createHarness({ store, env: {}, quiet: true })
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
  const http = client(`http://127.0.0.1:${server.address().port}`)
  try {
    const { token, machineId } = await enroll(store, 'studio')
    const tok = { 'x-d0m1-token': token }
    assert.equal((await http('GET', '/api/fleet/dictation/status')).status, 401)
    const put = await http('PUT', '/api/fleet/dictation/status', { headers: tok, body: { uploaded: 3, state: 'up-to-date', app: 'talkify' } })
    assert.equal(put.status, 200, put.raw)
    const got = await http('GET', '/api/fleet/dictation/status', { headers: tok })
    assert.equal(got.headers.get('cache-control'), 'private, no-store')
    assert.equal(got.body.machines.length, 1)
    assert.equal(got.body.machines[0].id, machineId)
    assert.equal(got.body.machines[0].uploaded, 3)
    // The settings share's route is unchanged beside it.
    assert.equal((await http('GET', '/api/fleet/dictation', { headers: tok })).status, 404)
  } finally {
    server.close()
  }
})
