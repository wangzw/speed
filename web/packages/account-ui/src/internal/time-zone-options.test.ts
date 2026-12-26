/**
 * buildTimeZoneChoices and matchesTimeZoneQuery pin the grouping, ordering and
 * search behaviour of the time zone options.
 */

import { describe, expect, it } from 'vitest'
import {
  buildTimeZoneChoices,
  COMMON_TIME_ZONES,
  matchesTimeZoneQuery,
  type TimeZoneChoice,
} from './time-zone-options.js'

const FAKE_OFFSETS: Readonly<Record<string, string>> = {
  'America/New_York': 'UTC-05:00',
  'America/Los_Angeles': 'UTC-08:00',
  UTC: 'UTC+00:00',
  'Europe/London': 'UTC+00:00',
  'Europe/Paris': 'UTC+01:00',
  'Asia/Shanghai': 'UTC+08:00',
  'Asia/Tokyo': 'UTC+09:00',
  'Asia/Calcutta': 'UTC+05:30',
  'Africa/Abidjan': 'UTC+00:00',
  'Africa/Cairo': 'UTC+02:00',
  'America/Argentina/Buenos_Aires': 'UTC-03:00',
  'Asia/Kathmandu': 'UTC+05:45',
  'Asia/Katmandu': 'UTC+05:45',
  'Asia/Rangoon': 'UTC+06:30',
  'Asia/Saigon': 'UTC+07:00',
  'Europe/Kiev': 'UTC+02:00',
}

const offsetOf = (zone: string): string => FAKE_OFFSETS[zone] ?? ''

const COMMON_NAMES: Readonly<Record<string, string>> = {
  shanghai: '上海',
  newYork: '纽约',
  tokyo: '东京',
  london: '伦敦',
  paris: '巴黎',
  utc: '协调世界时',
  losAngeles: '洛杉矶',
  denver: '丹佛',
}

const commonCity = (key: string): string => COMMON_NAMES[key] ?? key

const ENGINE_ZONES = [
  'Asia/Tokyo',
  'Africa/Cairo',
  'Africa/Abidjan',
  'America/New_York',
  'Asia/Calcutta',
  'America/Argentina/Buenos_Aires',
  'Asia/Kathmandu',
  'Europe/London',
  'Asia/Shanghai',
]

function build(over: { zones?: readonly string[]; stored?: string; language?: string } = {}) {
  return buildTimeZoneChoices({
    zones: over.zones ?? ENGINE_ZONES,
    stored: over.stored ?? '',
    language: over.language ?? 'en-US',
    offsetOf,
    commonCity,
  })
}

function zonesOf(choices: readonly TimeZoneChoice[], common: boolean): string[] {
  return choices.filter((choice) => choice.common === common).map((choice) => choice.zone)
}

function choiceFor(zone: string): TimeZoneChoice {
  const choice = build({ stored: zone }).find((entry) => entry.zone === zone)
  if (choice === undefined) throw new Error(`no choice for ${zone}`)
  return choice
}

describe('COMMON_TIME_ZONES', () => {
  it('lists nineteen distinct zones with distinct keys', () => {
    expect(COMMON_TIME_ZONES).toHaveLength(19)
    expect(new Set(COMMON_TIME_ZONES.map((entry) => entry.zone)).size).toBe(19)
    expect(new Set(COMMON_TIME_ZONES.map((entry) => entry.key)).size).toBe(19)
  })
})

