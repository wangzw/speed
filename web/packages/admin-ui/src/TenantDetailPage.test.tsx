import { afterEach, describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import type { ReactElement } from 'react'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { attachSession } from '@speed/auth-core'
import type { FeatureName } from '@speed/api-sdk/features'
import { formatInstant } from '@speed/i18n'
import { setLandingNotice, takeLandingNotice } from './internal/landing-notice.js'
import { TenantDetailPage } from './TenantDetailPage.js'
import type { AdminTenant } from './operations.js'
import type { AdminRoute } from './route.js'
import { AdminFeatureProvider } from './internal/features.js'
import { AdminRouteTableProvider } from './internal/route-table.js'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import { renderWithProviders } from '../test-utils/render.js'
import type { RenderWithProvidersOptions } from '../test-utils/render.js'
import { hasCoarsePointerTouchTarget } from '@speed/test-utils/emitted-css'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
  transferFixture,
} from '../test-utils/operations.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { fill } from '../test-utils/accounts-page.js'
import { chooseAccount } from '../test-utils/account-selector.js'
import {
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const TENANT_FEEDBACK_ID = 'tenant-write-feedback'

afterEach(() => {
  attachSession(createStepUpSession(AUTHENTICATED_SNAPSHOT))
})

function deferred<T>(): {
  readonly promise: Promise<T>
  readonly resolve: (value: T) => void
} {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function attachPermissions(system: readonly string[]): void {
  attachSession(
    createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: { system, tenant: null },
    }),
  )
}

function switchName(name = 'acme'): string {
  return fill(zhCN.tenants.status.switchAria, { name })
}

async function disableTenant(
  user: ReturnType<typeof userEvent.setup>,
  name = 'acme',
): Promise<void> {
  await user.click(screen.getByRole('switch', { name: switchName(name) }))
  const dialog = await screen.findByRole('dialog')
  await user.click(
    within(dialog).getByRole('button', {
      name: zhCN.tenants.status.disableConfirm,
    }),
  )
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
}

async function confirmDelete(
  user: ReturnType<typeof userEvent.setup>,
  name = 'acme',
): Promise<void> {
  const dialog = await screen.findByRole('dialog')
  await user.type(
    within(dialog).getByLabelText(zhCN.organizationDelete.nameLabel),
    name,
  )
  await user.click(
    within(dialog).getByRole('button', {
      name: zhCN.organizationDelete.confirmLabel,
    }),
  )
}

const RELATED_ROUTES: readonly AdminRoute[] = [
  {
    id: 'permissions',
    path: '/admin/permissions',
    view: () => null,
    requires: ['authz.admin', 'tenant.admin'],
  },
  {
    id: 'invitations',
    path: '/admin/invitations',
    view: () => null,
    requires: ['authn.invitations', 'authn.admin', 'tenant.admin'],
  },
  {
    id: 'sso',
    path: '/admin/sso',
    view: () => null,
    requires: ['authn.admin.sso', 'tenant.admin'],
  },
  {
    id: 'impersonations',
    path: '/admin/impersonations',
    view: () => null,
    requires: ['authn.impersonation', 'authn.admin.impersonations', 'tenant.admin'],
  },
]

function renderDetail(
  ui: ReactElement,
  options: RenderWithProvidersOptions,
  {
    routes = RELATED_ROUTES,
    hasFeature = () => true,
  }: {
    readonly routes?: readonly AdminRoute[] | null
    readonly hasFeature?: (name: FeatureName) => boolean
  } = {},
): ReturnType<typeof renderWithProviders> {
  const tree =
    routes === null ? (
      ui
    ) : (
      <AdminRouteTableProvider routes={routes}>{ui}</AdminRouteTableProvider>
    )
  return renderWithProviders(
    <AdminFeatureProvider hasFeature={hasFeature}>{tree}</AdminFeatureProvider>,
    options,
  )
}

