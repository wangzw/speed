import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import Alert from '@mui/material/Alert'
import Box from '@mui/material/Box'
import MenuItem from '@mui/material/MenuItem'
import Skeleton from '@mui/material/Skeleton'
import Stack from '@mui/material/Stack'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { useQueryClient } from '@tanstack/react-query'
import { useForm } from 'react-hook-form'
import {
  getAuthnAdminImpersonationsListQueryKey,
  getAuthnImpersonationStatusQueryKey,
  getAuthnSessionGetQueryKey,
  useAuthnImpersonationEnd,
  useAuthnImpersonationStart,
  useAuthnImpersonationStatus,
  useAuthnSessionGet,
} from '@speed/api-sdk'
import type {
  AuthnImpersonationGrant,
  AuthnImpersonationLimits,
  AuthnSessionView,
} from '@speed/api-sdk'
import { useStepUpGate } from '@speed/auth-core'
import type { StepUpGate } from '@speed/auth-core'
import {
  ActionButton,
  DataTable,
  EmptyState,
  FormField,
  FormLayout,
  ListSkeleton,
  LONG_TEXT_COLUMN_MAX_WIDTH,
  PRIMARY_COLUMN_MAX_WIDTH,
  RefreshButton,
  SectionCard,
  TablePager,
  httpStatusOf,
  pageRefreshRead,
  useActivationGuard,
  useFormatInstant,
  useInertSelectMenu,
  usePageRefresh,
  useWriteFeedback,
} from '@speed/ui-kit'
import type { DataTableColumn, WriteFeedback } from '@speed/ui-kit'
import {
  AccountIdentity,
  accountNotice,
  useAccountIdentity,
  type AccountIdentityValue,
} from './internal/account-identity.js'
import { AccountSelector } from './internal/account-selector.js'
import { AdminAsyncSection } from './internal/async-section.js'
import { isNullInstant } from './internal/datetime.js'
import { formatDuration } from './internal/duration.js'
import { InstantCell } from './internal/instant-cell.js'
import {
  useAdminImpersonationChange,
  type AdminImpersonationChange,
} from './internal/impersonation-change.js'
import { useAdminImpersonationStarting } from './internal/impersonation-starting.js'
import { useAdminSession } from './internal/session.js'
import { StepUpChallenge } from './internal/step-up-challenge.js'
import { ADMIN_UI_NAMESPACE } from './resources.js'
import { TenantScope, useTenantUrlSeed } from './internal/tenant-scope.js'
import { useAdminUiTranslation } from './internal/translation.js'
import { WriteFeedbackRegion } from './internal/write-feedback.js'
import { useSectionHeadingFocus } from './internal/section-heading-focus.js'
import { useAdminOperations } from './operations.js'
import type { AdminAccount, AdminImpersonation } from './operations.js'
import { AdminPageHeader } from './internal/page-header.js'

interface ImpersonationStatusView {
  readonly grant: AuthnImpersonationGrant | undefined
  readonly limits: AuthnImpersonationLimits
}

function TerminateButton({
  record,
  busy,
  unavailable,
  onTerminate,
}: {
  readonly record: AdminImpersonation
  readonly busy: boolean
  readonly unavailable: boolean
  readonly onTerminate: (
    record: AdminImpersonation,
    identity: AccountIdentityValue,
  ) => void
}) {
  const { t } = useAdminUiTranslation()
  const identity = useAccountIdentity(record.target)
  return (
    <ActionButton
      type="button"
      size="small"
      tone="danger"
      busy={busy}
      unavailable={unavailable}
      onClick={() =>
        onTerminate(record, {
          name: identity.name,
          username: identity.username,
        })
      }
    >
      {t('impersonations.terminate')}
    </ActionButton>
  )
}

/** Whether a failure is the end route's bare 404 (already ended), surfaced as
 * an HTTP 404 or the client.http.404 code. Only the end request answers it. */
function isNotImpersonating(error: unknown): boolean {
  return httpStatusOf(error) === 404
}

