/**
 * OwnerTransferRequestsPage: the account-level surface where a member
 * confirms or declines an organization's ownership request.
 */

import { useLayoutEffect, useRef, useState } from 'react'
import type { ReactElement } from 'react'
import { formatInstant } from '@speed/i18n'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Chip from '@mui/material/Chip'
import Divider from '@mui/material/Divider'
import Stack from '@mui/material/Stack'
import Typography from '@mui/material/Typography'
import { useQueryClient } from '@tanstack/react-query'
import {
  getTenantAdminMeTransferRequestQueryKey,
  getTenantAdminMeTransferRequestQueryOptions,
  getTenantAdminMeTransferRequestsQueryKey,
  getTenantProfileGetQueryKey,
  useTenantAdminMeConfirmTransfer,
  useTenantAdminMeDeclineTransfer,
  useTenantAdminMeTransferRequest,
  useTenantAdminMeTransferRequests,
} from '@speed/api-sdk'
import type { MyTransferView } from '@speed/api-sdk'
import { tenantQueryKey } from '@speed/auth-core'
import {
  ActionButton,
  ActionRow,
  ConfirmDialog,
  errorCodeOf,
  httpStatusOf,
  PageLayout,
  SectionCard,
  useWriteFeedback,
  WriteFeedbackRegion as SharedWriteFeedbackRegion,
} from '@speed/ui-kit'
import { AccountAsyncSection } from './internal/async-section.js'
import { useAccountUiErrorText } from './internal/error-text.js'
import { useAccountTimeZone } from './internal/time-zone.js'
import { useAccountUiTranslation } from './internal/translation.js'

/**
 * The host addresses the request by path and supplies the routes and actions
 * for opening it.
 */
export interface OwnerTransferRequestsPageProps {
  /** The request the detail view reads. Absent or empty renders the list. */
  readonly request?: string
  /** Builds the detail view's address for one request; absent leaves the
   * list's rows without a link. */
  readonly requestHref?: (id: string) => string
  /** The host's action for a row the list cannot link itself. */
  readonly onOpenRequest?: (id: string) => void
  /** The address of the list; the detail view's breadcrumb links back to it. */
  readonly listHref?: string
  /** The host's action to open an organization the caller now owns. */
  readonly onOpenOrganization?: (tenant: string) => void | Promise<unknown>
}

const NOT_FOUND = 'transfer.not_found'
const EXPIRED = 'transfer.expired'
const NOT_PENDING = 'transfer.not_pending'
const CONFLICT = 'transfer.conflict'
const UNKNOWN = 'transfer.unknown'

function statusLabel(
  t: ReturnType<typeof useAccountUiTranslation>['t'],
  status: MyTransferView['status'],
): string {
  switch (status) {
    case 'pending':
      return t('transferRequests.statusValues.pending')
    case 'confirmed':
      return t('transferRequests.statusValues.confirmed')
    case 'declined':
      return t('transferRequests.statusValues.declined')
    case 'cancelled':
      return t('transferRequests.statusValues.cancelled')
    case 'expired':
      return t('transferRequests.statusValues.expired')
    default:
      return status
  }
}

function stateDescription(
  t: ReturnType<typeof useAccountUiTranslation>['t'],
  status: MyTransferView['status'],
): string | undefined {
  switch (status) {
    case 'pending':
      return t('transferRequests.detailState.pending')
    case 'confirmed':
      return t('transferRequests.detailState.confirmed')
    case 'declined':
      return t('transferRequests.detailState.declined')
    case 'cancelled':
      return t('transferRequests.detailState.cancelled')
    case 'expired':
      return t('transferRequests.detailState.expired')
    default:
      return undefined
  }
}

