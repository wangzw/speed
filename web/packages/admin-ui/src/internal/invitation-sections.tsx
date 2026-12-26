/**
 * The invitation card's two prop-fed sections: issuing an invitation with its
 * own feedback scope, and the status-filtered invitation record with its own.
 */

import type { RefObject } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Chip from '@mui/material/Chip'
import MenuItem from '@mui/material/MenuItem'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import {
  ActionButton,
  CopyButton,
  DataTable,
  ListSkeleton,
  LONG_TEXT_COLUMN_MAX_WIDTH,
  useFormatInstant,
  useInertSelectMenu,
} from '@speed/ui-kit'
import type {
  ActionButtonUnavailableExplanation,
  DataTableColumn,
  WriteOutcome,
} from '@speed/ui-kit'
import type { AdminTenantRole } from '../organization-operations.js'
import type { AdminInvitation } from '../operations.js'
import { AdminAsyncSection } from './async-section.js'
import { CursorPager } from './cursor-pager.js'
import { INVITATION_IDENTITY_MAX_WIDTH } from './invitation-columns.js'
import {
  InvitationLinkPanel,
  type InvitationLinkPanelProps,
} from './invitation-link-panel.js'
import {
  INVITATION_STATUS_FILTERS,
  remainingText,
  statusLabel,
  statusTone,
  terminalNote,
  type InvitationStatusFilter,
} from './invitation-status.js'
import { COMPACT_TABLE_SX } from './compact-table.js'
import { RowActionMenu } from './row-action-menu.js'
import { StatusTag } from './status-tag.js'
import { useAdminUiTranslation } from './translation.js'
import { useFailureScroll, WriteFeedbackRegion } from './write-feedback.js'

const EXPIRY_CHOICES = [1, 7, 30] as const

/** Element id of the role-check note shown while a role's grants are read. */
export const ISSUE_ROLE_CHECKING_ID = 'invitation-issue-role-checking'
/** Element id of the role-check note shown when the grants read fails. */
export const ISSUE_ROLE_FAILED_ID = 'invitation-issue-role-failed'
/** Element id of the role-check note shown when the caller's permissions are unconfirmed. */
export const ISSUE_ROLE_UNCONFIRMED_ID = 'invitation-issue-role-unconfirmed'
/** Element id of the role-check note shown when the selected role is blocked. */
export const ISSUE_ROLE_BLOCKED_ID = 'invitation-issue-role-blocked'

/** The role-check status and retry action the issue form renders for its selected role. */
export interface IssueRoleCheckState {
  readonly selected: boolean
  readonly pending: boolean
  readonly failed: boolean
  readonly unconfirmed: boolean
  readonly blocked: boolean
  readonly retry: () => void
}

/** The props of the invitation issue section, supplied by the hosting page. */
export interface IssueInvitationSectionProps {
  readonly email: string
  readonly emailError: string | null
  readonly emailInputRef: RefObject<HTMLInputElement | null>
  readonly onEmailChange: (value: string) => void
  readonly expiryDays: number
  readonly onExpiryDaysChange: (days: number) => void
  readonly canManageRoles: boolean
  readonly roleOptions: readonly AdminTenantRole[]
  readonly issueRole: string
  readonly onIssueRoleChange: (role: string) => void
  readonly issueExplanation: ActionButtonUnavailableExplanation | undefined
  readonly issueBusy: boolean
  readonly issueOtherWritePending: boolean
  readonly roleCheck: IssueRoleCheckState
  readonly onSubmit: () => void
  readonly outcome: WriteOutcome | null
  readonly issued: InvitationLinkPanelProps | null
  readonly ssoRelogin?: () => void
  readonly mfaRelogin?: () => void
}

/**
 * The invitation issue section: the address, expiry and role form, its inline
 * role-check notes, and the issue outcome above the one-time link panel.
 */
