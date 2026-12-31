import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { ApiError } from '@speed/api-client'
import type { RequestFn } from '@speed/api-client'
import type { AuthzTenantAdminRoleView } from './app-api/index.js'
import { ACCOUNT_UI_NAMESPACE, accountUiResources } from '@speed/account-ui'
import { ADMIN_UI_NAMESPACE, adminUiResources } from '@speed/admin-ui'
import type { AuthSession, AuthnFlowState } from '@speed/auth-core'
import { AUTH_UI_NAMESPACE } from '@speed/auth-ui'
import { LAYOUT_KIT_NAMESPACE } from '@speed/layout-kit'
import { createSpeedI18n } from '@speed/product-shell/bootstrap'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import { PlatformPermissions } from './platform-permissions.js'
import {
  getCurrentTenantName,
  getCurrentTenant,
  setCurrentTenant,
  setTenantNames,
} from './chrome.js'
import { clearSelfTenants } from './tenant-self.js'
import { ORGANIZATION_ADMIN_PREFIX } from './paths.js'
import { renderDemoApp } from './test-utils/render.js'
import {
  ANONYMOUS_SNAPSHOT,
  authenticatedSnapshot,
  createTestSession,
  readyFeatures,
} from './test-utils/session.js'
import type { TestSession } from './test-utils/session.js'

const SELF_TENANTS_PATH = '/api/v1/auth/me/tenants'
const PERMISSIONS_PATH = '/api/v1/authz/me/permissions'

const textI18n = createSpeedI18n({
  supportedLanguages: ['en-US', 'zh-CN'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [
    { namespace: ADMIN_UI_NAMESPACE, resources: adminUiResources },
    { namespace: ACCOUNT_UI_NAMESPACE, resources: accountUiResources },
  ],
})

const tAdmin = textI18n.getFixedT('en-US', ADMIN_UI_NAMESPACE)

const tAccount = textI18n.getFixedT('en-US', ACCOUNT_UI_NAMESPACE)

const tAuth = textI18n.getFixedT('en-US', AUTH_UI_NAMESPACE)

const tLayout = textI18n.getFixedT('en-US', LAYOUT_KIT_NAMESPACE)

const ORGANIZATION_FEATURES = readyFeatures(
  'authn.admin',
  'authn.invitations',
  'authn.admin.sso',
  'authz.tenantadmin',
  'settings.tenantadmin',
  'tenant.profile',
  'authn.serviceaccount',
)

interface TenantRow {
  readonly id: string
  readonly name: string
  readonly kind: 'business' | 'personal'
  readonly display_name?: string
}

interface PermissionAnswer {
  readonly platform: string[]
  readonly tenant: string[]
}

type TenantRoleRow = AuthzTenantAdminRoleView

function tenantRole(role: string): TenantRoleRow {
  return {
    role,
    builtin: false,
    tenant: 'acme',
    can_manage: true,
    description: '',
    member_count: null,
    permission_count: 0,
    created_at: '2026-10-01T00:00:00Z',
  }
}

type PermissionsFor = (
  name: string | null,
) => PermissionAnswer | Promise<PermissionAnswer>

function scriptReads(options: {
  readonly tenants: readonly TenantRow[]
  readonly tenantsFailed?: boolean
  readonly tenantsRead?: () => Promise<{ readonly tenants: readonly TenantRow[] }>
  readonly permissionsFor: PermissionsFor
  readonly roles?: readonly TenantRoleRow[]
  readonly impersonationGrant?: boolean
  readonly factors?: readonly unknown[]
  readonly sessionView?: Readonly<Record<string, unknown>>
}): { readonly requested: string[] } {
  const requested: string[] = []
  const request: RequestFn = <T,>(path: string): Promise<T> => {
    requested.push(path)
    if (path === SELF_TENANTS_PATH) {
      if (options.tenantsRead !== undefined) {
        return options.tenantsRead() as Promise<T>
      }
      return options.tenantsFailed === true
        ? Promise.reject(new Error('tenant read refused'))
        : Promise.resolve({ tenants: options.tenants } as T)
    }
    if (path === PERMISSIONS_PATH) {
      return Promise.resolve(
        options.permissionsFor(getCurrentTenantName()),
      ).then((answer) => answer as T)
    }
    if (path === '/api/v1/auth/factors' && options.factors !== undefined) {
      return Promise.resolve({ factors: options.factors } as T)
    }
    if (path === '/api/v1/auth/session' && options.sessionView !== undefined) {
      return Promise.resolve(options.sessionView as T)
    }
    if (path === '/api/v1/auth/impersonation') {
      return options.impersonationGrant === true
        ? Promise.resolve({
            grant: {
              id: 'grant-1',
              target: 'account-2',
              tenant: 'acme',
              started_at: '2026-10-15T12:00:00Z',
              ends_at: new Date(Date.now() + 60_000).toISOString(),
            },
          } as T)
        : Promise.reject(new Error('no impersonation'))
    }
    if (path.endsWith('/invitations')) {
      return Promise.resolve({ invitations: [], next_cursor: '' } as T)
    }
    if (path.endsWith('/members')) {
      return Promise.resolve({ members: [], next_cursor: '' } as T)
    }
    if (path.endsWith('/sso/providers')) {
      return Promise.resolve({ providers: [], next_cursor: '' } as T)
    }
    if (path.endsWith('/grants')) {
      return Promise.resolve({ grants: [] } as T)
    }
    if (path.endsWith('/roles')) {
      return Promise.resolve({ roles: options.roles ?? [] } as T)
    }
    if (path.endsWith('/permissions')) {
      return Promise.resolve({ permissions: [] } as T)
    }
    if (path.endsWith('/bindings')) {
      return Promise.resolve({ bindings: [] } as T)
    }
    if (path.endsWith('/settings')) {
      return Promise.resolve({
        settings: [],
        writable: true,
        read_only_reason: '',
      } as T)
    }
    if (path.endsWith('/service-accounts')) {
      return Promise.resolve({ entries: [], next_cursor: '' } as T)
    }
    if (path.endsWith('/profile')) {
      return Promise.resolve({
        profile: {
          id: 'acme',
          name: 'acme',
          display_name: '',
          description: '',
          contact_email: '',
          website: '',
          owner_account: '',
          owner_display_name: '',
          owner_username: '',
          status: 'active',
          created_at: '2026-01-01T00:00:00Z',
        },
      } as T)
    }
    return Promise.reject(new Error(`unexpected request: ${path}`))
  }
  bindRequestFn(request)
  return { requested }
}

async function flushReads(): Promise<void> {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0))
  })
}

