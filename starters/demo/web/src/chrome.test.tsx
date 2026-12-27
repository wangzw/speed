import {
  act,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactElement } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import {
  attachSession,
  tenantQueryKey,
  TenantProvider,
  useAuthState,
} from '@speed/auth-core'
import type { AuthDomain } from '@speed/auth-core'
import { LAYOUT_KIT_NAMESPACE, type AppShellNavItem } from '@speed/layout-kit'
import {
  createQueryClient,
  createSpeedI18n,
  SpeedAppProviders,
} from '@speed/product-shell/bootstrap'
import type { SpeedAppServices } from '@speed/product-shell/bootstrap'
import { RouteProvider, useRouteLinkProps } from '@speed/route-kit'
import {
  NOTIFICATION_UI_NAMESPACE,
  notificationUiResources,
} from '@speed/notification-ui'
import { TENANCY_UI_NAMESPACE, tenancyUiResources } from '@speed/tenancy-ui'
import { AppServicesProvider } from './app-services.js'
import {
  COLOR_MODE_STORAGE_KEY,
  getCurrentTenantName,
  getCurrentTenant,
  getRecordedTenantDisplayName,
  getRecordedTenantKind,
  initialColorModePreference,
  persistColorModePreference,
  readStoredColorModePreference,
  setCurrentTenant,
  setTenantName,
  setTenantNames,
  tenantDisplayName,
  TenantRosterFailure,
  UserMenu,
  useTenantSelection,
} from './chrome.js'
import type { AccountMenuDestination, DemoTenant } from './chrome.js'
import { createBackend } from './a11y/backends.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import demoZhCN from './locales/zh-CN.json' with { type: 'json' }
import { ACCOUNT_SECTION_PATHS } from './paths.js'
import { PlatformPermissions } from './platform-permissions.js'
import { DEMO_NAMESPACE, demoResources } from './resources.js'
import { mockMatchMedia } from './test-utils/matchMedia.js'
import { createHarnessClient, renderDemoApp } from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
  readyFeatures,
} from './test-utils/session.js'
import type { TestSession } from './test-utils/session.js'

const tLayout = createSpeedI18n({
  supportedLanguages: ['en-US', 'zh-CN'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
}).getFixedT('en-US', LAYOUT_KIT_NAMESPACE)

afterEach(() => {
  setTenantNames(new Map())
  setCurrentTenant(null)
  mockMatchMedia(true)
})

describe('the current tenant', () => {
  it('holds the name the request surface announces', () => {
    setCurrentTenant('acme-inc')
    expect(getCurrentTenant()).toBe('acme-inc')
    expect(getCurrentTenantName()).toBe('acme-inc')
  })

  it('announces nothing with no current tenant', () => {
    setCurrentTenant(null)
    expect(getCurrentTenant()).toBeNull()
    expect(getCurrentTenantName()).toBeNull()
  })

  it('records an operation answer’s kind and keeps it across a roster read', () => {
    setTenantName('acme', 'business')
    expect(getRecordedTenantKind('acme')).toBe('business')

    setTenantNames(new Map([['acme', 'Acme Inc.']]))
    expect(getRecordedTenantKind('acme')).toBe('business')
    expect(getRecordedTenantKind('unknown')).toBeNull()
  })

  it('records the roster display name and renders it in preference to the name', () => {
    setTenantNames(new Map([['acme', 'Acme Incorporated']]))
    expect(getRecordedTenantDisplayName('acme')).toBe('Acme Incorporated')
    expect(getRecordedTenantDisplayName('unknown')).toBeNull()

    expect(
      tenantDisplayName(
        {
          id: 'acme-inc',
          name: 'Acme Incorporated',
          displayName: 'Acme Incorporated',
        },
        'Organization',
      ),
    ).toBe('Acme Incorporated')
    expect(
      tenantDisplayName({ id: 'acme-inc', name: 'acme-inc' }, 'Organization'),
    ).toBe('acme-inc')
    expect(
      tenantDisplayName(
        {
          id: 'my-space',
          name: 'my-space',
          kind: 'personal',
          displayName: 'The account space',
        },
        'Ada Lovelace',
      ),
    ).toBe('Ada Lovelace')
  })
})

function installStorageDouble(): Map<string, string> {
  const entries = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => entries.get(key) ?? null,
    setItem: (key: string, value: string) => {
      entries.set(key, value)
    },
    removeItem: (key: string) => {
      entries.delete(key)
    },
    clear: () => entries.clear(),
  })
  return entries
}