function notifyIdentityChange(
  callback:
    | ((change: AdminImpersonationChange) => void | Promise<void>)
    | undefined,
  change: AdminImpersonationChange,
): void {
  if (callback === undefined) {
    return
  }
  void Promise.resolve()
    .then(() => callback(change))
    .catch(() => undefined)
}

const END_REASON_KEYS: Readonly<Record<string, string>> = {
  explicit: 'explicit',
  revoked: 'revoked',
  expired: 'expired',
  'session-ended': 'sessionEnded',
  'actor-disabled': 'actorDisabled',
  'target-disabled': 'targetDisabled',
  'membership-removed': 'membershipRemoved',
  'start-failed': 'startFailed',
}

const RECORDS_PAGE_SIZE = 25

/** Props for ImpersonationsPage: the optional controlled tenant scope. */
export interface ImpersonationsPageProps {
  /** A controlled tenant; given, it hides the selector. Empty string is a
   * controlled "no tenant". */
  readonly tenant?: string
  /** The initial tenant when not controlled; wins over the query parameter. */
  readonly defaultTenant?: string
  /** Reports each re-selection made through the page's own selector. */
  readonly onTenantChange?: (tenant: string) => void
}

/** ImpersonationsPage shows the caller's own impersonation and the tenant's
 * impersonation records. */
