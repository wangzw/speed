/**
 * The one-time acceptance link panel: the link or bare token handed out once,
 * the expiry, the share risk, and how the invitation email was delivered.
 */

import Box from '@mui/material/Box'
import Typography from '@mui/material/Typography'
import { OneTimeValuePanel, useFormatInstant } from '@speed/ui-kit'
import type { AdminIssuedInvitation } from '../operations.js'
import { WarningIcon } from './icons.js'
import { useAdminUiTranslation } from './translation.js'

export interface InvitationLinkPanelProps {
  /** The invited email address. */
  readonly email: string
  /** The tenant the invitation was issued in, named by the close control's accessible name. */
  readonly tenant: string
  /** The acceptance link or bare token; absent when the email was sent instead. */
  readonly value?: string
  /** Whether `value` is a built acceptance link or a bare token. */
  readonly valueKind: 'link' | 'token'
  /** When the invitation expires, as an RFC 3339 instant. */
  readonly expiresAt: string
  /** How the invitation email ended. */
  readonly delivery: AdminIssuedInvitation['email_delivery']
  /** Reports a close request; the page drops the value and confirms when needed. */
  readonly onClose: () => void
}

/** The one-time acceptance link panel for an issued or resent invitation. */
export function InvitationLinkPanel({
  email,
  tenant,
  value,
  valueKind,
  expiresAt,
  delivery,
  onClose,
}: InvitationLinkPanelProps) {
  const { t } = useAdminUiTranslation()
  const formatTime = useFormatInstant()
  const title =
    value === undefined
      ? undefined
      : valueKind === 'link'
        ? t('invitations.issued.title')
        : t('invitations.issued.titleToken')

  return (
    <OneTimeValuePanel
      {...(title === undefined ? {} : { title })}
      message={
        value === undefined ? (
          t('invitations.issued.emailed', { email })
        ) : (
          <>
            {valueKind === 'link'
              ? t('invitations.issued.link', { email })
              : t('invitations.issued.token', { email })}
            <Typography
              component="span"
              variant="body2"
              color="text.secondary"
              sx={{ display: 'block', mt: 0.5 }}
            >
              {t('invitations.issued.expiresAt', {
                time: formatTime(expiresAt),
              })}
            </Typography>
            <Box
              component="span"
              sx={{
                display: 'flex',
                alignItems: 'center',
                columnGap: 0.75,
                mt: 1,
                mb: 1,
              }}
            >
              <Box
                component="span"
                sx={{
                  display: 'inline-flex',
                  flexShrink: 0,
                  color: 'warning.main',
                }}
              >
                <WarningIcon size={18} />
              </Box>
              <Typography component="span" variant="body2" color="text.primary">
                {t('invitations.issued.risk')}
              </Typography>
            </Box>
            <Typography
              component="span"
              variant="body2"
              color={delivery === 'failed' ? 'error' : 'text.secondary'}
              sx={{ display: 'block' }}
            >
              {t(`invitations.issued.delivery.${delivery}`)}
            </Typography>
          </>
        )
      }
      {...(value === undefined
        ? {}
        : {
            value,
            copyLabel:
              valueKind === 'link'
                ? t('invitations.issued.copyLink')
                : t('invitations.issued.copyToken'),
          })}
      closeLabel={t('invitations.issued.close')}
      closeAriaLabel={t('invitations.issued.closeAria', {
        tenant,
        email,
      })}
      onClose={onClose}
    />
  )
}
