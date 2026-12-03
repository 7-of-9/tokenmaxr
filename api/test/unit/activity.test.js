import { test } from 'node:test'
import assert from 'node:assert/strict'
import { summarizeActivity, ACTIVE_MS } from '../../src/lib/activity.js'

const NOW = Date.parse('2026-11-29T12:00:00Z')
const at = ms => new Date(NOW - ms).toISOString()
const ev = (o) => ({ kind: 'usage', provider: 'anthropic', in: 100, out: 100, cacheW: 0, cacheR: 1000, ...o })

test('counts the sessions with usage in the last ten minutes, per account', () => {
  const out = summarizeActivity([
    ev({ id: '1', acct: 'a', session: 's1', ts: at(60_000) }),
    ev({ id: '2', acct: 'a', session: 's1', ts: at(120_000) }),
    ev({ id: '3', acct: 'a', session: 's2', ts: at(5 * 60_000) }),
    ev({ id: '4', acct: 'a', session: 's3', ts: at(ACTIVE_MS + 60_000) }), // older: last-used only
    ev({ id: '5', acct: 'b', session: 's9', ts: at(40 * 60_000) }),
  ], NOW)
  const a = out.find(x => x.acct === 'a'), b = out.find(x => x.acct === 'b')
  assert.equal(a.sessions, 2)
  assert.equal(a.tokensPerMin, Math.round((3 * 300) / 10)) // in + out + a tenth of cache reads, over ten minutes
  assert.equal(a.lastActiveAt, at(60_000))
  assert.equal(b.sessions, 0)
  assert.equal(b.lastActiveAt, at(40 * 60_000))
})

test('ignores activity rows, other kinds, unlabelled rows and anything older than the lookback', () => {
  const out = summarizeActivity([
    { kind: 'activity', provider: 'anthropic', acct: 'a', session: 's', ts: at(1000) },
    ev({ id: '1', acct: '', session: 's', ts: at(1000) }),
    ev({ id: '2', acct: 'c', session: 's', ts: at(7 * 3_600_000) }),
  ], NOW)
  assert.deepEqual(out, [])
})

test('keeps providers apart for the same account id', () => {
  const out = summarizeActivity([
    ev({ id: '1', acct: 'x', session: 's', ts: at(1000) }),
    ev({ id: '2', acct: 'x', provider: 'openai', session: 's', ts: at(1000) }),
  ], NOW)
  assert.equal(out.length, 2)
})
