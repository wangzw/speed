import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactElement } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { attachSession, tenantQueryKey } from '@speed/auth-core'
import type { AuthSnapshot } from '@speed/auth-core'
import {
  createQueryClient,
  createSpeedI18n,
  SpeedAppProviders,
} from '@speed/product-shell/bootstrap'
import type { SpeedAppServices } from '@speed/product-shell/bootstrap'
import { RouteProvider } from '@speed/route-kit'
import { TENANCY_UI_NAMESPACE, tenancyUiResources } from '@speed/tenancy-ui'
import { AppServicesProvider } from './app-services.js'
import {
  getCurrentTenant,
  setCurrentTenant,
  useTenantSelection,
} from './chrome.js'
import type { DemoTenant } from './chrome.js'
import demoEnUS from './locales/en-US.json' with { type: 'json' }
import demoZhCN from './locales/zh-CN.json' with { type: 'json' }
import { OrganizationSwitcher } from './organization-switcher.js'
import type { OrganizationSwitcherProps } from './organization-switcher.js'
import { DEMO_NAMESPACE, demoResources } from './resources.js'
import { createHarnessClient } from './test-utils/render.js'
import {
  authenticatedSnapshot,
  createTestSession,
} from './test-utils/session.js'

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

const ENGLISH_PERSONAL = 'Test User (Personal)'

function snapshotNamed(displayName: string): AuthSnapshot {
  const base = authenticatedSnapshot()
  if (base.principal === null) {
    throw new Error('the authenticated snapshot carries a principal')
  }
  return { ...base, principal: { ...base.principal, display_name: displayName } }
}

type HarnessProps = Omit<OrganizationSwitcherProps, 'onSelect' | 'tenantName'> & {
  readonly initial: string | null
  readonly onPick?: (tenantName: string) => void
}

function Harness({ initial, onPick, ...rest }: HarnessProps): ReactElement {
  const [tenantName, select] = useTenantSelection(initial)
  return (
    <OrganizationSwitcher
      {...rest}
      tenantName={tenantName}
      onSelect={(next) => {
        onPick?.(next)
        select(next)
      }}
    />
  )
}

function renderSwitcher(
  props: HarnessProps,
  snapshot: AuthSnapshot = authenticatedSnapshot(),
) {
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
  const session = createTestSession(snapshot)
  attachSession(session)
  const services: SpeedAppServices = {
    session,
    api: createHarnessClient(),
    queryClient,
  }
  const result = render(
    <SpeedAppProviders i18n={i18n} queryClient={queryClient}>
      <AppServicesProvider services={services}>
        <RouteProvider table={[]} fallback={() => null}>
          <Harness {...props} />
        </RouteProvider>
      </AppServicesProvider>
    </SpeedAppProviders>,
  )
  return { ...result, i18n, queryClient }
}

afterEach(() => {
  setCurrentTenant(null)
  window.localStorage.clear()
})

