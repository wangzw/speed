// jsdom cannot measure layout or tell a natively disabled control from an
// aria-disabled one, so these cases run in Chromium.
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import Box from '@mui/material/Box'
import { useTheme } from '@mui/material/styles'
import { page } from 'vitest/browser'
import { attachSession } from '@speed/auth-core'
import { TenantDetailPage } from './TenantDetailPage.js'
import { AdminRouteTableProvider } from './internal/route-table.js'
import type { AdminTenant } from './operations.js'
import type { AdminRoute } from './route.js'
import { renderWithProviders } from '../test-utils/render.js'
import { expectSubmitAtContentEdge } from '../test-utils/form-actions.js'
import {
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
  transferFixture,
} from '../test-utils/operations.js'
import {
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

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

function text(
  template: string,
  values: Record<string, string>,
): string {
  return template.replace(/\{\{(\w+)\}\}/g, (match, key: string) =>
    values[key] ?? match,
  )
}

function switchName(name = 'acme'): string {
  return text(zhCN.tenants.status.switchAria, { name })
}

function textRectOf(element: Element): DOMRect {
  const range = document.createRange()
  range.selectNodeContents(element)
  return range.getBoundingClientRect()
}

async function confirmDelete(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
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

describe('TenantDetailPage status write focus in Chromium', () => {
  it('keeps focus on the status switch while the write is in flight', async () => {
    await page.viewport(1200, 900)
    const settled = deferred<void>()
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(tenantFixture({ name: 'acme', status: 'active' })),
        setTenantStatus: () => settled.promise,
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, {
      operations,
      language: 'zh-CN',
    })
    const user = userEvent.setup()
    await screen.findByText(zhCN.tenants.status.active)

    const toggle = screen.getByRole('switch', { name: switchName('acme') })
    await user.click(toggle)
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.tenants.status.disableConfirm,
      }),
    )

    await waitFor(() => expect(toggle).toHaveAttribute('aria-busy', 'true'))
    expect(document.activeElement).toBe(toggle)
    expect(toggle).toHaveAttribute('aria-disabled', 'true')
    expect(toggle).toBeChecked()

    await act(async () => {
      settled.resolve()
    })
    await waitFor(() => expect(toggle).not.toHaveAttribute('aria-busy'))
    expect(document.activeElement).toBe(toggle)
  })
})

describe('TenantDetailPage layout in Chromium', () => {
  for (const viewport of [
    { width: 1512, height: 982 },
    { width: 390, height: 844 },
  ] as const) {
    it(`keeps the side column and the main column apart at ${viewport.width}x${viewport.height}`, async () => {
      await page.viewport(viewport.width, viewport.height)
      const operations = createAdminOperations(
        makeAdminBackend({
          getTenant: () =>
            Promise.resolve(
              tenantFixture({ name: 'acme', display_name: 'Acme' }),
            ),
        }),
      )
      renderWithProviders(
        <TenantDetailPage
          name="acme"
          parentHref="/admin/tenants"
          aside={() => <p>Aside acme</p>}
        />,
        { operations, language: 'zh-CN' },
      )
      await screen.findAllByText('Acme')
      const summary = screen.getByRole('region', {
        name: zhCN.tenantDetail.summary,
      })
      const aside = screen.getByRole('complementary')
      const a = summary.getBoundingClientRect()
      const b = aside.getBoundingClientRect()
      const overlaps =
        a.left < b.right &&
        b.left < a.right &&
        a.top < b.bottom &&
        b.top < a.bottom
      expect(overlaps).toBe(false)
    })
  }

  it('puts the summary status text and its switch on one line at 1512x982', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, {
      operations,
      language: 'zh-CN',
    })
    await screen.findAllByText('Acme')
    const summary = screen.getByRole('region', {
      name: zhCN.tenantDetail.summary,
    })
    const statusText = within(summary).getByText(zhCN.tenants.status.active)
    const toggle = within(summary).getByRole('switch', {
      name: switchName('acme'),
    })
    const textRect = statusText.getBoundingClientRect()
    const toggleRect = toggle.getBoundingClientRect()
    const textCenter = textRect.top + textRect.height / 2
    const toggleCenter = toggleRect.top + toggleRect.height / 2
    expect(Math.abs(textCenter - toggleCenter)).toBeLessThanOrEqual(4)
    const label = within(summary).getByText(zhCN.tenantDetail.field.status)
    const labelRect = textRectOf(label)
    const statusTextRect = textRectOf(statusText)
    expect(
      Math.abs(
        labelRect.top +
          labelRect.height / 2 -
          (statusTextRect.top + statusTextRect.height / 2),
      ),
    ).toBeLessThanOrEqual(2)
  })

  it('centres the summary status label with the status text at 390x844', async () => {
    await page.viewport(390, 844)
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ),
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, {
      operations,
      language: 'zh-CN',
    })
    await screen.findAllByText('Acme')
    const summary = screen.getByRole('region', {
      name: zhCN.tenantDetail.summary,
    })
    const label = within(summary).getByText(zhCN.tenantDetail.field.status)
    const statusText = within(summary).getByText(zhCN.tenants.status.active)
    const labelRect = textRectOf(label)
    const textRect = textRectOf(statusText)
    expect(
      Math.abs(
        labelRect.top +
          labelRect.height / 2 -
          (textRect.top + textRect.height / 2),
      ),
    ).toBeLessThanOrEqual(2)
  })
})

