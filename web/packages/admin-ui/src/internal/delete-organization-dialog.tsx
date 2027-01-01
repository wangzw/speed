/**
 * The shared delete-organization dialog: it reads the organization's name and
 * display name, gates the confirm button on the typed name and calls back
 * once. Mounted only while open, so every mounting starts with an empty field.
 */

import { useState } from 'react'
import type { ReactElement } from 'react'
import TextField from '@mui/material/TextField'
import { ConfirmDialog } from '@speed/ui-kit'
import { useAdminUiTranslation } from './translation.js'

/** Props of the shared delete-organization dialog. */
export interface DeleteOrganizationDialogProps {
  /** The organization's name, which the user types to confirm. */
  readonly name: string
  /** The organization's display name shown in the title. */
  readonly displayName: string
  /** The delete write is in flight; both exits stay inert while true. */
  readonly busy: boolean
  /** Fired on the cancel button, Escape or a backdrop click. */
  readonly onCancel: () => void
  /** Fired on the confirming click once the typed name matches. */
  readonly onConfirm: () => void
}

export function DeleteOrganizationDialog({
  name,
  displayName,
  busy,
  onCancel,
  onConfirm,
}: DeleteOrganizationDialogProps): ReactElement {
  const { t } = useAdminUiTranslation()
  const [typed, setTyped] = useState('')
  return (
    <ConfirmDialog
      open
      variant="danger"
      initialFocus="host"
      title={t('organizationDelete.title', { name: displayName })}
      message={t('organizationDelete.message')}
      confirmLabel={t('organizationDelete.confirmLabel')}
      cancelLabel={t('common.cancel')}
      confirmLoading={busy}
      confirmDisabled={typed !== name}
      confirmDisabledReason={t('organizationDelete.nameMismatch')}
      onCancel={onCancel}
      onConfirm={onConfirm}
    >
      <TextField
        size="small"
        fullWidth
        autoFocus
        label={t('organizationDelete.nameLabel')}
        value={typed}
        onChange={(event) => setTyped(event.target.value)}
        helperText={
          displayName !== name
            ? t('organizationDelete.nameHintWithDisplayName', {
                name,
                displayName,
              })
            : t('organizationDelete.nameHint', { name })
        }
        autoComplete="off"
        // Flush with the dialog text, as the transfer dialog's hints are.
        slotProps={{ formHelperText: { sx: { mx: 0 } } }}
        sx={{ mt: 2 }}
      />
    </ConfirmDialog>
  )
}
