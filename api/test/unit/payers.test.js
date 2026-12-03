import test from 'node:test'
import assert from 'node:assert/strict'
import { memoryStore } from '../../src/lib/tables.js'
import { normalizePayers, payerFor, readPayers, updatePayers, withPayers } from '../../src/lib/payers.js'
import { handleLimits, upsertLimits } from '../../src/lib/limits.js'
import { validateLimit } from '../../src/lib/validate.js'
import { principal } from '../fixtures.js'

const config = normalizePayers({
  payers: { ACME: { name: 'ACME' }, HLS: { name: 'Helios', retired: true }, bad: { name: 'lower case' } },
  accounts: { '*|Dm@Example.com': 'HLS', 'openai|dm@example.com': 'ACME', '*|x@example.com': 'NOPE', 'junk': 'ACME' },
})

test('payer config: codes, retirement, provider-specific keys before the wildcard', () => {
  assert.deepEqual(Object.keys(config.payers), ['ACME', 'HLS'])
  assert.deepEqual(config.accounts, { '*|dm@example.com': 'HLS', 'openai|dm@example.com': 'ACME' })
  assert.deepEqual(payerFor(config, 'anthropic', ' DM@example.com '), { code: 'HLS', name: 'Helios', retired: true })
  assert.deepEqual(payerFor(config, 'openai', 'dm@example.com'), { code: 'ACME', name: 'ACME' })
  assert.equal(payerFor(config, 'anthropic', 'other@example.com'), null)
  assert.equal(payerFor(config, 'anthropic', ''), null)
  const rows = withPayers([{ provider: 'cursor', label: 'dm@example.com' }, { provider: 'cursor' }, { provider: 'cursor', label: 'new@example.com' }], config)
  assert.equal(rows[0].payer.code, 'HLS')
  assert.equal('payer' in rows[1], false, 'no email: nothing to name')
  assert.deepEqual(rows[2].payer, { code: '???', name: 'Payer not set', unknown: true })
  assert.equal('payer' in withPayers([{ provider: 'cursor', label: 'new@example.com' }], normalizePayers({}))[0], false,
    'no payers defined: no tags at all')
})

test('updatePayers writes under the ETag; the owner limits read carries each row\'s payer', async () => {
  const store = memoryStore()
  await updatePayers(store, c => ({ ...c, payers: { ACME: { name: 'ACME' } } }))
  await updatePayers(store, c => { c.accounts['*|person@example.com'] = 'ACME'; return c })
  assert.deepEqual((await readPayers(store)).accounts, { '*|person@example.com': 'ACME' })

  const now = Date.now()
  const item = validateLimit({ id: 'a'.repeat(32), provider: 'anthropic', source: 'claude-code', acct: 'a_00112233445566ff', acctQ: 'recorded',
    window: 'plan', plan: 'Max', label: 'person@example.com', observedAt: new Date(now).toISOString() }, new Date(now))
  assert.equal(item.ok, true, JSON.stringify(item))
  await upsertLimits(store, f => f(), [item.value])
  const owner = await handleLimits({ method: 'GET',
    headers: { 'x-ms-client-principal': principal('github', '7-of-9', ['anonymous', 'authenticated', 'owner']) } }, { store, env: {} })
  assert.deepEqual(owner.jsonBody.items[0].payer, { code: 'ACME', name: 'ACME' })
})
