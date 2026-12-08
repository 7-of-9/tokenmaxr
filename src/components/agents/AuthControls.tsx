import { clearAuth, refreshAuth, useAuthLinks } from './auth'
import type { Owner } from './site'
import './AuthControls.css'
import { clearProjectCache } from './projectUsage'

/** d0m1.com's sign-in (Azure Static Web Apps), quiet grey words at the end of the footer's line, the same as on /ama
 *  (src/home/home.html; owner direction 5-Dec-2026: never in a visitor's way): GitHub or Microsoft, either of the owner's
 *  two accounts, equal (owner direction 7-Dec-2026). The dev server signs in with GitHub only. */
const AuthControls = ({ owner }: { owner: Owner }) => {
  const { signIn, signInMicrosoft, signOut } = useAuthLinks()
  const control = owner.status === 'owner' ? <a href={signOut} title="Sign out" onClick={event => {
    // Clearing the shared store rerenders this same anchor as "sign in".
    // Capture navigation ourselves before its href can change under the click.
    event.preventDefault()
    clearAuth()
    clearProjectCache()
    window.location.assign(signOut)
  }}>sign out</a>
    : owner.status === 'checking' ? <span aria-busy="true">…</span>
    : owner.status === 'unavailable' ? <button type="button" title="Couldn’t check sign-in" onClick={() => void refreshAuth(true)}>sign in unavailable, retry</button>
    : signInMicrosoft ? <>sign in: <a href={signIn} title="Sign in with GitHub">github</a> · <a href={signInMicrosoft} title="Sign in with Microsoft">microsoft</a></>
    : <a href={signIn} title="Sign in with GitHub">sign in</a>
  return <span className="github-auth-controls">{control}</span>
}

export default AuthControls