describe('the tenant switch permission reset', () => {
  afterEach(() => {
    setCurrentTenant(null)
    attachSession(createTestSession())
  })

  it('clears the tenant set synchronously, so no frame pairs the new tenant with it', async () => {
    const base = createTestSession(
      authenticatedSnapshot({ tenant: ['acme:read'], system: ['audit.read'] }),
    )
    const writes: { domain: AuthDomain; perms: readonly string[] | null }[] = []
    const session: TestSession = {
      ...base,
      setPermissionSet: (domain, perms) => {
        writes.push({ domain, perms })
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: { ...current.permissionSets, [domain]: perms },
        })
      },
    }
    attachSession(session)

    const i18n = createSpeedI18n({
      supportedLanguages: ['zh-CN', 'en-US'],
      defaultLanguage: 'en-US',
      storage: null,
      urlParameterName: null,
      navigatorLanguages: [],
      namespaces: [
        { namespace: TENANCY_UI_NAMESPACE, resources: tenancyUiResources },
        { namespace: DEMO_NAMESPACE, resources: demoResources },
      ],
    })
    const queryClient = createQueryClient()
    const services: SpeedAppServices = {
      session,
      api: createHarnessClient(),
      queryClient,
    }
    const pairings: string[] = []
    const setAtSelect: (readonly string[] | null)[] = []

    function Harness() {
      const [tenantIdState, select] = useTenantSelection('acme')
      const snapshot = useAuthState()
      const current = getCurrentTenant()
      const set = snapshot.permissionSets.tenant
      pairings.push(
        `${current ?? 'none'}|${set === null ? 'unknown' : set.join(',')}`,
      )
      return (
        <div>
          <span data-testid="tenant">{tenantIdState ?? 'none'}</span>
          <button
            type="button"
            onClick={() => {
              select('globex')
              setAtSelect.push(session.getSnapshot().permissionSets.tenant)
            }}
          >
            switch
          </button>
        </div>
      )
    }

    const user = userEvent.setup()
    render(
      <SpeedAppProviders i18n={i18n} queryClient={queryClient}>
        <AppServicesProvider services={services}>
          <Harness />
        </AppServicesProvider>
      </SpeedAppProviders>,
    )

    expect(screen.getByTestId('tenant')).toHaveTextContent('acme')
    await user.click(screen.getByRole('button', { name: 'switch' }))

    expect(setAtSelect).toEqual([null])
    expect(writes).toContainEqual({ domain: 'tenant', perms: null })
    expect(pairings).not.toContain('globex|acme:read')
    expect(pairings).toContain('globex|unknown')
    expect(screen.getByTestId('tenant')).toHaveTextContent('globex')
  })
})

describe('the tenant selection memory', () => {
  const MEMORY_KEY = 'demo-web.current-organization:account-1'

  afterEach(() => {
    window.localStorage.removeItem(MEMORY_KEY)
    setCurrentTenant(null)
    attachSession(createTestSession())
  })

  function renderSelection(session: TestSession) {
    attachSession(session)
    const i18n = createSpeedI18n({
      supportedLanguages: ['zh-CN', 'en-US'],
      defaultLanguage: 'en-US',
      storage: null,
      urlParameterName: null,
      navigatorLanguages: [],
      namespaces: [{ namespace: DEMO_NAMESPACE, resources: demoResources }],
    })
    const queryClient = createQueryClient()
    const services: SpeedAppServices = {
      session,
      api: createHarnessClient(),
      queryClient,
    }
    return renderHook(() => useTenantSelection('acme'), {
      wrapper: ({ children }) => (
        <SpeedAppProviders i18n={i18n} queryClient={queryClient}>
          <AppServicesProvider services={services}>
            {children}
          </AppServicesProvider>
        </SpeedAppProviders>
      ),
    })
  }

  it('remembers a committed organization for the signed-in account', () => {
    const { result } = renderSelection(
      createTestSession(authenticatedSnapshot()),
    )

    act(() => result.current[1]('globex'))

    expect(window.localStorage.getItem(MEMORY_KEY)).toBe('globex')
  })

  it('keeps the memory when the selection is cleared', () => {
    window.localStorage.setItem(MEMORY_KEY, 'globex')
    const { result } = renderSelection(
      createTestSession(authenticatedSnapshot()),
    )

    act(() => result.current[1](null))

    expect(window.localStorage.getItem(MEMORY_KEY)).toBe('globex')
  })

  it('writes nothing for an impersonating identity', () => {
    const { result } = renderSelection(
      createTestSession({ ...authenticatedSnapshot(), impersonating: true }),
    )

    act(() => result.current[1]('globex'))

    expect(window.localStorage.getItem(MEMORY_KEY)).toBeNull()
  })

  it('writes nothing without a session', () => {
    const { result } = renderSelection(createTestSession())

    act(() => result.current[1]('globex'))

    expect(window.localStorage.getItem(MEMORY_KEY)).toBeNull()
  })
})

