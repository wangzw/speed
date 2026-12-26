import { describe, expect, it } from 'vitest'
import { setLandingNotice, takeLandingNotice } from './landing-notice.js'

describe('landing notice', () => {
  it('returns a stored message once and clears it', () => {
    setLandingNotice('once', 'registered')
    expect(takeLandingNotice('once')).toBe('registered')
    expect(takeLandingNotice('once')).toBeNull()
  })

  it('returns nothing for another key and keeps the stored message', () => {
    setLandingNotice('keep', 'registered')
    expect(takeLandingNotice('other')).toBeNull()
    expect(takeLandingNotice('keep')).toBe('registered')
  })
})
