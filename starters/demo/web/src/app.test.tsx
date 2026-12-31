import type { ReactElement, ReactNode } from 'react'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { drawerClasses } from '@mui/material/Drawer'
import { useTheme } from '@mui/material/styles'
import { listItemIconClasses } from '@mui/material/ListItemIcon'
import { listItemTextClasses } from '@mui/material/ListItemText'
import { ACCOUNT_UI_NAMESPACE, accountUiResources } from '@speed/account-ui'
import type { AuthDomain, AuthSession, AuthSnapshot } from '@speed/auth-core'
import { ApiError, isApiError } from '@speed/api-client'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import { authnSessionGet } from '@speed/api-sdk'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { AUTH_UI_NAMESPACE } from '@speed/auth-ui'
import {
  ADMIN_UI_NAMESPACE,
  adminUiResources,
} from '@speed/admin-ui'
import { LAYOUT_KIT_NAMESPACE } from '@speed/layout-kit'
import {
  NOTIFICATION_UI_NAMESPACE,
  notificationUiResources,
} from '@speed/notification-ui'
import { PRODUCT_SHELL_NAMESPACE } from '@speed/product-shell'
import { createSpeedI18n } from '@speed/product-shell/bootstrap'
import { RouteProvider, useRedirect } from '@speed/route-kit'
import type { RouteTable } from '@speed/route-kit'
import { glassThemePreset, themePresets } from '@speed/theme-presets'
import { UI_KIT_NAMESPACE } from '@speed/ui-kit'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import demoZhCN from './locales/zh-CN.json' with { type: 'json' }
import { renderDemoApp } from './test-utils/render.js'
import { createBackend } from './a11y/backends.js'
import { hasCoarsePointerTouchTarget } from './test-utils/emitted-css.js'
import { mockMatchMedia } from './test-utils/matchMedia.js'
import { ADMIN_LANDING_PATH } from './admin-routes.js'
import { useNavigationSessionCheck } from './navigation-session-check.js'
import {
  ACCOUNT_SECTION_PATHS,
  ORGANIZATION_ADMIN_PREFIX,
  transferRequestPath,
} from './paths.js'
import {
  ACCOUNT_CALLBACK_PATH,
  AUTH_CALLBACK_PATH,
  PASSWORD_RESET_PATH,
} from './routes.js'
import { profileWithVerification } from './test-utils/profile.js'
import {
  ANONYMOUS_SNAPSHOT,
  authenticatedSnapshot,
  createTestSession,
  readyFeatures,
  type TestSession,
} from './test-utils/session.js'
import { getAuthnProfileGetQueryKey } from './app-api/index.js'
import {
  getCurrentTenant,
  initialThemePreset,
  setCurrentTenant,
  setTenantNames,
  THEME_PRESET_STORAGE_KEY,
} from './chrome.js'
import { PlatformPermissions } from './platform-permissions.js'
import { settleSignOut } from './signed-out-mark.js'
import { clearSelfTenants, loadSelfTenants } from './tenant-self.js'
import { DEVICE_SESSION_STORAGE_KEY } from './device-session-history.js'

const displayTimeZones = vi.hoisted(() => ({
  values: [] as (string | undefined)[],
}))

vi.mock('@speed/ui-kit', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@speed/ui-kit')>()
  const { createElement } = await import('react')
  return {
    ...actual,
    DisplayTimeZoneProvider: ({
      timeZone,
      children,
    }: {
      readonly timeZone?: string
      readonly children?: ReactNode
    }) => {
      displayTimeZones.values.push(timeZone)
      return createElement(
        actual.DisplayTimeZoneProvider,
        { timeZone },
        children,
      )
    },
  }
})

const TENANT_ID = 'acme'

const textI18n = createSpeedI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [
    { namespace: ADMIN_UI_NAMESPACE, resources: adminUiResources },
    { namespace: ACCOUNT_UI_NAMESPACE, resources: accountUiResources },
    { namespace: NOTIFICATION_UI_NAMESPACE, resources: notificationUiResources },
  ],
})
const tAuth = textI18n.getFixedT('en-US', AUTH_UI_NAMESPACE)
const tAccount = textI18n.getFixedT('en-US', ACCOUNT_UI_NAMESPACE)
const tAuthZh = textI18n.getFixedT('zh-CN', AUTH_UI_NAMESPACE)
const tAdmin = textI18n.getFixedT('en-US', ADMIN_UI_NAMESPACE)
const tAdminZh = textI18n.getFixedT('zh-CN', ADMIN_UI_NAMESPACE)
const tLayout = textI18n.getFixedT('en-US', LAYOUT_KIT_NAMESPACE)
const tLayoutZh = textI18n.getFixedT('zh-CN', LAYOUT_KIT_NAMESPACE)
const tNotification = textI18n.getFixedT('en-US', NOTIFICATION_UI_NAMESPACE)
const tProductShell = textI18n.getFixedT('en-US', PRODUCT_SHELL_NAMESPACE)
const tUiKit = textI18n.getFixedT('en-US', UI_KIT_NAMESPACE)

async function openHeaderAccountMenu(
  user: ReturnType<typeof userEvent.setup>,
): Promise<HTMLElement> {
  await user.click(screen.getByTestId('user-menu-trigger'))
  return screen.findByRole('menu')
}

async function openOrganizationSubmenu(
  user: ReturnType<typeof userEvent.setup>,
  currentName: string,
): Promise<HTMLElement> {
  const menu = await openHeaderAccountMenu(user)
  await user.click(
    await within(menu).findByRole('menuitem', { name: currentName }),
  )
  return screen.findByRole('menu', { name: demoEnUS.userMenu.organizations })
}

function settlePlatformOrganization(): void {
  setCurrentTenant('system')
  setTenantNames(new Map([['system', 'system']]))
}

beforeEach(() => {
  window.localStorage.clear()
  window.history.replaceState({}, '', '/')
  setCurrentTenant(TENANT_ID)
  setTenantNames(new Map([[TENANT_ID, TENANT_ID]]))
  clearSelfTenants()
})

describe('the render harness', () => {
  it("renders under the assembly's query client, read policy included", () => {
    const { queryClient, unmount } = renderDemoApp()

    expect(queryClient.getDefaultOptions().queries).toEqual({
      retry: false,
      staleTime: 0,
      refetchOnMount: true,
      refetchOnWindowFocus: true,
      refetchOnReconnect: true,
    })
    expect(queryClient.getDefaultOptions().mutations).toEqual({
      retry: false,
    })
    unmount()
  })
})

describe('the app at the root path', () => {
  it('shows the host sign-in surface to a visitor without a session', async () => {
    renderDemoApp()

    expect(
      screen.getByRole('heading', { level: 1, name: demoEnUS.signIn.heading }),
    ).toBeInTheDocument()
    expect(
      await screen.findByLabelText(tAuth('passwordSignIn.identifierLabel')),
    ).toBeInTheDocument()
    expect(screen.queryByText(demoEnUS.home.heading)).not.toBeInTheDocument()
  })

  it('carries the brand in the banner as a non-heading', async () => {
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const brand = await screen.findByText(demoEnUS.app.title)
    const banner = brand.closest('header')
    expect(banner).not.toBeNull()
    expect(brand.tagName).not.toBe('H6')
    expect(
      within(banner as HTMLElement).queryByRole('heading'),
    ).not.toBeInTheDocument()
  })

  it('offers only the password channel, with no tab strip', async () => {
    renderDemoApp()
    await screen.findByLabelText(tAuth('passwordSignIn.identifierLabel'))
    expect(screen.queryByRole('tab')).not.toBeInTheDocument()
  })

  it('renders the sign-in surface in the active language', async () => {
    renderDemoApp({ language: 'zh-CN' })

    expect(
      screen.getByRole('heading', { level: 1, name: demoZhCN.signIn.heading }),
    ).toBeInTheDocument()
    expect(
      await screen.findByLabelText(tAuthZh('passwordSignIn.identifierLabel')),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', { level: 1, name: demoEnUS.signIn.heading }),
    ).not.toBeInTheDocument()
  })

  it('renders the auth callback route outside the tenant shell', async () => {
    window.history.replaceState({}, '', AUTH_CALLBACK_PATH)
    renderDemoApp()

    expect(
      await screen.findByRole('button', {
        name: tAuth('socialCallback.retry'),
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByLabelText(tAuth('passwordSignIn.identifierLabel')),
    ).not.toBeInTheDocument()
  })
})

describe('the tenant shell with a session', () => {
  it('offers a platform administrator an account menu admin entry that lands in the admin', async () => {
    settlePlatformOrganization()
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
    })

    const menu = await openHeaderAccountMenu(user)
    await user.click(
      await within(menu).findByRole('menuitem', { name: demoEnUS.nav.admin }),
    )
    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
  })

  it.each([TENANT_ID, 'personal-g2visitor'])(
    'offers a platform administrator the account menu admin entry whose current organization is %s, pointing where the home card points',
    async (organization) => {
      setCurrentTenant(organization)
      setTenantNames(new Map([[organization, organization]]))
      const user = userEvent.setup()
      renderDemoApp({
        session: createTestSession(
          authenticatedSnapshot({ system: ['tenant.read'] }),
        ),
      })

      const card = screen.getByRole('heading', {
        level: 2,
        name: demoEnUS.home.cards.admin.title,
      })
      const nav = await screen.findByRole('navigation', {
        name: tLayout('appShell.navLabel'),
      })
      expect(
        within(nav).queryByRole('link', { name: demoEnUS.nav.admin }),
      ).toBeNull()
      const menu = await openHeaderAccountMenu(user)
      expect(
        await within(menu).findByRole('menuitem', { name: demoEnUS.nav.admin }),
      ).toHaveAttribute('href', card.closest('a')?.getAttribute('href'))
    },
  )

  it('offers a member in a business organization no admin entry', async () => {
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: [] })),
    })

    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    expect(
      within(nav).queryByRole('link', { name: demoEnUS.nav.admin }),
    ).toBeNull()
    const menu = await openHeaderAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()
  })

  it('offers an impersonating identity in a business organization no admin entry', async () => {
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession({
        ...authenticatedSnapshot({ system: ['tenant.read'] }),
        impersonating: true,
      }),
    })

    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    expect(
      within(nav).queryByRole('link', { name: demoEnUS.nav.admin }),
    ).toBeNull()
    const menu = await openHeaderAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()
  })

  it('offers an ordinary member no admin entry anywhere', async () => {
    settlePlatformOrganization()
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: [] })),
    })

    expect(
      screen.queryByRole('link', { name: demoEnUS.nav.admin }),
    ).not.toBeInTheDocument()
    const menu = await openHeaderAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()
  })

  it('keeps the admin entry hidden while the platform permission set is unknown', async () => {
    settlePlatformOrganization()
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })

    const menu = await openHeaderAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()
  })

  it('reveals the admin entry once the platform permission set lands', async () => {
    settlePlatformOrganization()
    const user = userEvent.setup()
    const session = createTestSession(authenticatedSnapshot())
    renderDemoApp({ session })

    const menu = await openHeaderAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeNull()

    act(() => {
      session.set(authenticatedSnapshot({ system: ['tenant.read'] }))
    })
    expect(
      await within(menu).findByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toBeInTheDocument()
  })
})

function sessionWithSignOut(snapshot: AuthSnapshot): TestSession {
  const session = createTestSession(snapshot)
  return Object.assign(session, {
    logout: (): Promise<void> => {
      session.set(ANONYMOUS_SNAPSHOT)
      return Promise.resolve()
    },
  })
}

async function signOutFromHeaderMenu(
  user: ReturnType<typeof userEvent.setup>,
): Promise<void> {
  await openHeaderAccountMenu(user)
  await user.click(
    screen.getByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
  )
}

function findSignInHeading(): Promise<HTMLElement> {
  return screen.findByRole('heading', {
    level: 1,
    name: demoEnUS.signIn.heading,
  })
}

function querySessionEndedNotice(): HTMLElement | null {
  return screen.queryByText(demoEnUS.signIn.sessionEnded)
}

function queryEndedScreenHeading(): HTMLElement | null {
  return screen.queryByRole('heading', { name: tAuth('sessionEnded.title') })
}

const SESSION_END_AREAS = [
  {
    area: 'tenant',
    path: '/',
    landed: () => screen.findByTestId('user-menu-trigger'),
  },
  {
    area: 'admin',
    path: '/admin/tenants',
    landed: () =>
      screen.findByRole('navigation', { name: tAdmin('shell.navLabel') }),
  },
]

type PendingLogout = {
  readonly resolve: () => void
  readonly reject: (error: Error) => void
}

const LOGOUTS_SETTLING_SIGNED_IN = [
  {
    outcome: 'is refused without ending the session',
    settle: (_session: TestSession, logout: PendingLogout): void => {
      logout.reject(new Error('logout refused'))
    },
  },
  {
    outcome: 'succeeds after another sign-in replaced the session',
    settle: (session: TestSession, logout: PendingLogout): void => {
      session.set(authenticatedSnapshot({ system: ['tenant.read'] }))
      logout.resolve()
    },
  },
]

