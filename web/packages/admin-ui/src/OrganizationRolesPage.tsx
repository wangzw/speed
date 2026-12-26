/**
 * OrganizationRolesPage creates, edits and removes a tenant's roles and
 * manages a selected role's grants; it shows the role's holders read-only.
 * The grants and usage cards exist only while a listed role is selected.
 * Binding a role to an account belongs to the members page.
 */

import { useCallback, useEffect, useRef, useState } from 'react'
import Box from '@mui/material/Box'
import Skeleton from '@mui/material/Skeleton'
import Typography from '@mui/material/Typography'
import { usePermission } from '@speed/auth-core'
import {
  ListSkeleton,
  SectionCard,
  errorCodeOf,
  useWriteFeedback,
} from '@speed/ui-kit'
import { AdminPageHeader } from './internal/page-header.js'
import { AdminAsyncSection } from './internal/async-section.js'
import { AccountsIcon, GrantsIcon, RolesIcon } from './internal/icons.js'
import { PendingConfirmDialog, usePendingConfirm } from './internal/confirm.js'
import { useAdminUiErrorText } from './internal/error-text.js'
import { adminRouteById, useAdminRouteTable } from './internal/route-table.js'
import { useAdminUiTranslation } from './internal/translation.js'
import {
  failureTextOf,
  useFailureScroll,
  WriteFeedbackRegion,
} from './internal/write-feedback.js'
import { useOrganizationAdminOperations } from './organization-operations.js'
import type {
  AdminTenantGrant,
  AdminTenantPermission,
  AdminTenantRole,
} from './organization-operations.js'
import { RoleCreateForm } from './internal/roles/RoleCreateForm.js'
import type { RoleCreateDraft } from './internal/roles/RoleCreateForm.js'
import { RoleDescriptionPanel } from './internal/roles/RoleDescriptionPanel.js'
import { RoleGrantsSection } from './internal/roles/RoleGrantsSection.js'
import { RoleTable } from './internal/roles/RoleTable.js'
import { RoleUsageSection } from './internal/roles/RoleUsageSection.js'
import { PermissionCatalogReference } from './internal/roles/PermissionCatalogReference.js'
import {
  focusAfterRowRemoval,
  useRowRemovalFocus,
} from './internal/focus-after-removal.js'
import { useSectionHeadingFocus } from './internal/section-heading-focus.js'

const USAGE_PAGE_SIZE = 50
const INVITATIONS_ROUTE_ID = 'organization-invitations'

export interface OrganizationRolesPageProps {
  /** The current tenant every read and write names. */
  readonly tenant: string
  /** The role names the host protects from writes. */
  readonly protectedRoles?: readonly string[]
}

interface UsagePageFrame {
  readonly tenant: string
  readonly role: string
  readonly cursors: readonly string[]
  readonly page: number
}

type PendingRoleWrite =
  | { readonly kind: 'create' }
  | { readonly kind: 'description' }
  | { readonly kind: 'remove'; readonly role: string }

type PendingGrantWrite =
  | { readonly kind: 'grant' }
  | { readonly kind: 'revoke'; readonly key: string }

function firstUsagePage(tenant: string, role: string): UsagePageFrame {
  return { tenant, role, cursors: [''], page: 0 }
}

function grantsLockNote(
  role: AdminTenantRole,
  protectedRoles: readonly string[],
  t: (key: string) => string,
): string | null {
  if (role.builtin) {
    return t('permissions.grants.builtinReadOnly')
  }
  if (protectedRoles.includes(role.role)) {
    return t('permissions.grants.protectedReadOnly')
  }
  if (!role.can_manage) {
    return t('permissions.grants.noManageReadOnly')
  }
  return null
}

