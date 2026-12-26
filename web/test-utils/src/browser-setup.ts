// Do not import ./setup.ts here: its jsdom workarounds would replace the
// browser capabilities this tier exists to measure.
import '@testing-library/jest-dom/vitest'
import { cleanup, configure } from '@testing-library/react'
import { afterEach, beforeEach } from 'vitest'
import 'vitest/browser'
import { asyncBudgetMs } from './gate-time.js'

// `vitest/browser` stays in this browser-only setup: it augments Vitest's
// matchers with an older jest-dom set, and the harness is compiled into
// every jsdom program too.
const browserTierHost = globalThis as {
  __speedAxeBrowserTier?: boolean
}
browserTierHost.__speedAxeBrowserTier = true

declare const __SPEED_GATE_TIME_SCALE__: number

configure({ asyncUtilTimeout: asyncBudgetMs(__SPEED_GATE_TIME_SCALE__) })

const PINNED_FONT_FAMILY =
  'Arial, "Liberation Sans", "PingFang SC", "Noto Sans CJK SC", "WenQuanYi Zen Hei", sans-serif'

const FONT_PIN_ID = 'speed-browser-tier-font-pin'

// The demo host records that this device has held a session under this key
// (starters/demo/web/src/device-session-history.ts). The demo host does not
// consume @speed/test-utils, so this shared setup restates the key to clear it
// between cases.
const DEVICE_SESSION_STORAGE_KEY = 'demo-web.had-session'

// Capture the real storage before a case can stub localStorage, so cleanup
// still reaches the entry the product wrote.
const browserStorage = ((): Storage | null => {
  try {
    return window.localStorage
  } catch {
    return null
  }
})()

beforeEach(() => {
  // The pin must reach every element (`body *` plus `!important`), not just
  // inherited text: MUI declares its own font stack on component classes.
  if (document.getElementById(FONT_PIN_ID) !== null) return
  const pin = document.createElement('style')
  pin.id = FONT_PIN_ID
  pin.textContent = `body, body * { font-family: ${PINNED_FONT_FAMILY} !important; }`
  document.head.append(pin)
})

afterEach(() => {
  cleanup()
  try {
    browserStorage?.removeItem(DEVICE_SESSION_STORAGE_KEY)
  } catch {
    // Storage unavailable; no history can have been written there.
  }
})
