import { QueryClientProvider } from '@tanstack/react-query'
import { toolbarClasses } from '@mui/material/Toolbar'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import { getAuthnProfileGetQueryKey } from '@speed/api-sdk'
import { attachSession } from '@speed/auth-core'
import type { AuthSnapshot } from '@speed/auth-core'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { createI18n, I18nextProvider, registerNamespace } from '@speed/i18n'
import {
  ADMIN_UI_NAMESPACE,
  InvitationsPage,
  adminUiResources,
} from '@speed/admin-ui'
import { LAYOUT_KIT_NAMESPACE, layoutKitResources } from '@speed/layout-kit'
import {
  createQueryClient,
  createSpeedI18n,
} from '@speed/product-shell/bootstrap'
import type { SpeedAppServices } from '@speed/product-shell/bootstrap'
import { RouteProvider, RouteView } from '@speed/route-kit'
import { AppThemeProvider, UI_KIT_NAMESPACE, uiKitResources } from '@speed/ui-kit'
import { AppServicesProvider } from '../app-services.js'
import { ADMIN_LANDING_PATH } from '../admin-routes.js'
import { NotFoundPage } from '../pages/not-found-page.js'
import type { AuthzTenantAdminRoleView } from '../app-api/index.js'
import demoEnUS from '../locales/en-US.json' with { type: 'json' }
import { invitationPath } from '../paths.js'
import { DEMO_NAMESPACE, demoResources } from '../resources.js'
import { adminShellRoutes } from '../routes.js'
import { hasCoarsePointerTouchTarget } from '../test-utils/emitted-css.js'
import { createHarnessClient } from '../test-utils/render.js'
import { profileWithVerification } from '../test-utils/profile.js'
import {
  authenticatedSnapshot,
  createTestSession,
  readyFeatures,
} from '../test-utils/session.js'
import { AdminArea } from './admin-area.js'

afterEach(() => {
  window.history.replaceState({}, '', '/')
})

let warnCalls: readonly unknown[][] = []
beforeEach(() => {
  warnCalls = []
  const warn = console.warn.bind(console)
  vi.spyOn(console, 'warn').mockImplementation((...args: unknown[]) => {
    warnCalls = [...warnCalls, args]
    warn(...args)
  })
})
afterEach(() => {
  const missing = warnCalls.filter(([message]) =>
    String(message).includes('[speed-i18n] missing translation key'),
  )
  vi.restoreAllMocks()
  expect(
    missing.map(([message]) => String(message)),
    'the case rendered a missing translation key',
  ).toEqual([])
})

const textI18n = createSpeedI18n({
  supportedLanguages: ['zh-CN', 'en-US'],
  defaultLanguage: 'en-US',
  storage: null,
  urlParameterName: null,
  navigatorLanguages: [],
  namespaces: [
    { namespace: ADMIN_UI_NAMESPACE, resources: adminUiResources },
  ],
})
const tAdmin = textI18n.getFixedT('en-US', ADMIN_UI_NAMESPACE)

const tenantRoleRow: AuthzTenantAdminRoleView = {
  builtin: false,
  can_manage: true,
  created_at: '2026-10-15T12:00:00Z',
  description: 'Administrator',
  member_count: null,
  permission_count: 0,
  role: 'admin',
  tenant: 'acme',
}