export function ImpersonationsPage({
  tenant: controlledTenant,
  defaultTenant,
  onTenantChange,
}: ImpersonationsPageProps = {}) {
  const { t, i18n } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const formatTime = useFormatInstant()
  const queryClient = useQueryClient()

  const urlSeed = useTenantUrlSeed(defaultTenant)
  const [innerTenant, setInnerTenant] = useState(
    () => defaultTenant ?? urlSeed.tenant,
  )
  const tenant = controlledTenant ?? innerTenant
  const tenantControlled = controlledTenant !== undefined
  const scopeDescriptionId = useId()
  const [recordCursorState, setRecordCursorState] = useState<{
    readonly tenant: string
    readonly cursors: readonly string[]
    readonly page: number
  }>(() => ({ tenant, cursors: [''], page: 0 }))
  const recordCursorFrame =
    recordCursorState.tenant === tenant
      ? recordCursorState
      : { tenant, cursors: [''], page: 0 }
  const recordPage = recordCursorFrame.page
  const recordCursor = recordCursorFrame.cursors[recordPage] ?? ''
  const resetRecordPage = useCallback(() => {
    setRecordCursorState({ tenant, cursors: [''], page: 0 })
  }, [tenant])

  const currentFeedback = useWriteFeedback()
  const recordsFeedback = useWriteFeedback()
  const [terminatingIds, setTerminatingIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  )
  const { sectionRef: currentSectionRef, focusHeading: focusCurrentHeading } =
    useSectionHeadingFocus()
  const endButtonRef = useRef<HTMLButtonElement | null>(null)
  const session = useAdminSession()
  const gate = useStepUpGate<() => void>(
    (retry) => retry(),
    (error) => session !== null && session.isStepUpShortfall(error),
  )
  const identityChange = useAdminImpersonationChange()

  const status = useAuthnImpersonationStatus()

  const statusError = status.error
  const statusPayload: ImpersonationStatusView | undefined =
    status.data === undefined
      ? undefined
      : { grant: status.data.grant, limits: status.data.limits }
  const grant = statusPayload?.grant
  const endIdentity = useAccountIdentity(grant?.target)
  const statusPending = status.isPending && statusPayload === undefined
  const statusFailed = statusError !== undefined && statusError !== null
  const impersonating = !statusFailed && grant !== undefined
  const notInForce = statusPayload !== undefined && grant === undefined
  const recordsEnabled = !status.isPending && !impersonating && tenant !== ''

  const recordParams = useMemo(
    () => ({
      tenant,
      limit: RECORDS_PAGE_SIZE,
      ...(recordCursor === '' ? {} : { after: recordCursor }),
    }),
    [tenant, recordCursor],
  )
  const impersonations = operations.useImpersonations(recordParams, {
    enabled: recordsEnabled,
  })
  const revokeImpersonation = operations.useRevokeImpersonation()

  const resetPageFeedback = useCallback(() => {
    currentFeedback.reset()
    recordsFeedback.reset()
  }, [currentFeedback.reset, recordsFeedback.reset])

  const pageRefresh = usePageRefresh(
    [
      pageRefreshRead('impersonation-status', status),
      pageRefreshRead('impersonations', impersonations, {
        enabled: recordsEnabled && impersonations.isEnabled,
      }),
    ],
    resetPageFeedback,
  )

  const endImpersonation = useAuthnImpersonationEnd({
    mutation: {
      onSuccess: () => {
        void queryClient.resetQueries({
          queryKey: getAuthnImpersonationStatusQueryKey(),
        })
        queryClient.removeQueries({
          queryKey: getAuthnAdminImpersonationsListQueryKey(tenant),
        })
        resetRecordPage()
      },
    },
  })

  useEffect(() => {
    resetPageFeedback()
  }, [tenant, resetPageFeedback])

  useEffect(() => {
    resetRecordPage()
  }, [resetRecordPage])

  const markTerminating = useCallback((id: string, inFlight: boolean) => {
    setTerminatingIds((previous) => {
      const next = new Set(previous)
      if (inFlight) {
        next.add(id)
      } else {
        next.delete(id)
      }
      return next
    })
  }, [])

  const endAttempt = (): Promise<void> =>
    currentFeedback.run(async () => {
      try {
        await endImpersonation.mutateAsync()
      } catch (error) {
        if (gate.intercept(error, () => void endAttempt())) {
          return null
        }
        if (!isNotImpersonating(error)) {
          throw error
        }
        void queryClient.resetQueries({
          queryKey: getAuthnImpersonationStatusQueryKey(),
        })
        queryClient.removeQueries({
          queryKey: getAuthnAdminImpersonationsListQueryKey(tenant),
        })
        resetRecordPage()
      }
      // Focus lands on the section's heading when the end control held it,
      // but not when the reader moved it elsewhere.
      const active = document.activeElement
      if (
        active === null ||
        active === document.body ||
        active === endButtonRef.current
      ) {
        focusCurrentHeading()
      }
      notifyIdentityChange(identityChange, 'ended')
      return accountNotice(
        t,
        {
          named: 'impersonations.current.ended',
          unnamed: 'impersonations.current.endedUnnamed',
        },
        endIdentity,
      )
    })

  const terminate = (
    record: AdminImpersonation,
    identity: AccountIdentityValue,
  ): void => {
    const attempt = (): Promise<void> => {
      markTerminating(record.id, true)
      return recordsFeedback.run(async () => {
        try {
          await revokeImpersonation.mutateAsync({ id: record.id, tenant })
          void status.refetch()
          return accountNotice(
            t,
            {
              named: 'impersonations.terminated',
              unnamed: 'impersonations.terminatedUnnamed',
            },
            identity,
          )
        } catch (error) {
          if (gate.intercept(error, () => void attempt())) {
            return null
          }
          throw error
        } finally {
          markTerminating(record.id, false)
        }
      })
    }
    void attempt()
  }

  function changeRecordPage(nextPage: number): void {
    if (recordsFeedback.pending) {
      return
    }
    if (nextPage === recordPage - 1 && recordPage > 0) {
      recordsFeedback.reset()
      setRecordCursorState((previous) => {
        const current =
          previous.tenant === tenant
            ? previous
            : { tenant, cursors: [''], page: 0 }
        return { ...current, page: nextPage }
      })
      return
    }
    if (nextPage !== recordPage + 1) {
      return
    }
    const nextCursor = impersonations.data?.next_cursor ?? ''
    if (nextCursor === '') {
      return
    }
    recordsFeedback.reset()
    setRecordCursorState((previous) => {
      const current =
        previous.tenant === tenant
          ? previous
          : { tenant, cursors: [''], page: 0 }
      const grown = [...current.cursors]
      grown[nextPage] = nextCursor
      return { ...current, cursors: grown, page: nextPage }
    })
  }

  const endReasonLabel = (reason: string): string => {
    const leaf = END_REASON_KEYS[reason]
    const key = leaf === undefined ? '' : `impersonations.endReason.${leaf}`
    return key !== '' && i18n.exists(key, { ns: ADMIN_UI_NAMESPACE })
      ? t(key)
      : reason
  }

  const columns: DataTableColumn<AdminImpersonation>[] = [
    {
      id: 'actor',
      header: t('impersonations.column.actor'),
      priority: 'medium',
      cellWrap: 'nowrap',
      contentMaxWidth: LONG_TEXT_COLUMN_MAX_WIDTH,
      cell: (record) => <AccountIdentity account={record.actor} />,
    },
    {
      id: 'target',
      header: t('impersonations.column.target'),
      cellWrap: 'nowrap',
      contentMaxWidth: PRIMARY_COLUMN_MAX_WIDTH,
      cell: (record) => <AccountIdentity account={record.target} />,
    },
    {
      id: 'tenant',
      header: t('impersonations.column.tenant'),
      priority: 'low',
      cellWrap: 'nowrap',
      cellFullValue: (record) => record.tenant,
      contentMaxWidth: LONG_TEXT_COLUMN_MAX_WIDTH,
      cell: (record) => record.tenant,
    },
    {
      id: 'started',
      header: t('impersonations.column.started'),
      cellWrap: 'nowrap',
      cell: (record) => <InstantCell value={record.started_at} />,
    },
    {
      id: 'ends',
      header: t('impersonations.column.ends'),
      priority: 'low',
      cellWrap: 'nowrap',
      cell: (record) =>
        isNullInstant(record.ended_at) ? (
          t('impersonations.inProgress')
        ) : (
          <InstantCell value={record.ended_at ?? ''} />
        ),
    },
    {
      id: 'state',
      header: t('impersonations.column.state'),
      priority: 'medium',
      cellWrap: 'nowrap',
      cell: (record) =>
        isNullInstant(record.ended_at) ? (
          <Typography variant="body2" color="warning.main">
            {t('impersonations.inForce')}
          </Typography>
        ) : (
          <Typography variant="body2" color="text.secondary">
            {t('impersonations.ended', {
              reason: endReasonLabel(record.end_reason ?? ''),
            })}
          </Typography>
        ),
    },
    {
      id: 'actions',
      align: 'right',
      header: t('impersonations.column.actions'),
      cellWrap: 'nowrap',
      cell: (record) => {
        if (!isNullInstant(record.ended_at)) {
          return null
        }
        const terminating = terminatingIds.has(record.id)
        return (
          <TerminateButton
            record={record}
            busy={terminating}
            unavailable={recordsFeedback.pending && !terminating}
            onTerminate={terminate}
          />
        )
      },
    },
  ]

  const pageData = impersonations.data
  const rows = pageData?.impersonations
  const hasNextPage = (pageData?.next_cursor ?? '') !== ''
  const pending = impersonations.isPending && rows === undefined

  return (
    <Box>
      <AdminPageHeader
        title={t('impersonations.title')}
        breadcrumbs={[
          { label: t('shell.title') },
          { label: t('impersonations.title') },
        ]}
        actions={
          <RefreshButton
            busy={pageRefresh.busy}
            writePending={
              currentFeedback.pending || recordsFeedback.pending
            }
            label={t('common.refresh')}
            onClick={pageRefresh.refresh}
          />
        }
        sx={{ mb: 2 }}
      />

      {!impersonating && !tenantControlled && (
        <SectionCard sx={{ mb: 3 }}>
          <TenantScope
            value={tenant}
            onSelect={(next) => {
              setInnerTenant(next)
              onTenantChange?.(next)
            }}
            seed={urlSeed.tenant}
            seedPending={urlSeed.pending}
            onSeedCleared={() => setInnerTenant('')}
            disabled={currentFeedback.pending || recordsFeedback.pending}
            describedBy={scopeDescriptionId}
          />
          <Typography
            id={scopeDescriptionId}
            variant="body2"
            color="text.secondary"
            sx={{ mt: 1 }}
          >
            {t('impersonations.scope.description')}
          </Typography>
        </SectionCard>
      )}

      <SectionCard
        ref={currentSectionRef}
        title={t('impersonations.current.title')}
        sx={{ mb: 3 }}
      >
        <AdminAsyncSection
          pending={statusPending}
          payload={statusPayload}
          error={statusError}
          empty={false}
          refreshing={status.isFetching}
          loading={
            <Typography role="status" variant="body2" color="text.secondary">
              {t('impersonations.current.loading')}
            </Typography>
          }
          errorState={{
            title: t('impersonations.current.error.title'),
            description: t('impersonations.current.error.description'),
            retryLabel: t('impersonations.retry'),
            onRetry: () => void status.refetch(),
          }}
        >
          {(settled) =>
            settled.grant === undefined ? (
              <Typography variant="body2" color="text.secondary">
                {t('impersonations.current.none')}
              </Typography>
            ) : (
              <Alert severity="warning" variant="outlined">
                <Stack sx={{ gap: 0.5, mb: 1 }}>
                  <Typography variant="body2">
                    {t('impersonations.current.target')}
                    <AccountIdentity account={settled.grant.target} />
                  </Typography>
                  <Typography variant="body2">
                    {t('impersonations.current.tenant', {
                      tenant: settled.grant.tenant,
                    })}
                  </Typography>
                  <Typography variant="body2">
                    {t('impersonations.current.ends', {
                      ends: formatTime(settled.grant.ends_at),
                    })}
                  </Typography>
                </Stack>
                <ActionButton
                  ref={endButtonRef}
                  type="button"
                  size="small"
                  tone="danger"
                  busy={currentFeedback.pending}
                  onClick={() => void endAttempt()}
                >
                  {t('impersonations.current.end')}
                </ActionButton>
              </Alert>
            )
          }
        </AdminAsyncSection>

        {/* The start form unmounts when a start lands; this region stays
            with the section, so the success message is not unmounted with
            the form that produced it. */}
        <WriteFeedbackRegion outcome={currentFeedback.outcome} />
      </SectionCard>

      {notInForce && statusPayload !== undefined && (
        <SectionCard title={t('impersonations.start.title')} sx={{ mb: 3 }}>
          <StartImpersonationForm
            tenant={tenant}
            limits={statusPayload.limits}
            feedback={currentFeedback}
            gate={gate}
            identityChange={identityChange}
            onStarted={() => void impersonations.refetch()}
          />
        </SectionCard>
      )}

      {impersonating ? (
        <Typography variant="body2" color="text.secondary" sx={{ mb: 3 }}>
          {t('impersonations.recordsUnavailable')}
        </Typography>
      ) : (
        <SectionCard
          title={t('impersonations.records.title')}
          flushContent
          sx={{ mb: 3 }}
        >
          {tenant === '' ? (
            <EmptyState
              headingLevel="h3"
              title={t('impersonations.needTenant.title')}
              description={t('impersonations.needTenant.description')}
            />
          ) : (
            <>
              <AdminAsyncSection
                pending={pending}
                payload={rows}
                error={impersonations.error}
                refreshing={impersonations.isFetching}
                empty={rows !== undefined && rows.length === 0}
                headingLevel="h3"
                loading={
                  <ListSkeleton
                    label={t('impersonations.loading')}
                    rows={[
                      <Skeleton key="a" variant="text" width="60%" />,
                      <Skeleton key="b" variant="text" width="44%" />,
                    ]}
                  />
                }
                errorState={{
                  title: t('impersonations.error.title'),
                  description: t('impersonations.error.description'),
                  retryLabel: t('impersonations.retry'),
                  onRetry: () => void impersonations.refetch(),
                }}
                emptyState={{
                  title: t('impersonations.empty.title'),
                  description: t('impersonations.empty.description'),
                }}
              >
                {(settled) => (
                  <DataTable
                    rows={settled}
                    columns={columns}
                    rowKey={(record) => record.id}
                    pinLastColumn
                  />
                )}
              </AdminAsyncSection>
              <TablePager
                key={tenant}
                count={-1}
                page={recordPage}
                rowsPerPage={RECORDS_PAGE_SIZE}
                rowsPerPageOptions={[RECORDS_PAGE_SIZE]}
                onPageChange={(nextPage) => changeRecordPage(nextPage)}
                onRowsPerPageChange={() => undefined}
                hasNext={hasNextPage}
                rowsOnPage={rows?.length}
                unavailable={recordsFeedback.pending}
                reading={impersonations.isFetching}
              />
              <WriteFeedbackRegion outcome={recordsFeedback.outcome} />
            </>
          )}
        </SectionCard>
      )}

      {session !== null && (
        <StepUpChallenge
          open={gate.open}
          reason={gate.reason}
          session={session}
          onSuccess={() => {
            gate.succeed()
            void queryClient.invalidateQueries({
              queryKey: getAuthnSessionGetQueryKey(),
            })
          }}
          onCancel={gate.cancel}
        />
      )}
    </Box>
  )
}