function mountApp(options: {
  readonly path?: string
  readonly tenants: readonly TenantRow[]
  readonly tenantsFailed?: boolean
  readonly tenantsRead?: () => Promise<{ readonly tenants: readonly TenantRow[] }>
  readonly permissionsFor: PermissionsFor
  readonly roles?: readonly TenantRoleRow[]
  readonly impersonating?: boolean
  readonly impersonationGrant?: boolean
  readonly anonymous?: boolean
  readonly features?: ReturnType<typeof authenticatedSnapshot>['features']
  readonly featureRetry?: () => Promise<
    ReturnType<typeof authenticatedSnapshot>['features']
  >
  readonly factors?: readonly unknown[]
  readonly sessionView?: Readonly<Record<string, unknown>>
  readonly session?: Partial<
    Pick<
      AuthSession,
      'startAuthenticatedFlow' | 'answerFlow' | 'abandonFlow' | 'logout'
    >
  >
}): { readonly requested: string[]; readonly session: TestSession } {
  const target = options.path ?? '/'
  window.history.replaceState({}, '', target)
  const { requested } = scriptReads(options)
  const snapshot = authenticatedSnapshot({
    features: options.features ?? ORGANIZATION_FEATURES,
  })
  const session =
    options.anonymous === true
      ? createTestSession()
      : createTestSession(
          options.impersonating === true
            ? { ...snapshot, impersonating: true }
            : snapshot,
          undefined,
          options.featureRetry,
        )
  Object.assign(session, options.session)
  renderDemoApp({
    session,
    wrap: (app) => (
      <PlatformPermissions session={session}>{app}</PlatformPermissions>
    ),
  })
  return { requested, session }
}

async function switchOrganization(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
): Promise<void> {
  await user.click(screen.getByTestId('user-menu-trigger'))
  await user.click(await screen.findByRole('menuitem', { expanded: false }))
  await user.click(await screen.findByRole('menuitem', { name }))
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
}

interface OrganizationEntry {
  readonly menuHref: string | null
  readonly card: HTMLElement | null
}

async function organizationEntry(
  options: {
    readonly waitForEntry?: boolean
  } = {},
): Promise<OrganizationEntry> {
  const user = userEvent.setup()
  await user.click(screen.getByTestId('user-menu-trigger'))
  const menu = await screen.findByRole('menu')
  const item =
    options.waitForEntry === true
      ? await within(menu).findByRole('menuitem', {
          name: demoEnUS.nav.organizationAdmin,
        })
      : within(menu).queryByRole('menuitem', {
          name: demoEnUS.nav.organizationAdmin,
        })
  const menuHref = item?.getAttribute('href') ?? null
  await user.keyboard('{Escape}')
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  const card = within(screen.getByRole('main')).queryByText(
    demoEnUS.home.cards.organizationAdmin.title,
  )
  return { menuHref, card }
}

