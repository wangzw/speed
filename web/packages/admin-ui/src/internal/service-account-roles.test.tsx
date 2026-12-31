import { afterEach, describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { attachSession } from '@speed/auth-core'
import { useWriteFeedback } from '@speed/ui-kit'
import { ServiceAccountRolesSection } from './service-account-roles.js'
import { OrganizationAdminProvider } from '../OrganizationAdminProvider.js'
import { organizationAdminRoutes } from '../organization-routes.js'
import { adminRoutes } from '../routes.js'
import { AdminRouteTableProvider } from './route-table.js'
import type { AdminBackend } from '../../test-utils/operations.js'
import {
  createAdminOperations,
  makeAdminBackend,
} from '../../test-utils/operations.js'
import {
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../../test-utils/session.js'
import { renderWithProviders } from '../../test-utils/render.js'
import type {
  AdminTenantBinding,
  AdminTenantGrant,
  AdminTenantRole,
} from '../organization-operations.js'
import type {
  AdminBinding,
  AdminGrant,
  AdminPermission,
  AdminRole,
} from '../operations.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import enUS from '../locales/en-US.json' with { type: 'json' }

const TENANT = 'acme'
const ACCOUNT_ID = 'sa-1'
const ACCOUNT_NAME = 'Build agent'

function fill(
  template: string,
  values: Readonly<Record<string, string>>,
): string {
  return Object.entries(values).reduce(
    (text, [key, value]) => text.replaceAll(`{{${key}}}`, value),
    template,
  )
}

function tenantRole(
  role: string,
  overrides: Partial<AdminTenantRole> = {},
): AdminTenantRole {
  return {
    tenant: TENANT,
    role,
    builtin: false,
    description: '',
    permission_count: 0,
    member_count: null,
    can_manage: true,
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function tenantBinding(role: string): AdminTenantBinding {
  return {
    tenant: TENANT,
    account: ACCOUNT_ID,
    role,
    granted_at: '2026-10-15T12:00:00Z',
  }
}

function tenantGrant(permission: string): AdminTenantGrant {
  return {
    tenant: TENANT,
    role: 'ops',
    permission,
    resource: 'resource',
    action: 'action',
    created_at: '2026-01-01T00:00:00Z',
  }
}

function platformRole(
  role: string,
  overrides: Partial<AdminRole> = {},
): AdminRole {
  return {
    tenant: 'system',
    role,
    builtin: false,
    description: '',
    permission_count: 0,
    member_count: null,
    can_manage: true,
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function platformBinding(role: string): AdminBinding {
  return {
    tenant: 'system',
    account: ACCOUNT_ID,
    role,
    granted_at: '2026-10-15T12:00:00Z',
  }
}

function permission(
  code: string,
  description = '',
  dangerous = false,
): AdminPermission {
  return {
    permission: code,
    description,
    dangerous,
    grantable: true,
    group: '',
  }
}

function platformGrant(permissionCode: string): AdminGrant {
  return {
    tenant: 'system',
    role: 'ops',
    permission: permissionCode,
    resource: 'resource',
    action: 'action',
    created_at: '2026-01-01T00:00:00Z',
  }
}

function attachPermissions({
  system = null,
  tenant = null,
}: {
  readonly system?: readonly string[] | null
  readonly tenant?: readonly string[] | null
}): void {
  attachSession(
    createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: { system, tenant },
    }),
  )
}

afterEach(() => {
  attachSession(createStepUpSession(AUTHENTICATED_SNAPSHOT))
})

function Harness({ tenant }: { readonly tenant?: string }) {
  const feedback = useWriteFeedback()
  return (
    <ServiceAccountRolesSection
      tenant={tenant}
      accountId={ACCOUNT_ID}
      accountName={ACCOUNT_NAME}
      feedback={feedback}
    />
  )
}

function renderTenant(
  overrides: Partial<AdminBackend>,
  tenant?: string,
  routes: typeof organizationAdminRoutes | null = organizationAdminRoutes,
  language: 'zh-CN' | 'en-US' = 'zh-CN',
) {
  const operations = createAdminOperations(makeAdminBackend(overrides))
  const result = renderWithProviders(
    <OrganizationAdminProvider
      tenant={TENANT}
      operations={operations}
      hasFeature={() => true}
      routes={routes ?? undefined}
    >
      <Harness tenant={tenant ?? TENANT} />
    </OrganizationAdminProvider>,
    { operations, language },
  )
  return { operations, ...result }
}

function renderPlatform(
  overrides: Partial<AdminBackend>,
  routes?: typeof adminRoutes,
) {
  const operations = createAdminOperations(makeAdminBackend(overrides))
  const harness = routes === undefined ? (
    <Harness />
  ) : (
    <AdminRouteTableProvider routes={routes}>
      <Harness />
    </AdminRouteTableProvider>
  )
  const result = renderWithProviders(harness, {
    operations,
  })
  return { operations, ...result }
}

describe('ServiceAccountRolesSection permission tiers', () => {
  it('tenant mode without role.read says so and reads no bindings', () => {
    attachPermissions({ tenant: [] })
    const listTenantAccountBindings = vi.fn(() => Promise.resolve([]))
    renderTenant({ listTenantAccountBindings })
    expect(
      screen.getByText(zhCN.serviceAccounts.roles.noRead),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('combobox', {
        name: zhCN.serviceAccounts.roles.roleLabel,
      }),
    ).toBeNull()
    expect(
      screen.queryByRole('button', { name: zhCN.serviceAccounts.roles.bind }),
    ).toBeNull()
    expect(
      screen.queryByRole('button', {
        name: zhCN.serviceAccounts.roles.unbind,
      }),
    ).toBeNull()
    expect(listTenantAccountBindings).not.toHaveBeenCalled()
  })

  it('tenant mode with role.read keeps the list read-only and reads no roles', async () => {
    attachPermissions({ tenant: ['authz.tenant.role.read'] })
    const listTenantRoles = vi.fn(() => Promise.resolve([]))
    renderTenant({
      listTenantAccountBindings: () =>
        Promise.resolve([tenantBinding('ops')]),
      listTenantRoles,
    })
    expect(await screen.findByText('ops')).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.serviceAccounts.roles.readOnly),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('combobox', {
        name: zhCN.serviceAccounts.roles.roleLabel,
      }),
    ).toBeNull()
    expect(
      screen.queryByRole('button', { name: zhCN.serviceAccounts.roles.bind }),
    ).toBeNull()
    expect(
      screen.queryByRole('button', { name: /解绑/ }),
    ).toBeNull()
    expect(listTenantRoles).not.toHaveBeenCalled()
  })

  it('tenant mode with role.manage renders the complete control set', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () =>
        Promise.resolve([tenantBinding('ops')]),
      listTenantGrants: () => Promise.resolve([]),
    })
    expect(await screen.findByText('ops')).toBeInTheDocument()
    expect(
      screen.getByRole('combobox', {
        name: zhCN.serviceAccounts.roles.roleLabel,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.serviceAccounts.roles.bind }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: fill(zhCN.serviceAccounts.roles.unbindAria, { role: 'ops' }),
      }),
    ).toBeInTheDocument()
  })

  it('platform mode reads the catalog only when the role tier is manage', async () => {
    attachPermissions({ system: [] })
    const listAccountBindings = vi.fn(() => Promise.resolve([]))
    const listGrants = vi.fn(() => Promise.resolve([]))
    const listPermissions = vi.fn(() => Promise.resolve([]))
    const listTenantGrants = vi.fn(() => Promise.resolve([]))
    const first = renderPlatform({
      listAccountBindings,
      listGrants,
      listPermissions,
      listTenantGrants,
    })
    expect(
      screen.getByText(zhCN.serviceAccounts.roles.noRead),
    ).toBeInTheDocument()
    expect(listAccountBindings).not.toHaveBeenCalled()
    expect(listPermissions).not.toHaveBeenCalled()
    first.unmount()

    attachPermissions({ system: ['authz.role.read'] })
    const second = renderPlatform({
      listAccountBindings: () => Promise.resolve([platformBinding('ops')]),
      listRoles: vi.fn(() => Promise.resolve([])),
      listPermissions,
    })
    expect(await screen.findAllByText('ops')).not.toHaveLength(0)
    expect(
      screen.getAllByText(zhCN.serviceAccounts.roles.readOnly),
    ).not.toHaveLength(0)
    expect(listPermissions).not.toHaveBeenCalled()
    second.unmount()

    attachPermissions({ system: ['authz.role.manage'] })
    const third = renderPlatform({
      listAccountBindings: () => Promise.resolve([platformBinding('ops')]),
      listRoles: vi.fn(() => Promise.resolve([])),
      listPermissions,
    })
    expect(
      screen.getByText(zhCN.serviceAccounts.roles.noRead),
    ).toBeInTheDocument()
    expect(listPermissions).not.toHaveBeenCalled()
    third.unmount()

    attachPermissions({
      system: ['authz.role.read', 'authz.role.manage'],
    })
    renderPlatform({
      listAccountBindings: () => Promise.resolve([platformBinding('ops')]),
      listRoles: () => Promise.resolve([platformRole('admin')]),
      listGrants,
      listPermissions,
      listTenantGrants,
    })
    await waitFor(() =>
      expect(
        screen.getAllByRole('combobox', {
          name: zhCN.serviceAccounts.roles.roleLabel,
        }),
      ).not.toHaveLength(0),
    )
    expect(listPermissions).toHaveBeenCalledTimes(1)
  })
})