describe('the organization switcher trigger', () => {
  it('shows the current organization by its display name', () => {
    renderSwitcher({ tenants: TENANTS, initial: 'acme' })

    const trigger = screen.getByTestId('organization-switcher-trigger')
    expect(trigger).toHaveTextContent('Acme Inc.')
    expect(trigger).toHaveAccessibleName('Acme Inc.')
    expect(trigger).toHaveAttribute('aria-haspopup', 'menu')
    expect(screen.getByTestId('organization-switcher')).toContainElement(trigger)
  })

  it('lists only the other organizations in a menu named for the switch', async () => {
    const user = userEvent.setup()
    renderSwitcher({ tenants: TENANTS, initial: 'acme' })

    await user.click(screen.getByTestId('organization-switcher-trigger'))

    const menu = await screen.findByRole('menu', {
      name: demoEnUS.organization.switch,
    })
    const group = within(menu).getByRole('group', {
      name: demoEnUS.userMenu.organizations,
    })
    const rows = within(group).getAllByRole('menuitem')
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveAccessibleName(ENGLISH_PERSONAL)
    expect(rows[1]).toHaveAccessibleName('Platform')
  })

  it('shows the new organization at once after a pick and announces it clipped', async () => {
    const user = userEvent.setup()
    const onPick = vi.fn()
    renderSwitcher({ tenants: TENANTS, initial: 'acme', onPick })

    await user.click(screen.getByTestId('organization-switcher-trigger'))
    await user.click(await screen.findByRole('menuitem', { name: 'Platform' }))

    expect(onPick).toHaveBeenCalledTimes(1)
    expect(onPick).toHaveBeenCalledWith('system')
    expect(getCurrentTenant()).toBe('system')
    expect(screen.getByTestId('organization-switcher-trigger')).toHaveAccessibleName(
      'Platform',
    )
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
    const { queryClient } = renderSwitcher({ tenants: TENANTS, initial: 'acme' })
    queryClient.setQueryData(tenantQueryKey('acme', 'rows'), [{ id: 'row-1' }])

    await user.click(screen.getByTestId('organization-switcher-trigger'))
    await user.click(await screen.findByRole('menuitem', { name: 'Platform' }))

    expect(
      queryClient.getQueryData(tenantQueryKey('acme', 'rows')),
    ).toBeUndefined()
  })

  it('offers creating an organization only when the host serves it', async () => {
    const user = userEvent.setup()
    const { unmount } = renderSwitcher({
      tenants: TENANTS,
      initial: 'acme',
      createHref: '/organizations/new',
    })
    await user.click(screen.getByTestId('organization-switcher-trigger'))
    expect(
      await screen.findByRole('menuitem', {
        name: demoEnUS.organization.create,
      }),
    ).toHaveAttribute('href', '/organizations/new')
    unmount()

    renderSwitcher({ tenants: TENANTS, initial: 'acme' })
    await user.click(screen.getByTestId('organization-switcher-trigger'))
    await screen.findByRole('menu')
    expect(
      screen.queryByRole('menuitem', { name: demoEnUS.organization.create }),
    ).toBeNull()
  })

  it('closes the drawer with the menu when an organization is picked', async () => {
    const user = userEvent.setup()
    const closeDrawer = vi.fn()
    renderSwitcher({ tenants: TENANTS, initial: 'acme', closeDrawer })

    await user.click(screen.getByTestId('organization-switcher-trigger'))
    await user.click(await screen.findByRole('menuitem', { name: 'Platform' }))

    expect(closeDrawer).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  })

  it('shows the placeholder and lists every organization when no current one resolves', async () => {
    const user = userEvent.setup()
    renderSwitcher({ tenants: TENANTS, initial: null })

    const trigger = screen.getByTestId('organization-switcher-trigger')
    expect(trigger).toHaveAccessibleName(demoEnUS.userMenu.organizations)
    await user.click(trigger)
    const menu = await screen.findByRole('menu')
    expect(within(menu).getAllByRole('menuitem')).toHaveLength(3)
  })
})

describe('the organization switcher with one organization', () => {
  it('is a context row with no control and no menu', () => {
    renderSwitcher({ tenants: SOLE, initial: 'acme' })

    const row = screen.getByRole('group', { name: 'Acme Inc.' })
    expect(row).toHaveTextContent('Acme Inc.')
    expect(screen.queryByTestId('organization-switcher-trigger')).toBeNull()
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.queryByRole('menu')).toBeNull()
  })

  it('gives the full name as a tooltip on hover, like the trigger', async () => {
    const user = userEvent.setup()
    renderSwitcher({ tenants: SOLE, initial: 'acme' })

    await user.hover(screen.getByRole('group', { name: 'Acme Inc.' }))

    expect(await screen.findByRole('tooltip')).toHaveTextContent('Acme Inc.')
  })
})

describe('the organization switcher in the collapsed rail', () => {
  it('keeps the initial and names the organization by tooltip and accessible name', () => {
    renderSwitcher({ tenants: TENANTS, initial: 'acme', narrow: true })

    const trigger = screen.getByTestId('organization-switcher-trigger')
    expect(trigger).toHaveAccessibleName('Acme Inc.')
    expect(trigger.querySelector('[data-initial]')).toHaveAttribute(
      'data-initial',
      'A',
    )
    expect(trigger).not.toHaveTextContent('Acme')
  })

  it('names a personal organization by the whole marked string', () => {
    renderSwitcher({ tenants: TENANTS, initial: 'my-space', narrow: true })

    expect(
      screen.getByTestId('organization-switcher-trigger'),
    ).toHaveAccessibleName(ENGLISH_PERSONAL)
  })
})

describe('the organization switcher roster failure', () => {
  it('gives the failure and a retry under the trigger', async () => {
    const user = userEvent.setup()
    const onRetryRoster = vi.fn()
    renderSwitcher({ tenants: TENANTS, initial: 'acme', onRetryRoster })

    expect(screen.getByText(demoEnUS.tenantRoster.failed)).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: demoEnUS.tenantRoster.retry }),
    )
    expect(onRetryRoster).toHaveBeenCalledTimes(1)
  })

  it('gives the compact retry in the collapsed rail', async () => {
    const user = userEvent.setup()
    const onRetryRoster = vi.fn()
    renderSwitcher({
      tenants: SOLE,
      initial: 'acme',
      narrow: true,
      onRetryRoster,
    })

    expect(screen.queryByText(demoEnUS.tenantRoster.failed)).toBeNull()
    await user.click(
      screen.getByRole('button', {
        name: `${demoEnUS.tenantRoster.failed} ${demoEnUS.tenantRoster.retry}`,
      }),
    )
    expect(onRetryRoster).toHaveBeenCalledTimes(1)
  })

  it('keeps the failure beside a lone organization', () => {
    renderSwitcher({ tenants: SOLE, initial: 'acme', onRetryRoster: () => {} })

    expect(screen.getByText(demoEnUS.tenantRoster.failed)).toBeInTheDocument()
    expect(screen.getByRole('group', { name: 'Acme Inc.' })).toBeInTheDocument()
  })
})