async function openOrganizationArea(): Promise<void> {
  const user = userEvent.setup()
  await user.click(screen.getByTestId('user-menu-trigger'))
  await user.click(
    await screen.findByRole('menuitem', { name: demoEnUS.nav.organizationAdmin }),
  )
  await waitFor(() =>
    expect(window.location.pathname).toMatch(/^\/organization\/admin\//),
  )
}

async function areaSidebar(): Promise<{
  readonly nav: HTMLElement
  readonly names: readonly string[]
  readonly hrefs: readonly (string | null)[]
}> {
  const nav = await screen.findByRole('navigation', {
    name: tLayout('appShell.navLabel'),
  })
  const links = within(nav).getAllByRole('link')
  return {
    nav,
    names: links.map((link) => link.textContent ?? ''),
    hrefs: links.map((link) => link.getAttribute('href')),
  }
}

function expectOrganizationAbsent(entry: OrganizationEntry): void {
  expect(entry.menuHref).toBeNull()
  expect(entry.card).toBeNull()
}

const ORGANIZATION_ENTRY_LABELS = [
  tAdmin('organization.nav.profile'),
  tAdmin('organization.nav.invitations'),
  tAdmin('organization.nav.sso'),
  tAdmin('organization.nav.roles'),
  tAdmin('organization.nav.settings'),
  tAdmin('organization.nav.serviceAccounts'),
] as const

const ALL_ORGANIZATION_PERMISSIONS = [
  'authn.membership.manage',
  'authn.idp.manage',
  'authz.tenant.role.read',
  'settings.tenant.read',
  'tenant.profile.read',
  'authn.tenant.client.manage',
] as const

beforeEach(() => {
  window.history.replaceState({}, '', '/')
  setCurrentTenant('acme')
  setTenantNames(new Map([['acme', 'acme']]))
  clearSelfTenants()
})

describe('the organization admin entry', () => {
  it('appears in the sidebar for a business tenant that grants the organization permissions', async () => {
    mountApp({
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: [...ALL_ORGANIZATION_PERMISSIONS],
      }),
    })
    await screen.findByText(demoEnUS.home.heading)

    const entry = await organizationEntry({ waitForEntry: true })
    expect(entry.menuHref).toBe('/organization/admin/profile')
    expect(entry.card).toBeInTheDocument()
    expect(entry.card?.closest('a')?.getAttribute('href')).toBe(entry.menuHref)

    const appNav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    expect(
      within(appNav)
        .getAllByRole('link')
        .map((link) => link.textContent),
    ).toEqual([demoEnUS.nav.home])
    expect(within(appNav).queryByText(demoEnUS.nav.organizationAdmin)).toBeNull()

    await openOrganizationArea()
    const sidebar = await areaSidebar()
    expect(sidebar.names).toEqual([
      demoEnUS.admin.backToApp,
      ...ORGANIZATION_ENTRY_LABELS,
    ])
    expect(sidebar.hrefs[0]).toBe('/')
  })

  it('offers the service accounts page to a caller holding only its tenant permission', async () => {
    mountApp({
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.tenant.client.manage'],
      }),
    })
    await screen.findByText(demoEnUS.home.heading)

    const entry = await organizationEntry({ waitForEntry: true })
    expect(entry.menuHref).toBe('/organization/admin/service-accounts')
    expect(entry.card).toBeInTheDocument()

    await openOrganizationArea()
    expect((await areaSidebar()).names).toEqual([
      demoEnUS.admin.backToApp,
      tAdmin('organization.nav.serviceAccounts'),
    ])
  })

  it('renders the organization service accounts page on its tenant permission alone', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/service-accounts',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.tenant.client.manage'],
      }),
    })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: tAdmin('serviceAccounts.title'),
      }),
    ).toBeInTheDocument()
    expect(requested).toContain('/api/v1/tenants/acme/service-accounts')
    expect(requested.some((path) => path.startsWith('/api/v1/system'))).toBe(
      false,
    )
  })

  it('does not appear for a personal tenant', async () => {
    setCurrentTenant('personal-account-1')
    setTenantNames(new Map([['personal-account-1', 'my-space']]))
    mountApp({
      tenants: [
        {
          id: 'personal-account-1',
          name: 'my-space',
          kind: 'personal',
        },
      ],
      permissionsFor: () => ({ platform: [], tenant: ['authn.membership.manage'] }),
    })
    await screen.findByText(demoEnUS.home.heading)
    await flushReads()
    expectOrganizationAbsent(await organizationEntry())
  })

  it('does not appear for the system tenant', async () => {
    setCurrentTenant('system')
    setTenantNames(new Map([['system', 'system']]))
    mountApp({
      tenants: [],
      permissionsFor: () => ({ platform: [], tenant: ['authn.membership.manage'] }),
    })
    await screen.findByText(demoEnUS.home.heading)
    await flushReads()
    expectOrganizationAbsent(await organizationEntry())
  })

  it('does not appear while the session impersonates another account', async () => {
    mountApp({
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({ platform: [], tenant: ['authn.membership.manage'] }),
      impersonating: true,
      impersonationGrant: true,
    })
    await screen.findByText(demoEnUS.home.heading)
    await waitFor(() => expect(getCurrentTenant()).toBe('acme'))
    await flushReads()
    expectOrganizationAbsent(await organizationEntry())
  })

  it('does not appear while the tenant permission read is pending', async () => {
    const { requested } = mountApp({
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => new Promise<PermissionAnswer>(() => undefined),
    })
    await screen.findByText(demoEnUS.home.heading)
    await waitFor(() => expect(requested).toContain(PERMISSIONS_PATH))
    await flushReads()
    expectOrganizationAbsent(await organizationEntry())
  })

  it('hides the entry while the set still belongs to the tenant just left', async () => {
    const user = userEvent.setup()
    let settleGlobex: (value: PermissionAnswer) => void = () => undefined
    const { requested } = mountApp({
      tenants: [
        { id: 'acme', name: 'acme', kind: 'business' },
        { id: 'globex', name: 'globex', kind: 'business' },
      ],
      permissionsFor: (name) =>
        name === 'acme'
          ? { platform: [], tenant: ['authn.membership.manage'] }
          : new Promise<PermissionAnswer>((resolve) => {
              settleGlobex = resolve
            }),
    })
    await screen.findByText(demoEnUS.home.heading)
    const beforeSwitch = await organizationEntry({ waitForEntry: true })
    expect(beforeSwitch.menuHref).toBe('/organization/admin/invitations')

    await switchOrganization(user, 'globex')

    await waitFor(() => expect(getCurrentTenant()).toBe('globex'))
    const whileStale = await organizationEntry()
    expect(whileStale.menuHref).toBeNull()

    settleGlobex({ platform: [], tenant: ['authn.membership.manage'] })
    const afterSwitch = await organizationEntry({ waitForEntry: true })
    expect(afterSwitch.menuHref).toBe('/organization/admin/invitations')
    expect(
      requested.filter((path) => path === PERMISSIONS_PATH),
    ).toHaveLength(2)
  })

  it('navigates to each organization page from the sidebar', async () => {
    const user = userEvent.setup()
    mountApp({
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: [...ALL_ORGANIZATION_PERMISSIONS],
      }),
    })
    await screen.findByText(demoEnUS.home.heading)

    const destinations = [
      [tAdmin('organization.nav.profile'), '/organization/admin/profile'],
      [tAdmin('organization.nav.invitations'), '/organization/admin/invitations'],
      [tAdmin('organization.nav.sso'), '/organization/admin/sso'],
      [tAdmin('organization.nav.roles'), '/organization/admin/roles'],
      [tAdmin('organization.nav.settings'), '/organization/admin/settings'],
      [tAdmin('organization.nav.serviceAccounts'), '/organization/admin/service-accounts'],
    ] as const
    await organizationEntry({ waitForEntry: true })
    await openOrganizationArea()
    for (const [label, path] of destinations) {
      const { nav } = await areaSidebar()
      await user.click(await within(nav).findByRole('link', { name: label }))
      await waitFor(() => expect(window.location.pathname).toBe(path))
    }
  })

  it('renders each organization entry as an anchor to its route', async () => {
    mountApp({
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: [...ALL_ORGANIZATION_PERMISSIONS],
      }),
    })
    await screen.findByText(demoEnUS.home.heading)

    const destinations = [
      [tAdmin('organization.nav.profile'), '/organization/admin/profile'],
      [tAdmin('organization.nav.invitations'), '/organization/admin/invitations'],
      [tAdmin('organization.nav.sso'), '/organization/admin/sso'],
      [tAdmin('organization.nav.roles'), '/organization/admin/roles'],
      [tAdmin('organization.nav.settings'), '/organization/admin/settings'],
      [tAdmin('organization.nav.serviceAccounts'), '/organization/admin/service-accounts'],
    ] as const
    await organizationEntry({ waitForEntry: true })
    await openOrganizationArea()
    const { nav } = await areaSidebar()
    const items = within(nav).getAllByRole('link').slice(1)
    expect(items).toHaveLength(destinations.length)
    destinations.forEach(([label, path], index) => {
      const item = items[index]
      if (item === undefined) {
        throw new Error(`the organization group has no entry at index ${index}`)
      }
      expect(item).toHaveTextContent(label)
      expect(item.tagName).toBe('A')
      expect(item).toHaveAttribute('href', path)
    })
  })

  it('leaves a modified click on an organization entry to the browser', async () => {
    mountApp({
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: [...ALL_ORGANIZATION_PERMISSIONS],
      }),
    })
    await screen.findByText(demoEnUS.home.heading)

    await organizationEntry({ waitForEntry: true })
    await openOrganizationArea()
    const { nav } = await areaSidebar()
    const item = await within(nav).findByRole('link', {
      name: tAdmin('organization.nav.invitations'),
    })
    let preventedByTheApp = true
    const cancelBrowserNavigation = (event: Event): void => {
      preventedByTheApp = event.defaultPrevented
      event.preventDefault()
    }
    document.addEventListener('click', cancelBrowserNavigation)
    try {
      fireEvent.click(item, { metaKey: true })
    } finally {
      document.removeEventListener('click', cancelBrowserNavigation)
    }
    expect(preventedByTheApp).toBe(false)
    expect(window.location.pathname).toBe('/organization/admin/profile')
  })
})