describe('the colour mode preference', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('reads back a stored explicit choice', () => {
    const entries = installStorageDouble()
    entries.set(COLOR_MODE_STORAGE_KEY, 'light')
    expect(readStoredColorModePreference()).toBe('light')
    expect(initialColorModePreference()).toBe('light')

    entries.set(COLOR_MODE_STORAGE_KEY, 'dark')
    expect(readStoredColorModePreference()).toBe('dark')
    expect(initialColorModePreference()).toBe('dark')
  })

  it('reads back the system preference', () => {
    const entries = installStorageDouble()
    entries.set(COLOR_MODE_STORAGE_KEY, 'system')
    expect(readStoredColorModePreference()).toBe('system')
    expect(initialColorModePreference()).toBe('system')
  })

  it('treats an unrecognised stored value as absent and boots to system', () => {
    const entries = installStorageDouble()
    entries.set(COLOR_MODE_STORAGE_KEY, 'sepia')
    expect(readStoredColorModePreference()).toBeNull()
    expect(initialColorModePreference()).toBe('system')
  })

  it('boots to system when nothing was stored', () => {
    installStorageDouble()
    expect(readStoredColorModePreference()).toBeNull()
    expect(initialColorModePreference()).toBe('system')
  })

  it('does not throw when storage refuses reads or writes', () => {
    vi.stubGlobal('localStorage', {
      getItem: () => {
        throw new Error('denied')
      },
      setItem: () => {
        throw new Error('denied')
      },
      removeItem: () => {
        throw new Error('denied')
      },
      clear: () => {
        throw new Error('denied')
      },
    })

    expect(() => readStoredColorModePreference()).not.toThrow()
    expect(readStoredColorModePreference()).toBeNull()
    expect(() => persistColorModePreference('dark')).not.toThrow()
    expect(initialColorModePreference()).toBe('system')
  })
})

vi.mock('./account-entry.js', () => ({
  ACCOUNT_ENTRY: 'both',
  accountEntryInUserSlot: (shellLayout?: string) => shellLayout !== 'sidebar',
  accountEntryInNavFooter: () => true,
}))

const ACCOUNT_MENU_SURFACES = [
  { name: 'header', trigger: 'user-menu-trigger' },
  { name: 'sidebar', trigger: 'account-entry-trigger' },
] as const

const ENGLISH_PERSONAL = 'Test User (Personal)'

const TENANTS: readonly DemoTenant[] = [
  { id: 'acme', name: 'Acme Inc.', displayName: 'Acme Inc.', kind: 'business' },
  { id: 'my-space', name: 'my-space', kind: 'personal' },
  {
    id: 'system',
    name: 'Platform',
    displayName: 'Platform',
    kind: 'business',
  },
]

const SOLE: readonly DemoTenant[] = [TENANTS[0] as DemoTenant]

// The entry's visible label: the decorative tile, glyph and count badge are aria-hidden and left out.
function itemLabel(item: Element): string {
  const clone = item.cloneNode(true) as Element
  clone.querySelectorAll('[aria-hidden="true"]').forEach((node) => node.remove())
  return (clone.textContent ?? '').trim()
}

function menuLabels(menu: HTMLElement): string[] {
  return within(menu).getAllByRole('menuitem').map(itemLabel)
}

async function accountMenuLabels(
  user: ReturnType<typeof userEvent.setup>,
  triggerId: string,
): Promise<string[]> {
  await user.click(screen.getByTestId(triggerId))
  const labels = menuLabels(await screen.findByRole('menu'))
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('menu')).not.toBeInTheDocument(),
  )
  return labels
}

describe('the account menus', () => {
  it('offers the same entries from the header and the sidebar', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const header = await accountMenuLabels(user, 'user-menu-trigger')
    const sidebar = await accountMenuLabels(user, 'account-entry-trigger')

    expect(header).toContain(demoEnUS.nav.account)
    expect(header).toContain(demoEnUS.userMenu.signOut)
    expect(sidebar).toEqual(header)
  })

  it('marks the page behind an open menu inert, on either surface', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    const { container } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })

    for (const surface of ACCOUNT_MENU_SURFACES) {
      await user.click(await screen.findByTestId(surface.trigger))
      const menu = await screen.findByRole('menu')

      // The page behind the menu is inert, so a Tab from the menu cannot
      // land on a control the viewer cannot see.
      await waitFor(() => expect(container).toHaveAttribute('inert'))
      // The menu's own portal is outside that sweep.
      expect(menu.closest('[inert]')).toBeNull()

      await user.keyboard('{Escape}')
      await waitFor(() =>
        expect(screen.queryByRole('menu')).not.toBeInTheDocument(),
      )
      // The attribute comes off in the closing commit, before MUI restores
      // focus to the trigger, which sits in the background.
      await waitFor(() => expect(container).not.toHaveAttribute('inert'))
    }
  })

  for (const surface of ACCOUNT_MENU_SURFACES) {
    it(`opens the ${surface.name} menu with account settings and sign out`, async () => {
      const user = userEvent.setup()
      renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

      await user.click(await screen.findByTestId(surface.trigger))
      const menu = await screen.findByRole('menu')

      const labels = menuLabels(menu)
      expect(labels).toContain(demoEnUS.nav.account)
      expect(labels.at(-1)).toBe(demoEnUS.userMenu.signOut)
      expect(labels).not.toContain(demoEnUS.admin.backToApp)
    })

    it(`points the ${surface.name} trigger at its open menu`, async () => {
      const user = userEvent.setup()
      renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
      const trigger = await screen.findByTestId(surface.trigger)
      expect(trigger).not.toHaveAttribute('aria-controls')

      await user.click(trigger)
      const menu = await screen.findByRole('menu')

      const controlled = document.getElementById(
        trigger.getAttribute('aria-controls') ?? '',
      )
      expect(controlled).not.toBeNull()
      expect(controlled).toContainElement(menu)
    })

    it(`signs out from the ${surface.name} menu`, async () => {
      const user = userEvent.setup()
      const session = createTestSession(authenticatedSnapshot())
      const logout = vi.spyOn(session, 'logout')
      renderDemoApp({ session })

      await user.click(screen.getByTestId(surface.trigger))
      await user.click(
        screen.getByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
      )
      await waitFor(() => expect(logout).toHaveBeenCalled())
    })
  }
})

