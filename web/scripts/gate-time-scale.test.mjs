import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  BROWSER_CONNECT_TIMEOUT_MS,
  gateTimeScale,
  sharedTestOptions,
} from '../vitest.shared'

afterEach(() => {
  vi.unstubAllEnvs()
})

describe("the preset's caller time scale", () => {
  it('is 1 when the variable is unset', () => {
    vi.stubEnv('GATE_TIME_SCALE', undefined)
    expect(gateTimeScale()).toBe(1)
  })

  it('is 1 when the variable is empty', () => {
    vi.stubEnv('GATE_TIME_SCALE', '')
    expect(gateTimeScale()).toBe(1)
  })

  it('takes a finite value of at least 1, decimals included', () => {
    vi.stubEnv('GATE_TIME_SCALE', '2.5')
    expect(gateTimeScale()).toBe(2.5)
  })

  it('refuses a value that is not a number', () => {
    vi.stubEnv('GATE_TIME_SCALE', 'abc')
    expect(() => gateTimeScale()).toThrow(
      /GATE_TIME_SCALE must be a finite number of at least 1.*"abc"/,
    )
  })

  it.each(['0', '0.5'])('refuses %s, which lowers the shared budget', (raw) => {
    vi.stubEnv('GATE_TIME_SCALE', raw)
    expect(() => gateTimeScale()).toThrow(/at least 1/)
  })

  it('refuses a non-finite value', () => {
    vi.stubEnv('GATE_TIME_SCALE', 'Infinity')
    expect(() => gateTimeScale()).toThrow(/finite number/)
  })

  it.each([
    '1e999',
    'NaN',
    '-2',
  ])('refuses %s, which is not a usable scale', (raw) => {
    vi.stubEnv('GATE_TIME_SCALE', raw)
    expect(() => gateTimeScale()).toThrow(
      /GATE_TIME_SCALE must be a finite number of at least 1/,
    )
  })

  it.each([
    ['  ', 1],
    [' 2 ', 2],
    ['1.5e1', 15],
  ])('trims %j and reads it as %d', (raw, expected) => {
    vi.stubEnv('GATE_TIME_SCALE', raw)
    expect(gateTimeScale()).toBe(expected)
  })

  it.each(['0x10'])('refuses %s, which is not a decimal number', (raw) => {
    vi.stubEnv('GATE_TIME_SCALE', raw)
    expect(() => gateTimeScale()).toThrow(
      /GATE_TIME_SCALE must be a finite number of at least 1.*"0x10"/,
    )
  })

  it('injects the caller scale into the browser tier', async () => {
    vi.stubEnv('GATE_TIME_SCALE', '2.5')
    vi.resetModules()
    const config = (await import('../vitest.browser.config.ts')).default
    expect(config.define?.__SPEED_GATE_TIME_SCALE__).toBe('2.5')
  })
})

describe("the preset's browser connect timeout", () => {
  it("keeps Vitest's 60 s default when the scale is unset", () => {
    vi.stubEnv('GATE_TIME_SCALE', undefined)
    expect(BROWSER_CONNECT_TIMEOUT_MS).toBe(60_000)
    const options = sharedTestOptions({ browser: { enabled: true } })
    expect(options.browser?.connectTimeout).toBe(60_000)
  })

  it('is absent when the caller configures no browser', () => {
    expect(sharedTestOptions().browser).toBeUndefined()
  })

  it.each([
    '../vitest.browser.config.ts',
    '../vitest.browser.injected-scale.config.ts',
  ])('gives %s three times the default at a scale of 3', async (path) => {
    vi.stubEnv('GATE_TIME_SCALE', '3')
    vi.resetModules()
    const config = (await import(path)).default
    expect(config.test?.browser?.connectTimeout).toBe(180_000)
  })

  it.each([
    '../vitest.browser.config.ts',
    '../vitest.browser.injected-scale.config.ts',
  ])('fails %s on an invalid scale', async (path) => {
    vi.stubEnv('GATE_TIME_SCALE', 'abc')
    vi.resetModules()
    await expect(import(path)).rejects.toThrow(
      /GATE_TIME_SCALE must be a finite number of at least 1.*"abc"/,
    )
  })
})

describe("the preset's browser iframe-ready timeout", () => {
  it.each([
    '../vitest.browser.config.ts',
    '../vitest.browser.injected-scale.config.ts',
  ])("keeps Vitest's 60 s default in %s when the scale is unset", async (path) => {
    vi.stubEnv('GATE_TIME_SCALE', undefined)
    vi.resetModules()
    const config = (await import(path)).default
    expect(config.test?.env?.VITEST_BROWSER_IFRAME_TIMEOUT).toBe('60000')
  })

  it.each([
    '../vitest.browser.config.ts',
    '../vitest.browser.injected-scale.config.ts',
  ])('gives %s three times the default at a scale of 3', async (path) => {
    vi.stubEnv('GATE_TIME_SCALE', '3')
    vi.resetModules()
    const config = (await import(path)).default
    expect(config.test?.env?.VITEST_BROWSER_IFRAME_TIMEOUT).toBe('180000')
  })

  it('is absent when the caller configures no browser', () => {
    expect(sharedTestOptions().env?.VITEST_BROWSER_IFRAME_TIMEOUT).toBeUndefined()
  })

  it('merges the caller env, keeping the preset value', () => {
    vi.stubEnv('GATE_TIME_SCALE', '2')
    const options = sharedTestOptions({
      browser: { enabled: true },
      env: { OTHER: 'kept', VITEST_BROWSER_IFRAME_TIMEOUT: '1' },
    })
    expect(options.env?.OTHER).toBe('kept')
    expect(options.env?.VITEST_BROWSER_IFRAME_TIMEOUT).toBe('120000')
  })
})
