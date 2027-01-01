import { useMemo } from 'react'
import Box from '@mui/material/Box'
import Skeleton from '@mui/material/Skeleton'
import {
  httpStatusOf,
  ListSkeleton,
  SectionCard,
  useFormatInstant,
} from '@speed/ui-kit'
import {
  AdminAsyncSection,
  isForbidden,
  isNotFound,
} from './internal/async-section.js'
import {
  AccountIdentity,
  AuditActorIdentity,
  auditDetailNamesAccount,
  AuditObjectIdentity,
} from './internal/account-identity.js'
import { AuditOutcome } from './internal/audit-outcome.js'
import { useAuditVocabulary } from './internal/audit-vocabulary.js'
import { AdminLink } from './internal/navigation.js'
import { DefinitionRow, DetailLayout } from './internal/layout.js'
import { RefreshButton } from '@speed/ui-kit'
import { useAdminUiTranslation } from './internal/translation.js'
import { useAdminOperations } from './operations.js'
import type { AdminAuditRecord } from './operations.js'
import { AdminPageHeader } from './internal/page-header.js'

const KNOWN_SOURCES: ReadonlySet<string> = new Set([
  'statement',
  'event',
  'request',
  'seam',
])

const KNOWN_DETAIL_KEYS: ReadonlySet<string> = new Set([
  'action_id',
  'key',
  'layer',
  'tenant',
  'account',
  'by',
  'on_behalf_of',
  'impersonation_scope',
  'session',
  'sid',
  'reason',
  'method',
  'channel',
  'client_id',
  'change',
  'delivery',
  'path',
  'endpoint',
  'code',
  'error',
  'ttl',
  'rows_affected',
])

/** The statuses besides 404 that the record read renders as not found. */
const NOT_FOUND_STATUSES: readonly number[] = [400]

const SUMMARY_SKELETON_WIDTHS = ['48%', '86%', '72%'] as const

/** Props for AuditDetailPage: the record id and the optional audit query path. */
export interface AuditDetailPageProps {
  /** The record to show. */
  readonly id: string
  /** The audit query's path, for the breadcrumb and the back link; absent hides them. */
  readonly parentHref?: string
}

