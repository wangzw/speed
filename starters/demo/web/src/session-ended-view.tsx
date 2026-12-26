import { useState } from 'react'
import type { ReactElement } from 'react'
import { SessionEndedScreen } from '@speed/auth-ui'
import { isSignedOut } from './signed-out-mark.js'

/**
 * The session-ended screen both areas render. It says the viewer signed out
 * only when the sign-out was started from the host's account menu, and reads
 * that record once, when it mounts, so a later re-render keeps the same
 * description.
 */
export function SessionEndedView({
  onSignIn,
}: {
  readonly onSignIn: () => void
}): ReactElement {
  const [signedOut] = useState(isSignedOut)
  return <SessionEndedScreen onSignIn={onSignIn} signedOut={signedOut} />
}
