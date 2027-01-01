/**
 * TenantDetailPage shows one tenant in full: its profile and status in a main
 * column with the status and profile writes, and its related pages, host
 * content and back link in a side column. A deleted tenant is a tombstone with
 * a notice and no write control.
 */

import { useCallback, useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import Alert from '@mui/material/Alert'
import Box from '@mui/material/Box'
import Skeleton from '@mui/material/Skeleton'
import { usePermission } from '@speed/auth-core'
import {
  ListSkeleton,
  RefreshButton,
  SectionCard,
  pageRefreshRead,
  useFormatInstant,
  usePageRefresh,
  useWriteFeedback,
} from '@speed/ui-kit'
import { AdminAsyncSection } from './internal/async-section.js'
import { identityLabel } from './internal/account-identity.js'
import { useAdminUiErrorText } from './internal/error-text.js'
import { takeLandingNotice } from './internal/landing-notice.js'
import { AdminLink } from './internal/navigation.js'
import { DefinitionRow, DetailLayout } from './internal/layout.js'
import { useAdminHasFeature } from './internal/features.js'
import {
  adminRouteById,
  useAdminRouteTable,
} from './internal/route-table.js'
import { StatusTag } from './internal/status-tag.js'
import { TENANT_QUERY_PARAM } from './internal/tenant-scope.js'
import { useSectionHeadingFocus, removedControlHeldFocus } from './internal/section-heading-focus.js'
import {
  TenantStatusControl,
  tenantKindLabel,
} from './internal/tenant-status-control.js'
import { useAdminUiTranslation } from './internal/translation.js'
import {
  useFailureScroll,
  WriteFeedbackRegion,
} from './internal/write-feedback.js'
import { useAdminOperations } from './operations.js'
import type { AdminTenant } from './operations.js'
import { AdminPageHeader } from './internal/page-header.js'
import {
  isPersonalTenant,
  TenantLifecycleActions,
} from './internal/tenant-lifecycle.js'
import { TenantProfileForm } from './TenantProfileForm.js'
import {
  displayNameOf,
  profileFieldsOf,
} from './TenantProfileFields.js'
import type { TenantProfileFields } from './TenantProfileFields.js'

const KNOWN_STATUSES = new Set<string>(['active', 'disabled', 'deleted'])

const TENANT_FEEDBACK_ID = 'tenant-write-feedback'

const LIFECYCLE_FAILURE_CODE = 'tenantLifecycle.failure'

function statusLabel(status: string, t: (key: string) => string): string {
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

/** The sibling administration pages this detail page links to, by declaration id. */
export type AdminTenantRelatedPage =
  | 'permissions'
  | 'invitations'
  | 'sso'
  | 'impersonations'

const RELATED_PAGES: readonly {
  readonly id: AdminTenantRelatedPage
  readonly labelKey: string
}[] = [
  { id: 'permissions', labelKey: 'tenantDetail.related.permissions' },
  { id: 'invitations', labelKey: 'tenantDetail.related.invitations' },
  { id: 'sso', labelKey: 'tenantDetail.related.sso' },
  { id: 'impersonations', labelKey: 'tenantDetail.related.impersonations' },
]

// A path already under the root is used as published; otherwise it is joined to
// the root. Without a root nothing resolves.
function siblingHref(
  path: string,
  rootHref: string | undefined,
): string | undefined {
  if (rootHref === undefined) {
    return undefined
  }
  const root = rootHref === '/' ? '' : rootHref.replace(/\/+$/, '')
  if (path === root || path.startsWith(`${root}/`)) {
    return path
  }
  return `${root}/${path.replace(/^\/+/, '')}`
}

/** Props of TenantDetailPage: the tenant to read and the host's slots around it. */
export interface TenantDetailPageProps {
  /** The tenant's name: what the request surface addresses it by. */
  readonly name: string
  /** The roster's path, for the breadcrumb and the back link; absent hides them. */
  readonly parentHref?: string
  /**
   * The console's root path, used to resolve a console-relative sibling path.
   * A path already under the root is used as published; absent, no sibling
   * link resolves.
   */
  readonly rootHref?: string
  /**
   * Overrides the href a sibling link points at, keyed by declaration id. The
   * target must still be published with its features present, so an override
   * changes where a link goes, never whether it exists.
   */
  readonly relatedHref?: Partial<Record<AdminTenantRelatedPage, string>>
  /**
   * Host sections appended to the main column after the page's own
   * sections, rendered with the loaded tenant.
   */
  readonly sections?: (tenant: AdminTenant) => ReactNode
  /**
   * Host content for the side column, rendered with the loaded tenant and
   * above the back link.
   */
  readonly aside?: (tenant: AdminTenant) => ReactNode
}

/**
 * TenantDetailPage reads the tenant by name and renders its summary, status
 * control, profile form, lifecycle controls and related pages.
 */
export function TenantDetailPage({
  name,
  parentHref,
  rootHref,
  relatedHref,
  sections,
  aside,
}: TenantDetailPageProps) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const formatTime = useFormatInstant()
  const resolveErrorText = useAdminUiErrorText()
  const tenant = operations.useTenant({ name })
  const feedback = useWriteFeedback()
  const feedbackSucceed = feedback.succeed
  const feedbackFail = feedback.fail
  const feedbackReset = feedback.reset
  const regionRef = useFailureScroll(feedback.outcome)
  const [lifecycleFailure, setLifecycleFailure] = useState<string | null>(null)
  const [statusFailed, setStatusFailed] = useState(false)
  const [statusPending, setStatusPending] = useState(false)
  const reportStatusPending = useCallback(
    (_name: string, pending: boolean) => {
      setStatusPending(pending)
    },
    [],
  )
  const handleWriteStart = useCallback(() => {
    feedbackReset()
    setStatusFailed(false)
    setLifecycleFailure(null)
  }, [feedbackReset])
  const handleSuccess = useCallback(
    (message: string) => {
      setStatusFailed(false)
      setLifecycleFailure(null)
      feedbackSucceed(message)
    },
    [feedbackSucceed],
  )
  const handleStatusFailure = useCallback(
    (error: unknown) => {
      setStatusFailed(true)
      setLifecycleFailure(null)
      feedbackFail(error)
    },
    [feedbackFail],
  )
  const handleLifecycleFailure = useCallback(
    (message: string) => {
      setStatusFailed(false)
      setLifecycleFailure(message)
      feedbackFail({ code: LIFECYCLE_FAILURE_CODE })
    },
    [feedbackFail],
  )
  // The card exists only when the group will render inside it: tenant.manage on
  // a live business organization.
  const canManageTenant = usePermission('system', 'tenant.manage')
  // A refresh remounts the profile card, withdrawing its draft and result.
  const [profileEpoch, setProfileEpoch] = useState(0)
  // A landed deletion withdraws the lifecycle card; the summary heading takes focus.
  const summaryFocus = useSectionHeadingFocus()
  const deletionLanded = useRef(false)
  const landingTaken = useRef<string | null>(null)
  const tenantStatus = tenant.data?.status
  const settledName = tenant.data?.name
  useEffect(() => {
    if (!deletionLanded.current) {
      return
    }
    if (tenantStatus !== 'deleted') {
      return
    }
    deletionLanded.current = false
    if (removedControlHeldFocus()) {
      summaryFocus.focusHeading()
    }
  }, [tenantStatus, summaryFocus.focusHeading])

  useEffect(() => {
    if (settledName === undefined || settledName !== name) {
      return
    }
    if (landingTaken.current === name) {
      return
    }
    landingTaken.current = name
    const message = takeLandingNotice(name)
    if (message !== null) {
      setStatusFailed(false)
      setLifecycleFailure(null)
      feedbackSucceed(message)
    }
  }, [settledName, name, feedbackSucceed])

  const pageRefresh = usePageRefresh(
    [pageRefreshRead('tenant-detail', tenant)],
    () => {
      feedbackReset()
      setStatusFailed(false)
      setLifecycleFailure(null)
      setProfileEpoch((epoch) => epoch + 1)
    },
  )

  // The tenant-addressed pages read the same tenant query parameter.
  const tenantParam = `${TENANT_QUERY_PARAM}=${encodeURIComponent(name)}`
  // Each sibling is found by its stable declaration id; a declaration the host
  // narrowed away has no link, and an override only replaces the target.
  const routes = useAdminRouteTable()
  const hasFeature = useAdminHasFeature()
  const related = RELATED_PAGES.flatMap((page) => {
    const target = adminRouteById(routes, page.id)
    if (target === undefined) {
      return []
    }
    if (target.requires?.some((feature) => !hasFeature(feature)) === true) {
      return []
    }
    const href = relatedHref?.[page.id] ?? siblingHref(target.path, rootHref)
    if (href === undefined) {
      return []
    }
    return [
      {
        // An override may already carry a query, so join with '&' in that case.
        href: `${href}${href.includes('?') ? '&' : '?'}${tenantParam}`,
        label: t(page.labelKey),
      },
    ]
  })

  const tenantLabel = displayNameOf(tenant.data?.display_name ?? '', name)

  const crumbs = [
    { label: t('shell.title') },
    ...(parentHref === undefined
      ? [{ label: t('tenants.title') }]
      : [{ label: t('tenants.title'), href: parentHref }]),
    { label: t('tenantDetail.title', { name: tenantLabel }) },
  ]

  const main = (settled: AdminTenant) => {
    const disabled = settled.status === 'disabled'
    // A tombstone is terminal: no write control at all.
    const deleted = settled.status === 'deleted'
    const lifecycle = canManageTenant && !isPersonalTenant(settled.kind)
    const owner =
      identityLabel(settled.owner_display_name, settled.owner_username) ??
      t('common.emptyValue')
    return (
      <Box sx={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
        {deleted && (
          <Alert severity="info">
            {t('tenantDetail.tombstone', {
              name: displayNameOf(settled.display_name, settled.name),
              time: formatTime(settled.deleted_at ?? ''),
            })}
          </Alert>
        )}
        <SectionCard
          ref={summaryFocus.sectionRef}
          title={t('tenantDetail.summary')}
        >
          <Box component="dl" sx={{ margin: 0 }}>
            <DefinitionRow label={t('tenantDetail.field.name')} value={settled.name} />
            <DefinitionRow
              label={t('tenantProfile.field.displayName')}
              value={displayNameOf(settled.display_name, settled.name)}
            />
            <DefinitionRow
              label={t('tenantDetail.field.kind')}
              value={tenantKindLabel(settled, t)}
            />
            <DefinitionRow
              label={t('tenantDetail.field.owner')}
              value={owner}
            />
            <DefinitionRow
              label={t('tenantDetail.field.status')}
              alignItems="center"
              value={
                <Box
                  component="span"
                  sx={{
                    display: 'inline-flex',
                    alignItems: 'center',
                    columnGap: 1,
                  }}
                >
                  <StatusTag
                    label={statusLabel(settled.status, t)}
                    tone={settled.status === 'active' ? 'success' : 'default'}
                  />
                  <TenantStatusControl
                    tenant={settled}
                    onSuccess={handleSuccess}
                    onFailure={handleStatusFailure}
                    onWriteStart={handleWriteStart}
                    failureId={TENANT_FEEDBACK_ID}
                    onWritePendingChange={reportStatusPending}
                    invalid={statusFailed}
                  />
                </Box>
              }
            />
            {disabled && (
              <DefinitionRow
                label={t('tenantDetail.field.disabledBy')}
                value={disabledByLabel(settled.disabled_by, t)}
              />
            )}
            {deleted && (
              <DefinitionRow
                label={t('tenantDetail.field.deletedAt')}
                value={
                  settled.deleted_at !== undefined && settled.deleted_at !== ''
                    ? formatTime(settled.deleted_at)
                    : t('common.emptyValue')
                }
              />
            )}
            <DefinitionRow
              label={t('tenantProfile.field.description')}
              value={settled.description || t('common.emptyValue')}
            />
            <DefinitionRow
              label={t('tenantProfile.field.contactEmail')}
              value={settled.contact_email || t('common.emptyValue')}
            />
            <DefinitionRow
              label={t('tenantProfile.field.website')}
              value={settled.website || t('common.emptyValue')}
            />
            <DefinitionRow
              label={t('tenantProfile.field.createdAt')}
              value={formatTime(settled.created_at)}
            />
          </Box>
        </SectionCard>

        {!deleted && !settled.system && lifecycle && (
          <TenantLifecycleCard
            tenant={settled}
            onSuccess={handleSuccess}
            onFailure={handleLifecycleFailure}
            onWriteStart={handleWriteStart}
            onDeleted={() => {
              deletionLanded.current = true
            }}
          />
        )}

        {!deleted && (
          <TenantProfileCard
            key={`${settled.name}:${profileEpoch}`}
            tenant={settled}
          />
        )}

        {sections?.(settled)}
      </Box>
    )
  }

  const rows = tenant.data
  const pending = tenant.isPending && rows === undefined
  const outcome = feedback.outcome
  let codeTexts: Readonly<Record<string, string>> | undefined
  if (outcome?.kind === 'failure') {
    if (outcome.code === LIFECYCLE_FAILURE_CODE && lifecycleFailure !== null) {
      codeTexts = { [LIFECYCLE_FAILURE_CODE]: lifecycleFailure }
    } else {
      codeTexts = {
        [outcome.code]: t('tenants.status.failed', {
          name: rows?.name ?? name,
          reason: resolveErrorText(outcome.code, outcome.retryAfterSeconds),
        }),
      }
    }
  }

  const hasHostSide = rows !== undefined && aside !== undefined
  const relatedCard =
    rows !== undefined && rows.status !== 'deleted' && related.length > 0 ? (
      <SectionCard title={t('tenantDetail.related.title')}>
        <Box
          component="ul"
          sx={{
            listStyle: 'none',
            margin: 0,
            padding: 0,
            display: 'flex',
            flexDirection: 'column',
            gap: 1,
          }}
        >
          {related.map((link) => (
            <Box component="li" key={link.href}>
              <AdminLink href={link.href}>{link.label}</AdminLink>
            </Box>
          ))}
        </Box>
        {!hasHostSide && parentHref !== undefined && (
          <Box sx={{ mt: 2 }}>
            <AdminLink href={parentHref}>{t('tenantDetail.back')}</AdminLink>
          </Box>
        )}
      </SectionCard>
    ) : null
  const side = (
    <Box sx={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
      {relatedCard}
      {(hasHostSide || (parentHref !== undefined && relatedCard === null)) && (
        <SectionCard>
          {rows !== undefined && aside !== undefined ? aside(rows) : null}
          {parentHref !== undefined && (
            <Box sx={{ mt: hasHostSide ? 2 : 0 }}>
              <AdminLink href={parentHref}>{t('tenantDetail.back')}</AdminLink>
            </Box>
          )}
        </SectionCard>
      )}
    </Box>
  )

  return (
    <Box>
      <AdminPageHeader
        title={t('tenantDetail.title', { name: tenantLabel })}
        breadcrumbs={crumbs}
        actions={
          <RefreshButton
            busy={pageRefresh.busy}
            writePending={statusPending}
            label={t('common.refresh')}
            onClick={pageRefresh.refresh}
          />
        }
        sx={{ mb: 2 }}
      />

      <Box id={TENANT_FEEDBACK_ID} ref={regionRef}>
        <WriteFeedbackRegion outcome={outcome} codeTexts={codeTexts} />
      </Box>

      <DetailLayout
        main={
          <AdminAsyncSection
            pending={pending}
            payload={rows}
            error={tenant.error}
            refreshing={tenant.isFetching}
            empty={false}
            headingLevel="h2"
            placeholderSurface="card"
            loading={
              <ListSkeleton
                label={t('tenantDetail.loading')}
                rows={[
                  <Skeleton key="a" variant="text" width="56%" />,
                  <Skeleton key="b" variant="text" width="44%" />,
                  <Skeleton key="c" variant="text" width="38%" />,
                ]}
              />
            }
            errorState={{
              title: t('tenantDetail.error.title'),
              description: t('tenantDetail.error.description'),
              retryLabel: t('tenantDetail.retry'),
              onRetry: () => void tenant.refetch(),
            }}
            notFoundState={{
              title: t('detail.notFound.title'),
              description: t('detail.notFound.description'),
              retryLabel: t('tenantDetail.retry'),
              onRetry: () => void tenant.refetch(),
            }}
          >
            {main}
          </AdminAsyncSection>
        }
        side={side}
      />
    </Box>
  )
}

function TenantLifecycleCard({
  tenant,
  onSuccess,
  onFailure,
  onWriteStart,
  onDeleted,
}: {
  readonly tenant: AdminTenant
  readonly onSuccess: (message: string) => void
  readonly onFailure: (message: string) => void
  readonly onWriteStart: (name: string) => void
  readonly onDeleted: (name: string) => void
}) {
  const { t } = useAdminUiTranslation()
  return (
    <SectionCard
      title={t('tenantLifecycle.sectionTitle')}
      description={t('tenantLifecycle.sectionDescription')}
    >
      <TenantLifecycleActions
        tenant={tenant}
        onSuccess={onSuccess}
        onFailure={onFailure}
        onWriteStart={onWriteStart}
        onDeleted={onDeleted}
      />
    </SectionCard>
  )
}

// Its own write scope, so its result never shares a region with the status control.
// A settled value that changed replaces the draft; a same-value refetch leaves an
// edit alone.
function TenantProfileCard({ tenant }: { readonly tenant: AdminTenant }) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const setProfile = operations.useSetTenantProfile()
  const feedback = useWriteFeedback()
  const regionRef = useFailureScroll(feedback.outcome)
  const [draft, setDraft] = useState<TenantProfileFields>(() =>
    profileFieldsOf(tenant),
  )
  const appliedSignature = useRef(JSON.stringify(profileFieldsOf(tenant)))
  useEffect(() => {
    const signature = JSON.stringify(profileFieldsOf(tenant))
    if (appliedSignature.current === signature) {
      return
    }
    appliedSignature.current = signature
    setDraft(profileFieldsOf(tenant))
  }, [tenant])

  return (
    <SectionCard
      title={t('tenantProfile.form.title')}
      description={t('tenantProfile.form.description')}
    >
      <TenantProfileForm
        value={draft}
        onChange={setDraft}
        onSubmit={(next) => {
          void feedback.run(async () => {
            await setProfile.mutateAsync({ name: tenant.name, fields: next })
            return t('tenantProfile.form.savedNamed', {
              name: displayNameOf(next.displayName, tenant.name),
            })
          })
        }}
        saving={feedback.pending}
        name={tenant.name}
      />
      <Box ref={regionRef} sx={{ mt: 2 }}>
        <WriteFeedbackRegion outcome={feedback.outcome} />
      </Box>
    </SectionCard>
  )
}
