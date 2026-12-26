import { describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import Typography from '@mui/material/Typography'
import { AccountsPage } from './AccountsPage.js'
import { adminOperations } from './operations.js'
import type { AdminAccount, AdminAccountPage } from './operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import { bindAdminRequest } from '../test-utils/request-rig.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  type AdminBackend,
} from '../test-utils/operations.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import {
  byName,
  confirmDialog,
  COPY_VALUE_TEMPLATE,
  fill,
  NEXT_PAGE_LABEL,
  PANEL_CLOSE_LABEL,
  PREVIOUS_PAGE_LABEL,
  withAccounts,
  search,
  openDetail,
  openCreate,
  CREATE_PANEL_NAME,
  CREATED_GRACE,
  confirmDeleteDialog,
  UNKNOWN_TOTAL_LABEL,
} from '../test-utils/accounts-page.js'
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

function usernameIdentifier(value: string): AdminAccount['identifiers'][number] {
  return {
    id: `id-${value}`,
    kind: 'username',
    value,
    proven: false,
    sign_in: true,
    contact: false,
    default_contact: false,
  }
}

function SecondaryColorProbe() {
  return (
    <Typography data-testid="secondary-color-probe" sx={{ color: 'text.secondary' }}>
      {zhCN.accounts.listRegion}
    </Typography>
  )
}

