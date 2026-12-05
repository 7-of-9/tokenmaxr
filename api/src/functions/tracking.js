import { withBrowserSession } from '../lib/browser-session.js'
import { app } from '@azure/functions'
import { adapt } from '../lib/adapter.js'
import { handleTracking } from '../lib/tracking.js'

// Owner only: handleTracking checks x-ms-client-principal itself.
app.http('tracking', { methods: ['GET', 'PUT'], authLevel: 'anonymous', route: 'tracking', handler: adapt(withBrowserSession(handleTracking)) })
