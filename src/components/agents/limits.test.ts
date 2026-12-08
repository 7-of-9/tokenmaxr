// Assertions for limits.ts. Run: node --experimental-strip-types src/components/agents/limits.test.ts
import assert from 'node:assert/strict'
import { activityReading, accountName, availablePercent, money, resetCount, signInLink, consoleLink, accountTrackingKey, buildAccounts, countdown, countdownParts, initializeTracking, resetClock, sortByAvailability, parsePlanOverrides, parseTracking, resetSeverity, scopedWeekMeters, severityColor, trackedChoice, weeklyMeter, type Account, type LimitRow } from './limits.ts'

const NOW = Date.parse('2026-10-01T12:00:00Z')
const iso = (ms: number) => new Date(NOW + ms).toISOString()
const H = 3_600_000
const base = { acct: '', acctQ: 'unknown', observedAt: iso(-60_000), label: 'a@example.com' } as const

/**
 * This file's own rows, relative to now: an account blocked on its session, one on its week, one ready, one stale,
 * held resets, reset readers, API credit, and one email that is both a Team seat and a personal Max plan (with a row
 * from before organisations were reported).
 */
function everyKindOfRow(now: number): LimitRow[] {
  const at = (ms: number) => new Date(now + ms).toISOString()
  const MIN = 60_000
  const H = 60 * MIN
  const D = 24 * H
  const row = (r: Partial<LimitRow> & Pick<LimitRow, 'id' | 'provider' | 'source' | 'window'>): LimitRow => ({
    acct: '',
    acctQ: 'unknown',
    observedAt: at(-4 * MIN),
    status: 'ok',
    ...r,
  })
  return [
    row({ id: 'm1', provider: 'anthropic', source: 'claude-code', window: 'session', label: 'owner@example.com', plan: 'Max (20x)', usedPercent: 100, status: 'full', resetsAt: at(2 * H + 14 * MIN) }),
    row({ id: 'm2', provider: 'anthropic', source: 'claude-code', window: 'week', label: 'owner@example.com', plan: 'Max (20x)', usedPercent: 64, resetsAt: at(3 * D + 5 * H) }),
    row({ id: 'm3', provider: 'anthropic', source: 'claude-code', window: 'week', scope: 'Fable', label: 'owner@example.com', plan: 'Max (20x)', usedPercent: 81, resetsAt: at(3 * D + 5 * H) }),
    row({ id: 'm4', provider: 'anthropic', source: 'claude-code', window: 'session', label: 'work@example.org', name: 'Example Org', usedPercent: 22, resetsAt: at(3 * H) }),
    row({ id: 'm5', provider: 'anthropic', source: 'claude-code', window: 'week', label: 'work@example.org', name: 'Example Org', usedPercent: 100, status: 'full', resetsAt: at(1 * D + 9 * H) }),
    row({ id: 'm6', provider: 'anthropic', source: 'claude-code', window: 'extra', label: 'work@example.org', status: 'disabled', detail: 'out of credits' }),
    // Used up when read three days ago; its reset passed an hour ago, so it is full again.
    row({ id: 'm18', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000f1', label: 'spare@example.com', plan: 'Max (20x)', usedPercent: 100, status: 'full', resetsAt: at(-1 * H), observedAt: at(-3 * D) }),
    // Held resets and the plan's API credit: not meters, shown as tags beside the plan.
    row({ id: 'm19', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'Fable', label: 'owner@example.com', plan: 'Max (20x)', count: 2, resetsAt: at(96 * D), status: undefined }),
    row({ id: 'm23', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'Weekly', label: 'owner@example.com', plan: 'Max (20x)', count: 1, resetsAt: at(8 * D), status: undefined }),
    row({ id: 'm24', provider: 'anthropic', source: 'claude-code', window: 'resets', acct: 'a_00000000000000f1', label: 'spare@example.com', plan: 'Max (20x)', count: 1, status: 'some' }),
    // Who reads Claude resets from claude.ai: the owner's account on two machines, the work account's sign-in lapsed.
    row({ id: 'm25', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'Studio PC', label: 'owner@example.com', plan: 'Max (20x)', count: 0, status: 'ok', observedAt: at(-20 * MIN) }),
    row({ id: 'm26', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'MacBook', label: 'owner@example.com', plan: 'Max (20x)', count: 0, status: 'ok', observedAt: at(-50 * MIN) }),
    row({ id: 'm27', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'MacBook', label: 'work@example.org', name: 'Example Org', count: 0, status: 'signed-out', observedAt: at(-30 * MIN) }),
    // The plan's API credit: what the Console says is left, beside the month's amount from claude.ai (collector 0.4.49).
    row({ id: 'm20', provider: 'anthropic', source: 'claude-code', window: 'credit', scope: 'left', detail: 'Studio PC', label: 'owner@example.com', plan: 'Max (20x)', remaining: 8412, total: 20000, currency: 'USD', resetsAt: at(9 * D), status: undefined }),
    row({ id: 'm32', provider: 'anthropic', source: 'claude-code', window: 'credit', scope: 'monthly', label: 'owner@example.com', plan: 'Max (20x)', remaining: 20000, total: 20000, currency: 'USD', resetsAt: at(9 * D), status: undefined, observedAt: at(-20 * MIN) }),
    row({ id: 'm21', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'Weekly', label: 'work@example.org', name: 'Example Org', count: 2, resetsAt: at(20 * H), status: undefined }),
    row({ id: 'm22', provider: 'openai', source: 'codex', window: 'resets', detail: 'Full reset', label: 'owner@example.com', plan: 'Pro', count: 2, resetsAt: at(9 * D + 15 * H), status: undefined }),
    row({ id: 'm7', provider: 'openai', source: 'codex', window: 'session', label: 'owner@example.com', plan: 'Pro', usedPercent: 9, resetsAt: at(4 * H) }),
    row({ id: 'm8', provider: 'openai', source: 'codex', window: 'week', label: 'owner@example.com', plan: 'Pro', usedPercent: 37, resetsAt: at(5 * D) }),
    row({ id: 'm9', provider: 'openai', source: 'codex', window: 'week', label: 'side@example.net', plan: 'Plus', usedPercent: 88, resetsAt: at(-2 * D), observedAt: at(-9 * D) }),
    row({ id: 'm10', provider: 'xai', source: 'grok-cli', window: 'plan', label: 'owner@example.com', plan: 'SuperGrok Heavy', status: undefined }),
    row({ id: 'm11', provider: 'cursor', source: 'cursor', window: 'plan', label: 'owner@example.com', status: undefined }),
    row({ id: 'm12', provider: 'anthropic', source: 'claude-code', window: 'session', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Example Team', plan: 'Team', org: 'a_00000000000000e1', orgKind: 'team', usedPercent: 31, resetsAt: at(3 * H + 40 * MIN) }),
    row({ id: 'm13', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Example Team', plan: 'Team', org: 'a_00000000000000e1', orgKind: 'team', usedPercent: 58, resetsAt: at(2 * D + 7 * H) }),
    row({ id: 'm14', provider: 'anthropic', source: 'claude-code', window: 'session', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Sam Example', plan: 'Max (20x)', org: 'a_00000000000000e2', orgKind: 'personal', usedPercent: 12, resetsAt: at(1 * H + 5 * MIN) }),
    row({ id: 'm15', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Sam Example', plan: 'Max (20x)', org: 'a_00000000000000e2', orgKind: 'personal', usedPercent: 23, resetsAt: at(5 * D + 2 * H) }),
    row({ id: 'm17', provider: 'anthropic', source: 'claude-code', window: 'plan', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Sam Example', plan: 'Max (20x)', org: 'a_00000000000000e2', orgKind: 'personal', status: undefined }),
    // Sign-ins under way (collector 0.4.38): a window open for the Team seat, and the personal plan's reading
    // stopped by claude.ai's browser check.
    row({ id: 'm28', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'Studio PC', acct: 'a_00000000000000d1', label: 'both@example.dev', org: 'a_00000000000000e1', orgKind: 'team', count: 0, status: 'window-open', observedAt: at(-4 * MIN) }),
    row({ id: 'm29', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'MacBook', acct: 'a_00000000000000d1', label: 'both@example.dev', org: 'a_00000000000000e2', orgKind: 'personal', count: 0, status: 'blocked', observedAt: at(-12 * MIN) }),
    // Read from claude.ai, no unused reset held: the line says "no resets" (owner direction 2026-12-05).
    row({ id: 'm30', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000c1', label: 'quiet@example.com', plan: 'Max (5x)', usedPercent: 26, status: 'ok', resetsAt: at(10 * H), observedAt: at(-23 * H) }),
    row({ id: 'm31', provider: 'anthropic', source: 'claude-code', window: 'resets', scope: 'reader', detail: 'Studio PC', acct: 'a_00000000000000c1', label: 'quiet@example.com', count: 0, status: 'ok', observedAt: at(-7 * MIN) }),
    // Its profile is not signed in to the Console: the month's amount, and a link to sign in there.
    row({ id: 'm33', provider: 'anthropic', source: 'claude-code', window: 'credit', scope: 'monthly', acct: 'a_00000000000000c1', label: 'quiet@example.com', remaining: 20000, total: 20000, currency: 'USD', resetsAt: at(9 * D), status: 'console-signed-out', observedAt: at(-7 * MIN) }),
    // The Team seat's week written by an older collector before organisations were reported: the Team account
    // has a newer reading of it, so it is not shown.
    row({ id: 'm16', provider: 'anthropic', source: 'claude-code', window: 'week', acct: 'a_00000000000000d1', label: 'both@example.dev', name: 'Example Team', plan: 'Team', usedPercent: 97, resetsAt: at(1 * D), observedAt: at(-2 * D) }),
  ]
}

// Project queries can use plan-only accounts and keep independently verified same-email logins apart.
{
  const rows: LimitRow[] = ['a', 'b'].map(letter => ({ ...base, id: letter.repeat(32), provider: 'openai', source: 'codex',
    acct: `a_${letter.repeat(16)}`, acctQ: 'recorded', quotaSource: 'account-api', window: 'plan', resetsAt: null }))
  const accounts = buildAccounts(rows, NOW)
  assert.equal(accounts.length, 2)
  assert.deepEqual(accounts.map(account => account.projectMeterId).sort(), rows.map(row => row.id))
  assert.ok(accounts.every(account => !account.week))
  const weakWeek = { ...rows[0], id: 'weak-week', window: 'week', acctQ: 'inferred', resetsAt: iso(H), usedPercent: 15 }
  assert.equal(buildAccounts([rows[0], weakWeek], NOW)[0].projectMeterId, rows[0].id)
}

// A login switch removes the old login's email from fresh meter rows, but
// the persisted plan row still maps its account hash to the correct email.
{
  const old: LimitRow = { ...base, id: 'old-plan', provider: 'openai', source: 'codex', acct: 'old', window: 'plan', label: 'old@example.com', observedAt: iso(-24 * H) }
  const meter: LimitRow = { ...old, id: 'old-meter', label: undefined, window: 'week', plan: 'Pro', usedPercent: 25, resetsAt: iso(24 * H), observedAt: iso(-1000) }
  const other: LimitRow = { ...meter, id: 'new-meter', acct: 'new', label: 'new@example.com' }
  const accounts = buildAccounts([old, meter, other], NOW)
  assert.equal(accounts.length, 2)
  const restored = accounts.find(a => a.email === 'old@example.com')!
  assert.equal(restored.week?.used, 25)
  assert.equal(restored.plan, 'Pro')
  assert.equal(restored.observedAt, NOW - 1000)
  assert.equal(meter.label, undefined, 'input rows must not be mutated')
  // Same quota is not identity; missing hashes and conflicting labels stay separate.
  assert.equal(buildAccounts([old, { ...meter, acct: '' }], NOW).length, 2)
  assert.equal(buildAccounts([old, { ...old, id: 'conflict', label: 'different@example.com' }, meter], NOW).length, 3)
  assert.equal(buildAccounts([old, { ...meter, provider: 'xai', source: 'grok-cli' }], NOW).length, 2)
  const migrated = buildAccounts([old, meter, { ...other, quotaSource: 'account-api' }], NOW)
  assert.equal(migrated.length, 2)
  assert.equal(migrated.find(a => a.email === 'old@example.com')?.week, undefined, 'legacy contaminated quota must not be relabelled as valid')
  assert.equal(migrated.find(a => a.email === 'new@example.com')?.week?.used, 25)
  const refreshed = buildAccounts([old, { ...meter, quotaSource: 'login-timeline' }, { ...other, quotaSource: 'account-api' }], NOW)
  assert.equal(refreshed.find(a => a.email === 'old@example.com')?.week?.used, 25)
  const otherProviders = everyKindOfRow(NOW).filter(row => row.provider !== 'openai')
  const complete = buildAccounts([...otherProviders, old, { ...meter, quotaSource: 'login-timeline' }, { ...other, quotaSource: 'account-api' }], NOW)
  assert.deepEqual(complete.filter(account => account.provider !== 'openai'), buildAccounts(otherProviders, NOW), 'Codex recovery must preserve every other provider')
  const recovered = complete.find(account => account.email === 'old@example.com')!
  assert.equal(recovered.week?.resetsAt, NOW + 24 * H)
  assert.equal(recovered.week?.observedAt, NOW - 1000)
  const independent = buildAccounts([{ ...meter,label:'same@example.com',quotaSource:'account-api' },{ ...other,label:'same@example.com',quotaSource:'account-api' }],NOW)
  assert.equal(independent.length,2)
  assert.notEqual(accountTrackingKey(independent[0]),accountTrackingKey(independent[1]))
}

// A stored "paused" from an older collector is not a block: Claude only marks which limit it leads with.
{
  const rows: LimitRow[] = [
    { ...base, id: '1', provider: 'anthropic', source: 'claude-code', window: 'session', usedPercent: 0, resetsAt: iso(3 * H), status: 'ok' },
    { ...base, id: '2', provider: 'anthropic', source: 'claude-code', window: 'week', usedPercent: 16, resetsAt: iso(90 * H), status: 'paused' },
  ]
  const [a] = buildAccounts(rows, NOW)
  assert.equal(a.state, 'ready')
  assert.equal(a.week?.used, 16)
}

// A full session blocks until it resets; a later full week outranks it.
{
  const rows: LimitRow[] = [
    { ...base, id: '1', provider: 'anthropic', source: 'claude-code', window: 'session', usedPercent: 100, resetsAt: iso(2 * H), status: 'full' },
    { ...base, id: '2', provider: 'anthropic', source: 'claude-code', window: 'week', usedPercent: 40, resetsAt: iso(90 * H) },
  ]
  const [a] = buildAccounts(rows, NOW)
  assert.equal(a.state, 'blocked')
  assert.equal(a.blockedBy?.window, 'session')
  rows[1] = { ...rows[1], usedPercent: 100, status: 'full' }
  assert.equal(buildAccounts(rows, NOW)[0].blockedBy?.window, 'week')
}

// A full week whose reset has passed is a full week again: 0% used, the next reset a week on, the passed one kept.
{
  const rows: LimitRow[] = [{ ...base, id: '1', provider: 'openai', source: 'codex', window: 'week', usedPercent: 100, resetsAt: iso(-H), status: 'full' }]
  const [a] = buildAccounts(rows, NOW)
  assert.equal(a.state, 'ready')
  assert.equal(weeklyMeter(a)?.used, 0)
  assert.equal(a.week?.full, false)
  assert.equal(a.week?.passedAt, NOW - H)
  assert.equal(a.week?.resetsAt, NOW - H + 7 * 24 * H)
  // Weeks later, the next reset still lies ahead; a reset exactly now rolls a whole week on.
  assert.equal(buildAccounts(rows, NOW + 20 * 24 * H)[0].week?.resetsAt, NOW - H + 21 * 24 * H)
  assert.equal(buildAccounts([{ ...rows[0], resetsAt: iso(0) }], NOW)[0].week?.resetsAt, NOW + 7 * 24 * H)
  // It sorts above a week with some quota left, which sorts above one used up.
  const left: LimitRow = { ...rows[0], id: '2', acct: 'b', label: 'b@example.com', usedPercent: 40, status: 'ok', resetsAt: iso(5 * H) }
  const gone: LimitRow = { ...rows[0], id: '3', acct: 'c', label: 'c@example.com', resetsAt: iso(2 * H) }
  assert.deepEqual(sortByAvailability(buildAccounts([gone, left, { ...rows[0], label: 'a@example.com' }], NOW)).map((x) => x.email), ['a@example.com', 'b@example.com', 'c@example.com'])
}

// A full model-scoped week blocks that model only.
{
  const rows: LimitRow[] = [
    { ...base, id: '1', provider: 'anthropic', source: 'claude-code', window: 'week', usedPercent: 50, resetsAt: iso(90 * H) },
    { ...base, id: '2', provider: 'anthropic', source: 'claude-code', window: 'week', scope: 'Fable', usedPercent: 100, resetsAt: iso(90 * H), status: 'full' },
  ]
  const [a] = buildAccounts(rows, NOW)
  assert.equal(a.state, 'ready')
  assert.equal(a.scoped[0].full, true)
}

// The Fable week is shown on its own line: a current reading with its reset, or "reset passed" once it has.
{
  const rows: LimitRow[] = [
    { ...base, id: '1', provider: 'anthropic', source: 'claude-code', window: 'week', usedPercent: 40, resetsAt: iso(90 * H) },
    { ...base, id: '2', provider: 'anthropic', source: 'claude-code', window: 'week', scope: 'Fable', usedPercent: 70, resetsAt: iso(30 * H) },
  ]
  const [a] = buildAccounts(rows, NOW)
  const [fable] = scopedWeekMeters(a)
  assert.equal(fable.meter.scope, 'Fable')
  assert.equal(fable.current?.used, 70)
  assert.equal(fable.current?.resetsAt, NOW + 30 * H)
  // Past its reset the Fable week is fully available again, with the next reset a week on.
  const later = scopedWeekMeters(buildAccounts(rows, NOW + 31 * H)[0])[0].current
  assert.equal(later?.used, 0)
  assert.equal(later?.resetsAt, NOW + 30 * H + 7 * 24 * H)
}

// Plan-only accounts have no meter; internal tier codes are not plan names.
{
  const rows: LimitRow[] = [
    { ...base, id: '1', provider: 'xai', source: 'grok-cli', window: 'plan', plan: 'SuperGrok Heavy' },
    { ...base, id: '2', provider: 'anthropic', source: 'claude-code', window: 'week', plan: 'default_raven', usedPercent: 3, resetsAt: iso(H) },
  ]
  const accounts = buildAccounts(rows, NOW)
  assert.deepEqual(accounts.map((a) => a.provider), ['anthropic', 'xai'])
  assert.equal(accounts[0].plan, '')
  assert.equal(accounts[1].state, 'unknown')
  assert.equal(accounts[1].plan, 'SuperGrok Heavy')
}

// Those rows cover every state.
{
  const states = new Set(buildAccounts(everyKindOfRow(NOW), NOW).map((a) => a.state))
  assert.deepEqual([...states].sort(), ['blocked', 'ready', 'unknown'])
}

// Newer reported plans outrank older window snapshots regardless of API row order.
{
  const old: LimitRow = { ...base, id: 'old-plan', provider: 'openai', source: 'codex', window: 'week', plan: 'Plus', observedAt: iso(-2 * H) }
  const recent: LimitRow = { ...old, id: 'new-plan', window: 'session', plan: 'Pro', observedAt: iso(-H) }
  assert.equal(buildAccounts([old, recent], NOW)[0].plan, 'Pro')
  assert.equal(buildAccounts([recent, old], NOW)[0].plan, 'Pro')
  assert.equal(buildAccounts([{ ...old, plan: 'DEFAULT_RAVEN' }], NOW)[0].plan, '')
  assert.equal(buildAccounts([{ ...old, plan: undefined }], NOW)[0].plan, '')
}

assert.equal(countdown(2 * H + 14 * 60_000 + 3_000), '2h 14m')
assert.equal(countdown(12 * 60_000 + 5_000), '12m 05s')
assert.equal(countdown(45_000), '45s')
assert.equal(countdown(50 * H), '2d 2h')

// Weekly comparisons include a real 0% reading, but never missing or invalid readings.
{
  const row: LimitRow = { ...base, id: 'week', provider: 'openai', source: 'codex', window: 'week', usedPercent: 0, resetsAt: iso(7 * 24 * H) }
  const [zero] = buildAccounts([row], NOW)
  assert.equal(weeklyMeter(zero)?.used, 0)
  assert.equal(zero.state, 'ready')
  for (const change of [{ usedPercent: undefined }, { usedPercent: NaN }, { usedPercent: -1 }, { usedPercent: 101 }, { observedAt: 'invalid' }]) {
    const [account] = buildAccounts([{ ...row, ...change }], NOW)
    assert.equal(weeklyMeter(account), undefined)
    assert.equal(account.state, 'unknown')
  }
}

// Explicit full status still blocks without a percentage; offset timestamps reset at the exact instant.
{
  const row: LimitRow = { ...base, id: 'full', provider: 'anthropic', source: 'claude-code', window: 'week', status: 'full', resetsAt: '2026-10-01T22:00:00+09:00' }
  const [full] = buildAccounts([row], NOW)
  assert.equal(full.state, 'blocked')
  assert.equal(weeklyMeter(full), undefined)
  assert.equal(full.blockedBy?.resetsAt, NOW + H)
  assert.equal(buildAccounts([row], NOW + H)[0].state, 'ready')
  const [unparsed] = buildAccounts([{ ...row, resetsAt: '2026-10-01T20:00:00', status: 'ok', usedPercent: 25 }], NOW)
  assert.equal(unparsed.week?.resetsAt, null)
  assert.equal(weeklyMeter(unparsed)?.used, 25)
}

// Both colours share the same direction: more used or a longer wait is worse, with safe bounds.
{
  assert.equal(severityColor(-1), severityColor(0))
  assert.equal(severityColor(2), severityColor(1))
  assert.equal(severityColor(0.5), 'rgb(224, 173, 67)')
  assert.notEqual(severityColor(NaN), severityColor(0))
  assert.equal(resetSeverity(NOW - H, NOW), 0)
  assert.equal(resetSeverity(NOW + 3.5 * 24 * H, NOW), 0.5)
  assert.equal(resetSeverity(NOW + 8 * 24 * H, NOW), 1)
  assert.equal(resetSeverity(null, NOW), null)
  assert.equal(resetSeverity(Infinity, NOW), null)
}

// Large countdowns keep meaningful units; invalid values must not imply a reset is due now.
{
  assert.deepEqual(countdownParts(78 * H), [{ value: 3, unit: 'day' }, { value: 6, unit: 'hour' }])
  assert.deepEqual(countdownParts(-1), [{ value: 0, unit: 'second' }])
  assert.deepEqual(countdownParts(NaN), [])
  assert.equal(countdown(NaN), '—')
}

// Tracking survives new row IDs, plan changes, machine account IDs, and email casing; providers stay separate.
{
  const row: LimitRow = { ...base, id: 'old-row', provider: 'openai', source: 'codex', acct: 'machine-a-account', window: 'week', usedPercent: 20, resetsAt: iso(90 * H) }
  const updated: LimitRow = { ...row, id: 'new-row', acct: 'machine-b-account', label: ' A@Example.COM ', plan: 'Pro', observedAt: iso(-1000) }
  const [before] = buildAccounts([row], NOW)
  const [after] = buildAccounts([updated], NOW)
  assert.equal(accountTrackingKey(before), accountTrackingKey(after))
  assert.equal(before.key, after.key)
  assert.equal(buildAccounts([row, updated], NOW).length, 1)
  const [anotherProvider] = buildAccounts([{ ...row, provider: 'anthropic', source: 'claude-code' }], NOW)
  assert.notEqual(accountTrackingKey(before), accountTrackingKey(anotherProvider))
  const [unlabeled] = buildAccounts([{ ...row, label: '' }], NOW)
  const [unlabeledRefresh] = buildAccounts([{ ...row, id: 'another-row', label: '', plan: 'Plus' }], NOW)
  assert.equal(accountTrackingKey(unlabeled), accountTrackingKey(unlabeledRefresh))
  const [otherUnlabeled] = buildAccounts([{ ...row, label: '', acct: 'another-account' }], NOW)
  assert.notEqual(accountTrackingKey(unlabeled), accountTrackingKey(otherUnlabeled))
}

// Defaults are established once; lapsing, disappearing and returning never overwrite a user's choices.
{
  const rows: LimitRow[] = [
    { ...base, id: 'meter', provider: 'openai', source: 'codex', window: 'week', usedPercent: 0, resetsAt: iso(H) },
    { ...base, id: 'no-meter', provider: 'xai', source: 'grok-cli', window: 'plan' },
  ]
  const accounts = buildAccounts(rows, NOW)
  const [metered, noMeter] = accounts
  const initial = initializeTracking(accounts, {})
  // A new account is tracked whether or not its first row is a weekly reading (owner direction 2026-11-02).
  assert.equal(initial[accountTrackingKey(metered)], true)
  assert.equal(initial[accountTrackingKey(noMeter)], true)
  assert.equal(trackedChoice({}, noMeter), true)
  assert.equal(initializeTracking(buildAccounts(rows, NOW + 2 * H), initial), initial)
  assert.equal(initializeTracking([], initial), initial)
  const explicit = { ...initial, [accountTrackingKey(metered)]: false, [accountTrackingKey(noMeter)]: false }
  assert.equal(initializeTracking(accounts, explicit), explicit)
  assert.equal(initializeTracking(buildAccounts(rows, NOW + 2 * H), explicit), explicit)
  const [newAccount] = buildAccounts([{ ...rows[0], label: 'new@example.com' }], NOW)
  const expanded = initializeTracking([...accounts, newAccount], explicit)
  assert.notEqual(expanded, explicit)
  assert.equal(expanded[accountTrackingKey(newAccount)], true)
  assert.equal(expanded[accountTrackingKey(metered)], false)
  assert.equal(expanded[accountTrackingKey(noMeter)], false)
  assert.equal(Object.hasOwn(explicit, accountTrackingKey(newAccount)), false)
}

// Browser storage is untrusted: malformed shapes/types cannot silently opt accounts in or out.
{
  for (const raw of [null, '', '{broken', 'null', '[]', 'true', '42']) assert.deepEqual(parseTracking(raw), {})
  assert.deepEqual(parseTracking('{"checked":true,"unchecked":false,"string":"false","number":0,"nil":null,"":true}'), { checked: true, unchecked: false })
  const stored = { '["openai","email","a@example.com"]': false, '["xai","email","a@example.com"]': true }
  assert.deepEqual(parseTracking(JSON.stringify(stored)), stored)
}

// Owner clarifications affect only one account and one source plan; new provider information wins.
{
  const row: LimitRow = { ...base, id: 'plan', provider: 'openai', source: 'codex', window: 'plan', plan: 'Pro' }
  const [account] = buildAccounts([row], NOW)
  const overrides = { [accountTrackingKey(account)]: { name: 'Pro 200', reportedPlan: ' pro ' } }
  assert.equal(buildAccounts([row], NOW, overrides)[0].plan, 'Pro 200')
  assert.equal(buildAccounts([{ ...row, label: 'other@example.com' }], NOW, overrides)[0].plan, 'Pro')
  assert.equal(buildAccounts([{ ...row, provider: 'anthropic', source: 'claude-code' }], NOW, overrides)[0].plan, 'Pro')
  assert.equal(buildAccounts([{ ...row, plan: 'Plus' }], NOW, overrides)[0].plan, 'Plus')
  assert.equal(buildAccounts([{ ...row, plan: 'Pro 400' }], NOW, overrides)[0].plan, 'Pro 400')
  const missing: LimitRow = { ...row, provider: 'anthropic', source: 'claude-code', plan: undefined }
  const [unknown] = buildAccounts([missing], NOW)
  const free = { [accountTrackingKey(unknown)]: { name: 'Free', reportedPlan: '' } }
  assert.equal(buildAccounts([missing], NOW, free)[0].plan, 'Free')
  assert.equal(buildAccounts([{ ...missing, label: 'other@example.com' }], NOW, free)[0].plan, '')
  assert.equal(buildAccounts([{ ...missing, plan: 'Max (5x)' }], NOW, free)[0].plan, 'Max (5x)')
}

// Plan-label storage accepts only bounded explicit string pairs, including an intentionally unknown source.
{
  for (const raw of [null, '{broken', 'null', '[]', '42']) assert.deepEqual(parsePlanOverrides(raw), {})
  assert.deepEqual(parsePlanOverrides(JSON.stringify({
    valid: { name: ' Free ', reportedPlan: '' },
    invalid: { name: 'Pro 200' },
    number: { name: 200, reportedPlan: 'Pro' },
    blank: { name: ' ', reportedPlan: '' },
    long: { name: 'x'.repeat(81), reportedPlan: '' },
    control: { name: 'Free\n', reportedPlan: '' },
  })), { valid: { name: 'Free', reportedPlan: '' } })
}

// One email (one login) that is both a Team seat and a personal Max plan is two accounts, each with its own
// plan, organisation and meters (owner report 2026-10-09: "they are separate distinct accounts").
const team: LimitRow = { ...base, id: 't-week', provider: 'anthropic', source: 'claude-code', acct: 'a_1111111111111111', window: 'week',
  label: 'dm@example.com', name: 'Example Team', plan: 'Team', org: 'a_00000000000000e1', orgKind: 'team', usedPercent: 97, resetsAt: iso(30 * H) }
const personal: LimitRow = { ...team, id: 'p-week', name: 'Dm Example', plan: 'Max (20x)', org: 'a_00000000000000e2', orgKind: 'personal', usedPercent: 23, resetsAt: iso(100 * H) }
{
  const teamSession: LimitRow = { ...team, id: 't-session', window: 'session', usedPercent: 100, status: 'full', resetsAt: iso(2 * H) }
  const accounts = buildAccounts([team, teamSession, personal], NOW)
  assert.equal(accounts.length, 2)
  const [max, seat] = accounts
  assert.deepEqual([max.label, seat.label], ['dm@example.com · Max (20x)', 'dm@example.com · Team'])
  assert.deepEqual([max.week?.used, seat.week?.used], [23, 97])
  assert.deepEqual([max.state, seat.state], ['ready', 'blocked'])
  assert.deepEqual([max.org, seat.org, max.orgKind, seat.orgKind], ['Dm Example', 'Example Team', 'personal', 'team'])
  assert.notEqual(max.key, seat.key)
  assert.notEqual(accountTrackingKey(max), accountTrackingKey(seat))
  // Without a plan the organisation tells them apart.
  const [unnamed] = buildAccounts([{ ...team, plan: undefined }], NOW)
  assert.equal(unnamed.label, 'dm@example.com · Example Team')
  // Two Team organisations of one email are two accounts; a personal plan's upgrade is the same account.
  assert.equal(buildAccounts([team, { ...team, id: 't2', name: 'Other Team', org: 'a_00000000000000e3' }], NOW).length, 2)
  const upgraded = buildAccounts([personal, { ...personal, id: 'p2', plan: 'Max (5x)', name: 'Renamed', observedAt: iso(-2 * 60_000) }], NOW)
  assert.equal(upgraded.length, 1)
  assert.equal(accountTrackingKey(upgraded[0]), accountTrackingKey(max))
}

// Rows from an older collector (no organisation) while machines run mixed versions, for the same login (acct).
{
  const labels = (rows: LimitRow[]) => buildAccounts(rows, NOW).map((a) => a.label)
  const old = (over: Partial<LimitRow>): LimitRow => ({ ...base, id: 'old-week', provider: 'anthropic', source: 'claude-code', acct: team.acct,
    window: 'week', label: 'dm@example.com', usedPercent: 40, resetsAt: iso(30 * H), ...over })
  // An old collector on the Team seat while a new one is on the personal plan: the Team keeps its own line.
  const oldTeam = [old({ name: 'Example Team', plan: 'Team', observedAt: iso(-2 * H) }), old({ id: 'old-session', window: 'session', name: 'Example Team', plan: 'Team', usedPercent: 10, resetsAt: iso(H) })]
  const mixed = buildAccounts([...oldTeam, personal], NOW)
  assert.deepEqual(mixed.map((a) => a.label), ['dm@example.com · Max (20x)', 'dm@example.com · Team'])
  assert.deepEqual(mixed.map((a) => [a.week?.used, a.session?.used]), [[23, undefined], [40, 10]])
  // An old collector on another machine, same Team seat, with newer readings: they join the Team account, one line.
  const newerElsewhere = old({ name: 'Example Team', plan: 'Team', usedPercent: 99, observedAt: iso(-1000) })
  const joined = buildAccounts([newerElsewhere, team, personal], NOW)
  assert.deepEqual(joined.map((a) => a.label), ['dm@example.com · Max (20x)', 'dm@example.com · Team'])
  assert.equal(joined[1].week?.used, 99)
  assert.equal(joined[1].orgKind, 'team')
  // ... and an older reading of a window the Team account has newer is left out.
  assert.equal(buildAccounts([{ ...newerElsewhere, observedAt: iso(-H) }, team], NOW)[0].week?.used, 97)
  // Upgrade: the personal plan's valid week, read by the old collector before the switch to the Team seat, stays.
  const before = old({ name: 'Dm Example', plan: 'Max (20x)', usedPercent: 55, observedAt: iso(-3 * H), resetsAt: iso(90 * H) })
  const upgraded = buildAccounts([before, team], NOW)
  assert.deepEqual(upgraded.map((a) => [a.label, a.week?.used]), [['dm@example.com · Max (20x)', 55], ['dm@example.com · Team', 97]])
  // When the personal plan reports itself, the old reading joins it, and only while it is the newer one.
  assert.deepEqual(labels([before, team, personal]), ['dm@example.com · Max (20x)', 'dm@example.com · Team'])
  // A Team row must name the same organisation to join it.
  assert.deepEqual(labels([old({ name: 'Other Team', plan: 'Team' }), team]), ['dm@example.com · Team', 'dm@example.com · Team · organisation unknown'])
  // An old row naming no plan says its organisation is unknown; an old Team row with no plan joins by name.
  assert.deepEqual(labels([old({}), team]), ['dm@example.com · organisation unknown', 'dm@example.com · Team'])
  assert.deepEqual(labels([old({ name: 'Example Team', observedAt: iso(-1000) }), team]), ['dm@example.com · Team'])
  // An old bare plan row adds nothing beside the login's organisation-aware accounts.
  assert.deepEqual(labels([old({ window: 'plan', usedPercent: undefined, resetsAt: null }), team]), ['dm@example.com · Team'])
  // An old extra-usage row (no reset) whose plan matches none of them is a leftover whose id is never written again.
  assert.deepEqual(labels([old({ id: 'old-extra', window: 'extra', plan: 'Pro', usedPercent: 12, resetsAt: null }), team]), ['dm@example.com · Team'])
  // Another login's old rows are untouched, and old rows of one email still merge across machines.
  const legacy = old({ id: 'legacy', observedAt: iso(-2 * H) })
  const elsewhere = old({ id: 'elsewhere', acct: 'a_2222222222222222', window: 'session', resetsAt: iso(H) })
  const merged = buildAccounts([legacy, elsewhere], NOW)
  assert.equal(merged.length, 1)
  assert.equal(merged[0].orgKind, '')
  assert.equal(merged[0].label, 'dm@example.com')
}

// A Team organisation's identity is its hash: a rename keeps the account, its line and its saved choice.
{
  const renamed: LimitRow = { ...team, id: 't-renamed', name: 'Renamed Team', observedAt: iso(-1000) }
  const [one] = buildAccounts([team], NOW)
  const both = buildAccounts([team, renamed], NOW)
  assert.equal(both.length, 1)
  assert.equal(accountTrackingKey(both[0]), accountTrackingKey(one))
  assert.ok(accountTrackingKey(one).includes(team.org as string))
  // A choice saved under the organisation's name (before the hash was used) still applies.
  const byName = JSON.stringify(['anthropic', 'email', 'dm@example.com', 'team', 'example team'])
  assert.equal(trackedChoice({ [byName]: false }, one), false)
  assert.equal(trackedChoice({ [byName]: false, [JSON.stringify(['anthropic', 'email', 'dm@example.com'])]: true }, one), false)
  // An account with no email keeps the choice saved under its identity before organisations were reported.
  const noEmail: LimitRow = { ...personal, label: undefined }
  const [anon] = buildAccounts([noEmail], NOW)
  const before = JSON.stringify(['anthropic', 'account', `anthropic|${personal.acct}`])
  assert.notEqual(accountTrackingKey(anon), before)
  assert.equal(trackedChoice({ [before]: false }, anon), false)
  assert.equal(initializeTracking([anon], { [before]: false })[accountTrackingKey(anon)], false)
}

// Screen readers can tell the accounts of one email apart.
{
  const accounts = buildAccounts([team, personal, { ...team, id: 't2', name: 'Other Team', org: 'a_00000000000000e3' }], NOW)
  const names = accounts.map(accountName)
  assert.equal(new Set(names).size, 3)
  assert.ok(names.includes('dm@example.com · Team · Example Team'))
  assert.ok(names.includes('dm@example.com · Max (20x)'))
}

// A full meter that never said when it resets stops blocking once a whole window has passed since the reading.
{
  const row: LimitRow = { ...base, id: 'full', provider: 'anthropic', source: 'claude-code', window: 'session', usedPercent: 100, status: 'full', resetsAt: null, observedAt: iso(-4 * H) }
  assert.equal(buildAccounts([row], NOW)[0].state, 'blocked')
  const [later] = buildAccounts([row], NOW + 2 * H)
  assert.equal(later.state, 'unknown')
  assert.equal(later.session?.lapsed, true)
  const week: LimitRow = { ...row, window: 'week', observedAt: iso(-6 * 24 * H) }
  assert.equal(buildAccounts([week], NOW)[0].state, 'blocked')
  assert.equal(buildAccounts([week], NOW + 25 * H)[0].state, 'unknown')
  // A window of unknown length keeps its reading, and so does a source whose windows of that name vary in length.
  assert.equal(buildAccounts([{ ...row, window: '90m', observedAt: iso(-30 * 24 * H) }], NOW)[0].scoped[0].full, true)
  assert.equal(buildAccounts([{ ...week, provider: 'openai', source: 'codex' }], NOW + 25 * H)[0].state, 'blocked')
}

// Saved choices made per email carry over to each organisation's account, and a new choice is kept per account.
{
  const legacyKey = JSON.stringify(['anthropic', 'email', 'dm@example.com'])
  const accounts = buildAccounts([team, personal], NOW)
  const [max, seat] = accounts
  assert.equal(trackedChoice({}, max), true)
  assert.equal(trackedChoice({ [legacyKey]: false }, max), false)
  assert.equal(trackedChoice({ [legacyKey]: false, [accountTrackingKey(max)]: true }, max), true)
  const migrated = initializeTracking(accounts, { [legacyKey]: false })
  assert.equal(migrated[accountTrackingKey(max)], false)
  assert.equal(migrated[accountTrackingKey(seat)], false)
  assert.equal(migrated[legacyKey], false)
  const chosen = { ...migrated, [accountTrackingKey(seat)]: true }
  assert.equal(initializeTracking(accounts, chosen), chosen)
  assert.equal(trackedChoice(chosen, seat), true)
  assert.equal(trackedChoice(chosen, max), false)
  // A legacy account keeps its key.
  const [legacy] = buildAccounts([{ ...team, orgKind: undefined, org: undefined }], NOW)
  assert.equal(accountTrackingKey(legacy), legacyKey)
  // Plan labels too: a label saved per email applies until one is saved per account.
  const planless: LimitRow[] = [{ ...team, plan: undefined }, { ...personal, plan: undefined }]
  const relabelled = buildAccounts(planless, NOW, { [legacyKey]: { name: 'Free', reportedPlan: '' } })
  assert.deepEqual(relabelled.map((a) => a.plan), ['Free', 'Free'])
  const [planlessMax] = buildAccounts([planless[1]], NOW)
  const specific = { [legacyKey]: { name: 'Free', reportedPlan: '' }, [accountTrackingKey(planlessMax)]: { name: 'Max 20x', reportedPlan: '' } }
  assert.deepEqual(buildAccounts(planless, NOW, specific).map((a) => [a.orgKind, a.plan]).sort(), [['personal', 'Max 20x'], ['team', 'Free']])
}

// One email with a Team seat and a personal plan, its older collector's row hidden.
{
  const both = buildAccounts(everyKindOfRow(NOW), NOW).filter((a) => a.email === 'both@example.dev')
  assert.deepEqual(both.map((a) => a.label), ['both@example.dev · Max (20x)', 'both@example.dev · Team'])
}

console.log('limits.test.ts: ok')

// The reset countdown is always to the minute, with no zero days (owner direction 2026-10-11).
{
  const M = 60_000
  const fmt = (ms: number) => resetClock(ms).map((p) => `${p.value}${p.unit}`).join(' ')
  assert.equal(fmt((2 * 1440 + 6 * 60 + 12) * M), '2d 6h 12m')
  assert.equal(fmt((2 * 1440 + 5) * M), '2d 0h 5m')
  assert.equal(fmt((6 * 60 + 29) * M), '6h 29m')
  assert.equal(fmt(29 * M), '29m')
  assert.equal(fmt(10_000), '1m')
}

// A provider's accounts: quota left, most first; then none left, soonest reset first; then no weekly reading.
{
  const at = (h: number) => NOW + h * H
  const acct = (key: string, used: number | undefined, resetH: number, full = false) => ({
    key, week: used === undefined ? undefined : { used, full, resetsAt: at(resetH), observedAt: NOW - 60_000 },
  }) as unknown as Account
  const order = sortByAvailability([
    acct('empty-late', 100, 54, true), acct('some', 63, 100), acct('none', undefined, 0),
    acct('empty-soon', 100, 6, true), acct('most', 10, 120),
  ]).map((a) => a.key)
  assert.deepEqual(order, ['most', 'some', 'empty-soon', 'empty-late', 'none'])
}

// An account carries its payer from the owner's limits rows (owner direction 2026-11-24).
{
  const payer = { code: 'HLS', name: 'Helios', retired: true }
  const [account] = buildAccounts([
    { ...base, id: 'p'.repeat(32), provider: 'anthropic', source: 'claude-code', window: 'plan', plan: 'max', payer },
    { ...base, id: 'q'.repeat(32), provider: 'anthropic', source: 'claude-code', window: 'week', usedPercent: 10, resetsAt: iso(H) },
  ], NOW)
  assert.deepEqual(account.payer, payer)
}

// Held limit resets and the plan's API credit are not meters: they never become a gauge or block an account
// (owner direction 2026-12-03). The newest reading of each kind of reset counts; none left, or expired, is left out.
{
  const claude = { ...base, provider: 'anthropic' as const, source: 'claude-code' }
  const [account] = buildAccounts([
    { ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) },
    { ...claude, id: 'b'.repeat(32), window: 'resets', scope: 'Weekly', count: 5, resetsAt: iso(9 * 24 * H), observedAt: iso(-2 * H) },
    { ...claude, id: 'c'.repeat(32), window: 'resets', scope: 'Weekly', count: 2, resetsAt: iso(9 * 24 * H), observedAt: iso(-H) },
    { ...claude, id: 'd'.repeat(32), window: 'resets', scope: 'Fable', count: 1, resetsAt: iso(2 * 24 * H) },
    { ...claude, id: 'e'.repeat(32), window: 'resets', scope: 'Session', count: 0 },
    { ...claude, id: 'f'.repeat(32), window: 'resets', scope: 'Full', count: 3, resetsAt: iso(-H) },
    { ...claude, id: '1'.repeat(32), window: 'credit', remaining: 19999, total: 20000, currency: 'USD', resetsAt: iso(30 * 24 * H) },
  ], NOW)
  assert.deepEqual(account.resets.map((held) => [held.kind, held.count]), [['Fable', 1], ['Weekly', 2]])
  assert.equal(resetCount(account), 3)
  assert.deepEqual([account.credit?.remaining, account.credit?.total, account.credit?.currency, account.credit?.monthly], [19999, 20000, 'USD', false])
  // The plan's monthly credit read from claude.ai's billing page (scope "monthly"): the month's amount.
  const [monthly] = buildAccounts([
    { ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) },
    { ...claude, id: '1'.repeat(32), window: 'credit', scope: 'monthly', remaining: 20000, total: 20000, currency: 'USD', resetsAt: iso(10 * 24 * H) },
  ], NOW)
  assert.deepEqual([monthly.credit?.remaining, monthly.credit?.monthly, monthly.credit?.consoleSignedOut], [20000, true, false])
  // What the Console says is left (scope "left", collector 0.4.49) shows in place of the month's amount, which it
  // carries; a later reading signed out of the Console shows the month's amount again, saying so.
  const week = { ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) }
  const month = (status: string, at: number): LimitRow => ({ ...claude, id: '1'.repeat(32), window: 'credit', scope: 'monthly', status, remaining: 20000, total: 20000, currency: 'USD', resetsAt: iso(9 * 24 * H), observedAt: iso(at) })
  const left: LimitRow = { ...claude, id: '2'.repeat(32), window: 'credit', scope: 'left', remaining: 12345, total: 20000, currency: 'USD', resetsAt: iso(8 * 24 * H), observedAt: iso(-H) }
  const [spent] = buildAccounts([week, month('', -H), left], NOW)
  assert.deepEqual([spent.credit?.remaining, spent.credit?.total, spent.credit?.monthly, spent.credit?.consoleSignedOut, spent.credit?.plan], [12345, 20000, false, false, { amount: 20000, nextGrantAt: NOW + 9 * 24 * H }])
  const [since] = buildAccounts([week, month('console-signed-out', -H / 2), { ...left, observedAt: iso(-5 * H) }], NOW)
  assert.deepEqual([since.credit?.remaining, since.credit?.monthly, since.credit?.consoleSignedOut, since.credit?.plan], [20000, true, true, undefined])
  // Another machine signed out of the Console while what is left is fresh: the machine signed in there still speaks.
  const [elsewhere] = buildAccounts([week, month('console-signed-out', -H / 2), left], NOW)
  assert.deepEqual([elsewhere.credit?.remaining, elsewhere.credit?.monthly], [12345, false])
  const [before] = buildAccounts([week, month('console-signed-out', -2 * H), left], NOW)
  assert.deepEqual([before.credit?.remaining, before.credit?.monthly], [12345, false])
  const [never] = buildAccounts([week, month('console-signed-out', -H)], NOW)
  assert.deepEqual([never.credit?.remaining, never.credit?.consoleSignedOut], [20000, true])
  // The machine whose Console said what is left now holds another account there (collector 0.4.59): its last
  // figures come marked, and the page asks for the Console; a later reading on any machine speaks again.
  const gone: LimitRow = { ...left, status: 'console-signed-out', observedAt: iso(-H / 2) }
  const [goneNow] = buildAccounts([week, month('', -H), gone], NOW)
  assert.deepEqual([goneNow.credit?.remaining, goneNow.credit?.monthly, goneNow.credit?.consoleSignedOut], [20000, true, true])
  const [readAgain] = buildAccounts([week, month('', -H), gone, { ...left, id: '3'.repeat(32), observedAt: iso(-H / 4) }], NOW)
  assert.deepEqual([readAgain.credit?.remaining, readAgain.credit?.monthly, readAgain.credit?.consoleSignedOut], [12345, false, false])
  assert.deepEqual([account.scoped.length, account.state, account.week?.used], [0, 'ready', 40])
  assert.equal(money(19999, 'USD'), '$199.99')
  assert.equal(money(20000, 'USD'), '$200')

  // An expired credit, and a reading without an amount, show nothing.
  const [lapsed] = buildAccounts([
    { ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) },
    { ...claude, id: '1'.repeat(32), window: 'credit', remaining: 500, total: 20000, resetsAt: iso(-H) },
  ], NOW)
  assert.equal(lapsed.credit, undefined)
  assert.deepEqual(lapsed.resets, [])
  // Codex names its resets in detail; Claude Code's own record only says that one or more is held.
  const [codex] = buildAccounts([
    { ...base, id: '2'.repeat(32), provider: 'openai', source: 'codex', label: 'owner@example.com', window: 'week', usedPercent: 5, resetsAt: iso(24 * H) },
    { ...base, id: '3'.repeat(32), provider: 'openai', source: 'codex', label: 'owner@example.com', window: 'resets', detail: 'Full reset', count: 2, resetsAt: iso(9 * 24 * H) },
  ], NOW)
  assert.deepEqual(codex.resets.map((held) => [held.kind, held.count, held.atLeast, held.expiresAt]), [['Full reset', 2, false, NOW + 9 * 24 * H]])
  const [some] = buildAccounts([
    { ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) },
    { ...claude, id: '4'.repeat(32), window: 'resets', count: 1, status: 'some', resetsAt: null },
  ], NOW)
  assert.deepEqual(some.resets.map((held) => [held.kind, held.count, held.atLeast, held.expiresAt]), [['', 1, true, null]])
  assert.equal(some.state, buildAccounts([{ ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) }], NOW)[0].state)
  // The Claude website's list names each kind: it replaces "one or more", even when that record is newer.
  const [listed] = buildAccounts([
    { ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) },
    { ...claude, id: '4'.repeat(32), window: 'resets', count: 1, status: 'some', resetsAt: null, observedAt: iso(0) },
    { ...claude, id: '5'.repeat(32), window: 'resets', scope: 'Fable', count: 2, resetsAt: iso(96 * 24 * H), observedAt: iso(-H) },
    { ...claude, id: '6'.repeat(32), window: 'resets', scope: 'Weekly', count: 1, resetsAt: iso(8 * 24 * H), observedAt: iso(-H) },
  ], NOW)
  assert.deepEqual(listed.resets.map((held) => [held.kind, held.count, held.atLeast]), [['Weekly', 1, false], ['Fable', 2, false]])
  // A list read for an account that Claude Code is not signed in to on that machine carries the organisation's hash
  // but not its kind: it joins the login's line for that organisation, not a line of its own.
  const seat = { ...claude, acct: 'a_' + '7'.repeat(16), label: 'seat@example.com' }
  const joined = buildAccounts([
    { ...seat, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H), org: 'o_personal', orgKind: 'personal', plan: 'Max (20x)' },
    { ...seat, id: 'b'.repeat(32), window: 'week', usedPercent: 10, resetsAt: iso(3 * 24 * H), org: 'o_team', orgKind: 'team', name: 'Example Org', plan: 'Team' },
    { ...seat, id: 'c'.repeat(32), window: 'resets', scope: 'Weekly', count: 2, resetsAt: iso(8 * 24 * H), org: 'o_team' },
    // The plan's API credit from the same reading joins the same line.
    { ...seat, id: 'd'.repeat(32), window: 'credit', scope: 'monthly', remaining: 20000, total: 20000, currency: 'USD', resetsAt: iso(10 * 24 * H), org: 'o_team' },
  ], NOW)
  assert.deepEqual(joined.map((a) => [a.orgKind, resetCount(a), a.credit?.remaining ?? 0]).sort(), [['personal', 0, 0], ['team', 2, 20000]])
  // Who reads an account's resets from claude.ai: one row per machine, the newest of each; a reader row adds no
  // reset, and a machine that stopped reading ("removed") is left out. Signed out, or quiet for over three hours, it
  // no longer counts as reading.
  const reader = { ...claude, window: 'resets', scope: 'reader', count: 0 }
  const [watched] = buildAccounts([
    { ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) },
    { ...reader, id: '7'.repeat(32), detail: 'Studio PC', status: 'ok', observedAt: iso(-4 * H) },
    { ...reader, id: '8'.repeat(32), detail: 'Studio PC', status: 'ok', observedAt: iso(-H) },
    { ...reader, id: '9'.repeat(32), detail: 'MacBook', status: 'signed-out', observedAt: iso(-H) },
    { ...reader, id: 'b'.repeat(32), detail: 'Old PC', status: 'removed', observedAt: iso(-H) },
    { ...reader, id: 'c'.repeat(32), detail: 'Laptop', status: 'ok', observedAt: iso(-4 * H) },
    { ...claude, id: '6'.repeat(32), window: 'resets', scope: 'Weekly', count: 1, resetsAt: iso(8 * 24 * H), observedAt: iso(-H) },
  ], NOW)
  assert.deepEqual(watched.readers.map((r) => [r.machine, r.state]), [['Studio PC', 'ok'], ['MacBook', 'signed-out'], ['Laptop', 'stale']])
  assert.deepEqual(watched.resets.map((held) => [held.kind, held.count]), [['Weekly', 1]])
  // A reader that read the account and found nothing still replaces Claude Code's "one or more".
  const [none] = buildAccounts([
    { ...claude, id: '4'.repeat(32), window: 'resets', count: 1, status: 'some', resetsAt: null, observedAt: iso(0) },
    { ...reader, id: '7'.repeat(32), detail: 'Studio PC', status: 'ok', observedAt: iso(-H) },
  ], NOW)
  assert.deepEqual([none.resets.length, none.readers.length], [0, 1])
  const [bare] = buildAccounts([{ ...claude, id: '1'.repeat(32), window: 'credit' }], NOW)
  assert.equal(bare.credit, undefined)

  // An account with both.
  const built = buildAccounts(everyKindOfRow(NOW), NOW)
  const owner = built.find((a) => a.provider === 'anthropic' && a.email === 'owner@example.com')
  assert.deepEqual([owner && resetCount(owner), owner?.resets.map((held) => held.kind), owner?.credit?.remaining], [3, ['Weekly', 'Fable'], 8412])
  assert.equal(resetCount(built.find((a) => a.provider === 'openai' && a.email === 'owner@example.com') as (typeof built)[number]), 2)
}

// Activity gear readings: asleep, idling, then the session count with a tokens-per-minute nudge.
{
  const act = (sessions: number, tokensPerMin: number, agoMs: number) => ({ provider: 'anthropic', acct: 'a', sessions, tokensPerMin, lastActiveAt: iso(-agoMs) })
  assert.equal(activityReading(undefined, NOW).level, 'asleep')
  assert.equal(activityReading(act(0, 0, 3 * H), NOW).tip, 'Asleep · last used 3 h ago')
  assert.equal(activityReading(act(0, 0, 12 * 60_000), NOW).level, 'idling')
  assert.equal(activityReading(act(0, 0, 12 * 60_000), NOW).tip, 'Idling · last used 12 min ago')
  const one = activityReading(act(1, 18_000, 0), NOW)
  assert.deepEqual([one.level, one.tip], ['low', '1 session active · 18k tokens/min'])
  assert.ok(one.load > 1 && one.load < 2)
  assert.equal(activityReading(act(3, 0, 0), NOW).level, 'medium')
  const red = activityReading(act(5, 140_000, 0), NOW)
  assert.deepEqual([red.level, red.load], ['redline', 5])
  assert.ok(red.tip.endsWith('· redline'))
}

// The sign-in button's link: the collector's own scheme, with the account's email and hash.
{
  assert.equal(signInLink({ email: 'dom+x@example.com', acct: 'a_0123456789abcdef' }), 'tokenmaxr://claude-sign-in?email=dom%2Bx%40example.com&acct=a_0123456789abcdef')
  assert.equal(signInLink({ email: '', acct: 'a_1' }), 'tokenmaxr://claude-sign-in?acct=a_1')
  // The Console sign-in link (collector 0.4.49): the same query.
  assert.equal(consoleLink({ email: 'dom@example.com', acct: 'a_1', orgId: 'o_1', orgKind: 'personal' }), 'tokenmaxr://claude-console?email=dom%40example.com&acct=a_1&org=o_1&kind=personal')
}

// A sign-in under way on a machine (collector 0.4.38) is a reader that does not read yet: how it stands, the one that
// says most first; a reading on any machine still wins; a status no collector sends yet counts as a failure.
{
  const claude = { provider: 'anthropic', source: 'claude-code', acct: 'a_' + '5'.repeat(16), acctQ: 'recorded', label: 'way@example.com', org: 'o_1', orgKind: 'personal', observedAt: iso(-H) } as const
  const reader = { ...claude, window: 'resets', scope: 'reader', count: 0 }
  const line = (...readers: Partial<LimitRow>[]) => buildAccounts([
    { ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) },
    ...readers.map((r, i) => ({ ...reader, id: String(i).repeat(32), ...r })),
  ] as LimitRow[], NOW)
  const [open] = line({ detail: 'STUDIO', status: 'window-open', observedAt: iso(-10 * 60_000) }, { detail: 'MINI', status: 'blocked', observedAt: iso(-H) }, { detail: 'TOWER', status: 'something-new', observedAt: iso(-H) })
  assert.equal(buildAccounts([{ ...claude, id: 'a'.repeat(32), window: 'week', usedPercent: 40, resetsAt: iso(3 * 24 * H) }], NOW).length, 1)
  assert.deepEqual(open.readers.map((r) => [r.machine, r.state]), [['STUDIO', 'window-open'], ['MINI', 'blocked'], ['TOWER', 'error']])
  const [read] = line({ detail: 'STUDIO', status: 'blocked' }, { detail: 'MINI', status: 'ok' })
  assert.deepEqual(read.readers.map((r) => r.state), ['ok', 'blocked'])
  const [quiet] = line({ detail: 'STUDIO', status: 'window-open', observedAt: iso(-4 * H) })
  assert.deepEqual(quiet.readers.map((r) => r.state), ['stale'])
  // The button names the line, so the machine reports on it.
  assert.equal(signInLink(open), `tokenmaxr://claude-sign-in?email=way%40example.com&acct=${claude.acct}&org=o_1&kind=personal`)
}

// Antigravity (provider google, source antigravity): primary weekly + 5h meters.
{
  const agy = { provider: 'google', source: 'antigravity', acct: 'a_' + '9'.repeat(16), acctQ: 'recorded', plan: 'Antigravity', label: 'agy@example.com', observedAt: iso(-5 * 60_000) } as const
  const [account] = buildAccounts([
    { ...agy, id: '1'.repeat(32), window: 'week', usedPercent: 12.5, resetsAt: iso(6 * 24 * H), status: 'ok' },
    { ...agy, id: '2'.repeat(32), window: 'session', usedPercent: 4, resetsAt: iso(4 * H), status: 'ok' },
  ], NOW)
  assert.equal(account.provider, 'google')
  assert.equal(account.tool, 'Antigravity')
  assert.equal(account.plan, 'Antigravity')
  assert.equal(availablePercent(weeklyMeter(account)!), 87.5)
  assert.deepEqual(scopedWeekMeters(account), [])
}
