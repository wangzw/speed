/**
 * OrganizationMembersPage renders an organization's members and invitations:
 * a searchable, cursor-paged member table with a per-row management panel,
 * and an invitation issue form plus a status-filtered list.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import Box from '@mui/material/Box'
import Chip from '@mui/material/Chip'
import Typography from '@mui/material/Typography'
import { useAuthState, usePermission } from '@speed/auth-core'
import {
  ConfirmDialog,
  CopyButton,
  errorCodeOf,
  LONG_TEXT_COLUMN_MAX_WIDTH,
  SectionCard,
  useFormatInstant,
  useWriteFeedback,
} from '@speed/ui-kit'
import type {
  ActionButtonUnavailableExplanation,
  DataTableColumn,
} from '@speed/ui-kit'
import { AdminPageHeader } from './internal/page-header.js'
import { useOrganizationAdminProtectedRoles } from './OrganizationAdminProvider.js'
import { InvitationsIcon } from './internal/icons.js'
import { PendingConfirmDialog, usePendingConfirm } from './internal/confirm.js'
import { INVITATION_IDENTITY_MAX_WIDTH } from './internal/invitation-columns.js'
import { useAdminInvitationLink } from './internal/invitation-link.js'
import type { InvitationLinkPanelProps } from './internal/invitation-link-panel.js'
import {
  IssueInvitationSection,
  InvitationRecordsSection,
  ISSUE_ROLE_BLOCKED_ID,
  ISSUE_ROLE_CHECKING_ID,
  ISSUE_ROLE_FAILED_ID,
  ISSUE_ROLE_UNCONFIRMED_ID,
} from './internal/invitation-sections.js'
import {
  remainingText,
  statusLabel,
  statusTone,
  terminalNote,
  type InvitationStatusFilter,
} from './internal/invitation-status.js'
import {
  MemberSection,
  roleTierOf,
  type MemberInvitationSource,
} from './internal/member-section.js'
import { StatusTag } from './internal/status-tag.js'
import { useRoleEscalationCheck } from './internal/role-escalation.js'
import { RowActionMenu } from './internal/row-action-menu.js'
import { useSectionHeadingFocus } from './internal/section-heading-focus.js'
import { useAdminUiErrorText } from './internal/error-text.js'
import { useAdminSession } from './internal/session.js'
import { useAdminUiTranslation } from './internal/translation.js'
import { failureTextOf } from './internal/write-feedback.js'
import { useOrganizationAdminOperations } from './organization-operations.js'
import { INVITATION_TERMINAL_CODE } from './operations.js'
import type {
  AdminInvitation,
  AdminIssuedInvitation,
} from './operations.js'

const INVITATION_PAGE_SIZE = 50

const DEFAULT_EXPIRY_DAYS = 7

const ADDRESS_CONFLICT_CODES = new Set<string>([
  'authn.invitation_pending',
  'authn.invitation_member',
  'authn.invitation_target_invalid',
])

const PROBE_PARAMS = { limit: 1 } as const

interface IssuedNotice {
  readonly answer: AdminIssuedInvitation
  readonly tenant: string
}

// A cursor stack tagged with its tenant; a frame for another tenant derives as
// the first page, so a switch carries no cursor from the tenant left behind.
interface CursorFrame {
  readonly tenant: string
  readonly cursors: readonly string[]
  readonly page: number
}

function firstCursorPage(tenant: string): CursorFrame {
  return { tenant, cursors: [''], page: 0 }
}

export interface OrganizationMembersPageProps {
  /** The current tenant every read and write names. */
  readonly tenant: string
}

function expiryInstant(days: number): string {
  return new Date(Date.now() + days * 24 * 60 * 60 * 1000).toISOString()
}

// Resolves a host-relative link against the current origin; an unresolvable value
// is shown as it came.
function acceptanceUrl(link: string): string {
  try {
    return new URL(link, window.location.origin).toString()
  } catch {
    return link
  }
}

