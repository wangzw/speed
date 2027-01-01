/**
 * The controlled confirmation modal, with a danger variant, a required
 * acknowledgement checkbox and a configurable initial focus.
 */

import { forwardRef, useEffect, useId, useRef, useState } from 'react'
import type { ReactNode, Ref } from 'react'
import Box from '@mui/material/Box'
import Checkbox from '@mui/material/Checkbox'
import Dialog from '@mui/material/Dialog'
import { useForkRef } from '@mui/material/utils'
import DialogContent from '@mui/material/DialogContent'
import DialogContentText from '@mui/material/DialogContentText'
import DialogTitle from '@mui/material/DialogTitle'
import FormControlLabel from '@mui/material/FormControlLabel'
import { WarningIcon } from '../internal/icons.js'
import { useUiKitTranslation } from '../internal/translation.js'
import type { RootStyleProps } from '../internal/root-style-props.js'
import { useInertBackground } from '../inert-background.js'
import { ActionButton, ActionRow } from './ActionRow.js'

/**
 * The dialog's tone: `'danger'` paints the confirm button in the error role
 * and leads the title with an error-coloured warning icon.
 */
export type ConfirmDialogVariant = 'default' | 'danger'

export interface ConfirmDialogProps extends RootStyleProps {
  /** Whether the dialog is shown; controlled by the host. */
  readonly open: boolean
  /** Dialog heading. Defaults to the namespace's generic confirm title. */
  readonly title?: ReactNode
  /** What exactly will happen. Defaults to the generic caution message. */
  readonly message?: ReactNode
  /** 'default' or 'danger' (error-role confirm button and a warning icon before the title). */
  readonly variant?: ConfirmDialogVariant
  /**
   * Label of a required checkbox rendered after the message and children;
   * the confirm button stays unavailable until it is ticked, starts
   * unticked every time the dialog opens and stays ticked while the host
   * keeps the dialog open busy.
   */
  readonly acknowledgement?: ReactNode
  /**
   * Where focus lands when the dialog opens; defaults to `'cancel'` on the
   * danger variant and `'host'` on the default variant (an `autoFocus`
   * field in `children`, otherwise the dialog itself).
   */
  readonly initialFocus?: 'cancel' | 'host'
  /** Overrides the built-in confirm label. */
  readonly confirmLabel?: ReactNode
  /** Overrides the built-in cancel label. */
  readonly cancelLabel?: ReactNode
  /** Busy state of the confirmation; both exits are inert while true. */
  readonly confirmLoading?: boolean
  /**
   * Makes the confirm button unavailable while the host's precondition is
   * unmet; it stays focusable and swallows activation.
   */
  readonly confirmDisabled?: boolean
  /** The translated reason shown for the confirm button while `confirmDisabled` holds. */
  readonly confirmDisabledReason?: string
  /** Extra content below the message; it is not part of `aria-describedby`. */
  readonly children?: ReactNode
  /** Fired when the user confirms. */
  readonly onConfirm: () => void
  /** Fired on cancel, Escape or backdrop click -- never on confirm. */
  readonly onCancel: () => void
}

function ConfirmDialogInner(
  {
    open,
    title,
    message,
    variant = 'default',
    acknowledgement,
    initialFocus,
    confirmLabel,
    cancelLabel,
    confirmLoading = false,
    confirmDisabled = false,
    confirmDisabledReason,
    children,
    onConfirm,
    onCancel,
    sx,
    className,
  }: ConfirmDialogProps,
  ref: Ref<HTMLDivElement>,
) {
  const { t } = useUiKitTranslation()
  const titleId = useId()
  const messageId = useId()
  const [acknowledged, setAcknowledged] = useState(false)
  const rootRef = useRef<HTMLDivElement>(null)
  const dialogRef = useForkRef(ref, rootRef)
  useInertBackground(open, rootRef)

  // Backstop for the ordinary close; the exit handlers cover the batched reopen.
  useEffect(() => {
    if (!open) {
      setAcknowledged(false)
    }
  }, [open])

  const busy = confirmLoading
  const danger = variant === 'danger'
  const hasAcknowledgement =
    acknowledgement !== undefined && acknowledgement !== null
  const acknowledgementPending = hasAcknowledgement && !acknowledged
  const resolvedInitialFocus = initialFocus ?? (danger ? 'cancel' : 'host')
  const unavailable = confirmDisabled || acknowledgementPending
  const unavailableReason = confirmDisabled
    ? confirmDisabledReason
    : acknowledgementPending
      ? t('confirmDialog.acknowledgeRequired')
      : undefined

  const handleRequestClose = () => {
    if (busy) {
      return
    }
    // Clear before calling out, so a dialog the host reopens in the same batch starts unchecked.
    setAcknowledged(false)
    onCancel()
  }
  const handleConfirmClick = () => {
    if (busy || unavailable) {
      return
    }
    onConfirm()
  }

  return (
    <Dialog
      ref={dialogRef}
      className={className}
      sx={sx}
      open={open}
      onClose={handleRequestClose}
      aria-labelledby={titleId}
      aria-describedby={messageId}
      maxWidth="xs"
      fullWidth
    >
      <DialogTitle
        id={titleId}
        sx={danger ? { display: 'flex', alignItems: 'center', gap: 1 } : undefined}
      >
        {danger ? (
          <Box
            component="span"
            sx={{ display: 'inline-flex', flexShrink: 0, color: 'error.main' }}
          >
            <WarningIcon />
          </Box>
        ) : null}
        {title ?? t('confirmDialog.title')}
      </DialogTitle>
      <DialogContent>
        <DialogContentText id={messageId}>
          {message ?? t('confirmDialog.message')}
        </DialogContentText>
        {children}
        {hasAcknowledgement ? (
          <FormControlLabel
            sx={{
              mt: 2,
              ml: 0,
              alignItems: 'flex-start',
              gap: 1,
              '& .MuiCheckbox-root': {
                p: 0,
                alignItems: 'flex-start',
              },
              '& .MuiFormControlLabel-label': {
                minWidth: 0,
                overflowWrap: 'anywhere',
              },
            }}
            control={
              <Checkbox
                checked={acknowledged}
                onChange={(event) => setAcknowledged(event.target.checked)}
              />
            }
            label={acknowledgement}
          />
        ) : null}
      </DialogContent>
      <ActionRow sx={{ px: 3, py: 2, flex: '0 0 auto' }}>
        <ActionButton
          onClick={handleRequestClose}
          unavailable={busy}
          autoFocus={resolvedInitialFocus === 'cancel'}
        >
          {cancelLabel ?? t('confirmDialog.cancelLabel')}
        </ActionButton>
        <ActionButton
          onClick={handleConfirmClick}
          busy={busy}
          unavailable={unavailable}
          unavailableReason={unavailableReason}
          emphasis="primary"
          tone={danger ? 'danger' : 'default'}
        >
          {confirmLabel ?? t('confirmDialog.confirmLabel')}
        </ActionButton>
      </ActionRow>
    </Dialog>
  )
}

/**
 * The confirmation modal. `sx`, `className` and the ref reach the dialog's
 * root element.
 */
export const ConfirmDialog = forwardRef(ConfirmDialogInner)
