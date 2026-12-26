/** Shared danger-confirmation helpers for the admin-ui suites. */

import { expect } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import type userEvent from '@testing-library/user-event'
import { CONFIRM_AGAIN_LABEL } from './accounts-page.js'

/** Confirms an open two-step danger dialog once its armed button is available. */
export async function confirmTwice(
  user: ReturnType<typeof userEvent.setup>,
  confirmLabel: string,
  dialog?: HTMLElement,
): Promise<void> {
  const scope = dialog ?? (await screen.findByRole('dialog'))
  await user.click(within(scope).getByRole('button', { name: confirmLabel }))
  const again = await waitFor(() => {
    const button = within(scope).getByRole('button', {
      name: CONFIRM_AGAIN_LABEL,
    })
    expect(button).not.toHaveAttribute('aria-disabled', 'true')
    return button
  })
  await user.click(again)
}