export function IssueInvitationSection({
  email,
  emailError,
  emailInputRef,
  onEmailChange,
  expiryDays,
  onExpiryDaysChange,
  canManageRoles,
  roleOptions,
  issueRole,
  onIssueRoleChange,
  issueExplanation,
  issueBusy,
  issueOtherWritePending,
  roleCheck,
  onSubmit,
  outcome,
  issued,
  ssoRelogin,
  mfaRelogin,
}: IssueInvitationSectionProps) {
  const { t } = useAdminUiTranslation()
  const expiryMenu = useInertSelectMenu()
  const issueRoleMenu = useInertSelectMenu()
  const regionRef = useFailureScroll(outcome)

  return (
    <Box sx={{ mb: 3 }}>
      <Typography component="h3" variant="subtitle1" sx={{ mb: 2 }}>
        {t('invitations.issue.title')}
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
          value={email}
          inputRef={emailInputRef}
          onChange={(event) => onEmailChange(event.target.value)}
          label={t('invitations.issue.emailLabel')}
          error={emailError !== null}
          helperText={emailError ?? undefined}
          sx={{ minWidth: 260 }}
        />
        <TextField
          select
          slotProps={{ select: expiryMenu }}
          size="small"
          value={String(expiryDays)}
          onChange={(event) => onExpiryDaysChange(Number(event.target.value))}
          label={t('invitations.issue.quickLabel')}
          sx={{ minWidth: 140 }}
        >
          {EXPIRY_CHOICES.map((days) => (
            <MenuItem key={days} value={String(days)}>
              {days === 1
                ? t('invitations.issue.oneDay')
                : days === 7
                  ? t('invitations.issue.sevenDays')
                  : t('invitations.issue.thirtyDays')}
            </MenuItem>
          ))}
        </TextField>
        {/* Without the role-management permission the choice is absent. */}
        {canManageRoles && (
          <TextField
            select
            slotProps={{
              select: {
                ...issueRoleMenu,
                displayEmpty: true,
                renderValue: (value: unknown) =>
                  value === ''
                    ? t('invitations.issue.roleNone')
                    : String(value),
              },
              inputLabel: { shrink: true },
            }}
            size="small"
            value={issueRole}
            onChange={(event) => onIssueRoleChange(event.target.value)}
            label={t('invitations.issue.roleLabel')}
            sx={{ minWidth: 160 }}
          >
            <MenuItem value="">{t('invitations.issue.roleNone')}</MenuItem>
            {roleOptions.map((role) => (
              <MenuItem key={role.role} value={role.role}>
                {role.role}
              </MenuItem>
            ))}
          </TextField>
        )}
        <ActionButton
          type="button"
          emphasis="primary"
          busy={issueBusy}
          unavailable={
            issueExplanation !== undefined || issueOtherWritePending
          }
          {...(issueExplanation ?? {})}
          onClick={onSubmit}
        >
          {t('invitations.issue.submit')}
        </ActionButton>
      </Box>
      {canManageRoles && roleCheck.selected && (
        <Box sx={{ mb: 2 }}>
          {roleCheck.pending && (
            <Typography
              id={ISSUE_ROLE_CHECKING_ID}
              variant="body2"
              color="text.secondary"
            >
              {t('invitations.issue.roleChecking')}
            </Typography>
          )}
          {roleCheck.failed && (
            <>
              <Typography
                id={ISSUE_ROLE_FAILED_ID}
                variant="body2"
                color="error"
              >
                {t('invitations.issue.roleFailed')}
              </Typography>
              <Button
                type="button"
                size="small"
                variant="outlined"
                onClick={roleCheck.retry}
              >
                {t('invitations.issue.roleRetry')}
              </Button>
            </>
          )}
          {roleCheck.unconfirmed ? (
            <Typography
              id={ISSUE_ROLE_UNCONFIRMED_ID}
              variant="body2"
              color="error"
            >
              {t('invitations.issue.roleUnconfirmed')}
            </Typography>
          ) : (
            roleCheck.blocked && (
              <Typography
                id={ISSUE_ROLE_BLOCKED_ID}
                variant="body2"
                color="error"
              >
                {t('invitations.issue.roleBlocked')}
              </Typography>
            )
          )}
        </Box>
      )}
      <Box ref={regionRef} sx={{ mt: outcome === null ? 0 : 2 }}>
        <WriteFeedbackRegion
          outcome={outcome}
          ssoRelogin={ssoRelogin}
          mfaRelogin={mfaRelogin}
        />
      </Box>
      {issued !== null && <InvitationLinkPanel {...issued} />}
    </Box>
  )
}

/** The pager state the invitation record section renders after its table. */
export interface InvitationPagerState {
  readonly page: number
  readonly hasNext: boolean
  readonly busy: boolean
  readonly reading: boolean
  readonly onPrevious: () => void
  readonly onNext: () => void
}

/** The page-supplied state and actions the invitation record table's columns read. */
export interface InvitationColumnsOptions {
  /** The invitation whose copy control the row shows, with the value it copies. */
  readonly issued: {
    /** The invitation whose row shows the copy control. */
    readonly invitationId: string
    /** The acceptance link or token the copy control copies. */
    readonly value: string
  } | null
  /** The invitation whose last write failed, marked inline. */
  readonly failedInvitation: string | null
  /** The failure text the marked row carries. */
  readonly invitationFailureText: string | null
  /** Whether an invitation write is in flight. */
  readonly writesPending: boolean
  /** Opens the resend confirmation for an invitation row. */
  readonly onResend: (invitation: AdminInvitation) => void
  /** Opens the revoke confirmation for an invitation row. */
  readonly onRevoke: (invitation: AdminInvitation) => void
}