describe('TenantDetailPage', () => {
  it('links to the tenant-addressed pages carrying this tenant', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderDetail(
      <TenantDetailPage
        name="acme"
        parentHref="/admin/tenants"
        rootHref="/admin"
      />,
      { operations },
    )
    await screen.findAllByText('Acme')

    const expected = [
      [zhCN.tenantDetail.related.permissions, '/admin/permissions?tenant=acme'],
      [zhCN.tenantDetail.related.invitations, '/admin/invitations?tenant=acme'],
      [zhCN.tenantDetail.related.sso, '/admin/sso?tenant=acme'],
      [
        zhCN.tenantDetail.related.impersonations,
        '/admin/impersonations?tenant=acme',
      ],
    ] as const
    for (const [name, href] of expected) {
      expect(screen.getByRole('link', { name })).toHaveAttribute('href', href)
    }
  })

  it('hides the related-page links when no route table is published', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderDetail(
      <TenantDetailPage name="acme" rootHref="/admin" />,
      { operations },
      { routes: null },
    )
    await screen.findAllByText('Acme')
    expect(
      screen.queryByRole('heading', {
        level: 2,
        name: zhCN.tenantDetail.related.title,
      }),
    ).toBeNull()
  })

  it('hides a sibling link when no root is given to resolve a admin-relative path', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    const relativeRoutes: readonly AdminRoute[] = [
      { id: 'permissions', path: '/permissions', view: () => null },
    ]
    renderDetail(<TenantDetailPage name="acme" />, { operations }, {
      routes: relativeRoutes,
    })
    await screen.findAllByText('Acme')
    expect(
      screen.queryByRole('link', { name: zhCN.tenantDetail.related.permissions }),
    ).toBeNull()
  })

  it('hides a sibling link whose declaration is absent', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderDetail(
      <TenantDetailPage name="acme" rootHref="/admin" />,
      { operations },
      { routes: RELATED_ROUTES.filter((route) => route.id !== 'sso') },
    )
    await screen.findAllByText('Acme')

    expect(
      screen.getByRole('link', { name: zhCN.tenantDetail.related.permissions }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: zhCN.tenantDetail.related.sso }),
    ).toBeNull()
  })

  it('hides a sibling link whose target feature is absent', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderDetail(
      <TenantDetailPage name="acme" rootHref="/admin" />,
      { operations },
      { hasFeature: (name) => name !== 'authn.admin.sso' },
    )
    await screen.findAllByText('Acme')

    expect(
      screen.queryByRole('link', { name: zhCN.tenantDetail.related.sso }),
    ).toBeNull()
    expect(
      screen.getByRole('link', { name: zhCN.tenantDetail.related.permissions }),
    ).toBeInTheDocument()
  })

  it('overrides a sibling link through relatedHref', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderDetail(
      <TenantDetailPage
        name="acme"
        rootHref="/admin"
        relatedHref={{ permissions: '/bespoke/permissions' }}
      />,
      { operations },
    )
    await screen.findAllByText('Acme')

    expect(
      screen.getByRole('link', { name: zhCN.tenantDetail.related.permissions }),
    ).toHaveAttribute('href', '/bespoke/permissions?tenant=acme')
  })

  it('joins the tenant onto an override that already carries a query', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderDetail(
      <TenantDetailPage
        name="acme"
        rootHref="/admin"
        relatedHref={{ permissions: '/bespoke/permissions?scope=all' }}
      />,
      { operations },
    )
    await screen.findAllByText('Acme')

    expect(
      screen.getByRole('link', { name: zhCN.tenantDetail.related.permissions }),
    ).toHaveAttribute('href', '/bespoke/permissions?scope=all&tenant=acme')
  })

  it('puts the related links and host aside in the side column above the back link and never repeats the name there', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderDetail(
      <TenantDetailPage
        name="acme"
        parentHref="/admin/tenants"
        rootHref="/admin"
        sections={(tenant) => <p>{`Section ${tenant.name}`}</p>}
        aside={(tenant) => <p>{`Aside ${tenant.name}`}</p>}
      />,
      { operations },
    )
    await screen.findAllByText('Acme')

    const section = screen.getByText('Section acme')
    expect(section).toBeInTheDocument()
    const column = screen.getByRole('complementary')
    expect(within(column).getByText('Aside acme')).toBeInTheDocument()
    expect(
      within(column).getByRole('link', {
        name: zhCN.tenantDetail.related.permissions,
      }),
    ).toBeInTheDocument()
    expect(within(column).queryByText('acme')).toBeNull()
    expect(
      within(column).queryByRole('heading', { name: zhCN.tenantDetail.field.name }),
    ).toBeNull()

    const related = screen.getByRole('heading', {
      level: 2,
      name: zhCN.tenantDetail.related.title,
    })
    expect(column).toContainElement(related)
    const aside = screen.getByText('Aside acme')
    const back = screen.getByRole('link', { name: zhCN.tenantDetail.back })
    expect(
      aside.compareDocumentPosition(back) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('puts the back link in the related-pages card when the host adds no aside', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderDetail(
      <TenantDetailPage
        name="acme"
        parentHref="/admin/tenants"
        rootHref="/admin"
      />,
      { operations },
    )
    await screen.findAllByText('Acme')

    const related = screen.getByRole('region', {
      name: zhCN.tenantDetail.related.title,
    })
    const back = screen.getByRole('link', { name: zhCN.tenantDetail.back })
    expect(back.closest('section')).toBe(related)
    const lastRelated = within(related).getByRole('link', {
      name: zhCN.tenantDetail.related.impersonations,
    })
    expect(
      lastRelated.compareDocumentPosition(back) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('raises its refresh action to the 44px floor under a coarse pointer', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    const refresh = await screen.findByRole('button', {
      name: zhCN.common.refresh,
    })
    expect(hasCoarsePointerTouchTarget(refresh)).toBe(true)
  })

  it('renders the tenant fields read by name', async () => {
    const getTenant = vi.fn(() =>
      Promise.resolve(tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })),
    )
    const operations = createAdminOperations(makeAdminBackend({ getTenant }))
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })

    expect(await screen.findAllByText('Acme')).not.toHaveLength(0)
    expect(screen.getByText(zhCN.tenants.status.active)).toBeInTheDocument()
    expect(getTenant).toHaveBeenCalledWith({ name: 'acme' })
  })

  it.each([
    ['active', zhCN.tenants.status.active, 'MuiChip-colorSuccess'],
    ['disabled', zhCN.tenants.status.disabled, 'MuiChip-colorDefault'],
  ] as const)(
    'shows a %s organization status as a status tag beside the switch',
    async (status, label, tone) => {
      const operations = createAdminOperations(
        makeAdminBackend({
          getTenant: () =>
            Promise.resolve(tenantFixture({ name: 'acme', status })),
        }),
      )
      renderWithProviders(<TenantDetailPage name="acme" />, { operations })
      const tag = (await screen.findByText(label)).closest('.MuiChip-root')
      expect(tag).not.toBeNull()
      expect(tag!.className).toContain(tone)
      expect(
        screen.getByRole('switch', { name: switchName() }),
      ).toBeInTheDocument()
    },
  )

  it('disables the tenant through the main-column control after confirmation', async () => {
    const user = userEvent.setup()
    const calls: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () => Promise.resolve(tenantFixture({ name: 'acme', status: 'active' })),
        setTenantStatus: (input) => {
          calls.push(`${input.name}:${input.status}`)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findByText(zhCN.tenants.status.active)

    await disableTenant(user)
    expect(calls).toEqual(['acme:disabled'])
  })

  it('refreshes the detail read after a status change so the control flips', async () => {
    const user = userEvent.setup()
    let status: AdminTenant['status'] = 'active'
    const getTenant = vi.fn(() =>
      Promise.resolve(tenantFixture({ name: 'acme', status })),
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant,
        setTenantStatus: (input) => {
          status = input.status
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findByText(zhCN.tenants.status.active)

    await disableTenant(user)
    expect(
      await screen.findByText(zhCN.tenants.status.disabled),
    ).toBeInTheDocument()
    const toggle = await screen.findByRole('switch', { name: switchName() })
    await waitFor(() => expect(toggle).not.toBeChecked())
    expect(getTenant.mock.calls.length).toBeGreaterThan(1)
  })

  it('confirms a landed status change naming the organization and clears it on refresh', async () => {
    const user = userEvent.setup()
    let status: AdminTenant['status'] = 'active'
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () => Promise.resolve(tenantFixture({ name: 'acme', status })),
        setTenantStatus: (input) => {
          status = input.status
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findByText(zhCN.tenants.status.active)

    await disableTenant(user)
    const confirmation = fill(zhCN.tenants.status.disabledSaved, {
      name: 'acme',
    })
    const message = await screen.findByText(confirmation)
    expect(message.closest(`#${TENANT_FEEDBACK_ID}`)).not.toBeNull()

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitForCondition(() => {
      expect(screen.queryByText(confirmation)).toBeNull()
    })
  })

  it('clears a refused write through the page refresh and names the organization', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(tenantFixture({ name: 'acme', status: 'active' })),
        setTenantStatus: () => Promise.reject({ code: 'tenant.conflict' }),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findByText(zhCN.tenants.status.active)

    await disableTenant(user)
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(
      fill(zhCN.tenants.status.failed, {
        name: 'acme',
        reason: zhCN.errors.tenant.conflict,
      }),
    )
    expect(alert.closest(`#${TENANT_FEEDBACK_ID}`)).not.toBeNull()
    const toggle = screen.getByRole('switch', { name: switchName() })
    expect(toggle).toHaveAttribute('aria-invalid', 'true')
    expect(toggle).toHaveAttribute('aria-describedby', TENANT_FEEDBACK_ID)

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitForCondition(() => {
      expect(screen.queryByRole('alert')).toBeNull()
    })
    expect(toggle).not.toHaveAttribute('aria-invalid')
  })

  it('disables the refresh while the status write is in flight', async () => {
    const user = userEvent.setup()
    let settle: (() => void) | undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () => Promise.resolve(tenantFixture({ name: 'acme', status: 'active' })),
        setTenantStatus: () =>
          new Promise<void>((resolve) => {
            settle = resolve
          }),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findByText(zhCN.tenants.status.active)

    const refresh = () => screen.getByRole('button', { name: zhCN.common.refresh })
    expect(refresh()).not.toHaveAttribute('aria-disabled', 'true')

    await disableTenant(user)
    await waitFor(() => {
      expect(refresh()).toHaveAttribute('aria-disabled', 'true')
    })
    expect(refresh()).not.toHaveAttribute('aria-describedby')

    await act(async () => {
      settle?.()
    })
    expect(
      await screen.findByRole('button', { name: zhCN.common.refresh }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('keeps focus on the status switch through an in-flight write and refuses a second activation', async () => {
    const user = userEvent.setup()
    const writes: string[] = []
    let settle: () => void = () => undefined
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(tenantFixture({ name: 'acme', status: 'active' })),
        setTenantStatus: (input) => {
          writes.push(`${input.name}:${input.status}`)
          return new Promise<void>((resolve) => {
            settle = resolve
          })
        },
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findByText(zhCN.tenants.status.active)

    const toggle = screen.getByRole('switch', { name: switchName() })
    await disableTenant(user)

    expect(writes).toEqual(['acme:disabled'])
    expect(toggle).toHaveAttribute('aria-busy', 'true')
    expect(toggle).toHaveAttribute('aria-disabled', 'true')
    expect(toggle).toBeChecked()
    expect(document.activeElement).toBe(toggle)

    await user.click(toggle)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(writes).toEqual(['acme:disabled'])
    expect(toggle).toBeChecked()
    expect(document.activeElement).toBe(toggle)

    await act(async () => {
      settle()
    })
    await waitForCondition(() => expect(toggle).not.toHaveAttribute('aria-busy'))
    expect(document.activeElement).toBe(toggle)
  })

  it('shows the category and owner in the summary with the status switch and no actions card', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({
              name: 'acme',
              display_name: 'Acme',
              owner_display_name: 'Ada Lovelace',
              owner_username: 'ada',
              status: 'active',
            }),
          ),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')

    const summary = screen.getByRole('region', {
      name: zhCN.tenantDetail.summary,
    })
    expect(within(summary).getByText(zhCN.tenantDetail.field.kind)).toBeInTheDocument()
    expect(within(summary).getByText(zhCN.common.tenantKind.business)).toBeInTheDocument()
    expect(within(summary).getByText(zhCN.tenantDetail.field.owner)).toBeInTheDocument()
    expect(within(summary).getByText('Ada Lovelace (ada)')).toBeInTheDocument()
    expect(
      within(summary).getByRole('switch', { name: switchName('acme') }),
    ).toBeInTheDocument()
    expect(screen.queryByText(zhCN.tenants.column.actions)).toBeNull()
  })

  it('shows the landing notice once and drops it on refresh', async () => {
    const user = userEvent.setup()
    setLandingNotice('acme', '已登记组织“Acme”')
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')
    const notice = await screen.findByText('已登记组织“Acme”')
    expect(notice.closest(`#${TENANT_FEEDBACK_ID}`)).not.toBeNull()
    expect(takeLandingNotice('acme')).toBeNull()

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitFor(() => {
      expect(screen.queryByText('已登记组织“Acme”')).toBeNull()
    })
    expect(screen.queryByText('已登记组织“Acme”')).toBeNull()
  })

  it('links back to the roster when given the roster path', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(
      <TenantDetailPage name="acme" parentHref="/admin/tenants" />,
      { operations },
    )
    await screen.findAllByText('Acme')
    expect(
      screen.getByRole('link', { name: zhCN.tenantDetail.back }),
    ).toHaveAttribute(
      'href',
      '/admin/tenants',
    )
  })

  it('renders the permission placeholder with no retry when the read is refused with 403', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () => Promise.reject({ status: 403, code: 'client.http.403' }),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: zhCN.tenantDetail.retry })).toBeNull()
  })

  it('renders the unavailable placeholder with a retry that re-reads a 404', async () => {
    const user = userEvent.setup()
    let calls = 0
    const getTenant = vi.fn(() => {
      calls += 1
      return calls === 1
        ? Promise.reject({ status: 404, code: 'client.http.404' })
        : Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          )
    })
    const operations = createAdminOperations(makeAdminBackend({ getTenant }))
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })

    expect(
      await screen.findByText(zhCN.detail.notFound.title),
    ).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: zhCN.tenantDetail.retry }))
    expect(await screen.findAllByText('Acme')).not.toHaveLength(0)
    expect(getTenant).toHaveBeenCalledTimes(2)
  })

  for (const [placeholder, failure, title] of [
    ['unavailable', { status: 404, code: 'client.http.404' }, zhCN.detail.notFound.title],
    ['retryable error', { status: 500, code: 'client.http.500' }, zhCN.tenantDetail.error.title],
  ] as const) {
    it(`sets the ${placeholder} placeholder in a card`, async () => {
      const operations = createAdminOperations(
        makeAdminBackend({ getTenant: () => Promise.reject(failure) }),
      )
      renderWithProviders(<TenantDetailPage name="acme" />, { operations })
      const heading = await screen.findByText(title)
      expect(heading.closest('.MuiCard-root.MuiPaper-outlined')).not.toBeNull()
    })
  }

  it('replaces the detail with the unavailable placeholder when a refresh answers 404', async () => {
    const user = userEvent.setup()
    let calls = 0
    const getTenant = vi.fn(() => {
      calls += 1
      return calls === 1
        ? Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          )
        : Promise.reject({ status: 404, code: 'client.http.404' })
    })
    const operations = createAdminOperations(makeAdminBackend({ getTenant }))
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')

    await user.click(screen.getByRole('button', { name: zhCN.common.refresh }))
    expect(
      await screen.findByText(zhCN.detail.notFound.title),
    ).toBeInTheDocument()
    expect(screen.queryAllByText('Acme')).toHaveLength(0)
  })

  it('renders the retryable error placeholder when the read fails otherwise', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () => Promise.reject(new Error('boom')),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    expect(await screen.findByText(zhCN.tenantDetail.error.title)).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.tenantDetail.error.description),
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: zhCN.tenantDetail.retry })).toBeInTheDocument()
  })

  it('shows who disabled a disabled tenant', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({
              name: 'acme', display_name: 'Acme',
              status: 'disabled',
              disabled_by: 'account',
            }),
          ),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')
    expect(
      screen.getByText(zhCN.tenantDetail.field.disabledBy),
    ).toBeInTheDocument()
    expect(screen.getByText(zhCN.tenants.disabledBy.account)).toBeInTheDocument()
  })

  it('shows the operator as the source of an operator disable', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({
              name: 'acme', display_name: 'Acme',
              status: 'disabled',
              disabled_by: 'operator',
            }),
          ),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')
    expect(screen.getByText(zhCN.tenants.disabledBy.operator)).toBeInTheDocument()
    expect(screen.queryByText(zhCN.tenants.disabledBy.account)).toBeNull()
  })

  it('reads a disabled row that carries no source as the operator\'s', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(tenantFixture({ name: 'acme', display_name: 'Acme', status: 'disabled' })),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')
    expect(screen.getByText(zhCN.tenants.disabledBy.operator)).toBeInTheDocument()
  })

  it('shows no disable source on a tenant that is not disabled', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () => Promise.resolve(tenantFixture({ name: 'acme', display_name: 'Acme' })),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')
    expect(screen.queryByText(zhCN.tenantDetail.field.disabledBy)).toBeNull()
    expect(screen.queryByText(zhCN.tenants.disabledBy.operator)).toBeNull()
    expect(screen.queryByText(zhCN.tenants.disabledBy.account)).toBeNull()
  })

  it('shows the profile fields and creation time in the summary', async () => {
    const createdAt = '2026-10-15T12:00:00Z'
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({
              name: 'acme-inc',
              display_name: 'Acme Incorporated',
              description: 'A canned organization.',
              contact_email: 'ops@acme.example',
              website: 'https://acme.example',
              owner_display_name: 'Ada Lovelace',
              owner_username: 'ada',
              created_at: createdAt,
            }),
          ),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme-inc" />, { operations })
    await screen.findByText('Acme Incorporated')

    const summary = screen.getByRole('region', {
      name: zhCN.tenantDetail.summary,
    })
    expect(within(summary).getByText('Acme Incorporated')).toBeInTheDocument()
    expect(within(summary).getByText(zhCN.tenantDetail.field.kind)).toBeInTheDocument()
    expect(within(summary).getByText(zhCN.common.tenantKind.business)).toBeInTheDocument()
    expect(within(summary).getByText(zhCN.tenantDetail.field.owner)).toBeInTheDocument()
    expect(within(summary).getByText('Ada Lovelace (ada)')).toBeInTheDocument()
    expect(within(summary).getByText('A canned organization.')).toBeInTheDocument()
    expect(within(summary).getByText('ops@acme.example')).toBeInTheDocument()
    expect(
      within(summary).getByText('https://acme.example'),
    ).toBeInTheDocument()
    expect(
      within(summary).getByText(
        formatInstant(createdAt, 'zh-CN', { timeZone: TEST_TIME_ZONE }),
      ),
    ).toBeInTheDocument()
  })

  it('writes the profile through the profile card and reports it there', async () => {
    const user = userEvent.setup()
    const updates: unknown[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({
              name: 'acme-inc',
              display_name: 'Acme',
              description: 'Old description',
            }),
          ),
        setTenantProfile: (input) => {
          updates.push(input)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme-inc" />, { operations })
    await screen.findByLabelText(zhCN.tenantProfile.field.displayName)

    await user.clear(
      screen.getByLabelText(zhCN.tenantProfile.field.displayName),
    )
    await user.type(
      screen.getByLabelText(zhCN.tenantProfile.field.displayName),
      'New name',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.tenantProfile.form.save }),
    )

    await waitForCondition(() => expect(updates).toHaveLength(1))
    expect(updates[0]).toEqual({
      name: 'acme-inc',
      fields: {
        displayName: 'New name',
        description: 'Old description',
        contactEmail: '',
        website: '',
      },
    })
    expect(
      await screen.findByText(
        zhCN.tenantProfile.form.savedNamed.replace('{{name}}', 'New name'),
      ),
    ).toBeInTheDocument()
  })

  it('keeps the profile draft when the profile save is refused', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme-inc', display_name: '' }),
          ),
        setTenantProfile: () => Promise.reject({ code: 'tenant.conflict' }),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme-inc" />, { operations })
    await screen.findByLabelText(zhCN.tenantProfile.field.displayName)

    const displayName = screen.getByLabelText(
      zhCN.tenantProfile.field.displayName,
    )
    await user.type(displayName, 'Unsaved')
    await user.click(
      screen.getByRole('button', { name: zhCN.tenantProfile.form.save }),
    )

    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.tenant.conflict,
    )
    expect(displayName).toHaveValue('Unsaved')
  })

  it('keeps the profile save control focused and inert while the save is in flight', async () => {
    const user = userEvent.setup()
    let settle: (() => void) | undefined
    const updates: unknown[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme-inc', display_name: 'Acme' }),
          ),
        setTenantProfile: (input) => {
          updates.push(input)
          return new Promise<void>((resolve) => {
            settle = resolve
          })
        },
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme-inc" />, { operations })
    await screen.findByLabelText(zhCN.tenantProfile.field.displayName)

    const save = screen.getByRole('button', {
      name: zhCN.tenantProfile.form.save,
    })
    await user.click(save)
    await waitForCondition(() => expect(updates).toHaveLength(1))

    expect(save).not.toHaveAttribute('disabled')
    expect(save).toHaveAttribute('aria-disabled', 'true')
    expect(save).toHaveAttribute('aria-busy', 'true')
    expect(save).toHaveFocus()

    await user.click(save)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(updates).toHaveLength(1)
    expect(save).toHaveFocus()

    await act(async () => {
      settle?.()
    })
  })

  it('renders a tombstone with a notice and deletion time and no related pages or profile form', async () => {
    const deletedAt = '2026-10-15T12:00:00Z'
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({
              name: 'gone',
              display_name: 'Gone Co',
              status: 'deleted',
              deleted_at: deletedAt,
            }),
          ),
      }),
    )
    renderDetail(
      <TenantDetailPage
        name="gone"
        parentHref="/admin/tenants"
        rootHref="/admin"
        aside={() => <p>Aside gone</p>}
      />,
      { operations },
    )
    await screen.findAllByText('Gone Co')
    const deletedTime = formatInstant(deletedAt, 'zh-CN', {
      timeZone: TEST_TIME_ZONE,
    })
    expect(
      screen.getByText(
        fill(zhCN.tenantDetail.tombstone, {
          name: 'Gone Co',
          time: deletedTime,
        }),
      ),
    ).toBeInTheDocument()
    expect(screen.getByText(zhCN.tenants.status.deleted)).toBeInTheDocument()
    expect(screen.getByText(zhCN.tenantDetail.field.deletedAt)).toBeInTheDocument()
    expect(screen.queryByText(zhCN.tenantDetail.field.disabledBy)).toBeNull()
    expect(screen.queryByText(zhCN.tenants.disabledBy.operator)).toBeNull()
    expect(screen.queryByText(zhCN.tenants.disabledBy.account)).toBeNull()
    expect(screen.queryByText(zhCN.tenants.column.actions)).toBeNull()
    expect(screen.queryByText(zhCN.tenantProfile.form.title)).toBeNull()
    expect(
      screen.queryByRole('button', { name: zhCN.tenantProfile.form.save }),
    ).toBeNull()
    expect(
      screen.queryByRole('heading', { name: zhCN.tenantDetail.related.title }),
    ).toBeNull()
    expect(
      screen.queryByRole('link', { name: zhCN.tenantDetail.related.permissions }),
    ).toBeNull()
    expect(screen.getByText('Aside gone')).toBeInTheDocument()
    expect(
      screen.getByRole('link', { name: zhCN.tenantDetail.back }),
    ).toBeInTheDocument()
  })

  it('clears the page result and status mark when the next status write starts', async () => {
    const user = userEvent.setup()
    const second = deferred<void>()
    let calls = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ),
        setTenantStatus: () => {
          calls += 1
          return calls === 1
            ? Promise.reject({ code: 'tenant.conflict' })
            : second.promise
        },
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findByText(zhCN.tenants.status.active)

    await disableTenant(user)
    const toggle = screen.getByRole('switch', { name: switchName() })
    await waitFor(() => expect(toggle).toHaveAttribute('aria-invalid', 'true'))
    expect(screen.getByRole('alert')).toBeInTheDocument()

    await disableTenant(user)
    expect(document.getElementById(TENANT_FEEDBACK_ID)?.textContent).toBe('')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(toggle).not.toHaveAttribute('aria-invalid')

    await act(async () => {
      second.resolve()
    })
  })

  it('clears the page result and status mark when a deletion starts', async () => {
    const user = userEvent.setup()
    const removed = deferred<void>()
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ),
        setTenantStatus: () => Promise.resolve(),
        deleteTenant: () => removed.promise,
      }),
    )
    attachPermissions(['tenant.manage'])
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')

    await disableTenant(user)
    const toggle = screen.getByRole('switch', { name: switchName() })
    expect(
      await screen.findByText(
        fill(zhCN.tenants.status.disabledSaved, { name: 'acme' }),
      ),
    ).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    )
    await confirmDelete(user)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.getElementById(TENANT_FEEDBACK_ID)?.textContent).toBe('')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(toggle).not.toHaveAttribute('aria-invalid')

    await act(async () => {
      removed.resolve()
    })
  })

  it('puts a lifecycle deletion refusal in the page region and leaves the status switch unmarked', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ),
        deleteTenant: () =>
          Promise.reject({ status: 403, code: 'tenant.protected' }),
      }),
    )
    attachPermissions(['tenant.manage'])
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    )
    await confirmDelete(user)
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(
      fill(zhCN.tenantLifecycle.failedNamed, {
        name: 'acme',
        reason: zhCN.errors.tenant.protected,
      }),
    )
    expect(alert.closest(`#${TENANT_FEEDBACK_ID}`)).not.toBeNull()
    expect(
      screen.getByRole('switch', { name: switchName() }),
    ).not.toHaveAttribute('aria-invalid')
    expect(screen.queryByText(zhCN.tenants.status.rowFailed)).toBeNull()
  })

  it('renders the lifecycle card only with tenant.manage and keeps personal and platform organizations out', async () => {
    const pendingReads: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: (query) =>
          Promise.resolve(
            tenantFixture({
              name: query.name ?? 'acme',
              display_name: query.name === 'personal-alice' ? 'Alice' : query.name === 'system' ? 'Platform' : 'Acme',
              kind: query.name === 'personal-alice' ? 'personal' : 'business',
              system: query.name === 'system',
            }),
          ),
        getPendingTenantOwner: (name) => {
          pendingReads.push(name)
          return Promise.resolve(null)
        },
      }),
    )
    attachPermissions(['tenant.manage'])
    const first = renderWithProviders(
      <TenantDetailPage name="acme" />,
      { operations },
    )
    await screen.findByText(zhCN.tenantLifecycle.sectionTitle)
    expect(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    ).toBeInTheDocument()
    first.unmount()

    for (const name of ['personal-alice', 'system']) {
      const rendered = renderWithProviders(
        <TenantDetailPage name={name} />,
        { operations },
      )
      await screen.findAllByText(name === 'system' ? 'Platform' : 'Alice')
      expect(
        screen.queryByText(zhCN.tenantLifecycle.sectionTitle),
      ).toBeNull()
      expect(
        screen.queryByRole('button', {
          name: fill(zhCN.tenantLifecycle.transferAria, { name }),
        }),
      ).toBeNull()
      rendered.unmount()
    }

    attachPermissions([])
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')
    expect(screen.queryByText(zhCN.tenantLifecycle.sectionTitle)).toBeNull()
    expect(pendingReads).toEqual(['acme'])
  })

  it('shows the pending request on the detail page without re-reading the tenant', async () => {
    const user = userEvent.setup()
    let reads = 0
    let pending: ReturnType<typeof transferFixture> | null = null
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () => {
          reads += 1
          return Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme' }),
          )
        },
        getPendingTenantOwner: () => Promise.resolve(pending),
        listAccounts: () =>
          Promise.resolve({
            accounts: [accountFixture({ id: 'acc-9', display_name: 'Bob' })],
            next_cursor: '',
          }),
        requestTenantOwner: () => {
          pending = transferFixture({
            target_display_name: 'Bob',
            target_username: '',
          })
          return Promise.resolve(pending)
        },
      }),
    )
    attachPermissions(['tenant.manage'])
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await chooseAccount(
      user,
      zhCN.ownershipTransfer.accountLabel,
      'Bob',
      'Bob',
    )
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.ownershipTransfer.submit,
      }),
    )

    expect(
      await screen.findByText(zhCN.tenantLifecycle.transfer.pendingTitle),
    ).toBeInTheDocument()
    expect(reads).toBe(1)
  })

  it('renders no related pages while a tombstone read is in flight', async () => {
    const pending = deferred<AdminTenant>()
    const operations = createAdminOperations(
      makeAdminBackend({ getTenant: () => pending.promise }),
    )
    renderDetail(
      <TenantDetailPage name="gone" rootHref="/admin" />,
      { operations },
    )
    expect(
      screen.queryByRole('heading', { name: zhCN.tenantDetail.related.title }),
    ).toBeNull()
    pending.resolve(
      tenantFixture({
        name: 'gone',
        display_name: 'Gone Co',
        status: 'deleted',
        deleted_at: '2026-10-15T12:00:00Z',
      }),
    )
    await screen.findAllByText('Gone Co')
    expect(
      screen.queryByRole('heading', { name: zhCN.tenantDetail.related.title }),
    ).toBeNull()
  })

  it.each([
    { label: 'failed', error: new Error('boom') },
    { label: 'not found', error: { status: 404, code: 'client.http.404' } },
  ])('renders no related pages when the read $label', async ({ error }) => {
    const operations = createAdminOperations(
      makeAdminBackend({ getTenant: () => Promise.reject(error) }),
    )
    renderDetail(
      <TenantDetailPage name="acme" rootHref="/admin" />,
      { operations },
    )
    await screen.findByText(
      error instanceof Error
        ? zhCN.tenantDetail.error.title
        : zhCN.detail.notFound.title,
    )
    expect(
      screen.queryByRole('heading', { name: zhCN.tenantDetail.related.title }),
    ).toBeNull()
  })

  it('keeps the delete confirmation after the detail settles into a tombstone', async () => {
    const user = userEvent.setup()
    let status: AdminTenant['status'] = 'active'
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status }),
          ),
        deleteTenant: () => {
          status = 'deleted'
          return Promise.resolve()
        },
      }),
    )
    attachPermissions(['tenant.manage'])
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    )
    await confirmDelete(user)

    const confirmation = fill(zhCN.tenantLifecycle.deleteConfirm.success, {
      name: 'acme',
    })
    expect(await screen.findByText(confirmation)).toBeInTheDocument()
    expect(
      await screen.findByText(zhCN.tenants.status.deleted),
    ).toBeInTheDocument()
    expect(screen.queryByText(zhCN.tenantLifecycle.sectionTitle)).toBeNull()
    expect(screen.getByText(confirmation)).toBeInTheDocument()
    expect(
      screen.getByRole('heading', { name: zhCN.tenantDetail.summary }),
    ).toHaveFocus()
  })

  it('has no axe violations', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<TenantDetailPage name="acme" />, { operations })
    await screen.findAllByText('Acme')
    await expectNoAxeViolations()
  })
})