describe('ServiceAccountRolesSection binding controls', () => {
  it('offers only unheld roles and says when every role is held', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    const user = userEvent.setup()
    const { unmount } = renderTenant({
      listTenantRoles: () =>
        Promise.resolve([tenantRole('admin'), tenantRole('ops')]),
      listTenantAccountBindings: () =>
        Promise.resolve([tenantBinding('ops')]),
      listTenantGrants: () => Promise.resolve([]),
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    expect(
      await screen.findByRole('option', { name: /^admin\b/ }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: /^ops\b/ })).toBeNull()
    unmount()

    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () =>
        Promise.resolve([tenantBinding('ops')]),
      listTenantGrants: () => Promise.resolve([]),
    })
    expect(
      await screen.findByText(zhCN.serviceAccounts.roles.allRolesBound),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('combobox', {
        name: zhCN.serviceAccounts.roles.roleLabel,
      }),
    ).toHaveAttribute('aria-disabled', 'true')
  })

  it('blocks a tenant bind whose grants leave the caller set or carry an empty code', async () => {
    attachPermissions({
      tenant: [
        'authz.tenant.role.read',
        'authz.tenant.role.manage',
        'settings.tenant.read',
      ],
    })
    const user = userEvent.setup()
    const bindTenantRole = vi.fn(() => Promise.resolve())
    const { unmount } = renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () =>
        Promise.resolve([tenantGrant('tenant.profile.write')]),
      bindTenantRole,
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    expect(
      await screen.findByText(zhCN.serviceAccounts.roles.escalationBlocked),
    ).toBeInTheDocument()
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    expect(bind).toHaveAttribute('aria-disabled', 'true')
    expect(bind).toHaveAccessibleDescription(
      zhCN.serviceAccounts.roles.escalationBlocked,
    )
    bind.focus()
    await user.keyboard('{Enter}')
    await user.click(bind)
    expect(bindTenantRole).not.toHaveBeenCalled()
    unmount()

    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () => Promise.resolve([tenantGrant('')]),
      bindTenantRole,
    })
    const secondSelect = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(secondSelect)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    expect(
      await screen.findByText(
        zhCN.serviceAccounts.roles.escalationUnconfirmed,
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.serviceAccounts.roles.bind }),
    ).toHaveAttribute('aria-disabled', 'true')
    expect(bindTenantRole).not.toHaveBeenCalled()
  })

  it('keeps a tenant bind unavailable while grants read or fail, and allows an in-set bind', async () => {
    attachPermissions({
      tenant: [
        'authz.tenant.role.read',
        'authz.tenant.role.manage',
        'settings.tenant.read',
      ],
    })
    const user = userEvent.setup()
    let resolveGrants!: (grants: readonly AdminTenantGrant[]) => void
    const grants = new Promise<readonly AdminTenantGrant[]>((resolve) => {
      resolveGrants = resolve
    })
    const bindTenantRole = vi.fn(() => Promise.resolve())
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () => grants,
      bindTenantRole,
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    expect(
      await screen.findByText(zhCN.serviceAccounts.roles.escalationChecking),
    ).toBeInTheDocument()
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    expect(bind).toHaveAttribute('aria-disabled', 'true')
    await user.click(bind)
    expect(bindTenantRole).not.toHaveBeenCalled()
    await act(async () => {
      resolveGrants([tenantGrant('settings.tenant.read')])
    })
    await waitFor(() =>
      expect(
        screen.queryByText(zhCN.serviceAccounts.roles.escalationChecking),
      ).toBeNull(),
    )
    expect(bind).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(bind)
    await waitForCondition(() => {
      expect(bindTenantRole).toHaveBeenCalledWith({
        tenant: TENANT,
        account: ACCOUNT_ID,
        role: 'ops',
      })
    })
    expect(
      await screen.findByText(
        fill(zhCN.serviceAccounts.roles.bindSaved, {
          account: ACCOUNT_NAME,
          role: 'ops',
        }),
      ),
    ).toBeInTheDocument()
  })

  it('keeps a tenant bind unavailable when the grants read fails', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    const user = userEvent.setup()
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () =>
        Promise.reject({ status: 503, code: 'client.http.503' }),
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    expect(
      await screen.findByText(zhCN.serviceAccounts.roles.escalationFailed),
    ).toBeInTheDocument()
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    expect(bind).toHaveAttribute('aria-disabled', 'true')
    expect(bind).toHaveAccessibleDescription(
      zhCN.serviceAccounts.roles.escalationFailed,
    )
    expect(
      screen.getByRole('button', {
        name: zhCN.serviceAccounts.roles.escalationRetry,
      }),
    ).toBeInTheDocument()
  })

  it('reads platform grants after selecting a role and binds a harmless role directly', async () => {
    attachPermissions({
      system: ['authz.role.read', 'authz.role.manage'],
    })
    const user = userEvent.setup()
    const listGrants = vi.fn(() => Promise.resolve([]))
    const listPermissions = vi.fn(() => Promise.resolve([]))
    const listTenantGrants = vi.fn(() => Promise.resolve([]))
    const bindRole = vi.fn(() => Promise.resolve())
    renderPlatform({
      listRoles: () => Promise.resolve([platformRole('ops')]),
      listAccountBindings: () => Promise.resolve([]),
      bindRole,
      listGrants,
      listPermissions,
      listTenantGrants,
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    await waitFor(() =>
      expect(listGrants).toHaveBeenCalledWith('system', 'ops'),
    )
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    await waitFor(() =>
      expect(bind).not.toHaveAttribute('aria-disabled', 'true'),
    )
    await user.click(bind)
    await waitForCondition(() => {
      expect(bindRole).toHaveBeenCalledWith({
        tenant: 'system',
        account: ACCOUNT_ID,
        role: 'ops',
      })
    })
    expect(listPermissions).toHaveBeenCalled()
    expect(listTenantGrants).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(
      await screen.findByText(
        fill(zhCN.serviceAccounts.roles.bindSaved, {
          account: ACCOUNT_NAME,
          role: 'ops',
        }),
      ),
    ).toBeInTheDocument()
  })

  it('confirms binding a role whose grants include a dangerous permission in platform mode', async () => {
    attachPermissions({
      system: ['authz.role.read', 'authz.role.manage'],
    })
    const user = userEvent.setup()
    const bindRole = vi.fn(() => Promise.resolve())
    renderPlatform({
      listRoles: () => Promise.resolve([platformRole('ops')]),
      listAccountBindings: () => Promise.resolve([]),
      listGrants: () =>
        Promise.resolve([platformGrant('authz.role.manage')]),
      listPermissions: () =>
        Promise.resolve([permission('authz.role.manage', 'Manage roles', true)]),
      bindRole,
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    await waitFor(() =>
      expect(bind).not.toHaveAttribute('aria-disabled', 'true'),
    )
    await user.click(bind)
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.roles.dangerous.title, { role: 'ops' }),
    })
    expect(dialog).toHaveTextContent(
      fill(zhCN.serviceAccounts.roles.dangerous.message, {
        account: ACCOUNT_NAME,
        permissions: fill(zhCN.serviceAccounts.roles.dangerous.item, {
          label: 'Manage roles',
          permission: 'authz.role.manage',
        }),
      }),
    )
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.serviceAccounts.roles.dangerous.confirmLabel,
    })
    expect(confirm).toHaveClass(buttonClasses.colorPrimary)
    expect(confirm).not.toHaveClass(buttonClasses.colorError)
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    expect(bindRole).not.toHaveBeenCalled()
    await user.click(bind)
    const again = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.roles.dangerous.title, { role: 'ops' }),
    })
    await user.click(
      within(again).getByRole('button', {
        name: zhCN.serviceAccounts.roles.dangerous.confirmLabel,
      }),
    )
    await waitForCondition(() => {
      expect(bindRole).toHaveBeenCalledTimes(1)
    })
    expect(bindRole).toHaveBeenCalledWith({
      tenant: 'system',
      account: ACCOUNT_ID,
      role: 'ops',
    })
  })

  it('renders a platform bind refusal through the error whitelist', async () => {
    attachPermissions({
      system: ['authz.role.read', 'authz.role.manage'],
    })
    const user = userEvent.setup()
    renderPlatform({
      listRoles: () => Promise.resolve([platformRole('ops')]),
      listAccountBindings: () => Promise.resolve([]),
      bindRole: () =>
        Promise.reject({
          status: 400,
          code: 'authz.bad_request',
          message: 'refused',
        }),
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    await user.click(
      screen.getByRole('button', { name: zhCN.serviceAccounts.roles.bind }),
    )
    expect(
      await screen.findByText(zhCN.errors.authz.bad_request),
    ).toBeInTheDocument()
    expect(screen.queryByText(zhCN.errors.unknown)).toBeNull()
  })

  it('confirms binding a role whose tenant grants include a dangerous permission', async () => {
    attachPermissions({
      tenant: [
        'authz.tenant.role.read',
        'authz.tenant.role.manage',
        'settings.tenant.read',
      ],
    })
    const user = userEvent.setup()
    const bindTenantRole = vi.fn(() => Promise.resolve())
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () =>
        Promise.resolve([
          tenantGrant('authz.tenant.role.manage'),
          tenantGrant('settings.tenant.read'),
        ]),
      listTenantPermissions: () =>
        Promise.resolve([
          permission('settings.tenant.read', 'Read settings', false),
          permission('authz.tenant.role.manage', 'Manage roles', true),
        ]),
      bindTenantRole,
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    await waitFor(() =>
      expect(bind).not.toHaveAttribute('aria-disabled', 'true'),
    )
    await user.click(bind)
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.roles.dangerous.title, { role: 'ops' }),
    })
    expect(dialog).toHaveTextContent(
      fill(zhCN.serviceAccounts.roles.dangerous.message, {
        account: ACCOUNT_NAME,
        permissions: fill(zhCN.serviceAccounts.roles.dangerous.item, {
          label: 'Manage roles',
          permission: 'authz.tenant.role.manage',
        }),
      }),
    )
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.serviceAccounts.roles.dangerous.confirmLabel,
    })
    expect(confirm).toHaveClass(buttonClasses.colorPrimary)
    expect(confirm).not.toHaveClass(buttonClasses.colorError)
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    expect(bindTenantRole).not.toHaveBeenCalled()
    expect(select).toHaveTextContent('ops')
    await user.click(bind)
    const again = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.roles.dangerous.title, { role: 'ops' }),
    })
    await user.click(
      within(again).getByRole('button', {
        name: zhCN.serviceAccounts.roles.dangerous.confirmLabel,
      }),
    )
    await waitForCondition(() => {
      expect(bindTenantRole).toHaveBeenCalledTimes(1)
    })
    expect(bindTenantRole).toHaveBeenCalledWith({
      tenant: TENANT,
      account: ACCOUNT_ID,
      role: 'ops',
    })
  })

  it('binds directly when no granted permission is dangerous, even for a role named tenant-admin', async () => {
    attachPermissions({
      tenant: [
        'authz.tenant.role.read',
        'authz.tenant.role.manage',
        'settings.tenant.read',
      ],
    })
    const user = userEvent.setup()
    const bindTenantRole = vi.fn(() => Promise.resolve())
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('tenant-admin')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () =>
        Promise.resolve([tenantGrant('settings.tenant.read')]),
      listTenantPermissions: () =>
        Promise.resolve([
          permission('authz.tenant.role.manage', 'Manage roles', true),
        ]),
      bindTenantRole,
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^tenant-admin\b/ }))
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    await waitFor(() =>
      expect(bind).not.toHaveAttribute('aria-disabled', 'true'),
    )
    await user.click(bind)
    await waitForCondition(() => {
      expect(bindTenantRole).toHaveBeenCalledTimes(1)
    })
    expect(
      screen.queryByRole('dialog', {
        name: fill(zhCN.serviceAccounts.roles.dangerous.title, {
          role: 'tenant-admin',
        }),
      }),
    ).not.toBeInTheDocument()
  })

  it('writes only the permission code when the dangerous catalog entry has no readable name', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    const user = userEvent.setup()
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () =>
        Promise.resolve([tenantGrant('authz.tenant.role.manage')]),
      listTenantPermissions: () =>
        Promise.resolve([
          permission('authz.tenant.role.manage', '', true),
        ]),
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    await waitFor(() =>
      expect(bind).not.toHaveAttribute('aria-disabled', 'true'),
    )
    await user.click(bind)
    const dialog = await screen.findByRole('dialog', {
      name: fill(zhCN.serviceAccounts.roles.dangerous.title, { role: 'ops' }),
    })
    expect(dialog).toHaveTextContent(
      fill(zhCN.serviceAccounts.roles.dangerous.message, {
        account: ACCOUNT_NAME,
        permissions: 'authz.tenant.role.manage',
      }),
    )
  })

  it('keeps the bind unavailable while the catalog reads or fails and retries only the failed catalog read', async () => {
    attachPermissions({
      tenant: [
        'authz.tenant.role.read',
        'authz.tenant.role.manage',
        'settings.tenant.read',
      ],
    })
    const user = userEvent.setup()
    let resolveCatalog!: (rows: readonly AdminPermission[]) => void
    const catalog = new Promise<readonly AdminPermission[]>((resolve) => {
      resolveCatalog = resolve
    })
    const first = renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () =>
        Promise.resolve([tenantGrant('settings.tenant.read')]),
      listTenantPermissions: () => catalog,
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    expect(
      await screen.findByText(zhCN.serviceAccounts.roles.escalationChecking),
    ).toBeInTheDocument()
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    expect(bind).toHaveAttribute('aria-disabled', 'true')
    expect(bind).toHaveAccessibleDescription(
      zhCN.serviceAccounts.roles.escalationChecking,
    )
    await act(async () => {
      resolveCatalog([])
    })
    await waitFor(() =>
      expect(bind).not.toHaveAttribute('aria-disabled', 'true'),
    )
    first.unmount()

    let attempts = 0
    const listTenantPermissions = vi.fn(() => {
      attempts += 1
      return attempts === 1
        ? Promise.reject({ status: 503, code: 'client.http.503' })
        : Promise.resolve([])
    })
    const listTenantGrants = vi.fn(() =>
      Promise.resolve([tenantGrant('settings.tenant.read')]),
    )
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants,
      listTenantPermissions,
    })
    const secondSelect = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(secondSelect)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    expect(
      await screen.findByText(zhCN.serviceAccounts.roles.escalationFailed),
    ).toBeInTheDocument()
    const failedBind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    expect(failedBind).toHaveAttribute('aria-disabled', 'true')
    expect(failedBind).toHaveAccessibleDescription(
      zhCN.serviceAccounts.roles.escalationFailed,
    )
    await user.click(
      screen.getByRole('button', {
        name: zhCN.serviceAccounts.roles.escalationRetry,
      }),
    )
    await waitFor(() => expect(listTenantPermissions).toHaveBeenCalledTimes(2))
    await waitFor(() =>
      expect(failedBind).not.toHaveAttribute('aria-disabled', 'true'),
    )
    expect(listTenantGrants).toHaveBeenCalledTimes(1)
  })

  it('asks once before unbinding and names the role and account', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    const user = userEvent.setup()
    const unbindTenantRole = vi.fn(() => Promise.resolve())
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () =>
        Promise.resolve([tenantBinding('ops')]),
      listTenantGrants: () => Promise.resolve([]),
      unbindTenantRole,
    })
    const unbind = await screen.findByRole('button', {
      name: fill(zhCN.serviceAccounts.roles.unbindAria, { role: 'ops' }),
    })
    await user.click(unbind)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.roles.unbindTitle,
    })
    expect(dialog).toHaveTextContent(
      fill(zhCN.serviceAccounts.roles.unbindMessage, {
        role: 'ops',
        account: ACCOUNT_NAME,
      }),
    )
    expect(unbindTenantRole).not.toHaveBeenCalled()
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', {
          name: zhCN.serviceAccounts.roles.unbindTitle,
        }),
      ).toBeNull(),
    )
    expect(unbindTenantRole).not.toHaveBeenCalled()

    await user.click(unbind)
    const again = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.roles.unbindTitle,
    })
    const confirm = within(again).getByRole('button', {
      name: zhCN.serviceAccounts.roles.unbindConfirm,
    })
    expect(confirm).toHaveClass(buttonClasses.colorError)
    expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
    await user.click(confirm)
    await waitForCondition(() => {
      expect(unbindTenantRole).toHaveBeenCalledWith({
        tenant: TENANT,
        account: ACCOUNT_ID,
        role: 'ops',
      })
    })
    expect(unbindTenantRole).toHaveBeenCalledTimes(1)
    expect(
      await screen.findByText(
        fill(zhCN.serviceAccounts.roles.bindRemoved, {
          account: ACCOUNT_NAME,
          role: 'ops',
        }),
      ),
    ).toBeInTheDocument()
  })
})



