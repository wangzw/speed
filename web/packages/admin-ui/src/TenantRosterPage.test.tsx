import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { attachSession } from '@speed/auth-core'
import { mockMatchMedia } from '@speed/test-utils/matchMedia'
import { formatInstant } from '@speed/i18n'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import { hasCoarsePointerTouchTarget } from '@speed/test-utils/emitted-css'
import { TenantRosterPage } from './TenantRosterPage.js'
import type { AdminTenant } from './operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import { containerMaxWidthOf } from '../test-utils/container-visibility.js'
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
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { fill } from '../test-utils/accounts-page.js'
import { chooseAccount } from '../test-utils/account-selector.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const PAGE_FEEDBACK_ID = 'tenants-write-feedback'

function switchName(name: string): string {
  return fill(zhCN.tenants.status.switchAria, { name })
}

function actionsName(name: string): string {
  return fill(zhCN.tenants.actionsAria, { name })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function rowOf(shown: string): HTMLElement {
  const row = screen.getByText(shown).closest('tr')
  if (row === null) {
    throw new Error(`no row for ${shown}`)
  }
  return row
}

async function disableTenant(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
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

async function openMenu(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
): Promise<void> {
  await user.click(screen.getByRole('button', { name: actionsName(name) }))
}

async function deleteTenant(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
): Promise<void> {
  await openMenu(user, name)
  await user.click(
    await screen.findByRole('menuitem', {
      name: zhCN.tenantLifecycle.deleteLabel,
    }),
  )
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

beforeEach(() => {
  attachSession(
    createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: { system: ['tenant.manage'], tenant: null },
    }),
  )
})

afterEach(() => {
  attachSession(createStepUpSession(AUTHENTICATED_SNAPSHOT))
  delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
})

describe('TenantRosterPage', () => {
  it('renders the settled empty state when the roster answers no tenants', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<TenantRosterPage />, { operations })
    expect(await screen.findByText(zhCN.tenants.empty.title)).toBeInTheDocument()
  })

  it('lists the roster columns in order with kind and owner values', async () => {
    const tenants: AdminTenant[] = [
      tenantFixture({
        name: 'acme',
        display_name: 'Acme',
        kind: 'business',
        owner_display_name: 'Ada Lovelace',
        owner_username: 'ada',
        status: 'active',
      }),
      tenantFixture({
        name: 'alice',
        display_name: 'Alice',
        kind: 'personal',
        owner_display_name: '',
        owner_username: '',
        status: 'active',
      }),
      tenantFixture({
        name: 'system',
        display_name: 'System',
        system: true,
        owner_display_name: '',
        owner_username: '',
        status: 'active',
      }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve(tenants) }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    expect(
      screen.getAllByRole('columnheader').map((cell) => cell.textContent),
    ).toEqual([
      zhCN.tenantProfile.field.displayName,
      zhCN.tenants.column.name,
      zhCN.tenants.column.kind,
      zhCN.tenants.column.owner,
      zhCN.tenants.column.status,
      zhCN.tenants.column.actions,
    ])
    expect(within(rowOf('Acme')).getByText(zhCN.common.tenantKind.business)).toBeInTheDocument()
    expect(within(rowOf('Acme')).getByText('Ada Lovelace (ada)')).toBeInTheDocument()
    expect(within(rowOf('Alice')).getByText(zhCN.common.tenantKind.personal)).toBeInTheDocument()
    expect(within(rowOf('Alice')).getByText(zhCN.common.emptyValue)).toBeInTheDocument()
    expect(within(rowOf('System')).getByText(zhCN.common.tenantKind.platform)).toBeInTheDocument()
    expect(screen.getAllByText(zhCN.tenants.status.active)).toHaveLength(3)
  })

  it('hides the switch and the actions menu on platform, personal and tombstone rows', async () => {
    const tenants: AdminTenant[] = [
      tenantFixture({ name: 'system', display_name: 'System', system: true }),
      tenantFixture({ name: 'alice', display_name: 'Alice', kind: 'personal' }),
      tenantFixture({
        name: 'gone',
        display_name: 'Gone Co',
        status: 'deleted',
        deleted_at: '2026-10-15T12:00:00Z',
      }),
      tenantFixture({ name: 'acme', display_name: 'Acme' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve(tenants) }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    for (const [shown, name] of [
      ['System', 'system'],
      ['Alice', 'alice'],
      ['Gone Co', 'gone'],
    ] as const) {
      const row = rowOf(shown)
      expect(within(row).queryByRole('switch')).toBeNull()
      expect(
        within(row).queryByRole('button', { name: actionsName(name) }),
      ).toBeNull()
    }
    const business = rowOf('Acme')
    expect(
      within(business).getByRole('switch', { name: switchName('acme') }),
    ).toBeInTheDocument()
    expect(
      within(business).getByRole('button', { name: actionsName('acme') }),
    ).toBeInTheDocument()
  })

  it('asks once before disabling, sends nothing on cancel, and disables on confirm', async () => {
    const user = userEvent.setup()
    const writes: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([tenantFixture({ name: 'acme', display_name: 'Acme' })]),
        setTenantStatus: (input) => {
          writes.push(`${input.name}:${input.status}`)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    await user.click(
      screen.getByRole('switch', { name: switchName('acme') }),
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByRole('heading', {
        name: fill(zhCN.tenants.status.disableTitle, { name: 'acme' }),
      }),
    ).toBeInTheDocument()
    expect(dialog).toHaveAccessibleDescription(
      fill(zhCN.tenants.status.disableMessage, { name: 'acme' }),
    )
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(writes).toEqual([])

    await disableTenant(user, 'acme')
    await waitFor(() => {
      expect(writes).toEqual(['acme:disabled'])
    })
    expect(
      await screen.findByText(
        fill(zhCN.tenants.status.disabledSaved, { name: 'acme' }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(fill(zhCN.tenants.status.disabledSaved, { name: 'acme' }))
        .closest(`#${PAGE_FEEDBACK_ID}`),
    ).not.toBeNull()
  })

  it('enables without confirmation and lands the named confirmation in the page region', async () => {
    const user = userEvent.setup()
    const writes: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({
              name: 'old',
              display_name: 'Old Co',
              status: 'disabled',
              disabled_by: 'operator',
            }),
          ]),
        setTenantStatus: (input) => {
          writes.push(`${input.name}:${input.status}`)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Old Co')
    expect(screen.getByText(zhCN.tenants.disabledBy.operator)).toBeInTheDocument()

    await user.click(screen.getByRole('switch', { name: switchName('old') }))
    expect(screen.queryByRole('dialog')).toBeNull()
    await waitFor(() => {
      expect(writes).toEqual(['old:active'])
    })
    const confirmation = fill(zhCN.tenants.status.enabledSaved, {
      name: 'old',
    })
    const message = await screen.findByText(confirmation)
    expect(message.closest(`#${PAGE_FEEDBACK_ID}`)).not.toBeNull()
    expect(rowOf('Old Co')).not.toHaveTextContent(confirmation)
  })

  it('puts a status refusal in the page region, names the organization and marks only that row', async () => {
    mockMatchMedia(true)
    const scrollIntoView = vi.fn()
    Object.defineProperty(Element.prototype, 'scrollIntoView', {
      configurable: true,
      writable: true,
      value: scrollIntoView,
    })
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme' }),
            tenantFixture({ name: 'globex', display_name: 'Globex' }),
          ]),
        setTenantStatus: () =>
          Promise.reject({ code: 'tenant.bad_request' }),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    await disableTenant(user, 'acme')
    const acmeSwitch = screen.getByRole('switch', { name: switchName('acme') })
    const globexSwitch = screen.getByRole('switch', {
      name: switchName('globex'),
    })
    await waitFor(() => {
      expect(acmeSwitch).toHaveAttribute('aria-invalid', 'true')
    })
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(
      fill(zhCN.tenants.status.failed, {
        name: 'acme',
        reason: zhCN.errors.tenant.bad_request,
      }),
    )
    expect(alert.closest(`#${PAGE_FEEDBACK_ID}`)).not.toBeNull()
    expect(acmeSwitch).toHaveAttribute('aria-describedby', PAGE_FEEDBACK_ID)
    expect(globexSwitch).not.toHaveAttribute('aria-invalid')
    expect(globexSwitch).not.toHaveAttribute('aria-describedby')
    expect(screen.getAllByText(zhCN.tenants.status.rowFailed)).toHaveLength(1)
    expect(rowOf('Acme')).toHaveTextContent(zhCN.tenants.status.rowFailed)
    expect(rowOf('Globex')).not.toHaveTextContent(zhCN.tenants.status.rowFailed)
    expect(rowOf('Acme')).not.toHaveTextContent(zhCN.errors.tenant.bad_request)
    expect(scrollIntoView).toHaveBeenCalledWith({
      behavior: 'auto',
      block: 'center',
    })

    await disableTenant(user, 'globex')
    await waitFor(() => {
      expect(globexSwitch).toHaveAttribute('aria-invalid', 'true')
    })
    expect(acmeSwitch).not.toHaveAttribute('aria-invalid')
    expect(screen.getAllByText(zhCN.tenants.status.rowFailed)).toHaveLength(1)
    expect(rowOf('Globex')).toHaveTextContent(zhCN.tenants.status.rowFailed)
  })

  it('shows the pending transfer tag linking to the detail page', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([tenantFixture({ name: 'acme', display_name: 'Acme' })]),
        getPendingTenantOwner: () => Promise.resolve(transferFixture()),
      }),
    )
    const { unmount } = renderWithProviders(
      <TenantRosterPage basePath="/admin/tenants" />,
      { operations },
    )
    await screen.findByText('Acme')
    expect(
      await screen.findByRole('link', { name: zhCN.tenants.pendingTransfer }),
    ).toHaveAttribute('href', '/admin/tenants/acme')
    expect(
      screen.queryByRole('button', { name: zhCN.tenantLifecycle.transfer.pendingCancel }),
    ).toBeNull()
    unmount()

    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')
    expect(
      await screen.findByText(zhCN.tenants.pendingTransfer),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: zhCN.tenants.pendingTransfer }),
    ).toBeNull()
  })

  it('transfers through the row menu without re-reading the roster', async () => {
    const user = userEvent.setup()
    let reads = 0
    const writes: Array<{ name: string; account: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => {
          reads += 1
          return Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme' }),
          ])
        },
        listAccounts: () =>
          Promise.resolve({
            accounts: [
              {
                id: 'acc-9',
                kind: 'user',
                status: 'active',
                tenant: '',
                display_name: 'Bob',
                mfa_required: false,
                protected: false,
                password_set: true,
                identifiers: [],
                created_at: '2026-10-15T12:00:00Z',
              },
            ],
            next_cursor: '',
          }),
        requestTenantOwner: (input) => {
          writes.push(input)
          return Promise.resolve(transferFixture())
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')
    expect(reads).toBe(1)

    await openMenu(user, 'acme')
    await user.click(
      await screen.findByRole('menuitem', {
        name: zhCN.tenantLifecycle.transferLabel,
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

    await waitFor(() => {
      expect(writes).toEqual([{ name: 'acme', account: 'acc-9' }])
    })
    expect(
      await screen.findByText(
        fill(zhCN.ownershipTransfer.success, {
          name: 'acme',
          target: 'Bob',
        }),
      ),
    ).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(reads).toBe(1)
  })

  it('subdues a tombstone row, labels it with a tagged state and shows the deletion time', async () => {
    const deletedAt = '2026-10-15T12:00:00Z'
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({
              name: 'gone',
              display_name: 'Gone Co',
              status: 'deleted',
              deleted_at: deletedAt,
            }),
            tenantFixture({
              name: 'old',
              display_name: 'Old Co',
              status: 'disabled',
              disabled_by: 'operator',
            }),
          ]),
      }),
    )
    renderWithProviders(
      <TenantRosterPage basePath="/admin/tenants" />,
      { operations },
    )
    await screen.findByText('Gone Co')

    const row = rowOf('Gone Co')
    const link = within(row).getByRole('link', { name: 'Gone Co' })
    expect(link).toHaveAttribute('href', '/admin/tenants/gone')
    const secondary = getComputedStyle(link).color
    expect(getComputedStyle(within(row).getByText('gone')).color).toBe(secondary)
    expect(
      getComputedStyle(
        within(row).getByText(zhCN.common.tenantKind.business),
      ).color,
    ).toBe(secondary)
    expect(
      getComputedStyle(within(row).getByText(zhCN.common.emptyValue)).color,
    ).toBe(secondary)
    expect(
      getComputedStyle(within(rowOf('Old Co')).getByText('old')).color,
    ).not.toBe(secondary)

    const tag = within(row)
      .getByText(zhCN.tenants.status.deleted)
      .closest('.MuiChip-root')
    expect(tag).not.toBeNull()
    expect(tag?.querySelector('svg')).not.toBeNull()
    expect(
      within(row).getByText(
        fill(zhCN.tenants.deletedAt, {
          time: formatInstant(deletedAt, 'zh-CN', {
            timeZone: TEST_TIME_ZONE,
          }),
        }),
      ),
    ).toBeInTheDocument()
    expect(within(row).queryByRole('switch')).toBeNull()
  })

  it('tags an enabled or disabled row with the shared status chip beside its switch', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
            tenantFixture({
              name: 'old',
              display_name: 'Old Co',
              status: 'disabled',
              disabled_by: 'operator',
            }),
          ]),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    for (const [shown, name, label] of [
      ['Acme', 'acme', zhCN.tenants.status.active],
      ['Old Co', 'old', zhCN.tenants.status.disabled],
    ] as const) {
      const row = rowOf(shown)
      expect(
        within(row).getByText(label).closest('.MuiChip-root'),
        `${shown} status chip`,
      ).not.toBeNull()
      expect(
        within(row).getByRole('switch', { name: switchName(name) }),
      ).toBeInTheDocument()
    }
  })

  it('offers the register action as the header primary link beside the outlined refresh', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve([]) }),
    )
    renderWithProviders(<TenantRosterPage basePath="/admin/tenants" />, {
      operations,
    })
    await screen.findByText(zhCN.tenants.empty.title)

    const register = screen.getByRole('link', { name: zhCN.tenants.register })
    expect(register).toHaveAttribute('href', '/admin/tenants/new')
    expect(register).toHaveClass('MuiButton-contained')
    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    expect(refresh).not.toHaveClass('MuiButton-contained')
    expect(screen.queryAllByRole('textbox')).toHaveLength(0)
  })

  it('puts the header refresh before the register primary action', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve([]) }),
    )
    renderWithProviders(<TenantRosterPage basePath="/admin/tenants" />, {
      operations,
    })
    await screen.findByText(zhCN.tenants.empty.title)

    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    const register = screen.getByRole('link', { name: zhCN.tenants.register })
    expect(
      refresh.compareDocumentPosition(register) &
        Node.DOCUMENT_POSITION_FOLLOWING,
      'the register action follows the refresh',
    ).not.toBe(0)
  })

  it('offers no registration link when the host gives no roster path', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText(zhCN.tenants.empty.title)
    expect(
      screen.queryByRole('link', { name: zhCN.tenants.register }),
    ).not.toBeInTheDocument()
  })

  it('raises its compact controls to the 44px floor under a coarse pointer', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
            tenantFixture({ name: 'old', display_name: 'Old Co', status: 'disabled' }),
          ]),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')
    const acmeToggle = screen.getByRole('switch', { name: switchName('acme') })
    const oldToggle = screen.getByRole('switch', { name: switchName('old') })
    const acmeRoot = acmeToggle.closest('.MuiSwitch-root')
    const oldRoot = oldToggle.closest('.MuiSwitch-root')
    expect(acmeRoot).not.toBeNull()
    expect(oldRoot).not.toBeNull()
    const gated = [
      screen.getByRole('button', { name: zhCN.common.refresh }),
      screen.getByRole('button', { name: actionsName('acme') }),
      acmeRoot as Element,
      oldRoot as Element,
    ]
    for (const control of gated) {
      expect(hasCoarsePointerTouchTarget(control)).toBe(true)
    }
  })

  it('disables the refresh while a row write is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const reads: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => {
          reads.push('read')
          return Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ])
        },
        setTenantStatus: () => pending.promise,
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')
    expect(reads).toHaveLength(1)

    await disableTenant(user, 'acme')
    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    await waitForCondition(() => {
      expect(refresh).toHaveAttribute('aria-disabled', 'true')
    })
    fireEvent.click(refresh)
    await act(async () => {
      await Promise.resolve()
    })
    expect(reads).toHaveLength(1)

    await act(async () => {
      pending.resolve()
    })
    await waitForCondition(() => {
      expect(refresh).not.toHaveAttribute('aria-disabled', 'true')
    })
  })

  it('inserts host columns before the row-actions column', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })]),
      }),
    )
    renderWithProviders(
      <TenantRosterPage
        extraColumns={[
          {
            id: 'region',
            header: 'Region',
            cell: () => <span>emea</span>,
          },
        ]}
      />,
      { operations },
    )
    await screen.findByText('Acme')

    expect(
      screen.getAllByRole('columnheader').map((cell) => cell.textContent),
    ).toEqual([
      zhCN.tenantProfile.field.displayName,
      zhCN.tenants.column.name,
      zhCN.tenants.column.kind,
      zhCN.tenants.column.owner,
      zhCN.tenants.column.status,
      'Region',
      zhCN.tenants.column.actions,
    ])
  })

  it('caps the long display name and name at the shared primary width', async () => {
    const displayName = 'AcmeCorporationInternationalHoldingsEMEA'
    const name = 'tenant-emea-production-000123'
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name, display_name: displayName, status: 'active' }),
          ]),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText(displayName)

    const nameCell = screen.getByText(displayName).closest('td')
    expect(nameCell).not.toBeNull()
    expect(nameCell).toHaveAttribute('title', displayName)
    expect(containerMaxWidthOf(nameCell!.firstElementChild!)).toEqual(
      new Map([
        [0, 160],
        [900, 200],
      ]),
    )

    const nameText = screen.getByText(name)
    expect(nameText).toHaveAttribute('title', name)
    expect(containerMaxWidthOf(nameText)).toEqual(
      new Map([
        [0, 160],
        [900, 200],
      ]),
    )
  })

  it('renders the retryable error placeholder when the read fails', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.reject(new Error('boom')),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    expect(await screen.findByText(zhCN.tenants.error.title)).toBeInTheDocument()
    expect(screen.getByText(zhCN.tenants.error.description)).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.tenants.retry }),
    ).toBeInTheDocument()
  })

  it('renders the permission placeholder with no retry when the read is refused with 403', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.reject({ status: 403, code: 'client.http.403' }),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.tenants.retry }),
    ).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('links each row to the tenant detail when given the roster path', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })]),
      }),
    )
    renderWithProviders(<TenantRosterPage basePath="/admin/tenants" />, {
      operations,
    })
    await screen.findByText('Acme')
    expect(screen.getByRole('link', { name: 'Acme' })).toHaveAttribute(
      'href',
      '/admin/tenants/acme',
    )
  })

  it('clears the page failure and row mark on refresh', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })]),
        setTenantStatus: () =>
          Promise.reject({ status: 400, code: 'client.http.400' }),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')
    await disableTenant(user, 'acme')
    const toggle = screen.getByRole('switch', { name: switchName('acme') })
    await waitFor(() => expect(toggle).toHaveAttribute('aria-invalid', 'true'))
    expect(screen.getByRole('alert')).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitFor(() => {
      expect(toggle).not.toHaveAttribute('aria-invalid')
    })
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByText(zhCN.tenants.status.rowFailed)).toBeNull()
  })

  it('clears a landed confirmation on refresh', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })]),
        setTenantStatus: () => Promise.resolve(),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')
    await disableTenant(user, 'acme')
    const confirmation = fill(zhCN.tenants.status.disabledSaved, {
      name: 'acme',
    })
    expect(await screen.findByText(confirmation)).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitFor(() => {
      expect(screen.queryByText(confirmation)).toBeNull()
    })
  })

  it('lands focus on the next row menu trigger after a row is deleted', async () => {
    const user = userEvent.setup()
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
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Bravo')

    await deleteTenant(user, 'bravo')
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull())
    const next = screen.getByRole('button', { name: actionsName('charlie') })
    await waitFor(() => expect(next).toHaveFocus())
    expect(
      await screen.findByText(
        fill(zhCN.tenantLifecycle.deleteConfirm.success, { name: 'bravo' }),
      ),
    ).toBeInTheDocument()
  })

  it('lands focus on the previous row menu trigger when the last row is deleted', async () => {
    const user = userEvent.setup()
    let tenants = [
      tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
      tenantFixture({ name: 'bravo', display_name: 'Bravo', status: 'active' }),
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
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Bravo')

    await deleteTenant(user, 'bravo')
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull())
    const previous = screen.getByRole('button', { name: actionsName('acme') })
    await waitFor(() => expect(previous).toHaveFocus())
  })

  it('lands focus on the following row trigger when a personal row precedes the deleted row and the read returns a tombstone', async () => {
    const user = userEvent.setup()
    let tenants = [
      tenantFixture({ name: 'alice', display_name: 'Alice', kind: 'personal' }),
      tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
      tenantFixture({ name: 'bravo', display_name: 'Bravo', status: 'active' }),
      tenantFixture({ name: 'charlie', display_name: 'Charlie', status: 'active' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(tenants),
        deleteTenant: (input) => {
          tenants = tenants.map((tenant) =>
            tenant.name === input.name
              ? {
                  ...tenant,
                  status: 'deleted' as const,
                  deleted_at: '2026-10-15T12:00:00Z',
                }
              : tenant,
          )
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Bravo')

    await deleteTenant(user, 'acme')
    await waitFor(() =>
      expect(rowOf('Acme')).toHaveTextContent(zhCN.tenants.status.deleted),
    )
    const next = screen.getByRole('button', { name: actionsName('bravo') })
    await waitFor(() => expect(next).toHaveFocus())
  })

  it('clears the page result and status mark when the next status write starts', async () => {
    const user = userEvent.setup()
    const second = deferred<void>()
    let calls = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ]),
        setTenantStatus: () => {
          calls += 1
          return calls === 1
            ? Promise.reject({ code: 'tenant.bad_request' })
            : second.promise
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    await disableTenant(user, 'acme')
    const toggle = screen.getByRole('switch', { name: switchName('acme') })
    await waitFor(() => expect(toggle).toHaveAttribute('aria-invalid', 'true'))
    expect(screen.getByRole('alert')).toBeInTheDocument()

    await user.click(toggle)
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.tenants.status.disableConfirm,
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.getElementById(PAGE_FEEDBACK_ID)?.textContent).toBe('')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(toggle).not.toHaveAttribute('aria-invalid')
    expect(screen.queryByText(zhCN.tenants.status.rowFailed)).toBeNull()

    await act(async () => {
      second.resolve()
    })
  })

  it('clears a landed page result when the next direct enable starts', async () => {
    const user = userEvent.setup()
    const second = deferred<void>()
    let calls = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({
              name: 'old',
              display_name: 'Old Co',
              status: 'disabled',
              disabled_by: 'operator',
            }),
          ]),
        setTenantStatus: () => {
          calls += 1
          return calls === 1 ? Promise.resolve() : second.promise
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Old Co')

    await user.click(screen.getByRole('switch', { name: switchName('old') }))
    expect(
      await screen.findByText(
        fill(zhCN.tenants.status.enabledSaved, { name: 'old' }),
      ),
    ).toBeInTheDocument()

    await user.click(screen.getByRole('switch', { name: switchName('old') }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(document.getElementById(PAGE_FEEDBACK_ID)?.textContent).toBe('')
    expect(screen.queryByRole('alert')).toBeNull()

    await act(async () => {
      second.resolve()
    })
  })

  it('clears the page result and status mark when a deletion starts', async () => {
    const user = userEvent.setup()
    const removed = deferred<void>()
    let tenants = [
      tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(tenants),
        setTenantStatus: () => Promise.reject({ code: 'tenant.bad_request' }),
        deleteTenant: async () => {
          await removed.promise
          tenants = []
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    await disableTenant(user, 'acme')
    const toggle = screen.getByRole('switch', { name: switchName('acme') })
    await waitFor(() => expect(toggle).toHaveAttribute('aria-invalid', 'true'))
    expect(screen.getByRole('alert')).toBeInTheDocument()

    await openMenu(user, 'acme')
    await user.click(
      await screen.findByRole('menuitem', {
        name: zhCN.tenantLifecycle.deleteLabel,
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.type(
      within(dialog).getByLabelText(zhCN.organizationDelete.nameLabel),
      'acme',
    )
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.organizationDelete.confirmLabel,
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    expect(document.getElementById(PAGE_FEEDBACK_ID)?.textContent).toBe('')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(toggle).not.toHaveAttribute('aria-invalid')
    expect(screen.queryByText(zhCN.tenants.status.rowFailed)).toBeNull()

    await act(async () => {
      removed.resolve()
    })
    await waitFor(() => expect(screen.queryByText('Acme')).toBeNull())
  })

  it('puts a lifecycle deletion refusal in the page region and marks only the row menu trigger', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
            tenantFixture({ name: 'bravo', display_name: 'Bravo', status: 'active' }),
          ]),
        deleteTenant: () =>
          Promise.reject({ status: 409, code: 'tenant.conflict' }),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    await deleteTenant(user, 'acme')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(
      fill(zhCN.tenantLifecycle.failedNamed, {
        name: 'acme',
        reason: zhCN.tenantLifecycle.deleteConfirm.failedConflict,
      }),
    )
    expect(alert.closest(`#${PAGE_FEEDBACK_ID}`)).not.toBeNull()
    const trigger = screen.getByRole('button', { name: actionsName('acme') })
    expect(trigger).toHaveAttribute('aria-invalid', 'true')
    expect(trigger).toHaveAttribute('aria-describedby', PAGE_FEEDBACK_ID)
    expect(
      screen.getByRole('switch', { name: switchName('acme') }),
    ).not.toHaveAttribute('aria-invalid')
    expect(screen.queryByText(zhCN.tenants.status.rowFailed)).toBeNull()
    expect(
      screen.getByRole('button', { name: actionsName('bravo') }),
    ).not.toHaveAttribute('aria-invalid', 'true')
  })

  it('shows the disabled status text and the account disable source', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({
              name: 'acme',
              display_name: 'Acme',
              status: 'disabled',
              disabled_by: 'account',
            }),
          ]),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')
    expect(screen.getByText(zhCN.tenants.status.disabled)).toBeInTheDocument()
    expect(screen.getByText(zhCN.tenants.disabledBy.account)).toBeInTheDocument()
    expect(screen.queryByText(zhCN.tenants.disabledBy.operator)).toBeNull()
  })

  it('lands focus on the list group when the only row is deleted and has no axe violations in the delete dialog', async () => {
    const user = userEvent.setup()
    let tenants = [
      tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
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
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    await openMenu(user, 'acme')
    await user.click(
      await screen.findByRole('menuitem', {
        name: zhCN.tenantLifecycle.deleteLabel,
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await expectNoAxeViolations()
    await user.type(
      within(dialog).getByLabelText(zhCN.organizationDelete.nameLabel),
      'acme',
    )
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.organizationDelete.confirmLabel,
      }),
    )
    await waitFor(() => expect(screen.queryByText('Acme')).toBeNull())
    await waitFor(() =>
      expect(
        screen.getByRole('group', { name: zhCN.tenants.title }),
      ).toHaveFocus(),
    )
  })

  it('forgets a deletion when its confirming re-read fails, so a later read leaves focus alone', async () => {
    const user = userEvent.setup()
    let fail = false
    let tenants = [
      tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
      tenantFixture({ name: 'bravo', display_name: 'Bravo', status: 'active' }),
    ]
    const listTenants = vi.fn(() => {
      if (fail) {
        return Promise.reject({ status: 500, code: 'client.http.500' })
      }
      return Promise.resolve([...tenants])
    })
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants,
        deleteTenant: (input) => {
          tenants = tenants.filter((tenant) => tenant.name !== input.name)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    await openMenu(user, 'acme')
    await user.click(
      await screen.findByRole('menuitem', {
        name: zhCN.tenantLifecycle.deleteLabel,
      }),
    )
    const dialog = await screen.findByRole('dialog')
    await user.type(
      within(dialog).getByLabelText(zhCN.organizationDelete.nameLabel),
      'acme',
    )
    fail = true
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.organizationDelete.confirmLabel,
      }),
    )
    await waitFor(() =>
      expect(listTenants.mock.calls.length).toBeGreaterThan(1),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    fail = false

    const stale = screen.getByRole('button', { name: actionsName('acme') })
    stale.focus()
    expect(stale).toHaveFocus()
    fireEvent.click(screen.getByRole('button', { name: zhCN.common.refresh }))
    await waitFor(() => expect(screen.queryByText('Acme')).toBeNull())
    expect(document.activeElement).toBe(document.body)
  })

  it('opens with the page header: the title as h1, a breadcrumb trail, and a refresh action', async () => {
    const tenants: AdminTenant[] = [
      tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
    ]
    const listTenants = vi.fn(() => Promise.resolve(tenants))
    const operations = createAdminOperations(makeAdminBackend({ listTenants }))
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')

    expect(
      screen.getByRole('heading', { level: 1, name: zhCN.tenants.title }),
    ).toBeInTheDocument()
    const breadcrumbs = screen.getByRole('navigation')
    expect(within(breadcrumbs).getByText(zhCN.shell.title)).toBeInTheDocument()
    const user = userEvent.setup()
    const before = listTenants.mock.calls.length
    await user.click(screen.getByRole('button', { name: zhCN.common.refresh }))
    await waitFor(() => {
      expect(listTenants.mock.calls.length).toBeGreaterThan(before)
    })
  })

  it('has no axe violations', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({
              name: 'acme',
              display_name: 'Acme',
              status: 'active',
              owner_display_name: 'Ada Lovelace',
              owner_username: 'ada',
            }),
            tenantFixture({
              name: 'gone',
              display_name: 'Gone Co',
              status: 'deleted',
              deleted_at: '2026-10-15T12:00:00Z',
            }),
          ]),
      }),
    )
    renderWithProviders(<TenantRosterPage />, { operations })
    await screen.findByText('Acme')
    await expectNoAxeViolations()
  })
})