describe('the organization switcher while impersonating', () => {
  const GRANTED: readonly DemoTenant[] = [
    {
      id: 'globex',
      name: 'Globex',
      displayName: 'Globex',
      kind: 'business',
    },
  ]

  it('states the granted organization as a context row without a menu or create entry', () => {
    renderSwitcher({
      tenants: GRANTED,
      initial: 'globex',
      impersonating: true,
      createHref: '/organizations/new',
    })

    expect(screen.getByRole('group', { name: 'Globex' })).toBeInTheDocument()
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.queryByRole('menu')).toBeNull()
    expect(screen.queryByText(demoEnUS.organization.create)).toBeNull()
  })

  it('gives the full granted name as a tooltip on hover', async () => {
    const user = userEvent.setup()
    renderSwitcher({ tenants: GRANTED, initial: 'globex', impersonating: true })

    await user.hover(screen.getByRole('group', { name: 'Globex' }))

    expect(await screen.findByRole('tooltip')).toHaveTextContent('Globex')
  })

  it('renders nothing while the current tenant has not settled', () => {
    renderSwitcher({ tenants: GRANTED, initial: null, impersonating: true })

    expect(screen.queryByTestId('organization-switcher')).toBeNull()
  })

  it('renders nothing when the current tenant is not in the narrowed list', () => {
    renderSwitcher({ tenants: GRANTED, initial: 'acme', impersonating: true })

    expect(screen.queryByTestId('organization-switcher')).toBeNull()
  })
})

describe('the personal organization marker', () => {
  it('shows the account display name followed by the marker, named as a whole', () => {
    renderSwitcher({ tenants: TENANTS, initial: 'my-space' })

    const trigger = screen.getByTestId('organization-switcher-trigger')
    expect(trigger).toHaveTextContent('Test User')
    expect(trigger).toHaveTextContent('(Personal)')
    expect(trigger).toHaveAccessibleName(ENGLISH_PERSONAL)
  })

  it('writes the zh-CN marker as a full-width parenthesis after the name', async () => {
    const { i18n } = renderSwitcher(
      { tenants: TENANTS, initial: 'my-space' },
      snapshotNamed('g2visitor'),
    )
    await act(() => i18n.changeLanguage('zh-CN'))

    expect(
      screen.getByTestId('organization-switcher-trigger'),
    ).toHaveAccessibleName('g2visitor（个人）')
  })

  it('marks the personal row in the menu when a business organization is current', async () => {
    const user = userEvent.setup()
    renderSwitcher({ tenants: TENANTS, initial: 'acme' })

    await user.click(screen.getByTestId('organization-switcher-trigger'))

    expect(
      await screen.findByRole('menuitem', { name: ENGLISH_PERSONAL }),
    ).toBeInTheDocument()
  })

  it('names the personal organization after the account when it has no display name', () => {
    renderSwitcher(
      { tenants: TENANTS, initial: 'my-space' },
      snapshotNamed(''),
    )

    expect(
      screen.getByTestId('organization-switcher-trigger'),
    ).toHaveAccessibleName(demoEnUS.organization.personal)
    expect(demoEnUS.organization.personal).toBe('Personal organization')
    expect(demoZhCN.organization.personal).toBe('个人组织')
  })

  it('marks neither a business nor the platform organization', () => {
    const { unmount } = renderSwitcher({ tenants: TENANTS, initial: 'acme' })
    expect(
      screen.getByTestId('organization-switcher-trigger'),
    ).not.toHaveTextContent('Personal')
    unmount()

    renderSwitcher({ tenants: TENANTS, initial: 'system' })
    expect(
      screen.getByTestId('organization-switcher-trigger'),
    ).toHaveAccessibleName('Platform')
  })

  it('announces a switch to the personal organization with the marker', async () => {
    const user = userEvent.setup()
    renderSwitcher({ tenants: TENANTS, initial: 'acme' })

    await user.click(screen.getByTestId('organization-switcher-trigger'))
    await user.click(
      await screen.findByRole('menuitem', { name: ENGLISH_PERSONAL }),
    )

    expect(screen.getByRole('status')).toHaveTextContent(
      `Switched to ${ENGLISH_PERSONAL}`,
    )
  })

  it('states a personal organization in the context row with the marker', () => {
    renderSwitcher({
      tenants: [{ id: 'my-space', name: 'my-space', kind: 'personal' }],
      initial: 'my-space',
    })

    expect(
      screen.getByRole('group', { name: ENGLISH_PERSONAL }),
    ).toBeInTheDocument()
  })
})