const RELATED_ROUTES: readonly AdminRoute[] = [
  { id: 'permissions', path: '/admin/permissions', view: () => null },
  { id: 'invitations', path: '/admin/invitations', view: () => null },
]

function SpacingProbe() {
  const theme = useTheme()
  return (
    <Box
      data-testid="spacing-probe"
      sx={{ height: theme.spacing(3), position: 'absolute', visibility: 'hidden' }}
    />
  )
}

async function renderOperatorDetail(): Promise<void> {
  attachSession(
    createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: { system: ['tenant.manage'], tenant: null },
    }),
  )
  const operations = createAdminOperations(
    makeAdminBackend({
      getTenant: () =>
        Promise.resolve(
          tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
        ),
    }),
  )
  renderWithProviders(
    <AdminRouteTableProvider routes={RELATED_ROUTES}>
      <SpacingProbe />
      <TenantDetailPage name="acme" parentHref="/admin/tenants" rootHref="/admin" />
    </AdminRouteTableProvider>,
    { operations, language: 'zh-CN' },
  )
  await screen.findAllByText('Acme')
  await document.fonts.ready
}

describe('TenantDetailPage card spacing in Chromium', () => {
  it('separates each stacked card from the next by the theme spacing at 390x844', async () => {
    await page.viewport(390, 844)
    await renderOperatorDetail()
    const step = parseFloat(
      getComputedStyle(screen.getByTestId('spacing-probe')).height,
    )
    expect(step).toBeGreaterThan(0)
    const names = [
      zhCN.tenantDetail.summary,
      zhCN.tenantLifecycle.sectionTitle,
      zhCN.tenantProfile.form.title,
      zhCN.tenantDetail.related.title,
    ]
    const cards = names.map((name) => screen.getByRole('region', { name }))
    for (let i = 0; i < cards.length - 1; i += 1) {
      const gap =
        cards[i + 1]!.getBoundingClientRect().top -
        cards[i]!.getBoundingClientRect().bottom
      expect(
        Math.abs(gap - step),
        `the gap from ${names[i]} to ${names[i + 1]} is ${gap}px`,
      ).toBeLessThanOrEqual(0.5)
    }
  })
})

describe('TenantDetailPage profile save placement in Chromium', () => {
  for (const viewport of [
    { width: 1512, height: 982 },
    { width: 390, height: 844 },
  ] as const) {
    it(`ends the profile save control on the form's right edge at ${viewport.width}x${viewport.height}`, async () => {
      await page.viewport(viewport.width, viewport.height)
      await renderOperatorDetail()
      const form = within(
        screen.getByRole('region', { name: zhCN.tenantProfile.form.title }),
      )
        .getByRole('button', { name: zhCN.tenantProfile.form.save })
        .closest('form')
      expect(form).not.toBeNull()
      expectSubmitAtContentEdge(form!)
    })
  }
})

describe('TenantDetailPage lifecycle focus in Chromium', () => {
  it('lands focus on the summary heading when a deletion withdraws the lifecycle card', async () => {
    await page.viewport(1200, 900)
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: ['tenant.manage'], tenant: null },
      }),
    )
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
    renderWithProviders(<TenantDetailPage name="acme" />, {
      operations,
      language: 'zh-CN',
    })
    const user = userEvent.setup()
    await screen.findAllByText('Acme')

    await user.click(
      screen.getByRole('button', {
        name: text(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    )
    await confirmDelete(user, 'acme')

    expect(
      await screen.findByText(zhCN.tenants.status.deleted),
    ).toBeInTheDocument()
    const summary = screen.getByRole('heading', {
      name: zhCN.tenantDetail.summary,
    })
    await waitFor(() => expect(summary).toHaveFocus())
  })

  it('lands focus on the lifecycle group when the pending request is cancelled', async () => {
    await page.viewport(1200, 900)
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        permissionSets: { system: ['tenant.manage'], tenant: null },
      }),
    )
    let pending: ReturnType<typeof transferFixture> | null = transferFixture({
      target_display_name: 'Ada Lovelace',
      target_username: 'ada',
    })
    const operations = createAdminOperations(
      makeAdminBackend({
        getTenant: () =>
          Promise.resolve(
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ),
        getPendingTenantOwner: () => Promise.resolve(pending),
        cancelTenantOwner: () => {
          pending = null
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantDetailPage name="acme" />, {
      operations,
      language: 'zh-CN',
    })
    const user = userEvent.setup()
    await screen.findAllByText('Acme')

    await user.click(
      await screen.findByRole('button', {
        name: zhCN.tenantLifecycle.transfer.pendingCancel,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.tenantLifecycle.transfer.pendingCancelTitle,
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.tenantLifecycle.transfer.pendingCancel,
      }),
    )

    await waitFor(() =>
      expect(
        screen.queryByText(zhCN.tenantLifecycle.transfer.pendingTitle),
      ).toBeNull(),
    )
    const group = await screen.findByRole('group', {
      name: zhCN.tenantLifecycle.sectionTitle,
    })
    await waitFor(() => expect(group).toHaveFocus())
    expect(document.activeElement).toBe(group)
  })
})