describe('a session that ends lands on the sign-in page in both areas', () => {
  it.each(SESSION_END_AREAS)(
    'lands a viewer who signs out from the $area area on the sign-in page at the same address, without the notice',
    async ({ path, landed }) => {
      window.history.replaceState({}, '', path)
      const user = userEvent.setup()
      renderDemoApp({
        session: sessionWithSignOut(
          authenticatedSnapshot({ system: ['tenant.read'] }),
        ),
      })
      await landed()

      await signOutFromHeaderMenu(user)

      expect(await findSignInHeading()).toBeInTheDocument()
      expect(querySessionEndedNotice()).not.toBeInTheDocument()
      expect(queryEndedScreenHeading()).not.toBeInTheDocument()
      expect(window.location.pathname).toBe(path)
    },
  )

  it('lands a viewer who signs out from the side column account entry on the sign-in page without the notice', async () => {
    const user = userEvent.setup()
    renderDemoApp({
      session: sessionWithSignOut(authenticatedSnapshot()),
      shellLayout: 'sidebar',
    })
    await user.click(await screen.findByTestId('account-entry-trigger'))
    expect(screen.queryByTestId('user-menu-trigger')).not.toBeInTheDocument()

    await user.click(
      screen.getByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
    )

    expect(await findSignInHeading()).toBeInTheDocument()
    expect(querySessionEndedNotice()).not.toBeInTheDocument()
    expect(queryEndedScreenHeading()).not.toBeInTheDocument()
  })

  it.each(SESSION_END_AREAS)(
    'lands a session that ends without the menu in the $area area on the sign-in page with the notice, inside one main landmark',
    async ({ path, landed }) => {
      window.history.replaceState({}, '', path)
      const session = createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      )
      renderDemoApp({ session })
      await landed()

      act(() => {
        session.set(ANONYMOUS_SNAPSHOT)
      })

      const heading = await findSignInHeading()
      const notice = querySessionEndedNotice()
      expect(notice).toBeInTheDocument()
      expect(notice?.closest('[role="status"], [role="alert"]')).toBeNull()
      expect(queryEndedScreenHeading()).not.toBeInTheDocument()
      expect(screen.getAllByRole('main')).toHaveLength(1)
      expect(screen.getByRole('main')).toContainElement(heading)
      expect(window.location.pathname).toBe(path)
    },
  )

  it.each(
    SESSION_END_AREAS.flatMap((area) => [
      { ...area, end: 'signs out from the menu', signOut: true },
      { ...area, end: 'loses the session', signOut: false },
    ]),
  )(
    'announces the shell’s session-ended words once the viewer in the $area area $end',
    async ({ path, landed, signOut }) => {
      window.history.replaceState({}, '', path)
      const user = userEvent.setup()
      const session = sessionWithSignOut(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      )
      renderDemoApp({ session })
      await landed()

      if (signOut) {
        await signOutFromHeaderMenu(user)
      } else {
        act(() => {
          session.set(ANONYMOUS_SNAPSHOT)
        })
      }

      await findSignInHeading()
      const announcement = await within(screen.getByRole('main')).findByText(
        tProductShell('announcements.sessionEnded'),
      )
      expect(announcement.closest('[role="status"]')).not.toBeNull()
    },
  )

  it.each(SESSION_END_AREAS)(
    'commits the $area area ended branch with an empty status region and writes the announcement into it afterwards',
    async ({ path, landed }) => {
      window.history.replaceState({}, '', path)
      const session = createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      )
      renderDemoApp({ session })
      await landed()

      act(() => {
        session.set(ANONYMOUS_SNAPSHOT)
      })

      const main = within(screen.getByRole('main'))
      expect(
        main.queryByText(tProductShell('announcements.sessionEnded')),
      ).toBeNull()
      const emptyRegions = main
        .getAllByRole('status')
        .filter((region) => region.textContent === '')
      expect(emptyRegions.length).toBeGreaterThan(0)
      const announcement = await main.findByText(
        tProductShell('announcements.sessionEnded'),
      )
      expect(emptyRegions).toContain(announcement.closest('[role="status"]'))
    },
  )

  it('forgets the sign-out once the viewer is signed in again', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    const session = sessionWithSignOut(
      authenticatedSnapshot({ system: ['tenant.read'] }),
    )
    renderDemoApp({ session })
    await screen.findByRole('navigation', { name: tAdmin('shell.navLabel') })
    await signOutFromHeaderMenu(user)
    await findSignInHeading()
    expect(querySessionEndedNotice()).not.toBeInTheDocument()

    act(() => {
      session.set(authenticatedSnapshot({ system: ['tenant.read'] }))
    })
    await screen.findByRole('navigation', { name: tAdmin('shell.navLabel') })
    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })

    await findSignInHeading()
    expect(querySessionEndedNotice()).toBeInTheDocument()
  })

  it.each(
    ['/', '/admin/tenants'].flatMap((path) =>
      LOGOUTS_SETTLING_SIGNED_IN.map((logout) => ({ path, ...logout })),
    ),
  )(
    'does not read a later end at $path as a sign-out when the logout $outcome',
    async ({ path, settle }) => {
      window.history.replaceState({}, '', path)
      const user = userEvent.setup()
      const session = createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      )
      let pending!: PendingLogout
      Object.assign(session, {
        logout: (): Promise<void> =>
          new Promise<void>((resolve, reject) => {
            pending = { resolve, reject }
          }),
      })
      renderDemoApp({ session })
      await screen.findByTestId('user-menu-trigger')
      await signOutFromHeaderMenu(user)

      await act(async () => {
        settle(session, pending)
      })
      act(() => {
        session.set(ANONYMOUS_SNAPSHOT)
      })

      await findSignInHeading()
      expect(querySessionEndedNotice()).toBeInTheDocument()
    },
  )

  it.each(['/', '/admin/tenants'])(
    'keeps the notice off at %s when a refused logout already ended the session',
    async (path) => {
      window.history.replaceState({}, '', path)
      const user = userEvent.setup()
      const session = createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      )
      Object.assign(session, {
        logout: (): Promise<void> => {
          session.set(ANONYMOUS_SNAPSHOT)
          return Promise.reject(new Error('logout refused'))
        },
      })
      renderDemoApp({ session })
      await screen.findByTestId('user-menu-trigger')
      await signOutFromHeaderMenu(user)
      await findSignInHeading()
      expect(querySessionEndedNotice()).not.toBeInTheDocument()

      act(() => {
        session.set({ ...ANONYMOUS_SNAPSHOT })
      })

      expect(
        screen.getByRole('heading', { level: 1, name: demoEnUS.signIn.heading }),
      ).toBeInTheDocument()
      expect(querySessionEndedNotice()).not.toBeInTheDocument()
    },
  )
})

describe('the device session history', () => {
  beforeEach(() => {
    settleSignOut(createTestSession(authenticatedSnapshot()))
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it.each([
    { area: 'tenant area at a declared path', path: '/account/profile' },
    { area: 'tenant area at an undeclared path', path: '/no-such-page' },
    { area: 'admin area', path: '/admin' },
  ])(
    'ends a full page load in the $area on the sign-in page with the notice',
    ({ path }) => {
      window.history.replaceState({}, '', path)
      window.localStorage.setItem(DEVICE_SESSION_STORAGE_KEY, '1')

      renderDemoApp()

      expect(
        screen.getByRole('heading', {
          level: 1,
          name: demoEnUS.signIn.heading,
        }),
      ).toBeInTheDocument()
      expect(querySessionEndedNotice()).toBeInTheDocument()
      expect(queryEndedScreenHeading()).not.toBeInTheDocument()
      expect(
        screen.queryByRole('heading', {
          level: 1,
          name: demoEnUS.notFound.heading,
        }),
      ).not.toBeInTheDocument()
      expect(window.location.pathname).toBe(path)
    },
  )

  it.each([
    { area: 'tenant area', path: '/account/profile' },
    { area: 'admin area', path: '/admin' },
  ])(
    'neither announces the end nor moves focus on a full page load in the $area',
    async ({ path }) => {
      window.history.replaceState({}, '', path)
      window.localStorage.setItem(DEVICE_SESSION_STORAGE_KEY, '1')

      renderDemoApp()
      const heading = screen.getByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      })
      // An announcement region writes its words on the second frame after it mounts.
      await act(
        () =>
          new Promise<void>((resolve) => {
            requestAnimationFrame(() =>
              requestAnimationFrame(() =>
                requestAnimationFrame(() => resolve()),
              ),
            )
          }),
      )

      expect(querySessionEndedNotice()).toBeInTheDocument()
      expect(
        screen.queryByText(tProductShell('announcements.sessionEnded')),
      ).toBeNull()
      expect(heading).not.toHaveFocus()
    },
  )

  it.each([
    {
      area: 'tenant area at a declared path',
      path: '/account/profile',
      expectLanding: () =>
        expect(
          screen.getByRole('heading', {
            level: 1,
            name: demoEnUS.signIn.heading,
          }),
        ).toBeInTheDocument(),
    },
    {
      area: 'tenant area at an undeclared path',
      path: '/no-such-page',
      expectLanding: () =>
        expect(
          screen.getByRole('heading', {
            level: 1,
            name: demoEnUS.notFound.heading,
          }),
        ).toBeInTheDocument(),
    },
    {
      area: 'admin area',
      path: '/admin/tenants',
      expectLanding: () =>
        expect(
          screen.getByRole('heading', {
            level: 1,
            name: demoEnUS.signIn.heading,
          }),
        ).toBeInTheDocument(),
    },
  ])(
    'shows the $area its first-visit page without the notice when the device holds no history',
    ({ path, expectLanding }) => {
      window.history.replaceState({}, '', path)

      renderDemoApp()

      expectLanding()
      expect(querySessionEndedNotice()).not.toBeInTheDocument()
      expect(queryEndedScreenHeading()).not.toBeInTheDocument()
    },
  )

  it.each([
    { surface: 'header menu', layout: undefined, trigger: 'user-menu-trigger' },
    {
      surface: 'side column account entry',
      layout: 'sidebar' as const,
      trigger: 'account-entry-trigger',
    },
  ])(
    'writes the history when signed in and clears it on a sign-out from the $surface',
    async ({ layout, trigger }) => {
      const user = userEvent.setup()
      const view = renderDemoApp({
        shellLayout: layout,
        session: sessionWithSignOut(authenticatedSnapshot()),
      })
      await user.click(await screen.findByTestId(trigger))
      expect(
        window.localStorage.getItem(DEVICE_SESSION_STORAGE_KEY),
      ).not.toBeNull()

      await user.click(
        screen.getByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
      )

      await findSignInHeading()
      expect(querySessionEndedNotice()).not.toBeInTheDocument()
      expect(
        window.localStorage.getItem(DEVICE_SESSION_STORAGE_KEY),
      ).toBeNull()
      view.unmount()

      renderDemoApp()

      expect(
        screen.getByRole('heading', {
          level: 1,
          name: demoEnUS.signIn.heading,
        }),
      ).toBeInTheDocument()
      expect(querySessionEndedNotice()).not.toBeInTheDocument()
    },
  )

  it('treats unavailable storage as no history and reports no error', async () => {
    const unavailable = {
      getItem: () => {
        throw new Error('storage unavailable')
      },
      setItem: () => {
        throw new Error('storage unavailable')
      },
      removeItem: () => {
        throw new Error('storage unavailable')
      },
      clear: () => {
        throw new Error('storage unavailable')
      },
    }
    vi.stubGlobal('localStorage', unavailable)
    window.history.replaceState({}, '', '/account/profile')
    const view = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })
    await screen.findByTestId('user-menu-trigger')
    view.unmount()

    renderDemoApp()

    expect(
      screen.getByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeInTheDocument()
    expect(querySessionEndedNotice()).not.toBeInTheDocument()
  })

  it('clears the history when a re-login exit ends the session', async () => {
    window.history.replaceState({}, '', '/account/security')
    window.localStorage.setItem(DEVICE_SESSION_STORAGE_KEY, '1')
    const session = createTestSession(
      authenticatedSnapshot({ system: ['tenant.read'] }),
    )
    renderDemoApp({ session })
    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.account.sections.security,
    })

    act(() => {
      session.set({
        ...ANONYMOUS_SNAPSHOT,
        signInAgain: { loginName: 'alice' },
      })
    })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeInTheDocument()
    expect(querySessionEndedNotice()).not.toBeInTheDocument()
    expect(
      window.localStorage.getItem(DEVICE_SESSION_STORAGE_KEY),
    ).toBeNull()
  })
})

