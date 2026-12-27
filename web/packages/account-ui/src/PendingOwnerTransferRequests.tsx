/**
 * PendingOwnerTransferRequests: the card a notifications page shows while the
 * caller has ownership transfer requests waiting for a decision.
 */

import { useState, type ReactElement } from 'react'
import Alert from '@mui/material/Alert'
import Button from '@mui/material/Button'
import { useTenantAdminMeTransferRequests } from '@speed/api-sdk'
import { SectionCard } from '@speed/ui-kit'
import { RequestList } from './internal/transfer-request-view.js'
import { useAccountUiTranslation } from './internal/translation.js'

export type PendingOwnerTransferRequestsProps = {
  /** Builds the detail view's address for one request. */
  readonly requestHref?: (id: string) => string
  /** The host's action for a row the card cannot link itself. */
  readonly onOpenRequest?: (id: string) => void
}

/**
 * Lists the caller's pending ownership transfer requests, each leading to its
 * detail. It renders nothing while the first read is loading and when none is
 * pending. A failed read shows one error line with a retry that stays mounted,
 * busy, while the retry runs; a failed refresh over a loaded list keeps the
 * list and marks it possibly out of date. It reads the account-level list
 * only, never a tenant path.
 */
export function PendingOwnerTransferRequests({
  requestHref,
  onOpenRequest,
}: PendingOwnerTransferRequestsProps = {}): ReactElement | null {
  const { t } = useAccountUiTranslation()
  const list = useTenantAdminMeTransferRequests()
  const [retried, setRetried] = useState(false)
  const pending = (list.data?.requests ?? []).filter(
    (request) => request.status === 'pending',
  )
  const failed = list.error !== null && list.error !== undefined
  const retrying = list.isFetching

  const retry = (
    <Button
      type="button"
      color="inherit"
      size="small"
      onClick={() => {
        if (retrying) {
          return
        }
        setRetried(true)
        void list.refetch()
      }}
    >
      {t('transferRequests.retry')}
    </Button>
  )

  const unavailable =
    list.data === undefined
      ? failed || retried
      : pending.length === 0 && failed && list.isRefetchError
  if (unavailable) {
    return (
      <Alert severity="error" aria-busy={retrying} action={retry}>
        {t('transferRequests.sectionError')}
      </Alert>
    )
  }
  if (pending.length === 0) {
    return null
  }
  return (
    <SectionCard title={t('transferRequests.sectionTitle')}>
      {list.isRefetchError ? (
        <Alert severity="warning" aria-busy={retrying} action={retry}>
          {t('transferRequests.sectionStale')}
        </Alert>
      ) : null}
      <RequestList
        requests={pending}
        requestHref={requestHref}
        onOpenRequest={onOpenRequest}
      />
    </SectionCard>
  )
}
