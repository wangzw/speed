/** The retry action every auth-ui error surface offers. */

import type { ReactNode } from 'react'
import { ActionButton, ActionRow } from '@speed/ui-kit'

export type RetryActionProps = {
  readonly label: ReactNode
  readonly onClick: () => void
  /**
   * The retried read is in flight: the control stays in place and focusable,
   * reports `aria-busy`, and swallows activation.
   */
  readonly busy?: boolean
}

export function RetryAction({
  label,
  onClick,
  busy = false,
}: RetryActionProps) {
  return (
    <ActionRow>
      <ActionButton
        type="button"
        emphasis="primary"
        busy={busy}
        onClick={onClick}
      >
        {label}
      </ActionButton>
    </ActionRow>
  )
}
