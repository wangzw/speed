import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactElement } from 'react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { attachSession, usePermission } from '@speed/auth-core'
import type { AuthDomain, AuthSession, AuthSnapshot } from '@speed/auth-core'
import { orgCreateUiResources } from '@speed/org-create-ui'
import {
  createQueryClient,
  createSpeedI18n,
  SpeedAppProviders,
} from '@speed/product-shell/bootstrap'
import type { SpeedAppServices } from '@speed/product-shell/bootstrap'
import { AppServicesProvider } from './app-services.js'
import {
  getCurrentTenant,
  setCurrentTenant,
  setTenantNames,
  useTenantSelection,
} from './chrome.js'
import { PlatformPermissions, usePermissionRead } from './platform-permissions.js'
import { clearSelfTenants } from './tenant-self.js'
import {
  createHarnessClient,
  renderDemoApp,
} from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
  readyFeatures,
} from './test-utils/session.js'

const PERMISSIONS_PATH = '/api/v1/authz/me/permissions'
const SELF_TENANTS_PATH = '/api/v1/auth/me/tenants'
const ORGS_PATH = '/api/v1/orgs'

const orgEn = orgCreateUiResources['en-US'] as unknown as {
  readonly page: { readonly title: string }
  readonly fields: {
    readonly name: string
    readonly displayName: string
  }
  readonly submit: string
}

function sessionApplyingPermissions(
  snapshot: AuthSnapshot,
): AuthSession & { set(next: AuthSnapshot): void } {
  const base = createTestSession(snapshot)
  return {
    ...base,
    setPermissionSet: (
      domain: AuthDomain,
      perms: readonly string[] | null,
    ) => {
      const current = base.getSnapshot()
      base.set({
        ...current,
        permissionSets: { ...current.permissionSets, [domain]: perms },
      })
    },
  }
}

function PermissionProbe(): ReactElement {
  const canReadRoles = usePermission('tenant', 'authz.tenant.role.read')
  const read = usePermissionRead()
  return (
    <div>
      <span data-testid="role-access">
        {canReadRoles ? 'allowed' : 'denied'}
      </span>
      <span data-testid="read-tenant">{read.tenantName ?? 'none'}</span>
      <span data-testid="read-state">
        {read.failed ? 'failed' : read.pending ? 'pending' : 'settled'}
      </span>
    </div>
  )
}

function deferred<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T) => void
  readonly reject: (reason: unknown) => void
} {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((settle, fail) => {
    resolve = settle
    reject = fail
  })
  return { promise, resolve, reject }
}

beforeEach(() => {
  window.history.replaceState({}, '', '/')
  clearSelfTenants()
  setTenantNames(new Map())
  setCurrentTenant(null)
})

afterEach(() => {
  clearSelfTenants()
  setTenantNames(new Map())
  setCurrentTenant(null)
})

