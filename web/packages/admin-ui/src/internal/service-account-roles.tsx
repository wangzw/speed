/**
 * The service account detail's roles section: three permission tiers, the
 * tenant anti-escalation pre-check, module-gated mounting and single-confirm
 * unbinding in both tenant and platform modes.
 */

import { useEffect, useId, useMemo, useRef, useState } from 'react'
import Box from '@mui/material/Box'
import Button from '@mui/material/Button'
import Chip from '@mui/material/Chip'
import Divider from '@mui/material/Divider'
import MenuItem from '@mui/material/MenuItem'
import Skeleton from '@mui/material/Skeleton'
import TextField from '@mui/material/TextField'
import Typography from '@mui/material/Typography'
import { usePermission } from '@speed/auth-core'
import {
  ActionButton,
  ListSkeleton,
  useInertSelectMenu,
} from '@speed/ui-kit'
import type { WriteFeedback } from '@speed/ui-kit'
import { useAdminOperations } from '../operations.js'
import { useOrganizationAdminOperations } from '../organization-operations.js'
import { AdminAsyncSection } from './async-section.js'
import { PendingConfirmDialog, usePendingConfirm } from './confirm.js'
import { AdminLink } from './navigation.js'
import { adminRouteById, useAdminRouteTable } from './route-table.js'
import { useAdminUiTranslation } from './translation.js'
import { WriteFeedbackRegion } from './write-feedback.js'
import { useRoleEscalationCheck } from './role-escalation.js'
import {
  focusAfterRowRemoval,
  useRowRemovalFocus,
} from './focus-after-removal.js'

type RoleTier = 'none' | 'read' | 'manage'

function roleTierOf(canRead: boolean, canManage: boolean): RoleTier {
  if (!canRead) {
    return 'none'
  }
  return canManage ? 'manage' : 'read'
}

function roleDescriptionText(description: string): string | undefined {
  const trimmed = description.replace(/[。.]$/, '')
  return trimmed === '' ? undefined : trimmed
}

interface BindingRow {
  readonly role: string
}

interface RoleRow extends BindingRow {
  readonly permission_count: number
  readonly description: string
  readonly builtin: boolean
}

interface QueryView<T> {
  readonly isPending: boolean
  readonly isFetching: boolean
  readonly isError: boolean
  readonly error: unknown
  readonly data: T | undefined
  readonly refetch: () => unknown
}

interface EscalationView {
  readonly grants: { readonly refetch: () => unknown }
  readonly grantsPending: boolean
  readonly grantsFailed: boolean
  readonly grantPermissionUnconfirmed: boolean
  readonly escalationBlocked: boolean
}

type PendingRoleWrite =
  | { readonly kind: 'bind' }
  | { readonly kind: 'unbind'; readonly role: string }
  | null