describe('the organization admin route admission', () => {
  it('renders a page only with the permission scoped to the current tenant', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({ platform: [], tenant: ['authn.membership.manage'] }),
    })
    expect(
      await screen.findByRole('heading', { name: tAdmin('invitations.title') }),
    ).toBeInTheDocument()
    expect(requested).toContain('/api/v1/tenants/acme/invitations')
    expect(requested.some((path) => path.startsWith('/api/v1/system'))).toBe(
      false,
    )
  })

  it('sends the viewer to the first page the tenant admits when the page code is unheld', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({ platform: [], tenant: ['authn.idp.manage'] }),
    })
    await waitFor(() =>
      expect(window.location.pathname).toBe('/organization/admin/sso'),
    )
    expect(
      await screen.findByRole('heading', { name: tAdmin('sso.title') }),
    ).toBeInTheDocument()
    expect(
      requested.some((path) => path.endsWith('/invitations')),
    ).toBe(false)
  })

  it('remounts the surface under the new tenant after a switch', async () => {
    const user = userEvent.setup()
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [
        { id: 'acme', name: 'acme', kind: 'business' },
        { id: 'globex', name: 'globex', kind: 'business' },
      ],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
    })
    const email = await screen.findByLabelText(
      tAdmin('invitations.issue.emailLabel'),
    )
    await user.type(email, 'draft@example.com')

    await switchOrganization(user, 'globex')
    await waitFor(() => expect(window.location.pathname).toBe('/'))

    await organizationEntry({ waitForEntry: true })
    await openOrganizationArea()
    expect(window.location.pathname).toBe('/organization/admin/invitations')
    expect(
      await screen.findByLabelText(tAdmin('invitations.issue.emailLabel')),
    ).toHaveValue('')
  })

  it('renders a retryable failure page with a heading when the caller tenant read fails', async () => {
    const user = userEvent.setup()
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [],
      tenantsFailed: true,
      permissionsFor: () => ({ platform: [], tenant: [] }),
    })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.organization.accessFailed.title,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('progressbar')).toBeNull()
    expect(
      screen.getByRole('button', {
        name: demoEnUS.organization.accessFailed.retry,
      }),
    ).toBeInTheDocument()

    expectOrganizationAbsent(await organizationEntry())

    const before = requested.filter((path) => path === SELF_TENANTS_PATH).length
    await user.click(
      screen.getByRole('button', {
        name: demoEnUS.organization.accessFailed.retry,
      }),
    )
    await waitFor(() =>
      expect(
        requested.filter((path) => path === SELF_TENANTS_PATH).length,
      ).toBeGreaterThan(before),
    )
  })

  it('renders the failure page when the permission read fails instead of sending the viewer home', async () => {
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => Promise.reject(new Error('permission read refused')),
    })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.organization.accessFailed.title,
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/organization/admin/invitations')
    expect(
      screen.getByRole('button', {
        name: demoEnUS.organization.accessFailed.retry,
      }),
    ).toBeInTheDocument()

    expectOrganizationAbsent(await organizationEntry())
  })

  it('renders the failure page when the feature document read failed', async () => {
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      features: { state: 'failed', error: new Error('feature read refused') },
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
    })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.organization.accessFailed.title,
      }),
    ).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent(
      demoEnUS.organization.accessFailed.title,
    )
    await flushReads()
    expectOrganizationAbsent(await organizationEntry())
    expect(window.location.pathname).toBe('/organization/admin/invitations')
  })

  it('lands on the waiting view while the retry re-reads, then back on the retry when it fails again', async () => {
    const user = userEvent.setup()
    let settleFeatures!: (
      state: ReturnType<typeof authenticatedSnapshot>['features'],
    ) => void
    const featureRetry = new Promise<
      ReturnType<typeof authenticatedSnapshot>['features']
    >((resolve) => {
      settleFeatures = resolve
    })
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      features: { state: 'failed', error: new Error('feature read refused') },
      featureRetry: () => featureRetry,
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
    })
    const retry = await screen.findByRole('button', {
      name: demoEnUS.organization.accessFailed.retry,
    })

    await user.click(retry)

    expect(document.activeElement).not.toBe(document.body)
    expect(document.activeElement).toHaveAccessibleName(
      demoEnUS.organization.accessPending,
    )

    await act(async () => {
      settleFeatures({ state: 'failed', error: new Error('still unavailable') })
    })

    const retryAgain = await screen.findByRole('button', {
      name: demoEnUS.organization.accessFailed.retry,
    })
    await waitFor(() => expect(retryAgain).toHaveFocus())
    expect(document.activeElement).not.toBe(document.body)
  })

  it('lands on the page heading when the retry succeeds', async () => {
    const user = userEvent.setup()
    let settleFeatures!: (
      state: ReturnType<typeof authenticatedSnapshot>['features'],
    ) => void
    const featureRetry = new Promise<
      ReturnType<typeof authenticatedSnapshot>['features']
    >((resolve) => {
      settleFeatures = resolve
    })
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      features: { state: 'failed', error: new Error('feature read refused') },
      featureRetry: () => featureRetry,
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
    })
    const retry = await screen.findByRole('button', {
      name: demoEnUS.organization.accessFailed.retry,
    })

    await user.click(retry)
    expect(document.activeElement).toHaveAccessibleName(
      demoEnUS.organization.accessPending,
    )

    await act(async () => {
      settleFeatures(ORGANIZATION_FEATURES)
    })

    const heading = await screen.findByRole('heading', {
      name: tAdmin('invitations.title'),
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading.closest('main')).not.toBeNull()
  })

  it('leaves focus where the operator moved it when the retry fails again', async () => {
    const user = userEvent.setup()
    let settleFeatures!: (
      state: ReturnType<typeof authenticatedSnapshot>['features'],
    ) => void
    const featureRetry = new Promise<
      ReturnType<typeof authenticatedSnapshot>['features']
    >((resolve) => {
      settleFeatures = resolve
    })
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      features: { state: 'failed', error: new Error('feature read refused') },
      featureRetry: () => featureRetry,
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
    })
    const retry = await screen.findByRole('button', {
      name: demoEnUS.organization.accessFailed.retry,
    })
    await user.click(retry)
    expect(document.activeElement).toHaveAccessibleName(
      demoEnUS.organization.accessPending,
    )

    const elsewhere = document.createElement('button')
    elsewhere.textContent = 'elsewhere'
    document.body.appendChild(elsewhere)
    try {
      elsewhere.focus()
      await act(async () => {
        settleFeatures({
          state: 'failed',
          error: new Error('still unavailable'),
        })
      })
      const retryAgain = await screen.findByRole('button', {
        name: demoEnUS.organization.accessFailed.retry,
      })
      expect(elsewhere).toHaveFocus()
      expect(retryAgain).not.toHaveFocus()
    } finally {
      elsewhere.remove()
    }
  })

  it('still sends a personal tenant direct visit to the tenant home', async () => {
    setCurrentTenant('personal-account-1')
    setTenantNames(new Map([['personal-account-1', 'my-space']]))
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [
        {
          id: 'personal-account-1',
          name: 'my-space',
          kind: 'personal',
        },
      ],
      permissionsFor: () => ({ platform: [], tenant: [] }),
    })
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(
      screen.queryByRole('heading', { name: tAdmin('invitations.title') }),
    ).toBeNull()
    expect(
      screen.queryByRole('heading', {
        name: demoEnUS.organization.accessFailed.title,
      }),
    ).toBeNull()
  })

  it('still sends the system tenant direct visit to the tenant home', async () => {
    setCurrentTenant('system')
    setTenantNames(new Map([['system', 'system']]))
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [],
      permissionsFor: () => ({ platform: [], tenant: [] }),
    })
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(
      screen.queryByRole('heading', { name: tAdmin('invitations.title') }),
    ).toBeNull()
    expect(
      screen.queryByRole('heading', {
        name: demoEnUS.organization.accessFailed.title,
      }),
    ).toBeNull()
  })

  it('still sends an impersonating viewer direct visit to the tenant home', async () => {
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
      impersonating: true,
      impersonationGrant: true,
    })
    await waitFor(() => expect(getCurrentTenant()).toBe('acme'))
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(
      screen.queryByRole('heading', { name: tAdmin('invitations.title') }),
    ).toBeNull()
    expect(
      screen.queryByRole('heading', {
        name: demoEnUS.organization.accessFailed.title,
      }),
    ).toBeNull()
  })

  it('still denies an anonymous direct visit', async () => {
    setCurrentTenant(null)
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [],
      permissionsFor: () => ({ platform: [], tenant: [] }),
      anonymous: true,
    })
    expect(
      await screen.findByRole('heading', { name: demoEnUS.signIn.heading }),
    ).toBeInTheDocument()
    await flushReads()
    expect(window.location.pathname).toBe('/organization/admin/invitations')
    expect(
      screen.queryByRole('heading', { name: tAdmin('invitations.title') }),
    ).toBeNull()
  })

  it('keeps the organization path when a re-login exit ends the session', async () => {
    const { session } = mountApp({
      path: '/organization/admin/service-accounts',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.tenant.client.manage'],
      }),
    })
    await screen.findByRole('heading', {
      level: 1,
      name: tAdmin('serviceAccounts.title'),
    })

    act(() => {
      session.set({
        ...ANONYMOUS_SNAPSHOT,
        signInAgain: { loginName: 'alice' },
      })
    })
    await flushReads()

    expect(window.location.pathname).toBe(
      '/organization/admin/service-accounts',
    )
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByLabelText(tAuth('passwordSignIn.identifierLabel')),
    ).toHaveValue('alice')
    expect(screen.queryByText(demoEnUS.signIn.sessionEnded)).toBeNull()

    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })
    await flushReads()

    expect(window.location.pathname).toBe(
      '/organization/admin/service-accounts',
    )
    expect(
      screen.getByRole('heading', { level: 1, name: demoEnUS.signIn.heading }),
    ).toBeInTheDocument()
  })

  it('keeps the organization path when the viewer signs out from the account menu', async () => {
    const user = userEvent.setup()
    const { session } = mountApp({
      path: '/organization/admin/service-accounts',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.tenant.client.manage'],
      }),
    })
    Object.assign(session, {
      logout: (): Promise<void> => {
        session.set(ANONYMOUS_SNAPSHOT)
        return Promise.resolve()
      },
    })
    await screen.findByRole('heading', {
      level: 1,
      name: tAdmin('serviceAccounts.title'),
    })

    await user.click(screen.getByTestId('user-menu-trigger'))
    await user.click(
      await screen.findByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
    )
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByText(demoEnUS.signIn.sessionEnded)).toBeNull()
    await flushReads()
    expect(window.location.pathname).toBe(
      '/organization/admin/service-accounts',
    )
  })

  it('denies an ordinary member with no organization permission', async () => {
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({ platform: [], tenant: [] }),
    })
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    await flushReads()
    expectOrganizationAbsent(await organizationEntry())
    expect(
      screen.queryByRole('heading', { name: tAdmin('invitations.title') }),
    ).toBeNull()
  })

  it('denies the surface when no organization declaration is served', async () => {
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      features: readyFeatures(),
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
    })
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expectOrganizationAbsent(await organizationEntry())
    expect(
      screen.queryByRole('heading', { name: tAdmin('invitations.title') }),
    ).toBeNull()
  })

  it('does not admit the page while the feature document is not ready', async () => {
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      features: { state: 'pending' },
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
    })
    await flushReads()
    expectOrganizationAbsent(await organizationEntry())
    expect(
      screen.queryByRole('heading', { name: tAdmin('invitations.title') }),
    ).toBeNull()
  })

  it('serves the organization SSO page without reading any platform asset', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/sso',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({ platform: [], tenant: ['authn.idp.manage'] }),
    })
    expect(
      await screen.findByRole('heading', { name: tAdmin('sso.title') }),
    ).toBeInTheDocument()
    expect(requested).toContain('/api/v1/tenants/acme/sso/providers')
    expect(requested.some((path) => path.startsWith('/api/v1/system'))).toBe(
      false,
    )
  })

  it('serves the organization roles page from the tenant namespace only', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/roles',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authz.tenant.role.read'],
      }),
    })
    expect(
      await screen.findByRole('heading', {
        name: tAdmin('organization.nav.roles'),
      }),
    ).toBeInTheDocument()
    expect(requested).toContain('/api/v1/tenants/acme/roles')
    expect(requested).toContain('/api/v1/tenants/acme/permissions')
    expect(requested).not.toContain('/api/v1/tenants/acme/bindings')
    expect(requested.some((path) => path.startsWith('/api/v1/system'))).toBe(
      false,
    )
  })

  it('renders a host-configured protected role read-only', async () => {
    mountApp({
      path: '/organization/admin/roles',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      roles: [tenantRole('tenant-admin'), tenantRole('editor')],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authz.tenant.role.read'],
      }),
    })
    expect(
      await screen.findByRole('heading', {
        name: tAdmin('organization.nav.roles'),
      }),
    ).toBeInTheDocument()
    expect(await screen.findByText('tenant-admin')).toBeInTheDocument()

    const user = userEvent.setup()
    await user.click(
      screen.getByRole('button', {
        name: tAdmin('permissions.roles.actionsAria', { role: 'tenant-admin' }),
      }),
    )
    const lockedMenu = await screen.findByRole('menu')
    expect(
      within(lockedMenu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([tAdmin('permissions.roles.viewGrants')])
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    expect(
      screen.getByText(tAdmin('permissions.roles.protectedReadOnly')),
    ).toBeInTheDocument()

    const editorActions = screen.getByRole('button', {
      name: tAdmin('permissions.roles.actionsAria', { role: 'editor' }),
    })
    expect(editorActions).toBeEnabled()
    expect(editorActions).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(editorActions)
    expect(
      await screen.findByRole('menuitem', {
        name: tAdmin('permissions.roles.manageGrants'),
      }),
    ).toBeEnabled()
    expect(
      screen.getByRole('menuitem', {
        name: tAdmin('permissions.roles.remove'),
      }),
    ).toBeEnabled()
  })

  it('serves the organization settings page from the tenant namespace only', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/settings',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['settings.tenant.read'],
      }),
    })
    expect(
      await screen.findByRole('heading', {
        name: tAdmin('organization.nav.settings'),
      }),
    ).toBeInTheDocument()
    expect(requested).toContain('/api/v1/tenants/acme/settings')
    expect(requested).not.toContain('/api/v1/system/settings')
    expect(requested.some((path) => path.startsWith('/api/v1/system'))).toBe(
      false,
    )
  })

  it('sends a viewer without the roles code to the first page they may open', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/roles',
      tenants: [{ id: 'acme', name: 'acme', kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['settings.tenant.read'],
      }),
    })
    await waitFor(() =>
      expect(window.location.pathname).toBe('/organization/admin/settings'),
    )
    expect(
      await screen.findByRole('heading', {
        name: tAdmin('organization.nav.settings'),
      }),
    ).toBeInTheDocument()
    expect(requested).not.toContain('/api/v1/tenants/acme/roles')
  })

  it('names the organization first in the breadcrumb without linking it', async () => {
    const organizationName = 'acme'
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [{ id: 'acme', name: organizationName, kind: 'business' }],
      permissionsFor: () => ({
        platform: [],
        tenant: ['authn.membership.manage'],
      }),
    })
    await screen.findByRole('heading', { name: tAdmin('invitations.title') })
    const trail = within(
      screen.getByRole('navigation', { name: 'Breadcrumb' }),
    )
    expect(
      trail.queryByRole('link', { name: demoEnUS.nav.home }),
    ).toBeNull()
    expect(trail.getByText(organizationName)).toBeInTheDocument()
    expect(
      trail.queryByRole('link', { name: organizationName }),
    ).toBeNull()
    expect(trail.getByText(organizationName)).not.toHaveAttribute('aria-current')
  })
})