describe('the tenant permission set across a selection switch', () => {
  it('keeps the new tenant permissions when the self-tenant selection effect runs after their read', async () => {
    const user = userEvent.setup()
    let tenants = [
      { name: 'tester', display_name: '', kind: 'personal' },
    ]
    let selfTenantReads = 0
    const laterTenants = deferred<{ tenants: typeof tenants }>()
    const teamPermissions = deferred<{
      platform: string[]
      tenant: string[]
    }>()
    const permissionReads: (string | null)[] = []
    bindRequestFn(
      <T,>(path: string, options?: { method?: string }): Promise<T> => {
        if (path === SELF_TENANTS_PATH) {
          selfTenantReads += 1
          return selfTenantReads === 1
            ? Promise.resolve({ tenants } as T)
            : (laterTenants.promise as Promise<T>)
        }
        if (path === ORGS_PATH && options?.method === 'POST') {
          const created = {
            name: 'team',
            display_name: 'E2E Team',
            description: '',
            status: 'active',
          }
          tenants = [
            ...tenants,
            {
              name: created.name,
              display_name: created.display_name,
              kind: 'business',
            },
          ]
          return Promise.resolve({ tenant: created } as T)
        }
        if (path === PERMISSIONS_PATH) {
          const tenantName = getCurrentTenant()
          permissionReads.push(tenantName)
          return tenantName === 'team'
            ? (teamPermissions.promise as Promise<T>)
            : Promise.resolve({ platform: [], tenant: [] } as T)
        }
        return Promise.reject(new Error(`unexpected request: ${path}`))
      },
    )
    window.history.replaceState({}, '', '/organizations/new')
    const session = sessionApplyingPermissions(
      authenticateReady(),
    )
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>
          {app}
          <PermissionProbe />
        </PlatformPermissions>
      ),
    })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: orgEn.page.title,
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(getCurrentTenant()).toBe('tester'))
    await waitFor(() => {
      expect(screen.getByTestId('read-tenant')).toHaveTextContent('tester')
      expect(screen.getByTestId('read-state')).toHaveTextContent('settled')
    })

    await user.type(screen.getByRole('textbox', { name: orgEn.fields.name }), 'team')
    await user.type(
      screen.getByRole('textbox', { name: orgEn.fields.displayName }),
      'E2E Team',
    )
    await user.click(screen.getByRole('button', { name: orgEn.submit }))

    await waitFor(() => expect(permissionReads).toContain('team'))
    await act(async () => {
      teamPermissions.resolve({
        platform: [],
        tenant: ['authz.tenant.role.read', 'tenant.profile.read'],
      })
      await Promise.resolve()
    })
    await waitFor(() =>
      expect(screen.getByTestId('role-access')).toHaveTextContent('allowed'),
    )
    expect(session.getSnapshot().permissionSets.tenant).toContain(
      'authz.tenant.role.read',
    )

    await act(async () => {
      laterTenants.resolve({ tenants })
      await Promise.resolve()
    })
    await waitFor(() =>
      expect(window.location.pathname).toBe('/organization/admin/profile'),
    )

    expect(session.getSnapshot().permissionSets.tenant).not.toBeNull()
    expect(session.getSnapshot().permissionSets.tenant).toContain(
      'authz.tenant.role.read',
    )
    expect(screen.getByTestId('role-access')).toHaveTextContent('allowed')
    expect(permissionReads.filter((name) => name === 'team')).toHaveLength(1)
  })
})

function authenticateReady(): AuthSnapshot {
  return authenticatedSnapshot({
    features: readyFeatures('org.create', 'tenant.profile'),
  })
}

function SelectionHarness(): ReactElement {
  const [tenantName, select] = useTenantSelection('acme')
  return (
    <div>
      <span data-testid="selected-tenant">{tenantName ?? 'none'}</span>
      <button type="button" onClick={() => select('globex')}>
        switch to globex
      </button>
    </div>
  )
}

function renderSelectionHarness(
  session: AuthSession,
): ReturnType<typeof render> {
  const i18n = createSpeedI18n({
    supportedLanguages: ['zh-CN', 'en-US'],
    defaultLanguage: 'en-US',
    storage: null,
    urlParameterName: null,
    navigatorLanguages: [],
    namespaces: [],
  })
  const queryClient = createQueryClient()
  const services: SpeedAppServices = {
    session,
    api: createHarnessClient(),
    queryClient,
  }
  attachSession(session)
  return render(
    <SpeedAppProviders i18n={i18n} queryClient={queryClient}>
      <AppServicesProvider services={services}>
        <PlatformPermissions session={session}>
          <SelectionHarness />
          <PermissionProbe />
        </PlatformPermissions>
      </AppServicesProvider>
    </SpeedAppProviders>,
  )
}