describe('the navigation session check', () => {
  beforeEach(() => {
    settleSignOut(createTestSession(authenticatedSnapshot()))
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  function sessionRestoringOn401(session: TestSession): TestSession {
    Object.assign(session, {
      restore: (issue?: RequestFn): Promise<boolean> => {
        const read = (): Promise<unknown> =>
          issue === undefined
            ? authnSessionGet()
            : issue<unknown>('/api/v1/auth/session')
        return read().then(
          () => true,
          (error: unknown) => {
            if (!isApiError(error) || error.status !== 401) {
              throw error
            }
            session.set(ANONYMOUS_SNAPSHOT)
            return false
          },
        )
      },
    })
    return session
  }

  function bindSessionReadBackend(
    answer: () => Promise<unknown>,
  ): {
    readonly reads: () => number
    readonly signals: () => readonly (AbortSignal | undefined)[]
  } {
    const backend = createBackend('data')
    let reads = 0
    const signals: (AbortSignal | undefined)[] = []
    bindRequestFn(<T,>(path: string, options?: RequestOptions): Promise<T> => {
      if (path === '/api/v1/auth/session') {
        reads += 1
        signals.push(options?.signal)
        return answer().then((body) => body as T)
      }
      return backend(path, options)
    })
    return { reads: () => reads, signals: () => signals }
  }

  function revokedSessionRead(session: TestSession): () => Promise<unknown> {
    const failure = new ApiError({
      status: 401,
      code: 'client.http.401',
      attempts: 1,
    })
    return () => {
      const issue: RequestFn = () => Promise.reject(failure)
      return session.restore(issue).then(() => {
        throw failure
      })
    }
  }

  const navigationCheckRoutes: RouteTable = [
    { path: '/', view: () => null },
    { path: '/replaced', view: () => null },
  ]

  function NavigationCheckFrame(): ReactElement {
    useNavigationSessionCheck()
    const redirect = useRedirect()
    return (
      <button type="button" onClick={() => redirect('/replaced')}>
        redirect
      </button>
    )
  }

  function NavigationCheckHarness(): ReactElement {
    return (
      <RouteProvider
        table={navigationCheckRoutes}
        fallback={() => null}
        navigationFocus="none"
      >
        <NavigationCheckFrame />
      </RouteProvider>
    )
  }

  it('ends an in-app navigation in the tenant area when the session read answers 401', async () => {
    window.history.replaceState({}, '', '/')
    const session = sessionRestoringOn401(
      createTestSession(authenticatedSnapshot()),
    )
    const { reads } = bindSessionReadBackend(revokedSessionRead(session))
    const user = userEvent.setup()
    renderDemoApp({ session })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()
    expect(reads()).toBe(0)

    await user.click(screen.getByRole('link', { name: demoEnUS.nav.home }))

    expect(await findSignInHeading()).toBeInTheDocument()
    expect(querySessionEndedNotice()).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).not.toBeInTheDocument()
    expect(reads()).toBe(1)
  })

  it('ends an in-app navigation in the admin area when the session read answers 401', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const session = sessionRestoringOn401(
      createTestSession(
        authenticatedSnapshot({
          system: ['tenant.read', 'settings.read'],
        }),
      ),
    )
    bindSessionReadBackend(revokedSessionRead(session))
    const user = userEvent.setup()
    renderDemoApp({ session })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: tAdmin('tenants.title'),
      }),
    ).toBeInTheDocument()

    const nav = screen.getByRole('navigation', {
      name: tAdmin('shell.navLabel'),
    })
    await user.click(
      within(nav).getByRole('link', { name: tAdmin('settings.title') }),
    )

    expect(await findSignInHeading()).toBeInTheDocument()
    expect(querySessionEndedNotice()).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        level: 1,
        name: tAdmin('settings.title'),
      }),
    ).not.toBeInTheDocument()
  })

  it('keeps the navigation when the session read answers 200 and reads exactly once', async () => {
    window.history.replaceState({}, '', '/')
    const session = createTestSession(authenticatedSnapshot())
    const { reads } = bindSessionReadBackend(() =>
      Promise.resolve({ authenticated: true }),
    )
    const user = userEvent.setup()
    renderDemoApp({ session })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()

    await user.click(screen.getByRole('link', { name: demoEnUS.nav.home }))

    expect(
      screen.getByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).not.toBeInTheDocument()
    await waitFor(() => expect(reads()).toBe(1))
    await act(async () => {
      await Promise.resolve()
    })
    expect(reads()).toBe(1)
  })

  it('issues one session read while a previous navigation read is in flight', async () => {
    window.history.replaceState({}, '', '/')
    const session = createTestSession(authenticatedSnapshot())
    let release!: () => void
    const inFlight = new Promise<unknown>((resolve) => {
      release = () => resolve({ authenticated: true })
    })
    const { reads } = bindSessionReadBackend(() => inFlight)
    const user = userEvent.setup()
    renderDemoApp({ session })
    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.home.heading,
    })

    await user.click(screen.getByRole('link', { name: demoEnUS.nav.home }))
    await waitFor(() => expect(reads()).toBe(1))

    act(() => {
      window.history.pushState({}, '', '/no-such-page')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.notFound.heading,
      }),
    ).toBeInTheDocument()
    await waitFor(() => expect(reads()).toBe(1))

    act(() => {
      release()
    })
    await waitFor(() => expect(reads()).toBe(1))
  })

  it('does not read the session on first mount', async () => {
    window.history.replaceState({}, '', '/')
    const session = createTestSession(authenticatedSnapshot())
    const { reads } = bindSessionReadBackend(() =>
      Promise.resolve({ authenticated: true }),
    )
    renderDemoApp({ session })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()
    await act(async () => {
      await Promise.resolve()
    })
    expect(reads()).toBe(0)
  })

  it('does not read the session when the first navigation is a REPLACE redirect', async () => {
    window.history.replaceState({}, '', '/')
    const session = createTestSession(authenticatedSnapshot())
    const { reads } = bindSessionReadBackend(() =>
      Promise.resolve({ authenticated: true }),
    )
    const user = userEvent.setup()
    renderDemoApp({ session, wrap: () => <NavigationCheckHarness /> })

    await user.click(screen.getByRole('button', { name: 'redirect' }))
    await waitFor(() => expect(window.location.pathname).toBe('/replaced'))
    await act(async () => {
      await Promise.resolve()
    })
    expect(reads()).toBe(0)
  })

  it('reads the session on a later REPLACE navigation to the same path', async () => {
    window.history.replaceState({}, '', '/')
    const session = createTestSession(authenticatedSnapshot())
    const { reads } = bindSessionReadBackend(() =>
      Promise.resolve({ authenticated: true }),
    )
    const user = userEvent.setup()
    renderDemoApp({ session, wrap: () => <NavigationCheckHarness /> })

    await user.click(screen.getByRole('button', { name: 'redirect' }))
    await waitFor(() => expect(window.location.pathname).toBe('/replaced'))
    await act(async () => {
      await Promise.resolve()
    })
    expect(reads()).toBe(0)

    await user.click(screen.getByRole('button', { name: 'redirect' }))
    await waitFor(() => expect(reads()).toBe(1))
  })

  it('does not read the session on the account landing redirect', async () => {
    window.history.replaceState({}, '', '/account')
    const session = createTestSession(authenticatedSnapshot())
    const { reads } = bindSessionReadBackend(() =>
      Promise.resolve({ authenticated: true }),
    )
    renderDemoApp({ session })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.account.sections.profile,
      }),
    ).toBeInTheDocument()
    await act(async () => {
      await Promise.resolve()
    })
    expect(reads()).toBe(0)
  })

  it('aborts an in-flight session read when the app unmounts', async () => {
    window.history.replaceState({}, '', '/')
    const session = createTestSession(authenticatedSnapshot())
    let release!: () => void
    const pending = new Promise<unknown>((resolve) => {
      release = () => resolve({ authenticated: true })
    })
    const { reads, signals } = bindSessionReadBackend(() => pending)
    const user = userEvent.setup()
    const view = renderDemoApp({ session })
    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.home.heading,
    })

    await user.click(screen.getByRole('link', { name: demoEnUS.nav.home }))
    await waitFor(() => expect(signals().length).toBe(1))
    expect(signals()[0]?.aborted).toBe(false)

    view.unmount()
    expect(signals()[0]?.aborted).toBe(true)
    release()
    await act(async () => {
      await Promise.resolve()
    })
    expect(reads()).toBe(1)
  })
})

const ORGANIZATION_MEMORY_KEY = 'demo-web.current-organization:account-1'
const OTHER_ORGANIZATION_MEMORY_KEY =
  'demo-web.current-organization:account-2'

const REFRESH_TENANTS = [
  { name: 'acme', display_name: '', kind: 'business' },
  { name: 'globex', display_name: '', kind: 'business' },
  { name: 'personal-test', display_name: '', kind: 'personal' },
]

function bindSelfList(tenantsAtRead: (string | null)[]): void {
  bindRequestFn(<T,>(path: string): Promise<T> => {
    if (path === '/api/v1/auth/me/tenants') {
      return Promise.resolve({ tenants: REFRESH_TENANTS } as T)
    }
    tenantsAtRead.push(getCurrentTenant())
    return Promise.reject(new Error(`unexpected request: ${path}`))
  })
}

function simulateFullPageRefresh(): void {
  setCurrentTenant(null)
  setTenantNames(new Map())
  clearSelfTenants()
}

describe('the remembered organization', () => {
  afterEach(() => {
    window.localStorage.removeItem(ORGANIZATION_MEMORY_KEY)
    window.localStorage.removeItem(OTHER_ORGANIZATION_MEMORY_KEY)
    vi.restoreAllMocks()
  })

  it('is the current organization again after a full page refresh when it is still in the list', async () => {
    window.localStorage.setItem(ORGANIZATION_MEMORY_KEY, 'globex')
    simulateFullPageRefresh()
    bindSelfList([])

    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await waitFor(() => expect(getCurrentTenant()).toBe('globex'))
  })

  it('remembers what the selection committed, so the next load restores it', async () => {
    simulateFullPageRefresh()
    bindSelfList([])
    const first = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })
    await waitFor(() => expect(getCurrentTenant()).toBe('acme'))
    await waitFor(() =>
      expect(window.localStorage.getItem(ORGANIZATION_MEMORY_KEY)).toBe('acme'),
    )
    window.localStorage.setItem(ORGANIZATION_MEMORY_KEY, 'globex')
    first.unmount()

    simulateFullPageRefresh()
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await waitFor(() => expect(getCurrentTenant()).toBe('globex'))
  })

  it('falls back to the default when it is no longer in the list, and no tenant read names it', async () => {
    window.localStorage.setItem(ORGANIZATION_MEMORY_KEY, 'gone')
    simulateFullPageRefresh()
    const tenantsAtRead: (string | null)[] = []
    bindSelfList(tenantsAtRead)

    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await waitFor(() => expect(getCurrentTenant()).toBe('acme'))
    expect(tenantsAtRead).not.toContain('gone')
  })

  it('belongs to one account: another account on the device settles on the default', async () => {
    window.localStorage.setItem(ORGANIZATION_MEMORY_KEY, 'globex')
    simulateFullPageRefresh()
    bindSelfList([])
    const base = authenticatedSnapshot()
    if (base.state !== 'authenticated' || base.principal === null) {
      throw new Error('the snapshot must carry a principal')
    }

    renderDemoApp({
      session: createTestSession({
        ...base,
        principal: { ...base.principal, account_id: 'account-2' },
      }),
    })

    await waitFor(() => expect(getCurrentTenant()).toBe('acme'))
    expect(window.localStorage.getItem(ORGANIZATION_MEMORY_KEY)).toBe('globex')
    expect(window.localStorage.getItem(OTHER_ORGANIZATION_MEMORY_KEY)).toBe(
      'acme',
    )
  })

  it('is neither read nor written while impersonating', async () => {
    window.localStorage.setItem(ORGANIZATION_MEMORY_KEY, 'globex')
    simulateFullPageRefresh()
    const tenantsAtRead: (string | null)[] = []
    bindSelfList(tenantsAtRead)

    renderDemoApp({
      session: createTestSession({
        ...authenticatedSnapshot(),
        impersonating: true,
      }),
    })

    await act(async () => {
      await Promise.resolve()
    })
    expect(getCurrentTenant()).not.toBe('globex')
    expect(tenantsAtRead).not.toContain('globex')
    expect(window.localStorage.getItem(ORGANIZATION_MEMORY_KEY)).toBe('globex')
  })

  it('is the organization an admin URL loaded directly settles on', async () => {
    window.localStorage.setItem(ORGANIZATION_MEMORY_KEY, 'globex')
    simulateFullPageRefresh()
    window.history.replaceState({}, '', '/admin/tenants')
    bindSelfList([])

    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
    })

    await waitFor(() => expect(getCurrentTenant()).toBe('globex'))
  })

  it('does not stop the default settling when the device storage throws', async () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('storage unavailable')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('storage unavailable')
    })
    simulateFullPageRefresh()
    bindSelfList([])

    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await waitFor(() => expect(getCurrentTenant()).toBe('acme'))
  })
})

describe('a re-login exit lands on the sign-in page without the notice in both areas', () => {
  it.each([
    {
      area: 'tenant',
      path: '/account/security',
      landed: () =>
        screen.findByRole('heading', {
          level: 1,
          name: demoEnUS.account.sections.security,
        }),
    },
    {
      area: 'admin',
      path: '/admin/tenants',
      landed: () =>
        screen.findByRole('navigation', { name: tAdmin('shell.navLabel') }),
    },
  ])(
    'renders the $area area sign-in surface at the same path with the username filled in',
    async ({ path, landed }) => {
      window.history.replaceState({}, '', path)
      const session = createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      )
      renderDemoApp({ session })
      await landed()

      act(() => {
        session.set({
          ...ANONYMOUS_SNAPSHOT,
          signInAgain: { loginName: 'alice' },
        })
      })

      expect(
        await screen.findByRole('heading', {
          level: 1,
          name: demoEnUS.signIn.heading,
        }),
      ).toBeInTheDocument()
      expect(
        screen.getByLabelText(tAuth('passwordSignIn.identifierLabel')),
      ).toHaveValue('alice')
      expect(querySessionEndedNotice()).not.toBeInTheDocument()
      expect(queryEndedScreenHeading()).not.toBeInTheDocument()
      expect(window.location.pathname).toBe(path)

      act(() => {
        session.set(ANONYMOUS_SNAPSHOT)
      })

      expect(
        screen.getByRole('heading', { level: 1, name: demoEnUS.signIn.heading }),
      ).toBeInTheDocument()
      expect(
        screen.getByLabelText(tAuth('passwordSignIn.identifierLabel')),
      ).toHaveValue('alice')
      expect(querySessionEndedNotice()).not.toBeInTheDocument()
      expect(queryEndedScreenHeading()).not.toBeInTheDocument()
      expect(window.location.pathname).toBe(path)
    },
  )
})