describe('buildTimeZoneChoices', () => {
  it('puts the common group before the rest, each ordered by offset then city name', () => {
    const choices = build()
    const firstOther = choices.findIndex((choice) => !choice.common)
    expect(choices.slice(0, firstOther).every((choice) => choice.common)).toBe(true)
    expect(choices.slice(firstOther).every((choice) => !choice.common)).toBe(true)

    expect(zonesOf(choices, true)).toEqual([
      'America/Los_Angeles',
      'America/New_York',
      'Europe/London',
      'UTC',
      'Europe/Paris',
      'Asia/Shanghai',
      'Asia/Tokyo',
    ])

    expect(zonesOf(choices, false)).toEqual([
      'America/Argentina/Buenos_Aires',
      'Africa/Abidjan',
      'Africa/Cairo',
      'Asia/Calcutta',
      'Asia/Kathmandu',
    ])
  })

  it('never repeats a common zone in the other group', () => {
    const choices = build()
    const zones = choices.map((choice) => choice.zone)
    expect(new Set(zones).size).toBe(zones.length)
    expect(zonesOf(choices, false)).not.toContain('Asia/Tokyo')
  })

  it('lists a common zone the engine list lacks when its offset is known', () => {
    const choices = build({ zones: ['Africa/Cairo'] })
    expect(zonesOf(choices, true)).toContain('Asia/Shanghai')
  })

  it('omits a common zone whose offset is empty', () => {
    const choices = build()
    expect(choices.map((choice) => choice.zone)).not.toContain('America/Denver')
  })

  it('keeps a stored common zone whose offset is empty, in the other group', () => {
    const choices = build({ stored: 'America/Denver' })
    const stored = choices.filter((choice) => choice.zone === 'America/Denver')
    expect(stored).toEqual([
      { zone: 'America/Denver', city: '丹佛', offset: '', common: false },
    ])
  })

  it('adds a stored zone unknown to both groups to the other group', () => {
    const choices = build({ stored: 'Africa/Nowhere' })
    expect(zonesOf(choices, false)).toContain('Africa/Nowhere')
    const stored = choices.find((choice) => choice.zone === 'Africa/Nowhere')
    expect(stored).toMatchObject({ city: 'Nowhere', offset: '', common: false })
  })

  it('does not duplicate a stored zone already in a group', () => {
    const choices = build({ stored: 'Asia/Tokyo' })
    expect(choices.filter((choice) => choice.zone === 'Asia/Tokyo')).toHaveLength(1)
  })

  it('names a common zone with the interface language and the rest with the identifier segment', () => {
    expect(choiceFor('Asia/Shanghai')).toMatchObject({
      city: '上海',
      offset: 'UTC+08:00',
      common: true,
    })
    expect(choiceFor('America/Argentina/Buenos_Aires')).toMatchObject({
      city: 'Buenos Aires',
      offset: 'UTC-03:00',
      common: false,
    })
  })

  it('orders equal offsets by city name under the given language', () => {
    const sameOffset = (language: string): string[] =>
      zonesOf(
        buildTimeZoneChoices({
          zones: [],
          stored: '',
          language,
          offsetOf: (zone) =>
            zone === 'Asia/Tokyo' || zone === 'Europe/Paris' ? 'UTC+09:00' : '',
          commonCity,
        }),
        true,
      )
    expect(sameOffset('en-US')).toEqual(['Asia/Tokyo', 'Europe/Paris'])
    expect(sameOffset('zh-CN')).toEqual(['Europe/Paris', 'Asia/Tokyo'])
  })

  it('names a zone listed under a city\'s former name by its current name, and finds it by either', () => {
    const renamed = {
      'Asia/Calcutta': ['Kolkata', 'calcutta'],
      'Asia/Katmandu': ['Kathmandu', 'katmandu'],
      'Asia/Rangoon': ['Yangon', 'rangoon'],
      'Asia/Saigon': ['Ho Chi Minh', 'saigon'],
      'Europe/Kiev': ['Kyiv', 'kiev'],
    } as const
    const choices = build({ zones: Object.keys(renamed) })
    for (const [zone, [current, former]] of Object.entries(renamed)) {
      const choice = choices.find((entry) => entry.zone === zone)
      expect(choice).toMatchObject({ city: current, offset: FAKE_OFFSETS[zone] })
      expect(matchesTimeZoneQuery(choice!, current.toLowerCase())).toBe(true)
      expect(matchesTimeZoneQuery(choice!, former)).toBe(true)
    }
    const kolkata = choices.filter((choice) => matchesTimeZoneQuery(choice, 'kolkata'))
    expect(kolkata).toEqual([
      { zone: 'Asia/Calcutta', city: 'Kolkata', offset: 'UTC+05:30', common: false },
    ])
  })

  it('falls back to a default collation for an invalid language tag', () => {
    expect(() => build({ language: 'not a tag' })).not.toThrow()
  })
})

