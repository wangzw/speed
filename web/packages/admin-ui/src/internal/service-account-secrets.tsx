/**
 * The service account detail's secrets section: the issuer-bearing table, the
 * issue form with its local-time expiry, the one-time value panel and the
 * step-up gate over issue and revoke.
 */

import { useEffect, useId, useRef, useState } from 'react'
import Box from '@mui/material/Box'
import Divider from '@mui/material/Divider'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { useStepUpGate } from '@speed/auth-core'
import { wallClockToInstant } from '@speed/i18n'
import {
  ActionButton,
  DataTable,
  ListSkeleton,
  OneTimeValuePanel,
  useFormatInstant,
  useResolvedTimeZone,
} from '@speed/ui-kit'
import type { DataTableColumn, WriteFeedback } from '@speed/ui-kit'
import { AdminAsyncSection } from './async-section.js'
import { identityLabel } from './account-identity.js'
import { PendingConfirmDialog, usePendingConfirm } from './confirm.js'
import { useAdminSession } from './session.js'
import { StatusTag } from './status-tag.js'
import { StepUpChallenge } from './step-up-challenge.js'
import { useAdminUiTranslation } from './translation.js'
import { WriteFeedbackRegion } from './write-feedback.js'
import { isRepresentableReading, toWallClock } from './datetime.js'
import {
  focusAfterRowRemoval,
  useRowRemovalFocus,
} from './focus-after-removal.js'
import type { ServiceAccountOperations } from './service-account-operations.js'
import type {
  AdminServiceSecret,
  AdminServiceSecretIssued,
} from '../operations.js'

/**
 * The one-time value the page holds outside every feedback scope until the
 * operator closes or discards it.
 */
export interface ServiceAccountSecretNotice {
  /** The service account the secret belongs to. */
  readonly accountId: string
  /** The service account's display name, used to name the panel's close control. */
  readonly accountName: string
  /** The secret's label; empty when issued without one. */
  readonly label: string
  /** The secret value shown once. */
  readonly secret: string
  /** When the secret was issued, as an RFC 3339 instant. */
  readonly createdAt: string
}

type ExpiryReading =
  | { readonly state: 'empty' }
  | { readonly state: 'valid'; readonly instant: string }
  | { readonly state: 'outOfRange' }
  | { readonly state: 'timeUnavailable' }

function expiryReadingOf(local: string, timeZone: string): ExpiryReading {
  const trimmed = local.trim()
  if (trimmed === '') {
    return { state: 'empty' }
  }
  const clock = toWallClock(trimmed)
  if (clock === undefined || !isRepresentableReading(clock)) {
    return { state: 'outOfRange' }
  }
  const resolved = wallClockToInstant(clock, timeZone, { overlap: 'earlier' })
  if (resolved === null) {
    return { state: 'timeUnavailable' }
  }
  return { state: 'valid', instant: resolved.toISOString() }
}

/** One instant line of a secret row: the whole text and the value inside it. */
type InstantLine = { readonly text: string; readonly value: string }

/** Renders the line so a narrow cell wraps before the value, never inside it. */
function InstantLineText({ line }: { readonly line: InstantLine }) {
  const at = line.text.lastIndexOf(line.value)
  return (
    <>
      {line.text.slice(0, at)}
      <Box component="span" sx={{ whiteSpace: 'nowrap' }}>
        {line.value}
      </Box>
      {line.text.slice(at + line.value.length)}
    </>
  )
}

function issuerLabel(
  row: AdminServiceSecret,
  emptyValue: string,
): string {
  const name =
    row.issued_by_name === undefined || row.issued_by_name === ''
      ? undefined
      : row.issued_by_name
  if (name === undefined) {
    return emptyValue
  }
  const username =
    row.issued_by_username === undefined || row.issued_by_username === ''
      ? undefined
      : row.issued_by_username
  return identityLabel(name, username) ?? name
}