interface MenuOptions {
  readonly closeDrawer?: () => void
  readonly organizationItems?: readonly AppShellNavItem[]
  readonly tenants?: readonly DemoTenant[]
  readonly initial?: string | null
  readonly createHref?: string
  readonly notice?: ReactElement
  readonly onPick?: (tenantName: string) => void
  readonly destination?: AccountMenuDestination
  readonly notifications?: boolean
  readonly displayName?: string
}

function UserMenuHarness({
  tenants,
  initial = null,
  createHref,
  notice,
  onPick,
  organizationItems,
  ...rest
}: Omit<MenuOptions, 'displayName'>): ReactElement {
  const [tenantName, select] = useTenantSelection(initial)
  const link = useRouteLinkProps(organizationItems?.[0]?.href ?? '/')
  return (
    <UserMenu
      {...rest}
      organizationItems={organizationItems?.map((item) => ({
        ...item,
        onClick: link.onClick,
      }))}
      organizations={
        tenants === undefined
          ? undefined
          : {
              tenants,
              tenantName,
              createHref,
              notice,
              onSelect: (next) => {
                onPick?.(next)
                select(next)
              },
            }
      }
    />
  )
}

function renderUserMenu({ displayName, ...options }: MenuOptions = {}) {
  bindRequestFn(createBackend('data'))
  const i18n = createSpeedI18n({
    supportedLanguages: ['zh-CN', 'en-US'],
    defaultLanguage: 'en-US',
    storage: null,
    urlParameterName: null,
    navigatorLanguages: [],
    namespaces: [
      { namespace: TENANCY_UI_NAMESPACE, resources: tenancyUiResources },
      {
        namespace: NOTIFICATION_UI_NAMESPACE,
        resources: notificationUiResources,
      },
      { namespace: DEMO_NAMESPACE, resources: demoResources },
    ],
  })
  const queryClient = createQueryClient()
  const base = authenticatedSnapshot()
  const session = createTestSession(
    displayName === undefined || base.principal === null
      ? base
      : { ...base, principal: { ...base.principal, display_name: displayName } },
  )
  attachSession(session)
  const services: SpeedAppServices = {
    session,
    api: createHarnessClient(),
    queryClient,
  }
  const result = render(
    <SpeedAppProviders i18n={i18n} queryClient={queryClient}>
      <TenantProvider tenantId="acme">
        <AppServicesProvider services={services}>
          <RouteProvider table={[]} fallback={() => null}>
            <UserMenuHarness {...options} />
          </RouteProvider>
        </AppServicesProvider>
      </TenantProvider>
    </SpeedAppProviders>,
  )
  return { ...result, i18n, queryClient }
}

async function openUserMenu(
  user: ReturnType<typeof userEvent.setup>,
): Promise<HTMLElement> {
  await user.click(screen.getByTestId('user-menu-trigger'))
  return screen.findByRole('menu')
}

const ORGANIZATION_ITEMS: readonly AppShellNavItem[] = [
  {
    id: '/organization/admin/invitations',
    label: 'Invitations',
    href: '/organization/admin/invitations',
  },
]

const ADMIN_DESTINATION: AccountMenuDestination = {
  id: 'admin',
  label: demoEnUS.nav.admin,
  target: '/admin',
}