export function OrganizationRolesPage({
  tenant,
  protectedRoles = [],
}: OrganizationRolesPageProps) {
  const { t } = useAdminUiTranslation()
  const operations = useOrganizationAdminOperations()
  const routes = useAdminRouteTable()
  const resolveErrorText = useAdminUiErrorText()

  const [selectedRole, setSelectedRole] = useState('')
  const selectedRoleRef = useRef(selectedRole)
  useEffect(() => {
    selectedRoleRef.current = selectedRole
  }, [selectedRole])

  const [editingRole, setEditingRole] = useState<AdminTenantRole | undefined>(
    undefined,
  )
  const [descriptionFailed, setDescriptionFailed] = useState<string | null>(
    null,
  )
  const [catalogExpanded, setCatalogExpanded] = useState(false)
  const [failedRole, setFailedRole] = useState<string | null>(null)
  const [failedGrant, setFailedGrant] = useState<string | null>(null)
  const [usageFrame, setUsageFrame] = useState<UsagePageFrame>(() =>
    firstUsagePage(tenant, ''),
  )

  const roleFeedback = useWriteFeedback()
  const grantsFeedback = useWriteFeedback()
  const roleRegionRef = useFailureScroll(roleFeedback.outcome)
  const grantsRegionRef = useFailureScroll(grantsFeedback.outcome)
  const grantsSectionFocus = useSectionHeadingFocus()
  const confirm = usePendingConfirm()
  const [pendingRoleWrite, setPendingRoleWrite] =
    useState<PendingRoleWrite | null>(null)
  const [pendingGrantWrite, setPendingGrantWrite] =
    useState<PendingGrantWrite | null>(null)
  const grantRemoval = useRef<{
    readonly value: string
    readonly index: number
  } | null>(null)
  const grantFocus = useRowRemovalFocus()

  // The session permission sets fail closed and decide only which controls
  // render; the server remains the authority.
  const sessionCanManageRoles = usePermission('tenant', 'authz.tenant.role.manage')
  const sessionCanManageMembers = usePermission(
    'tenant',
    'authn.membership.manage',
  )

  const roles = operations.useTenantRoles(tenant)
  const catalog = operations.useTenantPermissions(tenant)
  const selectedRoleRow = roles.data?.find(
    (role) => role.role === selectedRole,
  )
  const grants = operations.useTenantGrants(
    tenant,
    selectedRole === '' ? undefined : selectedRole,
  )

  const usageCurrent =
    usageFrame.tenant === tenant && usageFrame.role === selectedRole
      ? usageFrame
      : firstUsagePage(tenant, selectedRole)
  const usageCursor = usageCurrent.cursors[usageCurrent.page] ?? ''
  const roleBindings = operations.useTenantRoleBindings(
    tenant,
    selectedRole === '' ? undefined : selectedRole,
    {
      limit: USAGE_PAGE_SIZE,
      ...(usageCursor === '' ? {} : { after: usageCursor }),
    },
  )

  const writeRole = operations.useTenantWriteRole()
  const removeRole = operations.useTenantRemoveRole()
  const grantPermission = operations.useTenantGrantPermission()
  const revokePermission = operations.useTenantRevokePermission()

  const roleFailureText = failureTextOf(roleFeedback.outcome, resolveErrorText)
  const grantsFailureText = failureTextOf(
    grantsFeedback.outcome,
    resolveErrorText,
  )
  const roleRows = roles.data

  // A landed revoke removes its row: focus moves to the next grant's control,
  // else the previous row's, else the grants heading.
  useEffect(() => {
    const removed = grantRemoval.current
    if (removed === null) {
      return
    }
    if (grants.error !== null) {
      grantRemoval.current = null
      return
    }
    if (grants.data === undefined) {
      return
    }
    if (
      grants.data.some(
        (entry) => `${entry.resource}:${entry.action}` === removed.value,
      )
    ) {
      return
    }
    grantRemoval.current = null
    focusAfterRowRemoval(
      'data-grant-revoke',
      removed.value,
      removed.index,
      grantFocus.takeHeldFocus(removed.value),
      grantsSectionFocus.focusHeading,
    )
  }, [
    grants.data,
    grants.error,
    grantsSectionFocus.focusHeading,
    grantFocus.takeHeldFocus,
  ])
  // The first role has no row to read `can_manage` from, so the session's
  // tenant set covers that one case; every other decision follows the row.
  const canManage =
    roleRows === undefined
      ? false
      : roleRows.some((role) => role.can_manage) ||
        (roleRows.length === 0 && sessionCanManageRoles)

  const invitationsRoute = adminRouteById(routes, INVITATIONS_ROUTE_ID)
  const memberHref =
    sessionCanManageMembers &&
    invitationsRoute !== undefined &&
    selectedRole !== ''
      ? `${invitationsRoute.path}${
          invitationsRoute.path.includes('?') ? '&' : '?'
        }role=${encodeURIComponent(selectedRole)}`
      : undefined

  const resetPageFeedback = useCallback(() => {
    roleFeedback.reset()
    grantsFeedback.reset()
    setFailedRole(null)
    setFailedGrant(null)
    setDescriptionFailed(null)
  }, [roleFeedback.reset, grantsFeedback.reset])

  useEffect(() => {
    resetPageFeedback()
    setSelectedRole('')
    setEditingRole(undefined)
    setUsageFrame(firstUsagePage(tenant, ''))
  }, [tenant, resetPageFeedback])

  const selectRole = (role: string) => {
    setSelectedRole(role)
    grantsFeedback.reset()
    setFailedGrant(null)
    setDescriptionFailed(null)
    setUsageFrame(firstUsagePage(tenant, role))
  }

  const createRole = async (draft: RoleCreateDraft): Promise<boolean> => {
    let landed = false
    setPendingRoleWrite({ kind: 'create' })
    await roleFeedback
      .run(async () => {
        await writeRole.mutateAsync({
          tenant,
          role: draft.role,
          description: draft.description,
        })
        landed = true
        return t('permissions.roles.saved', { role: draft.role })
      })
      .finally(() => setPendingRoleWrite(null))
    return landed
  }

  const saveDescription = (description: string) => {
    const role = editingRole
    if (role === undefined) {
      return
    }
    setDescriptionFailed(null)
    setPendingRoleWrite({ kind: 'description' })
    void roleFeedback
      .run(async () => {
        try {
          await writeRole.mutateAsync({
            tenant,
            role: role.role,
            description,
          })
          setEditingRole(undefined)
          return t('permissions.roles.description.saved', { role: role.role })
        } catch (error) {
          setDescriptionFailed(resolveErrorText(errorCodeOf(error)))
          throw error
        }
      })
      .finally(() => setPendingRoleWrite(null))
  }

  const requestRemove = (role: AdminTenantRole) => {
    confirm.ask({
      title: t('permissions.roles.removeTitle'),
      message: t('permissions.roles.removeMessage', { role: role.role }),
      confirmLabel: t('permissions.roles.removeConfirm'),
      acknowledgement: t('common.acknowledgeIrreversible'),
      run: () => {
        setFailedRole(null)
        setPendingRoleWrite({ kind: 'remove', role: role.role })
        void roleFeedback
          .run(async () => {
            try {
              await removeRole.mutateAsync({ tenant, role: role.role })
              if (selectedRoleRef.current === role.role) {
                setSelectedRole('')
                grantsFeedback.reset()
                setFailedGrant(null)
                setUsageFrame(firstUsagePage(tenant, ''))
              }
              return t('permissions.roles.removed', { role: role.role })
            } catch (error) {
              setFailedRole(role.role)
              throw error
            }
          })
          .finally(() => setPendingRoleWrite(null))
      },
    })
  }

  const grant = (entry: AdminTenantPermission) => {
    const run = () => {
      setFailedGrant(null)
      setPendingGrantWrite({ kind: 'grant' })
      void grantsFeedback
        .run(async () => {
          await grantPermission.mutateAsync({
            tenant,
            role: selectedRole,
            permission: entry.permission,
          })
          return t('permissions.grants.granted', {
            permission: entry.permission,
            role: selectedRole,
          })
        })
        .finally(() => setPendingGrantWrite(null))
    }
    if (entry.dangerous) {
      confirm.ask({
        title: t('permissions.grants.dangerousTitle'),
        message:
          entry.description === ''
            ? t('permissions.grants.dangerousMessageCode', {
                permission: entry.permission,
                role: selectedRole,
              })
            : t('permissions.grants.dangerousMessage', {
                label: entry.description,
                permission: entry.permission,
                role: selectedRole,
              }),
        confirmLabel: t('permissions.grants.dangerousConfirm'),
        variant: 'default',
        run,
      })
      return
    }
    run()
  }

  const revoke = (grant: AdminTenantGrant) => {
    if (grant.permission === '') {
      return
    }
    const key = `${grant.resource}:${grant.action}`
    setFailedGrant(null)
    grantRemoval.current = {
      value: key,
      index: grants.data?.findIndex(
        (entry) => `${entry.resource}:${entry.action}` === key,
      ) ?? -1,
    }
    setPendingGrantWrite({ kind: 'revoke', key })
    void grantsFeedback
      .run(async () => {
        try {
          await revokePermission.mutateAsync({
            tenant,
            role: selectedRole,
            permission: grant.permission,
          })
          return t('permissions.grants.revoked', {
            permission: grant.permission,
            role: selectedRole,
          })
        } catch (error) {
          grantRemoval.current = null
          setFailedGrant(key)
          throw error
        }
      })
      .finally(() => setPendingGrantWrite(null))
  }

  const moveUsagePage = (delta: number, cursor?: string) => {
    setUsageFrame((previous) => {
      const current =
        previous.tenant === tenant && previous.role === selectedRole
          ? previous
          : firstUsagePage(tenant, selectedRole)
      if (delta < 0) {
        return current.page === 0
          ? current
          : { ...current, page: current.page - 1 }
      }
      const cursors = [...current.cursors]
      cursors[current.page + 1] = cursor ?? ''
      return {
        tenant,
        role: selectedRole,
        cursors,
        page: current.page + 1,
      }
    })
  }

  const rolesPending = roles.isPending && roleRows === undefined
  const roleLockNote =
    selectedRoleRow === undefined
      ? null
      : grantsLockNote(selectedRoleRow, protectedRoles, t)

  return (
    <Box>
      <AdminPageHeader
        title={t('organization.nav.roles')}
        breadcrumbs={[
          { label: t('shell.title') },
          { label: t('organization.nav.roles') },
        ]}
        sx={{ mb: 2 }}
      />

      <SectionCard
        title={t('permissions.roles.title')}
        icon={<RolesIcon size={24} />}
        contentAligned={false}
        sx={{ mb: 3 }}
      >
        {canManage && (
          <RoleCreateForm
            roles={roleRows ?? []}
            busy={pendingRoleWrite?.kind === 'create'}
            scopePending={
              pendingRoleWrite !== null && pendingRoleWrite.kind !== 'create'
            }
            onCreate={createRole}
          />
        )}
        <AdminAsyncSection
          pending={rolesPending}
          payload={roleRows}
          error={roles.error}
          refreshing={roles.isFetching}
          empty={roleRows !== undefined && roleRows.length === 0}
          headingLevel="h3"
          loading={
            <ListSkeleton
              label={t('permissions.roles.loading')}
              rows={[
                <Skeleton key="a" variant="text" width="55%" />,
                <Skeleton key="b" variant="text" width="40%" />,
              ]}
            />
          }
          errorState={{
            title: t('permissions.roles.error.title'),
            description: t('permissions.roles.error.description'),
            retryLabel: t('permissions.roles.retry'),
            onRetry: () => void roles.refetch(),
          }}
          emptyState={{
            title: t('permissions.roles.empty.title'),
            description: t('permissions.roles.empty.description'),
          }}
        >
          {(settled) => (
            <RoleTable
              roles={settled}
              selectedRole={selectedRole}
              protectedRoles={protectedRoles}
              failedRole={failedRole}
              failureText={roleFailureText}
              busy={roleFeedback.pending}
              onSelect={selectRole}
              onEditDescription={setEditingRole}
              onRemove={requestRemove}
            />
          )}
        </AdminAsyncSection>
        {selectedRoleRow === undefined &&
          roleRows !== undefined &&
          roleRows.length > 0 && (
            <Typography variant="body2" color="text.secondary" sx={{ mt: 2 }}>
              {t('permissions.roles.pickHint')}
            </Typography>
          )}
        <Box ref={roleRegionRef}>
          <WriteFeedbackRegion outcome={roleFeedback.outcome} />
        </Box>
      </SectionCard>

      {selectedRoleRow !== undefined && (
        <>
          <SectionCard
            ref={grantsSectionFocus.sectionRef}
            title={t('permissions.grants.title')}
            icon={<GrantsIcon size={24} />}
            contentAligned={false}
            sx={{ mb: 3 }}
          >
            <RoleGrantsSection
              grants={grants}
              catalog={catalog.data ?? []}
              selectedRole={selectedRole}
              lockNote={roleLockNote}
              busy={grantsFeedback.pending}
              pendingWrite={pendingGrantWrite}
              failureText={grantsFailureText}
              failedGrant={failedGrant}
              outcome={grantsFeedback.outcome}
              regionRef={grantsRegionRef}
              revokeControlRef={grantFocus.controlRef}
              onGrant={grant}
              onRevoke={revoke}
            />
          </SectionCard>

          <SectionCard
            title={t('permissions.usage.title')}
            icon={<AccountsIcon size={24} />}
            contentAligned={false}
            sx={{ mb: 3 }}
          >
            <RoleUsageSection
              role={selectedRoleRow}
              bindings={roleBindings}
              page={usageCurrent.page}
              busy={false}
              memberHref={memberHref}
              onPrevious={() => moveUsagePage(-1)}
              onNext={() =>
                moveUsagePage(1, roleBindings.data?.next_cursor ?? '')
              }
            />
          </SectionCard>
        </>
      )}

      <PermissionCatalogReference
        catalog={catalog}
        expanded={catalogExpanded}
        onToggle={() => setCatalogExpanded((expanded) => !expanded)}
      />

      <RoleDescriptionPanel
        open={editingRole !== undefined}
        role={editingRole}
        saving={pendingRoleWrite?.kind === 'description'}
        failureText={descriptionFailed}
        onSave={saveDescription}
        onClose={() => setEditingRole(undefined)}
        onExited={() => {
          setEditingRole(undefined)
          setDescriptionFailed(null)
        }}
      />

      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />
    </Box>
  )
}
