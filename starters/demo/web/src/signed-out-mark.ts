import { useEffect } from 'react'
import { useAuthState } from '@speed/auth-core'
import type { AuthSession } from '@speed/auth-core'

let signedOut = false

/**
 * Records that the viewer chose to sign out, before the logout call is
 * issued. Held in memory only, so a page reload forgets it.
 */
export function markSignedOut(): void {
  signedOut = true
}

function clearSignedOut(): void {
  signedOut = false
}

/**
 * Runs once a logout has settled, whether it succeeded or was refused. A
 * session still authenticated then (the logout was refused without ending
 * it, or another sign-in replaced it meanwhile) forgets the record. A logout
 * that turned the session anonymous keeps it, refused or not.
 */
export function settleSignOut(session: Pick<AuthSession, 'getSnapshot'>): void {
  if (session.getSnapshot().state === 'authenticated') {
    clearSignedOut()
  }
}

/** Reports whether the viewer's own sign-out is the recorded cause of the
 * session ending. */
export function isSignedOut(): boolean {
  return signedOut
}

/**
 * Clears the recorded sign-out when the session becomes authenticated. Mount
 * it once in the always-mounted root.
 */
export function useClearSignedOutOnSignIn(): void {
  const authenticated = useAuthState().state === 'authenticated'
  useEffect(() => {
    if (authenticated) {
      clearSignedOut()
    }
  }, [authenticated])
}
