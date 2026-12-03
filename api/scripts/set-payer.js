#!/usr/bin/env node
// Sets who pays for tracked accounts (api/src/lib/payers.js). Owner tool: it
// writes the payer config row straight into the accounts table.
//
//   node api/scripts/set-payer.js --define HLS --name Helios [--retired | --active]
//   node api/scripts/set-payer.js --assign HLS --email dm@example.com [--provider anthropic]
//   node api/scripts/set-payer.js --clear --email dm@example.com [--provider anthropic]
//   node api/scripts/set-payer.js --list      (payers, then every account seen with its payer or "-")
import { parseArgs } from 'node:util'
import { azureStore } from '../src/lib/tables.js'
import { payerFor, readPayers, updatePayers } from '../src/lib/payers.js'
import { readLimits } from '../src/lib/limits.js'
import { resolveConnectionString } from './storage-env.js'

const { values: o } = parseArgs({ options: {
  define: { type: 'string' }, name: { type: 'string' }, retired: { type: 'boolean' }, active: { type: 'boolean' },
  assign: { type: 'string' }, clear: { type: 'boolean' }, email: { type: 'string' }, provider: { type: 'string', default: '*' },
  list: { type: 'boolean' },
} })

try {
  const store = azureStore({ connectionString: resolveConnectionString(), prefix: process.env.AGENTS_TABLE_PREFIX || '' })
  const key = () => {
    if (!o.email) throw new Error('--email is required')
    return `${o.provider.toLowerCase()}|${o.email.trim().toLowerCase()}`
  }
  if (o.define) {
    const code = o.define.toUpperCase()
    await updatePayers(store, c => {
      const held = c.payers[code] ?? {}
      c.payers[code] = { name: o.name ?? held.name ?? code, retired: o.retired ? true : o.active ? false : held.retired === true }
      return c
    })
    console.log(`payer ${code} saved`)
  } else if (o.assign || o.clear) {
    const k = key()
    const code = o.assign?.toUpperCase()
    await updatePayers(store, c => {
      if (code && !c.payers[code]) throw new Error(`unknown payer ${code}: --define it first`)
      if (code) c.accounts[k] = code
      else delete c.accounts[k]
      return c
    })
    console.log(code ? `${k} -> ${code}` : `${k} cleared`)
  }
  if (o.list || (!o.define && !o.assign && !o.clear)) {
    const [config, items] = await Promise.all([readPayers(store), readLimits(store)])
    for (const [code, p] of Object.entries(config.payers)) console.log(`${code}  ${p.name}${p.retired ? '  (retired)' : ''}`)
    const seen = new Map()
    for (const item of items) {
      const email = (item.label ?? '').trim().toLowerCase()
      if (!email) continue
      seen.set(`${item.provider}|${email}`, payerFor(config, item.provider, email)?.code ?? '-')
    }
    console.log('')
    for (const [k, code] of [...seen].sort(([a], [b]) => a.localeCompare(b))) console.log(`${code.padEnd(4)}  ${k}`)
  }
} catch (err) {
  console.error(`set-payer failed: ${err.message}`)
  process.exit(1)
}