function secretStatusLabel(
  status: string,
  t: (key: string) => string,
): string {
  switch (status) {
    case 'active':
      return t('serviceAccounts.secrets.status.active')
    case 'expired':
      return t('serviceAccounts.secrets.status.expired')
    case 'revoked':
      return t('serviceAccounts.secrets.status.revoked')
    default:
      return t('serviceAccounts.secrets.status.other')
  }
}

type PendingSecretWrite =
  | { readonly kind: 'issue' }
  | { readonly kind: 'revoke'; readonly secretId: string }
  | null

export type ServiceAccountSecretsSectionProps = {
  /** The mode adapter the page reads and writes service secrets through. */
  readonly operations: ServiceAccountOperations
  /** The service account whose secrets the section lists. */
  readonly accountId: string
  /** The service account's display name, used in notices and close labels. */
  readonly accountName: string
  /** The page-owned feedback scope this section reports its writes through. */
  readonly feedback: WriteFeedback
  /** The page-held one-time value notice, when one is open for this account. */
  readonly oneTimeSecret: ServiceAccountSecretNotice | null
  /** Hands a freshly issued secret to the page's one-time notice state. */
  readonly onIssued: (notice: ServiceAccountSecretNotice) => void
  /** Clears the page-held one-time value notice. */
  readonly onCloseOneTime: () => void
  /**
   * Whether the secrets read may run. The page turns it off while the account
   * is being deleted, and the section keeps its last settled rows for the
   * exit transition.
   */
  readonly readEnabled?: boolean
}

