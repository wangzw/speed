/**
 * TenantRosterPage lists the platform roster, enables or disables a tenant and
 * opens each row's lifecycle menu. Write results land in one page-level region;
 * a tombstone row is subdued and carries no write control; the tenant name is
 * the row's identity, never an internal identifier.
 */

import { useCallback, useEffect, useRef, useState } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Chip from '@mui/material/Chip'
import Skeleton from '@mui/material/Skeleton'
import Typography from '@mui/material/Typography'
import { isPlainPrimaryClick } from '@speed/layout-kit'
import {
  DataTable,
  ListSkeleton,
  PRIMARY_COLUMN_MAX_WIDTH,
  RefreshButton,
  SectionCard,
  pageRefreshRead,
  primaryColumnMaxWidthSx,
  touchTargetSx,
  useFormatInstant,
  usePageRefresh,
  useWriteFeedback,
} from '@speed/ui-kit'
import type { DataTableColumn } from '@speed/ui-kit'
import { AdminAsyncSection } from './internal/async-section.js'
import { identityLabel } from './internal/account-identity.js'
import { useAdminUiErrorText } from './internal/error-text.js'
import { FailureMarkIcon } from './internal/icons.js'
import { AdminLink, useAdminNavigate } from './internal/navigation.js'
import { StatusTag } from './internal/status-tag.js'
import { TenantLifecycleMenu } from './internal/tenant-lifecycle.js'
import { TenantStatusControl } from './internal/tenant-status-control.js'
import { useAdminUiTranslation } from './internal/translation.js'
import {
  useFailureScroll,
  WriteFeedbackRegion,
} from './internal/write-feedback.js'
import { removedControlHeldFocus } from './internal/section-heading-focus.js'
import { useAdminOperations } from './operations.js'
import type { AdminTenant } from './operations.js'
import { AdminPageHeader } from './internal/page-header.js'
import { displayNameOf } from './TenantProfileFields.js'

const KNOWN_STATUSES = new Set<string>(['active', 'disabled', 'deleted'])

const PAGE_FEEDBACK_ID = 'tenants-write-feedback'

const LIFECYCLE_FAILURE_CODE = 'tenantLifecycle.failure'

const TOUCH_TARGET_MIN_PX = touchTargetSx['@media (pointer: coarse)'].minHeight

function statusLabel(
  status: string,
  t: (key: string) => string,
): string {
  return KNOWN_STATUSES.has(status)
    ? t(`tenants.status.${status}`)
    : t('tenants.status.other')
}

function disabledByLabel(
  source: string | undefined,
  t: (key: string) => string,
): string {
  return source === 'account'
    ? t('tenants.disabledBy.account')
    : t('tenants.disabledBy.operator')
}

function kindLabel(
  tenant: AdminTenant,
  t: (key: string) => string,
): string {
  if (tenant.system) {
    return t('common.tenantKind.platform')
  }
  return t(
    tenant.kind === 'personal'
      ? 'common.tenantKind.personal'
      : 'common.tenantKind.business',
  )
}

/** Props of TenantRosterPage: the roster path and optional host columns. */
export interface TenantRosterPageProps {
  /**
   * The roster's matched path, for the rows' detail links; absent leaves
   * the display name as plain text.
   */
  readonly basePath?: string
  /**
   * Host columns inserted after the roster's own fields and before the
   * row-actions column. Each host column takes its own ui-kit priority; the
   * page does not choose for it.
   */
  readonly extraColumns?: readonly DataTableColumn<AdminTenant>[]
}

/**
 * TenantRosterPage lists the platform roster, enables or disables a tenant and
 * opens each row's lifecycle menu.
 */
