import { CONSENT_PATH, INVITATION_PREFIX } from './paths.js'

const STORAGE_KEY = 'speed.sign-in-return'

/** Whether path is an invitation landing: the invitation prefix and one token. */
export function isInvitationLanding(path: string): boolean {
  const prefix = `${INVITATION_PREFIX}/`
  if (!path.startsWith(prefix)) {
    return false
  }
  const token = path.slice(prefix.length)
  return token !== '' && !token.includes('/')
}

/** Whether path is the consent page with a non-empty request. */
export function isConsentLanding(path: string): boolean {
  const prefix = `${CONSENT_PATH}?`
  if (!path.startsWith(prefix)) {
    return false
  }
  const request = new URLSearchParams(path.slice(prefix.length)).get('request')
  return request !== null && request !== ''
}

/** Whether path is an invitation landing or a consent landing. */
export function isSignInReturn(path: string): boolean {
  return isInvitationLanding(path) || isConsentLanding(path)
}

/** Records path when it is a sign-in landing; otherwise clears the record. */
export function rememberSignInReturn(path: string): void {
  if (!isSignInReturn(path)) {
    forgetSignInReturn()
    return
  }
  try {
    window.sessionStorage.setItem(STORAGE_KEY, path)
  } catch {
  }
}

/** Records path when it is an invitation landing; otherwise clears the record. */
export function rememberInvitationReturn(path: string): void {
  if (!isInvitationLanding(path)) {
    forgetSignInReturn()
    return
  }
  try {
    window.sessionStorage.setItem(STORAGE_KEY, path)
  } catch {
  }
}

/** The recorded landing, or null when none is recorded or the value is not a landing. */
export function pendingSignInReturn(): string | null {
  try {
    const path = window.sessionStorage.getItem(STORAGE_KEY)
    return path !== null && isSignInReturn(path) ? path : null
  } catch {
    return null
  }
}

/** The recorded landing when it is an invitation, otherwise null. */
export function pendingInvitationReturn(): string | null {
  const path = pendingSignInReturn()
  return path !== null && isInvitationLanding(path) ? path : null
}

/** Clears the recorded landing. */
export function forgetSignInReturn(): void {
  try {
    window.sessionStorage.removeItem(STORAGE_KEY)
  } catch {
  }
}