/** The name every place that names the request's organization shows. */
function organizationName(request: MyTransferView): string {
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

/** The account-level surface where a member confirms or declines an
 * organization's ownership request. */
export function OwnerTransferRequestsPage({
  request,
  requestHref,
  onOpenRequest,
  listHref,
  onOpenOrganization,
}: OwnerTransferRequestsPageProps = {}): ReactElement {
  const { t } = useAccountUiTranslation()
  const list = useTenantAdminMeTransferRequests()
  const detailEnabled = request !== undefined && request !== ''
  const detailOptions = useTenantAdminMeTransferRequest(request ?? '', {
    query: {
      queryKey: getTenantAdminMeTransferRequestQueryKey(request ?? ''),
      enabled: detailEnabled,
    },
  })

  const showDetail = detailEnabled
  const payload = showDetail ? detailOptions.data : list.data
  const pending = showDetail
    ? detailOptions.isPending && detailOptions.data === undefined
    : list.isPending && list.data === undefined
  const error = showDetail ? detailOptions.error : list.error
  const refetch = showDetail ? detailOptions.refetch : list.refetch
  const settledRequest = showDetail ? detailOptions.data?.request : undefined
  const listTitle = t('transferRequests.title')
  const breadcrumbs =
    showDetail && listHref !== undefined
      ? [
          { label: listTitle, href: listHref },
          ...(settledRequest !== undefined
            ? [{ label: organizationName(settledRequest) }]
            : []),
        ]
      : undefined

  const section = (headingLevel: 'h2' | 'h3') => (
    <AccountAsyncSection
      pending={pending}
      payload={payload}
      empty={!showDetail && (list.data?.requests?.length ?? 0) === 0}
      loading={
        <Typography variant="body2" role="status">
          {t('transferRequests.loading')}
        </Typography>
      }
      errorState={{
        title: t('transferRequests.error.title'),
        description: t('transferRequests.error.description'),
        retryLabel: t('transferRequests.retry'),
        onRetry: () => {
          void refetch()
        },
      }}
      emptyState={{
        title: t('transferRequests.emptyTitle'),
        description: t('transferRequests.empty'),
      }}
      headingLevel={headingLevel}
      error={error}
      refreshing={
        (showDetail ? detailOptions.isFetching : list.isFetching) &&
        payload !== undefined
      }
    >
      {() =>
        showDetail ? (
          <RequestDetail
            request={settledRequest}
            onOpenOrganization={onOpenOrganization}
          />
        ) : (
          <RequestList
            requests={list.data?.requests ?? []}
            requestHref={requestHref}
            onOpenRequest={onOpenRequest}
          />
        )
      }
    </AccountAsyncSection>
  )

  return (
    <PageLayout
      title={
        settledRequest !== undefined
          ? organizationName(settledRequest)
          : listTitle
      }
      description={showDetail ? undefined : t('transferRequests.description')}
      breadcrumbs={breadcrumbs}
    >
      {showDetail ? (
        <SectionCard>{section('h2')}</SectionCard>
      ) : (
        <SectionCard title={t('transferRequests.pendingTitle')}>
          {section('h3')}
        </SectionCard>
      )}
    </PageLayout>
  )
}

function RequestFacts({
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

function RequestList({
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

function RequestDetail({
  request,
  onOpenOrganization,
}: {
  readonly request: MyTransferView | undefined
  readonly onOpenOrganization?: (tenant: string) => void | Promise<unknown>
}): ReactElement | null {
  const { t, i18n } = useAccountUiTranslation()
  const timeZone = useAccountTimeZone()
  const queryClient = useQueryClient()
  const confirm = useTenantAdminMeConfirmTransfer()
  const decline = useTenantAdminMeDeclineTransfer()
  const resolveError = useAccountUiErrorText()
  const feedback = useWriteFeedback()
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [declineOpen, setDeclineOpen] = useState(false)
  const [pendingAction, setPendingAction] = useState<
    'confirm' | 'decline' | null
  >(null)
  // The group is captured when the write starts, so the card landing tells a
  // lost focus from one the operator moved elsewhere.
  const cardRegion = useRef<HTMLDivElement | null>(null)
  const actionGroup = useRef<HTMLDivElement | null>(null)
  const pendingLanding = useRef<{
    readonly group: HTMLElement | null
  } | null>(null)

  useLayoutEffect(() => {
    const target = pendingLanding.current
    if (target === null || request === undefined) {
      return
    }
    if (request.status === 'pending') {
      // Judged on the read's settled answer, not this render's.
      const reread = queryClient.getQueryData<{
        readonly request: MyTransferView
      }>(getTenantAdminMeTransferRequestQueryKey(request.id))
      if (
        pendingAction === null &&
        (reread === undefined || reread.request.status === 'pending')
      ) {
        pendingLanding.current = null
      }
      return
    }
    pendingLanding.current = null
    if (!focusFellWith(target.group)) {
      return
    }
    cardRegion.current?.focus()
  }, [request, pendingAction])

  if (request === undefined) {
    return null
  }

  const name = organizationName(request)
  const description = stateDescription(t, request.status)

  const resolve = (code: string): string => {
    switch (code) {
      case NOT_FOUND:
        return t('transferRequests.error.notFound')
      case EXPIRED:
        return t('transferRequests.error.expired')
      case NOT_PENDING:
        return t('transferRequests.error.notPending')
      case CONFLICT:
        return t('transferRequests.error.conflict')
      default:
        return t('transferRequests.error.unknown')
    }
  }

  // Resolves on the detail read, keeping the write in flight until the decision
  // is reported.
  const invalidate = (tenant: string): Promise<void> => {
    void queryClient.invalidateQueries({
      queryKey: getTenantAdminMeTransferRequestsQueryKey(),
    })
    const reread = queryClient.invalidateQueries({
      queryKey: getTenantAdminMeTransferRequestQueryKey(request.id),
    })
    // The tenant surface's reads are tenant-prefixed, so invalidate both the
    // bare and the prefixed key.
    void queryClient.invalidateQueries({
      queryKey: getTenantProfileGetQueryKey(tenant),
    })
    void queryClient.invalidateQueries({
      queryKey: tenantQueryKey(tenant, ...getTenantProfileGetQueryKey(tenant)),
    })
    return reread
  }

  const requestFailure = async (
    error: unknown,
  ): Promise<Error & { readonly code: string }> => {
    const status = httpStatusOf(error)
    if (status === 404) {
      return failure(NOT_FOUND)
    }
    if (status === 403 && errorCodeOf(error) === 'authn.contact_required') {
      return failure('authn.contact_required')
    }
    if (status === 409) {
      const reread = await queryClient.fetchQuery(
        getTenantAdminMeTransferRequestQueryOptions(request.id),
      )
      if (reread.request.status === 'expired') {
        return failure(EXPIRED)
      }
      if (reread.request.status !== 'pending') {
        return failure(NOT_PENDING)
      }
      return failure(CONFLICT)
    }
    return failure(UNKNOWN)
  }

  const runConfirm = (): void => {
    pendingLanding.current = { group: actionGroup.current }
    setPendingAction('confirm')
    void feedback
      .run(async () => {
        try {
          await confirm.mutateAsync({ request: request.id })
        } catch (error) {
          throw await requestFailure(error)
        }
        await invalidate(request.tenant)
        return t('transferRequests.confirmed', { tenant: name })
      })
      .finally(() => setPendingAction(null))
  }

  const runDecline = (): void => {
    pendingLanding.current = { group: actionGroup.current }
    setPendingAction('decline')
    void feedback
      .run(async () => {
        try {
          await decline.mutateAsync({ request: request.id })
        } catch (error) {
          throw await requestFailure(error)
        }
        await invalidate(request.tenant)
        return t('transferRequests.declined', { tenant: name })
      })
      .finally(() => setPendingAction(null))
  }

  const pending = request.status === 'pending'
  const confirming = pendingAction === 'confirm'
  const declining = pendingAction === 'decline'

  return (
    <>
      <Box
        // Focusable by script without joining the Tab order.
        ref={cardRegion}
        role="group"
        aria-label={name}
        tabIndex={-1}
      >
        <Stack spacing={1}>
          <Box sx={{ display: 'flex', alignItems: 'center', gap: 1 }}>
            <Typography variant="body2">
              {t('transferRequests.status')}
            </Typography>
            <Chip size="small" variant="outlined" label={statusLabel(t, request.status)} />
          </Box>
          <RequestFacts
            request={request}
            language={i18n.language}
            timeZone={timeZone}
          />
        </Stack>
        {description !== undefined ? (
          <Typography variant="body2" color="text.secondary" sx={{ mt: 2 }}>
            {description}
          </Typography>
        ) : null}
        {pending ? (
          <ActionRow ref={actionGroup} sx={{ mt: 2 }}>
            <ActionButton
              type="button"
              busy={declining}
              unavailable={confirming}
              onClick={() => {
                feedback.reset()
                setDeclineOpen(true)
              }}
            >
              {t('transferRequests.decline')}
            </ActionButton>
            <ActionButton
              type="button"
              emphasis="primary"
              busy={confirming}
              unavailable={declining}
              onClick={() => {
                feedback.reset()
                setConfirmOpen(true)
              }}
            >
              {t('transferRequests.confirm')}
            </ActionButton>
          </ActionRow>
        ) : request.status === 'confirmed' &&
          onOpenOrganization !== undefined ? (
          <ActionRow sx={{ mt: 2 }}>
            <ActionButton
              type="button"
              emphasis="primary"
              onClick={() => {
                void onOpenOrganization(request.tenant)
              }}
            >
              {t('transferRequests.openOrganization')}
            </ActionButton>
          </ActionRow>
        ) : null}
        <SharedWriteFeedbackRegion
          outcome={feedback.outcome}
          resolve={(code) =>
            code === 'authn.contact_required'
              ? resolveError(code)
              : resolve(code)
          }
          sx={{ mt: 2 }}
        />
      </Box>

      <ConfirmDialog
        open={confirmOpen}
        variant="danger"
        doubleConfirm
        title={t('transferRequests.confirmTitle', { tenant: name })}
        message={t('transferRequests.confirmMessage', {
          tenant: name,
        })}
        confirmLabel={t('transferRequests.confirm')}
        cancelLabel={t('transferRequests.cancel')}
        confirmLoading={confirming}
        onCancel={() => setConfirmOpen(false)}
        onConfirm={() => {
          setConfirmOpen(false)
          runConfirm()
        }}
      />
      <ConfirmDialog
        open={declineOpen}
        title={t('transferRequests.declineTitle', { tenant: name })}
        message={t('transferRequests.declineMessage', {
          tenant: name,
        })}
        confirmLabel={t('transferRequests.decline')}
        cancelLabel={t('transferRequests.cancel')}
        confirmLoading={declining}
        onCancel={() => setDeclineOpen(false)}
        onConfirm={() => {
          setDeclineOpen(false)
          runDecline()
        }}
      />
    </>
  )
}

function focusFellWith(removed: HTMLElement | null): boolean {
  const active = document.activeElement
  if (active === null || active === document.body) {
    return true
  }
  if (!(active instanceof HTMLElement) || !active.isConnected) {
    return true
  }
  return removed !== null && removed.contains(active)
}

function failure(code: string): Error & { readonly code: string } {
  return Object.assign(new Error(code), { code })
}
