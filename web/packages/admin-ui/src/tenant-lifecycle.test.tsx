import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { attachSession } from '@speed/auth-core'
import { buttonClasses } from '@mui/material/Button'
import {
  TenantLifecycleActions,
  TenantLifecycleMenu,
} from './internal/tenant-lifecycle.js'
import type { AdminMember } from './operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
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
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { fill } from '../test-utils/accounts-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

const acme = tenantFixture({
  name: 'acme',
  display_name: 'Acme',
  status: 'active',
})

const MENU_TENANT = tenantFixture({
  name: 'acme',
  display_name: 'Acme',
  status: 'active',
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

function attachPermissions({
  system,
  tenant = null,
}: {
  readonly system: readonly string[] | null
  readonly tenant?: readonly string[] | null
}): void {
  attachSession(
    createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      permissionSets: { system, tenant },
    }),
  )
}

const MEMBERS: readonly AdminMember[] = [
  {
    tenant: 'acme',
    account: 'acc-1',
    display_name: 'Owner Acme',
    username: 'owner',
    active: true,
    joined_at: '2026-01-01T00:00:00Z',
    roles: [],
    source: 'admin',
    sso_exempt: false,
  },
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
  {
    tenant: 'acme',
    account: 'acc-3',
    display_name: 'Grace Hopper',
    username: 'grace',
    active: false,
    joined_at: '2026-01-01T00:00:00Z',
    roles: [],
    source: 'admin',
    sso_exempt: false,
  },
]

/** Confirm once in the open dialog. */
async function confirmOnce(
  user: ReturnType<typeof userEvent.setup>,
  confirmLabel: string,
): Promise<void> {
  const dialog = await screen.findByRole('dialog')
  await user.click(within(dialog).getByRole('button', { name: confirmLabel }))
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
  await confirmOnce(user, zhCN.organizationDelete.confirmLabel)
}

function actions(operations: ReturnType<typeof createAdminOperations>) {
  const onSuccess = vi.fn()
  const onFailure = vi.fn()
  const onDeleted = vi.fn()
  renderWithProviders(
    <TenantLifecycleActions
      tenant={acme}
      onSuccess={onSuccess}
      onFailure={onFailure}
      onDeleted={onDeleted}
    />,
    { operations },
  )
  return { onSuccess, onFailure, onDeleted }
}

afterEach(() => {
  attachSession(createStepUpSession(AUTHENTICATED_SNAPSHOT))
})

