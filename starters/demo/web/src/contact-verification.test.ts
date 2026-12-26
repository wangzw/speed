import { describe, expect, it } from 'vitest'
import {
  contactEmailMissing,
  contactVerificationPending,
  type VerificationProfile,
} from './contact-verification.js'

describe('contactVerificationPending', () => {
  it('answers true only for the pending state', () => {
    const pending: VerificationProfile = {
      verification: { state: 'pending' },
    }
    const verified: VerificationProfile = {
      verification: { state: 'verified' },
    }
    const none: VerificationProfile = { verification: { state: 'none' } }
    expect(contactVerificationPending(pending)).toBe(true)
    expect(contactVerificationPending(verified)).toBe(false)
    expect(contactVerificationPending(none)).toBe(false)
    expect(contactVerificationPending({})).toBe(false)
  })
})

describe('contactEmailMissing', () => {
  it('answers true only for the none state', () => {
    expect(contactEmailMissing({ verification: { state: 'none' } })).toBe(true)
    expect(contactEmailMissing({ verification: { state: 'pending' } })).toBe(
      false,
    )
    expect(contactEmailMissing({ verification: { state: 'verified' } })).toBe(
      false,
    )
    expect(contactEmailMissing({})).toBe(false)
  })
})