describe('ServiceAccountRolesSection write-entry focus', () => {
  it('keeps focus on the bind control through its write and after it settles', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    const user = userEvent.setup()
    let resolveBind!: () => void
    const bindTenantRole = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveBind = resolve
        }),
    )
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () => Promise.resolve([]),
      bindTenantRole,
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    const bind = screen.getByRole('button', {
      name: zhCN.serviceAccounts.roles.bind,
    })
    await user.click(bind)
    await waitFor(() =>
      expect(within(bind).getByRole('progressbar')).toBeInTheDocument(),
    )
    expect(bind).toHaveFocus()
    await act(async () => {
      resolveBind()
    })
    await waitFor(() =>
      expect(within(bind).queryByRole('progressbar')).not.toBeInTheDocument(),
    )
    await waitFor(() => expect(bind).toHaveFocus())
  })

  it('describes each role in the dropdown and warns when the selected role grants nothing', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    const user = userEvent.setup()
    renderTenant({
      listTenantRoles: () =>
        Promise.resolve([
          tenantRole('ops', {
            description: '运维操作',
            permission_count: 3,
          }),
          tenantRole('support', {
            description: '支持',
            permission_count: 0,
            builtin: true,
          }),
        ]),
      listTenantAccountBindings: () => Promise.resolve([]),
      listTenantGrants: () => Promise.resolve([]),
    })
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    const opsOption = await screen.findByRole('option', { name: /^ops\b/ })
    expect(opsOption).toHaveTextContent('运维操作')
    expect(opsOption).toHaveTextContent(
      zhCN.serviceAccounts.roles.permissionCount_other.replace(
        '{{count}}',
        '3',
      ),
    )
    expect(opsOption).toHaveAccessibleName(/运维操作/)
    const supportOption = await screen.findByRole('option', {
      name: /^support\b/,
    })
    expect(supportOption).toHaveTextContent('支持')
    expect(supportOption).toHaveTextContent(
      zhCN.serviceAccounts.roles.noPermission,
    )
    expect(supportOption).toHaveTextContent(
      zhCN.serviceAccounts.roles.builtin,
    )
    expect(supportOption).toHaveAccessibleName(
      new RegExp(zhCN.serviceAccounts.roles.noPermission),
    )
    await user.click(supportOption)
    expect(select).toHaveTextContent('support')
    expect(select).not.toHaveTextContent('支持')
    const hint = await screen.findByText(
      new RegExp(zhCN.serviceAccounts.roles.emptyRoleHint),
    )
    expect(hint).toHaveTextContent(
      fill(zhCN.serviceAccounts.roles.emptyRoleHint, {}),
    )
    expect(
      (select.getAttribute('aria-describedby') ?? '').split(' '),
    ).toContain(hint.id)
    expect(
      screen.getByRole('link', {
        name: zhCN.serviceAccounts.roles.rolesPageLink,
      }),
    ).toHaveAttribute('href', '/roles')
    expect(
      screen.getByRole('button', { name: zhCN.serviceAccounts.roles.bind }),
    ).not.toHaveAttribute('aria-disabled', 'true')

    await user.click(select)
    await user.click(await screen.findByRole('option', { name: /^ops\b/ }))
    await waitFor(() =>
      expect(
        screen.queryByText(
          new RegExp(zhCN.serviceAccounts.roles.emptyRoleHint),
        ),
      ).toBeNull(),
    )
    expect(select).not.toHaveAttribute('aria-describedby')
    expect(select).toHaveTextContent('ops')
  })

  it.each([
    {
      language: 'zh-CN',
      description: '运维操作。',
      permissionCount: 0,
      expected: `运维操作 · ${zhCN.serviceAccounts.roles.noPermission}`,
    },
    {
      language: 'en-US',
      description: 'Operates the service.',
      permissionCount: 2,
      expected: `Operates the service · ${enUS.serviceAccounts.roles.permissionCount_other.replace('{{count}}', '2')}`,
    },
  ] as const)(
    'does not keep a full stop before the separator in a role description ($language)',
    async ({ language, description, permissionCount, expected }) => {
      attachPermissions({
        tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
      })
      const user = userEvent.setup()
      renderTenant(
        {
          listTenantRoles: () =>
            Promise.resolve([
              tenantRole('ops', {
                description,
                permission_count: permissionCount,
              }),
            ]),
          listTenantAccountBindings: () => Promise.resolve([]),
          listTenantGrants: () => Promise.resolve([]),
        },
        TENANT,
        organizationAdminRoutes,
        language,
      )
      const roleLabel =
        language === 'zh-CN'
          ? zhCN.serviceAccounts.roles.roleLabel
          : enUS.serviceAccounts.roles.roleLabel
      const select = await screen.findByRole('combobox', { name: roleLabel })
      await user.click(select)
      const option = await screen.findByRole('option', { name: /^ops/ })
      expect(within(option).getByText(expected)).toBeInTheDocument()
      expect(option.textContent).not.toContain('。 ·')
      expect(option.textContent).not.toContain('. ·')
    },
  )

  it('shows the empty role hint without a link when the roles page route is absent', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    const user = userEvent.setup()
    renderTenant(
      {
        listTenantRoles: () =>
          Promise.resolve([tenantRole('support', { permission_count: 0 })]),
        listTenantAccountBindings: () => Promise.resolve([]),
        listTenantGrants: () => Promise.resolve([]),
      },
      TENANT,
      null,
    )
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(
      await screen.findByRole('option', { name: /^support\b/ }),
    )
    expect(
      await screen.findByText(
        new RegExp(zhCN.serviceAccounts.roles.emptyRoleHint),
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('link', {
        name: zhCN.serviceAccounts.roles.rolesPageLink,
      }),
    ).toBeNull()
  })

  it('links a platform empty role hint to the platform permissions page when routed', async () => {
    attachPermissions({
      system: ['authz.role.read', 'authz.role.manage'],
    })
    const user = userEvent.setup()
    renderPlatform(
      {
        listRoles: () =>
          Promise.resolve([platformRole('support', { permission_count: 0 })]),
        listAccountBindings: () => Promise.resolve([]),
      },
      adminRoutes,
    )
    const select = await screen.findByRole('combobox', {
      name: zhCN.serviceAccounts.roles.roleLabel,
    })
    await user.click(select)
    await user.click(
      await screen.findByRole('option', { name: /^support\b/ }),
    )
    expect(
      await screen.findByText(
        new RegExp(zhCN.serviceAccounts.roles.emptyRoleHint),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('link', {
        name: zhCN.serviceAccounts.roles.rolesPageLink,
      }),
    ).toHaveAttribute('href', '/permissions')
  })

  it('moves focus to the next unbind control when an unbind lands', async () => {
    attachPermissions({
      tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
    })
    const user = userEvent.setup()
    let bindings = [tenantBinding('ops'), tenantBinding('admin')]
    renderTenant({
      listTenantRoles: () => Promise.resolve([tenantRole('ops')]),
      listTenantAccountBindings: () => Promise.resolve([...bindings]),
      listTenantGrants: () => Promise.resolve([]),
      unbindTenantRole: (input) => {
        bindings = bindings.filter((binding) => binding.role !== input.role)
        return Promise.resolve()
      },
    })
    const unbindOps = await screen.findByRole('button', {
      name: fill(zhCN.serviceAccounts.roles.unbindAria, { role: 'ops' }),
    })
    const unbindAdmin = screen.getByRole('button', {
      name: fill(zhCN.serviceAccounts.roles.unbindAria, { role: 'admin' }),
    })
    await user.click(unbindOps)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.serviceAccounts.roles.unbindTitle,
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.serviceAccounts.roles.unbindConfirm,
      }),
    )
    await waitFor(() => expect(unbindAdmin).toHaveFocus())
  })
})
