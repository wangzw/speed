import { useEffect } from 'react'
import { useAuthState } from '@speed/auth-core'

/** The local storage key whose presence records that this device has held a session. */
export const DEVICE_SESSION_STORAGE_KEY = 'demo-web.had-session'

/** Reports whether this device has held a session, treating unavailable storage as no history. */
export function hasDeviceSession(): boolean {
  try {
    return window.localStorage.getItem(DEVICE_SESSION_STORAGE_KEY) !== null
  } catch {
    return false
  }
}

/** Marks this device as having held a session; a failed write is ignored. */
export function rememberDeviceSession(): void {
  try {
    window.localStorage.setItem(DEVICE_SESSION_STORAGE_KEY, '1')
  } catch {
  }
}

/** Clears the device's session history; a failed removal is ignored. */
export function forgetDeviceSession(): void {
  try {
    window.localStorage.removeItem(DEVICE_SESSION_STORAGE_KEY)
  } catch {
  }
}

/**
 * Writes the device's session history when the session is authenticated and
 * clears it on a re-login exit. Mount it once in the always-mounted root.
 */
export function useRememberDeviceSession(): void {
  const snapshot = useAuthState()
  const authenticated = snapshot.state === 'authenticated'
  const signInAgain = snapshot.signInAgain !== undefined
  useEffect(() => {
    if (authenticated) {
      rememberDeviceSession()
    } else if (signInAgain) {
      forgetDeviceSession()
    }
  }, [authenticated, signInAgain])
}