/** The service account detail's secrets list, issue form, revoke actions and one-time panel. */
export function ServiceAccountSecretsSection({
  operations,
  accountId,
  accountName,
  feedback,
  oneTimeSecret,
  onIssued,
  onCloseOneTime,
  readEnabled = true,
}: ServiceAccountSecretsSectionProps) {
  const { t, i18n } = useAdminUiTranslation()
  const formatTime = useFormatInstant()
  const displayTimeZone = useResolvedTimeZone()
  const expiryFieldId = useId()
  const expiryHelperId = `${expiryFieldId}-helper-text`
  const session = useAdminSession()
  const confirm = usePendingConfirm()
  const gate = useStepUpGate<() => void>(
    (retry) => retry(),
    (error) => session !== null && session.isStepUpShortfall(error),
  )
  const secrets = operations.useServiceSecrets(
    readEnabled ? accountId : undefined,
  )
  const lastSecrets = useRef<readonly AdminServiceSecret[] | undefined>(
    secrets.data,
  )
  useEffect(() => {
    if (secrets.data !== undefined) {
      lastSecrets.current = secrets.data
    }
  }, [secrets.data])
  const visibleSecrets = readEnabled ? secrets.data : lastSecrets.current
  const visibleError = readEnabled ? secrets.error : null
  const visiblePending =
    readEnabled && secrets.isPending && visibleSecrets === undefined
  const issueSecret = operations.useCreateServiceSecret()
  const revokeSecret = operations.useRevokeServiceSecret()

  const headingRef = useRef<HTMLHeadingElement | null>(null)
  const revokeFocus = useRowRemovalFocus()
  const revokeRemoval = useRef<{ secretId: string; index: number } | null>(
    null,
  )

  const [label, setLabel] = useState('')
  const [expiryText, setExpiryText] = useState('')
  const [pending, setPending] = useState<PendingSecretWrite>(null)
  const [lastAction, setLastAction] = useState<'issue' | 'revoke'>('issue')
  const expiry = expiryReadingOf(expiryText, displayTimeZone)
  const expiryInvalid =
    expiry.state === 'outOfRange' || expiry.state === 'timeUnavailable'
  const expiryErrorKey =
    expiry.state === 'outOfRange'
      ? 'serviceAccounts.secrets.expiryOutOfRange'
      : expiry.state === 'timeUnavailable'
        ? 'serviceAccounts.secrets.expiryTimeUnavailable'
        : null
  const issuing = pending?.kind === 'issue'

  useEffect(() => {
    const removed = revokeRemoval.current
    if (removed === null) {
      return
    }
    if (secrets.error !== null && secrets.error !== undefined) {
      revokeRemoval.current = null
      return
    }
    if (secrets.data === undefined) {
      return
    }
    const row = secrets.data.find((entry) => entry.id === removed.secretId)
    if (row !== undefined && row.status !== 'revoked') {
      return
    }
    revokeRemoval.current = null
    focusAfterRowRemoval(
      'data-service-account-secret-revoke',
      removed.secretId,
      removed.index,
      revokeFocus.takeHeldFocus(removed.secretId),
      () => headingRef.current?.focus(),
    )
  }, [secrets.data, secrets.error, revokeFocus.takeHeldFocus])

  function issueOne(): Promise<void> {
    return feedback.run(async () => {
      const reading = expiryReadingOf(expiryText, displayTimeZone)
      if (reading.state === 'outOfRange' || reading.state === 'timeUnavailable') {
        return null
      }
      setLastAction('issue')
      setPending({ kind: 'issue' })
      let issued: AdminServiceSecretIssued
      try {
        const trimmedLabel = label.trim()
        issued = await issueSecret.mutateAsync({
          id: accountId,
          ...(trimmedLabel === '' ? {} : { label: trimmedLabel }),
          ...(reading.state === 'valid'
            ? { expires_at: reading.instant }
            : {}),
        })
      } catch (error) {
        setPending(null)
        if (gate.intercept(error, () => void issueOne())) {
          return null
        }
        throw error
      }
      setPending(null)
      setLabel('')
      setExpiryText('')
      onIssued({
        accountId,
        accountName,
        label: issued.label,
        secret: issued.secret,
        createdAt: issued.created_at,
      })
      issueSecret.reset()
      return issued.label === ''
        ? t('serviceAccounts.secrets.issuedUnnamed', { account: accountName })
        : t('serviceAccounts.secrets.issued', {
            account: accountName,
            label: issued.label,
          })
    })
  }

  function revokeOne(row: AdminServiceSecret): Promise<void> {
    setLastAction('revoke')
    revokeRemoval.current = {
      secretId: row.id,
      index: secrets.data?.findIndex((entry) => entry.id === row.id) ?? -1,
    }
    return feedback.run(async () => {
      setPending({ kind: 'revoke', secretId: row.id })
      try {
        await revokeSecret.mutateAsync({ id: accountId, secret: row.id })
      } catch (error) {
        setPending(null)
        if (gate.intercept(error, () => void revokeOne(row))) {
          revokeRemoval.current = null
          return null
        }
        revokeRemoval.current = null
        throw error
      }
      setPending(null)
      if (row.label === '') {
        return t('serviceAccounts.secrets.revokedUnnamed', {
          created: formatTime(row.created_at),
        })
      }
      return t('serviceAccounts.secrets.revoked', { label: row.label })
    })
  }

  const instantLines = (row: AdminServiceSecret): readonly InstantLine[] =>
    (
      [
        ['created', formatTime(row.created_at)],
        [
          'expires',
          row.expires_at === null
            ? t('serviceAccounts.secrets.neverExpires')
            : formatTime(row.expires_at),
        ],
        [
          'lastUsed',
          row.last_used_at === null
            ? t('serviceAccounts.secrets.neverUsed')
            : formatTime(row.last_used_at),
        ],
      ] as const
    ).map(([column, value]) => ({
      value,
      text: t('serviceAccounts.secrets.instant', {
        name: t(`serviceAccounts.secrets.column.${column}`),
        value,
      }),
    }))

  // The detail panel is at most 52rem wide, so its content never reaches the
  // container width a low-priority column needs; the three instants are listed
  // under the label instead of in columns of their own.
  const columns: DataTableColumn<AdminServiceSecret>[] = [
    {
      id: 'label',
      header: t('serviceAccounts.secrets.column.label'),
      cellWrap: 'nowrap',
      cell: (row) => {
        const terminal = row.status === 'revoked' || row.status === 'expired'
        return (
          <>
            <Typography
              component="div"
              variant="body2"
              sx={{ color: terminal ? 'text.secondary' : 'text.primary' }}
            >
              {row.label === '' ? t('common.emptyValue') : row.label}
            </Typography>
            {instantLines(row).map((line) => (
              <Typography
                key={line.text}
                component="div"
                variant="caption"
                sx={{ whiteSpace: 'normal', color: 'text.secondary' }}
              >
                <InstantLineText line={line} />
              </Typography>
            ))}
          </>
        )
      },
    },
    {
      id: 'issuer',
      header: t('serviceAccounts.secrets.column.issuer'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (row) => (
        <Typography
          component="span"
          variant="body2"
          sx={{
            color:
              row.status === 'revoked' || row.status === 'expired'
                ? 'text.secondary'
                : 'text.primary',
          }}
        >
          {issuerLabel(row, t('common.emptyValue'))}
        </Typography>
      ),
    },
    {
      id: 'status',
      header: t('serviceAccounts.secrets.column.status'),
      cellWrap: 'nowrap',
      cell: (row) => (
        <StatusTag
          label={secretStatusLabel(row.status, t)}
          tone={row.status === 'active' ? 'success' : 'default'}
        />
      ),
    },
    {
      id: 'actions',
      align: 'right',
      header: t('serviceAccounts.secrets.column.actions'),
      cellWrap: 'nowrap',
      cell: (row) => {
        if (row.status === 'revoked') {
          return null
        }
        const revokeBusy =
          pending?.kind === 'revoke' && pending.secretId === row.id
        const created = formatTime(row.created_at)
        const revokeAria =
          row.label === ''
            ? t('serviceAccounts.secrets.revokeAriaUnnamed', { created })
            : t('serviceAccounts.secrets.revokeAria', { label: row.label })
        const revokeMessage =
          row.label === ''
            ? t('serviceAccounts.secrets.revokeMessageUnnamed', { created })
            : t('serviceAccounts.secrets.revokeMessage', {
                label: row.label,
              })
        return (
          <ActionButton
            ref={revokeFocus.controlRef(row.id)}
            type="button"
            size="small"
            tone="danger"
            aria-label={revokeAria}
            busy={revokeBusy}
            unavailable={pending !== null && !revokeBusy}
            data-service-account-secret-revoke={row.id}
            onClick={() =>
              confirm.ask({
                title: t('serviceAccounts.secrets.revokeTitle'),
                message: revokeMessage,
                confirmLabel: t('serviceAccounts.secrets.revokeConfirm'),
                run: () => void revokeOne(row),
              })
            }
          >
            {t('serviceAccounts.secrets.revoke')}
          </ActionButton>
        )
      },
    },
  ]

  return (
    <>
      <Divider sx={{ my: 2 }} />
      <Typography
        ref={headingRef}
        component="h3"
        variant="subtitle1"
        tabIndex={-1}
        sx={(theme) => ({
          mb: 1,
          fontWeight: theme.typography.fontWeightBold,
        })}
      >
        {t('serviceAccounts.secrets.title')}
      </Typography>
      <Box
        sx={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'flex-start',
          columnGap: 2,
          rowGap: 1,
          mb: 2,
        }}
      >
        <TextField
          size="small"
          value={label}
          onChange={(event) => setLabel(event.target.value)}
          label={t('serviceAccounts.secrets.labelLabel')}
          slotProps={{
            input: { readOnly: feedback.pending },
            inputLabel: { shrink: true },
          }}
        />
        <TextField
          id={expiryFieldId}
          size="small"
          type="datetime-local"
          value={expiryText}
          onChange={(event) => setExpiryText(event.target.value)}
          label={t('serviceAccounts.secrets.expiryLabel')}
          error={expiryInvalid}
          helperText={
            expiryErrorKey === null
              ? t('serviceAccounts.secrets.expiryHelper')
              : t(expiryErrorKey)
          }
          slotProps={{
            input: { readOnly: feedback.pending },
            inputLabel: { shrink: true },
            htmlInput: { lang: i18n.language },
          }}
        />
        <ActionButton
          type="button"
          emphasis="primary"
          busy={issuing}
          unavailable={
            expiryInvalid || (pending !== null && !issuing)
          }
          {...(expiryInvalid
            ? { unavailableDescribedBy: expiryHelperId }
            : {})}
          onClick={() => void issueOne()}
        >
          {t('serviceAccounts.secrets.issue')}
        </ActionButton>
      </Box>

      {lastAction === 'issue' && (
        <WriteFeedbackRegion
          outcome={feedback.outcome}
          sx={{ mb: 1 }}
          codeTexts={{
            'authn.impersonation_restricted': t(
              'serviceAccounts.secrets.impersonationRestrictedIssue',
            ),
          }}
        />
      )}

      {oneTimeSecret !== null && oneTimeSecret.accountId === accountId && (
        <Box sx={{ mb: 2 }}>
          <OneTimeValuePanel
            title={t('serviceAccounts.secrets.oneTimeTitle')}
            message={
              oneTimeSecret.label === ''
                ? t('serviceAccounts.secrets.handedOverUnnamed')
                : t('serviceAccounts.secrets.handedOver', {
                    label: oneTimeSecret.label,
                  })
            }
            value={oneTimeSecret.secret}
            copyLabel={t('serviceAccounts.secrets.copy')}
            closeLabel={t('serviceAccounts.secrets.close')}
            closeAriaLabel={
              oneTimeSecret.label === ''
                ? t('serviceAccounts.secrets.closeAriaUnnamed', {
                    account: oneTimeSecret.accountName,
                    created: formatTime(oneTimeSecret.createdAt),
                  })
                : t('serviceAccounts.secrets.closeAria', {
                    account: oneTimeSecret.accountName,
                    label: oneTimeSecret.label,
                  })
            }
            onClose={onCloseOneTime}
          />
        </Box>
      )}

      <AdminAsyncSection
        pending={visiblePending}
        payload={visibleSecrets}
        error={visibleError}
        refreshing={readEnabled && secrets.isFetching}
        empty={false}
        headingLevel="h3"
        loading={
          <ListSkeleton
            label={t('serviceAccounts.secrets.loading')}
            rows={[<Skeleton key="a" variant="text" width="48%" />]}
          />
        }
        errorState={{
          title: t('serviceAccounts.secrets.error.title'),
          description: t('serviceAccounts.secrets.error.description'),
          retryLabel: t('serviceAccounts.secrets.retry'),
          onRetry: () => void secrets.refetch(),
        }}
      >
        {(settled) =>
          settled.length === 0 ? (
            <Typography
              variant="body2"
              sx={{ color: 'text.secondary' }}
            >
              {t('serviceAccounts.secrets.none')}
            </Typography>
          ) : (
            <DataTable
              rows={settled}
              columns={columns}
              rowKey={(row) => row.id}
              pinLastColumn
            />
          )
        }
      </AdminAsyncSection>

      {lastAction === 'revoke' && (
        <WriteFeedbackRegion
          outcome={feedback.outcome}
          sx={{ mb: 1 }}
          codeTexts={{
            'authn.impersonation_restricted': t(
              'serviceAccounts.secrets.impersonationRestrictedRevoke',
            ),
          }}
        />
      )}

      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />

      {session !== null && (
        <StepUpChallenge
          open={gate.open}
          reason={gate.reason}
          session={session}
          onSuccess={gate.succeed}
          onCancel={gate.cancel}
        />
      )}
    </>
  )
}