describe('the admin area', () => {
  it('follows a session that ends to the sign-in page with the notice', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const session = createTestSession(
      authenticatedSnapshot({ system: ['tenant.read'] }),
    )
    renderDemoApp({ session })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()

    act(() => {
      session.set(ANONYMOUS_SNAPSHOT)
    })
    expect(await findSignInHeading()).toBeInTheDocument()
    expect(querySessionEndedNotice()).toBeInTheDocument()
    expect(queryEndedScreenHeading()).not.toBeInTheDocument()
    expect(
      screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).not.toBeInTheDocument()
  })

  it('renders an anonymous viewer at an admin path the sign-in surface, not the admin', () => {
    window.history.replaceState({}, '', '/admin/tenants')
    renderDemoApp()

    expect(
      screen.getByRole('heading', { level: 1, name: demoEnUS.signIn.heading }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).not.toBeInTheDocument()
  })

  it('admits a page whose permission the principal holds', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
    })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: tAdmin('tenants.title'),
      }),
    ).toBeInTheDocument()
  })

  it('settles a tenant for an admin URL loaded directly, so the permission read answers', async () => {
    setCurrentTenant(null)
    window.history.replaceState({}, '', '/admin/tenants')
    const requested: string[] = []
    const tenantAtRead: (string | null)[] = []
    bindRequestFn(<T,>(path: string): Promise<T> => {
      requested.push(path)
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [{ id: TENANT_ID, name: 'acme' }],
        } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        tenantAtRead.push(getCurrentTenant())
        return Promise.resolve({
          platform: ['tenant.read'],
          tenant: [],
        } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    const base = createTestSession(authenticatedSnapshot())
    const session: AuthSession = {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: { ...current.permissionSets, [domain]: perms },
        })
      },
    }
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    expect(tenantAtRead).toEqual([TENANT_ID])
    expect(requested).toContain('/api/v1/auth/me/tenants')
    expect(
      requested.some((path) => path.includes('/orgs/personal')),
      'the app must not call the retired personal-organization ensure route',
    ).toBe(false)
  })

  it('settles the caller list when the deployment serves no roster', async () => {
    setCurrentTenant(null)
    setTenantNames(new Map())
    window.history.replaceState({}, '', '/admin/settings')
    const requested: string[] = []
    bindRequestFn(<T,>(path: string): Promise<T> => {
      requested.push(path)
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [{ id: TENANT_ID, name: TENANT_ID }],
        } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({
          platform: ['settings.read'],
          tenant: [],
        } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    await loadSelfTenants()
    const base = createTestSession(
      authenticatedSnapshot({
        system: null,
        features: readyFeatures('settings.admin'),
      }),
    )
    const session: AuthSession = {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: { ...current.permissionSets, [domain]: perms },
        })
      },
    }
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    expect(requested).not.toContain('/api/v1/system/tenants')

    clearSelfTenants()
  })

  it('turns a member who reaches an admin page directly out of the admin entirely', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: [] })),
    })

    expect(
      screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: tAdmin('tenants.title') }),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText(tUiKit('emptyState.noPermission.title')),
    ).not.toBeInTheDocument()

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/')
  })

  it('turns a member away from every admin path, not only the one typed', async () => {
    for (const path of ['/admin', '/admin/audit']) {
      window.history.replaceState({}, '', path)
      const { unmount } = renderDemoApp({
        session: createTestSession(authenticatedSnapshot({ system: [] })),
      })
      expect(
        await screen.findByRole('heading', {
          level: 1,
          name: demoEnUS.home.heading,
        }),
      ).toBeInTheDocument()
      expect(
        screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
      ).not.toBeInTheDocument()
      unmount()
    }
  })

  it('shows no admin to a viewer whose platform permission set is still unknown', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    expect(
      await screen.findByRole('progressbar', {
        name: demoEnUS.admin.accessPending,
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).not.toBeInTheDocument()
  })

  it('turns a member who loads an admin URL directly out of the admin, without a roster read', async () => {
    setCurrentTenant(null)
    setTenantNames(new Map())
    window.history.replaceState({}, '', '/admin/tenants')
    const requested: string[] = []
    bindRequestFn(<T,>(path: string): Promise<T> => {
      requested.push(path)
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [{ id: TENANT_ID, name: TENANT_ID }],
        } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({ platform: [], tenant: [] } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    const base = createTestSession(authenticatedSnapshot({ system: null }))
    const session: AuthSession = {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: { ...current.permissionSets, [domain]: perms },
        })
      },
    }
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/')
    expect(requested).toContain('/api/v1/authz/me/permissions')
    expect(requested).not.toContain('/api/v1/system/tenants')

    clearSelfTenants()
  })

  it('lands an invited member’s admin load back in their own tenant', async () => {
    const INVITED = 'invited-tenant'
    setCurrentTenant(null)
    setTenantNames(new Map())
    window.history.replaceState({}, '', '/admin')
    const requested: string[] = []
    bindRequestFn(<T,>(path: string): Promise<T> => {
      requested.push(path)
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [{ id: INVITED, name: INVITED }],
        } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.resolve({ platform: [], tenant: [] } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    const base = createTestSession(authenticatedSnapshot({ system: null }))
    const session: AuthSession = {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: { ...current.permissionSets, [domain]: perms },
        })
      },
    }
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    await waitFor(() => expect(window.location.pathname).toBe('/'))
    await waitFor(() => expect(getCurrentTenant()).toBe(INVITED))
    expect(requested).not.toContain('/api/v1/system/tenants')

    clearSelfTenants()
  })

  it('keeps a staff member whose only membership is personal in the admin', async () => {
    const PERSONAL = 'my-space'
    setCurrentTenant(null)
    setTenantNames(new Map())
    window.history.replaceState({}, '', '/admin/settings')
    const tenantAtRead: (string | null)[] = []
    const requested: string[] = []
    bindRequestFn(<T,>(path: string): Promise<T> => {
      requested.push(path)
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [{ name: PERSONAL, kind: 'personal' }],
        } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        tenantAtRead.push(getCurrentTenant())
        return Promise.resolve({
          platform: ['tenant.read'],
          tenant: [],
        } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    const base = createTestSession(authenticatedSnapshot({ system: null }))
    const session: AuthSession = {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: { ...current.permissionSets, [domain]: perms },
        })
      },
    }
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    expect(tenantAtRead).toEqual([PERSONAL])
    expect(requested).not.toContain('/api/v1/system/tenants')

    clearSelfTenants()
  })

  it('sends a viewer whose address is unproved to the verification page', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    bindRequestFn(<T,>(path: string): Promise<T> => {
      if (path === '/api/v1/auth/me') {
        return Promise.resolve({
          identifiers: [],
          password_set: false,
          verification: { state: 'pending' },
        } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await waitFor(() => expect(window.location.pathname).toBe('/account'))
    expect(window.location.search).toBe('?verify=1')
    expect(
      screen.queryByRole('progressbar', {
        name: demoEnUS.admin.accessPending,
      }),
    ).not.toBeInTheDocument()

    bindRequestFn(<T,>(): Promise<T> =>
      Promise.reject(new Error('no request is scripted')),
    )
  })

  it('admits the admin once a staff platform set lands', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const staff = createTestSession(authenticatedSnapshot())
    renderDemoApp({ session: staff })

    expect(
      await screen.findByRole('progressbar', {
        name: demoEnUS.admin.accessPending,
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).not.toBeInTheDocument()

    act(() => {
      staff.set(authenticatedSnapshot({ system: ['tenant.read'] }))
    })
    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
  })

  it('redirects a member out once their empty set lands, never showing the shell', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const member = createTestSession(authenticatedSnapshot())
    renderDemoApp({ session: member })
    expect(
      await screen.findByRole('progressbar', {
        name: demoEnUS.admin.accessPending,
      }),
    ).toBeInTheDocument()

    act(() => {
      member.set(authenticatedSnapshot({ system: [] }))
    })
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/')
    expect(
      screen.queryByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).not.toBeInTheDocument()
  })

  it('moves between admin pages without reloading, keeping the session', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({
          system: ['tenant.read', 'settings.read', 'audit.read'],
        }),
      ),
    })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: tAdmin('tenants.title'),
      }),
    ).toBeInTheDocument()

    const nav = screen.getByRole('navigation', {
      name: tAdmin('shell.navLabel'),
    })
    await user.click(
      within(nav).getByRole('link', { name: tAdmin('settings.title') }),
    )

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: tAdmin('settings.title'),
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).not.toBeInTheDocument()
  })

  it('renders the same brand in its top bar and the account entry in the nav drawer', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
    })

    const brand = await screen.findByText(demoEnUS.app.title)
    const banner = brand.closest('header')
    expect(banner).not.toBeNull()
    expect(
      within(banner as HTMLElement).getByTestId('user-menu-trigger'),
    ).toBeInTheDocument()

    await user.click(screen.getByTestId('account-entry-trigger'))
    for (const name of [demoEnUS.nav.account, demoEnUS.userMenu.signOut]) {
      expect(screen.getByRole('menuitem', { name })).toBeInTheDocument()
    }
  })

  it('starts the admin sidebar with the way back to the app, and the account menu no longer carries it', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
    })

    const nav = await screen.findByRole('navigation', {
      name: tAdmin('shell.navLabel'),
    })
    const links = within(nav).getAllByRole('link')
    expect(links[0]).toHaveAccessibleName(demoEnUS.admin.backToApp)
    expect(links[0]).toHaveAttribute('href', '/')
    expect(
      within(nav)
        .getAllByRole('link')
        .filter((link) => link.textContent === demoEnUS.admin.backToApp),
    ).toHaveLength(1)

    for (const trigger of ['user-menu-trigger', 'account-entry-trigger']) {
      await user.click(screen.getByTestId(trigger))
      const menu = await screen.findByRole('menu')
      expect(
        within(menu).queryByRole('menuitem', { name: demoEnUS.admin.backToApp }),
      ).toBeNull()
      await user.keyboard('{Escape}')
      await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    }
  })

  it('collapses the admin sidebar from the header control', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
    })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: tLayout('appShell.collapseNav') }),
    )
    expect(
      screen.getByRole('button', { name: tLayout('appShell.expandNav') }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).toBeInTheDocument()
  })

  it('keeps the sidebar collapse across the admin/tenant switch', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
    })

    await user.click(
      screen.getByRole('button', { name: tLayout('appShell.collapseNav') }),
    )
    await user.click(
      await screen.findByRole('link', { name: demoEnUS.admin.backToApp }),
    )
    expect(
      await screen.findByRole('button', { name: tLayout('appShell.expandNav') }),
    ).toBeInTheDocument()
  })
})

describe('the organization admin path', () => {
  afterEach(() => {
    window.localStorage.removeItem(ORGANIZATION_MEMORY_KEY)
  })

  it("takes the viewer to the new tenant's home when a switch happens there", async () => {
    const user = userEvent.setup()
    window.history.replaceState({}, '', '/organization/admin')
    bindRequestFn(<T,>(path: string): Promise<T> => {
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [
            { name: 'acme', kind: 'business' },
            { name: 'globex', kind: 'business' },
          ],
        } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const submenu = await openOrganizationSubmenu(user, 'acme')
    await user.click(within(submenu).getByRole('menuitem', { name: 'globex' }))

    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(getCurrentTenant()).toBe('globex')
  })

  it('hands the account security page to the organization surface', async () => {
    window.history.replaceState({}, '', '/organization/admin/settings')
    const base = createBackend('data')
    bindRequestFn(<T,>(path: string, options?: RequestOptions): Promise<T> => {
      if (path === '/api/v1/auth/factors') {
        return Promise.resolve({ factors: [] } as T)
      }
      if (
        path === '/api/v1/auth/me/tenants' ||
        path === '/api/v1/authz/me/permissions' ||
        path === '/api/v1/tenants/acme/settings' ||
        path === '/api/v1/tenants/acme/sso/providers'
      ) {
        return base<T>(path, options)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    const session = createTestSession(authenticatedSnapshot())
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    expect(
      await screen.findByText(tAdmin('organization.security.mfa.noOwnFactor')),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('link', {
        name: tAdmin('organization.security.mfa.addFactor'),
      }),
    ).toHaveAttribute('href', ACCOUNT_SECTION_PATHS.security)
  })
})

describe('a staff viewer whose platform permission is not the dashboard code', () => {

  const staff = (...codes: readonly string[]) =>
    createTestSession(authenticatedSnapshot({ system: [...codes] }))

  it('offers a menu entry that targets the first admin page whose code they hold', async () => {
    window.history.replaceState({}, '', '/')
    settlePlatformOrganization()
    renderDemoApp({ session: staff('audit.read') })

    const user = userEvent.setup()
    const menu = await openHeaderAccountMenu(user)
    expect(
      await within(menu).findByRole('menuitem', { name: demoEnUS.nav.admin }),
    ).toHaveAttribute('href', '/admin/audit')
  })

  it('admits the admin area, which keys on holding any platform permission', async () => {
    window.history.replaceState({}, '', '/admin/audit')
    renderDemoApp({ session: staff('tenant.write') })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/admin/audit')
    expect(
      await screen.findByText(tUiKit('emptyState.noPermission.title')),
    ).toBeInTheDocument()
  })

  it('admits the page whose own code the principal holds', async () => {
    window.history.replaceState({}, '', '/admin/audit')
    renderDemoApp({ session: staff('audit.read') })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: tAdmin('audit.title'),
      }),
    ).toBeInTheDocument()
  })

  it('turns them away from a page whose own code they lack, the frame intact', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    renderDemoApp({ session: staff('audit.read') })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    expect(
      await screen.findByText(tUiKit('emptyState.noPermission.title')),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        level: 1,
        name: tAdmin('tenants.title'),
      }),
    ).not.toBeInTheDocument()
  })

  it('turns them away from the code-less tenant detail page too', async () => {
    window.history.replaceState({}, '', '/admin/tenants/xyz')
    renderDemoApp({ session: staff('audit.read') })

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    expect(
      await screen.findByText(tUiKit('emptyState.noPermission.title')),
    ).toBeInTheDocument()
  })
})

