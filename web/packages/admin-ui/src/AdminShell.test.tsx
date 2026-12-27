import { useCallback, useState } from 'react'
import type { MouseEvent as ReactMouseEvent, ReactElement } from 'react'
import type { AppShellNavEntry } from '@speed/layout-kit'
import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { appBarClasses } from '@mui/material/AppBar'
import { drawerClasses } from '@mui/material/Drawer'
import { listItemTextClasses } from '@mui/material/ListItemText'
import { mockMatchMedia } from '@speed/test-utils/matchMedia'
import layoutKitZhCN from '../../layout-kit/src/locales/zh-CN.json' with { type: 'json' }
import adminUiZhCN from './locales/zh-CN.json' with { type: 'json' }
import { AdminShell } from './AdminShell.js'
import type { AdminShellProps } from './AdminShell.js'
import { adminNavGroups } from './nav-groups.js'
import { adminRoutes } from './routes.js'
import type { AdminNavGroup, AdminRoute } from './route.js'
import { StepUpChallenge } from './internal/step-up-challenge.js'
import { useAdminImpersonationChange } from './internal/impersonation-change.js'
import { useAdminRouteTable } from './internal/route-table.js'
import { renderWithProviders } from '../test-utils/render.js'
import { bindAdminRequest } from '../test-utils/request-rig.js'
import { createStepUpSession } from '../test-utils/session.js'
import {
  createAdminOperations,
  makeAdminBackend,
} from '../test-utils/operations.js'
import { expectNoAxeViolationsForPage } from '../test-utils/axe.js'

function hasFeature(): boolean {
  return true
}

function Shell(props: Omit<AdminShellProps, 'hasFeature'>): ReactElement {
  return <AdminShell {...props} hasFeature={hasFeature} />
}

/** Clicks with the default cancelled at the document: jsdom navigates nothing, so an uncancelled link click logs "Not implemented". */
function clickWithoutNavigating(
  element: HTMLElement,
  init: MouseEventInit,
): void {
  const cancel = (event: MouseEvent): void => {
    event.preventDefault()
  }
  document.addEventListener('click', cancel)
  try {
    fireEvent.click(element, init)
  } finally {
    document.removeEventListener('click', cancel)
  }
}

const operations = createAdminOperations(makeAdminBackend())

const routes: readonly AdminRoute[] = [
  {
    path: '/tenants',
    view: () => null,
    label: 'Tenants',
    permission: 'tenant.read',
    icon: <svg aria-hidden="true" data-testid="icon-tenants" />,
  },
  {
    path: '/settings',
    view: () => null,
    label: 'Settings',
    icon: <svg aria-hidden="true" data-testid="icon-settings" />,
  },
  { path: '/audit/:id', view: () => null },
]

function ControlledCollapseAdmin({
  onCollapseChange,
}: {
  readonly onCollapseChange: (collapsed: boolean) => void
}) {
  const [collapsed, setCollapsed] = useState(false)
  const reportCollapse = useCallback(
    (next: boolean) => {
      onCollapseChange(next)
      setCollapsed(next)
    },
    [onCollapseChange],
  )
  return (
    <Shell
      routes={routes}
      title="Admin"
      sidebarCollapsed={collapsed}
      onSidebarCollapsedChange={reportCollapse}
    >
      <h1>Home</h1>
    </Shell>
  )
}

