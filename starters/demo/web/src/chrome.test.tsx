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
import { attachSession, useAuthState } from '@speed/auth-core'
import type { AuthDomain } from '@speed/auth-core'
import { LAYOUT_KIT_NAMESPACE, type AppShellNavItem } from '@speed/layout-kit'
import {
  createQueryClient,
  createSpeedI18n,
  SpeedAppProviders,
} from '@speed/product-shell/bootstrap'
import type { SpeedAppServices } from '@speed/product-shell/bootstrap'
import { RouteProvider, useRouteLinkProps } from '@speed/route-kit'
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
  UserMenu,
  useTenantSelection,
} from './chrome.js'
import type { AccountMenuDestination } from './chrome.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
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

const TENANT_MENU_LABELS = [demoEnUS.userMenu.signOut] as const

const ACCOUNT_SECTION_LABELS = [
  demoEnUS.account.sections.profile,
  demoEnUS.account.sections.security,
  demoEnUS.account.sections.sessions,
  demoEnUS.userMenu.preferences,
] as const

const ACCOUNT_MENU_SURFACES = [
  { name: 'header', trigger: 'user-menu-trigger' },
  { name: 'sidebar', trigger: 'account-entry-trigger' },
] as const

async function accountMenuLabels(
  user: ReturnType<typeof userEvent.setup>,
  triggerId: string,
): Promise<string[]> {
  await user.click(screen.getByTestId(triggerId))
  const labels = screen
    .getAllByRole('menuitem')
    .map((item) => item.textContent ?? '')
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

    expect(header).toEqual([...TENANT_MENU_LABELS])
    expect(new Set(header)).toEqual(new Set(sidebar))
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
    it(`opens the tenant ${surface.name} menu with sign out only and no separator`, async () => {
      const user = userEvent.setup()
      renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

      await user.click(await screen.findByTestId(surface.trigger))
      const menu = await screen.findByRole('menu')

      expect(
        within(menu)
          .getAllByRole('menuitem')
          .map((item) => item.textContent),
      ).toEqual([demoEnUS.userMenu.signOut])
      expect(
        within(menu).queryByRole('menuitem', {
          name: demoEnUS.userMenu.messages,
        }),
      ).toBeNull()
      expect(
        within(menu).queryByRole('menuitem', {
          name: demoEnUS.userMenu.transferRequests,
        }),
      ).toBeNull()
      expect(within(menu).queryAllByRole('separator')).toHaveLength(0)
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

function UserMenuHarness({
  closeDrawer,
  target,
  accountSections,
  organizationGroup = true,
  destination,
  showMessages = true,
  notifications = false,
}: {
  readonly closeDrawer?: () => void
  readonly target: string
  readonly accountSections?: boolean
  readonly organizationGroup?: boolean
  readonly destination?: AccountMenuDestination
  readonly showMessages?: boolean
  readonly notifications?: boolean
}): ReactElement {
  const link = useRouteLinkProps(target)
  const items: readonly AppShellNavItem[] = [
    {
      id: target,
      label: 'Invitations',
      href: link.href,
      onClick: link.onClick,
    },
  ]
  return (
    <UserMenu
      closeDrawer={closeDrawer}
      organizationItems={organizationGroup ? items : undefined}
      destination={destination}
      accountSections={accountSections}
      showMessages={showMessages}
      notifications={notifications}
    />
  )
}

function renderUserMenu(options: {
  readonly closeDrawer?: () => void
  readonly target: string
  readonly accountSections?: boolean
  readonly organizationGroup?: boolean
  readonly destination?: AccountMenuDestination
  readonly showMessages?: boolean
  readonly notifications?: boolean
}) {
  const i18n = createSpeedI18n({
    supportedLanguages: ['zh-CN', 'en-US'],
    defaultLanguage: 'en-US',
    storage: null,
    urlParameterName: null,
    navigatorLanguages: [],
    namespaces: [{ namespace: DEMO_NAMESPACE, resources: demoResources }],
  })
  const queryClient = createQueryClient()
  const session = createTestSession(authenticatedSnapshot())
  attachSession(session)
  const services: SpeedAppServices = {
    session,
    api: createHarnessClient(),
    queryClient,
  }
  return render(
    <SpeedAppProviders i18n={i18n} queryClient={queryClient}>
      <AppServicesProvider services={services}>
        <RouteProvider table={[]} fallback={() => null}>
          <UserMenuHarness
            closeDrawer={options.closeDrawer}
            target={options.target}
            accountSections={options.accountSections}
            organizationGroup={options.organizationGroup}
            destination={options.destination}
            showMessages={options.showMessages}
            notifications={options.notifications}
          />
        </RouteProvider>
      </AppServicesProvider>
    </SpeedAppProviders>,
  )
}

describe('the account pages in the account menu', () => {
  it('lists the four account pages by default, as the admin area does', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({ target: '/organization/admin/invitations' })

    await user.click(screen.getByTestId('user-menu-trigger'))
    const menu = await screen.findByRole('menu')

    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([
      demoEnUS.userMenu.messages,
      demoEnUS.userMenu.transferRequests,
      ...ACCOUNT_SECTION_LABELS,
      'Invitations',
      demoEnUS.userMenu.signOut,
    ])
    expectSeparatorsBetweenSections(menu, 3)
  })

  it('leaves the tenant menu with sign-out only and no separator', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({
      target: '/organization/admin/invitations',
      accountSections: false,
      organizationGroup: false,
      showMessages: false,
    })

    await user.click(screen.getByTestId('user-menu-trigger'))
    const menu = await screen.findByRole('menu')

    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([demoEnUS.userMenu.signOut])
    expect(within(menu).queryAllByRole('separator')).toHaveLength(0)
  })

  it('keeps one separator between each pair of sections when a destination follows the messages section with no organization group', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({
      target: '/organization/admin/invitations',
      accountSections: false,
      organizationGroup: false,
      destination: { id: 'admin', label: demoEnUS.nav.admin, target: '/admin' },
    })

    await user.click(screen.getByTestId('user-menu-trigger'))
    const menu = await screen.findByRole('menu')

    expect(
      within(menu).getByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeInTheDocument()
    expectSeparatorsBetweenSections(menu, 2)
  })

  it('separates the account pages, the back-to-app destination and sign-out in the admin form', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({
      target: '/organization/admin/invitations',
      organizationGroup: false,
      destination: {
        id: 'back-to-app',
        label: demoEnUS.admin.backToApp,
        target: '/',
      },
    })

    await user.click(screen.getByTestId('user-menu-trigger'))
    const menu = await screen.findByRole('menu')

    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([
      demoEnUS.userMenu.messages,
      demoEnUS.userMenu.transferRequests,
      ...ACCOUNT_SECTION_LABELS,
      demoEnUS.admin.backToApp,
      demoEnUS.userMenu.signOut,
    ])
    expectSeparatorsBetweenSections(menu, 3)
  })

  it('places one separator between every section of the admin form when the organization group and the destination follow the account pages', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    renderUserMenu({
      target: '/organization/admin/invitations',
      destination: {
        id: 'back-to-app',
        label: demoEnUS.admin.backToApp,
        target: '/',
      },
    })

    await user.click(screen.getByTestId('user-menu-trigger'))
    const menu = await screen.findByRole('menu')

    expectSeparatorsBetweenSections(menu, 4)
  })
})

