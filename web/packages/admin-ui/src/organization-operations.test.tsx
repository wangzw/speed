import { useState } from 'react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it } from 'vitest'
import {
  act,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { attachSession, evictTenantQueries } from '@speed/auth-core'
import { OrganizationAdminProvider } from './OrganizationAdminProvider.js'
import {
  OrganizationPermissionsPage,
  OrganizationSettingsPage,
} from './organization-pages.js'
import {
  useOrganizationAdminOperations,
  organizationAdminOperations,
} from './organization-operations.js'
import { organizationAdminRoutes } from './organization-routes.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  ANONYMOUS_SNAPSHOT,
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import { bindAdminRequest } from '../test-utils/request-rig.js'
import type { ObservedCall } from '../test-utils/request-rig.js'
import { profileFixture, serviceSecretFixture } from '../test-utils/operations.js'
import type {
  AdminInvitation,
  AdminInvitationPage,
  AdminMember,
  AdminMemberPage,
  AdminRole,
} from './operations.js'

const TENANT = 'acme'

const PREVIOUS_OWNER: AdminMember = {
  tenant: TENANT,
  account: 'acc-1',
  display_name: 'Ada Lovelace',
  username: 'ada',
  active: true,
  joined_at: '2026-01-01T00:00:00Z',
  roles: ['tenant-admin'],
  source: 'admin',
  sso_exempt: false,
}

const NEW_OWNER: AdminMember = {
  ...PREVIOUS_OWNER,
  account: 'acc-2',
  display_name: 'Bob Stone',
  username: 'bob',
}

function readResponder(call: ObservedCall): unknown {
  if (call.path === `/api/v1/tenants/${TENANT}/settings`) {
    return { settings: [], writable: true, read_only_reason: '' }
  }
  if (call.path === `/api/v1/tenants/${TENANT}/roles`) {
    return { roles: [] }
  }
  if (call.path === `/api/v1/tenants/${TENANT}/permissions`) {
    return { permissions: [] }
  }
  if (call.path === `/api/v1/tenants/${TENANT}/roles/tenant-admin/grants`) {
    return { grants: [] }
  }
  if (call.path === `/api/v1/tenants/${TENANT}/roles/tenant-admin/bindings`) {
    return { bindings: [], next_cursor: '' }
  }
  if (call.path === `/api/v1/tenants/${TENANT}/bindings`) {
    return { bindings: [] }
  }
  throw new Error(`unexpected request: ${call.method} ${call.path}`)
}

describe('the tenant operations address only tenant-addressed endpoints', () => {
  it('reads each surface at the tenant paths and no platform path', async () => {
    const calls = bindAdminRequest(readResponder)
    function ReadProbe() {
      const operations = useOrganizationAdminOperations()
      const settings = operations.useTenantSettingsList(TENANT)
      const roles = operations.useTenantRoles(TENANT)
      const permissions = operations.useTenantPermissions(TENANT)
      const grants = operations.useTenantGrants(TENANT, 'tenant-admin')
      const roleBindings = operations.useTenantRoleBindings(
        TENANT,
        'tenant-admin',
        { limit: 50 },
      )
      const bindings = operations.useTenantBindings(TENANT)
      const settled = [
        settings,
        roles,
        permissions,
        grants,
        roleBindings,
        bindings,
      ].every((read) => read.isSuccess)
      return <p>{settled ? 'settled' : 'loading'}</p>
    }
    renderWithProviders(<ReadProbe />)
    expect(await screen.findByText('settled')).toBeInTheDocument()
    expect(calls.map((call) => call.path).sort()).toEqual(
      [
        `/api/v1/tenants/${TENANT}/bindings`,
        `/api/v1/tenants/${TENANT}/permissions`,
        `/api/v1/tenants/${TENANT}/roles`,
        `/api/v1/tenants/${TENANT}/roles/tenant-admin/bindings`,
        `/api/v1/tenants/${TENANT}/roles/tenant-admin/grants`,
        `/api/v1/tenants/${TENANT}/settings`,
      ].sort(),
    )
    for (const call of calls) {
      expect(call.path.startsWith(`/api/v1/tenants/${TENANT}/`)).toBe(true)
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
  })

  it('sends the issue role and resends on the invitation route', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(
      (call) => {
        if (
          call.method === 'POST' &&
          call.path === `/api/v1/tenants/${TENANT}/invitations`
        ) {
          return {}
        }
        if (
          call.method === 'POST' &&
          call.path === `/api/v1/tenants/${TENANT}/invitations/inv-1/resend`
        ) {
          return {}
        }
        throw new Error(`unexpected request: ${call.method} ${call.path}`)
      },
      { recordBody: true },
    )
    function InvitationWrites() {
      const issue = organizationAdminOperations.useIssueInvitation()
      const resend = organizationAdminOperations.useResendInvitation()
      return (
        <>
          <button
            type="button"
            onClick={() =>
              issue.mutate({
                tenant: TENANT,
                email: 'a@b.co',
                expiresAt: undefined,
                role: 'tenant-operator',
              })
            }
          >
            issueRole
          </button>
          <button
            type="button"
            onClick={() => resend.mutate({ tenant: TENANT, id: 'inv-1' })}
          >
            resend
          </button>
        </>
      )
    }
    renderWithProviders(<InvitationWrites />)

    await user.click(screen.getByRole('button', { name: 'issueRole' }))
    await user.click(screen.getByRole('button', { name: 'resend' }))
    await waitFor(() => {
      expect(calls).toContainEqual({
        method: 'POST',
        path: `/api/v1/tenants/${TENANT}/invitations`,
        query: undefined,
        body: expect.objectContaining({ role: 'tenant-operator' }),
      })
      expect(calls).toContainEqual({
        method: 'POST',
        path: `/api/v1/tenants/${TENANT}/invitations/inv-1/resend`,
        query: undefined,
        body: undefined,
      })
    })
  })

  it('writes and removes a tenant setting at the tenant paths', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (
        (call.method === 'PUT' || call.method === 'DELETE') &&
        call.path === `/api/v1/tenants/${TENANT}/settings/app/mode`
      ) {
        return undefined
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    function WriteProbe() {
      const operations = useOrganizationAdminOperations()
      const write = operations.useTenantSettingsWrite()
      const remove = operations.useTenantSettingsRemove()
      return (
        <div>
          <button
            type="button"
            onClick={() =>
              write.mutate({
                tenant: TENANT,
                namespace: 'app',
                key: 'mode',
                value: 'on',
              })
            }
          >
            write
          </button>
          <button
            type="button"
            onClick={() =>
              remove.mutate({
                tenant: TENANT,
                namespace: 'app',
                key: 'mode',
              })
            }
          >
            remove
          </button>
        </div>
      )
    }
    renderWithProviders(<WriteProbe />)
    await user.click(screen.getByRole('button', { name: 'write' }))
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'PUT',
        path: `/api/v1/tenants/${TENANT}/settings/app/mode`,
      }),
    )
    await user.click(screen.getByRole('button', { name: 'remove' }))
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'DELETE',
        path: `/api/v1/tenants/${TENANT}/settings/app/mode`,
      }),
    )
    for (const call of calls) {
      expect(call.path.startsWith(`/api/v1/tenants/${TENANT}/`)).toBe(true)
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
  })

  it('writes a role description without the legacy description key', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(
      (call) => {
        if (
          call.method === 'PUT' &&
          call.path === `/api/v1/tenants/${TENANT}/roles/ops`
        ) {
          return undefined
        }
        throw new Error(`unexpected request: ${call.method} ${call.path}`)
      },
      { recordBody: true },
    )
    function WriteProbe() {
      const operations = useOrganizationAdminOperations()
      const write = operations.useTenantWriteRole()
      return (
        <button
          type="button"
          onClick={() =>
            write.mutate({
              tenant: TENANT,
              role: 'ops',
              description: 'Runs the operations.',
            })
          }
        >
          write
        </button>
      )
    }
    renderWithProviders(<WriteProbe />)
    await user.click(screen.getByRole('button', { name: 'write' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'PUT',
      path: `/api/v1/tenants/${TENANT}/roles/ops`,
      query: undefined,
      body: { description: 'Runs the operations.' },
    })
    expect(calls[0]?.body).not.toHaveProperty('description_key')
  })
})