function renderAdminArea(
  children: ReactNode = <p>admin page</p>,
  frame: {
    readonly shellLayout?: 'topbar' | 'sidebar'
    readonly sidebarCollapsed?: boolean
    readonly snapshot?: AuthSnapshot
    readonly hasFeature?: (name: string) => boolean
  } = {},
) {
  const i18n = createI18n({
    supportedLanguages: ['zh-CN', 'en-US'],
    defaultLanguage: 'en-US',
    storage: null,
    urlParameterName: null,
    navigatorLanguages: [],
  })
  registerNamespace(i18n, UI_KIT_NAMESPACE, uiKitResources)
  registerNamespace(i18n, LAYOUT_KIT_NAMESPACE, layoutKitResources)
  registerNamespace(i18n, ADMIN_UI_NAMESPACE, adminUiResources)
  registerNamespace(i18n, DEMO_NAMESPACE, demoResources)

  const services: SpeedAppServices = {
    session: createTestSession(frame.snapshot),
    api: createHarnessClient(),
    queryClient: createQueryClient(),
  }
  attachSession(services.session)

  const result = render(
    <I18nextProvider i18n={i18n}>
      <AppThemeProvider i18n={i18n}>
        <AppServicesProvider services={services}>
          <QueryClientProvider client={services.queryClient}>
            <RouteProvider
              table={adminShellRoutes}
              fallback={(context) => <NotFoundPage path={context.path} />}
              presence={{ state: 'ready', has: () => true }}
              pending={() => null}
              failed={() => null}
            >
              <AdminArea
                routes={adminShellRoutes}
                hasFeature={frame.hasFeature ?? (() => true)}
                shellLayout={frame.shellLayout}
                sidebarCollapsed={frame.sidebarCollapsed}
                onSidebarCollapsedChange={() => undefined}
              >
                {children}
              </AdminArea>
            </RouteProvider>
          </QueryClientProvider>
        </AppServicesProvider>
      </AppThemeProvider>
    </I18nextProvider>,
  )
  return { ...result, queryClient: services.queryClient }
}

const VERIFICATION_REGION = new RegExp(demoEnUS.verificationBanner.region)

function bindProfile(state: string, email: string): void {
  const profile = profileWithVerification(state, email)
  const requestFn = (<T,>(path: string): Promise<T> =>
    path === '/api/v1/auth/me'
      ? Promise.resolve(profile as T)
      : Promise.reject(new Error(`unanswered ${path}`))) as RequestFn
  bindRequestFn(requestFn)
}

function operator(): AuthSnapshot {
  return authenticatedSnapshot({
    system: ['platform:read'],
    features: readyFeatures('authn.identifiers.email'),
  })
}

