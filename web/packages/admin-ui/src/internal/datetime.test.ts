import { describe, expect, it } from 'vitest'
import { inclusiveUntil, isNullInstant } from './datetime.js'

describe('isNullInstant', () => {
  it('recognizes a null and an absent value without throwing', () => {
    expect(isNullInstant(null)).toBe(true)
    expect(isNullInstant(undefined)).toBe(true)
  })

  it('treats a real instant as present', () => {
    expect(isNullInstant('2026-10-15T12:00:00Z')).toBe(false)
  })
})

describe('inclusiveUntil', () => {
  it('returns the start of the minute after the given minute', () => {
    expect(inclusiveUntil('2026-10-15T11:44:00.000Z')).toBe(
      '2026-10-15T11:45:00.000Z',
    )
  })

  it('floors a reading that carries seconds to its minute before adding one', () => {
    expect(inclusiveUntil('2026-10-15T11:44:59.000Z')).toBe(
      '2026-10-15T11:45:00.000Z',
    )
  })

  it('carries across the hour and the day', () => {
    expect(inclusiveUntil('2026-10-15T23:59:00.000Z')).toBe(
      '2026-10-16T00:00:00.000Z',
    )
  })

  it('floors an instant before 1970 to the start of its own minute', () => {
    expect(inclusiveUntil('1969-12-31T23:59:30Z')).toBe(
      '1970-01-01T00:00:00.000Z',
    )
  })

  it('returns undefined for the last representable instant instead of throwing', () => {
    expect(() => inclusiveUntil('+275760-09-13T00:00:00Z')).not.toThrow()
    expect(inclusiveUntil('+275760-09-13T00:00:00Z')).toBeUndefined()
  })

  it('returns undefined for an unreadable instant', () => {
    expect(inclusiveUntil('not a time')).toBeUndefined()
  })
})
