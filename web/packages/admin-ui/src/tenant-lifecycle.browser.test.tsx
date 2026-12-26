import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useTheme } from '@mui/material/styles'
import { page } from 'vitest/browser'
import { attachSession } from '@speed/auth-core'
import { TenantRosterPage } from './TenantRosterPage.js'
import { TenantLifecycleMenu } from './internal/tenant-lifecycle.js'
import { renderWithProviders } from '../test-utils/render.js'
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
import { chooseAccount } from '../test-utils/account-selector.js'
import { expectNoHorizontalOverflow } from '../test-utils/browser-overflow.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const TOLERANCE = 1

function ThemeProbe() {
  const theme = useTheme()
  return (
    <div
      data-testid="theme-probe"
      data-mode={theme.palette.mode}
      style={{ backgroundColor: theme.palette.background.default }}
    />
  )
}

function ErrorProbe() {
  const theme = useTheme()
  return (
    <div
      data-testid="error-probe"
      style={{
        color:
          theme.palette.mode === 'dark'
            ? theme.palette.error.dark
            : theme.palette.error.main,
      }}
    />
  )
}

function text(
  template: string,
  values: Record<string, string>,
): string {
  return template.replace(/\{\{(\w+)\}\}/g, (match, key: string) =>
    values[key] ?? match,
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

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => resolve())
  })
}

function describeActiveElement(): string {
  const active = document.activeElement
  if (active === null) {
    return 'null'
  }
  const label = active.getAttribute('aria-label')
  const textContent = (active.textContent ?? '').replace(/\s+/g, ' ').trim()
  return [active.tagName.toLowerCase(), label, textContent]
    .filter((part) => part !== null && part !== '')
    .join(' ')
}

const WALK_CONTROL_SELECTOR =
  'a[href], button, input, select, textarea, [tabindex]'

/** Presses `keys` through one full cycle of `root`'s controls, failing at
 * the first step that lands focus outside `root`. */
async function walkFocusTrap(root: HTMLElement, keys: string): Promise<void> {
  const controls = [
    ...root.querySelectorAll<HTMLElement>(WALK_CONTROL_SELECTOR),
  ].filter(
    (control) =>
      control.tabIndex >= 0 &&
      !control.hasAttribute('disabled') &&
      control.getClientRects().length > 0,
  )
  expect(controls.length).toBeGreaterThan(0)
  expect(
    document.activeElement instanceof HTMLElement
      && root.contains(document.activeElement),
    `focus should start inside the dialog; document.activeElement is ${describeActiveElement()}`,
  ).toBe(true)
  for (let step = 0; step <= controls.length; step += 1) {
    await userEvent.keyboard(keys)
    const active = document.activeElement
    expect(
      active instanceof HTMLElement && root.contains(active),
      `step ${step} of the ${keys} walk left the dialog; document.activeElement is ${describeActiveElement()}`,
    ).toBe(true)
  }
}

/** Confirm once in the open dialog. */
async function confirmOnce(
  user: ReturnType<typeof userEvent.setup>,
  confirmLabel: string,
): Promise<void> {
  const dialog = await screen.findByRole('dialog')
  await user.click(within(dialog).getByRole('button', { name: confirmLabel }))
}

const TENANT = tenantFixture({
  name: 'acme',
  display_name: 'Acme Corporation',
  status: 'active',
})

beforeEach(() => {
  attachSession(
    createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: {
        system: ['tenant.manage'],
        tenant: ['authn.membership.manage'],
      },
    }),
  )
})

