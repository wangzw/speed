/** The console's confirmation binding. */

import { useEffect, useRef, useState } from 'react'
import { ConfirmDialog } from '@speed/ui-kit'

/** One action awaiting confirmation. */
export interface PendingConfirm {
  readonly title: string
  readonly message: string
  readonly confirmLabel: string
  /** The confirm button's role; `danger` when omitted. */
  readonly variant?: 'default' | 'danger'
  /** The label of a required acknowledgement checkbox; the confirm button stays unavailable until it is ticked. */
  readonly acknowledgement?: string
  /** Fires on the confirming click. */
  readonly run: () => void
}

/** The pending-confirmation state a page holds beside its mutations. */
export interface PendingConfirmState {
  readonly pending: PendingConfirm | null
  /** Holds an action and opens the dialog. */
  ask: (request: PendingConfirm) => void
  /** Drops the held action and closes the dialog. */
  cancel: () => void
}

/** Builds the pending-confirmation state for one page. */
export function usePendingConfirm(): PendingConfirmState {
  const [pending, setPending] = useState<PendingConfirm | null>(null)
  return {
    pending,
    ask: (request) => setPending(request),
    cancel: () => setPending(null),
  }
}

export interface PendingConfirmDialogProps {
  readonly state: PendingConfirmState
  /** The cancel button's label (the page's `common.cancel`). */
  readonly cancelLabel: string
}

/**
 * Renders the held confirmation, if any: it runs the action and closes on
 * the confirming click, and closes unchanged on cancel.
 */
export function PendingConfirmDialog({
  state,
  cancelLabel,
}: PendingConfirmDialogProps) {
  const { pending } = state
  const lastPending = useRef<PendingConfirm | null>(pending)
  useEffect(() => {
    if (pending !== null) {
      lastPending.current = pending
    }
  }, [pending])
  const shown = pending ?? lastPending.current
  return (
    <ConfirmDialog
      open={pending !== null}
      variant={shown?.variant ?? 'danger'}
      acknowledgement={shown?.acknowledgement}
      title={shown?.title}
      message={shown?.message}
      confirmLabel={shown?.confirmLabel}
      cancelLabel={cancelLabel}
      onConfirm={() => {
        pending?.run()
        state.cancel()
      }}
      onCancel={state.cancel}
    />
  )
}