describe('TenantLifecycleActions', () => {
  it('renders the entries only with tenant.manage and keeps personal, platform and tombstone rows out', async () => {
    const pendingReads = vi.fn(() => Promise.resolve(null))
    const operations = createAdminOperations(
      makeAdminBackend({ getPendingTenantOwner: pendingReads }),
    )
    attachPermissions({ system: [] })
    const hidden = renderWithProviders(
      <TenantLifecycleActions tenant={acme} onSuccess={vi.fn()} onFailure={vi.fn()} />,
      { operations },
    )
    expect(
      screen.queryByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    ).toBeNull()
    hidden.unmount()

    attachPermissions({ system: ['tenant.manage'] })
    for (const tenant of [
      tenantFixture({ name: 'alice', kind: 'personal' }),
      tenantFixture({ name: 'gone', status: 'deleted' }),
      tenantFixture({ name: 'system', system: true }),
    ]) {
      const rendered = renderWithProviders(
        <TenantLifecycleActions tenant={tenant} onSuccess={vi.fn()} onFailure={vi.fn()} />,
        { operations },
      )
      expect(screen.queryByRole('button')).toBeNull()
      rendered.unmount()
    }
    expect(pendingReads).not.toHaveBeenCalled()

    renderWithProviders(<TenantLifecycleActions tenant={acme} onSuccess={vi.fn()} onFailure={vi.fn()} />, {
      operations,
    })
    expect(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    ).not.toHaveAttribute('data-tenant-delete')
    await waitFor(() => expect(pendingReads).toHaveBeenCalledTimes(1))
  })

  it('outlines the transfer entry in the primary role', async () => {
    const pendingReads = vi.fn(() => Promise.resolve(null))
    const operations = createAdminOperations(
      makeAdminBackend({ getPendingTenantOwner: pendingReads }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    renderWithProviders(
      <TenantLifecycleActions tenant={acme} onSuccess={vi.fn()} onFailure={vi.fn()} />,
      { operations },
    )
    const transfer = screen.getByRole('button', {
      name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
    })
    expect(transfer).toHaveClass(
      buttonClasses.outlined,
      buttonClasses.colorPrimary,
    )
    expect(transfer).not.toHaveClass(buttonClasses.text)
    await waitFor(() => expect(pendingReads).toHaveBeenCalledTimes(1))
  })

  it('marks the page behind the transfer dialog inert', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(makeAdminBackend())
    attachPermissions({ system: ['tenant.manage'] })
    const { container } = renderWithProviders(
      <TenantLifecycleActions tenant={acme} onSuccess={vi.fn()} onFailure={vi.fn()} />,
      { operations },
    )
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    expect(container).toHaveAttribute('inert')
    expect(dialog).not.toHaveAttribute('inert')
  })

  it('transfers through the member selector when membership.manage is held', async () => {
    const user = userEvent.setup()
    const writes: Array<{ name: string; account: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () => Promise.resolve(null),
        listMembers: () =>
          Promise.resolve({ members: [...MEMBERS], next_cursor: '' }),
        requestTenantOwner: (input) => {
          writes.push(input)
          return Promise.resolve(transferFixture())
        },
      }),
    )
    attachPermissions({
      system: ['tenant.manage'],
      tenant: ['authn.membership.manage'],
    })
    const { onSuccess } = actions(operations)

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(
      within(dialog).getByRole('heading', {
        name: fill(zhCN.ownershipTransfer.title, { name: 'Acme' }),
      }),
    ).toBeInTheDocument()
    expect(dialog).toHaveAccessibleDescription(
      zhCN.ownershipTransfer.description,
    )

    const memberInput = within(dialog).getByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    await user.click(memberInput)
    expect(
      await screen.findByRole('option', { name: 'Ada Lovelace (ada)' }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('option', { name: /Grace Hopper/ }),
    ).toBeNull()
    expect(
      screen.queryByRole('option', { name: /Owner Acme/ }),
    ).toBeNull()
    await chooseAccount(
      user,
      zhCN.ownershipTransfer.memberLabel,
      'Ada',
      'Ada Lovelace (ada)',
    )

    await expectNoAxeViolations()

    const submit = within(dialog).getByRole('button', {
      name: zhCN.ownershipTransfer.submit,
    })
    expect(submit).toHaveClass(buttonClasses.colorPrimary)
    expect(submit).not.toHaveClass(buttonClasses.colorError)
    await user.click(submit)

    await waitFor(() => {
      expect(writes).toEqual([{ name: 'acme', account: 'acc-2' }])
    })
    expect(onSuccess).toHaveBeenCalledWith(
      fill(zhCN.ownershipTransfer.success, {
        name: 'acme',
        target: 'Ada Lovelace (ada)',
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('clears the transfer draft when the tenant changes while the dialog is open', async () => {
    const user = userEvent.setup()
    const reads: Array<{ tenant: string; query?: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () => Promise.resolve(null),
        listMembers: (tenant, params) => {
          reads.push({
            tenant,
            ...(params?.query === undefined ? {} : { query: params.query }),
          })
          return Promise.resolve({
            members: [...MEMBERS],
            next_cursor: '',
          })
        },
      }),
    )
    attachPermissions({
      system: ['tenant.manage'],
      tenant: ['authn.membership.manage'],
    })
    const rendered = renderWithProviders(
      <TenantLifecycleActions
        tenant={acme}
        onSuccess={vi.fn()}
        onFailure={vi.fn()}
      />,
      { operations },
    )

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    await chooseAccount(
      user,
      zhCN.ownershipTransfer.memberLabel,
      'Ada',
      'Ada Lovelace (ada)',
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByRole('combobox', {
        name: zhCN.ownershipTransfer.memberLabel,
      }),
    ).toHaveValue('Ada Lovelace (ada)')
    expect(
      within(dialog).getByRole('button', { name: zhCN.ownershipTransfer.submit }),
    ).not.toHaveAttribute('aria-disabled', 'true')

    const bravo = tenantFixture({
      name: 'bravo',
      display_name: 'Bravo',
      status: 'active',
    })
    rendered.rerender(
      <TenantLifecycleActions
        tenant={bravo}
        onSuccess={vi.fn()}
        onFailure={vi.fn()}
      />,
    )
    const rebound = await screen.findByRole('dialog', {
      name: fill(zhCN.ownershipTransfer.title, { name: 'Bravo' }),
    })
    const resetCombo = within(rebound).getByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    await waitFor(() => expect(resetCombo).toHaveValue(''))
    const submit = within(rebound).getByRole('button', {
      name: zhCN.ownershipTransfer.submit,
    })
    expect(submit).toHaveAttribute('aria-disabled', 'true')
    expect(submit).toHaveAccessibleDescription(
      zhCN.ownershipTransfer.targetRequired,
    )
    await waitFor(() => {
      expect(reads.at(-1)?.tenant).toBe('bravo')
      expect(reads.at(-1)?.query).toBeUndefined()
    })
  })

  it('clears the transfer draft when membership.manage is withdrawn while the dialog is open', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () => Promise.resolve(null),
        listMembers: () =>
          Promise.resolve({ members: [...MEMBERS], next_cursor: '' }),
      }),
    )
    attachPermissions({
      system: ['tenant.manage'],
      tenant: ['authn.membership.manage'],
    })
    renderWithProviders(
      <TenantLifecycleActions
        tenant={acme}
        onSuccess={vi.fn()}
        onFailure={vi.fn()}
      />,
      { operations },
    )

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    await chooseAccount(
      user,
      zhCN.ownershipTransfer.memberLabel,
      'Ada',
      'Ada Lovelace (ada)',
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByRole('combobox', {
        name: zhCN.ownershipTransfer.memberLabel,
      }),
    ).toHaveValue('Ada Lovelace (ada)')

    await act(async () => {
      attachPermissions({ system: ['tenant.manage'] })
    })

    const resetDialog = await screen.findByRole('dialog')
    const accountCombo = await within(resetDialog).findByRole('combobox', {
      name: zhCN.ownershipTransfer.accountLabel,
    })
    expect(accountCombo).toHaveValue('')
    expect(
      within(resetDialog).queryByRole('combobox', {
        name: zhCN.ownershipTransfer.memberLabel,
      }),
    ).toBeNull()
    const submit = within(resetDialog).getByRole('button', {
      name: zhCN.ownershipTransfer.submit,
    })
    expect(submit).toHaveAttribute('aria-disabled', 'true')
    expect(submit).toHaveAccessibleDescription(
      zhCN.ownershipTransfer.targetRequired,
    )
  })

  it('shows the pending request and lets platform staff cancel it', async () => {
    const user = userEvent.setup()
    let pending: ReturnType<typeof transferFixture> | null = transferFixture({
      target_display_name: 'Ada Lovelace',
      target_username: 'ada',
    })
    const cancelled: Array<{ name: string; request: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () => Promise.resolve(pending),
        cancelTenantOwner: (input) => {
          cancelled.push(input)
          pending = null
          return Promise.resolve()
        },
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    const { onSuccess } = actions(operations)

    expect(
      await screen.findByText(zhCN.tenantLifecycle.transfer.pendingTitle),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.tenantLifecycle.transfer.pendingTarget, {
          target: 'Ada Lovelace (ada)',
        }),
      ),
    ).toBeInTheDocument()
    const transfer = screen.getByRole('button', {
      name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
    })
    expect(transfer).toHaveAttribute('aria-disabled', 'true')
    expect(transfer).toHaveAccessibleDescription(
      zhCN.tenantLifecycle.transfer.pendingTitle,
    )

    await user.click(
      screen.getByRole('button', {
        name: zhCN.tenantLifecycle.transfer.pendingCancel,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.tenantLifecycle.transfer.pendingCancelTitle,
    })
    expect(
      within(dialog).getByRole('button', {
        name: zhCN.ownershipTransfer.pendingKeep,
      }),
    ).toBeInTheDocument()
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.tenantLifecycle.transfer.pendingCancel,
      }),
    )
    await waitFor(() =>
      expect(cancelled).toEqual([{ name: 'acme', request: 'transfer-1' }]),
    )
    expect(onSuccess).toHaveBeenCalledWith(
      zhCN.tenantLifecycle.transfer.pendingCancelled,
    )
    await waitFor(() =>
      expect(
        screen.queryByText(zhCN.tenantLifecycle.transfer.pendingTitle),
      ).toBeNull(),
    )
    expect(
      screen.getByRole('group', { name: zhCN.tenantLifecycle.sectionTitle }),
    ).toHaveFocus()
  })

  it('hands a cancel failure to the page as a named failure', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () =>
          Promise.resolve(
            transferFixture({
              target_display_name: 'Ada Lovelace',
              target_username: 'ada',
            }),
          ),
        cancelTenantOwner: () =>
          Promise.reject({ status: 403, code: 'tenant.protected' }),
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    const { onFailure, onSuccess } = actions(operations)

    await screen.findByText(zhCN.tenantLifecycle.transfer.pendingTitle)
    await user.click(
      screen.getByRole('button', {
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
    await waitFor(() => {
      expect(onFailure).toHaveBeenCalledWith(
        fill(zhCN.tenantLifecycle.failedNamed, {
          name: 'acme',
          reason: zhCN.errors.tenant.protected,
        }),
      )
    })
    expect(onSuccess).not.toHaveBeenCalled()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps the transfer submit unavailable with a reason until a target is chosen', async () => {
    const user = userEvent.setup()
    const writes: Array<{ name: string; account: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        requestTenantOwner: (input) => {
          writes.push(input)
          return Promise.resolve(transferFixture())
        },
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    actions(operations)

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    const submit = within(dialog).getByRole('button', {
      name: zhCN.ownershipTransfer.submit,
    })
    expect(submit).toHaveAttribute('aria-disabled', 'true')
    expect(submit).toHaveAccessibleDescription(
      zhCN.ownershipTransfer.targetRequired,
    )
    await user.click(submit)
    submit.focus()
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(writes).toEqual([])
    expect(document.activeElement).toBe(submit)
  })

  it('uses the account selector without the member read, and explains the 409 inline', async () => {
    const user = userEvent.setup()
    const writes: Array<{ name: string; account: string }> = []
    let memberReads = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: () => {
          memberReads += 1
          return Promise.resolve({ members: [...MEMBERS], next_cursor: '' })
        },
        listAccounts: () =>
          Promise.resolve({
            accounts: [accountFixture({ id: 'acc-9', display_name: 'Bob' })],
            next_cursor: '',
          }),
        requestTenantOwner: (input) => {
          writes.push(input)
          return Promise.reject({ status: 409, code: 'tenant.conflict' })
        },
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    actions(operations)

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByRole('combobox', {
        name: zhCN.ownershipTransfer.accountLabel,
      }),
    ).toBeInTheDocument()
    expect(
      within(dialog).getByText(zhCN.ownershipTransfer.accountHint),
    ).toBeInTheDocument()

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
    const failure = await screen.findByRole('alert')
    expect(failure).toHaveTextContent(
      zhCN.ownershipTransfer.failedConflict,
    )
    expect(within(dialog).getByRole('alert')).toBe(failure)
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(memberReads).toBe(0)
  })

  it('states a transfer 404 and a bare 403 inline', async () => {
    const user = userEvent.setup()
    const cases = [
      {
        error: { status: 404, code: 'client.http.404' },
        expected: zhCN.ownershipTransfer.failedNotFound,
      },
      {
        error: { status: 403, code: 'client.http.403' },
        expected: zhCN.errors.client.httpForbidden,
      },
      {
        error: { status: 409, code: 'tenant.owner_not_user' },
        expected: zhCN.errors.tenant.owner_not_user,
      },
    ]
    for (const entry of cases) {
      const operations = createAdminOperations(
        makeAdminBackend({
          listAccounts: () =>
            Promise.resolve({
              accounts: [accountFixture({ id: 'acc-9', display_name: 'Bob' })],
              next_cursor: '',
            }),
          requestTenantOwner: () => Promise.reject(entry.error),
        }),
      )
      attachPermissions({ system: ['tenant.manage'] })
      const rendered = renderWithProviders(
        <TenantLifecycleActions
          tenant={acme}
          onSuccess={vi.fn()}
          onFailure={vi.fn()}
        />,
        { operations },
      )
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
      const alert = await screen.findByRole('alert')
      expect(alert).toHaveTextContent(entry.expected)
      if (entry.error.code === 'tenant.owner_not_user') {
        expect(alert).not.toHaveTextContent(
          zhCN.ownershipTransfer.failedConflict,
        )
      }
      await user.click(
        within(dialog).getByRole('button', { name: zhCN.common.cancel }),
      )
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
      rendered.unmount()
    }
  })

  it('keeps the delete confirmation unavailable until the exact name is typed', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(makeAdminBackend())
    attachPermissions({ system: ['tenant.manage'] })
    actions(operations)

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    const field = within(dialog).getByLabelText(zhCN.organizationDelete.nameLabel)
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.organizationDelete.confirmLabel,
    })
    expect(field).toHaveValue('')
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    expect(confirm).toHaveAccessibleDescription(
      zhCN.organizationDelete.nameMismatch,
    )
    await user.type(field, 'acm')
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    expect(confirm).toHaveAccessibleDescription(
      zhCN.organizationDelete.nameMismatch,
    )
    await user.clear(field)
    await user.type(field, 'acme')
    expect(confirm).not.toHaveAttribute('aria-disabled', 'true')
    expect(confirm).not.toHaveAccessibleDescription(
      zhCN.organizationDelete.nameMismatch,
    )
  })

  it('hands a landed deletion to the page and the host', async () => {
    const user = userEvent.setup()
    const deletes: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        deleteTenant: (input) => {
          deletes.push(input.name)
          return Promise.resolve()
        },
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    const { onSuccess, onDeleted } = actions(operations)

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    )
    await confirmDelete(user, 'acme')
    await waitFor(() => expect(deletes).toEqual(['acme']))
    expect(onDeleted).toHaveBeenCalledWith('acme')
    expect(onSuccess).toHaveBeenCalledWith(
      fill(zhCN.tenantLifecycle.deleteConfirm.success, { name: 'acme' }),
    )
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('hands the tombstone refusal to the page as a named delete failure', async () => {
    const user = userEvent.setup()
    const onFailure = vi.fn()
    const operations = createAdminOperations(
      makeAdminBackend({
        deleteTenant: () =>
          Promise.reject({ status: 409, code: 'tenant.conflict' }),
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    renderWithProviders(
      <TenantLifecycleActions tenant={acme} onSuccess={vi.fn()} onFailure={onFailure} />,
      { operations },
    )

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    )
    await confirmDelete(user, 'acme')

    const reason = zhCN.tenantLifecycle.deleteConfirm.failedConflict
    expect(reason).not.toBe(zhCN.errors.tenant.conflict)
    await waitFor(() => {
      expect(onFailure).toHaveBeenCalledWith(
        fill(zhCN.tenantLifecycle.failedNamed, { name: 'acme', reason }),
      )
    })
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('hands a delete 404 and a protected refusal to the page as named failures', async () => {
    const user = userEvent.setup()
    for (const entry of [
      {
        error: { status: 404, code: 'client.http.404' },
        reason: zhCN.tenantLifecycle.deleteConfirm.failedNotFound,
      },
      {
        error: { status: 403, code: 'tenant.protected' },
        reason: zhCN.errors.tenant.protected,
      },
    ]) {
      const onFailure = vi.fn()
      const operations = createAdminOperations(
        makeAdminBackend({
          deleteTenant: () => Promise.reject(entry.error),
        }),
      )
      attachPermissions({ system: ['tenant.manage'] })
      const rendered = renderWithProviders(
        <TenantLifecycleActions tenant={acme} onSuccess={vi.fn()} onFailure={onFailure} />,
        { operations },
      )
      await user.click(
        screen.getByRole('button', {
          name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
        }),
      )
      await confirmDelete(user, 'acme')
      await waitFor(() => {
        expect(onFailure).toHaveBeenCalledWith(
          fill(zhCN.tenantLifecycle.failedNamed, {
            name: 'acme',
            reason: entry.reason,
          }),
        )
      })
      expect(screen.queryByRole('alert')).toBeNull()
      rendered.unmount()
    }
  })

  it('leaves focus where the operator moved it when the cancel lands', async () => {
    const user = userEvent.setup()
    const settled = deferred<void>()
    let pending: ReturnType<typeof transferFixture> | null = transferFixture({
      target_display_name: 'Ada Lovelace',
      target_username: 'ada',
    })
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () => Promise.resolve(pending),
        cancelTenantOwner: () => {
          pending = null
          return settled.promise
        },
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    actions(operations)
    await screen.findByText(zhCN.tenantLifecycle.transfer.pendingTitle)

    await user.click(
      screen.getByRole('button', {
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
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const transfer = screen.getByRole('button', {
      name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
    })
    transfer.focus()
    await act(async () => {
      settled.resolve()
    })
    await waitFor(() =>
      expect(
        screen.queryByText(zhCN.tenantLifecycle.transfer.pendingTitle),
      ).toBeNull(),
    )
    expect(transfer).toHaveFocus()
  })

  it('makes the delete entry unavailable while the cancel is in flight', async () => {
    const user = userEvent.setup()
    const settled = deferred<void>()
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () =>
          Promise.resolve(
            transferFixture({
              target_display_name: 'Ada Lovelace',
              target_username: 'ada',
            }),
          ),
        cancelTenantOwner: () => settled.promise,
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    actions(operations)
    await screen.findByText(zhCN.tenantLifecycle.transfer.pendingTitle)

    await user.click(
      screen.getByRole('button', {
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
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const remove = screen.getByRole('button', {
      name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
    })
    expect(remove).toHaveAttribute('aria-disabled', 'true')
    expect(remove).not.toHaveAttribute('aria-describedby')

    await act(async () => {
      settled.resolve()
    })
  })

  it('marks the withdraw control unavailable without a reason while the delete is in flight', async () => {
    const user = userEvent.setup()
    const removed = deferred<void>()
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () =>
          Promise.resolve(
            transferFixture({
              target_display_name: 'Ada Lovelace',
              target_username: 'ada',
            }),
          ),
        deleteTenant: () => removed.promise,
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    actions(operations)
    await screen.findByText(zhCN.tenantLifecycle.transfer.pendingTitle)

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
      }),
    )
    await confirmDelete(user, 'acme')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const withdraw = screen.getByRole('button', {
      name: zhCN.tenantLifecycle.transfer.pendingCancel,
    })
    expect(withdraw).toHaveAttribute('aria-disabled', 'true')
    expect(withdraw).not.toHaveAttribute('aria-busy')
    expect(withdraw).not.toHaveAttribute('aria-describedby')

    await act(async () => {
      removed.resolve()
    })
  })

  it('keeps focus on the delete entry while the delete is in flight', async () => {
    const user = userEvent.setup()
    const removed = deferred<void>()
    const operations = createAdminOperations(
      makeAdminBackend({ deleteTenant: () => removed.promise }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    actions(operations)

    const remove = screen.getByRole('button', {
      name: fill(zhCN.tenantLifecycle.deleteAria, { name: 'acme' }),
    })
    await user.click(remove)
    await confirmDelete(user, 'acme')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.activeElement).toBe(remove)
    expect(remove).toHaveAttribute('aria-busy', 'true')

    await act(async () => {
      removed.resolve()
    })
  })

  it('offers only user accounts to the platform account path', async () => {
    const user = userEvent.setup()
    const calls: Array<{ readonly kind?: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          calls.push(params ?? {})
          const accounts = [
            accountFixture({ id: 'acc-user', display_name: 'Bob' }),
            accountFixture({
              id: 'acc-service',
              kind: 'service',
              display_name: 'Build agent',
              identifiers: [],
            }),
          ]
          return Promise.resolve({
            accounts:
              params?.kind === 'user'
                ? accounts.filter((entry) => entry.kind === 'user')
                : accounts,
            next_cursor: '',
          })
        },
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    actions(operations)

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.tenantLifecycle.transferAria, { name: 'acme' }),
      }),
    )
    const dialog = await screen.findByRole('dialog')
    const combobox = within(dialog).getByRole('combobox', {
      name: zhCN.ownershipTransfer.accountLabel,
    })
    await user.click(combobox)
    await user.type(combobox, 'B')
    expect(
      await screen.findByRole('option', { name: 'Bob' }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('option', { name: 'Build agent' }),
    ).not.toBeInTheDocument()
    expect(calls.length).toBeGreaterThan(0)
    for (const params of calls) {
      expect(params.kind).toBe('user')
    }
  })
})

async function openLifecycleMenu(
  user: ReturnType<typeof userEvent.setup>,
): Promise<void> {
  await user.click(
    screen.getByRole('button', {
      name: fill(zhCN.tenants.actionsAria, { name: 'acme' }),
    }),
  )
}

describe('TenantLifecycleMenu', () => {
  it('lists the transfer and delete entries with the delete entry marked danger', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(makeAdminBackend())
    attachPermissions({ system: ['tenant.manage'] })
    renderWithProviders(<TenantLifecycleMenu tenant={MENU_TENANT} onSuccess={vi.fn()} onFailure={vi.fn()} />, {
      operations,
    })

    await openLifecycleMenu(user)
    const transfer = await screen.findByRole('menuitem', {
      name: zhCN.tenantLifecycle.transferLabel,
    })
    const remove = screen.getByRole('menuitem', {
      name: zhCN.tenantLifecycle.deleteLabel,
    })
    expect(transfer.querySelector('svg')).toBeNull()
    expect(remove.querySelector('svg')).not.toBeNull()
  })

  it('disables the transfer entry for a pending request, explains why and reports the read', async () => {
    const user = userEvent.setup()
    const onPendingChange = vi.fn()
    const operations = createAdminOperations(
      makeAdminBackend({
        getPendingTenantOwner: () =>
          Promise.resolve(
            transferFixture({
              target_display_name: 'Ada Lovelace',
              target_username: 'ada',
            }),
          ),
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    renderWithProviders(
      <TenantLifecycleMenu
        tenant={MENU_TENANT}
        onSuccess={vi.fn()}
        onFailure={vi.fn()}
        onPendingChange={onPendingChange}
      />,
      { operations },
    )

    await waitFor(() => {
      expect(onPendingChange).toHaveBeenCalledWith('acme', true)
    })
    const trigger = screen.getByRole('button', {
      name: fill(zhCN.tenants.actionsAria, { name: 'acme' }),
    })
    await waitFor(() => {
      expect(trigger).toHaveAccessibleDescription(
        zhCN.tenantLifecycle.transfer.pendingTitle,
      )
    })
    await openLifecycleMenu(user)
    const transfer = await screen.findByRole('menuitem', {
      name: zhCN.tenantLifecycle.transferLabel,
    })
    expect(transfer).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(transfer)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(
      screen.queryByRole('button', {
        name: zhCN.tenantLifecycle.transfer.pendingCancel,
      }),
    ).toBeNull()
  })

  it('hands a landed transfer confirmation to the host with the organization named', async () => {
    const user = userEvent.setup()
    const onSuccess = vi.fn()
    const writes: Array<{ name: string; account: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({
            accounts: [accountFixture({ id: 'acc-9', display_name: 'Bob' })],
            next_cursor: '',
          }),
        requestTenantOwner: (input) => {
          writes.push(input)
          return Promise.resolve(transferFixture())
        },
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    renderWithProviders(
      <TenantLifecycleMenu tenant={MENU_TENANT} onSuccess={onSuccess} onFailure={vi.fn()} />,
      { operations },
    )

    await openLifecycleMenu(user)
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
    expect(onSuccess).toHaveBeenCalledWith(
      fill(zhCN.ownershipTransfer.success, {
        name: 'acme',
        target: 'Bob',
      }),
    )
  })

  it('hands a landed deletion to the host with the organization named and no result area', async () => {
    const user = userEvent.setup()
    const onSuccess = vi.fn()
    const onDeleted = vi.fn()
    const deletes: string[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        deleteTenant: (input) => {
          deletes.push(input.name)
          return Promise.resolve()
        },
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    renderWithProviders(
      <TenantLifecycleMenu
        tenant={MENU_TENANT}
        onSuccess={onSuccess}
        onFailure={vi.fn()}
        onDeleted={onDeleted}
      />,
      { operations },
    )

    await openLifecycleMenu(user)
    await user.click(
      await screen.findByRole('menuitem', {
        name: zhCN.tenantLifecycle.deleteLabel,
      }),
    )
    await confirmDelete(user, 'acme')

    await waitFor(() => expect(deletes).toEqual(['acme']))
    expect(onDeleted).toHaveBeenCalledWith('acme')
    expect(onSuccess).toHaveBeenCalledWith(
      fill(zhCN.tenantLifecycle.deleteConfirm.success, { name: 'acme' }),
    )
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('hands a refused deletion to the host as a named failure with no result area', async () => {
    const user = userEvent.setup()
    const onFailure = vi.fn()
    const onSuccess = vi.fn()
    const operations = createAdminOperations(
      makeAdminBackend({
        deleteTenant: () =>
          Promise.reject({ status: 403, code: 'tenant.protected' }),
      }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    renderWithProviders(
      <TenantLifecycleMenu
        tenant={MENU_TENANT}
        onSuccess={onSuccess}
        onFailure={onFailure}
      />,
      { operations },
    )

    await openLifecycleMenu(user)
    await user.click(
      await screen.findByRole('menuitem', {
        name: zhCN.tenantLifecycle.deleteLabel,
      }),
    )
    await confirmDelete(user, 'acme')

    await waitFor(() => {
      expect(onFailure).toHaveBeenCalledWith(
        fill(zhCN.tenantLifecycle.failedNamed, {
          name: 'acme',
          reason: zhCN.errors.tenant.protected,
        }),
      )
    })
    expect(onSuccess).not.toHaveBeenCalled()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps focus on the menu trigger and marks it unavailable while its deletion is in flight', async () => {
    const user = userEvent.setup()
    const removed = deferred<void>()
    const operations = createAdminOperations(
      makeAdminBackend({ deleteTenant: () => removed.promise }),
    )
    attachPermissions({ system: ['tenant.manage'] })
    renderWithProviders(
      <TenantLifecycleMenu
        tenant={MENU_TENANT}
        onSuccess={vi.fn()}
        onFailure={vi.fn()}
      />,
      { operations },
    )

    await openLifecycleMenu(user)
    await user.click(
      await screen.findByRole('menuitem', {
        name: zhCN.tenantLifecycle.deleteLabel,
      }),
    )
    await confirmDelete(user, 'acme')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const trigger = screen.getByRole('button', {
      name: fill(zhCN.tenants.actionsAria, { name: 'acme' }),
    })
    expect(trigger).toHaveAttribute('aria-disabled', 'true')
    expect(trigger).toHaveFocus()

    await act(async () => {
      removed.resolve()
    })
  })

  it('renders no menu without tenant.manage, for a personal organization or a tombstone', () => {
    const cases = [
      { permissions: [] as string[], tenant: MENU_TENANT },
      {
        permissions: ['tenant.manage'],
        tenant: tenantFixture({ name: 'alice', kind: 'personal' }),
      },
      {
        permissions: ['tenant.manage'],
        tenant: tenantFixture({ name: 'gone', status: 'deleted' }),
      },
      {
        permissions: ['tenant.manage'],
        tenant: tenantFixture({ name: 'system', system: true }),
      },
    ]
    for (const entry of cases) {
      attachPermissions({ system: entry.permissions })
      const operations = createAdminOperations(makeAdminBackend())
      const rendered = renderWithProviders(
        <TenantLifecycleMenu tenant={entry.tenant} onSuccess={vi.fn()} onFailure={vi.fn()} />,
        { operations },
      )
      expect(screen.queryByRole('button')).toBeNull()
      rendered.unmount()
    }
  })
})
