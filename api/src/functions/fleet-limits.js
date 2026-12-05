import { app } from '@azure/functions'
import { adapt } from '../lib/adapter.js'
import { handleFleetLimits } from '../lib/fleet-limits.js'

// Enrolled machines only: handleFleetLimits checks X-D0M1-Token itself.
app.http('fleetLimits', { methods: ['GET'], authLevel: 'anonymous', route: 'fleet/limits', handler: adapt(handleFleetLimits) })