describe('the tenant operations key their reads by tenant', () => {
  function rolesResponder(call: ObservedCall): unknown {
    if (call.path.endsWith('/roles')) {
      return { roles: [] }
    }
    throw new Error(`unexpected request: ${call.method} ${call.path}`)
  }

  function KeyProbe() {
    const [tenant, setTenant] = useState('acme')
    const operations = useOrganizationAdminOperations()
    const roles = operations.useTenantRoles(tenant)
    return (
      <div>
        <p>{roles.isSuccess ? `roles:${tenant}` : `pending:${tenant}`}</p>
        <button type="button" onClick={() => setTenant('globex')}>
          switch
        </button>
      </div>
    )
  }

  it('builds a different key for a switched tenant and evicts only the departed one', async () => {
    const user = userEvent.setup()
    bindAdminRequest(rolesResponder)
    const { queryClient } = renderWithProviders(<KeyProbe />)
    expect(await screen.findByText('roles:acme')).toBeInTheDocument()
    await waitFor(() =>
      expect(
        queryClient.getQueryData(['acme', '/api/v1/tenants/acme/roles']),
      ).toEqual({ roles: [] }),
    )

    await user.click(screen.getByRole('button', { name: 'switch' }))
    expect(await screen.findByText('roles:globex')).toBeInTheDocument()
    await waitFor(() =>
      expect(
        queryClient.getQueryData(['globex', '/api/v1/tenants/globex/roles']),
      ).toEqual({ roles: [] }),
    )
    expect(
      queryClient.getQueryData(['acme', '/api/v1/tenants/acme/roles']),
    ).toEqual({ roles: [] })

    evictTenantQueries(queryClient, 'acme')
    expect(
      queryClient.getQueryData(['acme', '/api/v1/tenants/acme/roles']),
    ).toBeUndefined()
    expect(
      queryClient.getQueryData(['globex', '/api/v1/tenants/globex/roles']),
    ).toEqual({ roles: [] })
  })
})

describe('the inherited invitation, member and SSO reads key by tenant', () => {
  function inheritedReadsResponder(call: ObservedCall): unknown {
    if (call.path.endsWith('/sso/providers/idp-1')) {
      return { provider: { id: 'idp-1' } }
    }
    if (call.path.endsWith('/sso/providers')) {
      return { providers: [] }
    }
    if (call.path.endsWith('/invitations')) {
      return { invitations: [], next_cursor: '' }
    }
    if (call.path.endsWith('/members')) {
      return { members: [] }
    }
    throw new Error(`unexpected request: ${call.method} ${call.path}`)
  }

  function KeyProbe() {
    const [tenant, setTenant] = useState('acme')
    const operations = useOrganizationAdminOperations()
    const invitations = operations.useInvitations(tenant)
    const members = operations.useMembers(tenant)
    const providers = operations.useSsoProviders(tenant)
    const provider = operations.useSsoProvider({ tenant, id: 'idp-1' })
    const settled =
      invitations.isSuccess &&
      members.isSuccess &&
      providers.isSuccess &&
      provider.isSuccess
    return (
      <div>
        <p>{settled ? `settled:${tenant}` : `pending:${tenant}`}</p>
        <button type="button" onClick={() => setTenant('globex')}>
          switch
        </button>
      </div>
    )
  }

  it('prefixes each read with the tenant and evicts only the departed one', async () => {
    const user = userEvent.setup()
    bindAdminRequest(inheritedReadsResponder)
    const { queryClient } = renderWithProviders(<KeyProbe />)
    expect(await screen.findByText('settled:acme')).toBeInTheDocument()

    const acmeKeys = [
      ['acme', '/api/v1/tenants/acme/invitations'],
      ['acme', '/api/v1/tenants/acme/members'],
      ['acme', '/api/v1/tenants/acme/sso/providers'],
      ['acme', '/api/v1/tenants/acme/sso/providers/idp-1'],
    ] as const
    await waitFor(() => {
      for (const key of acmeKeys) {
        expect(queryClient.getQueryData(key)).toBeDefined()
      }
    })
    for (const bare of [
      '/api/v1/tenants/acme/invitations',
      '/api/v1/tenants/acme/members',
      '/api/v1/tenants/acme/sso/providers',
      '/api/v1/tenants/acme/sso/providers/idp-1',
    ]) {
      expect(queryClient.getQueryData([bare]), bare).toBeUndefined()
    }

    await user.click(screen.getByRole('button', { name: 'switch' }))
    expect(await screen.findByText('settled:globex')).toBeInTheDocument()

    const globexKeys = [
      ['globex', '/api/v1/tenants/globex/invitations'],
      ['globex', '/api/v1/tenants/globex/members'],
      ['globex', '/api/v1/tenants/globex/sso/providers'],
      ['globex', '/api/v1/tenants/globex/sso/providers/idp-1'],
    ] as const
    await waitFor(() => {
      for (const key of globexKeys) {
        expect(queryClient.getQueryData(key)).toBeDefined()
      }
    })

    evictTenantQueries(queryClient, 'acme')
    for (const key of acmeKeys) {
      expect(queryClient.getQueryData(key), String(key)).toBeUndefined()
    }
    for (const key of globexKeys) {
      expect(queryClient.getQueryData(key), String(key)).toBeDefined()
    }
  })
})