export function TenantRosterPage({
  basePath,
  extraColumns,
}: TenantRosterPageProps) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const formatTime = useFormatInstant()
  const navigate = useAdminNavigate()
  const resolveErrorText = useAdminUiErrorText()
  const tenants = operations.useTenants()
  const rows = tenants.data

  const [pendingRowWrites, setPendingRowWrites] = useState<ReadonlySet<string>>(
    () => new Set<string>(),
  )
  const reportRowWritePending = useCallback(
    (name: string, pending: boolean) => {
      setPendingRowWrites((current) => {
        if (current.has(name) === pending) {
          return current
        }
        const next = new Set(current)
        if (pending) {
          next.add(name)
        } else {
          next.delete(name)
        }
        return next
      })
    },
    [],
  )

  const [pendingTransfers, setPendingTransfers] = useState<ReadonlySet<string>>(
    () => new Set<string>(),
  )
  const reportPendingTransfer = useCallback(
    (name: string, pending: boolean) => {
      setPendingTransfers((current) => {
        if (current.has(name) === pending) {
          return current
        }
        const next = new Set(current)
        if (pending) {
          next.add(name)
        } else {
          next.delete(name)
        }
        return next
      })
    },
    [],
  )

  const feedback = useWriteFeedback()
  const feedbackSucceed = feedback.succeed
  const feedbackFail = feedback.fail
  const feedbackReset = feedback.reset
  const [statusFailedRow, setStatusFailedRow] = useState<string | null>(null)
  const [lifecycleFailedRow, setLifecycleFailedRow] = useState<string | null>(
    null,
  )
  const [lifecycleFailure, setLifecycleFailure] = useState<string | null>(
    null,
  )
  const regionRef = useFailureScroll(feedback.outcome)

  const clearRowMarks = useCallback(() => {
    setStatusFailedRow(null)
    setLifecycleFailedRow(null)
    setLifecycleFailure(null)
  }, [])
  const handleWriteStart = useCallback(() => {
    feedbackReset()
    clearRowMarks()
  }, [feedbackReset, clearRowMarks])
  const handleSuccess = useCallback(
    (message: string) => {
      clearRowMarks()
      feedbackSucceed(message)
    },
    [clearRowMarks, feedbackSucceed],
  )
  const handleStatusFailure = useCallback(
    (name: string, error: unknown) => {
      setStatusFailedRow(name)
      setLifecycleFailedRow(null)
      setLifecycleFailure(null)
      feedbackFail(error)
    },
    [feedbackFail],
  )
  const handleLifecycleFailure = useCallback(
    (name: string, message: string) => {
      setLifecycleFailedRow(name)
      setStatusFailedRow(null)
      setLifecycleFailure(message)
      feedbackFail({ code: LIFECYCLE_FAILURE_CODE })
    },
    [feedbackFail],
  )

  const rosterListRef = useRef<HTMLDivElement | null>(null)
  const deletionFocus = useRef<{
    readonly name: string
    readonly index: number
  } | null>(null)
  const recordDeletion = useCallback(
    (name: string) => {
      const list = rosterListRef.current
      if (list === null) {
        return
      }
      const label = t('tenants.actionsAria', { name })
      const triggers = Array.from(
        list.querySelectorAll<HTMLElement>('button[aria-haspopup="menu"]'),
      )
      const index = triggers.findIndex(
        (trigger) => trigger.getAttribute('aria-label') === label,
      )
      if (index >= 0) {
        deletionFocus.current = { name, index }
      }
    },
    [t],
  )
  const [refreshGeneration, setRefreshGeneration] = useState(0)
  const pageRefresh = usePageRefresh(
    [pageRefreshRead('tenants', tenants)],
    () => {
      feedbackReset()
      clearRowMarks()
      setRefreshGeneration((generation) => generation + 1)
    },
  )

  const columns: DataTableColumn<AdminTenant>[] = [
    {
      id: 'displayName',
      header: t('tenantProfile.field.displayName'),
      cellWrap: 'nowrap',
      cellFullValue: (tenant) =>
        displayNameOf(tenant.display_name, tenant.name),
      // The shared cap bounds the content and its copy control together.
      contentMaxWidth: PRIMARY_COLUMN_MAX_WIDTH,
      cell: (tenant) => {
        const name = displayNameOf(tenant.display_name, tenant.name)
        const deleted = tenant.status === 'deleted'
        return basePath === undefined ? (
          <Typography
            variant="body2"
            sx={deleted ? { color: 'text.secondary' } : undefined}
          >
            {name}
          </Typography>
        ) : (
          <AdminLink
            href={`${basePath}/${encodeURIComponent(tenant.name)}`}
            sx={deleted ? { color: 'text.secondary' } : undefined}
          >
            {name}
          </AdminLink>
        )
      },
    },
    {
      id: 'name',
      header: t('tenants.column.name'),
      priority: 'medium',
      cellWrap: 'nowrap',
      cell: (tenant) => (
        <Typography
          variant="body2"
          noWrap
          sx={{
            ...primaryColumnMaxWidthSx,
            fontWeight: 500,
            ...(tenant.status === 'deleted' ? { color: 'text.secondary' } : {}),
          }}
          title={tenant.name}
        >
          {tenant.name}
        </Typography>
      ),
    },
    {
      id: 'kind',
      header: t('tenants.column.kind'),
      priority: 'medium',
      cellWrap: 'nowrap',
      cell: (tenant) => (
        <Typography
          variant="body2"
          sx={
            tenant.status === 'deleted'
              ? { color: 'text.secondary' }
              : undefined
          }
        >
          {kindLabel(tenant, t)}
        </Typography>
      ),
    },
    {
      id: 'owner',
      header: t('tenants.column.owner'),
      priority: 'medium',
      cellWrap: 'nowrap',
      cell: (tenant) => {
        const owner =
          identityLabel(tenant.owner_display_name, tenant.owner_username) ??
          t('common.emptyValue')
        return (
          <Typography
            variant="body2"
            noWrap
            sx={
              tenant.status === 'deleted'
                ? { color: 'text.secondary' }
                : undefined
            }
            title={owner}
          >
            {owner}
          </Typography>
        )
      },
    },
    {
      id: 'status',
      header: t('tenants.column.status'),
      cell: (tenant) => {
        const deleted = tenant.status === 'deleted'
        const failed = statusFailedRow === tenant.name
        const pendingTransfer = pendingTransfers.has(tenant.name)
        const deletedAt =
          deleted &&
          tenant.deleted_at !== undefined &&
          tenant.deleted_at !== ''
            ? t('tenants.deletedAt', {
                time: formatTime(tenant.deleted_at),
              })
            : undefined
        const pendingTag = (
          <Chip
            size="small"
            variant="outlined"
            color="info"
            label={t('tenants.pendingTransfer')}
          />
        )
        return (
          <Box
            sx={[
              touchTargetSx,
              {
                display: 'flex',
                flexDirection: 'column',
                justifyContent: 'center',
                minHeight: TOUCH_TARGET_MIN_PX,
              },
            ]}
          >
            {deleted ? (
              <StatusTag
                label={statusLabel(tenant.status, t)}
                tone="error"
                icon={<FailureMarkIcon size={14} />}
                note={deletedAt}
              />
            ) : (
              <Box
                sx={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  columnGap: 1,
                  rowGap: 0.5,
                }}
              >
                <Typography variant="body2" color="text.secondary">
                  {statusLabel(tenant.status, t)}
                </Typography>
                <TenantStatusControl
                  tenant={tenant}
                  onSuccess={handleSuccess}
                  onFailure={(error) =>
                    handleStatusFailure(tenant.name, error)
                  }
                  onWriteStart={handleWriteStart}
                  failureId={PAGE_FEEDBACK_ID}
                  refreshGeneration={refreshGeneration}
                  onWritePendingChange={reportRowWritePending}
                  invalid={failed}
                />
                {pendingTransfer &&
                  (basePath === undefined ? (
                    pendingTag
                  ) : (
                    <AdminLink
                      href={`${basePath}/${encodeURIComponent(tenant.name)}`}
                      sx={{ textDecoration: 'none' }}
                    >
                      {pendingTag}
                    </AdminLink>
                  ))}
              </Box>
            )}
            {tenant.status === 'disabled' && (
              <Typography
                variant="caption"
                color="text.secondary"
                sx={{ display: 'block' }}
              >
                {disabledByLabel(tenant.disabled_by, t)}
              </Typography>
            )}
            {failed && (
              <Typography
                variant="caption"
                color="error"
                sx={{ display: 'block' }}
              >
                {t('tenants.status.rowFailed')}
              </Typography>
            )}
          </Box>
        )
      },
    },
    ...(extraColumns ?? []).map((column) => ({
      ...column,
      cell: (tenant: AdminTenant, index: number) =>
        tenant.status === 'deleted' ? (
          <Box sx={{ color: 'text.secondary' }}>
            {column.cell(tenant, index)}
          </Box>
        ) : (
          column.cell(tenant, index)
        ),
    })),
    {
      id: 'actions',
      align: 'right',
      header: t('tenants.column.actions'),
      cell: (tenant) => {
        const failed = lifecycleFailedRow === tenant.name
        return (
          <TenantLifecycleMenu
            tenant={tenant}
            invalid={failed}
            describedBy={failed ? PAGE_FEEDBACK_ID : undefined}
            onSuccess={handleSuccess}
            onFailure={(message) =>
              handleLifecycleFailure(tenant.name, message)
            }
            onWriteStart={handleWriteStart}
            onDeleted={recordDeletion}
            onPendingChange={reportPendingTransfer}
          />
        )
      },
    },
  ]

  // A landed deletion removes the row's menu trigger that started the write:
  // the next row's trigger takes focus, else the previous row's, else the list.
  useEffect(() => {
    const removed = deletionFocus.current
    if (removed === null) {
      return
    }
    // A failed re-read never confirms the row left.
    if (tenants.error !== null) {
      deletionFocus.current = null
      return
    }
    if (rows === undefined) {
      return
    }
    const list = rosterListRef.current
    if (list === null) {
      return
    }
    const triggers = Array.from(
      list.querySelectorAll<HTMLElement>('button[aria-haspopup="menu"]'),
    )
    const removedLabel = t('tenants.actionsAria', { name: removed.name })
    if (
      triggers.some(
        (trigger) => trigger.getAttribute('aria-label') === removedLabel,
      )
    ) {
      return
    }
    deletionFocus.current = null
    if (!removedControlHeldFocus()) {
      return
    }
    const target = triggers[removed.index] ?? triggers[removed.index - 1]
    if (target !== undefined) {
      target.focus()
      return
    }
    list.focus()
  }, [rows, tenants.error, t])
  // isPending covers the first fetch and one parked offline; both keep loading.
  const pending = tenants.isPending && rows === undefined

  const outcome = feedback.outcome
  let codeTexts: Readonly<Record<string, string>> | undefined
  if (outcome?.kind === 'failure') {
    if (outcome.code === LIFECYCLE_FAILURE_CODE && lifecycleFailure !== null) {
      codeTexts = { [LIFECYCLE_FAILURE_CODE]: lifecycleFailure }
    } else if (statusFailedRow !== null) {
      codeTexts = {
        [outcome.code]: t('tenants.status.failed', {
          name: statusFailedRow,
          reason: resolveErrorText(outcome.code, outcome.retryAfterSeconds),
        }),
      }
    }
  }

  return (
    <Box>
      <AdminPageHeader
        title={t('tenants.title')}
        breadcrumbs={[
          { label: t('shell.title') },
          { label: t('tenants.title') },
        ]}
        actions={
          <Box
            sx={{
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              columnGap: 2,
              rowGap: 1,
            }}
          >
            {basePath === undefined ? null : (
              <Button
                component="a"
                href={`${basePath}/new`}
                variant="contained"
                size="small"
                onClick={
                  navigate === undefined
                    ? undefined
                    : (event) => {
                        if (!isPlainPrimaryClick(event)) {
                          return
                        }
                        event.preventDefault()
                        navigate(`${basePath}/new`)
                      }
                }
              >
                {t('tenants.register')}
              </Button>
            )}
            <RefreshButton
              busy={pageRefresh.busy}
              writePending={pendingRowWrites.size > 0}
              label={t('common.refresh')}
              onClick={pageRefresh.refresh}
            />
          </Box>
        }
        sx={{ mb: 2 }}
      />

      <Box id={PAGE_FEEDBACK_ID} ref={regionRef}>
        <WriteFeedbackRegion outcome={outcome} codeTexts={codeTexts} />
      </Box>

      <SectionCard flushContent>
        <Box
          ref={rosterListRef}
          role="group"
          aria-label={t('tenants.title')}
          tabIndex={-1}
        >
          <AdminAsyncSection
            pending={pending}
            payload={rows}
            error={tenants.error}
            refreshing={tenants.isFetching}
            empty={rows !== undefined && rows.length === 0}
            headingLevel="h2"
            loading={
              <ListSkeleton
                label={t('tenants.loading')}
                rows={[
                  <Skeleton key="a" variant="text" width="60%" />,
                  <Skeleton key="b" variant="text" width="42%" />,
                ]}
              />
            }
            errorState={{
              title: t('tenants.error.title'),
              description: t('tenants.error.description'),
              retryLabel: t('tenants.retry'),
              onRetry: () => void tenants.refetch(),
            }}
            emptyState={{
              title: t('tenants.empty.title'),
              description: t('tenants.empty.description'),
            }}
          >
            {(settled) => (
              <DataTable
                rows={settled}
                columns={columns}
                rowKey={(tenant) => tenant.name}
              />
            )}
          </AdminAsyncSection>
        </Box>
      </SectionCard>
    </Box>
  )
}