describe('AccountsPage', () => {
  it('marks the page behind the status filter menu inert', async () => {
    const user = userEvent.setup()
    const operations = withAccounts()
    const { container } = renderWithProviders(<AccountsPage />, {
      operations,
    })
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await screen.findByRole('option', { name: zhCN.accounts.filter.all })
    expect(container).toHaveAttribute('inert')
  })

  it('renders the empty state when no account matches', async () => {
    const operations = withAccounts({
      listAccounts: () => Promise.resolve({ accounts: [], next_cursor: '' }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    expect(await screen.findByText(zhCN.accounts.empty.title)).toBeInTheDocument()
  })

  it('lists accounts and shows their status', async () => {
    const user = userEvent.setup()
    const operations = withAccounts()
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()
    expect(screen.getByText(zhCN.accounts.status.active)).toBeInTheDocument()
  })

  it('renders the display name and username on separate lines with a service-account marker', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [
            accountFixture({
              id: 'acc-user',
              display_name: 'Ada Lovelace',
              identifiers: [usernameIdentifier('ada')],
            }),
            accountFixture({
              id: 'acc-service',
              kind: 'service',
              display_name: 'Deploy bot',
              tenant: 'system',
              identifiers: [],
            }),
            accountFixture({
              id: 'acc-username-only',
              display_name: '',
              identifiers: [usernameIdentifier('solo')],
            }),
          ],
          next_cursor: '',
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)

    const userRow = (
      await screen.findByText('Ada Lovelace')
    ).closest('tr') as HTMLElement
    const displayName = within(userRow).getByText('Ada Lovelace')
    const username = within(userRow).getByText('ada')
    expect(displayName).not.toBe(username)
    expect(displayName).toHaveAttribute('title', 'Ada Lovelace')
    expect(username).toHaveAttribute('title', 'ada')
    expect(
      within(userRow).queryByText(zhCN.serviceAccounts.marker),
    ).toBeNull()
    expect(
      within(userRow).getByRole('button', {
        name: fill(COPY_VALUE_TEMPLATE, { value: 'ada' }),
      }),
    ).toBeInTheDocument()
    expect(
      within(userRow).queryByRole('button', {
        name: fill(COPY_VALUE_TEMPLATE, {
          value: 'Ada Lovelace (ada)',
        }),
      }),
    ).toBeNull()

    const serviceRow = screen
      .getByText('Deploy bot')
      .closest('tr') as HTMLElement
    expect(
      within(serviceRow).getByText(zhCN.serviceAccounts.marker),
    ).toBeInTheDocument()
    expect(
      within(serviceRow).queryByRole('button', {
        name: fill(COPY_VALUE_TEMPLATE, { value: 'Deploy bot' }),
      }),
    ).toBeNull()

    const usernameRow = screen
      .getByText('solo')
      .closest('tr') as HTMLElement
    expect(within(usernameRow).getByText('solo')).toHaveAttribute(
      'title',
      'solo',
    )
    expect(
      within(usernameRow).getByRole('button', {
        name: fill(COPY_VALUE_TEMPLATE, { value: 'solo' }),
      }),
    ).toBeInTheDocument()
  })

  it('renders statuses as tagged labels and dims the identity of inactive rows', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [
            accountFixture({
              id: 'acc-active',
              display_name: 'Active Person',
              status: 'active',
              identifiers: [usernameIdentifier('active')],
            }),
            accountFixture({
              id: 'acc-disabled',
              display_name: 'Disabled Person',
              status: 'disabled',
              identifiers: [usernameIdentifier('disabled')],
            }),
            accountFixture({
              id: 'acc-deleted',
              display_name: 'Deleted Person',
              status: 'deleted',
              identifiers: [usernameIdentifier('deleted')],
            }),
          ],
          next_cursor: '',
        }),
    })
    renderWithProviders(
      <>
        <AccountsPage />
        <SecondaryColorProbe />
      </>,
      { operations },
    )
    await search(user)
    const secondary = getComputedStyle(
      screen.getByTestId('secondary-color-probe'),
    ).color
    const rowOf = (name: string): HTMLElement =>
      screen.getByText(name).closest('tr') as HTMLElement

    const activeRow = rowOf('Active Person')
    const activeChip = within(activeRow)
      .getByText(zhCN.accounts.status.active)
      .closest('.MuiChip-root')
    expect(activeChip?.className).toContain('MuiChip-colorSuccess')
    expect(
      getComputedStyle(within(activeRow).getByText('Active Person')).color,
    ).not.toBe(secondary)
    expect(
      getComputedStyle(within(activeRow).getByText('active')).color,
    ).toBe(secondary)

    for (const [name, username, status] of [
      ['Disabled Person', 'disabled', zhCN.accounts.status.disabled],
      ['Deleted Person', 'deleted', zhCN.accounts.status.deleted],
    ] as const) {
      const row = rowOf(name)
      const chip = within(row).getByText(status).closest('.MuiChip-root')
      expect(chip?.className).toContain('MuiChip-colorDefault')
      expect(getComputedStyle(within(row).getByText(name)).color).toBe(
        secondary,
      )
      expect(getComputedStyle(within(row).getByText(username)).color).toBe(
        secondary,
      )
    }
  })

  it('refuses a short identifier prefix without reading and clears the error on edit', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn<AdminBackend['listAccounts']>(() =>
      Promise.resolve({ accounts: [], next_cursor: '' }),
    )
    const operations = withAccounts({ listAccounts })
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText(zhCN.accounts.empty.title)
    const readsBefore = listAccounts.mock.calls.length
    const input = screen.getByLabelText(zhCN.accounts.identifierLabel)
    await user.type(input, 'ab')
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))

    expect(listAccounts.mock.calls.length).toBe(readsBefore)
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(
      screen.getByText(zhCN.accounts.identifierTooShort),
    ).toBeInTheDocument()
    expect(screen.queryByText(zhCN.accounts.identifierHelper)).toBeNull()
    expect(document.activeElement).toBe(input)

    await user.type(input, 'c')
    expect(input).toHaveAttribute('aria-invalid', 'false')
    expect(
      screen.getByText(zhCN.accounts.identifierHelper),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.accounts.identifierTooShort),
    ).toBeNull()

    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitForCondition(() => {
      expect(listAccounts.mock.calls.length).toBe(readsBefore + 1)
    })
    expect(listAccounts.mock.calls.at(-1)?.[0]).toEqual({
      identifier_prefix: 'abc',
      identifier_kind: 'username',
      limit: 100,
    })
  })

  it('clears both drafts and applied filters from a filtered empty page', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn<AdminBackend['listAccounts']>(() =>
      Promise.resolve({ accounts: [], next_cursor: '' }),
    )
    const operations = withAccounts({ listAccounts })
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText(zhCN.accounts.empty.title)
    expect(
      screen.queryByRole('button', { name: zhCN.accounts.clearFilters }),
    ).toBeNull()
    await user.type(
      screen.getByLabelText(zhCN.accounts.displayNamePrefixLabel),
      'Ada',
    )
    await user.type(screen.getByLabelText(zhCN.accounts.identifierLabel), 'ada')
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(screen.getByLabelText(zhCN.accounts.filter.kind))
    await user.click(
      await screen.findByRole('option', {
        name: zhCN.accounts.create.kind.service,
      }),
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    expect(
      await screen.findByText(zhCN.accounts.emptyFiltered.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.accounts.emptyFiltered.description),
    ).toBeInTheDocument()
    expect(screen.queryByText(zhCN.accounts.empty.title)).toBeNull()
    await waitForCondition(() => {
      expect(listAccounts.mock.calls.at(-1)?.[0]).toEqual({
        identifier_prefix: 'ada',
        identifier_kind: 'username',
        display_name_prefix: 'Ada',
        status: 'disabled',
        kind: 'service',
        limit: 100,
      })
    })

    const identifierInput = screen.getByLabelText(
      zhCN.accounts.identifierLabel,
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.accounts.clearFilters }),
    )

    expect(identifierInput).toHaveValue('')
    expect(
      screen.getByLabelText(zhCN.accounts.displayNamePrefixLabel),
    ).toHaveValue('')
    expect(
      screen.getByRole('combobox', { name: zhCN.accounts.identifierKindLabel }),
    ).toHaveTextContent(zhCN.accounts.identifierKind.username)
    const selectedValue = (label: string): string | null =>
      screen
        .getByRole('combobox', { name: label })
        .parentElement?.querySelector('input')
        ?.getAttribute('value') ?? null
    expect(selectedValue(zhCN.accounts.filter.status)).toBe('')
    expect(selectedValue(zhCN.accounts.filter.kind)).toBe('')
    expect(identifierInput).toHaveFocus()
    await waitForCondition(() => {
      expect(listAccounts.mock.calls.at(-1)?.[0]).toEqual({ limit: 100 })
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: zhCN.accounts.clearFilters }),
      ).toBeNull(),
    )
    expect(
      await screen.findByText(zhCN.accounts.empty.title),
    ).toBeInTheDocument()
  })

  it('keeps a disabled row in view until the next search', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({ id: 'acc-ada', display_name: 'Ada Lovelace' })
    const grace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper',
    })
    const katherine = accountFixture({
      id: 'acc-katherine',
      display_name: 'Katherine Johnson',
    })
    let accounts: AdminAccount[] = [ada, grace, katherine]
    let disabled = false
    let refetch: ReturnType<typeof deferred<AdminAccountPage>> | null = null
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const listAccounts = vi.fn(
      (params?: Parameters<AdminBackend['listAccounts']>[0]) => {
        if (params?.status === 'active') {
          if (disabled) {
            refetch = deferred<AdminAccountPage>()
            return refetch.promise
          }
          return Promise.resolve({
            accounts: accounts.filter((row) => row.status === 'active'),
            next_cursor: '',
          })
        }
        return Promise.resolve({ accounts, next_cursor: '' })
      },
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts,
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          disabled = true
          return Promise.resolve(findAccount(id))
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitForCondition(() => {
      expect(
        listAccounts.mock.calls.some((call) => call[0]?.status === 'active'),
      ).toBe(true)
    })
    await screen.findByText('Grace Hopper')

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await within(panel).findByText(
      fill(zhCN.accounts.statusDisabled, {
        account: byName('Grace Hopper'),
      }),
    )
    await waitForCondition(() => {
      expect(refetch).not.toBeNull()
    })
    await act(async () => {
      refetch?.resolve({
        accounts: [ada, katherine],
        next_cursor: '',
      })
    })

    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const adaRow = screen.getByText('Ada Lovelace').closest('tr') as HTMLElement
    const graceRow = screen
      .getByText('Grace Hopper')
      .closest('tr') as HTMLElement
    const katherineRow = screen
      .getByText('Katherine Johnson')
      .closest('tr') as HTMLElement
    expect(
      adaRow.compareDocumentPosition(graceRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      graceRow.compareDocumentPosition(katherineRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      within(graceRow).getByText(zhCN.accounts.status.disabled),
    ).toBeInTheDocument()

    await user.click(
      within(graceRow).getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const reopened = await screen.findByRole('dialog', {
      name: 'Grace Hopper',
    })
    await user.click(
      within(reopened).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitFor(() => expect(screen.queryByText('Grace Hopper')).toBeNull())
    expect(screen.getByText('Ada Lovelace')).toBeInTheDocument()
    expect(screen.getByText('Katherine Johnson')).toBeInTheDocument()
  })

  it('shows the refetched row when the retained row is still in the result', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({ id: 'acc-ada', display_name: 'Ada Lovelace' })
    const grace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper',
    })
    const renamedGrace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper-Smith',
      status: 'disabled',
    })
    let accounts: AdminAccount[] = [ada, grace]
    let disabled = false
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const listAccounts = vi.fn(
      (params?: Parameters<AdminBackend['listAccounts']>[0]) => {
        if (params?.display_name_prefix === 'Grace') {
          return Promise.resolve({
            accounts: [disabled ? renamedGrace : grace],
            next_cursor: '',
          })
        }
        return Promise.resolve({ accounts, next_cursor: '' })
      },
    )
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts,
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          disabled = true
          return Promise.resolve(findAccount(id))
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.type(
      screen.getByLabelText(zhCN.accounts.displayNamePrefixLabel),
      'Grace',
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await screen.findByText('Grace Hopper')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await within(panel).findByText(
      fill(zhCN.accounts.statusDisabled, {
        account: byName('Grace Hopper'),
      }),
    )
    await waitForCondition(() => {
      expect(
        listAccounts.mock.calls.some(
          (call) => call[0]?.display_name_prefix === 'Grace',
        ),
      ).toBe(true)
      expect(screen.getByText('Grace Hopper-Smith')).toBeInTheDocument()
    })
  })

  it('keeps multiple changed rows in their displayed positions until the next search', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({ id: 'acc-ada', display_name: 'Ada Lovelace' })
    const grace = accountFixture({ id: 'acc-grace', display_name: 'Grace Hopper' })
    const katherine = accountFixture({
      id: 'acc-katherine',
      display_name: 'Katherine Johnson',
    })
    let accounts: AdminAccount[] = [ada, grace, katherine]
    let activeResult: readonly AdminAccount[] = []
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          const result =
            params?.status === 'active'
              ? accounts.filter((row) => row.status === 'active')
              : accounts
          if (params?.status === 'active') {
            activeResult = result
          }
          return Promise.resolve({ accounts: result, next_cursor: '' })
        },
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          return Promise.resolve(findAccount(id))
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await screen.findByText('Grace Hopper')

    const disableRow = async (name: string): Promise<void> => {
      await user.click(
        screen.getByRole('button', {
          name: fill(zhCN.accounts.manageAria, { name }),
        }),
      )
      const panel = await screen.findByRole('dialog', { name })
      await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
      await user.click(
        await screen.findByRole('option', {
          name: zhCN.accounts.status.disabled,
        }),
      )
      await user.click(
        within(panel).getByRole('button', {
          name: zhCN.accounts.status.submit,
        }),
      )
      await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
      await within(panel).findByText(
        fill(zhCN.accounts.statusDisabled, { account: byName(name) }),
      )
      await user.click(
        within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
      )
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    }

    await disableRow('Grace Hopper')
    await waitForCondition(() => {
      expect(activeResult.map((row) => row.id)).toEqual([
        'acc-ada',
        'acc-katherine',
      ])
    })
    await disableRow('Katherine Johnson')
    await waitForCondition(() => {
      expect(activeResult.map((row) => row.id)).toEqual(['acc-ada'])
    })

    const adaRow = screen.getByText('Ada Lovelace').closest('tr') as HTMLElement
    const graceRow = screen
      .getByText('Grace Hopper')
      .closest('tr') as HTMLElement
    const katherineRow = screen
      .getByText('Katherine Johnson')
      .closest('tr') as HTMLElement
    expect(
      adaRow.compareDocumentPosition(graceRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      graceRow.compareDocumentPosition(katherineRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      within(graceRow).getByText(zhCN.accounts.status.disabled),
    ).toBeInTheDocument()
    expect(
      within(katherineRow).getByText(zhCN.accounts.status.disabled),
    ).toBeInTheDocument()
  })

  it('keeps a retained row in its displayed position when its status is written again', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({ id: 'acc-ada', display_name: 'Ada Lovelace' })
    const grace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper',
    })
    const katherine = accountFixture({
      id: 'acc-katherine',
      display_name: 'Katherine Johnson',
    })
    let accounts: AdminAccount[] = [ada, grace, katherine]
    let activeResult: readonly AdminAccount[] = []
    let holdActiveRead = false
    let pendingActive:
      | ReturnType<typeof deferred<AdminAccountPage>>
      | null = null
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          const result =
            params?.status === 'active'
              ? accounts.filter((row) => row.status === 'active')
              : accounts
          if (params?.status === 'active') {
            if (holdActiveRead) {
              pendingActive = deferred<AdminAccountPage>()
              return pendingActive.promise
            }
            activeResult = result
          }
          return Promise.resolve({ accounts: result, next_cursor: '' })
        },
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          return Promise.resolve(findAccount(id))
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await screen.findByText('Grace Hopper')

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    let panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await within(panel).findByText(
      fill(zhCN.accounts.statusDisabled, { account: byName('Grace Hopper') }),
    )
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitForCondition(() => {
      expect(activeResult.map((row) => row.id)).toEqual([
        'acc-ada',
        'acc-katherine',
      ])
    })

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    holdActiveRead = true
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await waitForCondition(() => {
      expect(pendingActive).not.toBeNull()
    })
    await within(panel).findByText(
      fill(zhCN.accounts.statusEnabled, { account: byName('Grace Hopper') }),
    )
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const adaRow = screen.getByText('Ada Lovelace').closest('tr') as HTMLElement
    const graceRow = screen
      .getByText('Grace Hopper')
      .closest('tr') as HTMLElement
    const katherineRow = screen
      .getByText('Katherine Johnson')
      .closest('tr') as HTMLElement
    await waitFor(() => {
      expect(
        within(graceRow).getByText(zhCN.accounts.status.active),
      ).toBeInTheDocument()
    })
    expect(
      adaRow.compareDocumentPosition(graceRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      graceRow.compareDocumentPosition(katherineRow) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()

    await act(async () => {
      pendingActive?.resolve({
        accounts: [ada, { ...grace, status: 'active' }, katherine],
        next_cursor: '',
      })
    })
  })

  it('clears the retained rows when the page changes', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({ id: 'acc-ada', display_name: 'Ada Lovelace' })
    const grace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper',
    })
    const katherine = accountFixture({
      id: 'acc-katherine',
      display_name: 'Katherine Johnson',
    })
    let accounts: AdminAccount[] = [ada, grace, katherine]
    let page0Result: readonly AdminAccount[] = []
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          const pool =
            params?.status === 'active'
              ? accounts.filter((row) => row.status === 'active')
              : accounts
          if (params?.after === 'cursor-1') {
            return Promise.resolve({
              accounts: pool.filter((row) => row.id === 'acc-katherine'),
              next_cursor: '',
            })
          }
          const result = pool.filter((row) => row.id !== 'acc-katherine')
          if (params?.status === 'active') {
            page0Result = result
          }
          return Promise.resolve({ accounts: result, next_cursor: 'cursor-1' })
        },
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          return Promise.resolve(findAccount(id))
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await screen.findByText('Grace Hopper')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await within(panel).findByText(
      fill(zhCN.accounts.statusDisabled, { account: byName('Grace Hopper') }),
    )
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitForCondition(() => {
      expect(page0Result.map((row) => row.id)).toEqual(['acc-ada'])
    })
    expect(screen.getByText('Grace Hopper')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(
      await screen.findByText('Katherine Johnson'),
    ).toBeInTheDocument()
    expect(screen.queryByText('Grace Hopper')).toBeNull()
    await user.click(screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL }))
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText('Grace Hopper')).toBeNull())
  })

  it('clears the retained rows when the filters are cleared', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({
      id: 'acc-ada',
      display_name: 'Ada Lovelace',
      status: 'disabled',
    })
    const grace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper',
    })
    let accounts: AdminAccount[] = [ada, grace]
    let activeResult: readonly AdminAccount[] = []
    let omitGrace = false
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          if (params?.status === 'active') {
            const result = accounts.filter((row) => row.status === 'active')
            activeResult = result
            return Promise.resolve({ accounts: result, next_cursor: '' })
          }
          return Promise.resolve({
            accounts: omitGrace
              ? accounts.filter((row) => row.id !== 'acc-grace')
              : accounts,
            next_cursor: '',
          })
        },
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          return Promise.resolve(findAccount(id))
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Grace Hopper')
    expect(
      screen.queryByRole('button', { name: zhCN.accounts.clearFilters }),
    ).toBeNull()
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    const searchButton = screen.getByRole('button', {
      name: zhCN.accounts.search,
    })
    await user.click(searchButton)
    await screen.findByText('Grace Hopper')
    await waitForCondition(() => {
      expect(activeResult.map((row) => row.id)).toEqual(['acc-grace'])
    })
    expect(
      screen.queryByRole('button', { name: zhCN.accounts.clearFilters }),
    ).toBeNull()
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await within(panel).findByText(
      fill(zhCN.accounts.statusDisabled, { account: byName('Grace Hopper') }),
    )
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitForCondition(() => {
      expect(activeResult).toEqual([])
    })
    const clear = await screen.findByRole('button', {
      name: zhCN.accounts.clearFilters,
    })
    expect(screen.getByText('Grace Hopper')).toBeInTheDocument()
    const relation = searchButton.compareDocumentPosition(clear)
    expect(relation & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(relation & Node.DOCUMENT_POSITION_CONTAINED_BY).toBeFalsy()
    expect(searchButton.parentElement).toBe(clear.parentElement)

    omitGrace = true
    await user.click(clear)

    expect(
      screen.getByLabelText(zhCN.accounts.identifierLabel),
    ).toHaveFocus()
    await waitFor(() => {
      expect(screen.queryByText('Grace Hopper')).toBeNull()
    })
    expect(screen.getByText('Ada Lovelace')).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.accounts.clearFilters }),
    ).toBeNull()
  })

  it('offers clearing the filters on a later page when retained rows keep the list non-empty', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({ id: 'acc-ada', display_name: 'Ada Lovelace' })
    const grace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper',
    })
    let accounts: AdminAccount[] = [ada, grace]
    let pageTwoActive: AdminAccount[] = []
    let omitGrace = false
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          if (params?.status === 'active') {
            const active = accounts.filter((row) => row.status === 'active')
            if (params?.after === 'cursor-1') {
              pageTwoActive = active.filter((row) => row.id === 'acc-grace')
              return Promise.resolve({
                accounts: pageTwoActive,
                next_cursor: '',
              })
            }
            return Promise.resolve({
              accounts: active.filter((row) => row.id === 'acc-ada'),
              next_cursor: 'cursor-1',
            })
          }
          return Promise.resolve({
            accounts: omitGrace
              ? accounts.filter((row) => row.id !== 'acc-grace')
              : accounts,
            next_cursor: '',
          })
        },
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          return Promise.resolve(findAccount(id))
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitForCondition(() => {
      expect(
        screen.getByRole('button', { name: NEXT_PAGE_LABEL }),
      ).not.toHaveAttribute('aria-disabled')
    })
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await within(panel).findByText(
      fill(zhCN.accounts.statusDisabled, { account: byName('Grace Hopper') }),
    )
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitForCondition(() => {
      expect(pageTwoActive).toEqual([])
    })
    expect(screen.getByText('Grace Hopper')).toBeInTheDocument()

    const clear = await screen.findByRole('button', {
      name: zhCN.accounts.clearFilters,
    })
    const searchButton = screen.getByRole('button', {
      name: zhCN.accounts.search,
    })
    const relation = searchButton.compareDocumentPosition(clear)
    expect(relation & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(relation & Node.DOCUMENT_POSITION_CONTAINED_BY).toBeFalsy()
    expect(searchButton.parentElement).toBe(clear.parentElement)

    omitGrace = true
    await user.click(clear)
    expect(
      screen.getByLabelText(zhCN.accounts.identifierLabel),
    ).toHaveFocus()
    await waitFor(() => {
      expect(screen.queryByText('Grace Hopper')).toBeNull()
    })
    expect(screen.getByText('Ada Lovelace')).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.accounts.clearFilters }),
    ).toBeNull()
  })

  it('clears the retained rows when the page refreshes', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({ id: 'acc-ada', display_name: 'Ada Lovelace' })
    const grace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper',
    })
    let accounts: AdminAccount[] = [ada, grace]
    let activeResult: readonly AdminAccount[] = []
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          const result =
            params?.status === 'active'
              ? accounts.filter((row) => row.status === 'active')
              : accounts
          if (params?.status === 'active') {
            activeResult = result
          }
          return Promise.resolve({ accounts: result, next_cursor: '' })
        },
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          return Promise.resolve(findAccount(id))
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await screen.findByText('Grace Hopper')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await within(panel).findByText(
      fill(zhCN.accounts.statusDisabled, { account: byName('Grace Hopper') }),
    )
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitForCondition(() => {
      expect(activeResult.map((row) => row.id)).toEqual(['acc-ada'])
    })
    expect(screen.getByText('Grace Hopper')).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitFor(() => expect(screen.queryByText('Grace Hopper')).toBeNull())
    expect(screen.getByText('Ada Lovelace')).toBeInTheDocument()
  })

  it('clears a retained account when that account is deleted', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({ id: 'acc-ada', display_name: 'Ada Lovelace' })
    const grace = accountFixture({
      id: 'acc-grace',
      display_name: 'Grace Hopper',
    })
    let accounts: AdminAccount[] = [ada, grace]
    let activeResult: readonly AdminAccount[] = []
    const findAccount = (id: string | undefined): AdminAccount => {
      const found = accounts.find((row) => row.id === id)
      if (found === undefined) {
        throw new Error(`unknown account ${id}`)
      }
      return found
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          const result =
            params?.status === 'active'
              ? accounts.filter((row) => row.status === 'active')
              : accounts
          if (params?.status === 'active') {
            activeResult = result
          }
          return Promise.resolve({ accounts: result, next_cursor: '' })
        },
        getAccount: ({ id }) => Promise.resolve(findAccount(id)),
        setAccountStatus: ({ id, status }) => {
          accounts = accounts.map((row) =>
            row.id === id ? { ...row, status } : row,
          )
          return Promise.resolve(findAccount(id))
        },
        deleteAccount: ({ id }) => {
          accounts = accounts.filter((row) => row.id !== id)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await screen.findByText('Grace Hopper')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    let panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await within(panel).findByText(
      fill(zhCN.accounts.statusDisabled, { account: byName('Grace Hopper') }),
    )
    await user.click(
      within(panel).getByRole('button', { name: PANEL_CLOSE_LABEL }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitForCondition(() => {
      expect(activeResult.map((row) => row.id)).toEqual(['acc-ada'])
    })

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(
      await within(panel).findByRole('button', {
        name: zhCN.accounts.deleteTitle,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Grace Hopper' }),
      ).not.toBeInTheDocument(),
    )
    await waitFor(() => expect(screen.queryByText('Grace Hopper')).toBeNull())
    expect(screen.getByText('Ada Lovelace')).toBeInTheDocument()
  })

  it('keeps its short-value and identity columns on one line', async () => {
    // jsdom does no layout, so the proof is `white-space: nowrap` on the
    // rendered cells; the TableContainer scroll absorbs the width.
    const user = userEvent.setup()
    const operations = withAccounts()
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    const statusCell = (await screen.findByText(zhCN.accounts.status.active)).closest('td')
    const nameCell = screen.getByText('Ada Lovelace').closest('td')
    for (const cell of [statusCell, nameCell]) {
      expect(cell).not.toBeNull()
      expect(cell).toHaveStyle({ whiteSpace: 'nowrap' })
    }
    expect(screen.queryByText('acc-1')).toBeNull()
  })

  it('sends the identifier prefix and its kind when the search is submitted', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/auth/accounts') {
        return { accounts: [], next_cursor: '' }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    renderWithProviders(<AccountsPage />, { operations: adminOperations })
    await user.click(screen.getByLabelText(zhCN.accounts.identifierKindLabel))
    await user.click(await screen.findByRole('option', { name: zhCN.accounts.identifierKind.email }))
    await user.type(screen.getByLabelText(zhCN.accounts.identifierLabel), 'ada')
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitForCondition(() => {
      expect(calls).toContainEqual({
        method: 'GET',
        path: '/api/v1/system/auth/accounts',
        query: { identifier_prefix: 'ada', identifier_kind: 'email', limit: 100 },
      })
    })
  })

  it('sends the status and kind filters when the search is submitted', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/auth/accounts') {
        return { accounts: [], next_cursor: '' }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    renderWithProviders(<AccountsPage />, { operations: adminOperations })
    await user.click(screen.getByLabelText(zhCN.accounts.filter.status))
    await user.click(await screen.findByRole('option', { name: zhCN.accounts.status.disabled }))
    await user.click(screen.getByLabelText(zhCN.accounts.filter.kind))
    await user.click(await screen.findByRole('option', { name: zhCN.accounts.create.kind.service }))
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitForCondition(() => {
      expect(calls).toContainEqual({
        method: 'GET',
        path: '/api/v1/system/auth/accounts',
        query: { status: 'disabled', kind: 'service', limit: 100 },
      })
    })
  })

  it('sends the display-name prefix when the search is submitted', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/auth/accounts') {
        return { accounts: [], next_cursor: '' }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    renderWithProviders(<AccountsPage />, { operations: adminOperations })
    await user.type(screen.getByLabelText(zhCN.accounts.displayNamePrefixLabel), 'Ada')
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitForCondition(() => {
      expect(calls).toContainEqual({
        method: 'GET',
        path: '/api/v1/system/auth/accounts',
        query: { display_name_prefix: 'Ada', limit: 100 },
      })
    })
  })

  it('omits the status and kind filters when they are left at all', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (call.path === '/api/v1/system/auth/accounts') {
        return { accounts: [], next_cursor: '' }
      }
      throw new Error(`unexpected request: ${call.path}`)
    })
    renderWithProviders(<AccountsPage />, { operations: adminOperations })
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitForCondition(() => {
      const call = calls.find((entry) => entry.path === '/api/v1/system/auth/accounts')
      expect(call).toBeDefined()
      expect(call?.query ?? {}).toEqual({ limit: 100 })
    })
  })

  it('pages forward and back through the cursor read without repeating a page', async () => {
    const user = userEvent.setup()
    const pages: Record<
      string,
      { accounts: AdminAccount[]; next_cursor: string }
    > = {
      '': {
        accounts: [accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' })],
        next_cursor: 'cursor-1',
      },
      'cursor-1': {
        accounts: [accountFixture({ id: 'acc-2', display_name: 'Grace Hopper' })],
        next_cursor: 'cursor-2',
      },
      'cursor-2': {
        accounts: [
          accountFixture({ id: 'acc-3', display_name: 'Katherine Johnson' }),
        ],
        next_cursor: '',
      },
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) =>
          Promise.resolve(
            pages[params?.after ?? ''] ?? { accounts: [], next_cursor: '' },
          ),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()
    expect(screen.queryByText('Ada Lovelace')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('Katherine Johnson')).toBeInTheDocument()
    expect(screen.queryByText('Grace Hopper')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL }))
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()
    expect(screen.queryByText('Katherine Johnson')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL }))
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()
    expect(screen.queryByText('Grace Hopper')).not.toBeInTheDocument()
  })

  it('drops the list result when the page changes', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) =>
          Promise.resolve(
            params?.after === undefined
              ? {
                  accounts: [
                    accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
                  ],
                  next_cursor: 'cursor-1',
                }
              : {
                  accounts: [
                    accountFixture({ id: 'acc-2', display_name: 'Grace Hopper' }),
                  ],
                  next_cursor: '',
                },
          ),
        createAccount: () => Promise.resolve(accountFixture({ display_name: 'Grace' })),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    const panel = await openCreate(user)
    await user.type(
      within(panel).getByLabelText(zhCN.accounts.create.displayNameLabel),
      'Grace',
    )
    await user.type(
      within(panel).getByLabelText(zhCN.accounts.create.usernameLabel),
      'grace',
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.create.submit }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: CREATE_PANEL_NAME }),
      ).not.toBeInTheDocument(),
    )
    expect(await screen.findByText(CREATED_GRACE)).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()
    expect(screen.queryByText(CREATED_GRACE)).toBeNull()
  })

  it('drops the list result when a filter is submitted', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({
            accounts: [
              accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
            ],
            next_cursor: '',
          }),
        createAccount: () => Promise.resolve(accountFixture({ display_name: 'Grace' })),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    const panel = await openCreate(user)
    await user.type(
      within(panel).getByLabelText(zhCN.accounts.create.displayNameLabel),
      'Grace',
    )
    await user.type(
      within(panel).getByLabelText(zhCN.accounts.create.usernameLabel),
      'grace',
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.create.submit }),
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: CREATE_PANEL_NAME }),
      ).not.toBeInTheDocument(),
    )
    expect(await screen.findByText(CREATED_GRACE)).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText(zhCN.accounts.identifierLabel), {
      target: { value: 'grace' },
    })
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitFor(() => expect(screen.queryByText(CREATED_GRACE)).toBeNull())
  })

  it('names the self-deletion refusal in the panel delete feedback instead of the fallback', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      deleteAccount: () =>
        Promise.reject({
          status: 409,
          code: 'authn.cannot_delete_self',
          message: 'cannot delete self',
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Operator' })
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.deleteTitle }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)

    expect(zhCN.errors.authn.cannot_delete_self).toBeTypeOf('string')
    const alert = await within(panel).findByRole('alert')
    expect(alert).toHaveTextContent(zhCN.errors.authn.cannot_delete_self)
    expect(alert).not.toHaveTextContent(zhCN.errors.unknown)
    expect(screen.getByText('Ada Lovelace')).toBeInTheDocument()
  })

  it('keeps the previous-page control on an empty later page', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) =>
          Promise.resolve(
            params?.after === undefined
              ? {
                  accounts: [
                    accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
                  ],
                  next_cursor: 'cursor-1',
                }
              : { accounts: [], next_cursor: '' },
          ),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))

    const previous = await screen.findByRole('button', {
      name: PREVIOUS_PAGE_LABEL,
    })
    expect(previous).toBeEnabled()

    await user.click(previous)
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()
  })

  it('keeps the previous-page control when a later page fails to read', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) =>
          params?.after === undefined
            ? Promise.resolve({
                accounts: [
                  accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
                ],
                next_cursor: 'cursor-1',
              })
            : Promise.reject(new Error('boom')),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(
      await screen.findByText(zhCN.accounts.error.title),
    ).toBeInTheDocument()

    const previous = screen.getByRole('button', { name: PREVIOUS_PAGE_LABEL })
    expect(previous).toBeEnabled()
    await user.click(previous)
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()
  })

  it('keeps focus on the direction that advanced', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) =>
          Promise.resolve(
            params?.after === undefined
              ? {
                  accounts: [
                    accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
                  ],
                  next_cursor: 'cursor-1',
                }
              : {
                  accounts: [
                    accountFixture({ id: 'acc-2', display_name: 'Grace Hopper' }),
                  ],
                  next_cursor: '',
                },
          ),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()

    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    expect(document.activeElement).toBe(next)
  })

  it('marks the next-page control unavailable on the last page', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({
            accounts: [accountFixture({ display_name: 'Ada Lovelace' })],
            next_cursor: '',
          }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()
    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    expect(next).toHaveAttribute('aria-disabled', 'true')
    expect(next).not.toBeDisabled()
  })

  it('does not advance while the next page is still loading', async () => {
    const user = userEvent.setup()
    let finishSecondPage: (() => void) | undefined
    const calls = bindAdminRequest((call) => {
      if (call.path !== '/api/v1/system/auth/accounts') {
        throw new Error(`unexpected request: ${call.path}`)
      }
      const query = call.query as { readonly after?: string } | undefined
      if (query?.after === undefined) {
        return {
          accounts: [
            accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
          ],
          next_cursor: 'cursor-1',
        }
      }
      return new Promise((resolve) => {
        finishSecondPage = () =>
          resolve({
            accounts: [
              accountFixture({ id: 'acc-2', display_name: 'Grace Hopper' }),
            ],
            next_cursor: '',
          })
      })
    })
    renderWithProviders(<AccountsPage />, { operations: adminOperations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    const next = screen.getByRole('button', { name: NEXT_PAGE_LABEL })
    expect(document.activeElement).toBe(next)
    expect(next).toHaveAttribute('aria-busy', 'true')
    expect(next).toHaveAttribute('aria-disabled', 'true')
    expect(next).not.toBeDisabled()
    fireEvent.click(next)

    const forwardReads = calls.filter(
      (call) =>
        call.method === 'GET' &&
        call.path === '/api/v1/system/auth/accounts' &&
        (call.query as { readonly after?: string } | undefined)?.after ===
          'cursor-1',
    )
    expect(forwardReads).toHaveLength(1)

    await act(async () => {
      finishSecondPage?.()
    })
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()
  })

  it('marks paging in both directions unavailable while a panel delete is in flight', async () => {
    const user = userEvent.setup()
    let finishDelete: (() => void) | undefined
    let reads = 0
    const ada = accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' })
    const grace = accountFixture({ id: 'acc-2', display_name: 'Grace Hopper' })
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          reads += 1
          return Promise.resolve(
            params?.after === undefined
              ? { accounts: [ada], next_cursor: 'cursor-1' }
              : { accounts: [grace], next_cursor: 'cursor-2' },
          )
        },
        getAccount: ({ id }) => {
          const found = id === 'acc-2' ? grace : ada
          return Promise.resolve(found)
        },
        deleteAccount: () =>
          new Promise<void>((resolve) => {
            finishDelete = resolve
          }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await user.click(
      await within(panel).findByRole('button', {
        name: zhCN.accounts.deleteTitle,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)
    await waitFor(() => {
      expect(
        screen.queryByRole('dialog', { name: zhCN.accounts.deleteTitle }),
      ).toBeNull()
    })

    const previous = screen.getByRole('button', {
      name: PREVIOUS_PAGE_LABEL,
      hidden: true,
    })
    const next = screen.getByRole('button', {
      name: NEXT_PAGE_LABEL,
      hidden: true,
    })
    expect(previous).toHaveAttribute('aria-disabled', 'true')
    expect(next).toHaveAttribute('aria-disabled', 'true')
    expect(previous).not.toBeDisabled()
    expect(next).not.toBeDisabled()

    const before = reads
    fireEvent.click(next)
    expect(reads).toBe(before)

    await act(async () => {
      finishDelete?.()
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Grace Hopper' }),
      ).toBeNull(),
    )
    await waitFor(() => {
      expect(next).not.toHaveAttribute('aria-disabled')
    })
    expect(previous).not.toHaveAttribute('aria-disabled')
  })

  it('returns to the first page when a filter is submitted', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (call.path !== '/api/v1/system/auth/accounts') {
        throw new Error(`unexpected request: ${call.path}`)
      }
      const query = call.query as
        | { readonly after?: string; readonly identifier_prefix?: string }
        | undefined
      if (query?.after !== undefined) {
        return {
          accounts: [
            accountFixture({ id: 'acc-9', display_name: 'Grace Hopper' }),
          ],
          next_cursor: '',
        }
      }
      return {
        accounts: [
          accountFixture({
            id: 'acc-1',
            display_name:
              query?.identifier_prefix === undefined
                ? 'Ada Lovelace'
                : 'Ada Filtered',
          }),
        ],
        next_cursor: 'cursor-1',
      }
    })
    renderWithProviders(<AccountsPage />, { operations: adminOperations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()

    await user.type(screen.getByLabelText(zhCN.accounts.identifierLabel), 'ada')
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    expect(await screen.findByText('Ada Filtered')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()

    await user.type(
      screen.getByLabelText(zhCN.accounts.displayNamePrefixLabel),
      'Gr',
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    expect(await screen.findByText('Ada Filtered')).toBeInTheDocument()
    expect(screen.queryByText('Grace Hopper')).not.toBeInTheDocument()

    const reads = calls.filter(
      (call) =>
        call.method === 'GET' &&
        call.path === '/api/v1/system/auth/accounts',
    )
    expect(reads[reads.length - 1]?.query).toEqual({
      identifier_prefix: 'ada',
      identifier_kind: 'username',
      display_name_prefix: 'Gr',
      limit: 100,
    })
  })

  it('drops the previous mark when a filter resets the pager', async () => {
    const user = userEvent.setup()
    const pageZero = deferred<AdminAccountPage>()
    const filteredPageZero = deferred<AdminAccountPage>()
    let hangPageZero = false
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          if (params?.display_name_prefix === 'Gr') {
            return filteredPageZero.promise
          }
          if (params?.after === 'cursor-1') {
            return Promise.resolve({
              accounts: [
                accountFixture({ id: 'acc-2', display_name: 'Grace Hopper' }),
              ],
              next_cursor: '',
            })
          }
          return hangPageZero
            ? pageZero.promise
            : Promise.resolve({
                accounts: [
                  accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
                ],
                next_cursor: 'cursor-1',
              })
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    expect(await screen.findByText('Ada Lovelace')).toBeInTheDocument()

    const pagerButton = (name: string): HTMLElement =>
      screen.getByRole('button', { name })

    await user.click(pagerButton(NEXT_PAGE_LABEL))
    expect(await screen.findByText('Grace Hopper')).toBeInTheDocument()
    await waitForCondition(() =>
      expect(pagerButton(PREVIOUS_PAGE_LABEL)).not.toHaveAttribute(
        'aria-disabled',
      ),
    )
    hangPageZero = true
    await user.click(pagerButton(PREVIOUS_PAGE_LABEL))
    await waitForCondition(() =>
      expect(pagerButton(PREVIOUS_PAGE_LABEL)).toHaveAttribute(
        'aria-busy',
        'true',
      ),
    )
    expect(pagerButton(PREVIOUS_PAGE_LABEL)).toHaveFocus()

    // The search applies a new filter while that read still hangs; the new
    // read belongs to the filter, not to the previous move.
    await user.type(
      screen.getByLabelText(zhCN.accounts.displayNamePrefixLabel),
      'Gr',
    )
    await user.click(screen.getByRole('button', { name: zhCN.accounts.search }))
    await waitForCondition(() =>
      expect(pagerButton(NEXT_PAGE_LABEL)).toHaveAttribute(
        'aria-disabled',
        'true',
      ),
    )
    expect(pagerButton(PREVIOUS_PAGE_LABEL)).not.toHaveAttribute(
      'aria-busy',
      'true',
    )
    expect(pagerButton(PREVIOUS_PAGE_LABEL)).toHaveAttribute(
      'aria-disabled',
      'true',
    )
    expect(pagerButton(NEXT_PAGE_LABEL)).not.toHaveAttribute(
      'aria-busy',
      'true',
    )

    await act(async () => {
      filteredPageZero.resolve({ accounts: [], next_cursor: '' })
      pageZero.resolve({
        accounts: [
          accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
        ],
        next_cursor: 'cursor-1',
      })
    })
  })

  it('shows the range of the rows the page holds without a total count', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({
            accounts: [
              accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
            ],
            next_cursor: 'cursor-1',
          }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    expect(
      screen.getByText(fill(UNKNOWN_TOTAL_LABEL, { from: '1', to: '1' })),
    ).toBeInTheDocument()
  })

  it('has no axe violations on a later page', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) =>
          Promise.resolve(
            params?.after === undefined
              ? {
                  accounts: [
                    accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' }),
                  ],
                  next_cursor: 'cursor-1',
                }
              : {
                  accounts: [
                    accountFixture({ id: 'acc-2', display_name: 'Grace Hopper' }),
                  ],
                  next_cursor: '',
                },
          ),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByRole('button', { name: NEXT_PAGE_LABEL }))
    await screen.findByText('Grace Hopper')
    await expectNoAxeViolations()
  })

  it('renders the retryable error placeholder when the list read fails', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccounts: () => Promise.reject(new Error('boom')),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    expect(
      await screen.findByText(zhCN.accounts.error.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.accounts.error.description),
    ).toBeInTheDocument()
  })

  it('renders the permission placeholder with no retry when the list read is refused with 403', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccounts: () => Promise.reject({ status: 403, code: 'client.http.403' }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.accounts.retry }),
    ).toBeNull()
  })

  it('renders the unavailable placeholder with a retry when the detail read answers 404', async () => {
    const user = userEvent.setup()
    let calls = 0
    const getAccount = () => {
      calls += 1
      return calls === 1
        ? Promise.reject({ status: 404, code: 'client.http.404' })
        : Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' }))
    }
    const operations = withAccounts({ getAccount })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })

    expect(
      await within(panel).findByText(zhCN.detail.notFound.title),
    ).toBeInTheDocument()
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.detail.retry }),
    )
    expect(
      await within(panel).findByText(
        fill(zhCN.accounts.detail.displayNameLine, {
          value: 'Ada Lovelace',
        }),
      ),
    ).toBeInTheDocument()
    expect(calls).toBe(2)
  })

  it('withdraws the stale marker while the list retry is in flight', async () => {
    const user = userEvent.setup()
    let searchedReads = 0
    let releaseRetry: (() => void) | undefined
    const listAccounts = (
      params?: Parameters<AdminBackend['listAccounts']>[0],
    ): ReturnType<AdminBackend['listAccounts']> => {
      if (params?.identifier_prefix === undefined) {
        return Promise.resolve({
          accounts: [accountFixture({ display_name: 'Ada Lovelace' })],
          next_cursor: '',
        })
      }
      searchedReads += 1
      if (searchedReads === 1) {
        return Promise.resolve({
          accounts: [accountFixture({ display_name: 'Ada Lovelace' })],
          next_cursor: '',
        })
      }
      if (searchedReads === 2) {
        return Promise.reject(new Error('refresh failed'))
      }
      return new Promise((resolve) => {
        releaseRetry = () =>
          resolve({
            accounts: [accountFixture({ display_name: 'Ada Lovelace' })],
            next_cursor: '',
          })
      })
    }
    const operations = withAccounts({ listAccounts })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    await screen.findByText('Ada Lovelace')

    await user.click(screen.getByRole('button', { name: zhCN.common.refresh }))
    const stale = await screen.findByRole('alert')
    expect(stale).toHaveTextContent(zhCN.stale.description)

    await user.click(
      within(stale).getByRole('button', { name: zhCN.accounts.retry }),
    )
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(screen.getByText('Ada Lovelace')).toBeInTheDocument()

    await act(async () => {
      releaseRetry?.()
    })
  })

  it('re-reads the account list on refresh', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(() =>
      Promise.resolve({
        accounts: [accountFixture({ display_name: 'Ada Lovelace' })],
        next_cursor: '',
      }),
    )
    const operations = withAccounts({ listAccounts })
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')

    const before = listAccounts.mock.calls.length
    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitFor(() =>
      expect(listAccounts.mock.calls.length).toBe(before + 1),
    )
  })
})

describe('AccountsPage service-account organization column', () => {
  it('shows the owning organization for a service account and leaves a user row empty', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [
            accountFixture({
              id: 'acc-user',
              display_name: 'Ada Lovelace',
              tenant: '',
            }),
            accountFixture({
              id: 'acc-service',
              kind: 'service',
              display_name: 'Build agent',
              tenant: 'system',
            }),
          ],
          next_cursor: '',
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    expect(
      await screen.findByRole('columnheader', {
        name: zhCN.accounts.column.organization,
      }),
    ).toBeInTheDocument()
    await screen.findByText('Ada Lovelace')
    const userRow = screen.getByText('Ada Lovelace').closest('tr') as HTMLElement
    const serviceRow = screen.getByText('Build agent').closest('tr') as HTMLElement
    expect(within(userRow).queryByText('system')).toBeNull()
    expect(within(serviceRow).getByText('system')).toBeInTheDocument()
  })
})