describe('the organization declarations for roles, settings and profile', () => {
  it('carries the tenant-domain permission and feature codes', () => {
    expect(organizationAdminRoutes.map((route) => route.id)).toEqual([
      'organization-profile',
      'organization-invitations',
      'organization-sso',
      'organization-roles',
      'organization-settings',
      'organization-service-accounts',
    ])
    expect(organizationAdminRoutes.map((route) => route.path)).toEqual([
      '/profile',
      '/invitations',
      '/sso',
      '/roles',
      '/settings',
      '/service-accounts',
    ])
    const roles = organizationAdminRoutes.find(
      (route) => route.id === 'organization-roles',
    )
    expect(roles?.permission).toBe('authz.tenant.role.read')
    expect(roles?.requires).toEqual(['authz.tenantadmin', 'authn.admin'])
    const settings = organizationAdminRoutes.find(
      (route) => route.id === 'organization-settings',
    )
    expect(settings?.permission).toBe('settings.tenant.read')
    expect(settings?.requires).toEqual(['settings.tenantadmin'])
    const profile = organizationAdminRoutes.find(
      (route) => route.id === 'organization-profile',
    )
    expect(profile?.permission).toBe('tenant.profile.read')
    expect(profile?.requires).toEqual(['tenant.profile'])
    const serviceAccounts = organizationAdminRoutes.find(
      (route) => route.id === 'organization-service-accounts',
    )
    expect(serviceAccounts?.permission).toBe('authn.tenant.client.manage')
    expect(serviceAccounts?.requires).toEqual(['authn.serviceaccount'])
    for (const route of organizationAdminRoutes) {
      expect(route.requires).not.toContain('tenant.admin')
    }
  })
})

describe('the organization settings wrapper', () => {
  const SETTING = {
    key: 'tenant.admission.require-mfa',
    title: 'Require multi-factor authentication',
    description: 'Members must sign in with a second factor.',
    type: 'bool',
    control: 'switch',
    danger: 'critical',
    effect: 'immediate',
    tenant_access: 'read-write',
    effective_value: 'false',
    platform_value: 'false',
    tenant_value: 'false',
    locked_by_platform: false,
    has_row: false,
    source: 'default',
  } as const

  it('pins the page to the current tenant and reads no platform settings', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === `/api/v1/tenants/${TENANT}/settings`) {
        return {
          settings: [SETTING],
          writable: true,
          read_only_reason: '',
        }
      }
      if (call.path === '/api/v1/auth/factors') {
        return { factors: [] }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    renderWithProviders(
      <OrganizationAdminProvider
        tenant={TENANT}
        operations={organizationAdminOperations}
        hasFeature={() => true}
      >
        <OrganizationSettingsPage />
      </OrganizationAdminProvider>,
    )
    expect(
      await screen.findByText('Require multi-factor authentication'),
    ).toBeInTheDocument()
    expect(calls.length).toBeGreaterThan(0)
    for (const call of calls) {
      expect(
        call.path === '/api/v1/auth/factors' ||
          call.path.startsWith(`/api/v1/tenants/${TENANT}/`),
      ).toBe(true)
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
  })
})

