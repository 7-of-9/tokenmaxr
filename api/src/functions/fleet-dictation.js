import { app } from '@azure/functions'
import { adapt } from '../lib/adapter.js'
import { handleFleetDictation } from '../lib/fleet-github.js'

// Enrolled machines only: handleFleetDictation checks X-D0M1-Token itself.
app.http('fleetDictation', { methods: ['GET', 'PUT', 'DELETE'], authLevel: 'anonymous', route: 'fleet/dictation', handler: adapt(handleFleetDictation) })