describe('tenant lifecycle geometry in Chromium', () => {
  for (const mode of ['light', 'dark'] as const) {
    it(`keeps the transfer dialog and delete confirmation inside the ${mode} viewport`, async () => {
      await page.viewport(1512, 861)
      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve([TENANT]),
          listMembers: () =>
            Promise.resolve({
              members: [
                {
                  tenant: 'acme',
                  account: 'acc-2',
                  display_name: 'Ada Lovelace',
                  username: '',
                  active: true,
                  joined_at: '2026-01-01T00:00:00Z',
                  roles: [],
                  source: 'admin',
                  sso_exempt: false,
                },
              ],
              next_cursor: '',
            }),
        }),
      )
      renderWithProviders(
        <>
          <ThemeProbe />
          <TenantRosterPage />
        </>,
        { operations, language: 'zh-CN', defaultMode: mode },
      )
      const user = userEvent.setup()
      await screen.findByText('Acme Corporation')

      const probe = screen.getByTestId('theme-probe')
      expect(probe.dataset.mode).toBe(mode)
      if (mode === 'dark') {
        const surface = getComputedStyle(probe).backgroundColor
        const channels = surface.match(/\d+/g)?.map(Number) ?? []
        expect(channels).toHaveLength(3)
        expect(
          Math.max(...channels),
          `the dark surface is not dark (${surface})`,
        ).toBeLessThan(128)
      }

      await user.click(
        screen.getByRole('button', {
          name: text(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
        }),
      )
      const transfer = await screen.findByRole('dialog')
      await within(transfer).findByRole('combobox', {
        name: zhCN.tenantLifecycle.transfer.memberLabel,
      })
      expectInsideViewport(transfer)
      await expectNoHorizontalOverflow()
      await user.click(
        within(transfer).getByRole('button', { name: zhCN.common.cancel }),
      )
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

      await user.click(
        screen.getByRole('button', {
          name: text(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
        }),
      )
      const confirm = await screen.findByRole('dialog')
      expectInsideViewport(confirm)
      expect(
        within(confirm).getByText(zhCN.organizationDelete.message),
      ).toBeInTheDocument()
      await expectNoHorizontalOverflow()
      await user.click(
        within(confirm).getByRole('button', { name: zhCN.common.cancel }),
      )
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    })
  }
})