function RolesContent({
  accountName,
  feedback,
  tier,
  bindings,
  roles,
  selectedRole,
  onSelectRole,
  bindAction,
  unbindAction,
  escalation,
  rolesRouteId,
}: {
  readonly accountName: string
  readonly feedback: WriteFeedback
  readonly tier: RoleTier
  readonly bindings: QueryView<readonly BindingRow[]>
  readonly roles: QueryView<readonly RoleRow[]>
  readonly selectedRole: string
  readonly onSelectRole: (role: string) => void
  readonly bindAction: (role: string) => Promise<string>
  readonly unbindAction: (role: string) => Promise<string>
  readonly escalation: EscalationView | null
  readonly rolesRouteId: string
}) {
  const { t } = useAdminUiTranslation()
  const roleMenu = useInertSelectMenu()
  const routes = useAdminRouteTable()
  const rolesRoute = adminRouteById(routes, rolesRouteId)
  const confirm = usePendingConfirm()
  const idPrefix = useId()
  const headingRef = useRef<HTMLHeadingElement | null>(null)
  const unbindFocus = useRowRemovalFocus()
  const unbindRemoval = useRef<{ role: string; index: number } | null>(null)
  const [pending, setPending] = useState<PendingRoleWrite>(null)

  const checkingId = `${idPrefix}-checking`
  const failedId = `${idPrefix}-failed`
  const unconfirmedId = `${idPrefix}-unconfirmed`
  const blockedId = `${idPrefix}-blocked`
  const emptyRoleHintId = `${idPrefix}-empty-role-hint`

  const boundRoles = useMemo(
    () => new Set((bindings.data ?? []).map((binding) => binding.role)),
    [bindings.data],
  )
  const availableRoles = useMemo(
    () => (roles.data ?? []).filter((role) => !boundRoles.has(role.role)),
    [roles.data, boundRoles],
  )
  const allRolesBound =
    roles.data !== undefined &&
    roles.data.length > 0 &&
    bindings.data !== undefined &&
    availableRoles.length === 0

  useEffect(() => {
    const removed = unbindRemoval.current
    if (removed === null) {
      return
    }
    if (bindings.error !== null && bindings.error !== undefined) {
      unbindRemoval.current = null
      return
    }
    if (bindings.data === undefined) {
      return
    }
    if (bindings.data.some((binding) => binding.role === removed.role)) {
      return
    }
    unbindRemoval.current = null
    focusAfterRowRemoval(
      'data-service-account-role-unbind',
      removed.role,
      removed.index,
      unbindFocus.takeHeldFocus(removed.role),
      () => headingRef.current?.focus(),
    )
  }, [bindings.data, bindings.error, unbindFocus.takeHeldFocus])

  function bind(): void {
    if (selectedRole === '' || pending !== null) {
      return
    }
    const role = selectedRole
    setPending({ kind: 'bind' })
    void feedback
      .run(async () => {
        const message = await bindAction(role)
        onSelectRole('')
        return message
      })
      .finally(() => setPending(null))
  }

  function unbind(role: string): void {
    if (pending !== null) {
      return
    }
    unbindRemoval.current = {
      role,
      index: bindings.data?.findIndex((row) => row.role === role) ?? -1,
    }
    setPending({ kind: 'unbind', role })
    void feedback
      .run(async () => {
        try {
          return await unbindAction(role)
        } catch (error) {
          unbindRemoval.current = null
          throw error
        }
      })
      .finally(() => setPending(null))
  }

  const requestUnbind = (role: string): void => {
    confirm.ask({
      title: t('serviceAccounts.roles.unbindTitle'),
      message: t('serviceAccounts.roles.unbindMessage', {
        role,
        account: accountName,
      }),
      confirmLabel: t('common.confirm'),
      run: () => unbind(role),
    })
  }

  const bindExplanation =
    selectedRole === ''
      ? { unavailableReason: t('serviceAccounts.roles.bindNoRole') }
      : escalation?.grantsPending
        ? { unavailableDescribedBy: checkingId }
        : escalation?.grantsFailed
          ? { unavailableDescribedBy: failedId }
          : escalation?.grantPermissionUnconfirmed
            ? { unavailableDescribedBy: unconfirmedId }
            : escalation?.escalationBlocked
              ? { unavailableDescribedBy: blockedId }
              : undefined

  const bindingRows = (rows: readonly BindingRow[]) =>
    rows.length === 0 ? (
      <Typography variant="body2" color="text.secondary">
        {t('serviceAccounts.roles.empty')}
      </Typography>
    ) : (
      <Box component="ul" sx={{ listStyle: 'none', m: 0, p: 0 }}>
        {rows.map((binding) => {
          const unbindBusy =
            pending?.kind === 'unbind' && pending.role === binding.role
          return (
            <Box
              component="li"
              key={binding.role}
              sx={{
                display: 'flex',
                flexWrap: 'wrap',
                alignItems: 'center',
                columnGap: 1,
                rowGap: 0.5,
                py: 0.75,
                borderBottom: 1,
                borderColor: 'divider',
                '&:last-of-type': { borderBottom: 0 },
              }}
            >
              <Chip size="small" variant="outlined" label={binding.role} />
              {tier === 'manage' && (
                <ActionButton
                  ref={unbindFocus.controlRef(binding.role)}
                  type="button"
                  size="small"
                  tone="danger"
                  aria-label={t('serviceAccounts.roles.unbindAria', {
                    role: binding.role,
                  })}
                  busy={unbindBusy}
                  unavailable={pending !== null && !unbindBusy}
                  data-service-account-role-unbind={binding.role}
                  onClick={() => requestUnbind(binding.role)}
                >
                  {t('serviceAccounts.roles.unbind')}
                </ActionButton>
              )}
            </Box>
          )
        })}
      </Box>
    )

  const selectedRoleRow = availableRoles.find(
    (role) => role.role === selectedRole,
  )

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
        {t('serviceAccounts.roles.title')}
      </Typography>
      {tier === 'none' ? (
        <Typography variant="body2" color="text.secondary">
          {t('serviceAccounts.roles.noRead')}
        </Typography>
      ) : (
        <>
          <AdminAsyncSection
            pending={bindings.isPending && bindings.data === undefined}
            payload={bindings.data}
            error={bindings.error}
            refreshing={bindings.isFetching}
            empty={false}
            headingLevel="h3"
            loading={
              <ListSkeleton
                label={t('serviceAccounts.roles.loading')}
                rows={[<Skeleton key="a" variant="text" width="48%" />]}
              />
            }
            errorState={{
              title: t('serviceAccounts.roles.error.title'),
              description: t('serviceAccounts.roles.error.description'),
              retryLabel: t('serviceAccounts.roles.retry'),
              onRetry: () => void bindings.refetch(),
            }}
          >
            {bindingRows}
          </AdminAsyncSection>
          {tier === 'read' && (
            <Typography
              variant="body2"
              color="text.secondary"
              sx={{ mt: 1 }}
            >
              {t('serviceAccounts.roles.readOnly')}
            </Typography>
          )}
          {tier === 'manage' && (
            <Box sx={{ mt: 2 }}>
              {roles.isError && (
                <Box sx={{ mb: 1 }}>
                  <Typography variant="body2" color="error">
                    {t('serviceAccounts.roles.listError')}
                  </Typography>
                  <Button
                    type="button"
                    size="small"
                    variant="outlined"
                    onClick={() => void roles.refetch()}
                  >
                    {t('serviceAccounts.roles.retry')}
                  </Button>
                </Box>
              )}
              <Box
                sx={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'flex-end',
                  columnGap: 2,
                  rowGap: 1,
                }}
              >
                <TextField
                  select
                  size="small"
                  value={selectedRole}
                  onChange={(event) =>
                    onSelectRole(event.target.value)
                  }
                  label={t('serviceAccounts.roles.roleLabel')}
                  slotProps={{
                    input: { readOnly: feedback.pending },
                    inputLabel: { shrink: true },
                    select: {
                      ...roleMenu,
                      displayEmpty: true,
                      renderValue: (value: unknown) =>
                        value === ''
                          ? t('serviceAccounts.roles.roleNone')
                          : String(value),
                      SelectDisplayProps: {
                        'aria-describedby':
                          selectedRoleRow !== undefined &&
                          selectedRoleRow.permission_count === 0
                            ? emptyRoleHintId
                            : undefined,
                      },
                    },
                  }}
                  disabled={roles.isPending || allRolesBound}
                  sx={{ minWidth: (theme) => theme.spacing(25) }}
                >
                  <MenuItem value="">{t('serviceAccounts.roles.roleNone')}</MenuItem>
                  {availableRoles.map((role) => (
                    <MenuItem key={role.role} value={role.role}>
                      <Box
                        sx={{
                          display: 'flex',
                          flexDirection: 'column',
                          minWidth: 0,
                        }}
                      >
                        <Typography variant="body2">{role.role}</Typography>
                        <Typography
                          variant="caption"
                          sx={{ color: 'text.secondary' }}
                        >
                          {[
                            roleDescriptionText(role.description),
                            role.permission_count === 0
                              ? t('serviceAccounts.roles.noPermission')
                              : t('serviceAccounts.roles.permissionCount', {
                                  count: role.permission_count,
                                }),
                            role.builtin
                              ? t('serviceAccounts.roles.builtin')
                              : undefined,
                          ]
                            .filter(
                              (text): text is string => text !== undefined,
                            )
                            .join(' · ')}
                        </Typography>
                      </Box>
                    </MenuItem>
                  ))}
                </TextField>
                <ActionButton
                  type="button"
                  emphasis="primary"
                  busy={pending?.kind === 'bind'}
                  unavailable={
                    bindExplanation !== undefined ||
                    (pending !== null && pending.kind !== 'bind')
                  }
                  {...(bindExplanation ?? {})}
                  onClick={bind}
                >
                  {t('serviceAccounts.roles.bind')}
                </ActionButton>
              </Box>
              {selectedRoleRow !== undefined &&
                selectedRoleRow.permission_count === 0 && (
                  <Typography
                    id={emptyRoleHintId}
                    variant="body2"
                    sx={{ mt: 1, color: 'warning.main' }}
                  >
                    {t('serviceAccounts.roles.emptyRoleHint')}
                    {rolesRoute !== undefined && (
                      <>
                        {' '}
                        <AdminLink href={rolesRoute.path}>
                          {t('serviceAccounts.roles.rolesPageLink')}
                        </AdminLink>
                      </>
                    )}
                  </Typography>
                )}
              {allRolesBound && (
                <Typography
                  variant="body2"
                  color="text.secondary"
                  sx={{ mt: 1 }}
                >
                  {t('serviceAccounts.roles.allRolesBound')}
                </Typography>
              )}
              {escalation?.grantsPending && (
                <Typography
                  id={checkingId}
                  variant="body2"
                  color="text.secondary"
                  sx={{ mt: 1 }}
                >
                  {t('serviceAccounts.roles.escalationChecking')}
                </Typography>
              )}
              {escalation?.grantsFailed && (
                <Box sx={{ mt: 1 }}>
                  <Typography id={failedId} variant="body2" color="error">
                    {t('serviceAccounts.roles.escalationFailed')}
                  </Typography>
                  <Button
                    type="button"
                    size="small"
                    variant="outlined"
                    onClick={() => void escalation.grants.refetch()}
                  >
                    {t('serviceAccounts.roles.escalationRetry')}
                  </Button>
                </Box>
              )}
              {escalation?.grantPermissionUnconfirmed ? (
                <Typography
                  id={unconfirmedId}
                  variant="body2"
                  color="error"
                  sx={{ mt: 1 }}
                >
                  {t('serviceAccounts.roles.escalationUnconfirmed')}
                </Typography>
              ) : (
                escalation?.escalationBlocked && (
                  <Typography
                    id={blockedId}
                    variant="body2"
                    color="error"
                    sx={{ mt: 1 }}
                  >
                    {t('serviceAccounts.roles.escalationBlocked')}
                  </Typography>
                )
              )}
            </Box>
          )}
        </>
      )}
      <WriteFeedbackRegion outcome={feedback.outcome} sx={{ mb: 1 }} />
      <PendingConfirmDialog state={confirm} cancelLabel={t('common.cancel')} />
    </>
  )
}