const SHORTENED_TOLERANCE_MS = 60_000

type TtlChoice = 'm15' | 'm30' | 'deploymentDefault'

const TTL_SECONDS: Readonly<
  Record<Exclude<TtlChoice, 'deploymentDefault'>, number>
> = {
  m15: 900,
  m30: 1800,
}

interface StartImpersonationValues {
  account: AdminAccount | null
  reason: string
  ttl: TtlChoice
}

const START_DEFAULTS: StartImpersonationValues = {
  account: null,
  reason: '',
  ttl: 'deploymentDefault',
}

/** Whether the text carries a control character the server refuses. */
function containsControlCharacter(text: string): boolean {
  for (const character of text) {
    const code = character.codePointAt(0) ?? 0
    if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) {
      return true
    }
  }
  return false
}

/** Line breaks and tabs become spaces, as the server counts them as control characters. */
function sanitizeReason(text: string): string {
  return text.replace(/\r\n|[\r\n\t]/g, ' ')
}

function authTimeBoundary(
  session: AuthnSessionView | undefined,
  maxAuthAgeSeconds: number,
): number | null {
  if (session === undefined) {
    return null
  }
  if (session.assurance !== 'multi') {
    return null
  }
  const hasStrongMethod =
    session.methods?.some(
      (method) => method === 'otp' || method === 'webauthn',
    ) ?? false
  if (!hasStrongMethod || session.auth_time === undefined) {
    return null
  }
  const authTime = Date.parse(session.auth_time)
  return Number.isNaN(authTime) ? null : authTime + maxAuthAgeSeconds * 1000
}

