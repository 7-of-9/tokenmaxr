// Azure Functions v4 adapter: HttpRequest -> pure handler -> HttpResponseInit.
import { lowerHeaders, runHandler } from './http.js'

// A handler that may answer as it goes (ama.js handleAmaStream: write.start(status, headers), then write.line(text) per
// line), for a Functions app with HTTP streams on (app.setup({ enableHttpStream: true })). It returns as soon as the
// handler starts writing, with the rest as a stream; or the handler's own { status, headers, jsonBody } when it answers
// at once. The stream closes when the handler returns, so whatever it does after its last line (the question log's write)
// still runs inside the invocation.
export function adaptStream(handler) {
  return async (request) => {
    const raw = await request.text()
    const req = {
      method: request.method,
      headers: lowerHeaders(request.headers.entries()),
      query: Object.fromEntries(request.query.entries()),
      params: { ...request.params },
      readBody: async () => raw,
    }
    const enc = new TextEncoder()
    let ctl = null, open = true
    const body = new ReadableStream({ start(c) { ctl = c }, cancel() { open = false } })
    const close = () => { if (open) { open = false; try { ctl.close() } catch { /* already gone */ } } }
    let begin
    const begun = new Promise((resolve) => { begin = resolve })
    const write = {
      start: (status, headers) => begin({ status, headers }),
      line: (text) => { if (open) try { ctl.enqueue(enc.encode(text + '\n')) } catch { open = false } },
    }
    const run = (async () => handler(req, write))()
    run.then(close, close)
    let first
    try { first = await Promise.race([begun, run.then((result) => ({ result }))]) } catch (err) {
      console.error(`[agents-api] stream failed: ${err?.name || 'Error'} ${err?.message || ''}`)
      return { status: 503, headers: { 'Cache-Control': 'no-store' }, jsonBody: { ok: false, error: 'temporarily unavailable' } }
    }
    if ('result' in first) {
      const r = first.result || { status: 503, headers: { 'Cache-Control': 'no-store' }, jsonBody: { ok: false, error: 'temporarily unavailable' } }
      return { status: r.status, headers: r.headers, jsonBody: r.jsonBody }
    }
    return { status: first.status, headers: first.headers, body }
  }
}

export function adapt(handler) {
  return async (request) => {
    const res = await runHandler(handler, {
      method: request.method,
      headers: lowerHeaders(request.headers.entries()),
      query: Object.fromEntries(request.query.entries()),
      params: { ...request.params },
      readBody: () => request.text(),
    })
    return { status: res.status, headers: res.headers, jsonBody: res.jsonBody }
  }
}
