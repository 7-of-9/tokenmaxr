import test from 'node:test'
import assert from 'node:assert/strict'
import { memoryStore } from '../../src/lib/tables.js'
import { bumpDirty } from '../../src/lib/days.js'
import { SETTLE_MS, cachedEventDay, cachedRollups, dirtyGens } from '../../src/lib/read-cache.js'

const lim = f => f()
const T0 = Date.parse('2026-11-20T00:00:00Z')

test('a settled event day is listed once per gen; a day still receiving events is listed every time', async () => {
  const store = memoryStore()
  await bumpDirty(store, lim, '2026-11-18', new Date(T0 - SETTLE_MS - 1))
  await bumpDirty(store, lim, '2026-11-19', new Date(T0 - 1000))
  let reads = 0
  const read = rows => async () => { reads++; return rows }
  const day = async (date, rows, now = T0) => cachedEventDay(store, await dirtyGens(store), date, 'anthropic|a_1', now, read(rows))

  assert.deepEqual(await day('2026-11-18', ['old']), ['old'])
  assert.deepEqual(await day('2026-11-18', ['new']), ['old'], 'settled at the same gen: no listing')
  assert.equal(reads, 1)
  await day('2026-11-19', ['x'])
  await day('2026-11-19', ['y'])
  assert.equal(reads, 3, 'a day bumped under SETTLE_MS ago is never cached')

  await bumpDirty(store, lim, '2026-11-18', new Date(T0 - SETTLE_MS - 1))
  assert.deepEqual(await day('2026-11-18', ['after ingest']), ['after ingest'], 'a later ingest invalidates the day')
  assert.deepEqual(await day('2026-11-18', ['again']), ['after ingest'])
  assert.equal(reads, 4)

  assert.deepEqual(await cachedEventDay(store, await dirtyGens(store), '2026-11-18', 'anthropic|activity', T0, read(['act'])), ['act'],
    'each filter is its own entry')
  assert.deepEqual(await day('2026-11-18', ['stale'], T0 + 7 * 3_600_000), ['stale'], 'entries expire after six hours')
})

test('rollups: only rows whose ETag changed are fetched again', async () => {
  const store = memoryStore()
  const t = store.table('rollups')
  for (const d of ['2026-11-17', '2026-11-18', '2026-11-19']) await t.create({ partitionKey: 'r', rowKey: d, gen: 1, data: d })
  let gets = 0
  const get = t.get.bind(t)
  t.get = async (...a) => { gets++; return get(...a) }
  const realTable = store.table.bind(store)
  store.table = name => (name === 'rollups' ? t : realTable(name))

  assert.deepEqual((await cachedRollups(store, lim, null)).map(r => r.data), ['2026-11-17', '2026-11-18', '2026-11-19'])
  assert.equal(gets, 3)
  await cachedRollups(store, lim, null)
  assert.equal(gets, 3, 'unchanged rows come from the cache')
  const row = await get('r', '2026-11-19')
  await t.replace({ partitionKey: 'r', rowKey: '2026-11-19', gen: 2, data: 'recomputed' }, row.etag)
  const rows = await cachedRollups(store, lim, '2026-11-18')
  assert.deepEqual(rows.map(r => r.data), ['2026-11-18', 'recomputed'])
  assert.equal(gets, 4)
})