describe('the tenant area header controls', () => {
  it('keeps the visible avatar glyph inside the account entry name', async () => {
    const snapshot = authenticatedSnapshot()
    renderDemoApp({ session: createTestSession(snapshot) })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const displayName = (snapshot.principal?.display_name ?? '').trim()
    const label = trigger.getAttribute('aria-label') ?? ''
    expect(displayName).not.toBe('')
    expect(label.endsWith(displayName)).toBe(true)
    expect(label.length).toBeGreaterThan(displayName.length)
    expect((trigger.textContent ?? '').trim()).not.toBe('')
  })

  it('raises the header icon controls to the 44px floor under a coarse pointer', async () => {
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const gated = [await screen.findByTestId('account-entry-trigger')]
    for (const control of gated) {
      expect(hasCoarsePointerTouchTarget(control)).toBe(true)
    }
  })

  it('offers no language switch in the tenant header', async () => {
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await waitFor(() => {
      const [banner] = screen.getAllByRole('banner')
      const menus = within(banner as HTMLElement)
        .getAllByRole('button')
        .filter((button) => button.getAttribute('aria-haspopup') === 'menu')
      expect(menus).toHaveLength(1)
    })
    const [banner] = screen.getAllByRole('banner')
    expect(
      within(banner as HTMLElement).getByTestId('user-menu-trigger'),
    ).toBeInTheDocument()
  })

  it('offers only the tenants the seeded deployment registers', async () => {
    bindRequestFn(<T,>(path: string): Promise<T> => {
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({
          tenants: [{ name: 'acme', kind: 'business' }],
        } as T)
      }
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    const user = userEvent.setup()
    const menu = await openHeaderAccountMenu(user)
    expect(
      await within(menu).findByRole('group', { name: 'acme' }),
    ).toBeInTheDocument()
    expect(within(menu).queryByRole('menuitem', { name: 'acme' })).toBeNull()
    expect(screen.queryByText('Globex Corp.')).toBeNull()
    expect(getCurrentTenant()).toBe('acme')
  })

  it('collapses and expands the sidebar from the header control', async () => {
    const user = userEvent.setup()
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await user.click(
      screen.getByRole('button', { name: tLayout('appShell.collapseNav') }),
    )
    expect(
      screen.getByRole('button', { name: tLayout('appShell.expandNav') }),
    ).toBeInTheDocument()
  })

})

describe('the tenant navigation', () => {
  it('leaves a modified click on an entry to the browser', async () => {
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const entry = await screen.findByRole('link', { name: demoEnUS.nav.home })

    let appPreventedDefault: boolean | null = null
    const recordAndCancel = (event: MouseEvent): void => {
      appPreventedDefault = event.defaultPrevented
      event.preventDefault()
    }
    document.addEventListener('click', recordAndCancel, { once: true })
    fireEvent.click(entry, { ctrlKey: true })

    expect(appPreventedDefault).toBe(false)
    expect(window.location.pathname).toBe('/')
  })
})

describe('the tenant account navigation group', () => {
  const SECTION_LABELS = [
    demoEnUS.account.sections.profile,
    demoEnUS.account.sections.security,
    demoEnUS.account.sections.sessions,
    demoEnUS.userMenu.preferences,
  ] as const

  it('lists only the business routes in the application sidebar, starting from home', async () => {
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })

    const links = within(nav).getAllByRole('link')
    expect(links.map((link) => link.textContent)).toEqual([demoEnUS.nav.home])
    expect(within(nav).queryByRole('button')).toBeNull()
    expect(
      within(nav).queryByRole('link', { name: demoEnUS.nav.account }),
    ).toBeNull()
  })

  it('opens the account area with a sidebar of the way back to the app and the four account pages', async () => {
    window.history.replaceState({}, '', '/account/security')
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })

    await within(nav).findByRole('link', {
      name: demoEnUS.account.sections.security,
    })
    expect(
      within(nav)
        .getAllByRole('link')
        .map((link) => link.textContent),
    ).toEqual([demoEnUS.admin.backToApp, ...SECTION_LABELS])
    expect(
      within(nav).queryByRole('link', { name: demoEnUS.nav.home }),
    ).toBeNull()
    expect(
      within(nav).getByRole('link', { name: demoEnUS.admin.backToApp }),
    ).toHaveAttribute('href', '/')
  })

  it('marks only the open account page as the current page', async () => {
    window.history.replaceState({}, '', '/account/security')
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })

    const current = await within(nav).findByRole('link', {
      name: demoEnUS.account.sections.security,
    })
    expect(current).toHaveAttribute('aria-current', 'page')
    for (const label of [
      demoEnUS.admin.backToApp,
      demoEnUS.account.sections.profile,
      demoEnUS.account.sections.sessions,
      demoEnUS.userMenu.preferences,
    ]) {
      expect(
        within(nav).getByRole('link', { name: label }),
        label,
      ).not.toHaveAttribute('aria-current')
    }
  })

  it('returns from the account area to the application sidebar through the first entry', async () => {
    window.history.replaceState({}, '', '/account/security')
    const user = userEvent.setup()
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })

    await user.click(
      await within(nav).findByRole('link', { name: demoEnUS.admin.backToApp }),
    )

    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(
      within(
        await screen.findByRole('navigation', {
          name: tLayout('appShell.navLabel'),
        }),
      )
        .getAllByRole('link')
        .map((link) => link.textContent),
    ).toEqual([demoEnUS.nav.home])
  })

  it.each([
    ['the header avatar menu', 'user-menu-trigger'],
    ['the sidebar account row menu', 'account-entry-trigger'],
  ] as const)('keeps the four account pages and the transfer requests out of %s, and enters the area by account settings', async (_name, trigger) => {
    const user = userEvent.setup()
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })
    await user.click(await screen.findByTestId(trigger))
    const menu = await screen.findByRole('menu')

    expect(
      within(menu).getByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
    ).toBeInTheDocument()
    for (const label of SECTION_LABELS) {
      expect(
        within(menu).queryByRole('menuitem', { name: label }),
        label,
      ).toBeNull()
    }
    expect(
      within(menu).queryByRole('menuitem', {
        name: /transfer requests/i,
      }),
    ).toBeNull()
  })

  it('keeps the four account pages out of the admin area account menu, which enters account settings only', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
    })
    await user.click(await screen.findByTestId('account-entry-trigger'))
    const menu = await screen.findByRole('menu')

    expect(
      within(menu).getByRole('menuitem', { name: demoEnUS.nav.account }),
    ).toBeInTheDocument()
    expect(
      within(menu).getByRole('menuitem', { name: demoEnUS.userMenu.signOut }),
    ).toBeInTheDocument()
    for (const label of SECTION_LABELS) {
      expect(
        within(menu).queryByRole('menuitem', { name: label }),
        label,
      ).toBeNull()
    }
  })

  it('opens the account area from account settings in the admin area account menu', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
    })
    await user.click(await screen.findByTestId('account-entry-trigger'))
    const menu = await screen.findByRole('menu')

    await user.click(
      within(menu).getByRole('menuitem', { name: demoEnUS.nav.account }),
    )

    await waitFor(() =>
      expect(window.location.pathname).toBe(ACCOUNT_SECTION_PATHS.profile),
    )
  })
})

describe('the tenant navigation icons', () => {
  const CASES = [
    {
      language: 'en-US',
      labels: [demoEnUS.nav.home],
      collapse: tLayout('appShell.collapseNav'),
      open: tLayout('appShell.openNav'),
    },
    {
      language: 'zh-CN',
      labels: [demoZhCN.nav.home],
      collapse: tLayoutZh('appShell.collapseNav'),
      open: tLayoutZh('appShell.openNav'),
    },
  ] as const

  afterEach(() => {
    mockMatchMedia(true)
  })

  it.each(CASES)(
    'keeps an icon and a tooltip on every collapsed entry ($language)',
    async ({ language, labels, collapse }) => {
      mockMatchMedia(true)
      const user = userEvent.setup()
      renderDemoApp({
        session: createTestSession(authenticatedSnapshot()),
        language,
      })

      await screen.findByRole('link', { name: labels[0] })
      await user.click(screen.getByRole('button', { name: collapse }))

      for (const label of labels) {
        const link = screen.getByRole('link', { name: label })
        expect(
          link.querySelector(`.${listItemIconClasses.root} svg`),
        ).not.toBeNull()
        const textRoot = link.querySelector(`.${listItemTextClasses.root}`)
        expect(textRoot).toHaveStyle({ position: 'absolute' })
      }

      for (const label of labels) {
        await user.hover(screen.getByRole('link', { name: label }))
        expect(await screen.findByRole('tooltip')).toHaveTextContent(label)
      }
    },
  )

  it('leaves the temporary drawer at narrow widths with icons beside visible labels', async () => {
    mockMatchMedia(false)
    const user = userEvent.setup()
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    await user.click(
      screen.getByRole('button', { name: tLayout('appShell.openNav') }),
    )

    for (const label of [demoEnUS.nav.home]) {
      const link = screen.getByRole('link', { name: label })
      expect(link.querySelector(`.${listItemIconClasses.root} svg`)).not.toBeNull()
      const textRoot = link.querySelector(`.${listItemTextClasses.root}`)
      expect(textRoot).not.toHaveStyle({ position: 'absolute' })
    }
  })
})

describe('the not-found fallback', () => {
  it('renders for the object page the skeleton no longer ships', async () => {
    window.history.replaceState({}, '', '/objects')
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.notFound.heading,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('link', { name: demoEnUS.notFound.home }),
    ).toHaveAttribute('href', '/')
  })

  it('explains the dead link in the user terms and offers a way home', async () => {
    window.history.replaceState({}, '', '/admin/definitely-not-a-page')
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
    })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.notFound.heading,
      }),
    ).toBeInTheDocument()
    expect(screen.getByText(demoEnUS.notFound.body)).toBeInTheDocument()
    expect(
      screen.getByRole('link', { name: demoEnUS.notFound.adminHome }),
    ).toHaveAttribute('href', ADMIN_LANDING_PATH)
    expect(
      screen.getByText(
        demoEnUS.notFound.path.replace(
          '{{path}}',
          '/admin/definitely-not-a-page',
        ),
      ),
    ).toBeInTheDocument()
  })

  it('shows the requested address verbatim, with no HTML entities', async () => {
    const path = '/admin/a&b'
    window.history.replaceState({}, '', path)
    const { container } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: ['tenant.read'] })),
    })

    expect(
      await screen.findByText(demoEnUS.notFound.path.replace('{{path}}', path)),
    ).toBeInTheDocument()
    expect(container.textContent).not.toContain('&#x2F;')
    expect(container.textContent).not.toContain('&amp;')
  })

  it('shows the query string with the requested path, without the fragment', async () => {
    window.history.replaceState({}, '', '/no-such-page/abc?x=1&y=2#frag')
    const { container } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })

    expect(
      await screen.findByText(
        demoEnUS.notFound.path.replace('{{path}}', '/no-such-page/abc?x=1&y=2'),
      ),
    ).toBeInTheDocument()
    expect(container.textContent).not.toContain('#frag')
    expect(container.textContent).not.toContain('&amp;')
  })

  it.each([AUTH_CALLBACK_PATH, ACCOUNT_CALLBACK_PATH])(
    'shows only the path when the callback route %s answers not found',
    async (callbackPath) => {
      window.history.replaceState(
        {},
        '',
        `${callbackPath}?code=secret-code&state=secret-state`,
      )
      const session = createTestSession(authenticatedSnapshot())
      session.readFlow = () => Promise.resolve(null)
      const { container } = renderDemoApp({ session })

      expect(
        await screen.findByText(
          demoEnUS.notFound.path.replace('{{path}}', callbackPath),
        ),
      ).toBeInTheDocument()
      expect(container.textContent).not.toContain('secret-code')
      expect(container.textContent).not.toContain('secret-state')
    },
  )
})

