import { describe, expect, it } from 'vitest'
import { settingTypeKey } from './setting-type.js'

describe('settingTypeKey', () => {
  const cases: ReadonlyArray<readonly [string, string]> = [
    ['string', 'settings.type.text'],
    ['int', 'settings.type.integer'],
    ['int8', 'settings.type.integer'],
    ['int16', 'settings.type.integer'],
    ['int32', 'settings.type.integer'],
    ['int64', 'settings.type.integer'],
    ['uint', 'settings.type.unsigned'],
    ['uint8', 'settings.type.unsigned'],
    ['uint16', 'settings.type.unsigned'],
    ['uint32', 'settings.type.unsigned'],
    ['uint64', 'settings.type.unsigned'],
    ['float32', 'settings.type.decimal'],
    ['float64', 'settings.type.decimal'],
    ['bool', 'settings.type.switch'],
    ['time.Duration', 'settings.type.duration'],
  ]

  for (const [type, key] of cases) {
    it(`maps ${type} to ${key}`, () => {
      expect(settingTypeKey(type)).toBe(key)
    })
  }

  it('answers null for a named or text-decoded type outside the table', () => {
    expect(settingTypeKey('account.listingChannel')).toBeNull()
    expect(settingTypeKey('netip.Addr')).toBeNull()
    expect(settingTypeKey('')).toBeNull()
  })
})