describe('the organization roles wrapper', () => {
  const ROLE: AdminRole = {
    tenant: TENANT,
    role: 'tenant-operator',
    builtin: false,
    can_manage: true,
    description: '',
    member_count: null,
    permission_count: 0,
    created_at: '2026-01-01T00:00:00Z',
  }
  const MEMBER = {
    account: 'acc-1',
    tenant: TENANT,
    active: true,
    display_name: 'Ada Lovelace',
    source: 'admin',
    sso_exempt: false,
    roles: [],
    joined_at: '2026-10-15T12:00:00Z',
  }

  it('pins the page to the current tenant and reads no platform asset', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === `/api/v1/tenants/${TENANT}/roles`) {
        return { roles: [ROLE] }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/permissions`) {
        return { permissions: [] }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/bindings`) {
        return { bindings: [] }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/members`) {
        return { members: [MEMBER], next_cursor: '' }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    renderWithProviders(
      <OrganizationAdminProvider
        tenant={TENANT}
        operations={organizationAdminOperations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
        protectedRoles={['tenant-admin']}
      >
        <OrganizationPermissionsPage />
      </OrganizationAdminProvider>,
    )
    expect(await screen.findByText('tenant-operator')).toBeInTheDocument()
    expect(calls.length).toBeGreaterThan(0)
    for (const call of calls) {
      expect(call.path.startsWith(`/api/v1/tenants/${TENANT}/`)).toBe(true)
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
  })
})

describe('the organization operations bundle', () => {
  it('exposes the tenant members and no platform member', () => {
    const members = Object.keys(organizationAdminOperations)
    for (const member of [
      'useTenantSettingsList',
      'useTenantSettingsWrite',
      'useTenantSettingsRemove',
      'useTenantRoles',
      'useTenantPermissions',
      'useTenantGrants',
      'useTenantRoleBindings',
      'useTenantBindings',
      'useTenantOwnerPending',
      'useTenantOwnerRequest',
      'useTenantOwnerCancel',
      'useTenantOwnerDelete',
    ]) {
      expect(members).toContain(member)
    }
    for (const platform of [
      'useTenants',
      'useTenant',
      'useSettings',
      'useSetSetting',
      'useRemoveSetting',
      'useRoles',
      'usePermissions',
      'useGrants',
      'useBindings',
      'useAccounts',
      'useAuditRecords',
    ]) {
      expect(members).not.toContain(platform)
    }
  })
})

describe('the organization ownership writes', () => {
  function ownershipResponder(
    initialPending = false,
  ): (call: ObservedCall) => unknown {
    const transfer = {
      id: 'transfer-1',
      target_display_name: 'Bob Stone',
      target_username: 'bob',
      requested_at: '2026-10-20T08:30:00Z',
      expires_at: '2026-10-27T08:30:00Z',
      status: 'pending',
    }
    let pending: typeof transfer | null = initialPending ? transfer : null
    return (call) => {
      if (call.path === `/api/v1/tenants/${TENANT}/profile`) {
        return { profile: profileFixture() }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/members`) {
        return { members: [PREVIOUS_OWNER, NEW_OWNER], next_cursor: '' }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/owner/requests/pending`) {
        return { request: pending }
      }
      if (
        call.method === 'POST' &&
        call.path === `/api/v1/tenants/${TENANT}/owner/requests`
      ) {
        pending = transfer
        return { request: transfer }
      }
      if (
        call.method === 'DELETE' &&
        call.path === `/api/v1/tenants/${TENANT}/owner/requests/transfer-1`
      ) {
        pending = null
        return undefined
      }
      if (
        call.method === 'DELETE' &&
        call.path === `/api/v1/tenants/${TENANT}`
      ) {
        return undefined
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    }
  }

  function OwnershipProbe({
    action,
  }: {
    readonly action: 'request' | 'cancel' | 'delete'
  }) {
    const operations = useOrganizationAdminOperations()
    const profile = operations.useTenantProfile(TENANT)
    const members = operations.useMembers(TENANT, { limit: 100 })
    const pending = operations.useTenantOwnerPending(TENANT)
    const request = operations.useTenantOwnerRequest()
    const cancel = operations.useTenantOwnerCancel()
    const remove = operations.useTenantOwnerDelete()
    return (
      <div>
        <p>
          {profile.isSuccess && members.isSuccess && pending.isSuccess
            ? 'settled'
            : 'loading'}
        </p>
        <p data-testid="member-rows">
          {(members.data?.members ?? [])
            .map(
              (member) =>
                `${member.account}:${member.active ? 'active' : 'suspended'}:${member.roles.join('|')}`,
            )
            .join(',')}
        </p>
        <p data-testid="pending-request">{pending.data?.id ?? 'none'}</p>
        <button
          type="button"
          onClick={() => {
            if (action === 'request') {
              request.mutate({ tenant: TENANT, account: 'acc-2' })
            } else if (action === 'cancel') {
              cancel.mutate({ tenant: TENANT, request: 'transfer-1' })
            } else {
              remove.mutate({ tenant: TENANT })
            }
          }}
        >
          write
        </button>
      </div>
    )
  }

  it('records a transfer request at the tenant path without changing the owner or re-reading the profile', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(ownershipResponder(), { recordBody: true })
    renderWithProviders(<OwnershipProbe action="request" />)
    expect(await screen.findByText('settled')).toBeInTheDocument()
    expect(screen.getByTestId('member-rows')).toHaveTextContent(
      'acc-1:active:tenant-admin',
    )
    expect(screen.getByTestId('pending-request')).toHaveTextContent('none')

    const profileReads = () =>
      calls.filter((call) => call.path === `/api/v1/tenants/${TENANT}/profile`)
        .length
    const memberReads = () =>
      calls.filter((call) => call.path === `/api/v1/tenants/${TENANT}/members`)
        .length
    const pendingReads = () =>
      calls.filter(
        (call) =>
          call.path === `/api/v1/tenants/${TENANT}/owner/requests/pending`,
      ).length
    expect(profileReads()).toBe(1)
    expect(memberReads()).toBe(1)
    expect(pendingReads()).toBe(1)

    await user.click(screen.getByRole('button', { name: 'write' }))
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'POST',
        path: `/api/v1/tenants/${TENANT}/owner/requests`,
        query: undefined,
        body: { account: 'acc-2' },
      }),
    )
    await waitFor(() => expect(pendingReads()).toBe(2))
    await waitFor(() => expect(memberReads()).toBe(2))
    expect(profileReads()).toBe(1)
    expect(screen.getByTestId('pending-request')).toHaveTextContent(
      'transfer-1',
    )
    expect(screen.getByTestId('member-rows')).toHaveTextContent(
      'acc-1:active:tenant-admin',
    )
    expect(calls.filter((call) => call.method === 'PUT')).toEqual([])
    for (const call of calls) {
      expect(call.path.startsWith(`/api/v1/tenants/${TENANT}`)).toBe(true)
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
  })

  it('cancels a pending request at the tenant path and re-reads the pending state', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(ownershipResponder(true))
    renderWithProviders(<OwnershipProbe action="cancel" />)
    expect(await screen.findByText('settled')).toBeInTheDocument()
    expect(screen.getByTestId('pending-request')).toHaveTextContent(
      'transfer-1',
    )

    await user.click(screen.getByRole('button', { name: 'write' }))
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'DELETE',
        path: `/api/v1/tenants/${TENANT}/owner/requests/transfer-1`,
      }),
    )
    await waitFor(() =>
      expect(screen.getByTestId('pending-request')).toHaveTextContent('none'),
    )
  })

  it('deletes at the tenant path and reflects the tombstone without a refused re-read', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest(ownershipResponder())
    const { queryClient } = renderWithProviders(
      <OwnershipProbe action="delete" />,
    )
    expect(await screen.findByText('settled')).toBeInTheDocument()

    const profileReads = () =>
      calls.filter((call) => call.path === `/api/v1/tenants/${TENANT}/profile`)
        .length
    const memberReads = () =>
      calls.filter((call) => call.path === `/api/v1/tenants/${TENANT}/members`)
        .length

    await user.click(screen.getByRole('button', { name: 'write' }))
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'DELETE',
        path: `/api/v1/tenants/${TENANT}`,
      }),
    )
    await waitFor(() =>
      expect(
        queryClient.getQueryData([
          TENANT,
          `/api/v1/tenants/${TENANT}/profile`,
        ]),
      ).toEqual({
        profile: { ...profileFixture(), status: 'deleted' },
      }),
    )
    expect(profileReads()).toBe(1)
    expect(memberReads()).toBe(1)
    for (const call of calls) {
      expect(call.path.startsWith(`/api/v1/tenants/${TENANT}`)).toBe(true)
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
  })
})

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

const PENDING_INVITATION: AdminInvitation = {
  tenant: TENANT,
  id: 'inv-1',
  email: 'ada@example.com',
  status: 'pending',
  state: 'pending',
  invited_by: 'staff-1',
  expires_at: '2099-01-01T00:00:00Z',
  accepted_at: null,
  created_at: '2026-01-01T00:00:00Z',
  revoked_at: null,
  last_sent_at: '2026-01-01T00:00:00Z',
  send_count: 1,
}

function pagerWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { readonly children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    )
  }
}

function freshQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
}

describe('the organization member and invitation reads keep a page within one tenant', () => {
  it('keeps the previous page while the next page of the same tenant reads', async () => {
    const nextMembers = deferred<AdminMemberPage>()
    const nextInvitations = deferred<AdminInvitationPage>()
    const calls = bindAdminRequest((call) => {
      if (call.path === `/api/v1/tenants/${TENANT}/members`) {
        return call.query?.after === undefined
          ? { members: [PREVIOUS_OWNER], next_cursor: 'members-2' }
          : nextMembers.promise
      }
      if (call.path === `/api/v1/tenants/${TENANT}/invitations`) {
        return call.query?.after === undefined
          ? { invitations: [PENDING_INVITATION], next_cursor: 'invitations-2' }
          : nextInvitations.promise
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const { result, rerender } = renderHook(
      ({ after }: { readonly after: string | undefined }) => ({
        members: organizationAdminOperations.useMembers(
          TENANT,
          after === undefined ? undefined : { after },
        ),
        invitations: organizationAdminOperations.useInvitations(
          TENANT,
          after === undefined ? undefined : { after },
        ),
      }),
      {
        initialProps: { after: undefined as string | undefined },
        wrapper: pagerWrapper(freshQueryClient()),
      },
    )
    await waitFor(() => {
      expect(result.current.members.data).toBeDefined()
      expect(result.current.invitations.data).toBeDefined()
    })
    const previousMembers = result.current.members.data
    const previousInvitations = result.current.invitations.data

    rerender({ after: 'next-page' })
    await waitFor(() => {
      expect(calls.some((call) => call.query?.after === 'next-page')).toBe(true)
    })
    expect(result.current.members.data).toEqual(previousMembers)
    expect(result.current.members.isPlaceholderData).toBe(true)
    expect(result.current.invitations.data).toEqual(previousInvitations)
    expect(result.current.invitations.isPlaceholderData).toBe(true)

    await act(async () => {
      nextMembers.resolve({ members: [], next_cursor: '' })
      nextInvitations.resolve({ invitations: [], next_cursor: '' })
    })
  })

  it('drops the previous tenant page while the switched tenant reads', async () => {
    const globexMembers = deferred<AdminMemberPage>()
    const globexInvitations = deferred<AdminInvitationPage>()
    const calls = bindAdminRequest((call) => {
      if (call.path === `/api/v1/tenants/${TENANT}/members`) {
        return { members: [PREVIOUS_OWNER], next_cursor: '' }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/invitations`) {
        return { invitations: [PENDING_INVITATION], next_cursor: '' }
      }
      if (call.path === '/api/v1/tenants/globex/members') {
        return globexMembers.promise
      }
      if (call.path === '/api/v1/tenants/globex/invitations') {
        return globexInvitations.promise
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const { result, rerender } = renderHook(
      ({ tenant }: { readonly tenant: string }) => ({
        members: organizationAdminOperations.useMembers(tenant),
        invitations: organizationAdminOperations.useInvitations(tenant),
      }),
      {
        initialProps: { tenant: TENANT },
        wrapper: pagerWrapper(freshQueryClient()),
      },
    )
    await waitFor(() => {
      expect(result.current.members.data).toBeDefined()
      expect(result.current.invitations.data).toBeDefined()
    })

    rerender({ tenant: 'globex' })
    await waitFor(() => {
      expect(
        calls.some((call) => call.path === '/api/v1/tenants/globex/members'),
      ).toBe(true)
      expect(
        calls.some((call) => call.path === '/api/v1/tenants/globex/invitations'),
      ).toBe(true)
    })
    expect(result.current.members.data).toBeUndefined()
    expect(result.current.members.isPlaceholderData).toBe(false)
    expect(result.current.invitations.data).toBeUndefined()
    expect(result.current.invitations.isPlaceholderData).toBe(false)

    await act(async () => {
      globexMembers.resolve({ members: [], next_cursor: '' })
      globexInvitations.resolve({ invitations: [], next_cursor: '' })
    })
  })
})