describe('the account page', () => {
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

  function ThemeRadiusProbe() {
    const theme = useTheme()
    return <span data-testid="theme-radius">{String(theme.shape.borderRadius)}</span>
  }

  function bootThemeOptions() {
    return { presets: themePresets, defaultPreset: initialThemePreset() }
  }

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('mounts the account surfaces in the tenant shell at /account', async () => {
    window.history.replaceState({}, '', '/account')
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.account.sections.profile,
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/account/profile')
  })

  it('starts an account pane breadcrumb at the display name, without linking it', async () => {
    window.history.replaceState({}, '', '/account/profile')
    const session = createTestSession(authenticatedSnapshot())
    renderDemoApp({ session })
    const displayName = session.getSnapshot().principal?.display_name ?? ''

    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.account.sections.profile,
    })
    const trail = within(
      await screen.findByRole('navigation', { name: 'Breadcrumb' }),
    )
    expect(trail.getByText(displayName)).toBeInTheDocument()
    expect(trail.queryByRole('link', { name: displayName })).toBeNull()
    expect(
      trail.getByText(demoEnUS.account.sections.profile),
    ).toBeInTheDocument()
  })

  it('falls back to the username when the account has no display name', async () => {
    window.history.replaceState({}, '', '/account/profile')
    const username = 'ada'
    const base = createBackend('data')
    bindRequestFn(<T,>(url: string): Promise<T> => {
      if (!url.includes('/api/v1/auth/me')) {
        return base<T>(url)
      }
      return base<T>(url).then(
        (body) =>
          ({
            ...(body as Record<string, unknown>),
            identifiers: [
              {
                id: 'username-1',
                kind: 'username',
                value: username,
                proven: false,
                contact: false,
                default_contact: false,
                sign_in: true,
                verified_at: '2026-01-01T00:00:00Z',
                verified_via: 'self',
              },
            ],
          }) as T,
      )
    })
    const snapshot = authenticatedSnapshot()
    renderDemoApp({
      session: createTestSession({
        ...snapshot,
        principal:
          snapshot.principal === null
            ? null
            : { ...snapshot.principal, display_name: '' },
      }),
    })

    await screen.findByRole('heading', {
      level: 1,
      name: demoEnUS.account.sections.profile,
    })
    const trail = within(
      await screen.findByRole('navigation', { name: 'Breadcrumb' }),
    )
    expect(trail.getByText(username)).toBeInTheDocument()
  })

  it('offers the appearance section ahead of the preferences section', async () => {
    window.history.replaceState({}, '', '/account?section=preferences')
    bindRequestFn(createBackend('data'))
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
      theme: bootThemeOptions(),
    })

    const theme = await screen.findByRole('combobox', {
      name: tAccount('appearance.theme.label'),
    })
    const language = await screen.findByRole('combobox', {
      name: tAccount('preferences.language.label'),
    })
    expect(
      theme.compareDocumentPosition(language) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('keeps the language dropdown on the preferences pane, not the header', async () => {
    window.history.replaceState({}, '', '/account?section=preferences')
    bindRequestFn(createBackend('data'))
    renderDemoApp({ session: createTestSession(authenticatedSnapshot()) })

    expect(
      await screen.findByRole('combobox', {
        name: tAccount('preferences.language.label'),
      }),
    ).toBeInTheDocument()
    await waitFor(() => {
      const [banner] = screen.getAllByRole('banner')
      const menus = within(banner as HTMLElement)
        .getAllByRole('button')
        .filter((button) => button.getAttribute('aria-haspopup') === 'menu')
      expect(menus).toHaveLength(1)
    })
    const [banner] = screen.getAllByRole('banner')
    expect(
      within(banner as HTMLElement).getByTestId('user-menu-trigger'),
    ).toBeInTheDocument()
  })

  it('applies a chosen preset at once, remembers it, and restores it on a remount', async () => {
    const entries = installStorageDouble()
    window.history.replaceState({}, '', '/account?section=preferences')
    const user = userEvent.setup()
    const first = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
      theme: bootThemeOptions(),
      wrap: (app) => (
        <>
          {app}
          <ThemeRadiusProbe />
        </>
      ),
    })

    const select = await screen.findByRole('combobox', {
      name: tAccount('appearance.theme.label'),
    })
    await user.click(select)
    await user.click(
      await screen.findByRole('option', { name: demoEnUS.themePreset.glass }),
    )

    expect(screen.getByTestId('theme-radius')).toHaveTextContent(
      String(glassThemePreset.tokens.shape?.borderRadius),
    )
    expect(entries.get(THEME_PRESET_STORAGE_KEY)).toBe('glass')

    first.unmount()
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
      theme: bootThemeOptions(),
      wrap: (app) => (
        <>
          {app}
          <ThemeRadiusProbe />
        </>
      ),
    })
    expect(await screen.findByTestId('theme-radius')).toHaveTextContent(
      String(glassThemePreset.tokens.shape?.borderRadius),
    )
    expect(
      screen.getByRole('combobox', {
        name: tAccount('appearance.theme.label'),
      }),
    ).toHaveTextContent(demoEnUS.themePreset.glass)
  })
})

describe('the sidebar shell layout', () => {
  it('names the account entry by its glyph and identity in the side column', async () => {
    bindRequestFn(<T,>(path: string): Promise<T> =>
      Promise.reject(new Error(`unexpected request: ${path}`)),
    )
    const snapshot = authenticatedSnapshot()
    renderDemoApp({
      session: createTestSession(snapshot),
      shellLayout: 'sidebar',
    })
    const trigger = await screen.findByTestId('account-entry-trigger')
    const displayName = (snapshot.principal?.display_name ?? '').trim()
    const label = trigger.getAttribute('aria-label') ?? ''
    expect(displayName).not.toBe('')
    expect(label.endsWith(displayName)).toBe(true)
    expect(label.length).toBeGreaterThan(displayName.length)
  })

  it('renders the brand and the account controls in the side column, with no banner landmark', async () => {
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
      shellLayout: 'sidebar',
    })

    const brand = await screen.findByText(demoEnUS.app.title)
    const paper = document.querySelector<HTMLElement>(`.${drawerClasses.paper}`)
    expect(paper).not.toBeNull()
    const nav = screen.getByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    const account = screen.getByTestId('account-entry-trigger')

    expect(brand.closest('header')).toBeNull()
    expect(paper).toContainElement(brand)
    expect(paper).toContainElement(account)
    expect(nav.contains(brand)).toBe(false)
    expect(nav.contains(account)).toBe(false)
    expect(
      brand.compareDocumentPosition(nav) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      nav.compareDocumentPosition(account) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('carries the same side column into the admin area', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
      shellLayout: 'sidebar',
    })

    const nav = await screen.findByRole('navigation', {
      name: tAdmin('shell.navLabel'),
    })
    const brand = screen.getByText(demoEnUS.app.title)
    expect(brand.closest('header')).toBeNull()
    const account = screen.getByTestId('account-entry-trigger')
    expect(nav.contains(brand)).toBe(false)
    expect(nav.contains(account)).toBe(false)
    expect(
      brand.compareDocumentPosition(nav) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      nav.compareDocumentPosition(account) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })
})

describe('an unread callback fragment', () => {
  const LOGIN_FAILED = 'authn_error=login-failed'
  const dismissLabel = demoEnUS.callbackNotice.dismiss

  it('presents a landing no surface consumed as a one-time notice', async () => {
    window.history.replaceState({}, '', `/#${LOGIN_FAILED}`)
    bindRequestFn(createBackend('data'))
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ features: readyFeatures() }),
      ),
    })

    expect(
      await screen.findByText(tAccount('errors.authn.login_failed')),
    ).toBeInTheDocument()
    expect(window.location.hash).toBe('')

    await userEvent.setup().click(
      screen.getByRole('button', { name: dismissLabel }),
    )
    await waitFor(() =>
      expect(
        screen.queryByText(tAccount('errors.authn.login_failed')),
      ).toBeNull(),
    )
  })

  it('leaves the notice to the sign-in surface when it consumes the fragment', async () => {
    window.history.replaceState({}, '', `/#${LOGIN_FAILED}`)
    bindRequestFn(createBackend('data'))
    renderDemoApp()

    expect(
      await screen.findByText(tAuth('errors.authn.login_failed')),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: dismissLabel }),
    ).toBeNull()
  })

  it('leaves the notice to the admin area when it consumes the fragment', async () => {
    window.history.replaceState({}, '', `/admin/tenants#${LOGIN_FAILED}`)
    bindRequestFn(createBackend('data'))
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
    })

    expect(
      await screen.findByText(tAdmin('errors.authn.login_failed')),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: dismissLabel }),
    ).toBeInTheDocument()
  })
})

describe('a failed admin access read', () => {
  function attachedSession(base: ReturnType<typeof createTestSession>) {
    return {
      ...base,
      setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
        const current = base.getSnapshot()
        base.set({
          ...current,
          permissionSets: { ...current.permissionSets, [domain]: perms },
        })
      },
    } satisfies AuthSession
  }

  it('keeps a failed permission read unknown and retries it before deciding', async () => {
    setCurrentTenant(null)
    setTenantNames(new Map())
    clearSelfTenants()
    window.history.replaceState({}, '', '/admin/settings')
    const backend = createBackend('data')
    let failing = true
    let permissionReads = 0
    bindRequestFn(<T,>(path: string, options?: RequestOptions): Promise<T> => {
      if (path === '/api/v1/authz/me/permissions') {
        permissionReads += 1
        return failing
          ? Promise.reject(Object.assign(new Error('unavailable'), { status: 500 }))
          : Promise.resolve({ platform: ['tenant.read'], tenant: [] } as T)
      }
      if (path === '/api/v1/auth/me') {
        return Promise.resolve({
          account_id: 'account-1',
          identifiers: [],
          verification: { state: 'verified', email: 'a@x.test', since: null },
        } as T)
      }
      return backend(path, options) as Promise<T>
    })
    const session = attachedSession(
      createTestSession(authenticatedSnapshot({ system: null })),
    )
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    expect(await screen.findByRole('alert')).toHaveTextContent(
      demoEnUS.admin.accessFailed,
    )
    expect(window.location.pathname).toBe('/admin/settings')
    expect(
      screen.queryByRole('heading', {
        level: 1,
        name: demoEnUS.home.heading,
      }),
    ).not.toBeInTheDocument()

    failing = false
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: demoEnUS.admin.accessRetry }))

    expect(
      await screen.findByRole('navigation', {
        name: tAdmin('shell.navLabel'),
      }),
    ).toBeInTheDocument()
    expect(permissionReads).toBeGreaterThanOrEqual(2)
  })

  it('answers a strength refusal of the permission read with the failure view, not the waiting one', async () => {
    setCurrentTenant(null)
    setTenantNames(new Map())
    clearSelfTenants()
    window.history.replaceState({}, '', '/admin/settings')
    const backend = createBackend('data')
    bindRequestFn(<T,>(path: string, options?: RequestOptions): Promise<T> => {
      if (path === '/api/v1/authz/me/permissions') {
        return Promise.reject(
          new ApiError({
            status: 401,
            code: 'authn.insufficient_user_authentication',
            attempts: 1,
          }),
        )
      }
      if (path === '/api/v1/auth/me') {
        return Promise.resolve({
          account_id: 'account-1',
          identifiers: [],
          verification: { state: 'verified', email: 'a@x.test', since: null },
        } as T)
      }
      return backend(path, options) as Promise<T>
    })
    const session = attachedSession(
      createTestSession(authenticatedSnapshot({ system: null })),
    )
    renderDemoApp({
      session,
      wrap: (app) => (
        <PlatformPermissions session={session}>{app}</PlatformPermissions>
      ),
    })

    expect(await screen.findByRole('alert')).toHaveTextContent(
      demoEnUS.admin.accessFailed,
    )
    expect(
      screen.queryByRole('progressbar', { name: demoEnUS.admin.accessPending }),
    ).toBeNull()
    expect(window.location.pathname).toBe('/admin/settings')
  })

  it('does not read a failed profile as a verified account, and the retry decides', async () => {
    setCurrentTenant(null)
    setTenantNames(new Map())
    clearSelfTenants()
    window.history.replaceState({}, '', '/admin/settings')
    const backend = createBackend('data')
    const pendingProfile = {
      identifiers: [],
      password_set: false,
      verification: { state: 'pending' },
    }
    let profileFailing = true
    bindRequestFn(<T,>(path: string, options?: RequestOptions): Promise<T> => {
      if (path === '/api/v1/auth/me') {
        return profileFailing
          ? Promise.reject(new Error('the profile is unavailable'))
          : Promise.resolve(pendingProfile as T)
      }
      return backend(path, options) as Promise<T>
    })
    renderDemoApp({
      session: createTestSession(authenticatedSnapshot({ system: null })),
    })

    expect(await screen.findByRole('alert')).toHaveTextContent(
      demoEnUS.admin.accessFailed,
    )
    expect(window.location.pathname).toBe('/admin/settings')

    profileFailing = false
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: demoEnUS.admin.accessRetry }))

    await waitFor(() =>
      expect(window.location.pathname).toBe('/account'),
    )
  })
})