const ACTIVE_FACTOR = {
  id: 'factor-1',
  kind: 'totp',
  label: 'Authenticator app',
  status: 'active',
  created_at: '2026-01-01T00:00:00Z',
}

function strengthRefusal(code: string): Promise<never> {
  return Promise.reject(new ApiError({ status: 401, code, attempts: 1 }))
}

function refusedTitle(reason: 'mfa' | 'sso', organization: string): string {
  return demoEnUS.organization.refused[reason].title.replace(
    '{{organization}}',
    organization,
  )
}

async function settlePermissionRead(requested: readonly string[]): Promise<void> {
  await waitFor(() => expect(requested).toContain(PERMISSIONS_PATH))
  await flushReads()
}

function scriptedStepUp(
  onElevated: () => void,
): Pick<AuthSession, 'startAuthenticatedFlow' | 'answerFlow' | 'abandonFlow'> {
  return {
    startAuthenticatedFlow: () =>
      Promise.resolve({
        seq: 1,
        state: 'second',
        next: {
          kind: 'factor',
          factors: [
            { id: 'factor-1', kind: 'totp', label: 'Authenticator app' },
          ],
        },
      } as AuthnFlowState),
    answerFlow: (request) => {
      if (request.seq === 1) {
        return Promise.resolve({
          seq: 2,
          state: 'second',
          next: {
            kind: 'challenge',
            fields: [{ name: 'code', kind: 'text' }],
          },
        } as AuthnFlowState)
      }
      onElevated()
      return Promise.resolve({
        state: 'elevated',
        token_type: 'Bearer',
        access_token: 'access-2',
        expires_in: 3600,
      } as AuthnFlowState)
    },
    abandonFlow: () => Promise.resolve(),
  }
}