describe('AdminShell', () => {
  it('publishes onImpersonationChange to the routed content', async () => {
    const onChange = vi.fn()
    function Probe(): ReactElement {
      const report = useAdminImpersonationChange()
      return (
        <button type="button" onClick={() => void report?.('started')}>
          report
        </button>
      )
    }
    renderWithProviders(
      <Shell routes={routes} title="Admin" onImpersonationChange={onChange}>
        <Probe />
      </Shell>,
      { operations },
    )
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'report' }))
    expect(onChange).toHaveBeenCalledWith('started')
  })

  it('renders a banner, a nav and a main landmark', () => {
    renderWithProviders(
      <Shell routes={routes} title="Admin">
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    expect(screen.getByRole('banner')).toBeInTheDocument()
    expect(screen.getByRole('navigation')).toBeInTheDocument()
    expect(screen.getByRole('main')).toBeInTheDocument()
  })

  it('keeps the banner in the fixed shell head, matching the platform frame', () => {
    renderWithProviders(
      <Shell routes={routes} title="Admin">
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    const banner = screen.getByRole('banner')
    const head = banner.parentElement
    expect(head).not.toBeNull()
    expect(getComputedStyle(head as Element).position).toBe('fixed')
    expect(banner).toHaveClass(appBarClasses.positionStatic)
  })

  it('passes shellLayout through to the frame', () => {
    renderWithProviders(
      <Shell routes={routes} title="Admin" shellLayout="sidebar">
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    expect(screen.queryByRole('banner')).not.toBeInTheDocument()
    const nav = screen.getByRole('navigation')
    const brand = screen.getByText('Admin')
    expect(nav.contains(brand)).toBe(false)
    expect(
      brand.compareDocumentPosition(nav) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('derives the navigation from the labelled declarations only', () => {
    renderWithProviders(
      <Shell routes={routes} title="Admin">
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    const nav = screen.getByRole('navigation')
    const links = within(nav).getAllByRole('link')
    expect(links.map((link) => link.textContent)).toEqual(['Tenants', 'Settings'])
    expect(links.map((link) => link.getAttribute('href'))).toEqual([
      '/tenants',
      '/settings',
    ])
  })

  describe('leading navigation items', () => {
    const leadingNavItems: readonly AppShellNavEntry[] = [
      {
        id: 'back',
        label: 'Back to app',
        href: '/app',
        icon: <svg aria-hidden="true" data-testid="icon-back" />,
      },
      {
        id: 'help',
        label: 'Help',
        href: '/help',
        icon: <svg aria-hidden="true" data-testid="icon-help" />,
      },
    ]

    it('places the host entries before the derived ones, in the order given', () => {
      renderWithProviders(
        <Shell routes={routes} leadingNavItems={leadingNavItems} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const links = within(screen.getByRole('navigation')).getAllByRole('link')
      expect(links.map((link) => link.textContent)).toEqual([
        'Back to app',
        'Help',
        'Tenants',
        'Settings',
      ])
      expect(links.map((link) => link.getAttribute('href'))).toEqual([
        '/app',
        '/help',
        '/tenants',
        '/settings',
      ])
    })

    it('keeps them first on the collapsed icon rail', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell
          routes={routes}
          leadingNavItems={leadingNavItems}
          sidebarCollapsed
          onSidebarCollapsedChange={() => undefined}
          title="Admin"
        >
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const nav = screen.getByRole('navigation', {
        name: adminUiZhCN.shell.navLabel,
      })
      const links = within(nav).getAllByRole('link')
      expect(links.map((link) => link.getAttribute('href'))).toEqual([
        '/app',
        '/help',
        '/tenants',
        '/settings',
      ])
      for (const link of links) {
        expect(link.querySelector(`.${listItemTextClasses.root}`)).toHaveStyle({
          position: 'absolute',
        })
      }
    })

    it('renders the derived navigation alone when none are given', () => {
      renderWithProviders(
        <Shell routes={routes} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const links = within(screen.getByRole('navigation')).getAllByRole('link')
      expect(links.map((link) => link.textContent)).toEqual(['Tenants', 'Settings'])
    })

    it('runs the host onClick as given, without the shell navigating for it', async () => {
      const user = userEvent.setup()
      const onClick = vi.fn((event: ReactMouseEvent<HTMLElement>) => {
        event.preventDefault()
      })
      const onNavigate = vi.fn()
      renderWithProviders(
        <Shell
          routes={routes}
          leadingNavItems={[
            { id: 'back', label: 'Back to app', href: '/app', onClick },
          ]}
          onNavigate={onNavigate}
          title="Admin"
        >
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      await user.click(screen.getByRole('link', { name: 'Back to app' }))
      expect(onClick).toHaveBeenCalledTimes(1)
      expect(onNavigate).not.toHaveBeenCalled()
    })
  })

  it('renders the host content inside main', () => {
    renderWithProviders(
      <Shell routes={routes} title="Admin">
        <h1>Home</h1>
        <p>body</p>
      </Shell>,
      { operations },
    )
    const main = screen.getByRole('main')
    expect(within(main).getByText('body')).toBeInTheDocument()
  })

  it('carries the host account settings destination to the step-up dialog', async () => {
    bindAdminRequest((call) => {
      if (call.method === 'GET' && call.path === '/api/v1/auth/factors') {
        return { factors: [] }
      }
      throw new Error(`unexpected ${call.method} ${call.path}`)
    })
    renderWithProviders(
      <Shell routes={routes} title="Admin" accountHref="/host/security">
        <StepUpChallenge
          open
          session={createStepUpSession()}
          onSuccess={() => undefined}
          onCancel={() => undefined}
        />
      </Shell>,
      { operations },
    )
    expect(
      await screen.findByRole('link', { name: adminUiZhCN.stepUp.goToAccount }),
    ).toHaveAttribute('href', '/host/security')
  })

  it('pads the content region so a page does not butt against the chrome', () => {
    renderWithProviders(
      <Shell routes={routes} title="Admin">
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    const main = screen.getByRole('main')
    const heading = screen.getByRole('heading', { level: 1, name: 'Home' })
    expect(heading.parentElement).not.toBe(main)
    expect(heading.parentElement).toHaveStyle({
      paddingTop: '24px',
      paddingLeft: '24px',
    })
  })

  it('renders the title and the header actions in the banner', () => {
    renderWithProviders(
      <Shell
        routes={routes}
        title="Speed Admin"
        headerActions={<span>account</span>}
      >
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    const banner = screen.getByRole('banner')
    expect(within(banner).getByText('Speed Admin')).toBeInTheDocument()
    expect(within(banner).getByText('account')).toBeInTheDocument()
  })

  it('hands a navigation entry click to onNavigate instead of the page link', async () => {
    const user = userEvent.setup()
    const onNavigate = vi.fn()
    renderWithProviders(
      <Shell routes={routes} title="Admin" onNavigate={onNavigate}>
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    const nav = screen.getByRole('navigation')
    await user.click(within(nav).getByRole('link', { name: 'Settings' }))
    expect(onNavigate).toHaveBeenCalledWith('/settings')
  })

  it('leaves a modifier click and a non-primary click to the browser', () => {
    const onNavigate = vi.fn()
    renderWithProviders(
      <Shell routes={routes} title="Admin" onNavigate={onNavigate}>
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    const settings = within(screen.getByRole('navigation')).getByRole('link', {
      name: 'Settings',
    })
    clickWithoutNavigating(settings, { ctrlKey: true })
    clickWithoutNavigating(settings, { metaKey: true })
    clickWithoutNavigating(settings, { button: 1 })
    expect(onNavigate).not.toHaveBeenCalled()
    expect(settings).toHaveAttribute('href', '/settings')
  })

  it('marks the entry the host reports as current', () => {
    renderWithProviders(
      <Shell
        routes={routes}
        title="Admin"
        isSelected={(path) => path === '/settings'}
      >
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    const nav = screen.getByRole('navigation')
    expect(
      within(nav).getByRole('link', { name: 'Settings' }),
    ).toHaveAttribute('aria-current', 'page')
    expect(
      within(nav).getByRole('link', { name: 'Tenants' }),
    ).not.toHaveAttribute('aria-current')
  })

  it('marks no entry selected when the host supplies no predicate', () => {
    renderWithProviders(
      <Shell routes={routes} title="Admin">
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    for (const link of within(screen.getByRole('navigation')).getAllByRole('link')) {
      expect(link).not.toHaveAttribute('aria-current')
    }
  })

  it('publishes the route table it was given to the routed content', () => {
    const withIds: readonly AdminRoute[] = [
      { id: 'tenants', path: '/tenants', view: () => null, label: 'Tenants' },
      { id: 'accounts', path: '/accounts', view: () => null, label: 'Accounts' },
    ]
    function Probe(): ReactElement {
      const table = useAdminRouteTable()
      return <span>{table.map((route) => route.id).join(',')}</span>
    }
    renderWithProviders(
      <Shell routes={withIds} title="Admin">
        <Probe />
      </Shell>,
      { operations },
    )
    expect(screen.getByText('tenants,accounts')).toBeInTheDocument()
  })

  it('passes the frame slots through', () => {
    mockMatchMedia(true)
    renderWithProviders(
      <Shell
        routes={routes}
        title="Admin"
        navLabel="Platform navigation"
        banner={<div>banner content</div>}
        userMenu={<button type="button">operator menu</button>}
        sidebarWidth={320}
        navHeader={<span>drawer head</span>}
        navFooter={<span>drawer foot</span>}
      >
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    expect(
      screen.getByRole('navigation', { name: 'Platform navigation' }),
    ).toBeInTheDocument()
    expect(screen.getByText('banner content')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'operator menu' }),
    ).toBeInTheDocument()
    expect(screen.getByText('drawer head')).toBeInTheDocument()
    expect(screen.getByText('drawer foot')).toBeInTheDocument()
  })

  it('reports the mobile drawer flip through onMobileOpenChange when controlled', async () => {
    mockMatchMedia(false)
    const user = userEvent.setup()
    const onMobileOpenChange = vi.fn()
    renderWithProviders(
      <Shell
        routes={routes}
        title="Admin"
        mobileOpen={false}
        onMobileOpenChange={onMobileOpenChange}
      >
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    await user.click(
      screen.getByRole('button', { name: layoutKitZhCN.appShell.openNav }),
    )
    expect(onMobileOpenChange).toHaveBeenCalledWith(true)
  })

  it('moves focus to main from the skip link, without navigating', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <Shell routes={routes} title="Admin">
        <h1>Home</h1>
      </Shell>,
      { operations },
    )
    const skip = screen.getByRole('link', {
      name: layoutKitZhCN.appShell.skipToContent,
    })
    await user.click(skip)
    expect(screen.getByRole('main')).toHaveFocus()
  })

  it('has no axe violations as a page', async () => {
    renderWithProviders(
      <Shell routes={routes} title="Admin">
        <h1>Home</h1>
        <p>body</p>
      </Shell>,
      { operations },
    )
    await expectNoAxeViolationsForPage()
  })

  describe('desktop frame: a fixed sidebar', () => {
    it('renders the navigation inside the permanent Drawer, not as an in-flow column beside the content', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell routes={routes} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const nav = screen.getByRole('navigation', {
        name: adminUiZhCN.shell.navLabel,
      })
      // jsdom renders no layout, so the fixed sidebar is proven by the drawer's structural marker.
      expect(nav.closest(`.${drawerClasses.docked}`)).not.toBeNull()
      expect(nav.closest(`.${drawerClasses.modal}`)).toBeNull()
      expect(screen.getByRole('main').contains(nav)).toBe(false)
    })

    it('shows no hamburger toggle on the desktop', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell routes={routes} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      expect(
        screen.queryByRole('button', { name: layoutKitZhCN.appShell.openNav }),
      ).not.toBeInTheDocument()
    })
  })

  describe('collapsible sidebar', () => {
    it('renders no collapse toggle when the host does not supply the collapse pair', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell routes={routes} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      expect(
        screen.queryByRole('button', { name: layoutKitZhCN.appShell.collapseNav }),
      ).not.toBeInTheDocument()
      expect(
        screen.queryByRole('button', { name: layoutKitZhCN.appShell.expandNav }),
      ).not.toBeInTheDocument()
      expect(
        screen.getByRole('navigation', { name: adminUiZhCN.shell.navLabel }),
      ).toBeInTheDocument()
    })

    it('renders the collapse toggle and reports the flip when the host supplies the pair', async () => {
      mockMatchMedia(true)
      const user = userEvent.setup()
      const onCollapseChange = vi.fn()
      renderWithProviders(
        <ControlledCollapseAdmin onCollapseChange={onCollapseChange} />,
        { operations },
      )
      const toggle = screen.getByRole('button', {
        name: layoutKitZhCN.appShell.collapseNav,
      })
      expect(toggle).toHaveAttribute('aria-expanded', 'true')
      await user.click(toggle)
      expect(onCollapseChange).toHaveBeenCalledWith(true)
      expect(
        screen.getByRole('navigation', { name: adminUiZhCN.shell.navLabel }),
      ).toBeInTheDocument()
      expect(
        screen.getByRole('button', { name: layoutKitZhCN.appShell.expandNav }),
      ).toHaveAttribute('aria-expanded', 'false')
    })
  })

  describe('navigation groups', () => {
    const groupedRoutes: readonly AdminRoute[] = [
      { path: '/', view: () => null, label: 'Overview', group: 'overview' },
      { path: '/activity', view: () => null, label: 'Activity', group: 'overview' },
      { path: '/accounts', view: () => null, label: 'Accounts', group: 'identity' },
      { path: '/roles', view: () => null, label: 'Roles', group: 'identity' },
      { path: '/settings', view: () => null, label: 'Settings', group: 'platform' },
      { path: '/limits', view: () => null, label: 'Limits', group: 'platform' },
      { path: '/help', view: () => null, label: 'Help' },
    ]
    const navGroups: readonly AdminNavGroup[] = [
      { id: 'identity', label: 'Identity & access' },
      { id: 'platform', label: 'Platform' },
      { id: 'overview', label: 'Overview' },
    ]

    it('gathers the labelled declarations into their groups: groups in table order, entries in declaration order, ungrouped above', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell
          routes={groupedRoutes}
          navGroups={navGroups}
          title="Admin"
        >
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const nav = screen.getByRole('navigation')
      expect(
        within(nav)
          .getAllByRole('button')
          .map((button) => button.textContent),
      ).toEqual(['Identity & access', 'Platform', 'Overview'])
      expect(
        within(nav)
          .getAllByRole('link')
          .map((link) => link.textContent),
      ).toEqual([
        'Help',
        'Accounts',
        'Roles',
        'Settings',
        'Limits',
        'Overview',
        'Activity',
      ])
    })

    it('drops a group that no declaration names', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell
          routes={groupedRoutes}
          navGroups={[...navGroups, { id: 'empty', label: 'Empty group' }]}
          title="Admin"
        >
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const nav = screen.getByRole('navigation')
      expect(
        within(nav).queryByRole('button', { name: 'Empty group' }),
      ).not.toBeInTheDocument()
    })

    it('keeps the flat single column when no group table is supplied', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell routes={groupedRoutes} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const nav = screen.getByRole('navigation')
      expect(within(nav).queryAllByRole('button')).toHaveLength(0)
      expect(
        within(nav)
          .getAllByRole('link')
          .map((link) => link.textContent),
      ).toEqual([
        'Overview',
        'Activity',
        'Accounts',
        'Roles',
        'Settings',
        'Limits',
        'Help',
      ])
    })

    it('has no axe violations with the grouped navigation', async () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell routes={groupedRoutes} navGroups={navGroups} title="Admin">
          <h1>Home</h1>
          <p>body</p>
        </Shell>,
        { operations },
      )
      await expectNoAxeViolationsForPage()
    })
  })

  describe('single-entry groups', () => {
    const demoRoutes = adminRoutes.filter((route) =>
      (route.requires ?? []).every((name) => name !== 'sms.admin'),
    )

    it('renders a group holding one visible item as that item alone, at the group position', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell routes={demoRoutes} navGroups={adminNavGroups} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const nav = screen.getByRole('navigation')
      expect(
        within(nav)
          .getAllByRole('button')
          .map((button) => button.textContent),
      ).toEqual([adminUiZhCN.nav.groups.identity])
      expect(
        within(nav)
          .getAllByRole('link')
          .map((link) => link.textContent),
      ).toEqual([
        adminUiZhCN.dashboard.title,
        adminUiZhCN.accounts.title,
        adminUiZhCN.serviceAccounts.title,
        adminUiZhCN.sessions.title,
        adminUiZhCN.impersonations.title,
        adminUiZhCN.permissions.title,
        adminUiZhCN.invitations.title,
        adminUiZhCN.sso.title,
        adminUiZhCN.tenants.title,
        adminUiZhCN.settings.title,
        adminUiZhCN.audit.title,
      ])
    })

    it('renders the heading again, with both items inside, when a second item is visible', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell
          routes={adminRoutes}
          navGroups={adminNavGroups}
          title="Admin"
        >
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const nav = screen.getByRole('navigation')
      expect(
        within(nav)
          .getAllByRole('button')
          .map((button) => button.textContent),
      ).toEqual([
        adminUiZhCN.nav.groups.identity,
        adminUiZhCN.nav.groups.platform,
      ])
      expect(
        within(nav)
          .getAllByRole('link')
          .map((link) => link.textContent),
      ).toEqual([
        adminUiZhCN.dashboard.title,
        adminUiZhCN.accounts.title,
        adminUiZhCN.serviceAccounts.title,
        adminUiZhCN.sessions.title,
        adminUiZhCN.impersonations.title,
        adminUiZhCN.permissions.title,
        adminUiZhCN.invitations.title,
        adminUiZhCN.sso.title,
        adminUiZhCN.tenants.title,
        adminUiZhCN.settings.title,
        adminUiZhCN.sms.title,
        adminUiZhCN.audit.title,
      ])
      expect(
        within(nav).queryByRole('link', {
          name: adminUiZhCN.organization.nav.roles,
        }),
      ).toBeNull()
      const heading = within(nav).getByRole('button', {
        name: adminUiZhCN.nav.groups.platform,
      })
      const contentId = heading.getAttribute('aria-controls')
      expect(contentId).not.toBeNull()
      const content = document.getElementById(contentId as string)
      expect(content).not.toBeNull()
      expect(
        within(content as HTMLElement)
          .getAllByRole('link')
          .map((link) => link.textContent),
      ).toEqual([adminUiZhCN.settings.title, adminUiZhCN.sms.title])
    })
  })

  describe('navigation icons', () => {
    const labelRootOf = (element: HTMLElement): Element | null =>
      element.closest(`.${listItemTextClasses.root}`)

    it('renders a declaration icon beside the visible label while the sidebar is expanded', () => {
      mockMatchMedia(true)
      renderWithProviders(
        <Shell routes={routes} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const tenants = screen.getByRole('link', { name: 'Tenants' })
      expect(within(tenants).getByTestId('icon-tenants')).toBeInTheDocument()
      expect(within(tenants).getByText('Tenants')).toBeInTheDocument()
      expect(labelRootOf(screen.getByText('Tenants'))).not.toHaveStyle({
        position: 'absolute',
      })
    })

    it('collapses to an icon rail: every entry keeps its icon and its label is clipped', async () => {
      mockMatchMedia(true)
      const user = userEvent.setup()
      renderWithProviders(
        <ControlledCollapseAdmin onCollapseChange={() => undefined} />,
        { operations },
      )
      await user.click(
        screen.getByRole('button', { name: layoutKitZhCN.appShell.collapseNav }),
      )
      const nav = screen.getByRole('navigation', {
        name: adminUiZhCN.shell.navLabel,
      })
      const links = within(nav).getAllByRole('link')
      expect(links.map((link) => link.getAttribute('href'))).toEqual([
        '/tenants',
        '/settings',
      ])
      for (const link of links) {
        expect(link.querySelector('svg')).not.toBeNull()
        expect(link.querySelector(`.${listItemTextClasses.root}`)).toHaveStyle({
          position: 'absolute',
        })
      }
      expect(
        within(nav).getByRole('link', { name: 'Tenants' }),
      ).toBeInTheDocument()
      expect(
        within(nav).getByRole('link', { name: 'Settings' }),
      ).toBeInTheDocument()
    })

    it('collapses the group heading to its group icon', () => {
      mockMatchMedia(true)
      const groupedRoutes: readonly AdminRoute[] = [
        {
          path: '/accounts',
          view: () => null,
          label: 'Accounts',
          group: 'identity',
          icon: <svg aria-hidden="true" data-testid="entry-icon" />,
        },
        {
          path: '/roles',
          view: () => null,
          label: 'Roles',
          group: 'identity',
        },
      ]
      const groupedNav: readonly AdminNavGroup[] = [
        {
          id: 'identity',
          label: 'Identity & access',
          icon: <svg aria-hidden="true" data-testid="group-icon" />,
        },
      ]
      renderWithProviders(
        <Shell
          routes={groupedRoutes}
          navGroups={groupedNav}
          sidebarCollapsed
          onSidebarCollapsedChange={() => undefined}
          title="Admin"
        >
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const groupButton = screen.getByRole('button', {
        name: 'Identity & access',
      })
      expect(within(groupButton).getByTestId('group-icon')).toBeInTheDocument()
      expect(
        labelRootOf(within(groupButton).getByText('Identity & access')),
      ).toHaveStyle({ position: 'absolute' })
    })
  })

  describe('narrow-viewport frame: a hamburger drawer, not a stacked block', () => {
    it('renders a temporary (modal) drawer behind a hamburger toggle instead of stacking the nav above the content', () => {
      mockMatchMedia(false)
      renderWithProviders(
        <Shell routes={routes} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      const toggle = screen.getByRole('button', {
        name: layoutKitZhCN.appShell.openNav,
      })
      expect(toggle).toHaveAttribute('aria-expanded', 'false')

      const nav = screen.getByRole('navigation', { hidden: true })
      expect(nav.closest(`.${drawerClasses.modal}`)).not.toBeNull()
      expect(nav.closest(`.${drawerClasses.docked}`)).toBeNull()
      expect(screen.getByRole('main').contains(nav)).toBe(false)
    })

    it('opens the drawer from the hamburger and closes it again', async () => {
      mockMatchMedia(false)
      const user = userEvent.setup()
      renderWithProviders(
        <Shell routes={routes} title="Admin">
          <h1>Home</h1>
        </Shell>,
        { operations },
      )
      await user.click(
        screen.getByRole('button', { name: layoutKitZhCN.appShell.openNav }),
      )
      const nav = screen.getByRole('navigation', {
        name: adminUiZhCN.shell.navLabel,
      })
      expect(nav).toBeInTheDocument()
      expect(
        within(nav)
          .getAllByRole('link')
          .map((link) => link.textContent),
      ).toEqual(['Tenants', 'Settings'])

      await user.click(
        screen.getByRole('button', {
          name: layoutKitZhCN.appShell.closeNav,
          hidden: true,
        }),
      )
      await waitFor(() => {
        expect(
          screen.getByRole('button', { name: layoutKitZhCN.appShell.openNav }),
        ).toHaveAttribute('aria-expanded', 'false')
      })
    })

    it('has no axe violations on the narrow-viewport layout', async () => {
      mockMatchMedia(false)
      renderWithProviders(
        <Shell routes={routes} title="Admin">
          <h1>Home</h1>
          <p>body</p>
        </Shell>,
        { operations },
      )
      await expectNoAxeViolationsForPage()
    })
  })
})
