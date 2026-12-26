/**
 * The refresh-failure warning capture the account journeys share.
 */

import { expect, onTestFinished, vi } from 'vitest'
import type { MockInstance } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'

const REFRESH_WARNING = 'access token refresh failed'

export interface RefreshWarningOptions {
  /**
   * Whether the refresh-failure warning must appear (`true`) or must not
   * (`false`, the default) by the time the test finishes.
   */
  readonly expected?: boolean
}

/**
 * Captures `console.warn`, swallowing the refresh-failure warning, and fails
 * the test at its end when the warning's presence differs from `expected`.
 */
export function captureRefreshWarning(
  options: RefreshWarningOptions = {},
): MockInstance {
  const original = console.warn
  const warn = vi.spyOn(console, 'warn').mockImplementation((message, attrs) => {
    if (message !== REFRESH_WARNING) {
      original(message, attrs)
    }
  })
  // Registered first so it runs last: onTestFinished runs callbacks in reverse.
  onTestFinished(() => {
    warn.mockRestore()
  })
  const refreshWarnings = (): readonly unknown[][] =>
    warn.mock.calls.filter((call) => call[0] === REFRESH_WARNING)
  if (options.expected !== true) {
    onTestFinished(() => {
      expect(refreshWarnings()).toEqual([])
    })
  } else {
    // The diagnostic can land a tick after the body, so wait for it.
    onTestFinished(async () => {
      await waitForCondition(() =>
        expect(warn).toHaveBeenCalledWith(
          REFRESH_WARNING,
          expect.objectContaining({ status: 401 }),
        ),
      )
    })
  }
  return warn
}