describe('the display time zone', () => {
  beforeEach(() => {
    displayTimeZones.values.length = 0
  })

  function backendWithTimeZone(zone: string) {
    const backend = createBackend('data')
    return <T,>(path: string, options?: RequestOptions): Promise<T> => {
      if (path !== '/api/v1/auth/me') {
        return backend<T>(path, options)
      }
      return backend<T>(path, options).then(
        (body) =>
          ({
            ...(body as unknown as Record<string, unknown>),
            time_zone: zone,
          }) as T,
      )
    }
  }

  function lastDisplayTimeZone(): string | undefined {
    return displayTimeZones.values.at(-1)
  }

  it('carries the profile’s stored zone into the tenant and the admin shells', async () => {
    bindRequestFn(backendWithTimeZone('Asia/Tokyo'))

    const tenant = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })
    await waitFor(() => expect(lastDisplayTimeZone()).toBe('Asia/Tokyo'))
    tenant.unmount()

    displayTimeZones.values.length = 0
    window.history.replaceState({}, '', '/admin/tenants')
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ system: ['tenant.read'] }),
      ),
    })
    expect(
      await screen.findByRole('navigation', { name: tAdmin('shell.navLabel') }),
    ).toBeInTheDocument()
    await waitFor(() => expect(lastDisplayTimeZone()).toBe('Asia/Tokyo'))
  })

  it('re-renders when the stored zone changes, and leaves an unset zone to the browser', async () => {
    bindRequestFn(backendWithTimeZone('Asia/Tokyo'))
    const { queryClient } = renderDemoApp({
      session: createTestSession(authenticatedSnapshot()),
    })
    await waitFor(() => expect(lastDisplayTimeZone()).toBe('Asia/Tokyo'))

    act(() => {
      queryClient.setQueryData(getAuthnProfileGetQueryKey(), {
        ...profileWithVerification('none', ''),
        time_zone: 'Europe/Berlin',
      })
    })
    await waitFor(() => expect(lastDisplayTimeZone()).toBe('Europe/Berlin'))

    act(() => {
      queryClient.setQueryData(getAuthnProfileGetQueryKey(), {
        ...profileWithVerification('none', ''),
        time_zone: '',
      })
    })
    await waitFor(() => expect(lastDisplayTimeZone()).toBeUndefined())
  })

  it('reads no profile on an anonymous public page and leaves the zone to the browser', async () => {
    const requested: string[] = []
    bindRequestFn(<T,>(path: string): Promise<T> => {
      requested.push(path)
      return Promise.reject(new Error(`unexpected request: ${path}`))
    })
    window.history.replaceState({}, '', PASSWORD_RESET_PATH)
    renderDemoApp()

    expect(displayTimeZones.values.length).toBeGreaterThan(0)
    expect(displayTimeZones.values.every((value) => value === undefined)).toBe(
      true,
    )
    expect(requested).not.toContain('/api/v1/auth/me')
  })
})

describe('the anonymous not-found page', () => {
  it('shows a 404 with a sign-in link and the requested address for an undeclared path', async () => {
    window.history.replaceState({}, '', '/no-such-page/abc?x=1')
    renderDemoApp()

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.notFound.heading,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('link', { name: demoEnUS.notFound.signIn }),
    ).toHaveAttribute('href', '/')
    expect(
      screen.getByText(
        demoEnUS.notFound.path.replace('{{path}}', '/no-such-page/abc?x=1'),
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', { name: demoEnUS.signIn.heading }),
    ).not.toBeInTheDocument()
    expect(screen.getAllByRole('main')).toHaveLength(1)
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
  })

  it.each(['/notifications', '/account/profile'])(
    'keeps the sign-in card for the declared path %s',
    (path) => {
      window.history.replaceState({}, '', path)
      renderDemoApp()

      expect(
        screen.getByRole('heading', {
          level: 1,
          name: demoEnUS.signIn.heading,
        }),
      ).toBeInTheDocument()
      expect(
        screen.queryByRole('heading', { name: demoEnUS.notFound.heading }),
      ).not.toBeInTheDocument()
    },
  )

  it('keeps the sign-in card for an unknown path under /admin', () => {
    window.history.replaceState({}, '', '/admin/definitely-not-a-page')
    renderDemoApp()

    expect(
      screen.getByRole('heading', { level: 1, name: demoEnUS.signIn.heading }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', { name: demoEnUS.notFound.heading }),
    ).not.toBeInTheDocument()
  })

  it('leads from the sign-in link to the sign-in card at the home path', async () => {
    window.history.replaceState({}, '', '/no-such-page/abc')
    renderDemoApp()
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('link', { name: demoEnUS.notFound.signIn }),
    )

    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.signIn.heading,
      }),
    ).toBeInTheDocument()
    expect(window.location.pathname).toBe('/')
  })
})

const ORGANIZATION_PERMISSIONS = [
  'authn.membership.manage',
  'authn.idp.manage',
  'authz.tenant.role.read',
  'settings.tenant.read',
  'tenant.profile.read',
  'authn.tenant.client.manage',
] as const

const ORGANIZATION_DISPLAY_NAME = 'Acme Inc.'

interface SidebarBackendOptions {
  readonly tenants?: readonly {
    readonly name: string
    readonly kind: string
    readonly display_name?: string
  }[]
  readonly tenantPermissions?: readonly string[]
  readonly refusalCode?: string
  readonly platformPermissions?: readonly string[]
  readonly unread?: number
  readonly noTransferRequests?: boolean
}

function bindSidebarBackend(options: SidebarBackendOptions = {}): string[] {
  const base = createBackend('data')
  const requested: string[] = []
  const tenants = options.tenants ?? [
    {
      name: 'acme',
      kind: 'business',
      display_name: ORGANIZATION_DISPLAY_NAME,
    },
  ]
  bindRequestFn(
    <T,>(path: string, requestOptions?: RequestOptions): Promise<T> => {
      requested.push(path)
      if (path === '/api/v1/auth/me/tenants') {
        return Promise.resolve({ tenants } as T)
      }
      if (path === '/api/v1/notifications/messages/unread-count') {
        return Promise.resolve({ unread: options.unread ?? 0 } as T)
      }
      if (
        options.noTransferRequests === true &&
        path === '/api/v1/auth/me/owner-transfer-requests'
      ) {
        return Promise.resolve({ requests: [] } as T)
      }
      if (path === '/api/v1/authz/me/permissions') {
        if (options.refusalCode !== undefined) {
          return Promise.reject(
            new ApiError({
              status: 401,
              code: options.refusalCode,
              attempts: 1,
            }),
          )
        }
        return Promise.resolve({
          platform: options.platformPermissions ?? [],
          tenant: options.tenantPermissions ?? [],
        } as T)
      }
      return base(path, requestOptions) as Promise<T>
    },
  )
  return requested
}

function sessionTrackingPermissions(snapshot: AuthSnapshot): AuthSession {
  const base = createTestSession(snapshot)
  return {
    ...base,
    setPermissionSet: (domain: AuthDomain, perms: readonly string[] | null) => {
      const current = base.getSnapshot()
      base.set({
        ...current,
        permissionSets: { ...current.permissionSets, [domain]: perms },
      })
    },
  }
}

function renderTenantShell(
  snapshot: AuthSnapshot,
  options: { readonly language?: string } = {},
): ReturnType<typeof renderDemoApp> {
  const session = sessionTrackingPermissions(snapshot)
  return renderDemoApp({
    session,
    ...(options.language === undefined ? {} : { language: options.language }),
    wrap: (app) => (
      <PlatformPermissions session={session}>{app}</PlatformPermissions>
    ),
  })
}

async function settleReads(): Promise<void> {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0))
  })
}

function precedes(first: HTMLElement, second: HTMLElement): boolean {
  return (
    (first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING) !==
    0
  )
}

interface OrganizationOmissionCase {
  readonly label: string
  readonly tenant?: string
  readonly tenantNames?: ReadonlyMap<string, string>
  readonly tenants?: readonly {
    readonly name: string
    readonly kind: string
    readonly display_name?: string
  }[]
  readonly tenantPermissions?: readonly string[]
  readonly impersonating?: boolean
}

const ORGANIZATION_OMISSION_CASES: readonly OrganizationOmissionCase[] = [
  {
    label: 'an ordinary member',
    tenantPermissions: [],
  },
  {
    label: 'a personal organization',
    tenant: 'personal-1',
    tenantNames: new Map([['personal-1', 'My space']]),
    tenants: [
      { name: 'personal-1', kind: 'personal', display_name: 'My space' },
    ],
    tenantPermissions: ORGANIZATION_PERMISSIONS,
  },
  {
    label: 'the system organization',
    tenant: 'system',
    tenantNames: new Map([['system', 'system']]),
    tenants: [],
  },
  {
    label: 'an impersonating session',
    tenantPermissions: ORGANIZATION_PERMISSIONS,
    impersonating: true,
  },
]

describe('the notifications page transfer requests section', () => {
  const sectionTitle = tAccount('transferRequests.sectionTitle')

  it('shows the pending requests between the page title and the inbox card', async () => {
    const requested = bindSidebarBackend()
    window.history.replaceState({}, '', '/notifications')
    renderTenantShell(authenticatedSnapshot())

    const region = await screen.findByRole('region', { name: sectionTitle })
    const title = screen.getByRole('heading', {
      level: 1,
      name: tNotification('inbox.title'),
    })
    const inbox = await screen.findByRole('list', {
      name: tNotification('inbox.title'),
    })
    expect(precedes(title, region)).toBe(true)
    expect(precedes(region, inbox)).toBe(true)
    expect(
      within(region).getByRole('link', {
        name: tAccount('transferRequests.open'),
      }),
    ).toHaveAttribute('href', transferRequestPath('transfer-1'))
    expect(requested).toContain('/api/v1/auth/me/owner-transfer-requests')
  })

  it('renders no section and no empty state when nothing is pending', async () => {
    bindSidebarBackend({ noTransferRequests: true })
    window.history.replaceState({}, '', '/notifications')
    renderTenantShell(authenticatedSnapshot())

    await screen.findByRole('list', { name: tNotification('inbox.title') })
    await settleReads()
    expect(screen.queryByRole('region', { name: sectionTitle })).toBeNull()
    expect(
      screen.queryByText(tAccount('transferRequests.emptyTitle')),
    ).toBeNull()
  })

  it('opens a request detail whose breadcrumb leads back to the notifications page', async () => {
    bindSidebarBackend()
    window.history.replaceState({}, '', transferRequestPath('transfer-1'))
    renderTenantShell(authenticatedSnapshot())

    const nav = await screen.findByRole('navigation', {
      name: tUiKit('pageHeader.breadcrumbNav'),
    })
    expect(
      within(nav).getByRole('link', { name: tNotification('inbox.title') }),
    ).toHaveAttribute('href', '/notifications')
    expect(
      within(nav).queryByRole('link', {
        name: tAccount('transferRequests.title'),
      }),
    ).toBeNull()
  })

  it('no longer serves the transfer request list as a page', async () => {
    bindSidebarBackend()
    window.history.replaceState({}, '', '/transfer-requests')
    renderTenantShell(authenticatedSnapshot())

    expect(
      await screen.findByRole('heading', { name: demoEnUS.notFound.heading }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        name: tAccount('transferRequests.title'),
      }),
    ).toBeNull()
  })
})

async function menuItemNames(menu: HTMLElement): Promise<string[]> {
  return within(menu)
    .getAllByRole('menuitem')
    .map((item) => item.getAttribute('aria-label') ?? item.textContent ?? '')
}

