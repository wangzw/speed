import { describe, expect, it, vi } from 'vitest'
import {
  formatInstant,
  formatInstantSegments,
  formatTimeZoneOffset,
  isSupportedTimeZone,
  resolveTimeZone,
} from './time.js'

function withBrokenDateTimeFormat(fn: () => void): void {
  const broken = function (): Intl.DateTimeFormat {
    throw new RangeError('test: Intl.DateTimeFormat unavailable')
  } as unknown as typeof Intl.DateTimeFormat
  const spy = vi.spyOn(Intl, 'DateTimeFormat').mockImplementation(broken)
  try {
    fn()
  } finally {
    spy.mockRestore()
  }
}

function withBrowserZone(zone: string, fn: () => void): void {
  const spy = vi
    .spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions')
    .mockReturnValue({
      timeZone: zone,
    } as Intl.ResolvedDateTimeFormatOptions)
  try {
    fn()
  } finally {
    spy.mockRestore()
  }
}

function browserTimeZone(): string | null {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
  return zone === '' ? null : (zone ?? null)
}

describe('isSupportedTimeZone', () => {
  it('accepts a real IANA zone and rejects an unknown one', () => {
    expect(isSupportedTimeZone('Asia/Shanghai')).toBe(true)
    expect(isSupportedTimeZone('UTC')).toBe(true)
    expect(isSupportedTimeZone('Mars/Olympus')).toBe(false)
    expect(isSupportedTimeZone('')).toBe(false)
  })

  it('answers false rather than throwing when the engine refuses to construct', () => {
    withBrokenDateTimeFormat(() => {
      expect(isSupportedTimeZone('Asia/Shanghai')).toBe(false)
    })
  })
})

describe('resolveTimeZone', () => {
  const device = browserTimeZone()

  it('runs with a browser zone distinct from the terminal tier', () => {
    expect(device).not.toBe('UTC')
  })

  it('prefers a stored value the engine accepts', () => {
    expect(resolveTimeZone('Asia/Tokyo')).toBe('Asia/Tokyo')
  })

  it('trims a stored value before accepting it', () => {
    expect(resolveTimeZone('  Asia/Tokyo ')).toBe('Asia/Tokyo')
  })

  it('falls through an empty or absent stored value to the browser zone', () => {
    expect(resolveTimeZone('')).toBe(device)
    expect(resolveTimeZone('   ')).toBe(device)
    expect(resolveTimeZone(null)).toBe(device)
    expect(resolveTimeZone(undefined)).toBe(device)
  })

  it('skips a stored value the engine rejects instead of crashing the render', () => {
    expect(resolveTimeZone('Mars/Olympus')).toBe(device)
  })

  it('lands on UTC when the browser reports a zone the engine rejects', () => {
    withBrowserZone('Mars/Olympus', () => {
      expect(resolveTimeZone('Asia/Tokyo')).toBe('Asia/Tokyo')
      expect(resolveTimeZone('Mars/Olympus')).toBe('UTC')
      expect(resolveTimeZone('')).toBe('UTC')
      expect(resolveTimeZone(null)).toBe('UTC')
    })
  })

  it('answers a zone Intl.DateTimeFormat accepts, for every outcome', () => {
    for (const zone of [
      resolveTimeZone('Asia/Tokyo'),
      resolveTimeZone(''),
      resolveTimeZone('Mars/Olympus'),
    ]) {
      expect(() => new Intl.DateTimeFormat('en-US', { timeZone: zone })).not.toThrow()
    }
  })
})

