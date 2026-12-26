import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  readRememberedOrganization,
  rememberOrganization,
} from './organization-memory.js'

const KEY = 'demo-web.current-organization:account-1'
const OTHER_KEY = 'demo-web.current-organization:account-2'

afterEach(() => {
  window.localStorage.removeItem(KEY)
  window.localStorage.removeItem(OTHER_KEY)
  vi.restoreAllMocks()
})

describe('the remembered organization', () => {
  it('reads nothing for an account that never chose one', () => {
    expect(readRememberedOrganization('account-1')).toBeNull()
  })

  it('reads back what was remembered under the per-account key', () => {
    rememberOrganization('account-1', 'globex')

    expect(window.localStorage.getItem(KEY)).toBe('globex')
    expect(readRememberedOrganization('account-1')).toBe('globex')
  })

  it('keeps each account to its own choice', () => {
    rememberOrganization('account-1', 'globex')
    rememberOrganization('account-2', 'acme')

    expect(readRememberedOrganization('account-1')).toBe('globex')
    expect(readRememberedOrganization('account-2')).toBe('acme')
  })

  it('treats an empty value or an empty account as no memory', () => {
    window.localStorage.setItem(KEY, '')
    expect(readRememberedOrganization('account-1')).toBeNull()
    expect(readRememberedOrganization('')).toBeNull()

    rememberOrganization('', 'globex')
    rememberOrganization('account-2', '')
    expect(window.localStorage.getItem(OTHER_KEY)).toBeNull()
    expect(window.localStorage.length).toBe(1)
  })

  it('neither reads nor writes loudly when the storage throws', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('storage unavailable')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('storage unavailable')
    })

    expect(readRememberedOrganization('account-1')).toBeNull()
    expect(() => rememberOrganization('account-1', 'globex')).not.toThrow()
  })
})