describe('the account menu destinations and the area sidebars', () => {
  it('lists the business routes in the sidebar and the destinations in the account menu in order', async () => {
    bindSidebarBackend({
      tenantPermissions: ORGANIZATION_PERMISSIONS,
      platformPermissions: ['tenant.read'],
      unread: 2,
    })
    const user = userEvent.setup()
    renderTenantShell(authenticatedSnapshot())

    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    expect(
      within(nav).getAllByRole('link').map((link) => link.textContent),
    ).toEqual([demoEnUS.nav.home])

    await screen.findByTestId('user-menu-trigger')
    await waitFor(async () => {
      const menu = await openHeaderAccountMenu(user)
      expect(
        within(menu).getByRole('menuitem', { name: demoEnUS.nav.admin }),
      ).toBeInTheDocument()
    })
    const menu = screen.getByRole('menu')
    expect(await menuItemNames(menu)).toEqual([
      demoEnUS.userMenu.messagesWithCount.replace('{{n}}', '2'),
      demoEnUS.nav.account,
      demoEnUS.nav.organizationAdmin,
      demoEnUS.nav.admin,
      demoEnUS.userMenu.signOut,
    ])
    const organizationRow = within(menu).getByRole('group', {
      name: ORGANIZATION_DISPLAY_NAME,
    })
    const ordered: readonly HTMLElement[] = [
      organizationRow,
      ...within(menu).getAllByRole('menuitem'),
    ]
    for (let index = 1; index < ordered.length; index += 1) {
      expect(
        precedes(ordered[index - 1] as HTMLElement, ordered[index] as HTMLElement),
      ).toBe(true)
    }
  })

  it('names the messages row without a count when nothing is unread', async () => {
    bindSidebarBackend({ unread: 0 })
    const user = userEvent.setup()
    renderTenantShell(authenticatedSnapshot())

    const menu = await openHeaderAccountMenu(user)
    const messages = within(menu).getByRole('menuitem', {
      name: demoEnUS.userMenu.messages,
    })
    expect(messages.textContent?.trim()).toBe(demoEnUS.userMenu.messages)
    expect(within(messages).queryByText('0')).toBeNull()
  })

  it('uses the Chinese visible label as the prefix of the unread count name', async () => {
    bindSidebarBackend({ unread: 2 })
    const user = userEvent.setup()
    renderTenantShell(authenticatedSnapshot(), { language: 'zh-CN' })

    const menu = await openHeaderAccountMenu(user)
    const messagesName = demoZhCN.userMenu.messagesWithCount.replace(
      '{{n}}',
      '2',
    )
    expect(messagesName.startsWith(demoZhCN.userMenu.messages)).toBe(true)
    const messages = await within(menu).findByRole('menuitem', {
      name: messagesName,
    })
    expect(messages).toHaveAccessibleName(messagesName)
  })

  it('shows the unread count on both account triggers', async () => {
    bindSidebarBackend({ unread: 2 })
    renderTenantShell(authenticatedSnapshot())

    for (const testId of ['user-menu-trigger', 'account-entry-trigger']) {
      const trigger = await screen.findByTestId(testId)
      await waitFor(() =>
        expect(within(trigger.parentElement as HTMLElement).getByText('2')).toBeInTheDocument(),
      )
    }
  })

  it('has no transfer requests entry in the navigation column or the account menu', async () => {
    bindSidebarBackend()
    const user = userEvent.setup()
    window.history.replaceState({}, '', transferRequestPath('transfer-1'))
    renderTenantShell(authenticatedSnapshot())

    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    await within(nav).findByRole('link', { name: demoEnUS.nav.home })
    expect(
      within(nav).getAllByRole('link').map((link) => link.textContent),
    ).toEqual([demoEnUS.nav.home])
    const menu = await openHeaderAccountMenu(user)
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .some((item) => /transfer requests/i.test(item.textContent ?? '')),
    ).toBe(false)
  })

  it('points the menu entry, the first organization page and the home card at the same path', async () => {
    bindSidebarBackend({ tenantPermissions: ORGANIZATION_PERMISSIONS })
    const user = userEvent.setup()
    renderTenantShell(authenticatedSnapshot())

    const card = await screen.findByRole('heading', {
      level: 2,
      name: demoEnUS.home.cards.organizationAdmin.title,
    })
    const menu = await openHeaderAccountMenu(user)
    const entry = await within(menu).findByRole('menuitem', {
      name: demoEnUS.nav.organizationAdmin,
    })
    expect(entry).toHaveAttribute('href', '/organization/admin/profile')
    expect(entry.getAttribute('href')).toBe(
      card.closest('a')?.getAttribute('href'),
    )

    await user.click(entry)
    await waitFor(() =>
      expect(window.location.pathname).toBe('/organization/admin/profile'),
    )
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  })

  it('opens the organization admin area with a sidebar of the way back and every openable page, flat', async () => {
    window.history.replaceState({}, '', '/organization/admin/invitations')
    bindSidebarBackend({ tenantPermissions: ORGANIZATION_PERMISSIONS })
    renderTenantShell(authenticatedSnapshot())

    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    await within(nav).findByRole('link', {
      name: tAdmin('organization.nav.profile'),
    })
    expect(
      within(nav).getAllByRole('link').map((link) => link.textContent),
    ).toEqual([
      demoEnUS.admin.backToApp,
      tAdmin('organization.nav.profile'),
      tAdmin('organization.nav.invitations'),
      tAdmin('organization.nav.sso'),
      tAdmin('organization.nav.roles'),
      tAdmin('organization.nav.settings'),
      tAdmin('organization.nav.serviceAccounts'),
    ])
    expect(within(nav).queryByRole('button')).toBeNull()
    expect(
      within(nav).getByRole('link', { name: tAdmin('organization.nav.invitations') }),
    ).toHaveAttribute('aria-current', 'page')
    expect(
      within(nav).getByRole('link', { name: tAdmin('organization.nav.profile') }),
    ).not.toHaveAttribute('aria-current')
    expect(
      within(nav).getByRole('link', { name: demoEnUS.admin.backToApp }),
    ).toHaveAttribute('href', '/')
  })

  it('lists only the organization pages the caller may open', async () => {
    window.history.replaceState({}, '', '/organization/admin/service-accounts')
    bindSidebarBackend({
      tenantPermissions: ['authn.tenant.client.manage'],
    })
    renderTenantShell(authenticatedSnapshot())

    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    const entry = await within(nav).findByRole('link', {
      name: tAdmin('organization.nav.serviceAccounts'),
    })
    expect(
      within(nav).getAllByRole('link').map((link) => link.textContent),
    ).toEqual([
      demoEnUS.admin.backToApp,
      tAdmin('organization.nav.serviceAccounts'),
    ])
    expect(entry).toHaveAttribute('href', '/organization/admin/service-accounts')
  })

  it('names the organization admin pages in Chinese and keeps the way back first', async () => {
    window.history.replaceState({}, '', '/organization/admin/profile')
    bindSidebarBackend({
      tenants: [
        { name: 'acme', kind: 'business', display_name: 'Acme 示例' },
      ],
      tenantPermissions: ORGANIZATION_PERMISSIONS,
    })
    renderTenantShell(authenticatedSnapshot(), { language: 'zh-CN' })

    const nav = await screen.findByRole('navigation', {
      name: tLayoutZh('appShell.navLabel'),
    })
    await within(nav).findByRole('link', {
      name: tAdminZh('organization.nav.profile'),
    })
    expect(
      within(nav).getAllByRole('link').map((link) => link.textContent),
    ).toEqual([
      demoZhCN.admin.backToApp,
      tAdminZh('organization.nav.profile'),
      tAdminZh('organization.nav.invitations'),
      tAdminZh('organization.nav.sso'),
      tAdminZh('organization.nav.roles'),
      tAdminZh('organization.nav.settings'),
      tAdminZh('organization.nav.serviceAccounts'),
    ])
  })

  it.each([
    ['two-step verification', 'authn.insufficient_user_authentication'],
    ['enterprise single sign-on', 'authn.sso_required'],
  ] as const)(
    'keeps a single organization admin entry under the %s refusal',
    async (_reason, refusalCode) => {
      window.history.replaceState({}, '', '/organization/admin/invitations')
      const requested = bindSidebarBackend({
        tenantPermissions: ORGANIZATION_PERMISSIONS,
        refusalCode,
      })
      renderTenantShell(authenticatedSnapshot())

      const nav = await screen.findByRole('navigation', {
        name: tLayout('appShell.navLabel'),
      })
      await waitFor(() =>
        expect(requested).toContain('/api/v1/authz/me/permissions'),
      )
      await settleReads()
      const entries = within(nav).getAllByRole('link')
      expect(entries.map((link) => link.textContent)).toEqual([
        demoEnUS.admin.backToApp,
        demoEnUS.nav.organizationAdmin,
      ])
      const entry = entries[1] as HTMLElement
      expect(entry).toHaveAttribute('href', ORGANIZATION_ADMIN_PREFIX)
      expect(entry).toHaveAttribute('aria-current', 'page')
    },
  )

  it('navigates to the organization admin root in-app from the refused entry', async () => {
    window.history.replaceState({}, '', '/organization/admin/invitations')
    const user = userEvent.setup()
    const requested = bindSidebarBackend({
      tenantPermissions: ORGANIZATION_PERMISSIONS,
      refusalCode: 'authn.insufficient_user_authentication',
    })
    renderTenantShell(authenticatedSnapshot())

    const nav = await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    await waitFor(() =>
      expect(requested).toContain('/api/v1/authz/me/permissions'),
    )
    await settleReads()
    const entry = within(nav).getByRole('link', {
      name: demoEnUS.nav.organizationAdmin,
    })

    let appPreventedDefault: boolean | null = null
    const recordAndCancel = (event: MouseEvent): void => {
      appPreventedDefault = event.defaultPrevented
      event.preventDefault()
    }
    document.addEventListener('click', recordAndCancel)
    try {
      await user.click(entry)
    } finally {
      document.removeEventListener('click', recordAndCancel)
    }

    expect(appPreventedDefault).toBe(true)
    await waitFor(() =>
      expect(window.location.pathname).toBe(ORGANIZATION_ADMIN_PREFIX),
    )
    expect(
      await screen.findByRole('heading', {
        level: 1,
        name: demoEnUS.organization.refused.mfa.title.replace(
          '{{organization}}',
          ORGANIZATION_DISPLAY_NAME,
        ),
      }),
    ).toBeInTheDocument()
    expect(
      within(nav).getByRole('link', { name: demoEnUS.nav.organizationAdmin }),
    ).toHaveAttribute('aria-current', 'page')
  })

  it.each(ORGANIZATION_OMISSION_CASES)(
    'omits the organization admin menu entry for $label',
    async (options) => {
      if (options.tenant !== undefined) {
        setCurrentTenant(options.tenant)
        setTenantNames(
          options.tenantNames ?? new Map([[options.tenant, options.tenant]]),
        )
      }
      const requested = bindSidebarBackend({
        ...(options.tenants === undefined
          ? {}
          : { tenants: options.tenants }),
        ...(options.tenantPermissions === undefined
          ? {}
          : { tenantPermissions: options.tenantPermissions }),
      })
      const user = userEvent.setup()
      renderTenantShell({
        ...authenticatedSnapshot(),
        ...(options.impersonating === true ? { impersonating: true } : {}),
      })

      await screen.findByRole('navigation', {
        name: tLayout('appShell.navLabel'),
      })
      await waitFor(() =>
        expect(requested).toContain('/api/v1/authz/me/permissions'),
      )
      await settleReads()
      const menu = await openHeaderAccountMenu(user)
      expect(
        within(menu).queryByRole('menuitem', {
          name: demoEnUS.nav.organizationAdmin,
        }),
      ).toBeNull()
      expect(
        screen.queryByRole('link', { name: demoEnUS.nav.organizationAdmin }),
      ).toBeNull()
    },
  )

  it('omits the messages row when notification.inbox is absent', async () => {
    const requested = bindSidebarBackend()
    const user = userEvent.setup()
    renderDemoApp({
      session: createTestSession(
        authenticatedSnapshot({ features: readyFeatures('tenant.admin') }),
      ),
    })

    await screen.findByRole('navigation', {
      name: tLayout('appShell.navLabel'),
    })
    const menu = await openHeaderAccountMenu(user)
    expect(
      within(menu).queryByRole('menuitem', { name: /^Messages/ }),
    ).toBeNull()
    await waitFor(() => expect(requested).toContain('/api/v1/auth/me'))
    await settleReads()
    expect(requested).not.toContain(
      '/api/v1/notifications/messages/unread-count',
    )
  })
})

describe('the organization row of the account menu in the app', () => {
  const GLOBEX = {
    name: 'globex',
    kind: 'business',
    display_name: 'Globex Corp.',
  }
  const ACME = {
    name: 'acme',
    kind: 'business',
    display_name: ORGANIZATION_DISPLAY_NAME,
  }

  it('opens the submenu with ArrowRight, closes it with ArrowLeft and with Escape', async () => {
    bindSidebarBackend({ tenants: [ACME, GLOBEX] })
    const user = userEvent.setup()
    renderTenantShell(authenticatedSnapshot())

    const menu = await openHeaderAccountMenu(user)
    const row = await within(menu).findByRole('menuitem', {
      name: ORGANIZATION_DISPLAY_NAME,
    })
    expect(row).toHaveAttribute('aria-expanded', 'false')

    row.focus()
    await user.keyboard('{ArrowRight}')
    const submenu = await screen.findByRole('menu', {
      name: demoEnUS.userMenu.organizations,
    })
    expect(
      within(submenu).getByRole('menuitem', { name: 'Globex Corp.' }),
    ).toBeInTheDocument()
    expect(row).toHaveAttribute('aria-expanded', 'true')

    await user.keyboard('{ArrowLeft}')
    await waitFor(() =>
      expect(
        screen.queryByRole('menu', { name: demoEnUS.userMenu.organizations }),
      ).toBeNull(),
    )
    expect(screen.getByRole('menu')).toBeInTheDocument()

    await user.keyboard('{ArrowRight}')
    await screen.findByRole('menu', { name: demoEnUS.userMenu.organizations })
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(
        screen.queryByRole('menu', { name: demoEnUS.userMenu.organizations }),
      ).toBeNull(),
    )
  })

  it('closes both menus once an organization is picked, and makes it current', async () => {
    bindSidebarBackend({ tenants: [ACME, GLOBEX] })
    const user = userEvent.setup()
    renderTenantShell(authenticatedSnapshot())

    const submenu = await openOrganizationSubmenu(
      user,
      ORGANIZATION_DISPLAY_NAME,
    )
    await user.click(
      within(submenu).getByRole('menuitem', { name: 'Globex Corp.' }),
    )

    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
    expect(getCurrentTenant()).toBe('globex')
  })

  it('renders no organization row while the tenant list read has not settled', async () => {
    const base = createBackend('data')
    bindRequestFn(
      <T,>(path: string, requestOptions?: RequestOptions): Promise<T> =>
        path === '/api/v1/auth/me/tenants'
          ? new Promise<T>(() => undefined)
          : (base(path, requestOptions) as Promise<T>),
    )
    setCurrentTenant(null)
    const user = userEvent.setup()
    renderTenantShell(authenticatedSnapshot())

    const menu = await openHeaderAccountMenu(user)

    expect(
      within(menu).getByRole('menuitem', { name: demoEnUS.nav.account }),
    ).toBeInTheDocument()
    expect(within(menu).queryByRole('group')).toBeNull()
    expect(menu.querySelector('[aria-haspopup="menu"]')).toBeNull()
  })

  it('states the granted organization as a row that cannot be clicked while impersonating', async () => {
    bindSidebarBackend({ tenants: [ACME, GLOBEX] })
    const user = userEvent.setup()
    renderTenantShell({ ...authenticatedSnapshot(), impersonating: true })

    const menu = await openHeaderAccountMenu(user)
    const row = await within(menu).findByRole('group', { name: 'acme' })
    expect(row).toBeInTheDocument()
    expect(
      within(menu).queryByRole('menuitem', { name: 'acme' }),
    ).toBeNull()
    await user.click(row)
    expect(
      screen.queryByRole('menu', { name: demoEnUS.userMenu.organizations }),
    ).toBeNull()
    expect(
      within(menu).queryByRole('menuitem', {
        name: demoEnUS.organization.create,
      }),
    ).toBeNull()
  })
})
