import { clearAuth, refreshAuth, useAuthLinks } from './auth'
import type { Owner } from './site'
import './AuthControls.css'
import { clearProjectCache } from './projectUsage'

/** d0m1.com's GitHub sign-in (Azure Static Web Apps), quiet grey words at the end of the footer's line, the same as on
 *  /ama (src/home/home.html; owner direction 5-Dec-2026: never in a visitor's way). */
const AuthControls = ({ owner }: { owner: Owner }) => {
  const { signIn, signOut } = useAuthLinks()
  const control = owner.status === 'owner' ? <a href={signOut} title="Sign out of GitHub" onClick={event => {
    // Clearing the shared store rerenders this same anchor as "sign in".
    // Capture navigation ourselves before its href can change under the click.
    event.preventDefault()
    clearAuth()
    clearProjectCache()
    window.location.assign(signOut)
  }}>sign out</a>
    : owner.status === 'checking' ? <span aria-busy="true">…</span>
    : owner.status === 'unavailable' ? <button type="button" title="Couldn’t check sign-in" onClick={() => void refreshAuth(true)}>sign in unavailable, retry</button>
    : <a href={signIn} title="Sign in with GitHub">sign in</a>
  return <span className="github-auth-controls">{control}</span>
}

export default AuthControls
