/**
 * The shared member card: a searchable, cursor-paged member table with a
 * per-row management panel, rendered from a page-supplied data source.
 */

import { useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Chip from '@mui/material/Chip'
import IconButton from '@mui/material/IconButton'
import InputAdornment from '@mui/material/InputAdornment'
import MenuItem from '@mui/material/MenuItem'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import {
  DataTable,
  ListSkeleton,
  LONG_TEXT_COLUMN_MAX_WIDTH,
  PRIMARY_COLUMN_MAX_WIDTH,
  SectionCard,
  useFormatInstant,
  useInertSelectMenu,
  useWriteFeedback,
} from '@speed/ui-kit'
import type {
  DataTableColumn,
  PageRefreshReadHandle,
  WriteFeedback,
} from '@speed/ui-kit'
import type { AdminOperations } from '../operations.js'
import type { AdminMember, AdminMemberPage } from '../operations.js'
import type { OrganizationAdminOperations } from '../organization-operations.js'
import { ADMIN_UI_NAMESPACE } from '../resources.js'
import { identityLabel } from './account-identity.js'
import { AdminAsyncSection } from './async-section.js'
import { CursorPager } from './cursor-pager.js'
import { AccountsIcon, ClearIcon } from './icons.js'
import { COMPACT_TABLE_SX } from './compact-table.js'
import { MemberPanel } from './member-panel.js'
import { StatusTag } from './status-tag.js'
import { useAdminUiTranslation } from './translation.js'
import { useDebouncedValue } from './use-debounced-value.js'
import { useFailureScroll, WriteFeedbackRegion } from './write-feedback.js'

const MEMBER_PAGE_SIZE = 100

// Below md the two nowrap identity columns cap at 96px: at the 600px sm floor,
// 96px each plus the worst-case "Suspended" status fits; the complete values stay
// in the title and copy control.
const MEMBER_IDENTITY_MAX_WIDTH = {
  belowMd: 96,
  fromMd: PRIMARY_COLUMN_MAX_WIDTH.fromMd,
} as const

const MEMBER_SOURCES = new Set<string>(['admin', 'initial', 'invite'])
const JIT_SOURCE_PREFIX = 'jit:'

const ROLE_QUERY_PARAM = 'role'

/** How much of a member's role bindings the panel may read or write. */
export type RoleTier = 'none' | 'read' | 'manage'

/**
 * The operations the shared member and invitation parts call: the member and
 * invitation hooks, plus the organization bundle's tenant-scoped role and
 * binding hooks and grants; the platform page adapts these names to its own
 * account-binding and grant hooks.
 */
export type MemberInvitationOperations = Pick<
  AdminOperations,
  | 'useInvitations'
  | 'useIssueInvitation'
  | 'useRevokeInvitation'
  | 'useResendInvitation'
  | 'useMembers'
  | 'useRemoveMember'
  | 'useWriteMember'
  | 'useSetMemberSsoExempt'
  | 'useTenantRoles'
> &
  Pick<
    OrganizationAdminOperations,
    | 'useTenantAccountBindings'
    | 'useTenantBindRole'
    | 'useTenantUnbindRole'
    | 'useTenantGrants'
  >

/** The capabilities the hosting page derived from its own permission set or role reads. */
export interface MemberInvitationCapabilities {
  /** Whether the member panel offers suspend, resume and remove. */
  readonly canManageMembers: boolean
  /** The role-binding tier the member panel renders at. */
  readonly roleTier: RoleTier
  /** Whether the bind controls run the client-side escalation pre-check. */
  readonly escalationPreCheck: boolean
  /** Whether the member panel offers the SSO exemption write. */
  readonly canSetSsoExempt: boolean
}

/** The data source a shared members or invitations part renders from. */
export interface MemberInvitationSource {
  /** The member and invitation operations the shared parts call. */
  readonly operations: MemberInvitationOperations
  /** The organization every read and write names. */
  readonly tenant: string
  /** What the page's permission set or role reads allow the shared parts to offer. */
  readonly capabilities: MemberInvitationCapabilities
  /**
   * The host's protected role names; absent means none are protected. The
   * caller cannot unbind its own bindings of these roles.
   */
  readonly protectedRoles?: readonly string[]
  /** The caller's tenant permission set for the escalation pre-check; absent reads as empty. */
  readonly callerPermissions?: readonly string[] | null
  /** Whether the member table shows the source column. */
  readonly showSourceColumn: boolean
  /**
   * The page's role-read state for the member panel's role section, when the
   * page reads roles itself; absent reads as `ready`.
   */
  readonly roleRead?: {
    /** The role read's state: `ready` lets the panel pick its tier, `pending` shows the loading state and `failed` shows the retryable failure. */
    readonly state: 'ready' | 'pending' | 'failed'
    /** Issues the role read again. */
    readonly retry: () => void
  }
  /** The page's direct-add form, rendered after the member table; absent hides it. */
  readonly addMemberForm?: (feedback: WriteFeedback) => ReactNode
}

/** The member read and write state a host page uses for its refresh action and disablement. */
export interface MemberSectionPageState {
  /** The member read, for a host page's refresh action. */
  readonly read: PageRefreshReadHandle<AdminMemberPage>
  /** Whether the member write scope has a write in flight. */
  readonly writePending: boolean
}

/** The props of the shared member card. */
export interface MemberSectionProps {
  /** The page's data source for the member card and its panel. */
  readonly source: MemberInvitationSource
  /** The enterprise re-login exit for an SSO refusal on a member read. */
  readonly ssoRelogin?: () => void
  /** The enrollment or re-login exit for an MFA refusal on a member read. */
  readonly mfaRelogin?: () => void
  /** Reports the member read and write state, for a host page's refresh and disablement. */
  readonly onStateChange?: (state: MemberSectionPageState) => void
}

/** The member panel's role tier from the caller's read and manage permissions. */
export function roleTierOf(canRead: boolean, canManage: boolean): RoleTier {
  if (!canRead) {
    return 'none'
  }
  return canManage ? 'manage' : 'read'
}

function firstCursorPage(tenant: string): CursorFrame {
  return { tenant, cursors: [''], page: 0 }
}

// A cursor stack tagged with its tenant; a frame for another tenant derives as
// the first page, so a switch carries no cursor from the tenant left behind.
interface CursorFrame {
  readonly tenant: string
  readonly cursors: readonly string[]
  readonly page: number
}

function roleFromSearch(search: string): string {
  return new URLSearchParams(search).get(ROLE_QUERY_PARAM)?.trim() ?? ''
}

function roleFromLocation(): string {
  return typeof window === 'undefined'
    ? ''
    : roleFromSearch(window.location.search)
}

// Writes the role into the URL, percent-encoded in place (not form-encoded) so
// names with spaces or ampersands round-trip; an empty role removes the parameter.
function rememberRoleInLocation(role: string): void {
  if (typeof window === 'undefined') {
    return
  }
  const { pathname, search, hash } = window.location
  const parts: string[] = []
  for (const [key, value] of new URLSearchParams(search)) {
    if (key !== ROLE_QUERY_PARAM) {
      parts.push(`${encodeURIComponent(key)}=${encodeURIComponent(value)}`)
    }
  }
  if (role !== '') {
    parts.push(`${ROLE_QUERY_PARAM}=${encodeURIComponent(role)}`)
  }
  const query = parts.length === 0 ? '' : `?${parts.join('&')}`
  window.history.replaceState({}, '', `${pathname}${query}${hash}`)
}

/**
 * The shared member card: search and role filters, the member table, its pager,
 * the management panel opener and the removal feedback scope. The host page
 * supplies the data source; the card reads no operations or permissions itself.
 */
export function MemberSection({
  source,
  ssoRelogin,
  mfaRelogin,
  onStateChange,
}: MemberSectionProps) {
  const { t, i18n } = useAdminUiTranslation()
  const { tenant, operations } = source
  const formatTime = useFormatInstant()
  const roleFilterMenu = useInertSelectMenu()

  const [memberSearch, setMemberSearch] = useState('')
  const debouncedMemberSearch = useDebouncedValue(memberSearch)
  const [roleFilter, setRoleFilter] = useState<string>(roleFromLocation)
  const tenantRoles = operations.useTenantRoles(tenant)
  const roleOptions = tenantRoles.data ?? []
  const [memberCursorState, setMemberCursorState] = useState<CursorFrame>(() =>
    firstCursorPage(tenant),
  )
  const memberCursorFrame =
    memberCursorState.tenant === tenant
      ? memberCursorState
      : firstCursorPage(tenant)
  const memberPage = memberCursorFrame.page
  const memberCursor = memberCursorFrame.cursors[memberPage] ?? ''

  const memberParams = useMemo(
    () => ({
      limit: MEMBER_PAGE_SIZE,
      ...(debouncedMemberSearch === ''
        ? {}
        : { query: debouncedMemberSearch }),
      // The server filters; the page never narrows the rows it received.
      ...(roleFilter === '' ? {} : { role: roleFilter }),
      ...(memberCursor === '' ? {} : { after: memberCursor }),
    }),
    [debouncedMemberSearch, roleFilter, memberCursor],
  )
  const members = operations.useMembers(tenant, memberParams)
  const memberRows = members.data?.members
  const memberNextCursor = members.data?.next_cursor ?? ''

  useEffect(() => {
    setMemberCursorState(firstCursorPage(tenant))
  }, [tenant])

  const [panelMember, setPanelMember] = useState<AdminMember | null>(null)
  const [panelOpen, setPanelOpen] = useState(false)
  const memberListRef = useRef<HTMLDivElement | null>(null)
  const memberSearchInputRef = useRef<HTMLInputElement | null>(null)
  const roleFilterRef = useRef<HTMLDivElement | null>(null)
  const removalFocus = useRef<{
    readonly account: string
    readonly index: number
  } | null>(null)
  // The panel belongs to its tenant; the derivation below refuses another
  // tenant's snapshot even before this effect commits.
  useEffect(() => {
    setPanelOpen(false)
    setPanelMember(null)
  }, [tenant])
  // The panel follows the list's current row, so a suspend or resume shows the
  // new state; a row no longer listed keeps the snapshot.
  const livePanelMember =
    panelMember === null || panelMember.tenant !== tenant
      ? null
      : (memberRows?.find((row) => row.account === panelMember.account) ??
        panelMember)
  // The notice is written after the panel exits: while the modal is open the
  // page behind it is aria-hidden.
  const removalSuccess = useRef<string | null>(null)

  const membersFeedback = useWriteFeedback()
  const membersRegionRef = useFailureScroll(membersFeedback.outcome)
  useEffect(() => {
    membersFeedback.reset()
  }, [tenant, membersFeedback.reset])
  const membersEnabled = members.isEnabled
  const membersFetching = members.isFetching
  const membersStatus = members.status
  const membersUpdatedAt = members.dataUpdatedAt
  const membersPlaceholder = members.isPlaceholderData
  const membersRefetch = members.refetch
  useEffect(() => {
    onStateChange?.({
      read: {
        isEnabled: membersEnabled,
        isFetching: membersFetching,
        status: membersStatus,
        dataUpdatedAt: membersUpdatedAt,
        isPlaceholderData: membersPlaceholder,
        refetch: membersRefetch,
      },
      writePending: membersFeedback.pending,
    })
  }, [
    onStateChange,
    membersEnabled,
    membersFetching,
    membersStatus,
    membersUpdatedAt,
    membersPlaceholder,
    membersRefetch,
    membersFeedback.pending,
  ])

  const roleFilterActive = roleFilter !== ''
  const roleListed = roleOptions.some((role) => role.role === roleFilter)

  const changeRoleFilter = (next: string) => {
    setRoleFilter(next)
    setMemberCursorState(firstCursorPage(tenant))
    membersFeedback.reset()
    rememberRoleInLocation(next)
  }
  const clearMemberSearch = () => {
    setMemberSearch('')
    setMemberCursorState(firstCursorPage(tenant))
    memberSearchInputRef.current?.focus()
  }
  const clearRoleFilter = () => {
    changeRoleFilter('')
    roleFilterRef.current
      ?.querySelector<HTMLElement>('[role="combobox"]')
      ?.focus()
  }

  const openPanel = (member: AdminMember) => {
    setPanelMember(member)
    setPanelOpen(true)
  }
  const requestPanelClose = () => {
    setPanelOpen(false)
  }
  // Places focus after a removal closed the panel: the same control on the next
  // row, else the previous, else the list container, so focus never drops to the body.
  const placeFocusAfterRemoval = (
    removed: { readonly account: string; readonly index: number } | null,
  ) => {
    if (removed === null) {
      return
    }
    const list = memberListRef.current
    if (list === null) {
      return
    }
    // Recover focus only when the removal left it on the body, the closing
    // panel, or the removed row's own opener.
    const active = document.activeElement
    const focusWasLost =
      active === null ||
      active === document.body ||
      (active instanceof Element &&
        (active.closest('[role="dialog"]') !== null ||
          active.getAttribute('data-member-manage') === removed.account))
    if (!focusWasLost) {
      return
    }
    const controls = Array.from(
      list.querySelectorAll<HTMLElement>('[data-member-manage]'),
    )
    const stillListed = controls.findIndex(
      (control) => control.dataset.memberManage === removed.account,
    )
    const target =
      stillListed >= 0
        ? (controls[stillListed + 1] ?? controls[stillListed - 1])
        : (controls[removed.index] ?? controls[removed.index - 1])
    if (target !== undefined) {
      target.focus()
      return
    }
    list.focus()
  }
  const panelExited = () => {
    setPanelMember(null)
    const removed = removalFocus.current
    removalFocus.current = null
    placeFocusAfterRemoval(removed)
    const message = removalSuccess.current
    removalSuccess.current = null
    if (message !== null) {
      membersFeedback.succeed(message)
    }
  }
  const memberRemoved = (message: string) => {
    const removed = livePanelMember
    removalFocus.current =
      removed === null
        ? null
        : {
            account: removed.account,
            index:
              memberRows?.findIndex(
                (row) => row.account === removed.account,
              ) ?? -1,
          }
    removalSuccess.current = message
    setPanelOpen(false)
  }

  const nextMemberPage = () => {
    // keepPreviousData leaves the previous envelope on screen, whose next_cursor
    // names the same page; the control waits for the read to settle.
    if (memberNextCursor === '' || membersFeedback.pending || members.isFetching) {
      return
    }
    const next = memberNextCursor
    setMemberCursorState((previous) => {
      const current =
        previous.tenant === tenant ? previous : firstCursorPage(tenant)
      const grown = [...current.cursors]
      grown[current.page + 1] = next
      return { tenant, cursors: grown, page: current.page + 1 }
    })
  }
  const previousMemberPage = () => {
    if (memberPage === 0 || membersFeedback.pending || members.isFetching) {
      return
    }
    setMemberCursorState((previous) => {
      const current =
        previous.tenant === tenant ? previous : firstCursorPage(tenant)
      return current.page === 0
        ? current
        : { ...current, page: current.page - 1 }
    })
  }

  // A `jit:<id>` source names its provider; anything else is shown as it came.
  const memberSourceLabel = (memberSource: string): string => {
    let key: string | null = null
    let options: Record<string, string> | undefined
    if (memberSource.startsWith(JIT_SOURCE_PREFIX)) {
      key = 'members.source.jit'
      options = { provider: memberSource.slice(JIT_SOURCE_PREFIX.length) }
    } else if (MEMBER_SOURCES.has(memberSource)) {
      key = `members.source.${memberSource}`
    }
    return key !== null && i18n.exists(key, { ns: ADMIN_UI_NAMESPACE })
      ? options === undefined
        ? t(key)
        : t(key, options)
      : memberSource
  }

  const memberColumns: DataTableColumn<AdminMember>[] = [
    {
      id: 'displayName',
      header: t('members.column.displayName'),
      // Stays on one line and truncates inside the cap; the display name is read,
      // not copied.
      cellWrap: 'nowrap',
      contentMaxWidth: MEMBER_IDENTITY_MAX_WIDTH,
      cell: (member) => (
        <Typography
          variant="body2"
          noWrap
          title={member.display_name === '' ? undefined : member.display_name}
        >
          {member.display_name}
        </Typography>
      ),
    },
    {
      id: 'username',
      header: t('members.column.username'),
      priority: 'high',
      // The account's internal identifier is never shown; a member with no
      // username gets the neutral copy.
      cellWrap: 'nowrap',
      cellFullValue: (member) =>
        member.username === '' ? undefined : member.username,
      contentMaxWidth: MEMBER_IDENTITY_MAX_WIDTH,
      cell: (member) =>
        member.username === ''
          ? t('common.accountUnavailable')
          : member.username,
    },
    {
      id: 'roles',
      header: t('members.column.roles'),
      priority: 'high',
      cellWrap: 'wrap',
      contentMaxWidth: LONG_TEXT_COLUMN_MAX_WIDTH,
      cell: (member) =>
        member.roles.length === 0 ? (
          <Typography variant="body2" color="text.secondary">
            {t('members.roles.none')}
          </Typography>
        ) : (
          <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 0.5 }}>
            {member.roles.map((role) => (
              <Chip
                key={role}
                size="small"
                variant="outlined"
                label={role}
              />
            ))}
          </Box>
        ),
    },
    {
      id: 'status',
      header: t('members.column.status'),
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (member) => (
        <StatusTag
          label={
            member.active
              ? t('members.status.active')
              : t('members.status.suspended')
          }
          tone={member.active ? 'success' : 'default'}
        />
      ),
    },
    ...(source.showSourceColumn
      ? [
          {
            id: 'source',
            header: t('members.column.source'),
            priority: 'medium',
            cellWrap: 'wrap',
            contentMaxWidth: LONG_TEXT_COLUMN_MAX_WIDTH,
            cell: (member: AdminMember) => memberSourceLabel(member.source),
          } satisfies DataTableColumn<AdminMember>,
        ]
      : []),
    {
      id: 'joinedAt',
      header: t('members.column.joinedAt'),
      priority: 'high',
      cellWrap: 'wrap',
      cell: (member) => formatTime(member.joined_at),
    },
    {
      id: 'actions',
      align: 'right',
      header: t('members.column.actions'),
      cellWrap: 'nowrap',
      cell: (member) => (
        <Button
          type="button"
          size="small"
          variant="outlined"
          aria-label={t('members.manageAria', {
            name:
              identityLabel(member.display_name, member.username) ??
              t('common.accountUnavailable'),
          })}
          // Names the row's own control so a removal can hand focus to its neighbour.
          data-member-manage={member.account}
          onClick={() => openPanel(member)}
        >
          {t('members.manage')}
        </Button>
      ),
    },
  ]

  const memberSearchActive = debouncedMemberSearch !== ''
  const memberEmpty = memberRows !== undefined && memberRows.length === 0

  return (
    <>
      <SectionCard
        title={t('members.title')}
        icon={<AccountsIcon size={24} />}
        contentAligned={false}
        sx={{ mb: 3 }}
      >
        {/* The toolbar stays outside the async section, so a loading, empty or
            failed list cannot swallow its controls. */}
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
            size="small"
            value={memberSearch}
            inputRef={memberSearchInputRef}
            onChange={(event) => {
              setMemberSearch(event.target.value)
              setMemberCursorState(firstCursorPage(tenant))
            }}
            label={t('members.search.label')}
            placeholder={t('members.search.placeholder')}
            slotProps={{
              input: {
                endAdornment:
                  memberSearch === '' ? undefined : (
                    <InputAdornment position="end">
                      <IconButton
                        type="button"
                        size="small"
                        aria-label={t('members.search.clear')}
                        onClick={clearMemberSearch}
                      >
                        <ClearIcon size={18} />
                      </IconButton>
                    </InputAdornment>
                  ),
              },
            }}
            sx={{ minWidth: 260, width: 260 }}
          />
          {/* A failed role read keeps the selection addressable and offers a retry. */}
          <TextField
            ref={roleFilterRef}
            select
            slotProps={{
              select: {
                ...roleFilterMenu,
                displayEmpty: true,
                renderValue: (value: unknown) =>
                  value === ''
                    ? t('members.filter.anyRole')
                    : String(value),
              },
              inputLabel: { shrink: true },
              input: {
                endAdornment: roleFilterActive ? (
                  <InputAdornment position="end">
                    <IconButton
                      type="button"
                      size="small"
                      aria-label={t('members.filter.clear')}
                      onClick={clearRoleFilter}
                    >
                      <ClearIcon size={18} />
                    </IconButton>
                  </InputAdornment>
                ) : undefined,
              },
            }}
            size="small"
            value={roleFilter}
            onChange={(event) => changeRoleFilter(event.target.value)}
            label={t('members.filter.roleLabel')}
            helperText={
              tenantRoles.isError ? (
                <Box component="span">
                  {t('members.filter.rolesError')}{' '}
                  <Button
                    type="button"
                    size="small"
                    variant="text"
                    onClick={() => void tenantRoles.refetch()}
                  >
                    {t('members.filter.rolesRetry')}
                  </Button>
                </Box>
              ) : undefined
            }
            sx={{ minWidth: 240, width: 240 }}
          >
            <MenuItem value="">{t('members.filter.anyRole')}</MenuItem>
            {roleFilterActive && !roleListed && (
              <MenuItem value={roleFilter}>{roleFilter}</MenuItem>
            )}
            {roleOptions.map((role) => (
              <MenuItem key={role.role} value={role.role}>
                {role.role}
              </MenuItem>
            ))}
          </TextField>
        </Box>
        {/* The fallback focus target after a removal; it stays mounted through
            the empty and failed branches. */}
        <Box
          ref={memberListRef}
          role="group"
          aria-label={t('members.title')}
          tabIndex={-1}
        >
          <AdminAsyncSection
            pending={members.isPending && memberRows === undefined}
            payload={memberRows}
            error={members.error}
            refreshing={members.isFetching}
            empty={memberEmpty}
            headingLevel="h3"
            loading={
              <ListSkeleton
                label={t('members.loading')}
                rows={[<Skeleton key="a" variant="text" width="50%" />]}
              />
            }
            errorState={{
              title: t('members.error.title'),
              description: t('members.error.description'),
              retryLabel: t('members.retry'),
              onRetry: () => void members.refetch(),
            }}
            emptyState={{
              title: roleFilterActive
                ? t('members.empty.roleTitle')
                : memberSearchActive
                  ? t('members.empty.searchTitle')
                  : t('members.empty.title'),
              description: roleFilterActive
                ? t('members.empty.roleDescription', { role: roleFilter })
                : memberSearchActive
                  ? t('members.empty.searchDescription', {
                      query: debouncedMemberSearch,
                    })
                  : t('members.empty.description'),
            }}
            ssoRelogin={ssoRelogin}
            mfaRelogin={mfaRelogin}
          >
            {(settled) => (
              <DataTable
                rows={settled}
                columns={memberColumns}
                rowKey={(member) => member.account}
                pinLastColumn
                sx={COMPACT_TABLE_SX}
              />
            )}
          </AdminAsyncSection>
          {memberRows !== undefined && (
            <CursorPager
              key={JSON.stringify([
                tenant,
                debouncedMemberSearch,
                roleFilter,
              ])}
              page={memberPage}
              hasNext={memberNextCursor !== ''}
              busy={membersFeedback.pending}
              reading={members.isFetching}
              onPrevious={previousMemberPage}
              onNext={nextMemberPage}
            />
          )}
          {source.addMemberForm?.(membersFeedback)}
          <Box ref={membersRegionRef} sx={{ mt: 2 }}>
            <WriteFeedbackRegion
              outcome={membersFeedback.outcome}
              ssoRelogin={ssoRelogin}
              mfaRelogin={mfaRelogin}
            />
          </Box>
        </Box>
      </SectionCard>

      {livePanelMember !== null && (
        <MemberPanel
          open={panelOpen}
          source={source}
          member={livePanelMember}
          onClose={requestPanelClose}
          onExited={panelExited}
          onRemoved={memberRemoved}
        />
      )}
    </>
  )
}