describe('the service-account members of the organization operations', () => {
  const SERVICE_ACCOUNT = {
    id: 'sa-1',
    tenant: TENANT,
    display_name: 'Build agent',
    status: 'active' as const,
    created_at: '2026-10-15T12:00:00Z',
  }

  function freshQueryClient(): QueryClient {
    return new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    })
  }

  function clientWrapper(client: QueryClient) {
    return function Wrapper({ children }: { readonly children: ReactNode }) {
      return (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      )
    }
  }

  it('addresses only tenant service-account routes and reads nothing for an undefined id', async () => {
    const calls = bindAdminRequest((call) => {
      if (call.path === `/api/v1/tenants/${TENANT}/service-accounts`) {
        return { entries: [SERVICE_ACCOUNT], next_cursor: '' }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1`) {
        return SERVICE_ACCOUNT
      }
      if (
        call.path ===
        `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets`
      ) {
        return { entries: [] }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    function Probe() {
      const accounts = organizationAdminOperations.useTenantServiceAccounts(
        TENANT,
        { limit: 100 },
      )
      const account =
        organizationAdminOperations.useTenantServiceAccount(TENANT, 'sa-1')
      const secrets =
        organizationAdminOperations.useTenantServiceSecrets(TENANT, 'sa-1')
      return (
        <p>
          {accounts.isSuccess && account.isSuccess && secrets.isSuccess
            ? 'settled'
            : 'loading'}
        </p>
      )
    }
    const { unmount } = renderWithProviders(<Probe />)
    expect(await screen.findByText('settled')).toBeInTheDocument()
    expect(calls).toEqual([
      {
        method: 'GET',
        path: `/api/v1/tenants/${TENANT}/service-accounts`,
        query: { limit: 100 },
      },
      {
        method: 'GET',
        path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1`,
      },
      {
        method: 'GET',
        path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets`,
      },
    ])
    for (const call of calls) {
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
    unmount()

    const idleCalls = bindAdminRequest(() => {
      throw new Error('no request expected')
    })
    function Idle() {
      organizationAdminOperations.useTenantServiceAccount(TENANT, undefined)
      organizationAdminOperations.useTenantServiceSecrets(TENANT, undefined)
      return <p>idle</p>
    }
    renderWithProviders(<Idle />)
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(idleCalls).toEqual([])
  })

  it('keys the tenant service-account reads by the tenant as the outermost segment', async () => {
    bindAdminRequest((call) => {
      if (call.path.endsWith('/service-accounts')) {
        return { entries: [SERVICE_ACCOUNT], next_cursor: '' }
      }
      if (call.path.endsWith('/service-accounts/sa-1')) {
        return { ...SERVICE_ACCOUNT, tenant: '' }
      }
      if (call.path.endsWith('/service-accounts/sa-1/secrets')) {
        return { entries: [] }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    function KeyProbe() {
      const [tenant, setTenant] = useState('acme')
      const operations = organizationAdminOperations
      const accounts = operations.useTenantServiceAccounts(tenant, {
        limit: 100,
      })
      const account = operations.useTenantServiceAccount(tenant, 'sa-1')
      const secrets = operations.useTenantServiceSecrets(tenant, 'sa-1')
      return (
        <div>
          <p>
            {accounts.isSuccess && account.isSuccess && secrets.isSuccess
              ? `ready:${tenant}`
              : `pending:${tenant}`}
          </p>
          <button type="button" onClick={() => setTenant('globex')}>
            switch
          </button>
        </div>
      )
    }
    const { queryClient } = renderWithProviders(<KeyProbe />)
    expect(await screen.findByText('ready:acme')).toBeInTheDocument()
    const acmeListKey = ['acme', '/api/v1/tenants/acme/service-accounts']
    expect(
      queryClient.getQueryData([
        ...acmeListKey,
        { limit: 100 },
      ]),
    ).toEqual({ entries: [SERVICE_ACCOUNT], next_cursor: '' })
    expect(
      queryClient.getQueryData([
        'acme',
        '/api/v1/tenants/acme/service-accounts/sa-1',
      ]),
    ).toEqual({ ...SERVICE_ACCOUNT, tenant: '' })
    expect(
      queryClient.getQueryData([
        'acme',
        '/api/v1/tenants/acme/service-accounts/sa-1/secrets',
      ]),
    ).toEqual({ entries: [] })

    await userEvent.click(screen.getByRole('button', { name: 'switch' }))
    expect(await screen.findByText('ready:globex')).toBeInTheDocument()
    expect(
      queryClient.getQueryData([
        'globex',
        '/api/v1/tenants/globex/service-accounts',
        { limit: 100 },
      ]),
    ).toBeDefined()
    expect(
      queryClient.getQueryData([
        'globex',
        '/api/v1/tenants/globex/service-accounts/sa-1',
      ]),
    ).toBeDefined()
    expect(
      queryClient.getQueryData([
        'globex',
        '/api/v1/tenants/globex/service-accounts/sa-1/secrets',
      ]),
    ).toBeDefined()
    expect(
      queryClient.getQueryData([
        'acme',
        '/api/v1/tenants/acme/service-accounts/sa-1',
      ]),
    ).toBeDefined()
    expect(
      queryClient.getQueryData([
        'globex',
        '/api/v1/tenants/globex/service-accounts/sa-1',
      ]),
    ).toEqual({ ...SERVICE_ACCOUNT, tenant: '' })
  })

  it('writes each tenant service-account mutation to the tenant route', async () => {
    const calls = bindAdminRequest(
      (call) => {
        if (
          call.method === 'POST' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts`
        ) {
          return SERVICE_ACCOUNT
        }
        if (
          call.method === 'PATCH' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1`
        ) {
          return SERVICE_ACCOUNT
        }
        if (
          call.method === 'POST' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1/status`
        ) {
          return SERVICE_ACCOUNT
        }
        if (
          call.method === 'DELETE' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1`
        ) {
          return undefined
        }
        if (
          call.method === 'POST' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets`
        ) {
          return { id: 'secret-1', label: 'ci', secret: 'one-time', created_at: '2026-10-15T12:00:00Z', expires_at: null, last_used_at: null, status: 'active' }
        }
        if (
          call.method === 'DELETE' &&
          call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets/secret-1`
        ) {
          return undefined
        }
        throw new Error(`unexpected request: ${call.method} ${call.path}`)
      },
      { recordBody: true },
    )
    const { result } = renderHook(
      () => ({
        create: organizationAdminOperations.useTenantCreateServiceAccount(),
        patch: organizationAdminOperations.useTenantPatchServiceAccount(),
        status: organizationAdminOperations.useTenantSetServiceAccountStatus(),
        remove: organizationAdminOperations.useTenantDeleteServiceAccount(),
        issue: organizationAdminOperations.useTenantCreateServiceSecret(),
        revoke: organizationAdminOperations.useTenantRevokeServiceSecret(),
      }),
      { wrapper: clientWrapper(freshQueryClient()) },
    )
    await act(async () => {
      await result.current.create.mutateAsync({
        tenant: TENANT,
        display_name: 'Build agent',
      })
      await result.current.patch.mutateAsync({
        tenant: TENANT,
        id: 'sa-1',
        display_name: 'Renamed',
      })
      await result.current.status.mutateAsync({
        tenant: TENANT,
        id: 'sa-1',
        status: 'disabled',
      })
      await result.current.remove.mutateAsync({ tenant: TENANT, id: 'sa-1' })
      await result.current.issue.mutateAsync({
        tenant: TENANT,
        id: 'sa-1',
        label: 'ci',
        expires_at: '2027-01-01T00:00:00Z',
      })
      await result.current.revoke.mutateAsync({
        tenant: TENANT,
        id: 'sa-1',
        secret: 'secret-1',
      })
    })
    expect(calls).toEqual([
      {
        method: 'POST',
        path: `/api/v1/tenants/${TENANT}/service-accounts`,
        query: undefined,
        body: { display_name: 'Build agent' },
      },
      {
        method: 'PATCH',
        path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1`,
        query: undefined,
        body: { display_name: 'Renamed' },
      },
      {
        method: 'POST',
        path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1/status`,
        query: undefined,
        body: { status: 'disabled' },
      },
      {
        method: 'DELETE',
        path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1`,
        query: undefined,
        body: undefined,
      },
      {
        method: 'POST',
        path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets`,
        query: undefined,
        body: { label: 'ci', expires_at: '2027-01-01T00:00:00Z' },
      },
      {
        method: 'DELETE',
        path: `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets/secret-1`,
        query: undefined,
        body: undefined,
      },
    ])
    for (const call of calls) {
      expect(call.path.startsWith('/api/v1/system')).toBe(false)
    }
  })

  it('invalidates exactly the tenant reads each write leaves stale', async () => {
    bindAdminRequest((call) => {
      if (call.method === 'GET') {
        throw new Error(`unexpected read: ${call.path}`)
      }
      if (call.method === 'POST' && call.path.endsWith('/secrets')) {
        return { id: 'secret-1', label: 'ci', secret: 'one-time', created_at: '2026-10-15T12:00:00Z', expires_at: null, last_used_at: null, status: 'active' }
      }
      if (call.method === 'POST' || call.method === 'PATCH') {
        return SERVICE_ACCOUNT
      }
      return undefined
    })
    const client = freshQueryClient()
    const listKey = [
      TENANT,
      `/api/v1/tenants/${TENANT}/service-accounts`,
    ]
    const detailKey = [
      TENANT,
      `/api/v1/tenants/${TENANT}/service-accounts/sa-1`,
    ]
    const otherDetailKey = [
      TENANT,
      `/api/v1/tenants/${TENANT}/service-accounts/sa-2`,
    ]
    const secretsKey = [
      TENANT,
      `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets`,
    ]
    const otherSecretsKey = [
      TENANT,
      `/api/v1/tenants/${TENANT}/service-accounts/sa-2/secrets`,
    ]
    const seed = () => {
      client.setQueryData([...listKey, { limit: 100 }], {
        entries: [],
        next_cursor: '',
      })
      client.setQueryData(detailKey, SERVICE_ACCOUNT)
      client.setQueryData(otherDetailKey, { ...SERVICE_ACCOUNT, id: 'sa-2' })
      client.setQueryData(secretsKey, { entries: [] })
      client.setQueryData(otherSecretsKey, { entries: [] })
    }
    const state = (key: readonly unknown[]) => client.getQueryState(key)
    const fresh = () => {
      client.clear()
      seed()
    }
    const hooks = () =>
      renderHook(
        () => ({
          create: organizationAdminOperations.useTenantCreateServiceAccount(),
          patch: organizationAdminOperations.useTenantPatchServiceAccount(),
          status: organizationAdminOperations.useTenantSetServiceAccountStatus(),
          remove: organizationAdminOperations.useTenantDeleteServiceAccount(),
          issue: organizationAdminOperations.useTenantCreateServiceSecret(),
          revoke: organizationAdminOperations.useTenantRevokeServiceSecret(),
        }),
        { wrapper: clientWrapper(client) },
      )
    const listed = [...listKey, { limit: 100 }]

    fresh()
    let current = hooks()
    await act(async () => {
      await current.result.current.create.mutateAsync({
        tenant: TENANT,
        display_name: 'New',
      })
    })
    expect(state(listed)?.isInvalidated).toBe(true)
    expect(state(detailKey)?.isInvalidated).toBe(false)
    expect(state(secretsKey)?.isInvalidated).toBe(false)
    current.unmount()

    for (const write of [
      () =>
        current.result.current.patch.mutateAsync({
          tenant: TENANT,
          id: 'sa-1',
          display_name: 'Renamed',
        }),
      () =>
        current.result.current.status.mutateAsync({
          tenant: TENANT,
          id: 'sa-1',
          status: 'disabled',
        }),
    ]) {
      fresh()
      current = hooks()
      await act(async () => {
        await write()
      })
      expect(state(listed)?.isInvalidated).toBe(true)
      expect(state(detailKey)?.isInvalidated).toBe(true)
      expect(state(otherDetailKey)?.isInvalidated).toBe(false)
      expect(state(secretsKey)?.isInvalidated).toBe(false)
      current.unmount()
    }

    fresh()
    current = hooks()
    await act(async () => {
      await current.result.current.remove.mutateAsync({
        tenant: TENANT,
        id: 'sa-1',
      })
    })
    expect(state(listed)?.isInvalidated).toBe(true)
    expect(state(detailKey)).toBeUndefined()
    expect(state(secretsKey)).toBeUndefined()
    expect(state(otherDetailKey)?.isInvalidated).toBe(false)
    expect(state(otherSecretsKey)?.isInvalidated).toBe(false)
    current.unmount()

    for (const write of [
      () =>
        current.result.current.issue.mutateAsync({
          tenant: TENANT,
          id: 'sa-1',
          label: 'ci',
        }),
      () =>
        current.result.current.revoke.mutateAsync({
          tenant: TENANT,
          id: 'sa-1',
          secret: 'secret-1',
        }),
    ]) {
      fresh()
      current = hooks()
      await act(async () => {
        await write()
      })
      expect(state(secretsKey)?.isInvalidated).toBe(true)
      expect(state(otherSecretsKey)?.isInvalidated).toBe(false)
      expect(state(listed)?.isInvalidated).toBe(false)
      expect(state(detailKey)?.isInvalidated).toBe(false)
      current.unmount()
    }
  })

  it('writes the patch and status response views into the cached tenant detail before refetching', async () => {
    const renamed = { ...SERVICE_ACCOUNT, display_name: 'Renamed' }
    const disabled = { ...SERVICE_ACCOUNT, status: 'disabled' as const }
    bindAdminRequest((call) => {
      if (
        call.method === 'PATCH' &&
        call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1`
      ) {
        return renamed
      }
      if (
        call.method === 'POST' &&
        call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1/status`
      ) {
        return disabled
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const client = freshQueryClient()
    const detailKey = [
      TENANT,
      `/api/v1/tenants/${TENANT}/service-accounts/sa-1`,
    ]
    const hooks = () =>
      renderHook(
        () => ({
          patch: organizationAdminOperations.useTenantPatchServiceAccount(),
          status:
            organizationAdminOperations.useTenantSetServiceAccountStatus(),
        }),
        { wrapper: clientWrapper(client) },
      )

    client.setQueryData(detailKey, SERVICE_ACCOUNT)
    let current = hooks()
    await act(async () => {
      await current.result.current.patch.mutateAsync({
        tenant: TENANT,
        id: 'sa-1',
        display_name: 'Renamed',
      })
    })
    expect(client.getQueryData(detailKey)).toEqual(renamed)
    current.unmount()

    client.clear()
    client.setQueryData(detailKey, SERVICE_ACCOUNT)
    current = hooks()
    await act(async () => {
      await current.result.current.status.mutateAsync({
        tenant: TENANT,
        id: 'sa-1',
        status: 'disabled',
      })
    })
    expect(client.getQueryData(detailKey)).toEqual(disabled)
    current.unmount()
  })
})


describe('tenant service-account issue mutation cache lifetime', () => {
  it('leaves no issued secret value in the mutation cache after the observer unmounts', async () => {
    const secret = 'spd_cs_TENANT_PROBE'
    bindAdminRequest((call) => {
      if (
        call.method === 'POST' &&
        call.path === `/api/v1/tenants/${TENANT}/service-accounts/sa-1/secrets`
      ) {
        return serviceSecretFixture({ label: 'ci', secret })
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    })
    const { result, unmount } = renderHook(
      () => organizationAdminOperations.useTenantCreateServiceSecret(),
      {
        wrapper: ({ children }: { readonly children: ReactNode }) => (
          <QueryClientProvider client={client}>{children}</QueryClientProvider>
        ),
      },
    )
    await act(async () => {
      await result.current.mutateAsync({
        tenant: TENANT,
        id: 'sa-1',
        label: 'ci',
      })
    })
    unmount()
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50))
    })
    const states = client
      .getMutationCache()
      .getAll()
      .map((mutation) => JSON.stringify(mutation.state.data ?? null))
    expect(states.join(' ')).not.toContain(secret)
  })
})

describe('the role writes refresh the reads that carry role counts', () => {
  const ROLE = 'support'
  const OTHER_ROLE = 'billing'
  const ROLES_PATH = `/api/v1/tenants/${TENANT}/roles`

  afterEach(() => {
    attachSession(createStepUpSession(ANONYMOUS_SNAPSHOT))
  })

  function freshQueryClient(): QueryClient {
    return new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    })
  }

  function clientWrapper(client: QueryClient) {
    return function Wrapper({ children }: { readonly children: ReactNode }) {
      return (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      )
    }
  }

  it('updates the permission count in the role table after a grant and a revoke without remounting', async () => {
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: {
          tenant: ['authz.tenant.role.read', 'authz.tenant.role.manage'],
          system: null,
        },
      }),
    )
    const permission = 'authz.tenant.role.read'
    const granted: string[] = []
    bindAdminRequest((call) => {
      if (call.path === ROLES_PATH) {
        return {
          roles: [
            {
              tenant: TENANT,
              role: ROLE,
              builtin: false,
              can_manage: true,
              description: '',
              member_count: 0,
              permission_count: granted.length,
              created_at: '2026-01-01T00:00:00Z',
            },
          ],
        }
      }
      if (call.path === `${ROLES_PATH}/${ROLE}/grants` && call.method === 'GET') {
        return {
          grants: granted.map((code) => ({
            tenant: TENANT,
            role: ROLE,
            permission: code,
            resource: 'tenant_role',
            action: 'read',
            created_at: '2026-01-01T00:00:00Z',
          })),
        }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/permissions`) {
        return {
          permissions: [
            {
              permission,
              description: 'Read roles',
              group: 'authorization',
              dangerous: false,
              grantable: true,
            },
          ],
        }
      }
      if (call.path === `${ROLES_PATH}/${ROLE}/bindings`) {
        return { bindings: [], next_cursor: '' }
      }
      if (call.path === `/api/v1/tenants/${TENANT}/bindings`) {
        return { bindings: [] }
      }
      if (call.method === 'PUT') {
        granted.push(permission)
        return undefined
      }
      if (call.method === 'DELETE') {
        granted.splice(0, granted.length)
        return undefined
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    const user = userEvent.setup()
    renderWithProviders(
      <OrganizationAdminProvider
        tenant={TENANT}
        operations={organizationAdminOperations}
        hasFeature={() => true}
        routes={organizationAdminRoutes}
        protectedRoles={['tenant-admin']}
      >
        <OrganizationPermissionsPage />
      </OrganizationAdminProvider>,
    )
    const permissionCount = () => {
      const table = screen.getAllByRole('table')[0] as HTMLElement
      const row = within(table).getByText(ROLE).closest('tr') as HTMLElement
      const headers = within(table)
        .getAllByRole('columnheader')
        .map((header) => header.textContent)
      const column = headers.indexOf(zhCN.permissions.roles.column.permissions)
      return within(row).getAllByRole('cell')[column]?.textContent
    }

    await screen.findByText(ROLE)
    expect(permissionCount()).toBe('0')
    await user.click(
      screen.getByRole('button', {
        name: zhCN.permissions.roles.actionsAria.replace('{{role}}', ROLE),
      }),
    )
    await user.click(
      await screen.findByRole('menuitem', {
        name: zhCN.permissions.roles.manageGrants,
      }),
    )
    await user.click(
      await screen.findByRole('combobox', {
        name: zhCN.permissions.grants.permissionLabel,
      }),
    )
    await user.click(await screen.findByRole('option', { name: /Read roles/ }))
    await user.click(
      screen.getByRole('button', { name: zhCN.permissions.grants.add }),
    )
    await waitFor(() => expect(permissionCount()).toBe('1'))

    await user.click(
      await screen.findByRole('button', {
        name: zhCN.permissions.grants.revokeAria.replace(
          '{{permission}}',
          permission,
        ),
      }),
    )
    await waitFor(() => expect(permissionCount()).toBe('0'))
  })

  const rolesKey = [TENANT, ROLES_PATH]
  const grantsKey = (role: string) => [TENANT, `${ROLES_PATH}/${role}/grants`]
  const holdersKey = (role: string, page: unknown) => [
    TENANT,
    `${ROLES_PATH}/${role}/bindings`,
    page,
  ]
  const membersKey = [TENANT, `/api/v1/tenants/${TENANT}/members`, null]
  const firstPage = { limit: 50 }
  const secondPage = { limit: 50, after: 'acc-9' }
  const grantRef = {
    tenant: TENANT,
    role: ROLE,
    permission: 'authz.tenant.role.read',
  }
  const bindingRef = { tenant: TENANT, account: 'acc-1', role: ROLE }
  const memberRef = { tenant: TENANT, account: 'acc-1' }
  const serviceAccountRef = { tenant: TENANT, id: 'sa-1' }

  function useRoleCountWrites() {
    return {
      grant: organizationAdminOperations.useTenantGrantPermission(),
      revoke: organizationAdminOperations.useTenantRevokePermission(),
      bind: organizationAdminOperations.useTenantBindRole(),
      unbind: organizationAdminOperations.useTenantUnbindRole(),
      removeMember: organizationAdminOperations.useRemoveMember(),
      writeMember: organizationAdminOperations.useWriteMember(),
      setServiceAccountStatus:
        organizationAdminOperations.useTenantSetServiceAccountStatus(),
      deleteServiceAccount:
        organizationAdminOperations.useTenantDeleteServiceAccount(),
    }
  }

  type RoleCountWrite = {
    readonly label: string
    readonly write: (
      writes: ReturnType<typeof useRoleCountWrites>,
    ) => Promise<unknown>
  }

  async function staleAfter(write: RoleCountWrite['write']) {
    bindAdminRequest((call) => {
      if (call.method === 'GET') {
        throw new Error(`unexpected read: ${call.path}`)
      }
      if (call.path.endsWith('/status')) {
        return {
          id: serviceAccountRef.id,
          tenant: TENANT,
          display_name: 'Build agent',
          status: 'disabled',
          created_at: '2026-10-15T12:00:00Z',
        }
      }
      return undefined
    })
    const client = freshQueryClient()
    client.setQueryData(rolesKey, { roles: [] })
    client.setQueryData(grantsKey(ROLE), { grants: [] })
    client.setQueryData(grantsKey(OTHER_ROLE), { grants: [] })
    client.setQueryData(holdersKey(ROLE, firstPage), { bindings: [] })
    client.setQueryData(holdersKey(ROLE, secondPage), { bindings: [] })
    client.setQueryData(holdersKey(OTHER_ROLE, firstPage), { bindings: [] })
    client.setQueryData(membersKey, { members: [], next_cursor: '' })
    const current = renderHook(() => useRoleCountWrites(), {
      wrapper: clientWrapper(client),
    })
    await act(async () => {
      await write(current.result.current)
    })
    current.unmount()
    return (key: readonly unknown[]) =>
      client.getQueryState(key)?.isInvalidated
  }

  it.each<RoleCountWrite>([
    { label: 'a grant', write: (writes) => writes.grant.mutateAsync(grantRef) },
    {
      label: 'a revoke',
      write: (writes) => writes.revoke.mutateAsync(grantRef),
    },
  ])(
    'invalidates the role list and only the written role grants after $label',
    async ({ write }) => {
      const stale = await staleAfter(write)
      expect(stale(rolesKey)).toBe(true)
      expect(stale(grantsKey(ROLE))).toBe(true)
      expect(stale(grantsKey(OTHER_ROLE))).toBe(false)
      expect(stale(holdersKey(ROLE, firstPage))).toBe(false)
      expect(stale(holdersKey(ROLE, secondPage))).toBe(false)
      expect(stale(holdersKey(OTHER_ROLE, firstPage))).toBe(false)
      expect(stale(membersKey)).toBe(false)
    },
  )

  it.each<RoleCountWrite>([
    { label: 'a bind', write: (writes) => writes.bind.mutateAsync(bindingRef) },
    {
      label: 'an unbind',
      write: (writes) => writes.unbind.mutateAsync(bindingRef),
    },
  ])(
    'invalidates the role list, the member read and every page of the bound role holders after $label',
    async ({ write }) => {
      const stale = await staleAfter(write)
      expect(stale(rolesKey)).toBe(true)
      expect(stale(holdersKey(ROLE, firstPage))).toBe(true)
      expect(stale(holdersKey(ROLE, secondPage))).toBe(true)
      expect(stale(membersKey)).toBe(true)
      expect(stale(holdersKey(OTHER_ROLE, firstPage))).toBe(false)
      expect(stale(grantsKey(ROLE))).toBe(false)
    },
  )

  it.each<RoleCountWrite>([
    {
      label: 'a member removal',
      write: (writes) => writes.removeMember.mutateAsync(memberRef),
    },
    {
      label: 'a member resumption',
      write: (writes) =>
        writes.writeMember.mutateAsync({ ...memberRef, active: true }),
    },
    {
      label: 'a member suspension',
      write: (writes) =>
        writes.writeMember.mutateAsync({ ...memberRef, active: false }),
    },
    // The server stores an absent active as false, so this write suspends too.
    {
      label: 'a member write without active',
      write: (writes) => writes.writeMember.mutateAsync(memberRef),
    },
  ])(
    'invalidates the role list and every role holder read but no grant read after $label',
    async ({ write }) => {
      const stale = await staleAfter(write)
      expect(stale(rolesKey)).toBe(true)
      expect(stale(holdersKey(ROLE, firstPage))).toBe(true)
      expect(stale(holdersKey(ROLE, secondPage))).toBe(true)
      expect(stale(holdersKey(OTHER_ROLE, firstPage))).toBe(true)
      expect(stale(membersKey)).toBe(true)
      expect(stale(grantsKey(ROLE))).toBe(false)
      expect(stale(grantsKey(OTHER_ROLE))).toBe(false)
    },
  )

  it.each<RoleCountWrite>([
    {
      label: 'a service-account status change',
      write: (writes) =>
        writes.setServiceAccountStatus.mutateAsync({
          ...serviceAccountRef,
          status: 'disabled',
        }),
    },
    {
      label: 'a service-account deletion',
      write: (writes) =>
        writes.deleteServiceAccount.mutateAsync(serviceAccountRef),
    },
  ])(
    'invalidates every role holder read but not the role list or a grant read after $label',
    async ({ write }) => {
      const stale = await staleAfter(write)
      expect(stale(holdersKey(ROLE, firstPage))).toBe(true)
      expect(stale(holdersKey(ROLE, secondPage))).toBe(true)
      expect(stale(holdersKey(OTHER_ROLE, firstPage))).toBe(true)
      // The role list's member count counts only user accounts.
      expect(stale(rolesKey)).toBe(false)
      expect(stale(grantsKey(ROLE))).toBe(false)
      expect(stale(grantsKey(OTHER_ROLE))).toBe(false)
    },
  )
})
