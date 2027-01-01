import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import Box from '@mui/material/Box'
import Checkbox from '@mui/material/Checkbox'
import FormControlLabel from '@mui/material/FormControlLabel'
import Typography from '@mui/material/Typography'
import {
  ActionButton,
  ConfirmDialog,
  EmptyState,
  errorCodeOf,
  pageRefreshRead,
  RefreshButton,
  SectionCard,
  useFormatInstant,
  usePageRefresh,
  useWriteFeedback,
} from '@speed/ui-kit'
import type { WriteFeedback } from '@speed/ui-kit'
import {
  accountIdentityValue,
  accountNotice,
} from './internal/account-identity.js'
import { AccountSelector } from './internal/account-selector.js'
import { isForbidden } from './internal/async-section.js'
import { PendingConfirmDialog, usePendingConfirm } from './internal/confirm.js'
import {
  IssueInvitationSection,
  InvitationRecordsSection,
  useInvitationColumns,
} from './internal/invitation-sections.js'
import { useAdminUiErrorText } from './internal/error-text.js'
import { useAdminHasFeature } from './internal/features.js'
import { FilterRow } from './internal/filter-row.js'
import { InvitationsIcon } from './internal/icons.js'
import { useAdminInvitationLink } from './internal/invitation-link.js'
import type { InvitationLinkPanelProps } from './internal/invitation-link-panel.js'
import type { InvitationStatusFilter } from './internal/invitation-status.js'
import {
  MemberSection,
  roleTierOf,
  type MemberInvitationOperations,
  type MemberInvitationSource,
  type MemberSectionPageState,
} from './internal/member-section.js'
import { TenantScope, useTenantUrlSeed } from './internal/tenant-scope.js'
import { useSectionHeadingFocus } from './internal/section-heading-focus.js'
import { useAdminSession } from './internal/session.js'
import { useAdminUiTranslation } from './internal/translation.js'
import { failureTextOf } from './internal/write-feedback.js'
import {
  INVITATION_TERMINAL_CODE,
  useAdminOperations,
} from './operations.js'
import type {
  AdminAccount,
  AdminInvitation,
  AdminIssuedInvitation,
} from './operations.js'
import { AdminPageHeader } from './internal/page-header.js'

const TENANT_HINT_ID = 'invitations-tenant-hint'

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

interface CursorFrame {
  readonly tenant: string
  readonly cursors: readonly string[]
  readonly page: number
}