describe('matchesTimeZoneQuery', () => {
  const shanghai: TimeZoneChoice = {
    zone: 'Asia/Shanghai',
    city: '上海',
    offset: 'UTC+08:00',
    common: true,
  }
  const newYork: TimeZoneChoice = {
    zone: 'America/New_York',
    city: 'New York',
    offset: 'UTC-05:00',
    common: false,
  }
  const calcutta: TimeZoneChoice = {
    zone: 'Asia/Calcutta',
    city: 'Calcutta',
    offset: 'UTC+05:30',
    common: false,
  }

  it('matches every choice on an empty or blank query', () => {
    expect(matchesTimeZoneQuery(shanghai, '')).toBe(true)
    expect(matchesTimeZoneQuery(newYork, '   ')).toBe(true)
  })

  it('matches the English city name case-insensitively', () => {
    expect(matchesTimeZoneQuery(shanghai, 'shang')).toBe(true)
    expect(matchesTimeZoneQuery(shanghai, '  SHANG ')).toBe(true)
  })

  it('matches the localized city name', () => {
    expect(matchesTimeZoneQuery(shanghai, '上海')).toBe(true)
  })

  it('matches the identifier with an underscore read as a space', () => {
    expect(matchesTimeZoneQuery(newYork, 'new york')).toBe(true)
    expect(matchesTimeZoneQuery(newYork, 'new_york')).toBe(true)
    expect(matchesTimeZoneQuery(newYork, 'america/new')).toBe(true)
  })

  it('matches the offset with or without the leading zero and the UTC prefix', () => {
    expect(matchesTimeZoneQuery(shanghai, '+8')).toBe(true)
    expect(matchesTimeZoneQuery(shanghai, 'utc+8')).toBe(true)
    expect(matchesTimeZoneQuery(shanghai, 'UTC+08:00')).toBe(true)
    expect(matchesTimeZoneQuery(newYork, '-5')).toBe(true)
    expect(matchesTimeZoneQuery(calcutta, '+5:30')).toBe(true)
    expect(matchesTimeZoneQuery(calcutta, 'utc+05:30')).toBe(true)
  })

  it('keeps offsets apart', () => {
    expect(matchesTimeZoneQuery(shanghai, '+9')).toBe(false)
    expect(matchesTimeZoneQuery(shanghai, '-8')).toBe(false)
    expect(matchesTimeZoneQuery(calcutta, '+5:45')).toBe(false)
    expect(matchesTimeZoneQuery(calcutta, '+8')).toBe(false)

    const at = (offset: string): TimeZoneChoice => ({
      zone: 'Etc/Test',
      city: 'Test',
      offset,
      common: false,
    })
    const plusOne = at('UTC+01:00')
    const minusOne = at('UTC-01:00')
    const plusTen = at('UTC+10:00')
    const minusTen = at('UTC-10:00')
    const widerEast = ['UTC+10:00', 'UTC+10:30', 'UTC+11:00', 'UTC+12:00', 'UTC+12:45', 'UTC+13:00', 'UTC+14:00']
    for (const query of ['+1', 'utc+1', 'UTC+1']) {
      expect(matchesTimeZoneQuery(plusOne, query)).toBe(true)
      for (const offset of widerEast) {
        expect(matchesTimeZoneQuery(at(offset), query)).toBe(false)
      }
    }
    expect(matchesTimeZoneQuery(plusTen, '+10')).toBe(true)
    expect(matchesTimeZoneQuery(plusTen, 'utc+10')).toBe(true)
    expect(matchesTimeZoneQuery(plusOne, '+10')).toBe(false)
    for (const query of ['-1', 'utc-1']) {
      expect(matchesTimeZoneQuery(minusOne, query)).toBe(true)
      expect(matchesTimeZoneQuery(minusTen, query)).toBe(false)
      expect(matchesTimeZoneQuery(at('UTC-11:00'), query)).toBe(false)
      expect(matchesTimeZoneQuery(at('UTC-12:00'), query)).toBe(false)
    }
    expect(matchesTimeZoneQuery(minusTen, '-10')).toBe(true)
    expect(matchesTimeZoneQuery(minusOne, '-10')).toBe(false)
  })

  it('does not match an unrelated query', () => {
    expect(matchesTimeZoneQuery(shanghai, 'zzz')).toBe(false)
    expect(matchesTimeZoneQuery(newYork, 'shang')).toBe(false)
  })

  it('matches by name when the offset is empty', () => {
    const bare: TimeZoneChoice = { zone: 'Africa/Nowhere', city: 'Nowhere', offset: '', common: false }
    expect(matchesTimeZoneQuery(bare, 'nowh')).toBe(true)
    expect(matchesTimeZoneQuery(bare, '+8')).toBe(false)
  })
})