/** AuditDetailPage renders one audit record, its detail entries and a back link. */
export function AuditDetailPage({ id, parentHref }: AuditDetailPageProps) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const formatTime = useFormatInstant()
  const record = operations.useAuditRecord({ id })
  const auditVocabulary = useAuditVocabulary()

  const detailEntries = useMemo(() => {
    const detail = record.data?.detail
    return detail === undefined ? [] : Object.entries(detail).sort(([a], [b]) => a.localeCompare(b))
  }, [record.data])

  const shown = (value: string): string =>
    value === '' ? t('common.emptyValue') : value

  const rows = record.data
  const pending =
    auditVocabulary.status === 'pending' ||
    (record.isPending && rows === undefined)
  // A refusal or a not-found answer replaces the record in the main column, so
  // the title and the summary drop the record an earlier read left behind.
  const status = httpStatusOf(record.error)
  const withdrawn =
    isForbidden(record.error) ||
    isNotFound(record.error) ||
    (status !== null && NOT_FOUND_STATUSES.includes(status))
  const shownRecord = withdrawn ? undefined : rows
  const shownActionTitle =
    shownRecord === undefined
      ? undefined
      : auditVocabulary.lookup.actionDisplayName(shownRecord.action)

  const listHref =
    parentHref === undefined ? undefined : `${parentHref}${window.location.search}`

  const crumbs = [
    { label: t('shell.title') },
    ...(listHref === undefined
      ? [{ label: t('audit.title') }]
      : [{ label: t('audit.title'), href: listHref }]),
    { label: t('auditDetail.crumb', { id }) },
  ]

  const main = (settled: AdminAuditRecord) => {
    const actionTitle = auditVocabulary.lookup.actionDisplayName(settled.action)
    return (
      <>
        <SectionCard title={t('auditDetail.summary')}>
          <Box component="dl" sx={{ margin: 0 }}>
            <DefinitionRow label={t('auditDetail.field.id')} value={settled.id} />
            <DefinitionRow
              label={t('auditDetail.field.action')}
              value={
                actionTitle === undefined ? (
                  shown(settled.action)
                ) : (
                  <>
                    {actionTitle}{' '}
                    <Box
                      component="span"
                      sx={(theme) => ({
                        color: 'text.secondary',
                        fontFamily: theme.typography.fontFamilyMono,
                      })}
                    >
                      {settled.action}
                    </Box>
                  </>
                )
              }
            />
            <DefinitionRow
              label={t('auditDetail.field.object')}
              value={
                settled.object === '' ? (
                  t('common.emptyValue')
                ) : (
                  <AuditObjectIdentity object={settled.object} />
                )
              }
            />
            <DefinitionRow label={t('auditDetail.field.purpose')} value={shown(settled.purpose)} />
            <DefinitionRow label={t('auditDetail.field.tenant')} value={shown(settled.tenant)} />
            <DefinitionRow
              label={t('auditDetail.field.source')}
              value={shown(
                KNOWN_SOURCES.has(settled.source)
                  ? t(`auditDetail.sourceValue.${settled.source}`)
                  : settled.source,
              )}
            />
          </Box>
        </SectionCard>

        {detailEntries.length > 0 && (
          <SectionCard title={t('auditDetail.detailTitle')} sx={{ mt: 3 }}>
            <Box component="dl" sx={{ margin: 0 }}>
              {detailEntries.map(([key, value]) => (
                <DefinitionRow
                  key={key}
                  label={
                    KNOWN_DETAIL_KEYS.has(key) ? t(`auditDetail.detailKey.${key}`) : key
                  }
                  value={
                    value === ''
                      ? t('common.emptyValue')
                      : auditDetailNamesAccount(settled.action, key)
                        ? <AccountIdentity account={value} />
                        : value
                  }
                />
              ))}
            </Box>
          </SectionCard>
        )}
      </>
    )
  }

  const backLink =
    listHref === undefined ? undefined : (
      <AdminLink href={listHref}>{t('auditDetail.back')}</AdminLink>
    )

  const side = (settled: AdminAuditRecord | undefined) => {
    // A failed read leaves nothing to summarize, only the way back.
    if (settled === undefined && !pending) {
      return backLink
    }
    const outcomeTitle =
      settled === undefined
        ? undefined
        : auditVocabulary.lookup.outcomeDisplayName(settled.outcome)
    return (
      <SectionCard title={t('auditDetail.sideTitle')}>
        {settled === undefined ? (
          // The main column's loading status announces the read.
          <Box aria-hidden>
            {SUMMARY_SKELETON_WIDTHS.map((width) => (
              <Box
                key={width}
                sx={{ paddingY: 1, borderBottom: 1, borderColor: 'divider' }}
              >
                <Skeleton variant="text" width={width} />
              </Box>
            ))}
          </Box>
        ) : (
          <Box component="dl" sx={{ margin: 0 }}>
            <DefinitionRow
              stacked
              label={t('auditDetail.field.outcome')}
              value={
                <>
                  <AuditOutcome
                    value={settled.outcome}
                    vocabulary={auditVocabulary.lookup}
                  />
                  {outcomeTitle !== undefined &&
                    outcomeTitle !== settled.outcome && (
                      <>
                        {' '}
                        <Box
                          component="span"
                          sx={(theme) => ({
                            color: 'text.secondary',
                            fontFamily: theme.typography.fontFamilyMono,
                          })}
                        >
                          {settled.outcome}
                        </Box>
                      </>
                    )}
                </>
              }
            />
            <DefinitionRow
              stacked
              label={t('auditDetail.field.occurredAt')}
              value={shown(formatTime(settled.occurred_at))}
            />
            <DefinitionRow
              stacked
              label={t('auditDetail.field.actor')}
              value={
                settled.actor === '' ? (
                  t('common.emptyValue')
                ) : (
                  <AuditActorIdentity
                    account={settled.actor}
                    actorKind={settled.actor_kind}
                  />
                )
              }
            />
          </Box>
        )}
        {backLink !== undefined && <Box sx={{ mt: 2 }}>{backLink}</Box>}
      </SectionCard>
    )
  }

  return (
    <Box>
      <AdminPageHeader
        title={
          pending || shownRecord === undefined || shownRecord.action === '' ? (
            t('auditDetail.title')
          ) : (
            <Box component="span" sx={{ overflowWrap: 'anywhere' }}>
              {shownActionTitle ?? shownRecord.action}
              {shownRecord.object !== '' && (
                <>
                  {' '}
                  <Box
                    component="span"
                    sx={{ fontWeight: 'fontWeightRegular', color: 'text.secondary' }}
                  >
                    <AuditObjectIdentity object={shownRecord.object} />
                  </Box>
                </>
              )}
            </Box>
          )
        }
        breadcrumbs={crumbs}
        actions={
          <RefreshButton
            label={t('common.refresh')}
            busy={record.isFetching}
            onClick={() => void record.refetch()}
          />
        }
        sx={{ mb: 2 }}
      />

      <DetailLayout
        sideFirst
        main={
          <AdminAsyncSection
            pending={pending}
            payload={rows}
            error={record.error}
            refreshing={record.isFetching}
            empty={false}
            headingLevel="h2"
            placeholderSurface="card"
            loading={
              <ListSkeleton
                label={t('auditDetail.loading')}
                rows={[
                  <Skeleton key="a" variant="text" width="58%" />,
                  <Skeleton key="b" variant="text" width="46%" />,
                  <Skeleton key="c" variant="text" width="40%" />,
                ]}
              />
            }
            errorState={{
              title: t('auditDetail.error.title'),
              description: t('auditDetail.error.description'),
              retryLabel: t('auditDetail.retry'),
              onRetry: () => void record.refetch(),
            }}
            notFoundState={{
              title: t('detail.notFound.title'),
              description: t('detail.notFound.description'),
              retryLabel: t('auditDetail.retry'),
              onRetry: () => void record.refetch(),
            }}
            notFoundStatuses={NOT_FOUND_STATUSES}
          >
            {main}
          </AdminAsyncSection>
        }
        side={side(pending ? undefined : shownRecord)}
      />
    </Box>
  )
}
