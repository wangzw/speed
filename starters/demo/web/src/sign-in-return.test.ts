import { beforeEach, describe, expect, it } from 'vitest'
import {
  forgetSignInReturn,
  isConsentLanding,
  isInvitationLanding,
  isSignInReturn,
  pendingInvitationReturn,
  pendingSignInReturn,
  rememberInvitationReturn,
  rememberSignInReturn,
} from './sign-in-return.js'

const STORAGE_KEY = 'speed.sign-in-return'

const INVITATION = '/invitations/tok-123'

const CONSENT = '/oauth/consent?request=req-123'

beforeEach(() => {
  window.sessionStorage.clear()
})

describe('the landing a sign-in detour keeps', () => {
  it('returns the invitation landing a registration started from', () => {
    rememberInvitationReturn(INVITATION)

    expect(pendingInvitationReturn()).toBe(INVITATION)
    expect(pendingSignInReturn()).toBe(INVITATION)
  })

  it('returns the consent path with its query', () => {
    rememberSignInReturn(CONSENT)

    expect(pendingSignInReturn()).toBe(CONSENT)
    expect(pendingInvitationReturn()).toBeNull()
  })

  it('clears an earlier landing when the detour started elsewhere', () => {
    rememberSignInReturn(CONSENT)

    rememberSignInReturn('/')

    expect(pendingSignInReturn()).toBeNull()
  })

  it('drops the landing once the visitor is on the way back', () => {
    rememberSignInReturn(CONSENT)

    forgetSignInReturn()

    expect(pendingSignInReturn()).toBeNull()
  })

  it('never returns a stored value that is not a landing', () => {
    window.sessionStorage.setItem(STORAGE_KEY, 'https://example.test/phish')

    expect(pendingSignInReturn()).toBeNull()
  })

  it('refuses an absolute foreign consent landing', () => {
    rememberSignInReturn('https://evil.test/oauth/consent?request=x')

    expect(pendingSignInReturn()).toBeNull()
  })

  it('refuses a protocol-relative foreign consent landing', () => {
    rememberSignInReturn('//evil.test/oauth/consent?request=x')

    expect(pendingSignInReturn()).toBeNull()
  })

  it('does not record a consent landing for a password registration', () => {
    rememberInvitationReturn(CONSENT)

    expect(pendingSignInReturn()).toBeNull()
  })

  it('replaces a consent landing when a password registration starts on an invitation', () => {
    rememberSignInReturn(CONSENT)

    rememberInvitationReturn(INVITATION)

    expect(pendingSignInReturn()).toBe(INVITATION)
  })

  it('does not treat the bare paths or a deeper path as landings', () => {
    rememberSignInReturn('/invitations')
    expect(pendingSignInReturn()).toBeNull()

    rememberSignInReturn('/invitations/tok-123/settings')
    expect(pendingSignInReturn()).toBeNull()

    rememberSignInReturn('/oauth/consent')
    expect(pendingSignInReturn()).toBeNull()

    rememberSignInReturn('/oauth/consent?request=')
    expect(pendingSignInReturn()).toBeNull()
  })

  it('names each landing apart', () => {
    expect(isInvitationLanding(INVITATION)).toBe(true)
    expect(isInvitationLanding(CONSENT)).toBe(false)
    expect(isConsentLanding(CONSENT)).toBe(true)
    expect(isConsentLanding(INVITATION)).toBe(false)
    expect(isSignInReturn(CONSENT)).toBe(true)
    expect(isSignInReturn(INVITATION)).toBe(true)
    expect(isSignInReturn('/')).toBe(false)
  })
})
