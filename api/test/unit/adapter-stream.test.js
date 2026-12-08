// adaptStream (src/lib/adapter.js): a handler that answers as it goes reaches the client line by line; one that answers
// at once is answered as plain JSON; the stream closes only when the handler has finished (its log write included).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { adaptStream } from '../../src/lib/adapter.js'

const request = (body) => ({ method: 'POST', headers: new Headers({ 'Content-Type': 'application/json' }), query: new URLSearchParams(), params: {}, text: async () => JSON.stringify(body) })
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

test('lines reach the client as they are written, and the stream ends after the handler', async () => {
  let finished = false
  const fn = adaptStream(async (req, write) => {
    assert.deepEqual(JSON.parse(await req.readBody()), { q: 1 })
    write.start(200, { 'Content-Type': 'text/event-stream; charset=utf-8; format=ndjson' })
    for (let i = 0; i < 3; i++) { write.line(JSON.stringify({ i })); await sleep(30) }
    await sleep(30) // the log write, after the last line
    finished = true
    return null
  })
  const t0 = Date.now()
  const res = await fn(request({ q: 1 }))
  assert.equal(res.status, 200)
  assert.ok(!finished, 'answered before the handler finished')
  const seen = []
  const dec = new TextDecoder()
  for await (const chunk of res.body) seen.push([Date.now() - t0, dec.decode(chunk)])
  assert.deepEqual(seen.map(([, t]) => JSON.parse(t)), [{ i: 0 }, { i: 1 }, { i: 2 }])
  assert.ok(seen[2][0] - seen[0][0] >= 50, 'spread over time, not all at the end')
  assert.ok(finished, 'closed only once the handler returned')
})

test('a handler that answers at once is answered as JSON', async () => {
  const res = await adaptStream(async () => ({ status: 429, headers: { 'Cache-Control': 'no-store' }, jsonBody: { reply: 'slow down' } }))(request({}))
  assert.deepEqual([res.status, res.jsonBody, res.body], [429, { reply: 'slow down' }, undefined])
})

test('a handler that fails before writing gets a plain 503', async () => {
  const res = await adaptStream(async () => { throw new Error('boom') })(request({}))
  assert.equal(res.status, 503)
})