function TenantServiceAccountRoles({
  tenant,
  accountId,
  accountName,
  feedback,
}: {
  readonly tenant: string
  readonly accountId: string
  readonly accountName: string
  readonly feedback: WriteFeedback
}) {
  const { t } = useAdminUiTranslation()
  const operations = useOrganizationAdminOperations()
  const canRead = usePermission('tenant', 'authz.tenant.role.read')
  const canManage = usePermission('tenant', 'authz.tenant.role.manage')
  const tier = roleTierOf(canRead, canManage)
  const [selectedRole, setSelectedRole] = useState('')
  const bindings = operations.useTenantAccountBindings(
    canRead ? tenant : '',
    accountId,
  )
  const roles = operations.useTenantRoles(canManage ? tenant : '')
  const bindRole = operations.useTenantBindRole()
  const unbindRole = operations.useTenantUnbindRole()
  const check = useRoleEscalationCheck(tenant, selectedRole)

  return (
    <RolesContent
      accountName={accountName}
      feedback={feedback}
      tier={tier}
      bindings={bindings}
      roles={roles}
      selectedRole={selectedRole}
      onSelectRole={setSelectedRole}
      bindAction={async (role) => {
        await bindRole.mutateAsync({ tenant, account: accountId, role })
        return t('serviceAccounts.roles.bindSaved', {
          account: accountName,
          role,
        })
      }}
      unbindAction={async (role) => {
        await unbindRole.mutateAsync({ tenant, account: accountId, role })
        return t('serviceAccounts.roles.bindRemoved', {
          account: accountName,
          role,
        })
      }}
      escalation={{
        grants: check.grants,
        grantsPending: check.grantsPending,
        grantsFailed: check.grantsFailed,
        grantPermissionUnconfirmed: check.grantPermissionUnconfirmed,
        escalationBlocked: check.escalationBlocked,
      }}
      rolesRouteId="organization-roles"
    />
  )
}