describe('tenant lifecycle write focus in Chromium', () => {
  it('keeps focus on the transfer submit while the request is in flight', async () => {
    await page.viewport(1200, 900)
    const written = deferred<ReturnType<typeof transferFixture>>()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve([TENANT]),
        listMembers: () =>
          Promise.resolve({
            members: [
              {
                tenant: 'acme',
                account: 'acc-2',
                display_name: 'Ada Lovelace',
                username: 'ada',
                active: true,
                joined_at: '2026-01-01T00:00:00Z',
                roles: [],
                source: 'admin',
                sso_exempt: false,
              },
            ],
            next_cursor: '',
          }),
        requestTenantOwner: () => written.promise,
      }),
    )
    renderWithProviders(<TenantRosterPage />, {
      operations,
      language: 'zh-CN',
    })
    const user = userEvent.setup()
    await screen.findByText('Acme Corporation')

    await user.click(
      screen.getByRole('button', {
        name: text(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await chooseAccount(
      user,
      zhCN.tenantLifecycle.transfer.memberLabel,
      'Ada',
      'Ada Lovelace (ada)',
    )
    const submit = within(dialog).getByRole('button', {
      name: zhCN.tenantLifecycle.transfer.submit,
    })
    await user.click(submit)

    await waitFor(() => expect(submit).toHaveAttribute('aria-busy', 'true'))
    await nextFrame()
    expect(
      submit,
      `focus while the request is in flight; document.activeElement is ${describeActiveElement()}`,
    ).toHaveFocus()

    written.resolve(transferFixture())
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('returns focus to the transfer trigger after the dialog closes with Escape', async () => {
    await page.viewport(1200, 900)
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve([TENANT]),
        listMembers: () =>
          Promise.resolve({
            members: [
              {
                tenant: 'acme',
                account: 'acc-2',
                display_name: 'Ada Lovelace',
                username: 'ada',
                active: true,
                joined_at: '2026-01-01T00:00:00Z',
                roles: [],
                source: 'admin',
                sso_exempt: false,
              },
            ],
            next_cursor: '',
          }),
      }),
    )
    const { container } = renderWithProviders(<TenantRosterPage />, {
      operations,
      language: 'zh-CN',
    })
    const user = userEvent.setup()
    await screen.findByText('Acme Corporation')

    const trigger = screen.getByRole('button', {
      name: text(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
    })
    trigger.focus()
    await user.keyboard('{Enter}')
    await screen.findByRole('dialog')
    expect(container).toHaveAttribute('inert')

    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(container).not.toHaveAttribute('inert')
  })

  it('marks the page inert and holds the Tab cycle inside the transfer dialog', async () => {
    await page.viewport(1200, 900)
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve([TENANT]),
        listMembers: () =>
          Promise.resolve({
            members: [
              {
                tenant: 'acme',
                account: 'acc-2',
                display_name: 'Ada Lovelace',
                username: 'ada',
                active: true,
                joined_at: '2026-01-01T00:00:00Z',
                roles: [],
                source: 'admin',
                sso_exempt: false,
              },
            ],
            next_cursor: '',
          }),
      }),
    )
    const { container } = renderWithProviders(<TenantRosterPage />, {
      operations,
      language: 'zh-CN',
    })
    const user = userEvent.setup()
    await screen.findByText('Acme Corporation')

    const trigger = screen.getByRole('button', {
      name: text(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
    })
    trigger.focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByRole('combobox', {
      name: zhCN.tenantLifecycle.transfer.memberLabel,
    })

    await waitFor(() => expect(container).toHaveAttribute('inert'))
    const root = dialog.closest('.MuiModal-root')
    expect(root).not.toBeNull()
    expect(root).not.toHaveAttribute('inert')
    await waitFor(() =>
      expect(dialog.contains(document.activeElement)).toBe(true),
    )

    await walkFocusTrap(dialog, '{Tab}')
    await walkFocusTrap(dialog, '{Shift>}{Tab}{/Shift}')
  })

  it('lands focus on the next row\'s delete control when a row is deleted', async () => {
    await page.viewport(1200, 900)
    let tenants = [
      tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
      tenantFixture({ name: 'bravo', display_name: 'Bravo', status: 'active' }),
      tenantFixture({ name: 'charlie', display_name: 'Charlie', status: 'active' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(tenants),
        deleteTenant: (input) => {
          tenants = tenants.filter((tenant) => tenant.name !== input.name)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, {
      operations,
      language: 'zh-CN',
    })
    const user = userEvent.setup()
    await screen.findByText('Bravo')

    await user.click(
      screen.getByRole('button', {
        name: text(zhCN.tenantLifecycle.deleteAria, { name: 'bravo' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.type(
      within(dialog).getByLabelText(
        zhCN.organizationDelete.nameLabel,
      ),
      'bravo',
    )
    await confirmOnce(user, zhCN.organizationDelete.confirmLabel)

    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull())
    const next = screen.getByRole('button', {
      name: text(zhCN.tenantLifecycle.deleteAria, { name: 'charlie' }),
    })
    await waitFor(() => expect(next).toHaveFocus())
    expect(document.activeElement).toBe(next)
  })

  it('lands focus on the lifecycle group when the pending request is cancelled', async () => {
    await page.viewport(1200, 900)
    let pending: ReturnType<typeof transferFixture> | null = transferFixture({
      target_display_name: 'Ada Lovelace',
      target_username: 'ada',
    })
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve([TENANT]),
        getPendingTenantOwner: () => Promise.resolve(pending),
        cancelTenantOwner: () => {
          pending = null
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, {
      operations,
      language: 'zh-CN',
    })
    const user = userEvent.setup()
    await screen.findByText('Acme Corporation')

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
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const group = await screen.findByRole('group', {
      name: zhCN.tenantLifecycle.sectionTitle,
    })
    await waitFor(() => expect(group).toHaveFocus())
    expect(document.activeElement).toBe(group)
  })
})

describe('tenant lifecycle menu danger tone in Chromium', () => {
  it('attaches the danger tone to the delete entry', async () => {
    await page.viewport(1200, 900)
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve([TENANT]) }),
    )
    renderWithProviders(
      <>
        <ErrorProbe />
        <TenantLifecycleMenu tenant={TENANT} onSuccess={() => undefined} onFailure={() => undefined} />
      </>,
      { operations, language: 'zh-CN' },
    )
    const user = userEvent.setup()
    const trigger = screen.getByRole('button', {
      name: text(zhCN.tenants.actionsAria, { name: 'acme' }),
    })
    trigger.focus()
    await user.keyboard('{Enter}')
    const transfer = await screen.findByRole('menuitem', {
      name: zhCN.tenantLifecycle.transferLabel,
    })
    const remove = screen.getByRole('menuitem', {
      name: zhCN.tenantLifecycle.deleteLabel,
    })
    expect(transfer.querySelector('svg')).toBeNull()
    expect(getComputedStyle(remove).color).toBe(
      getComputedStyle(transfer).color,
    )
    const icon = remove.querySelector('svg')
    expect(icon).not.toBeNull()
    const probe = screen.getByTestId('error-probe')
    expect(getComputedStyle(icon as SVGElement).color).toBe(
      getComputedStyle(probe).color,
    )
  })
})

function expectInsideViewport(dialog: HTMLElement): void {
  const rect = dialog.getBoundingClientRect()
  expect(rect.left).toBeGreaterThanOrEqual(-TOLERANCE)
  expect(rect.top).toBeGreaterThanOrEqual(-TOLERANCE)
  expect(rect.right).toBeLessThanOrEqual(window.innerWidth + TOLERANCE)
  expect(rect.bottom).toBeLessThanOrEqual(window.innerHeight + TOLERANCE)
  expect(rect.width).toBeGreaterThan(0)
  expect(rect.height).toBeGreaterThan(0)
}