describe('formatInstant', () => {
  const instant = '2020-01-01T00:00:00Z'

  it('formats string, number and Date inputs identically', () => {
    const date = new Date(instant)
    const expected = new Intl.DateTimeFormat('en-US', {
      dateStyle: 'medium',
      timeStyle: 'short',
      timeZone: 'UTC',
    }).format(date)
    expect(formatInstant(instant, 'en-US', { timeZone: 'UTC' })).toBe(expected)
    expect(formatInstant(date.getTime(), 'en-US', { timeZone: 'UTC' })).toBe(expected)
    expect(formatInstant(date, 'en-US', { timeZone: 'UTC' })).toBe(expected)
  })

  it('renders each style through its documented Intl pair', () => {
    const date = new Date(instant)
    const styles = {
      short: { dateStyle: 'short', timeStyle: 'short' },
      medium: { dateStyle: 'medium', timeStyle: 'short' },
      long: { dateStyle: 'medium', timeStyle: 'long' },
    } as const
    for (const [style, options] of Object.entries(styles)) {
      const expected = new Intl.DateTimeFormat('en-US', {
        ...options,
        timeZone: 'UTC',
      }).format(date)
      expect(
        formatInstant(instant, 'en-US', {
          timeZone: 'UTC',
          style: style as keyof typeof styles,
        }),
      ).toBe(expected)
    }
  })

  it('defaults to the medium tier', () => {
    const date = new Date(instant)
    const expected = new Intl.DateTimeFormat('en-US', {
      dateStyle: 'medium',
      timeStyle: 'short',
      timeZone: 'UTC',
    }).format(date)
    expect(formatInstant(instant, 'en-US', { timeZone: 'UTC' })).toBe(expected)
  })

  it('renders in the given zone and in the engine default when absent', () => {
    const date = new Date(instant)
    expect(formatInstant(instant, 'en-US', { timeZone: 'UTC' })).toBe(
      new Intl.DateTimeFormat('en-US', {
        dateStyle: 'medium',
        timeStyle: 'short',
        timeZone: 'UTC',
      }).format(date),
    )
    expect(formatInstant(instant, 'en-US', { timeZone: 'Asia/Tokyo' })).toBe(
      new Intl.DateTimeFormat('en-US', {
        dateStyle: 'medium',
        timeStyle: 'short',
        timeZone: 'Asia/Tokyo',
      }).format(date),
    )
    expect(formatInstant(instant, 'en-US')).toBe(
      new Intl.DateTimeFormat('en-US', {
        dateStyle: 'medium',
        timeStyle: 'short',
      }).format(date),
    )
  })

  it('answers the empty string for values that carry no instant', () => {
    expect(formatInstant('', 'en-US', { timeZone: 'UTC' })).toBe('')
    expect(formatInstant('   ', 'en-US', { timeZone: 'UTC' })).toBe('')
    expect(formatInstant('not an instant', 'en-US', { timeZone: 'UTC' })).toBe('')
    expect(formatInstant(Number.NaN, 'en-US', { timeZone: 'UTC' })).toBe('')
    expect(formatInstant(new Date(Number.NaN), 'en-US', { timeZone: 'UTC' })).toBe('')
  })

  it('answers the empty string rather than throwing for a language Intl refuses', () => {
    expect(formatInstant(instant, 'not a language!', { timeZone: 'UTC' })).toBe('')
  })

  it('puts the zone name last in the long tier for zh-CN', () => {
    expect(
      formatInstant('2026-12-26T03:36:57Z', 'zh-CN', { timeZone: 'Asia/Shanghai', style: 'long' }),
    ).toBe('2026年12月26日 11:36:57 GMT+8')
  })

  it('leaves the long tier of languages that already end with the zone name as Intl renders it', () => {
    const date = new Date('2026-12-26T03:36:57Z')
    for (const language of ['en-US', 'fr-FR', 'de-DE']) {
      const expected = new Intl.DateTimeFormat(language, {
        dateStyle: 'medium',
        timeStyle: 'long',
        timeZone: 'Asia/Shanghai',
      }).format(date)
      expect(
        formatInstant(date, language, { timeZone: 'Asia/Shanghai', style: 'long' }),
      ).toBe(expected)
    }
  })

  it('leaves the long tier as Intl renders it when what follows the zone name is not plain whitespace', () => {
    const date = new Date('2026-12-26T03:36:57Z')
    const expected = new Intl.DateTimeFormat('zh-TW', {
      dateStyle: 'medium',
      timeStyle: 'long',
      timeZone: 'Asia/Shanghai',
    }).format(date)
    expect(
      formatInstant(date, 'zh-TW', { timeZone: 'Asia/Shanghai', style: 'long' }),
    ).toBe(expected)
  })

  it('reuses one formatter per language, style and zone', () => {
    const date = new Date(instant)
    const expected = new Intl.DateTimeFormat('fr-FR', {
      dateStyle: 'medium',
      timeStyle: 'long',
      timeZone: 'Europe/Paris',
    }).format(date)
    const Original = Intl.DateTimeFormat
    const constructions: unknown[][] = []
    const counting = function (
      this: unknown,
      ...args: unknown[]
    ): Intl.DateTimeFormat {
      constructions.push(args)
      return new Original(...(args as ConstructorParameters<typeof Intl.DateTimeFormat>))
    } as unknown as typeof Intl.DateTimeFormat
    const spy = vi.spyOn(Intl, 'DateTimeFormat').mockImplementation(counting)
    try {
      expect(
        formatInstant(instant, 'fr-FR', { timeZone: 'Europe/Paris', style: 'long' }),
      ).toBe(expected)
      expect(
        formatInstant(date.getTime(), 'fr-FR', {
          timeZone: 'Europe/Paris',
          style: 'long',
        }),
      ).toBe(expected)
      expect(constructions).toHaveLength(1)
    } finally {
      spy.mockRestore()
    }
  })
})