function expectSeparatorsBetweenSections(
  menu: HTMLElement,
  count: number,
): void {
  const separators = within(menu).getAllByRole('separator')
  expect(separators).toHaveLength(count)
  for (const separator of separators) {
    expect(separator.previousElementSibling).not.toBeNull()
    expect(separator.nextElementSibling).not.toBeNull()
    expect(separators).not.toContain(separator.previousElementSibling)
    expect(separators).not.toContain(separator.nextElementSibling)
  }
}

describe('the header account menu in the temporary drawer', () => {
  it('closes the drawer as well as the menu when an organization entry is chosen', async () => {
    window.history.replaceState({}, '', '/')
    const user = userEvent.setup()
    const closeDrawer = vi.fn()
    renderUserMenu({ closeDrawer, target: '/organization/admin/invitations' })

    await user.click(screen.getByTestId('user-menu-trigger'))
    await user.click(
      await screen.findByRole('menuitem', { name: 'Invitations' }),
    )

    expect(closeDrawer).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(window.location.pathname).toBe('/organization/admin/invitations'),
    )
    await waitFor(() =>
      expect(screen.queryByRole('menu')).not.toBeInTheDocument(),
    )
  })

  it('closes the app\'s temporary drawer when an organization entry is chosen', async () => {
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

    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    const groupButton = await within(nav).findByRole('button', {
      name: demoEnUS.nav.organizationGroup.replace('{{name}}', 'acme'),
    })
    const groupEntries = document.getElementById(
      groupButton.getAttribute('aria-controls') ?? '',
    )
    expect(groupEntries).not.toBeNull()
    const firstEntry = (groupEntries as HTMLElement).querySelector(
      'a[href="/organization/admin/invitations"]',
    )
    expect(firstEntry).not.toBeNull()
    await user.click(firstEntry as HTMLElement)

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