async function openStepUpAtCode(
  user: ReturnType<typeof userEvent.setup>,
): Promise<HTMLElement> {
  await user.click(
    await screen.findByRole('button', {
      name: demoEnUS.organization.refused.mfa.action,
    }),
  )
  const dialog = await screen.findByRole('dialog', {
    name: tAccount('mfa.stepUp.title'),
  })
  await user.click(
    await within(dialog).findByRole('button', {
      name: tAccount('mfa.factor.kind.totp'),
    }),
  )
  await user.type(
    await within(dialog).findByLabelText(tAccount('flowStep.codeLabel')),
    '123456',
  )
  return dialog
}

function expectNoFailurePage(): void {
  expect(
    screen.queryByRole('heading', {
      level: 1,
      name: demoEnUS.organization.accessFailed.title,
    }),
  ).toBeNull()
  expect(
    screen.queryByRole('button', {
      name: demoEnUS.organization.accessFailed.retry,
    }),
  ).toBeNull()
}

const ACME_CORP: TenantRow = {
  id: 'acme',
  name: 'acme',
  kind: 'business',
  display_name: 'Acme Corp',
}

describe('the organization admin strength refusal', () => {
  it('names the two-step verification refusal instead of the failure page', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      permissionsFor: () =>
        strengthRefusal('authn.insufficient_user_authentication'),
    })
    await settlePermissionRead(requested)

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: refusedTitle('mfa', 'Acme Corp'),
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(demoEnUS.organization.refused.mfa.description),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: demoEnUS.organization.refused.mfa.action,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
    const trail = within(
      screen.getByRole('navigation', { name: 'Breadcrumb' }),
    )
    expect(trail.getAllByRole('listitem')[0]).toHaveTextContent('Acme Corp')
    expectNoFailurePage()
    expect(window.location.pathname).toBe('/organization/admin/invitations')

    const sidebar = await areaSidebar()
    expect(sidebar.names).toEqual([
      demoEnUS.admin.backToApp,
      demoEnUS.nav.organizationAdmin,
    ])
    expect(sidebar.hrefs[1]).toBe(ORGANIZATION_ADMIN_PREFIX)
    expect(within(sidebar.nav).getAllByRole('link')[1]).toHaveAttribute(
      'aria-current',
      'page',
    )
  })

  it('names the enterprise sign-in refusal instead of the failure page', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      permissionsFor: () => strengthRefusal('authn.sso_required'),
    })
    await settlePermissionRead(requested)

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: refusedTitle('sso', 'Acme Corp'),
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(demoEnUS.organization.refused.sso.description),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: demoEnUS.organization.refused.sso.action,
      }),
    ).toBeInTheDocument()
    expectNoFailurePage()
    expect(window.location.pathname).toBe('/organization/admin/invitations')

    const sidebar = await areaSidebar()
    expect(sidebar.names).toEqual([
      demoEnUS.admin.backToApp,
      demoEnUS.nav.organizationAdmin,
    ])
    expect(sidebar.hrefs[1]).toBe(ORGANIZATION_ADMIN_PREFIX)
    expect(within(sidebar.nav).getAllByRole('link')[1]).toHaveAttribute(
      'aria-current',
      'page',
    )
  })

  it('opens the step-up dialog and returns focus to the action on cancel', async () => {
    const user = userEvent.setup()
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      factors: [ACTIVE_FACTOR],
      permissionsFor: () =>
        strengthRefusal('authn.insufficient_user_authentication'),
      session: {
        startAuthenticatedFlow: () =>
          Promise.resolve({
            seq: 1,
            state: 'second',
            next: {
              kind: 'factor',
              factors: [
                { id: 'factor-1', kind: 'totp', label: 'Authenticator app' },
              ],
            },
          } as AuthnFlowState),
        abandonFlow: () => Promise.resolve(),
      },
    })
    const action = await screen.findByRole('button', {
      name: demoEnUS.organization.refused.mfa.action,
    })

    await user.click(action)
    const dialog = await screen.findByRole('dialog', {
      name: tAccount('mfa.stepUp.title'),
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: tAccount('mfa.stepUp.cancelLabel'),
      }),
    )

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(action).toHaveFocus())
  })

  it('points an account without a factor to the account security page', async () => {
    const user = userEvent.setup()
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      factors: [],
      sessionView: {
        authenticated: true,
        session_id: 'session-1',
        account_id: 'account-1',
        methods: ['pwd'],
        assurance: 'single',
        auth_time: new Date().toISOString(),
      },
      permissionsFor: () =>
        strengthRefusal('authn.insufficient_user_authentication'),
    })
    await user.click(
      await screen.findByRole('button', {
        name: demoEnUS.organization.refused.mfa.action,
      }),
    )

    const dialog = await screen.findByRole('dialog', {
      name: tAccount('mfa.stepUp.title'),
    })
    expect(
      await within(dialog).findByText(tAccount('mfa.stepUp.noFactor')),
    ).toBeInTheDocument()
    expect(
      within(dialog).getByRole('link', {
        name: tAccount('mfa.stepUp.accountSettingsLink'),
      }),
    ).toHaveAttribute('href', '/account/security')
  })

  it('points an account without a factor to the account security page on the first opening of a stale session', async () => {
    const user = userEvent.setup()
    const startAuthenticatedFlow = vi.fn(() =>
      Promise.resolve({
        seq: 1,
        state: 'first',
        next: {
          kind: 'challenge',
          fields: [{ name: 'password', kind: 'password', secret: true }],
        },
      } as AuthnFlowState),
    )
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      factors: [],
      sessionView: {
        authenticated: true,
        session_id: 'session-1',
        account_id: 'account-1',
        methods: ['pwd'],
        assurance: 'single',
        auth_time: new Date(Date.now() - 6 * 60 * 1000).toISOString(),
      },
      permissionsFor: () =>
        strengthRefusal('authn.insufficient_user_authentication'),
      session: { startAuthenticatedFlow },
    })
    await settlePermissionRead(requested)
    const readsBefore = requested.filter(
      (path) => path === PERMISSIONS_PATH,
    ).length
    await user.click(
      await screen.findByRole('button', {
        name: demoEnUS.organization.refused.mfa.action,
      }),
    )

    const dialog = await screen.findByRole('dialog', {
      name: tAccount('mfa.stepUp.title'),
    })
    expect(
      await within(dialog).findByText(tAccount('mfa.stepUp.noFactor')),
    ).toBeInTheDocument()
    expect(
      within(dialog).getByRole('link', {
        name: tAccount('mfa.stepUp.accountSettingsLink'),
      }),
    ).toHaveAttribute('href', '/account/security')
    expect(startAuthenticatedFlow).not.toHaveBeenCalled()
    expect(requested).not.toContain('/api/v1/auth/session')
    expect(requested.filter((path) => path === PERMISSIONS_PATH)).toHaveLength(
      readsBefore,
    )
  })

  it('reads the permissions again after the step-up and opens the page it was asked for', async () => {
    const user = userEvent.setup()
    let elevated = false
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      factors: [ACTIVE_FACTOR],
      permissionsFor: () =>
        elevated
          ? { platform: [], tenant: ['authn.membership.manage'] }
          : strengthRefusal('authn.insufficient_user_authentication'),
      session: scriptedStepUp(() => {
        elevated = true
      }),
    })
    const dialog = await openStepUpAtCode(user)
    const readsBefore = requested.filter(
      (path) => path === PERMISSIONS_PATH,
    ).length

    await user.click(
      within(dialog).getByRole('button', {
        name: tAccount('mfa.stepUp.confirmLabel'),
      }),
    )

    const heading = await screen.findByRole('heading', {
      level: 1,
      name: tAdmin('invitations.title'),
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(
      requested.filter((path) => path === PERMISSIONS_PATH).length,
    ).toBeGreaterThan(readsBefore)
    expect(window.location.pathname).toBe('/organization/admin/invitations')
  })

  it('returns focus to the action when the permissions are still refused after the step-up', async () => {
    const user = userEvent.setup()
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      factors: [ACTIVE_FACTOR],
      permissionsFor: () =>
        strengthRefusal('authn.insufficient_user_authentication'),
      session: scriptedStepUp(() => undefined),
    })
    const dialog = await openStepUpAtCode(user)
    const readsBefore = requested.filter(
      (path) => path === PERMISSIONS_PATH,
    ).length

    await user.click(
      within(dialog).getByRole('button', {
        name: tAccount('mfa.stepUp.confirmLabel'),
      }),
    )

    await waitFor(() =>
      expect(
        requested.filter((path) => path === PERMISSIONS_PATH).length,
      ).toBeGreaterThan(readsBefore),
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', {
          name: demoEnUS.organization.refused.mfa.action,
        }),
      ).toHaveFocus(),
    )
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(
      screen.getByRole('heading', {
        level: 1,
        name: refusedTitle('mfa', 'Acme Corp'),
      }),
    ).toBeInTheDocument()
  })

  it('keeps the re-login action focused and busy while the session ends', async () => {
    const user = userEvent.setup()
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      permissionsFor: () => strengthRefusal('authn.sso_required'),
      session: { logout: () => new Promise<void>(() => undefined) },
    })
    const action = await screen.findByRole('button', {
      name: demoEnUS.organization.refused.sso.action,
    })

    await user.click(action)

    expect(action).toHaveAttribute('aria-busy', 'true')
    expect(action).toHaveAttribute('aria-disabled', 'true')
    expect(document.activeElement).toBe(action)
  })

  it('keeps the failure page for a 401 that names no strength requirement', async () => {
    const { requested } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      permissionsFor: () =>
        Promise.reject(
          new ApiError({ status: 401, code: 'client.http.401', attempts: 1 }),
        ),
    })
    await settlePermissionRead(requested)

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.organization.accessFailed.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: demoEnUS.organization.accessFailed.retry,
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', { name: refusedTitle('mfa', 'Acme Corp') }),
    ).toBeNull()
    expect(
      screen.queryByRole('heading', { name: refusedTitle('sso', 'Acme Corp') }),
    ).toBeNull()
  })

  it('ends the session for the enterprise sign-in without a local challenge', async () => {
    const user = userEvent.setup()
    const logout = vi.fn(() => Promise.resolve())
    mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      factors: [ACTIVE_FACTOR],
      permissionsFor: () => strengthRefusal('authn.sso_required'),
      session: { logout },
    })

    await user.click(
      await screen.findByRole('button', {
        name: demoEnUS.organization.refused.sso.action,
      }),
    )

    expect(logout).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByText(tAccount('mfa.stepUp.title'))).toBeNull()
    expect(screen.queryByText(tAccount('mfa.factor.kind.totp'))).toBeNull()
  })

  it('lands the enterprise sign-in action on the sign-in page with the username filled in and no notice', async () => {
    const user = userEvent.setup()
    const { session } = mountApp({
      path: '/organization/admin/invitations',
      tenants: [ACME_CORP],
      permissionsFor: () => strengthRefusal('authn.sso_required'),
    })
    Object.assign(session, {
      logout: (options?: { readonly signInAgain?: boolean }): Promise<void> => {
        session.set(
          options?.signInAgain === true
            ? { ...ANONYMOUS_SNAPSHOT, signInAgain: { loginName: 'alice' } }
            : ANONYMOUS_SNAPSHOT,
        )
        return Promise.resolve()
      },
    })

    await user.click(
      await screen.findByRole('button', {
        name: demoEnUS.organization.refused.sso.action,
      }),
    )

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByText(demoEnUS.signIn.sessionEnded)).toBeNull()
    expect(
      screen.getByLabelText(tAuth('passwordSignIn.identifierLabel')),
    ).toHaveValue('alice')
    expect(window.location.pathname).toBe('/organization/admin/invitations')
  })

  it('keeps the home card under a two-step verification refusal and leads it to the refusal page', async () => {
    const user = userEvent.setup()
    const { requested } = mountApp({
      tenants: [ACME_CORP],
      permissionsFor: () =>
        strengthRefusal('authn.insufficient_user_authentication'),
    })
    await screen.findByText(demoEnUS.home.heading)
    await settlePermissionRead(requested)

    const card = within(screen.getByRole('main')).queryByText(
      demoEnUS.home.cards.organizationAdmin.title,
    )
    expect(card).toBeInTheDocument()
    const anchor = card?.closest('a') ?? null
    expect(anchor).toHaveAttribute('href', '/organization/admin/profile')

    await user.click(anchor as HTMLElement)
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: refusedTitle('mfa', 'Acme Corp'),
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/organization/admin/profile')
  })

  it.each([
    ['two-step verification', 'authn.insufficient_user_authentication', 'mfa'],
    ['enterprise sign-in', 'authn.sso_required', 'sso'],
  ] as const)(
    'keeps the account menu entry under a %s refusal and leads it to the refusal page',
    async (_label, code, reason) => {
      const { requested } = mountApp({
        tenants: [ACME_CORP],
        permissionsFor: () => strengthRefusal(code),
      })
      await screen.findByText(demoEnUS.home.heading)
      await settlePermissionRead(requested)

      const entry = await organizationEntry({ waitForEntry: true })
      expect(entry.menuHref).toBe(ORGANIZATION_ADMIN_PREFIX)

      const user = userEvent.setup()
      await user.click(screen.getByTestId('user-menu-trigger'))
      await user.click(
        await screen.findByRole('menuitem', {
          name: demoEnUS.nav.organizationAdmin,
        }),
      )
      expect(
        await screen.findByRole('heading', {
          level: 1,
          name: refusedTitle(reason, 'Acme Corp'),
        }),
      ).toBeInTheDocument()
      expect(window.location.pathname).toBe(ORGANIZATION_ADMIN_PREFIX)
    },
  )

  it.each([
    ['two-step verification', 'authn.insufficient_user_authentication', 'mfa'],
    ['enterprise sign-in', 'authn.sso_required', 'sso'],
  ] as const)(
    'keeps the sidebar account menu entry under a %s refusal and leads it to the refusal page',
    async (_label, code, reason) => {
      const { requested } = mountApp({
        tenants: [ACME_CORP],
        permissionsFor: () => strengthRefusal(code),
      })
      await screen.findByText(demoEnUS.home.heading)
      await settlePermissionRead(requested)

      const user = userEvent.setup()
      await user.click(await screen.findByTestId('account-entry-trigger'))
      const entry = await screen.findByRole('menuitem', {
        name: demoEnUS.nav.organizationAdmin,
      })
      expect(entry).toHaveAttribute('href', ORGANIZATION_ADMIN_PREFIX)
      await user.click(entry)
      expect(
        await screen.findByRole('heading', {
          level: 1,
          name: refusedTitle(reason, 'Acme Corp'),
        }),
      ).toBeInTheDocument()
      expect(window.location.pathname).toBe(ORGANIZATION_ADMIN_PREFIX)
    },
  )

  it('keeps the home card under an enterprise sign-in refusal', async () => {
    const { requested } = mountApp({
      tenants: [ACME_CORP],
      permissionsFor: () => strengthRefusal('authn.sso_required'),
    })
    await screen.findByText(demoEnUS.home.heading)
    await settlePermissionRead(requested)

    expect(
      within(screen.getByRole('main'))
        .queryByText(demoEnUS.home.cards.organizationAdmin.title)
        ?.closest('a'),
    ).toHaveAttribute('href', '/organization/admin/profile')
  })

  it('drops the home card when the permission read fails for another reason', async () => {
    const { requested } = mountApp({
      tenants: [ACME_CORP],
      permissionsFor: () =>
        Promise.reject(
          new ApiError({ status: 503, code: 'client.http.503', attempts: 1 }),
        ),
    })
    await screen.findByText(demoEnUS.home.heading)
    await settlePermissionRead(requested)

    expectOrganizationAbsent(await organizationEntry())
  })
})