describe('formatTimeZoneOffset', () => {
  it('writes the offset of a zone as UTC plus or minus hours and minutes', () => {
    const at = new Date('2026-01-15T12:00:00Z')
    expect(formatTimeZoneOffset('Asia/Tokyo', at)).toBe('UTC+09:00')
    expect(formatTimeZoneOffset('Asia/Kolkata', at)).toBe('UTC+05:30')
    expect(formatTimeZoneOffset('UTC', at)).toBe('UTC+00:00')
  })

  it('follows daylight saving at the given instant', () => {
    expect(formatTimeZoneOffset('America/New_York', new Date('2026-01-15T12:00:00Z'))).toBe(
      'UTC-05:00',
    )
    expect(formatTimeZoneOffset('America/New_York', Date.parse('2026-07-15T12:00:00Z'))).toBe(
      'UTC-04:00',
    )
  })

  it('answers the empty string for an unknown zone or an invalid instant', () => {
    expect(formatTimeZoneOffset('Mars/Olympus', new Date('2026-01-15T12:00:00Z'))).toBe('')
    expect(formatTimeZoneOffset('Asia/Tokyo', Number.NaN)).toBe('')
  })

  it('defaults to the current instant', () => {
    expect(formatTimeZoneOffset('Asia/Tokyo')).toBe('UTC+09:00')
  })
})

describe('formatInstantSegments', () => {
  const instant = '2026-12-26T10:38:00Z'

  it('splits the zh-CN medium rendering in a zone away from the runner', () => {
    expect(
      formatInstantSegments(instant, 'zh-CN', { timeZone: 'Asia/Shanghai' }),
    ).toEqual({
      date: '2026年12月26日',
      separator: ' ',
      time: '18:38',
    })
  })

  it('keeps the en-US comma in the separator', () => {
    expect(
      formatInstantSegments(instant, 'en-US', { timeZone: 'Asia/Shanghai' }),
    ).toEqual({
      date: 'Dec 26, 2026',
      separator: ', ',
      time: '6:38 PM',
    })
  })

  it('joins back to formatInstant for every style and language', () => {
    for (const language of ['zh-CN', 'en-US']) {
      for (const style of ['short', 'medium', 'long'] as const) {
        const options = { timeZone: 'Asia/Shanghai', style }
        const segments = formatInstantSegments(instant, language, options)
        expect(`${segments.date}${segments.separator}${segments.time}`).toBe(
          formatInstant(instant, language, options),
        )
      }
    }
  })

  it('answers empty segments for values that carry no instant or a refused language', () => {
    const empty = { date: '', separator: '', time: '' }
    expect(formatInstantSegments('', 'en-US', { timeZone: 'UTC' })).toEqual(empty)
    expect(formatInstantSegments('   ', 'en-US', { timeZone: 'UTC' })).toEqual(empty)
    expect(
      formatInstantSegments('not an instant', 'en-US', { timeZone: 'UTC' }),
    ).toEqual(empty)
    expect(formatInstantSegments(Number.NaN, 'en-US', { timeZone: 'UTC' })).toEqual(
      empty,
    )
    expect(
      formatInstantSegments(new Date(Number.NaN), 'en-US', { timeZone: 'UTC' }),
    ).toEqual(empty)
    expect(
      formatInstantSegments(instant, 'not a language!', { timeZone: 'UTC' }),
    ).toEqual(empty)
  })
})
