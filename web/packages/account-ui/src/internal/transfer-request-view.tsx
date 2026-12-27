/**
 * The ownership transfer request rows shared by the account-level list page
 * and the notifications-page section.
 */

import type { ReactElement } from 'react'
import { formatInstant } from '@speed/i18n'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Divider from '@mui/material/Divider'
import Typography from '@mui/material/Typography'
import type { MyTransferView } from '@speed/api-sdk'
import { useAccountTimeZone } from './time-zone.js'
import { useAccountUiTranslation } from './translation.js'

/** The name every place that names the request's organization shows. */
export function organizationName(request: MyTransferView): string {
  return request.tenant_display_name !== ''
    ? request.tenant_display_name
    : request.tenant
}

/** The "from" sentence naming the owner the request came from, or empty when
 * neither the display name nor the username resolved. */
function fromLabel(
  t: ReturnType<typeof useAccountUiTranslation>['t'],
  request: MyTransferView,
): string {
  const name = request.from_display_name
  const username = request.from_username
  if (name !== '' && username !== '' && name !== username) {
    return t('transferRequests.from', { name, username })
  }
  const only = name !== '' ? name : username
  return only === '' ? '' : t('transferRequests.fromName', { name: only })
}

function displayInstant(
  value: string,
  language: string,
  timeZone: string,
): string {
  const date = new Date(value)
  return Number.isNaN(date.getTime())
    ? ''
    : formatInstant(value, language, { timeZone })
}

export function RequestFacts({
  request,
  language,
  timeZone,
}: {
  readonly request: MyTransferView
  readonly language: string
  readonly timeZone: string
}): ReactElement {
  const { t } = useAccountUiTranslation()
  const from = fromLabel(t, request)
  return (
    <Box sx={{ display: 'flex', flexWrap: 'wrap', columnGap: 3, rowGap: 0.5 }}>
      {from !== '' ? (
        <Typography variant="body2" sx={{ overflowWrap: 'anywhere' }}>
          {from}
        </Typography>
      ) : null}
      <Typography variant="body2">
        {t('transferRequests.requestedAt', {
          requested: displayInstant(request.requested_at, language, timeZone),
        })}
      </Typography>
      <Typography variant="body2">
        {t('transferRequests.expiresAt', {
          expires: displayInstant(request.expires_at, language, timeZone),
        })}
      </Typography>
    </Box>
  )
}

export function RequestList({
  requests,
  requestHref,
  onOpenRequest,
}: {
  readonly requests: readonly MyTransferView[]
  readonly requestHref?: (id: string) => string
  readonly onOpenRequest?: (id: string) => void
}): ReactElement {
  const { t, i18n } = useAccountUiTranslation()
  const timeZone = useAccountTimeZone()
  return (
    <Box component="ul" sx={{ listStyle: 'none', m: 0, p: 0 }}>
      {requests.map((request, index) => {
        const href = requestHref?.(request.id)
        return (
          <Box component="li" key={request.id}>
            {index > 0 ? <Divider sx={{ my: 2 }} /> : null}
            <Box
              sx={{
                display: 'flex',
                flexWrap: 'wrap',
                alignItems: 'center',
                justifyContent: 'flex-end',
                columnGap: 2,
                rowGap: 1,
              }}
            >
              <Box sx={{ flex: '1 1 20rem', minWidth: 0 }}>
                <Typography
                  variant="subtitle1"
                  component="h3"
                  sx={{ overflowWrap: 'anywhere' }}
                >
                  {organizationName(request)}
                </Typography>
                <RequestFacts
                  request={request}
                  language={i18n.language}
                  timeZone={timeZone}
                />
              </Box>
              {href !== undefined ? (
                <Button component="a" href={href} size="small" variant="text">
                  {t('transferRequests.open')}
                </Button>
              ) : onOpenRequest !== undefined ? (
                <Button
                  type="button"
                  size="small"
                  variant="text"
                  onClick={() => onOpenRequest(request.id)}
                >
                  {t('transferRequests.open')}
                </Button>
              ) : null}
            </Box>
          </Box>
        )
      })}
    </Box>
  )
}