function PlatformServiceAccountRoles({
  accountId,
  accountName,
  feedback,
}: {
  readonly accountId: string
  readonly accountName: string
  readonly feedback: WriteFeedback
}) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const canRead = usePermission('system', 'authz.role.read')
  const canManage = usePermission('system', 'authz.role.manage')
  const tier = roleTierOf(canRead, canManage)
  const [selectedRole, setSelectedRole] = useState('')
  const bindings = operations.useAccountBindings({
    tenant: canRead ? 'system' : '',
    account: canRead ? accountId : undefined,
  })
  const roles = operations.useRoles(canManage ? 'system' : '')
  const bindRole = operations.useBindRole()
  const unbindRole = operations.useUnbindRole()

  return (
    <RolesContent
      accountName={accountName}
      feedback={feedback}
      tier={tier}
      bindings={bindings}
      roles={roles}
      selectedRole={selectedRole}
      onSelectRole={setSelectedRole}
      bindAction={async (role) => {
        await bindRole.mutateAsync({
          tenant: 'system',
          account: accountId,
          role,
        })
        return t('serviceAccounts.roles.bindSaved', {
          account: accountName,
          role,
        })
      }}
      unbindAction={async (role) => {
        await unbindRole.mutateAsync({
          tenant: 'system',
          account: accountId,
          role,
        })
        return t('serviceAccounts.roles.bindRemoved', {
          account: accountName,
          role,
        })
      }}
      escalation={null}
      rolesRouteId="permissions"
    />
  )
}

export type ServiceAccountRolesSectionProps = {
  /** Absent mounts the platform mode; present mounts the tenant mode. */
  readonly tenant?: string
  /** The service account whose role bindings the section reads and writes. */
  readonly accountId: string
  /** The service account's display name, used in notices and confirmations. */
  readonly accountName: string
  /** The page-owned feedback scope this section reports its writes through. */
  readonly feedback: WriteFeedback
}

/** The service account detail's roles section: read, bind and unbind in the current mode. */
export function ServiceAccountRolesSection({
  tenant,
  accountId,
  accountName,
  feedback,
}: ServiceAccountRolesSectionProps) {
  if (tenant !== undefined) {
    return (
      <TenantServiceAccountRoles
        tenant={tenant}
        accountId={accountId}
        accountName={accountName}
        feedback={feedback}
      />
    )
  }
  return (
    <PlatformServiceAccountRoles
      accountId={accountId}
      accountName={accountName}
      feedback={feedback}
    />
  )
}