describe('AdminArea', () => {
  it('renders the admin frame with its title and the routed page', () => {
    renderAdminArea()
    expect(screen.getByText(demoEnUS.app.title)).toBeInTheDocument()
    expect(screen.getByText('admin page')).toBeInTheDocument()
  })

  it('keeps the exit reachable and named in the collapsed rail', async () => {
    const user = userEvent.setup()
    renderAdminArea(undefined, {
      shellLayout: 'sidebar',
      sidebarCollapsed: true,
    })
    const exit = await screen.findByRole('link', {
      name: demoEnUS.admin.backToApp,
    })
    expect(exit.tagName).toBe('A')
    expect(exit.getAttribute('href')).not.toBeNull()
    expect(screen.getByRole('navigation')).toContainElement(exit)

    await user.click(screen.getByTestId('account-entry-trigger'))
    await screen.findByRole('menu')
    expect(
      screen.queryByRole('menuitem', { name: demoEnUS.admin.backToApp }),
    ).toBeNull()
  })

  it('hands the admin header its account menu as the actions slot’s own control', () => {
    renderAdminArea()
    const trigger = screen.getByTestId('user-menu-trigger')
    const toolbar = screen
      .getByRole('banner')
      .querySelector(`.${toolbarClasses.root}`)
    expect(toolbar).not.toBeNull()
    expect(trigger.parentElement?.parentElement?.parentElement).toBe(toolbar)
    expect(
      within(screen.getByRole('banner')).queryByRole('link', {
        name: demoEnUS.admin.backToApp,
      }),
    ).toBeNull()
  })

  it('renders the account entry in the navigation column and the header avatar menu', async () => {
    renderAdminArea()

    const trigger = await screen.findByTestId('account-entry-trigger')
    const nav = screen.getByRole('navigation')
    expect(nav.contains(trigger)).toBe(false)
    expect(
      nav.compareDocumentPosition(trigger) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(screen.getByTestId('user-menu-trigger')).toBeInTheDocument()
  })

  it('groups the platform navigation by the admin group table', () => {
    renderAdminArea()
    const nav = screen.getByRole('navigation')
    expect(
      within(nav)
        .getAllByRole('button')
        .map((button) => button.textContent),
    ).toEqual([
      tAdmin('nav.groups.identity'),
      tAdmin('nav.groups.platform'),
    ])
    for (const loneGroup of [
      tAdmin('nav.groups.overview'),
      tAdmin('nav.groups.tenants'),
      tAdmin('nav.groups.audit'),
    ]) {
      expect(
        within(nav).queryByRole('button', { name: loneGroup }),
      ).toBeNull()
    }
    expect(
      within(nav)
        .getAllByRole('link')
        .map((link) => link.textContent),
    ).toEqual([
      demoEnUS.admin.backToApp,
      tAdmin('dashboard.title'),
      tAdmin('accounts.title'),
      tAdmin('serviceAccounts.title'),
      tAdmin('sessions.title'),
      tAdmin('impersonations.title'),
      tAdmin('permissions.title'),
      tAdmin('invitations.title'),
      tAdmin('sso.title'),
      tAdmin('tenants.title'),
      tAdmin('settings.title'),
      tAdmin('sms.title'),
      tAdmin('audit.title'),
    ])
  })

  it('marks the current admin page in the navigation', () => {
    window.history.replaceState({}, '', '/admin/settings')
    renderAdminArea()
    const nav = screen.getByRole('navigation')

    expect(
      within(nav).getByRole('link', { name: tAdmin('settings.title') }),
    ).toHaveAttribute('aria-current', 'page')
    expect(
      within(nav).getByRole('link', { name: tAdmin('tenants.title') }),
    ).not.toHaveAttribute('aria-current')
  })

  it('selects the overview and a detail page under their navigation entries', () => {
    window.history.replaceState({}, '', '/admin')
    renderAdminArea()
    expect(
      within(screen.getByRole('navigation')).getByRole('link', {
        name: tAdmin('dashboard.title'),
      }),
    ).toHaveAttribute('aria-current', 'page')
    cleanup()

    window.history.replaceState({}, '', '/admin/tenants/acme')
    renderAdminArea()
    const nav = screen.getByRole('navigation')
    expect(
      within(nav).getByRole('link', { name: tAdmin('tenants.title') }),
    ).toHaveAttribute('aria-current', 'page')
    expect(
      within(nav).getByRole('link', { name: tAdmin('dashboard.title') }),
    ).not.toHaveAttribute('aria-current')
  })

  it('selects no navigation entry on an address no declaration matches', () => {
    window.history.replaceState({}, '', '/admin/definitely-not-a-page')
    renderAdminArea(<RouteView />)
    const nav = screen.getByRole('navigation')

    expect(
      within(nav)
        .getAllByRole('link')
        .filter((link) => link.hasAttribute('aria-current')),
    ).toEqual([])
    expect(
      within(nav).getByRole('link', { name: tAdmin('dashboard.title') }),
    ).not.toHaveAttribute('aria-current')
  })

  it('offers the admin overview as the way back from a not-found page inside the frame', () => {
    window.history.replaceState({}, '', '/admin/definitely-not-a-page')
    renderAdminArea(<RouteView />)

    const back = screen.getByRole('link', {
      name: demoEnUS.notFound.adminHome,
    })
    expect(back).toHaveAttribute('href', ADMIN_LANDING_PATH)
    expect(
      screen.queryByRole('link', { name: demoEnUS.notFound.home }),
    ).toBeNull()
  })

  it('routes an admin navigation entry in place instead of reloading', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderAdminArea()

    const nav = screen.getByRole('navigation')
    await user.click(
      within(nav).getByRole('link', { name: tAdmin('settings.title') }),
    )
    expect(window.location.pathname).toBe('/admin/settings')
  })

  it('starts the sidebar with the way back to the app and keeps it out of the account menu', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderAdminArea()

    const nav = screen.getByRole('navigation')
    const links = within(nav).getAllByRole('link')
    expect(links[0]).toHaveTextContent(demoEnUS.admin.backToApp)
    expect(links[0]).not.toHaveAttribute('aria-current')

    await user.click(screen.getByTestId('user-menu-trigger'))
    const menu = await screen.findByRole('menu')
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([
      demoEnUS.userMenu.messages,
      demoEnUS.nav.account,
      demoEnUS.userMenu.signOut,
    ])
    expect(
      within(menu).queryByRole('menuitem', { name: demoEnUS.admin.backToApp }),
    ).toBeNull()
  })

  it('leaves the messages row out of the account menu without the inbox feature', async () => {
    const user = userEvent.setup()
    renderAdminArea(undefined, {
      hasFeature: (name) => name !== 'notification.inbox',
    })

    await user.click(screen.getByTestId('user-menu-trigger'))
    const menu = await screen.findByRole('menu')
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual([demoEnUS.nav.account, demoEnUS.userMenu.signOut])
    expect(within(menu).getAllByRole('separator')).toHaveLength(1)
  })

  it('offers an exit back to the tenant area that routes in place', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    const user = userEvent.setup()
    renderAdminArea()

    await user.click(
      within(screen.getByRole('navigation')).getByRole('link', {
        name: demoEnUS.admin.backToApp,
      }),
    )
    expect(window.location.pathname).toBe('/')
  })

  it('raises the exit link to the 44px touch floor under a coarse pointer', async () => {
    window.history.replaceState({}, '', '/admin/tenants')
    renderAdminArea()

    const exit = within(screen.getByRole('navigation')).getByRole('link', {
      name: demoEnUS.admin.backToApp,
    })
    expect(hasCoarsePointerTouchTarget(exit)).toBe(true)
  })

  it("turns an issued invitation's token into this app's landing link", async () => {
    const requestFn: RequestFn = <T,>(path: string, options?: RequestOptions) => {
      const method = options?.method ?? 'GET'
      if (path === '/api/v1/system/tenants' && method === 'GET') {
        return Promise.resolve({
          tenants: [{ name: 'acme', display_name: 'Acme', kind: 'business', status: 'active' }],
        } as T)
      }
      if (
        path === '/api/v1/tenants/acme/invitations' &&
        method === 'POST'
      ) {
        return Promise.resolve({
          invitation: {
            id: 'inv-1',
            tenant: 'acme',
            email: 'new@example.com',
            status: 'pending',
            state: 'pending',
            invited_by: 'staff-1',
            expires_at: '2026-10-20T00:00:00Z',
            accepted_at: null,
            revoked_at: null,
            last_sent_at: '2026-10-15T12:00:00Z',
            send_count: 1,
            created_at: '2026-10-15T12:00:00Z',
          },
          token: 'spd_inv_x',
          email_delivery: 'not_configured',
        } as T)
      }
      if (
        path === '/api/v1/tenants/acme/invitations' &&
        method === 'GET'
      ) {
        return Promise.resolve({ invitations: [], next_cursor: '' } as T)
      }
      if (path === '/api/v1/tenants/acme/roles' && method === 'GET') {
        return Promise.resolve({ roles: [tenantRoleRow] } as T)
      }
      if (path === '/api/v1/tenants/acme/members' && method === 'GET') {
        return Promise.resolve({ members: [], next_cursor: '' } as T)
      }
      return Promise.reject(new Error(`unanswered ${method} ${path}`))
    }
    bindRequestFn(requestFn)
    const user = userEvent.setup()
    renderAdminArea(<InvitationsPage />)

    await user.click(screen.getByLabelText(tAdmin('common.tenant')))
    await user.click(await screen.findByRole('option', { name: 'Acme' }))
    await user.type(
      await screen.findByLabelText(tAdmin('invitations.issue.emailLabel')),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', {
        name: tAdmin('invitations.issue.submit'),
      }),
    )

    expect(
      await screen.findByText(
        tAdmin('invitations.issued.link', { email: 'new@example.com' }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        `${window.location.origin}${invitationPath('spd_inv_x')}`,
      ),
    ).toBeInTheDocument()
  })

  it('renders the delivery outcome of an issued invitation without a missing key', async () => {
    const requestFn: RequestFn = <T,>(path: string, options?: RequestOptions) => {
      const method = options?.method ?? 'GET'
      if (path === '/api/v1/system/tenants' && method === 'GET') {
        return Promise.resolve({
          tenants: [
            { name: 'acme', display_name: 'Acme', kind: 'business', status: 'active' },
          ],
        } as T)
      }
      if (path === '/api/v1/tenants/acme/invitations' && method === 'POST') {
        return Promise.resolve({
          invitation: {
            id: 'inv-1',
            tenant: 'acme',
            email: 'new@example.com',
            status: 'pending',
            state: 'pending',
            invited_by: 'staff-1',
            expires_at: '2026-10-20T00:00:00Z',
            accepted_at: null,
            revoked_at: null,
            last_sent_at: '2026-10-15T12:00:00Z',
            send_count: 1,
            created_at: '2026-10-15T12:00:00Z',
          },
          token: 'spd_inv_x',
          email_delivery: 'not_configured',
        } as T)
      }
      if (path === '/api/v1/tenants/acme/invitations' && method === 'GET') {
        return Promise.resolve({ invitations: [], next_cursor: '' } as T)
      }
      if (path === '/api/v1/tenants/acme/roles' && method === 'GET') {
        return Promise.resolve({ roles: [tenantRoleRow] } as T)
      }
      if (path === '/api/v1/tenants/acme/members' && method === 'GET') {
        return Promise.resolve({ members: [], next_cursor: '' } as T)
      }
      return Promise.reject(new Error(`unanswered ${method} ${path}`))
    }
    bindRequestFn(requestFn)
    const user = userEvent.setup()
    renderAdminArea(<InvitationsPage />)

    await user.click(screen.getByLabelText(tAdmin('common.tenant')))
    await user.click(await screen.findByRole('option', { name: 'Acme' }))
    await user.type(
      await screen.findByLabelText(tAdmin('invitations.issue.emailLabel')),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', {
        name: tAdmin('invitations.issue.submit'),
      }),
    )
    expect(
      await screen.findByText(
        tAdmin('invitations.issued.delivery.not_configured'),
      ),
    ).toBeInTheDocument()
  })

  it('shows the verification prompt inside the admin frame while verification is pending', async () => {
    bindProfile('pending', 'ada@x.test')
    renderAdminArea(undefined, { snapshot: operator() })

    const region = await screen.findByRole('region', {
      name: VERIFICATION_REGION,
    })
    expect(region).toHaveTextContent(
      demoEnUS.verificationBanner.pending.replace('{{email}}', 'ada@x.test'),
    )
    expect(
      within(region).getByRole('link', {
        name: demoEnUS.verificationBanner.verify,
      }),
    ).toBeInTheDocument()
  })

  it('reminds an operator without an email to add one inside the admin frame', async () => {
    bindProfile('none', '')
    renderAdminArea(undefined, { snapshot: operator() })

    const region = await screen.findByRole('region', {
      name: VERIFICATION_REGION,
    })
    expect(region).toHaveTextContent(demoEnUS.verificationBanner.noEmail)
  })

  it('shows no verification prompt in the admin frame once the email is verified', async () => {
    bindProfile('verified', 'ada@x.test')
    const { queryClient } = renderAdminArea(undefined, { snapshot: operator() })

    await waitFor(() =>
      expect(
        queryClient.getQueryState(getAuthnProfileGetQueryKey())?.status,
      ).toBe('success'),
    )
    expect(screen.queryByRole('region', { name: VERIFICATION_REGION })).toBeNull()
  })
})