describe('the entries of the account menu', () => {
  it('lists the organization, messages, account settings, organization admin, admin and sign out in order', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({
      tenants: TENANTS,
      initial: 'acme',
      organizationItems: ORGANIZATION_ITEMS,
      destination: ADMIN_DESTINATION,
      notifications: true,
    })

    const menu = await openUserMenu(user)

    expect(menuLabels(menu)).toEqual([
      'Acme Inc.',
      demoEnUS.userMenu.messages,
      demoEnUS.nav.account,
      demoEnUS.nav.organizationAdmin,
      demoEnUS.nav.admin,
      demoEnUS.userMenu.signOut,
    ])
    expectSeparatorsBetweenSections(menu, 3)
  })

  it('leaves the messages row and its separator out when the inbox is not served', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({
      tenants: TENANTS,
      initial: 'acme',
      organizationItems: ORGANIZATION_ITEMS,
    })

    const menu = await openUserMenu(user)

    expect(menuLabels(menu)).toEqual([
      'Acme Inc.',
      demoEnUS.nav.account,
      demoEnUS.nav.organizationAdmin,
      demoEnUS.userMenu.signOut,
    ])
    expectSeparatorsBetweenSections(menu, 2)
  })

  it('offers account settings and sign out only when nothing else applies', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu()

    const menu = await openUserMenu(user)

    expect(menuLabels(menu)).toEqual([
      demoEnUS.nav.account,
      demoEnUS.userMenu.signOut,
    ])
    expectSeparatorsBetweenSections(menu, 1)
  })

  it('keeps messages, account settings and sign out in the admin console form, without a back-to-app entry', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({ notifications: true })

    const menu = await openUserMenu(user)

    expect(menuLabels(menu)).toEqual([
      demoEnUS.userMenu.messages,
      demoEnUS.nav.account,
      demoEnUS.userMenu.signOut,
    ])
    expectSeparatorsBetweenSections(menu, 2)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.admin.backToApp }),
    ).toBeNull()
  })

  it('opens account settings on its first page and closes the drawer', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    const closeDrawer = vi.fn()
    renderUserMenu({ closeDrawer })

    await openUserMenu(user)
    await user.click(
      screen.getByRole('menuitem', { name: demoEnUS.nav.account }),
    )

    expect(closeDrawer).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(window.location.pathname).toBe(ACCOUNT_SECTION_PATHS.profile),
    )
    await waitFor(() =>
      expect(screen.queryByRole('menu')).not.toBeInTheDocument(),
    )
  })

  it('opens organization admin on its first page and closes the drawer as well as the menu', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    const closeDrawer = vi.fn()
    renderUserMenu({
      closeDrawer,
      tenants: SOLE,
      initial: 'acme',
      organizationItems: ORGANIZATION_ITEMS,
    })

    await openUserMenu(user)
    const entry = screen.getByRole('menuitem', {
      name: demoEnUS.nav.organizationAdmin,
    })
    expect(entry).toHaveAttribute('href', '/organization/admin/invitations')
    await user.click(entry)

    expect(closeDrawer).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(window.location.pathname).toBe('/organization/admin/invitations'),
    )
    await waitFor(() =>
      expect(screen.queryByRole('menu')).not.toBeInTheDocument(),
    )
  })

  it("closes the app's temporary drawer when organization admin is chosen from the sidebar menu", async () => {
    mockMatchMedia(false)
    window.history.replaceState({}, '', '/')
    setCurrentTenant('acme')
    setTenantNames(new Map([['acme', 'acme']]))
    bindRequestFn(<T,>(path: string): Promise<T> => {
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [{ name: 'acme', kind: 'business' }],
        } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({
          platform: [],
          tenant: ['authn.membership.manage'],
        } as T)
      }
      if (path.endsWith('/invitations')) {
        return Promise.resolve({ invitations: [], next_cursor: '' } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    const user = userEvent.setup()
    const session = createTestSession(
      authenticatedSnapshot({
        features: readyFeatures(
          'authn.admin',
          'authn.invitations',
          'authn.admin.sso',
          'authz.tenantadmin',
          'settings.tenantadmin',
          'tenant.profile',
        ),
      }),
    )
    renderDemoApp({
      session,
      shellLayout: 'sidebar',
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    await screen.findByText(demoEnUS.home.heading)

    await user.click(
      screen.getByRole('button', { name: tLayout('appShell.openNav') }),
    )
    await user.click(await screen.findByTestId('account-entry-trigger'))
    await user.click(
      await screen.findByRole('menuitem', {
        name: demoEnUS.nav.organizationAdmin,
      }),
    )

    await waitFor(() =>
      expect(window.location.pathname).toBe('/organization/admin/invitations'),
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: tLayout('appShell.openNav') }),
      ).toHaveAttribute('aria-expanded', 'false'),
    )
  })
})

function expectSeparatorsBetweenSections(
  menu: HTMLElement,
  count: number,
): void {
  const separators = within(menu).queryAllByRole('separator')
  expect(separators).toHaveLength(count)
  for (const separator of separators) {
    expect(separator.previousElementSibling).not.toBeNull()
    expect(separator.nextElementSibling).not.toBeNull()
    expect(separators).not.toContain(separator.previousElementSibling)
    expect(separators).not.toContain(separator.nextElementSibling)
  }
}