describe('the tenant permission set on an actual switch', () => {
  it('fails closed immediately when selection switches tenants and stays closed when the read fails', async () => {
    const user = userEvent.setup()
    setCurrentTenant('acme')
    const acme = deferred<{ platform: string[]; tenant: string[] }>()
    const globex = deferred<{ platform: string[]; tenant: string[] }>()
    bindRequestFn(<T,>(path: string): Promise<T> => {
      if (path !== PERMISSIONS_PATH) {
        return Promise.reject(new Error(`unexpected request: ${path}`))
      }
      const tenantName = getCurrentTenant()
      if (tenantName === 'acme') {
        return acme.promise as Promise<T>
      }
      if (tenantName === 'globex') {
        return globex.promise as Promise<T>
      }
      return Promise.reject(new Error(`unexpected tenant: ${tenantName}`))
    })
    const session = sessionApplyingPermissions(authenticatedSnapshot())
    renderSelectionHarness(session)

    await waitFor(() => expect(getCurrentTenant()).toBe('acme'))
    await act(async () => {
      acme.resolve({
        platform: [],
        tenant: ['authz.tenant.role.read', 'acme:only'],
      })
      await Promise.resolve()
    })
    await waitFor(() =>
      expect(screen.getByTestId('role-access')).toHaveTextContent('allowed'),
    )
    expect(session.getSnapshot().permissionSets.tenant).toEqual([
      'authz.tenant.role.read',
      'acme:only',
    ])

    await user.click(screen.getByRole('button', { name: 'switch to globex' }))

    expect(getCurrentTenant()).toBe('globex')
    expect(session.getSnapshot().permissionSets.tenant).toBeNull()
    expect(screen.getByTestId('role-access')).toHaveTextContent('denied')
    expect(screen.getByTestId('read-state')).toHaveTextContent('pending')

    await act(async () => {
      globex.reject(new Error('the permission read failed'))
      await Promise.resolve()
    })
    await waitFor(() =>
      expect(screen.getByTestId('read-state')).toHaveTextContent('failed'),
    )
    expect(session.getSnapshot().permissionSets.tenant).toBeNull()
    expect(screen.getByTestId('role-access')).toHaveTextContent('denied')
  })

  it('discards a stale permission answer for the tenant the selection has left', async () => {
    const user = userEvent.setup()
    setCurrentTenant('acme')
    const acme = deferred<{ platform: string[]; tenant: string[] }>()
    const globex = deferred<{ platform: string[]; tenant: string[] }>()
    bindRequestFn(<T,>(path: string): Promise<T> => {
      if (path !== PERMISSIONS_PATH) {
        return Promise.reject(new Error(`unexpected request: ${path}`))
      }
      const tenantName = getCurrentTenant()
      if (tenantName === 'acme') {
        return acme.promise as Promise<T>
      }
      if (tenantName === 'globex') {
        return globex.promise as Promise<T>
      }
      return Promise.reject(new Error(`unexpected tenant: ${tenantName}`))
    })
    const session = sessionApplyingPermissions(authenticatedSnapshot())
    renderSelectionHarness(session)

    await waitFor(() => expect(getCurrentTenant()).toBe('acme'))
    await user.click(screen.getByRole('button', { name: 'switch to globex' }))
    expect(getCurrentTenant()).toBe('globex')

    await act(async () => {
      globex.resolve({
        platform: [],
        tenant: ['authz.tenant.role.read', 'globex:read'],
      })
      await Promise.resolve()
    })
    await waitFor(() =>
      expect(screen.getByTestId('role-access')).toHaveTextContent('allowed'),
    )
    expect(session.getSnapshot().permissionSets.tenant).toEqual([
      'authz.tenant.role.read',
      'globex:read',
    ])

    await act(async () => {
      acme.resolve({ platform: ['audit.read'], tenant: ['acme:only'] })
      await Promise.resolve()
    })

    expect(session.getSnapshot().permissionSets.tenant).toEqual([
      'authz.tenant.role.read',
      'globex:read',
    ])
    expect(session.getSnapshot().permissionSets.system).toEqual([])
    expect(screen.getByTestId('role-access')).toHaveTextContent('allowed')
  })
})