function needsReverification(
  session: AuthnSessionView | undefined,
  maxAuthAgeSeconds: number,
  now: number,
): boolean {
  if (session === undefined) {
    return false
  }
  const boundary = authTimeBoundary(session, maxAuthAgeSeconds)
  return boundary === null || boundary <= now
}

function StartImpersonationForm({
  tenant,
  limits,
  feedback,
  gate,
  identityChange,
  onStarted,
}: {
  readonly tenant: string
  readonly limits: AuthnImpersonationLimits
  readonly feedback: WriteFeedback
  readonly gate: StepUpGate<() => void>
  readonly identityChange:
    | ((change: AdminImpersonationChange) => void | Promise<void>)
    | undefined
  readonly onStarted: () => void
}) {
  const { t, i18n } = useAdminUiTranslation()
  const formatTime = useFormatInstant()
  const onStarting = useAdminImpersonationStarting()
  const queryClient = useQueryClient()
  const ttlMenu = useInertSelectMenu()
  const sessionRead = useAuthnSessionGet()
  const startImpersonation = useAuthnImpersonationStart({
    mutation: {
      onSuccess: () => {
        void queryClient.resetQueries({
          queryKey: getAuthnImpersonationStatusQueryKey(),
        })
      },
    },
  })

  const form = useForm<StartImpersonationValues>({
    defaultValues: START_DEFAULTS,
  })
  const account = form.watch('account')
  const reason = form.watch('reason')
  const identity = useAccountIdentity(account?.id)
  const tenantHintId = useId()
  const reverifyId = useId()
  const reasonInputRef = useRef<HTMLInputElement | HTMLTextAreaElement | null>(
    null,
  )
  const pendingReasonCaret = useRef<number | null>(null)
  const previousTenant = useRef(tenant)

  useEffect(() => {
    if (previousTenant.current === tenant) {
      return
    }
    previousTenant.current = tenant
    form.resetField('account')
  }, [form, tenant])

  useEffect(() => {
    const caret = pendingReasonCaret.current
    if (caret === null) {
      return
    }
    pendingReasonCaret.current = null
    reasonInputRef.current?.setSelectionRange(caret, caret)
  }, [reason])

  const authAge = formatDuration(limits.max_auth_age_seconds, i18n.language)
  const maxTtl = formatDuration(limits.max_ttl_seconds, i18n.language)
  const [now, setNow] = useState(() => Date.now())
  const boundary = authTimeBoundary(
    sessionRead.data,
    limits.max_auth_age_seconds,
  )
  const reverifyNeeded = needsReverification(
    sessionRead.data,
    limits.max_auth_age_seconds,
    now,
  )
  useEffect(() => {
    if (reverifyNeeded || boundary === null) {
      return undefined
    }
    const delay = boundary - Date.now()
    if (delay <= 0) {
      setNow(Date.now())
      return undefined
    }
    const timer = setTimeout(() => setNow(Date.now()), delay)
    return () => clearTimeout(timer)
  }, [boundary, reverifyNeeded])

  const ttlPresets = (['m15', 'm30'] as const).filter(
    (option) => TTL_SECONDS[option] <= limits.max_ttl_seconds,
  )

  const submitExplanation =
    tenant === ''
      ? { unavailableDescribedBy: tenantHintId }
      : account === null
        ? { unavailableReason: t('impersonations.start.accountRequired') }
        : {}

  const validateReason = (value: string): true | string => {
    const trimmed = value.trim()
    const count = Array.from(trimmed).length
    if (count === 0) {
      return t('impersonations.start.reasonRequired')
    }
    if (count > limits.max_reason_chars) {
      return t('impersonations.start.reasonTooLong', {
        max: limits.max_reason_chars,
        count,
      })
    }
    if (containsControlCharacter(trimmed)) {
      return t('impersonations.start.reasonControl')
    }
    return true
  }

  const onSubmit = (values: StartImpersonationValues): void => {
    if (values.account === null) {
      return
    }
    const typedAccount = values.account.id
    const ttlSeconds =
      values.ttl === 'deploymentDefault' ? undefined : TTL_SECONDS[values.ttl]
    // The refused write's body is captured here: a step-up replay must
    // re-fire exactly this request, not whatever the fields hold later.
    const body = {
      data: {
        account: typedAccount,
        tenant,
        reason: values.reason.trim(),
        ...(ttlSeconds === undefined ? {} : { ttl_seconds: ttlSeconds }),
      },
    }
    const attempt = (): Promise<void> => {
      const release = onStarting?.()
      return feedback.run(async () => {
        try {
          const answer = await startImpersonation.mutateAsync(body)
          const receivedAt = Date.now()
          const known =
            answer.grant.target === typedAccount
              ? { name: identity.name, username: identity.username }
              : { name: undefined, username: undefined }
          form.reset()
          onStarted()
          notifyIdentityChange(identityChange, 'started')
          const endsAt = Date.parse(answer.grant.ends_at)
          if (
            ttlSeconds !== undefined &&
            !Number.isNaN(endsAt) &&
            endsAt < receivedAt + ttlSeconds * 1000 - SHORTENED_TOLERANCE_MS
          ) {
            return accountNotice(
              t,
              {
                named: 'impersonations.current.startedShortened',
                unnamed: 'impersonations.current.startedShortenedUnnamed',
              },
              known,
              { ends: formatTime(answer.grant.ends_at) },
            )
          }
          return accountNotice(
            t,
            {
              named: 'impersonations.current.started',
              unnamed: 'impersonations.current.startedUnnamed',
            },
            known,
          )
        } catch (error) {
          if (gate.intercept(error, () => void attempt())) {
            release?.()
            return null
          }
          release?.()
          throw error
        }
      })
    }
    void attempt()
  }

  const guardedSubmit = useActivationGuard(onSubmit, {
    busy: feedback.pending,
    unavailable: account === null || tenant === '',
  })

  return (
    <Box onSubmitCapture={() => feedback.reset()}>
      <FormLayout
        form={form}
        onSubmit={guardedSubmit}
        maxWidth={false}
        actions={
          <ActionButton
            type="submit"
            emphasis="primary"
            busy={feedback.pending}
            unavailable={account === null || tenant === ''}
            aria-describedby={reverifyNeeded ? reverifyId : undefined}
            {...submitExplanation}
          >
            {t('impersonations.start.submit')}
          </ActionButton>
        }
      >
        <Typography variant="body2" color="text.secondary">
          {t('impersonations.start.precondition')}
        </Typography>
        <Typography variant="body2" color="text.secondary">
          {t('impersonations.start.authAge', { authAge })}
        </Typography>
        <Typography variant="body2" color="text.secondary">
          {t('impersonations.start.auditNote')}
        </Typography>
        <FormField<StartImpersonationValues, 'account'>
          name="account"
          render={({ field }) => (
            <AccountSelector
              label={t('impersonations.start.accountLabel')}
              value={field.value}
              onChange={field.onChange}
              accountKind="user"
              accountStatus="active"
              memberOf={tenant === '' ? undefined : tenant}
              disabled={tenant === ''}
              readOnly={feedback.pending}
              fullWidth
            />
          )}
        />
        <FormField<StartImpersonationValues, 'reason'>
          name="reason"
          rules={{ validate: validateReason }}
          render={({ field, invalid, errorText }) => (
            <TextField
              {...field}
              inputRef={reasonInputRef}
              size="small"
              fullWidth
              multiline
              minRows={3}
              label={t('impersonations.start.reasonLabel')}
              error={invalid}
              slotProps={{ input: { readOnly: feedback.pending } }}
              onChange={(event) => {
                const raw = event.target.value
                const caret = event.target.selectionStart
                const clean = sanitizeReason(raw)
                pendingReasonCaret.current =
                  clean !== raw && caret !== null
                    ? sanitizeReason(raw.slice(0, caret)).length
                    : null
                field.onChange(clean)
              }}
              helperText={
                <Box
                  component="span"
                  sx={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'baseline',
                    gap: 1,
                  }}
                >
                  <Box component="span">{errorText ?? ''}</Box>
                  <Box
                    component="span"
                    sx={{ color: 'text.secondary', whiteSpace: 'nowrap' }}
                  >
                    {t('impersonations.start.reasonCount', {
                      count: Array.from(String(field.value).trim()).length,
                      max: limits.max_reason_chars,
                    })}
                  </Box>
                </Box>
              }
            />
          )}
        />
        <FormField<StartImpersonationValues, 'ttl'>
          name="ttl"
          sx={{ maxWidth: '24rem' }}
          render={({ field }) => (
            <TextField
              {...field}
              select
              slotProps={{
                input: { readOnly: feedback.pending },
                select: ttlMenu,
              }}
              size="small"
              fullWidth
              label={t('impersonations.start.ttlLabel')}
              helperText={t('impersonations.start.ttlHelper', { maxTtl })}
            >
              {ttlPresets.includes('m15') && (
                <MenuItem value="m15">
                  {t('impersonations.start.ttlOption.m15')}
                </MenuItem>
              )}
              {ttlPresets.includes('m30') && (
                <MenuItem value="m30">
                  {t('impersonations.start.ttlOption.m30')}
                </MenuItem>
              )}
              <MenuItem value="deploymentDefault">
                {t('impersonations.start.ttlOption.deploymentDefault', {
                  maxTtl,
                })}
              </MenuItem>
            </TextField>
          )}
        />
        {(tenant === '' || reverifyNeeded) && (
          <Box sx={{ display: 'flex', flexDirection: 'column', rowGap: 0.5 }}>
            {tenant === '' && (
              <Typography
                id={tenantHintId}
                variant="body2"
                color="text.secondary"
              >
                {t('impersonations.start.tenantHint')}
              </Typography>
            )}
            {reverifyNeeded && (
              <Typography
                id={reverifyId}
                variant="body2"
                color="text.secondary"
              >
                {t('impersonations.start.reverifyNeeded')}
              </Typography>
            )}
          </Box>
        )}
      </FormLayout>
    </Box>
  )
}