describe('the organization row of the account menu', () => {
  afterEach(() => {
    window.localStorage.clear()
  })

  it('shows the current organization by its display name as the first row of a submenu trigger', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })

    const menu = await openUserMenu(user)

    const row = within(menu).getAllByRole('menuitem')[0] as HTMLElement
    expect(row).toHaveAccessibleName('Acme Inc.')
    expect(row).toHaveAttribute('aria-haspopup', 'menu')
    expect(row).toHaveAttribute('aria-expanded', 'false')
  })

  it('opens a submenu on the right with ArrowRight that lists only the other organizations in host order', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    const menu = await openUserMenu(user)
    const row = within(menu).getByRole('menuitem', { name: 'Acme Inc.' })

    row.focus()
    await user.keyboard('{ArrowRight}')

    const submenu = await screen.findByRole('menu', {
      name: demoEnUS.userMenu.organizations,
    })
    expect(row).toHaveAttribute('aria-expanded', 'true')
    const rows = within(submenu).getAllByRole('menuitem')
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveAccessibleName(ENGLISH_PERSONAL)
    expect(rows[1]).toHaveAccessibleName('Platform')
    expect(
      within(submenu).queryByRole('menuitem', { name: 'Acme Inc.' }),
    ).toBeNull()
  })

  it('opens the same submenu on a click', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    const menu = await openUserMenu(user)

    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    expect(
      await screen.findByRole('menu', { name: demoEnUS.userMenu.organizations }),
    ).toBeInTheDocument()
  })

  it('closes the submenu with ArrowLeft and keeps the main menu open', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    const menu = await openUserMenu(user)
    const row = within(menu).getByRole('menuitem', { name: 'Acme Inc.' })
    row.focus()
    await user.keyboard('{ArrowRight}')
    await screen.findByRole('menu', { name: demoEnUS.userMenu.organizations })

    await user.keyboard('{ArrowLeft}')

    await waitFor(() =>
      expect(
        screen.queryByRole('menu', { name: demoEnUS.userMenu.organizations }),
      ).toBeNull(),
    )
    expect(screen.getByRole('menu')).toBe(menu)
    expect(row).toHaveAttribute('aria-expanded', 'false')
  })

  it('closes only the submenu with Escape, then the main menu with a second Escape', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    const menu = await openUserMenu(user)
    within(menu).getByRole('menuitem', { name: 'Acme Inc.' }).focus()
    await user.keyboard('{ArrowRight}')
    await screen.findByRole('menu', { name: demoEnUS.userMenu.organizations })

    await user.keyboard('{Escape}')

    await waitFor(() =>
      expect(
        screen.queryByRole('menu', { name: demoEnUS.userMenu.organizations }),
      ).toBeNull(),
    )
    expect(screen.getByRole('menu')).toBe(menu)

    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  })

  it('switches on a pick, closes both menus and announces the switch clipped', async () => {
    const user = userEvent.setup()
    const onPick = vi.fn()
    renderUserMenu({ tenants: TENANTS, initial: 'acme', onPick })
    const menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    await user.click(await screen.findByRole('menuitem', { name: 'Platform' }))

    expect(onPick).toHaveBeenCalledTimes(1)
    expect(onPick).toHaveBeenCalledWith('system')
    expect(getCurrentTenant()).toBe('system')
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())

    const status = screen.getByRole('status')
    expect(status).toHaveTextContent('Switched to Platform')
    const style = getComputedStyle(status)
    expect(style.position).toBe('absolute')
    expect(parseFloat(style.width)).toBeLessThanOrEqual(1)
    expect(parseFloat(style.height)).toBeLessThanOrEqual(1)
  })

  it("evicts the departing organization's cached rows when a pick switches", async () => {
    const user = userEvent.setup()
    const { queryClient } = renderUserMenu({
      tenants: TENANTS,
      initial: 'acme',
    })
    queryClient.setQueryData(tenantQueryKey('acme', 'rows'), [{ id: 'row-1' }])
    const menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    await user.click(await screen.findByRole('menuitem', { name: 'Platform' }))

    expect(
      queryClient.getQueryData(tenantQueryKey('acme', 'rows')),
    ).toBeUndefined()
  })

  it('offers creating an organization at the end of the submenu only when the host serves it', async () => {
    const user = userEvent.setup()
    const { unmount } = renderUserMenu({
      tenants: TENANTS,
      initial: 'acme',
      createHref: '/organizations/new',
    })
    let menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))
    const create = await screen.findByRole('menuitem', {
      name: demoEnUS.organization.create,
    })
    expect(create).toHaveAttribute('href', '/organizations/new')
    expect(create.nextElementSibling).toBeNull()
    unmount()

    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))
    await screen.findByRole('menu', { name: demoEnUS.userMenu.organizations })
    expect(
      screen.queryByRole('menuitem', { name: demoEnUS.organization.create }),
    ).toBeNull()
  })

  it('closes both menus when the create entry is chosen', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({
      tenants: TENANTS,
      initial: 'acme',
      createHref: '/organizations/new',
    })
    const menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    await user.click(
      await screen.findByRole('menuitem', {
        name: demoEnUS.organization.create,
      }),
    )

    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    expect(window.location.pathname).toBe('/organizations/new')
  })

  it('closes the temporary drawer with both menus when an organization is picked', async () => {
    const user = userEvent.setup()
    const closeDrawer = vi.fn()
    renderUserMenu({ tenants: TENANTS, initial: 'acme', closeDrawer })
    const menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    await user.click(await screen.findByRole('menuitem', { name: 'Platform' }))

    expect(closeDrawer).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  })

  it('closes the temporary drawer with both menus when the create entry is chosen', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    const closeDrawer = vi.fn()
    renderUserMenu({
      tenants: TENANTS,
      initial: 'acme',
      createHref: '/organizations/new',
      closeDrawer,
    })
    const menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    await user.click(
      await screen.findByRole('menuitem', {
        name: demoEnUS.organization.create,
      }),
    )

    expect(closeDrawer).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  })

  it('keeps the organization row with only the create entry for an account without organizations', async () => {
    const user = userEvent.setup()
    renderUserMenu({
      tenants: [],
      initial: null,
      createHref: '/organizations/new',
    })
    const menu = await openUserMenu(user)

    await user.click(
      within(menu).getByRole('menuitem', {
        name: demoEnUS.userMenu.organizations,
      }),
    )

    const submenu = await screen.findByRole('menu', {
      name: demoEnUS.userMenu.organizations,
    })
    const rows = within(submenu).getAllByRole('menuitem')
    expect(rows).toHaveLength(1)
    expect(rows[0]).toHaveAccessibleName(demoEnUS.organization.create)
    expect(rows[0]).toHaveAttribute('href', '/organizations/new')
  })

  it('leaves the organization row out for an account without organizations when the host serves no create entry', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: [], initial: null })

    const menu = await openUserMenu(user)

    expect(
      within(menu).queryByRole('group', {
        name: demoEnUS.userMenu.organizations,
      }),
    ).toBeNull()
    expect(
      within(menu).queryByText(demoEnUS.userMenu.organizations),
    ).toBeNull()
    expect(menu.querySelector('[aria-haspopup="menu"]')).toBeNull()
  })

  it('shows the placeholder and lists every organization when no current one resolves', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: null })
    const menu = await openUserMenu(user)

    await user.click(
      within(menu).getByRole('menuitem', {
        name: demoEnUS.userMenu.organizations,
      }),
    )

    const submenu = await screen.findByRole('menu', {
      name: demoEnUS.userMenu.organizations,
    })
    expect(within(submenu).getAllByRole('menuitem')).toHaveLength(3)
  })

  it('is a context row without a submenu for a lone organization', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: SOLE, initial: 'acme' })

    const menu = await openUserMenu(user)

    const row = within(menu).getByRole('group', { name: 'Acme Inc.' })
    expect(row).toHaveTextContent('Acme Inc.')
    expect(
      within(menu).queryByRole('menuitem', { name: 'Acme Inc.' }),
    ).toBeNull()
    expect(menu.querySelector('[aria-haspopup="menu"]')).toBeNull()
  })

  it('gives the roster failure with a retry beside the row', async () => {
    const user = userEvent.setup()
    const onRetry = vi.fn()
    renderUserMenu({
      tenants: SOLE,
      initial: 'acme',
      notice: <TenantRosterFailure onRetry={onRetry} />,
    })
    const menu = await openUserMenu(user)

    expect(
      within(menu).getByText(demoEnUS.tenantRoster.failed),
    ).toBeInTheDocument()
    expect(within(menu).getByRole('group', { name: 'Acme Inc.' })).toBeInTheDocument()
    await user.click(
      within(menu).getByRole('button', { name: demoEnUS.tenantRoster.retry }),
    )
    expect(onRetry).toHaveBeenCalledTimes(1)
  })

  it('truncates a long name on one line and keeps it whole in the accessible name', async () => {
    const user = userEvent.setup()
    const longName = 'Montgomery Featherstonehaugh Holdings International Group'
    renderUserMenu({
      tenants: [{ id: 'acme', name: longName, displayName: longName }],
      initial: 'acme',
    })

    const menu = await openUserMenu(user)

    const row = within(menu).getByRole('group', { name: longName })
    const name = within(row).getByText(longName)
    expect(getComputedStyle(name).whiteSpace).toBe('nowrap')
    expect(getComputedStyle(name).textOverflow).toBe('ellipsis')
  })
})

