import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  THEME_PRESET_STORAGE_KEY,
  initialThemePreset,
  persistThemePreset,
  readStoredThemePreset,
} from './chrome.js'

function installStorageDouble(): Map<string, string> {
  const entries = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => entries.get(key) ?? null,
    setItem: (key: string, value: string) => {
      entries.set(key, value)
    },
    removeItem: (key: string) => {
      entries.delete(key)
    },
    clear: () => entries.clear(),
  })
  return entries
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('the theme preset choice', () => {
  it('round-trips a pick through the device storage', () => {
    const entries = installStorageDouble()
    persistThemePreset('glass')
    expect(entries.get(THEME_PRESET_STORAGE_KEY)).toBe('glass')
    expect(readStoredThemePreset()).toBe('glass')
  })

  it('prefers the stored choice over the deployment default', () => {
    const entries = installStorageDouble()
    entries.set(THEME_PRESET_STORAGE_KEY, 'glass')
    expect(initialThemePreset('ascii')).toBe('glass')
  })

  it('uses the deployment default when the device stored nothing', () => {
    installStorageDouble()
    expect(initialThemePreset('ascii')).toBe('ascii')
  })

  it('starts on the classic preset when neither names one', () => {
    installStorageDouble()
    expect(initialThemePreset()).toBe('classic')
  })

  it('takes classic from the device storage and from the deployment', () => {
    const entries = installStorageDouble()
    expect(initialThemePreset('classic')).toBe('classic')
    entries.set(THEME_PRESET_STORAGE_KEY, 'classic')
    expect(readStoredThemePreset()).toBe('classic')
    expect(initialThemePreset('glass')).toBe('classic')
  })

  it('ignores a stored value that names no shipped preset', () => {
    const entries = installStorageDouble()
    entries.set(THEME_PRESET_STORAGE_KEY, 'sepia')
    expect(readStoredThemePreset()).toBeNull()
    expect(initialThemePreset('ascii')).toBe('ascii')
    expect(initialThemePreset()).toBe('classic')
  })

  it('ignores a deployment value that names no shipped preset', () => {
    installStorageDouble()
    expect(initialThemePreset('sepia')).toBe('classic')
  })

  it.each(['default', 'modern', 'compact'])(
    'falls back past a stored %s, which no shipped preset carries',
    (id) => {
      const entries = installStorageDouble()
      entries.set(THEME_PRESET_STORAGE_KEY, id)
      expect(readStoredThemePreset()).toBeNull()
      expect(initialThemePreset('glass')).toBe('glass')
      expect(initialThemePreset()).toBe('classic')
    },
  )

  it.each(['default', 'modern', 'compact'])(
    'starts on the classic preset when the deployment names %s, which no shipped preset carries',
    (id) => {
      installStorageDouble()
      expect(initialThemePreset(id)).toBe('classic')
    },
  )

  it('survives a storage that refuses reads and writes', () => {
    vi.stubGlobal('localStorage', {
      getItem: () => {
        throw new DOMException('denied', 'SecurityError')
      },
      setItem: () => {
        throw new DOMException('denied', 'SecurityError')
      },
    })
    expect(readStoredThemePreset()).toBeNull()
    expect(() => persistThemePreset('glass')).not.toThrow()
    expect(initialThemePreset('ascii')).toBe('ascii')
  })
})