/** The invitation record table's columns, shared by both members and invitations pages. */
export function useInvitationColumns({
  issued,
  failedInvitation,
  invitationFailureText,
  writesPending,
  onResend,
  onRevoke,
}: InvitationColumnsOptions): DataTableColumn<AdminInvitation>[] {
  const { t } = useAdminUiTranslation()
  const formatTime = useFormatInstant()
  return [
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
        const current =
          issued !== null && issued.invitationId === invitation.id
            ? issued
            : null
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
                    onSelect: () => onResend(invitation),
                    disabled: writesPending,
                  },
                  {
                    key: 'revoke',
                    label: t('invitations.revoke'),
                    tone: 'danger',
                    onSelect: () => onRevoke(invitation),
                    disabled: writesPending,
                  },
                ]}
              />
              {current !== null && (
                <CopyButton
                  value={current.value}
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
}

/** The props of the invitation record section, supplied by the hosting page. */
export interface InvitationRecordsSectionProps {
  readonly statusFilter: InvitationStatusFilter
  readonly onStatusFilterChange: (next: InvitationStatusFilter) => void
  readonly pending: boolean
  readonly payload: readonly AdminInvitation[] | undefined
  readonly error: unknown
  readonly refreshing: boolean
  readonly noInvitations: boolean
  readonly onRetry: () => void
  readonly columns: readonly DataTableColumn<AdminInvitation>[]
  readonly pagerKey: string
  readonly pager: InvitationPagerState
  readonly outcome: WriteOutcome | null
  readonly ssoRelogin?: () => void
  readonly mfaRelogin?: () => void
}

/**
 * The invitation record section: the status filter, the invitation table fed
 * by the page's columns, its pager, empty and error states, and its outcome.
 */
export function InvitationRecordsSection({
  statusFilter,
  onStatusFilterChange,
  pending,
  payload,
  error,
  refreshing,
  noInvitations,
  onRetry,
  columns,
  pagerKey,
  pager,
  outcome,
  ssoRelogin,
  mfaRelogin,
}: InvitationRecordsSectionProps) {
  const { t } = useAdminUiTranslation()
  const statusMenu = useInertSelectMenu()
  const regionRef = useFailureScroll(outcome)
  const empty = payload !== undefined && payload.length === 0

  return (
    <Box>
      <Typography component="h3" variant="subtitle1" sx={{ mb: 2 }}>
        {t('invitations.records.title')}
      </Typography>
      <Box
        sx={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'flex-end',
          columnGap: 2,
          rowGap: 1,
          mb: 2,
        }}
      >
        <TextField
          select
          slotProps={{ select: statusMenu }}
          size="small"
          value={statusFilter}
          onChange={(event) =>
            onStatusFilterChange(
              event.target.value as InvitationStatusFilter,
            )
          }
          label={t('invitations.filter.label')}
          sx={{ minWidth: 160 }}
        >
          {INVITATION_STATUS_FILTERS.map((filter) => (
            <MenuItem key={filter} value={filter}>
              {filter === 'all'
                ? t('invitations.filter.all')
                : statusLabel(filter, t)}
            </MenuItem>
          ))}
        </TextField>
      </Box>
      <AdminAsyncSection
        pending={pending}
        payload={payload}
        error={error}
        refreshing={refreshing}
        empty={empty}
        headingLevel="h3"
        loading={
          <ListSkeleton
            label={t('invitations.loading')}
            rows={[<Skeleton key="a" variant="text" width="54%" />]}
          />
        }
        errorState={{
          title: t('invitations.error.title'),
          description: t('invitations.error.description'),
          retryLabel: t('invitations.retry'),
          onRetry,
        }}
        emptyState={
          statusFilter === 'all' || noInvitations
            ? {
                title: t('invitations.empty.title'),
                description: t('invitations.empty.description'),
              }
            : {
                title: t('invitations.empty.filteredTitle'),
                description: t('invitations.empty.filteredDescription', {
                  status: statusLabel(statusFilter, t),
                }),
              }
        }
        ssoRelogin={ssoRelogin}
        mfaRelogin={mfaRelogin}
      >
        {(settled) => (
          <DataTable
            rows={settled}
            columns={columns}
            rowKey={(invitation) => invitation.id}
            pinLastColumn
            sx={COMPACT_TABLE_SX}
          />
        )}
      </AdminAsyncSection>
      {payload !== undefined && (
        <CursorPager
          key={pagerKey}
          page={pager.page}
          hasNext={pager.hasNext}
          busy={pager.busy}
          reading={pager.reading}
          onPrevious={pager.onPrevious}
          onNext={pager.onNext}
        />
      )}
      <Box ref={regionRef} sx={{ mt: outcome === null ? 0 : 2 }}>
        <WriteFeedbackRegion
          outcome={outcome}
          ssoRelogin={ssoRelogin}
          mfaRelogin={mfaRelogin}
        />
      </Box>
    </Box>
  )
}