describe('the organization row while impersonating', () => {
  const GRANTED: readonly DemoTenant[] = [
    {
      id: 'globex',
      name: 'Globex',
      displayName: 'Globex',
      kind: 'business',
    },
  ]

  it('states the granted organization as a context row that cannot be clicked, with no submenu or create entry', async () => {
    const user = userEvent.setup()
    renderUserMenu({
      tenants: GRANTED,
      initial: 'globex',
      createHref: '/organizations/new',
    })

    const menu = await openUserMenu(user)

    const row = within(menu).getByRole('group', { name: 'Globex' })
    expect(
      within(menu).queryByRole('menuitem', { name: 'Globex' }),
    ).toBeNull()
    expect(menu.querySelector('[aria-haspopup="menu"]')).toBeNull()
    await user.click(row)
    expect(
      screen.queryByRole('menu', { name: demoEnUS.userMenu.organizations }),
    ).toBeNull()
    expect(screen.queryByText(demoEnUS.organization.create)).toBeNull()
  })
})

describe('the personal organization marker', () => {
  it('shows the account display name followed by the marker, named as a whole', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'my-space' })

    const menu = await openUserMenu(user)

    const row = within(menu).getAllByRole('menuitem')[0] as HTMLElement
    expect(row).toHaveTextContent('Test User')
    expect(row).toHaveTextContent('(Personal)')
    expect(row).toHaveAccessibleName(ENGLISH_PERSONAL)
  })

  it('writes the zh-CN marker as a full-width parenthesis after the name', async () => {
    const user = userEvent.setup()
    const { i18n } = renderUserMenu({
      tenants: TENANTS,
      initial: 'my-space',
      displayName: 'g2visitor',
    })
    await act(() => i18n.changeLanguage('zh-CN'))

    const menu = await openUserMenu(user)

    expect(within(menu).getAllByRole('menuitem')[0]).toHaveAccessibleName(
      'g2visitor（个人）',
    )
  })

  it('marks the personal row in the submenu when a business organization is current', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    const menu = await openUserMenu(user)

    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    expect(
      await screen.findByRole('menuitem', { name: ENGLISH_PERSONAL }),
    ).toBeInTheDocument()
  })

  it('keeps the marker of the personal row in the submenu apart from the name and unbroken', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    const menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    const row = await screen.findByRole('menuitem', { name: ENGLISH_PERSONAL })

    const name = within(row).getByText('Test User')
    const marker = within(row).getByText('(Personal)')
    expect(name).not.toBe(marker)
    expect(name.parentElement).toBe(marker.parentElement)
    expect(getComputedStyle(marker).whiteSpace).toMatch(/^(nowrap|pre)$/)
  })

  it('points the open organization row at its submenu and marks the parent menu inert behind it', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    const menu = await openUserMenu(user)
    const row = within(menu).getByRole('menuitem', { name: 'Acme Inc.' })
    expect(row).not.toHaveAttribute('aria-controls')

    await user.click(row)

    const submenu = await screen.findByRole('menu', {
      name: demoEnUS.userMenu.organizations,
    })
    const submenuRoot = document.getElementById(
      row.getAttribute('aria-controls') ?? '',
    )
    expect(submenuRoot).not.toBeNull()
    expect(submenuRoot).toContainElement(submenu)
    expect(menu.closest('[inert]')).not.toBeNull()
    expect(submenu.closest('[inert]')).toBeNull()
  })

  it('names the personal organization generically when the account has no display name', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'my-space', displayName: '' })

    const menu = await openUserMenu(user)

    expect(within(menu).getAllByRole('menuitem')[0]).toHaveAccessibleName(
      demoEnUS.organization.personal,
    )
    expect(demoEnUS.organization.personal).toBe('Personal organization')
    expect(demoZhCN.organization.personal).toBe('个人组织')
  })

  it('marks neither a business nor the platform organization', async () => {
    const user = userEvent.setup()
    const { unmount } = renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    let menu = await openUserMenu(user)
    expect(within(menu).getAllByRole('menuitem')[0]).not.toHaveTextContent(
      'Personal',
    )
    unmount()

    renderUserMenu({ tenants: TENANTS, initial: 'system' })
    menu = await openUserMenu(user)
    expect(within(menu).getAllByRole('menuitem')[0]).toHaveAccessibleName(
      'Platform',
    )
  })

  it('announces a switch to the personal organization with the marker', async () => {
    const user = userEvent.setup()
    renderUserMenu({ tenants: TENANTS, initial: 'acme' })
    const menu = await openUserMenu(user)
    await user.click(within(menu).getByRole('menuitem', { name: 'Acme Inc.' }))

    await user.click(
      await screen.findByRole('menuitem', { name: ENGLISH_PERSONAL }),
    )

    expect(screen.getByRole('status')).toHaveTextContent(
      `Switched to ${ENGLISH_PERSONAL}`,
    )
  })

  it('states a lone personal organization in the context row with the marker', async () => {
    const user = userEvent.setup()
    renderUserMenu({
      tenants: [{ id: 'my-space', name: 'my-space', kind: 'personal' }],
      initial: 'my-space',
    })

    const menu = await openUserMenu(user)

    expect(
      within(menu).getByRole('group', { name: ENGLISH_PERSONAL }),
    ).toBeInTheDocument()
  })
})