export function OrganizationMembersPage({
  tenant,
}: OrganizationMembersPageProps) {
  const { t } = useAdminUiTranslation()
  const operations = useOrganizationAdminOperations()
  const formatTime = useFormatInstant()
  const invitationLink = useAdminInvitationLink()
  const resolveErrorText = useAdminUiErrorText()
  const session = useAdminSession()
  const auth = useAuthState()
  const canReadRoles = usePermission('tenant', 'authz.tenant.role.read')
  const protectedRoles = useOrganizationAdminProtectedRoles()
  const callerPermissions =
    auth.state === 'authenticated' ? auth.permissionSets.tenant : null
  // The MFA refusal cannot be cleared locally: ending the session returns the
  // host's session gate to its sign-in surface.
  const relogin = useCallback(() => {
    void session?.logout({ signInAgain: true }).catch(() => undefined)
  }, [session])
  const tenantRoles = operations.useTenantRoles(tenant)
  const roleOptions = tenantRoles.data ?? []
  const issueEmailInputRef = useRef<HTMLInputElement | null>(null)

  const [email, setEmail] = useState('')
  const [issueEmailError, setIssueEmailError] = useState<string | null>(null)
  const [expiryDays, setExpiryDays] = useState<number>(DEFAULT_EXPIRY_DAYS)
  // The choice is tagged with its tenant, so no role name reaches a tenant whose
  // roles read has not answered.
  const [issueRoleState, setIssueRoleState] = useState({
    tenant,
    role: '',
  })
  const issueRole = issueRoleState.tenant === tenant ? issueRoleState.role : ''
  const setIssueRole = (role: string) => setIssueRoleState({ tenant, role })
  const {
    canManageRoles,
    roleSelected: issueRoleSelected,
    grants: issueGrants,
    grantsPending: issueGrantsPending,
    grantsFailed: issueGrantsFailed,
    grantPermissionUnconfirmed: issueGrantUnconfirmed,
    escalationBlocked: issueEscalationBlocked,
  } = useRoleEscalationCheck(tenant, issueRole)
  // Without the role-management permission the control is absent, so a previously
  // chosen role must not be sent when the permission returns.
  useEffect(() => {
    if (!canManageRoles) {
      setIssueRoleState((previous) =>
        previous.role === '' ? previous : { ...previous, role: '' },
      )
    }
  }, [canManageRoles])
  const [statusFilter, setStatusFilter] =
    useState<InvitationStatusFilter>('pending')
  // A revoke moves focus to the invitations heading, which stays while the row
  // may leave the filtered list.
  const {
    sectionRef: invitationSectionRef,
    focusHeading: focusInvitationHeading,
  } = useSectionHeadingFocus()
  const [invitationCursorState, setInvitationCursorState] =
    useState<CursorFrame>(() => firstCursorPage(tenant))
  const invitationCursorFrame =
    invitationCursorState.tenant === tenant
      ? invitationCursorState
      : firstCursorPage(tenant)
  const invitationPage = invitationCursorFrame.page
  const invitationCursor =
    invitationCursorFrame.cursors[invitationPage] ?? ''

  const invitationParams = useMemo(
    () => ({
      limit: INVITATION_PAGE_SIZE,
      ...(statusFilter === 'all' ? {} : { status: statusFilter }),
      ...(invitationCursor === '' ? {} : { after: invitationCursor }),
    }),
    [statusFilter, invitationCursor],
  )
  const invitations = operations.useInvitations(tenant, invitationParams)
  const invitationRows = invitations.data?.invitations
  const invitationNextCursor = invitations.data?.next_cursor ?? ''
  const recordsSettledEmpty =
    invitationRows !== undefined && invitationRows.length === 0
  const probeNeeded =
    recordsSettledEmpty && statusFilter !== 'all' && invitationPage === 0
  const probe = operations.useInvitations(
    probeNeeded ? tenant : '',
    PROBE_PARAMS,
  )
  const probePending = probeNeeded && probe.isPending
  const probeFoundNone =
    probeNeeded &&
    probe.data !== undefined &&
    probe.data.invitations.length === 0
  const noInvitations = statusFilter === 'all' || probeFoundNone
  const recordsPending =
    (invitations.isPending && invitationRows === undefined) || probePending

  useEffect(() => {
    setInvitationCursorState(firstCursorPage(tenant))
  }, [tenant])

  const [issued, setIssued] = useState<IssuedNotice | null>(null)
  const [pendingInvitationWrite, setPendingInvitationWrite] = useState<
    | { readonly kind: 'issue' }
    | { readonly kind: 'resend'; readonly id: string }
    | { readonly kind: 'revoke'; readonly id: string }
    | null
  >(null)
  const [closeIssuedOpen, setCloseIssuedOpen] = useState(false)

  const issueInvitation = operations.useIssueInvitation()
  const revokeInvitation = operations.useRevokeInvitation()
  const resendInvitation = operations.useResendInvitation()

  const issueFeedback = useWriteFeedback()
  const recordsFeedback = useWriteFeedback()
  const [failedInvitation, setFailedInvitation] = useState<string | null>(null)
  const invitationFailureText = failureTextOf(
    recordsFeedback.outcome,
    resolveErrorText,
  )
  const invitationWritesPending =
    issueFeedback.pending || recordsFeedback.pending
  // Each role state has its own paragraph the control points at; an empty
  // address has none, so the control carries that reason.
  const issueExplanation: ActionButtonUnavailableExplanation | undefined =
    email.trim() === ''
      ? { unavailableReason: t('invitations.issue.emailRequired') }
      : issueGrantsPending
        ? { unavailableDescribedBy: ISSUE_ROLE_CHECKING_ID }
        : issueGrantsFailed
          ? { unavailableDescribedBy: ISSUE_ROLE_FAILED_ID }
          : issueGrantUnconfirmed
            ? { unavailableDescribedBy: ISSUE_ROLE_UNCONFIRMED_ID }
            : issueEscalationBlocked
              ? { unavailableDescribedBy: ISSUE_ROLE_BLOCKED_ID }
              : undefined
  const confirm = usePendingConfirm()

  const resetPageFeedback = useCallback(() => {
    issueFeedback.reset()
    recordsFeedback.reset()
    setFailedInvitation(null)
    setIssueEmailError(null)
  }, [issueFeedback.reset, recordsFeedback.reset])

  useEffect(() => {
    resetPageFeedback()
  }, [tenant, resetPageFeedback])

  const issuedToken = issued?.answer.token
  const issuedHasValue = issuedToken !== undefined
  const issuedValue =
    issuedToken === undefined
      ? ''
      : invitationLink === undefined
        ? issuedToken
        : acceptanceUrl(invitationLink(issuedToken))
  const issuedHasBuilder = invitationLink !== undefined
  const issuedPanel: InvitationLinkPanelProps | null =
    issued === null
      ? null
      : {
          email: issued.answer.invitation.email,
          tenant: issued.tenant,
          valueKind: issuedHasBuilder ? 'link' : 'token',
          ...(issued.answer.token === undefined
            ? {}
            : { value: issuedValue }),
          expiresAt: issued.answer.invitation.expires_at,
          delivery: issued.answer.email_delivery,
          onClose: () => {
            if (issuedHasValue) {
              setCloseIssuedOpen(true)
            } else {
              setIssued(null)
            }
          },
        }

  const changeIssueEmail = (value: string) => {
    setEmail(value)
    if (issueEmailError !== null) {
      setIssueEmailError(null)
    }
  }

  const issue = () => {
    const address = email.trim()
    if (address === '') {
      return
    }
    setFailedInvitation(null)
    setIssueEmailError(null)
    setPendingInvitationWrite({ kind: 'issue' })
    void issueFeedback
      .run(async () => {
        try {
          const answer = await issueInvitation.mutateAsync({
            tenant,
            email: address,
            expiresAt: expiryInstant(expiryDays),
            ...(canManageRoles && issueRole !== '' ? { role: issueRole } : {}),
          })
          setEmail('')
          setIssueRole('')
          setIssued({ answer, tenant })
          return t('invitations.issued.confirm', {
            email: answer.invitation.email,
          })
        } catch (error) {
          const code = errorCodeOf(error)
          if (ADDRESS_CONFLICT_CODES.has(code)) {
            setIssueEmailError(resolveErrorText(code))
            issueEmailInputRef.current?.focus()
            return null
          }
          throw error
        }
      })
      .finally(() => setPendingInvitationWrite(null))
  }

  const requestResend = (invitation: AdminInvitation) => {
    confirm.ask({
      title: t('invitations.resendTitle'),
      message: t('invitations.resendMessage', {
        email: invitation.email,
        time: formatTime(invitation.expires_at),
      }),
      confirmLabel: t('common.confirm'),
      run: () => {
        setFailedInvitation(null)
        setPendingInvitationWrite({ kind: 'resend', id: invitation.id })
        void recordsFeedback
          .run(async () => {
            try {
              // Resend replaces the token; it neither extends the deadline nor
              // creates another row.
              const answer = await resendInvitation.mutateAsync({
                tenant,
                id: invitation.id,
              })
              setIssued({ answer, tenant })
              return t('invitations.resent', {
                email: answer.invitation.email,
              })
            } catch (error) {
              setFailedInvitation(invitation.id)
              throw error
            }
          })
          .finally(() => setPendingInvitationWrite(null))
      },
    })
  }

  const requestRevoke = (invitation: AdminInvitation) => {
    confirm.ask({
      title: t('invitations.revokeTitle'),
      message: t('invitations.revokeMessage', { email: invitation.email }),
      confirmLabel: t('common.confirm'),
      run: () => {
        setFailedInvitation(null)
        setPendingInvitationWrite({ kind: 'revoke', id: invitation.id })
        void recordsFeedback
          .run(async () => {
            try {
              await revokeInvitation.mutateAsync({
                tenant,
                id: invitation.id,
              })
              focusInvitationHeading()
              return t('invitations.revoked', { email: invitation.email })
            } catch (error) {
              setFailedInvitation(invitation.id)
              // A terminal refusal also drops the row from a filtered list, so
              // focus follows the heading; an "all" filter keeps the row.
              if (
                statusFilter !== 'all' &&
                errorCodeOf(error) === INVITATION_TERMINAL_CODE
              ) {
                focusInvitationHeading()
              }
              throw error
            }
          })
          .finally(() => setPendingInvitationWrite(null))
      },
    })
  }

  const nextInvitationPage = () => {
    if (
      invitationNextCursor === '' ||
      invitationWritesPending ||
      invitations.isFetching
    ) {
      return
    }
    const next = invitationNextCursor
    setInvitationCursorState((previous) => {
      const current =
        previous.tenant === tenant ? previous : firstCursorPage(tenant)
      const grown = [...current.cursors]
      grown[current.page + 1] = next
      return { tenant, cursors: grown, page: current.page + 1 }
    })
  }
  const previousInvitationPage = () => {
    if (
      invitationPage === 0 ||
      invitationWritesPending ||
      invitations.isFetching
    ) {
      return
    }
    setInvitationCursorState((previous) => {
      const current =
        previous.tenant === tenant ? previous : firstCursorPage(tenant)
      return current.page === 0
        ? current
        : { ...current, page: current.page - 1 }
    })
  }

  const changeInvitationStatusFilter = (next: InvitationStatusFilter) => {
    setStatusFilter(next)
    setInvitationCursorState(firstCursorPage(tenant))
    recordsFeedback.reset()
    setFailedInvitation(null)
  }

  const invitationColumns: DataTableColumn<AdminInvitation>[] = [
    {
      id: 'email',
      header: t('invitations.column.email'),
      cellWrap: 'nowrap',
      cellFullValue: (invitation) => invitation.email,
      contentMaxWidth: INVITATION_IDENTITY_MAX_WIDTH.email,
      cell: (invitation) => (
        <Typography variant="body2" noWrap>
          {invitation.email}
        </Typography>
      ),
    },
    {
      id: 'status',
      header: t('invitations.column.status'),
      priority: 'high',
      cellWrap: 'wrap',
      cell: (invitation) => {
        const state = invitation.state
        return (
          <StatusTag
            label={statusLabel(state, t)}
            tone={statusTone(state)}
            note={terminalNote(invitation, state, t, formatTime)}
          />
        )
      },
    },
    {
      id: 'role',
      header: t('invitations.column.role'),
      priority: 'medium',
      cellWrap: 'nowrap',
      contentMaxWidth: LONG_TEXT_COLUMN_MAX_WIDTH,
      cell: (invitation) =>
        invitation.role === undefined || invitation.role === '' ? (
          <Typography variant="body2" color="text.secondary">
            {t('common.emptyValue')}
          </Typography>
        ) : (
          <Chip size="small" variant="outlined" label={invitation.role} />
        ),
    },
    {
      id: 'invitedBy',
      header: t('invitations.column.invitedBy'),
      priority: 'high',
      // Only the display name shows; the username is the truncated name's hover
      // title. Missing inviter keys show the empty-value placeholder.
      cellWrap: 'nowrap',
      contentMaxWidth: INVITATION_IDENTITY_MAX_WIDTH.invitedBy,
      cell: (invitation) => {
        const name = invitation.invited_by_name
        if (name === undefined || name === '') {
          return (
            <Typography variant="body2" color="text.secondary">
              {t('common.emptyValue')}
            </Typography>
          )
        }
        const full =
          invitation.invited_by_username === undefined ||
          invitation.invited_by_username === ''
            ? name
            : `${name} (${invitation.invited_by_username})`
        return (
          <Typography variant="body2" noWrap title={full}>
            {name}
          </Typography>
        )
      },
    },
    {
      id: 'expires',
      header: t('invitations.column.expires'),
      priority: 'high',
      cellWrap: 'wrap',
      cell: (invitation) => {
        if (invitation.state !== 'pending') {
          return (
            <Typography variant="body2" color="text.secondary">
              {t('common.emptyValue')}
            </Typography>
          )
        }
        const remaining = remainingText(invitation.expires_at, t)
        return (
          <Box sx={{ display: 'flex', flexDirection: 'column' }}>
            <span>{formatTime(invitation.expires_at)}</span>
            {remaining !== undefined && (
              <Typography variant="caption" color="text.secondary">
                {remaining}
              </Typography>
            )}
          </Box>
        )
      },
    },
    {
      id: 'created',
      header: t('invitations.column.created'),
      // `created_at` does not move on a resend; the count and latest send sit beneath.
      priority: 'high',
      cellWrap: 'wrap',
      cell: (invitation) => (
        <Box>
          {formatTime(invitation.created_at)}
          {invitation.send_count > 1 && (
            <Typography
              variant="caption"
              color="text.secondary"
              sx={{ display: 'block', mt: 0.5 }}
            >
              {invitation.send_count - 1 === 1
                ? t('invitations.created.resentOnce', {
                    time: formatTime(invitation.last_sent_at),
                  })
                : t('invitations.created.resent', {
                    count: String(invitation.send_count - 1),
                    time: formatTime(invitation.last_sent_at),
                  })}
            </Typography>
          )}
        </Box>
      ),
    },
    {
      id: 'actions',
      align: 'right',
      header: t('invitations.column.actions'),
      cellWrap: 'nowrap',
      cell: (invitation) => {
        // A terminal invitation's link no longer works, and the server refuses
        // both writes with 409.
        if (invitation.state !== 'pending') {
          return null
        }
        const failed = failedInvitation === invitation.id
        const errorId = `invitation-error-${encodeURIComponent(invitation.id)}`
        const pending = invitationWritesPending
        const current =
          issued !== null && issued.answer.invitation.id === invitation.id
        return (
          <Box>
            <Box
              sx={{
                display: 'flex',
                flexWrap: 'wrap',
                alignItems: 'center',
                columnGap: 1,
                rowGap: 0.5,
              }}
            >
              <RowActionMenu
                label={t('invitations.actionsAria', {
                  email: invitation.email,
                })}
                invalid={failed}
                describedBy={failed ? errorId : undefined}
                actions={[
                  {
                    key: 'resend',
                    label: t('invitations.resend'),
                    onSelect: () => requestResend(invitation),
                    disabled: pending,
                  },
                  {
                    key: 'revoke',
                    label: t('invitations.revoke'),
                    onSelect: () => requestRevoke(invitation),
                    disabled: pending,
                  },
                ]}
              />
              {current && (
                <CopyButton
                  value={issuedValue}
                  label={t('invitations.copyLink')}
                  visibleLabel={t('invitations.copyLink')}
                  copiedLabel={t('invitations.issued.copied')}
                />
              )}
            </Box>
            {failed && invitationFailureText !== null && (
              <Typography
                id={errorId}
                variant="caption"
                color="error"
                sx={{ display: 'block', mt: 0.5 }}
              >
                {invitationFailureText}
              </Typography>
            )}
          </Box>
        )
      },
    },
  ]

  const memberSource: MemberInvitationSource = {
    operations,
    tenant,
    capabilities: {
      // The route requires authn.membership.manage, so the page offers the
      // membership writes without checking the permission set again.
      canManageMembers: true,
      roleTier: roleTierOf(canReadRoles, canManageRoles),
      escalationPreCheck: true,
      canSetSsoExempt: false,
    },
    protectedRoles,
    callerPermissions,
    showSourceColumn: true,
  }

  return (
    <Box>
      <AdminPageHeader
        title={t('invitations.title')}
        breadcrumbs={[
          { label: t('shell.title') },
          { label: t('invitations.title') },
        ]}
        sx={{ mb: 2 }}
      />

      <MemberSection
        source={memberSource}
        ssoRelogin={session === null ? undefined : relogin}
        mfaRelogin={session === null ? undefined : relogin}
      />

      <SectionCard
        ref={invitationSectionRef}
        title={t('invitations.section.title')}
        icon={<InvitationsIcon size={24} />}
        contentAligned={false}
        sx={{ mb: 3 }}
      >
        <IssueInvitationSection
          email={email}
          emailError={issueEmailError}
          emailInputRef={issueEmailInputRef}
          onEmailChange={changeIssueEmail}
          expiryDays={expiryDays}
          onExpiryDaysChange={setExpiryDays}
          canManageRoles={canManageRoles}
          roleOptions={roleOptions}
          issueRole={issueRole}
          onIssueRoleChange={setIssueRole}
          issueExplanation={issueExplanation}
          issueBusy={pendingInvitationWrite?.kind === 'issue'}
          issueOtherWritePending={
            pendingInvitationWrite !== null &&
            pendingInvitationWrite.kind !== 'issue'
          }
          roleCheck={{
            selected: issueRoleSelected,
            pending: issueGrantsPending,
            failed: issueGrantsFailed,
            unconfirmed: issueGrantUnconfirmed,
            blocked: issueEscalationBlocked,
            retry: () => void issueGrants.refetch(),
          }}
          onSubmit={issue}
          outcome={issueFeedback.outcome}
          issued={issuedPanel}
          ssoRelogin={session === null ? undefined : relogin}
          mfaRelogin={session === null ? undefined : relogin}
        />
        <InvitationRecordsSection
          statusFilter={statusFilter}
          onStatusFilterChange={changeInvitationStatusFilter}
          pending={recordsPending}
          payload={invitationRows}
          error={invitations.error}
          refreshing={invitations.isFetching}
          noInvitations={noInvitations}
          onRetry={() => void invitations.refetch()}
          columns={invitationColumns}
          pagerKey={JSON.stringify([tenant, statusFilter])}
          pager={{
            page: invitationPage,
            hasNext: invitationNextCursor !== '',
            busy: invitationWritesPending,
            reading: invitations.isFetching,
            onPrevious: previousInvitationPage,
            onNext: nextInvitationPage,
          }}
          outcome={recordsFeedback.outcome}
          ssoRelogin={session === null ? undefined : relogin}
          mfaRelogin={session === null ? undefined : relogin}
        />
      </SectionCard>

      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />

      {/* Closing a panel that holds a link is the only moment the sole copy is
          dropped, so it confirms; a delivered notice closes directly. */}
      <ConfirmDialog
        open={closeIssuedOpen}
        title={t('invitations.issued.closeTitle')}
        message={t('invitations.issued.closeMessage')}
        confirmLabel={t('invitations.issued.close')}
        cancelLabel={t('invitations.issued.keepOpen')}
        onConfirm={() => {
          setIssued(null)
          setCloseIssuedOpen(false)
        }}
        onCancel={() => setCloseIssuedOpen(false)}
      />
    </Box>
  )
}
