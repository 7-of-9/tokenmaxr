import { app } from '@azure/functions'
import { adapt } from '../lib/adapter.js'
import { handleFleetDictationStatus } from '../lib/fleet-dictation-status.js'

// Enrolled machines only: handleFleetDictationStatus checks X-D0M1-Token itself.
app.http('fleetDictationStatus', { methods: ['GET', 'PUT'], authLevel: 'anonymous', route: 'fleet/dictation/status', handler: adapt(handleFleetDictationStatus) })