function firstCursorPage(tenant: string): CursorFrame {
  return { tenant, cursors: [''], page: 0 }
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

/** Props for InvitationsPage: the optional controlled tenant scope. */
export interface InvitationsPageProps {
  /** A controlled tenant; given, the reads and writes name it and the
   * selector is hidden. Empty string is a controlled "no tenant". */
  readonly tenant?: string
  /** The initial tenant when not controlled; wins over the query parameter. */
  readonly defaultTenant?: string
  /** Reports each re-selection made through the page's own selector. */
  readonly onTenantChange?: (tenant: string) => void
  /** Tenant mode: omits the member write form, whose account field reads the
   * platform roster, and fixes the member panel's role section at the
   * no-read tier without reading or writing platform bindings, so the page
   * issues no `/api/v1/system` request. */
  readonly tenantMode?: boolean
}

/** InvitationsPage lists a tenant's members and invitations and drives their
 * writes through the shared member card, member panel, invitation sections
 * and one-time link panel, with the member card before the invitations card. */
export function InvitationsPage({
  tenant: controlledTenant,
  defaultTenant,
  onTenantChange,
  tenantMode = false,
}: InvitationsPageProps = {}) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const formatTime = useFormatInstant()
  const session = useAdminSession()
  const invitationLink = useAdminInvitationLink()
  const hasFeature = useAdminHasFeature()
  const ssoExemption = hasFeature('authn.admin.sso')
  const resolveErrorText = useAdminUiErrorText()

  const urlSeed = useTenantUrlSeed(defaultTenant)
  const [innerTenant, setInnerTenant] = useState(
    () => defaultTenant ?? urlSeed.tenant,
  )
  const tenant = controlledTenant ?? innerTenant
  const tenantControlled = controlledTenant !== undefined
  const [email, setEmail] = useState('')
  const [issueEmailError, setIssueEmailError] = useState<string | null>(null)
  const [expiryDays, setExpiryDays] = useState<number>(DEFAULT_EXPIRY_DAYS)
  const [issueRoleState, setIssueRoleState] = useState({
    tenant,
    role: '',
  })
  const issueRole = issueRoleState.tenant === tenant ? issueRoleState.role : ''
  const setIssueRole = (role: string) => setIssueRoleState({ tenant, role })
  const [statusFilter, setStatusFilter] =
    useState<InvitationStatusFilter>('pending')
  const [invitationCursorState, setInvitationCursorState] = useState<
    CursorFrame
  >(() => firstCursorPage(tenant))
  const invitationCursorFrame =
    invitationCursorState.tenant === tenant
      ? invitationCursorState
      : firstCursorPage(tenant)
  const invitationPage = invitationCursorFrame.page
  const invitationCursor =
    invitationCursorFrame.cursors[invitationPage] ?? ''
  const [issued, setIssued] = useState<IssuedNotice | null>(null)
  const [closeIssuedOpen, setCloseIssuedOpen] = useState(false)
  const [membersState, setMembersState] =
    useState<MemberSectionPageState | null>(null)
  const confirm = usePendingConfirm()
  const issueEmailInputRef = useRef<HTMLInputElement | null>(null)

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

  const tenantRoles = operations.useTenantRoles(tenant)
  const roleOptions = tenantRoles.data ?? []
  const canManageRoles =
    tenantRoles.data?.some((candidate) => candidate.can_manage) === true
  const roleReadDenied =
    !tenantMode && tenantRoles.isError && isForbidden(tenantRoles.error)
  const roleReadFailed =
    !tenantMode && tenantRoles.isError && !isForbidden(tenantRoles.error)
  const roleReadPending =
    !tenantMode && !tenantRoles.isError && tenantRoles.data === undefined
  const roleReadState: 'ready' | 'pending' | 'failed' = roleReadFailed
    ? 'failed'
    : roleReadPending
      ? 'pending'
      : 'ready'
  const roleTier = tenantMode
    ? 'none'
    : roleReadState !== 'ready' || roleReadDenied
      ? 'none'
      : roleTierOf(true, canManageRoles)

  const {
    sectionRef: invitationSectionRef,
    focusHeading: focusInvitationHeading,
  } = useSectionHeadingFocus()

  // Without role management the control is absent, and a chosen role must not
  // survive a permission that returns later.
  useEffect(() => {
    if (!canManageRoles) {
      setIssueRoleState((previous) =>
        previous.role === '' ? previous : { ...previous, role: '' },
      )
    }
  }, [canManageRoles])

  useEffect(() => {
    setInvitationCursorState(firstCursorPage(tenant))
    setIssueRoleState({ tenant, role: '' })
    setCloseIssuedOpen(false)
  }, [tenant])

  const issueInvitation = operations.useIssueInvitation()
  const revokeInvitation = operations.useRevokeInvitation()
  const resendInvitation = operations.useResendInvitation()
  const issueFeedback = useWriteFeedback()
  const recordsFeedback = useWriteFeedback()
  const [pendingInvitationWrite, setPendingInvitationWrite] = useState<
    | { readonly kind: 'issue' }
    | { readonly kind: 'resend'; readonly id: string }
    | { readonly kind: 'revoke'; readonly id: string }
    | null
  >(null)
  const [failedInvitation, setFailedInvitation] = useState<string | null>(null)
  const invitationFailureText = failureTextOf(
    recordsFeedback.outcome,
    resolveErrorText,
  )
  const invitationWritesPending =
    issueFeedback.pending || recordsFeedback.pending
  const memberWritePending = membersState?.writePending ?? false

  const resetPageFeedback = useCallback(() => {
    issueFeedback.reset()
    recordsFeedback.reset()
    setFailedInvitation(null)
    setIssueEmailError(null)
  }, [issueFeedback.reset, recordsFeedback.reset])

  useEffect(() => {
    resetPageFeedback()
  }, [tenant, resetPageFeedback])

  const pageRefresh = usePageRefresh(
    [
      pageRefreshRead('invitations', invitations),
      ...(tenant !== '' && membersState !== null
        ? [pageRefreshRead('members', membersState.read)]
        : []),
    ],
    resetPageFeedback,
  )

  const relogin = useCallback(() => {
    void session?.logout({ signInAgain: true }).catch(() => undefined)
  }, [session])

  const changeTenant = (next: string) => {
    setInnerTenant(next)
    onTenantChange?.(next)
  }

  const changeInvitationStatusFilter = (next: InvitationStatusFilter) => {
    setStatusFilter(next)
    setInvitationCursorState(firstCursorPage(tenant))
    recordsFeedback.reset()
    setFailedInvitation(null)
  }

  const changeIssueEmail = (value: string) => {
    setEmail(value)
    if (issueEmailError !== null) {
      setIssueEmailError(null)
    }
  }

  const issueExplanation = email.trim() === ''
    ? { unavailableReason: t('invitations.issue.emailRequired') }
    : undefined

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
            ...(canManageRoles && issueRole !== ''
              ? { role: issueRole }
              : {}),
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
      confirmLabel: t('invitations.resendConfirm'),
      variant: 'default',
      run: () => {
        setFailedInvitation(null)
        setPendingInvitationWrite({ kind: 'resend', id: invitation.id })
        void recordsFeedback
          .run(async () => {
            try {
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
      confirmLabel: t('invitations.revokeConfirm'),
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
              return t('invitations.revoked', {
                email: invitation.email,
              })
            } catch (error) {
              setFailedInvitation(invitation.id)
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

  const invitationColumns = useInvitationColumns({
    issued:
      issued === null
        ? null
        : {
            invitationId: issued.answer.invitation.id,
            value: issuedValue,
          },
    failedInvitation,
    invitationFailureText,
    writesPending: invitationWritesPending,
    onResend: requestResend,
    onRevoke: requestRevoke,
  })

  const memberOperations: MemberInvitationOperations = {
    useInvitations: operations.useInvitations,
    useIssueInvitation: operations.useIssueInvitation,
    useRevokeInvitation: operations.useRevokeInvitation,
    useResendInvitation: operations.useResendInvitation,
    useMembers: operations.useMembers,
    useRemoveMember: operations.useRemoveMember,
    useWriteMember: operations.useWriteMember,
    useSetMemberSsoExempt: operations.useSetMemberSsoExempt,
    useTenantRoles: operations.useTenantRoles,
    useTenantAccountBindings: (bindingTenant, account) =>
      operations.useAccountBindings({ tenant: bindingTenant, account }),
    useTenantBindRole: operations.useBindRole,
    useTenantUnbindRole: operations.useUnbindRole,
    useTenantGrants: (grantTenant, role) =>
      operations.useGrants(grantTenant, role),
  }
  const memberSource: MemberInvitationSource = {
    operations: memberOperations,
    tenant,
    capabilities: {
      canManageMembers: true,
      roleTier,
      escalationPreCheck: false,
      canSetSsoExempt: ssoExemption,
    },
    protectedRoles: ['tenant-admin'],
    showSourceColumn: true,
    ...(tenantMode
      ? {}
      : {
          roleRead: {
            state: roleReadState,
            retry: () => {
              void tenantRoles.refetch()
            },
          },
          addMemberForm: (feedback: WriteFeedback) => (
            <AddMemberForm
              tenant={tenant}
              feedback={feedback}
              ssoExemption={ssoExemption}
            />
          ),
        }),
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

      <SectionCard sx={{ mb: 3 }}>
        {tenantControlled ? (
          <RefreshButton
            busy={pageRefresh.busy}
            disabled={tenant === ''}
            writePending={invitationWritesPending || memberWritePending}
            describedBy={TENANT_HINT_ID}
            disabledReason={t('invitations.needTenant.description')}
            label={t('common.refresh')}
            onClick={pageRefresh.refresh}
          />
        ) : (
          <TenantScope
            value={tenant}
            onSelect={changeTenant}
            seed={urlSeed.tenant}
            seedPending={urlSeed.pending}
            onSeedCleared={() => setInnerTenant('')}
            disabled={invitationWritesPending || memberWritePending}
            trailing={
              <RefreshButton
                busy={pageRefresh.busy}
                disabled={tenant === ''}
                writePending={invitationWritesPending || memberWritePending}
                describedBy={TENANT_HINT_ID}
                disabledReason={t('invitations.needTenant.description')}
                label={t('common.refresh')}
                onClick={pageRefresh.refresh}
              />
            }
          />
        )}
      </SectionCard>

      {tenant === '' ? (
        <SectionCard>
          <EmptyState
            headingLevel="h2"
            title={t('invitations.needTenant.title')}
            description={
              <span id={TENANT_HINT_ID}>
                {t('invitations.needTenant.description')}
              </span>
            }
          />
        </SectionCard>
      ) : (
        <>
          <MemberSection
            source={memberSource}
            ssoRelogin={session === null ? undefined : relogin}
            mfaRelogin={session === null ? undefined : relogin}
            onStateChange={setMembersState}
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
                selected: false,
                pending: false,
                failed: false,
                unconfirmed: false,
                blocked: false,
                retry: () => undefined,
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
        </>
      )}

      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />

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

/** The platform page's direct-add member form: an account, an optional SSO
 * exemption and the add action; the request carries no source and adds an
 * active membership. */
function AddMemberForm({
  tenant,
  feedback,
  ssoExemption,
}: {
  readonly tenant: string
  readonly feedback: WriteFeedback
  readonly ssoExemption: boolean
}) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const writeMember = operations.useWriteMember()
  const [account, setAccount] = useState<AdminAccount | null>(null)
  const [ssoExempt, setSsoExempt] = useState(false)
  const [busy, setBusy] = useState(false)
  const scopePending = feedback.pending && !busy

  return (
    <Box sx={{ mt: 3, mb: 1 }}>
      <Typography component="h3" variant="subtitle1" sx={{ mb: 1 }}>
        {t('members.add.title')}
      </Typography>
      <FilterRow
        actions={
          <ActionButton
            type="button"
            emphasis="primary"
            busy={busy}
            unavailable={account === null || scopePending}
            unavailableReason={
              account === null
                ? t('members.add.accountRequired')
                : undefined
            }
            onClick={() => {
              if (account === null) {
                return
              }
              const target = account
              setBusy(true)
              void feedback
                .run(async () => {
                  await writeMember.mutateAsync({
                    tenant,
                    account: target.id,
                    active: true,
                    ...(ssoExemption ? { sso_exempt: ssoExempt } : {}),
                  })
                  setAccount(null)
                  setSsoExempt(false)
                  return accountNotice(
                    t,
                    {
                      named: 'members.add.saved',
                      unnamed: 'members.add.savedUnnamed',
                    },
                    accountIdentityValue(target),
                  )
                })
                .finally(() => setBusy(false))
            }}
          >
            {t('members.add.submit')}
          </ActionButton>
        }
      >
        <AccountSelector
          label={t('members.add.accountLabel')}
          value={account}
          onChange={setAccount}
          labelOnOutline
        />
        {ssoExemption && (
          <FormControlLabel
            control={
              <Checkbox
                checked={ssoExempt}
                onChange={(event) => setSsoExempt(event.target.checked)}
              />
            }
            label={t('members.add.ssoExemptLabel')}
          />
        )}
      </FilterRow>
    </Box>
  )
}
