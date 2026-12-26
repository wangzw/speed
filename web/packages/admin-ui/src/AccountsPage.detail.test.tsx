import { describe, expect, it } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { attachSession } from '@speed/auth-core'
import { formatInstant } from '@speed/i18n'
import { chipClasses } from '@mui/material/Chip'
import { buttonClasses } from '@mui/material/Button'
import { AccountsPage } from './AccountsPage.js'
import type { AdminAccount } from './operations.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
} from '../test-utils/operations.js'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import {
  AUTHENTICATED_SNAPSHOT,
  ANONYMOUS_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import {
  fill,
  byName,
  byNameAndIdentifier,
  DETAIL_PANEL_NAME,
  DISPLAY_NAME_OPERATOR,
  DELETE_ACCOUNT_BUTTON_NAME,
  REVOKE_SESSION_SESS_1_NAME,
  withAccounts,
  sessionFixture,
  revokeSessionName,
  sessionsWithoutRevoked,
  search,
  openDetail,
  PANEL_CLOSE_LABEL,
  confirmDeleteDialog,
  DELETE_CONFIRM_LABEL,
  confirmDialog,
  FORBIDDEN_TEXT,
  SESSION_ROW,
  outsideOf,
  ALL_DETAIL_WRITES,
  stepUpRefusal,
} from '../test-utils/accounts-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }

describe('AccountsPage', () => {
  it('opens the account detail with its factors and sessions', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccountFactors: () =>
        Promise.resolve([{ kind: 'totp', label: 'Authenticator', status: 'active' }]),
      listAccountSessions: () =>
        Promise.resolve([
          {
            id: 'sess-1',
            kind: 'refresh',
            client_ip: '203.0.113.7',
            user_agent:
              'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
            assurance: 1,
            auth_time: '2026-10-15T12:00:00Z',
            created_at: '2026-10-15T12:00:00Z',
            last_seen_at: '2026-10-15T12:00:00Z',
            expires_at: '2026-10-16T12:00:00Z',
            revoked: false,
            current: false,
          },
        ]),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    expect(await screen.findByText('Authenticator')).toBeInTheDocument()
    expect(screen.getByText('sess-1')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /服务密钥/ })).toBeNull()
    expect(screen.queryByText(/服务密钥/)).toBeNull()
  })

  it('surfaces a detail sub-read failure instead of an empty table', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccountFactors: () => Promise.reject(new Error('boom')),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    expect(await screen.findByText(zhCN.accounts.factors.error.title)).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.accounts.factors.error.description),
    ).toBeInTheDocument()
  })

  async function openPanelWithDelete(
    user: ReturnType<typeof userEvent.setup>,
    label: string,
  ): Promise<HTMLElement> {
    await search(user)
    await user.click(
      await screen.findByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: label }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: label })
    return within(panel).findByRole('button', {
      name: DELETE_ACCOUNT_BUTTON_NAME,
    })
  }

  it('confirms before deleting an account, then deletes it through the bundle', async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const ada = accountFixture({ display_name: 'Ada Lovelace' })
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [ada], next_cursor: '' }),
      getAccount: () => Promise.resolve(ada),
      deleteAccount: (input) => {
        deleted.push(input.id)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    const deleteButton = await openPanelWithDelete(user, 'Ada Lovelace')
    await user.click(deleteButton)
    expect(deleted).toEqual([])
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    const confirm = within(dialog).getByRole('button', {
      name: DELETE_CONFIRM_LABEL,
    })
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    await user.click(confirm)
    expect(deleted).toEqual([])
    await confirmDeleteDialog(user, dialog)
    await waitForCondition(() => {
      expect(deleted).toEqual(['acc-1'])
    })
  })

  const DELETE_UUID = '01a170b2-7c4d-7e2f-9a11-6b0c2f9e4d31'

  function accountsWith(
    account: AdminAccount,
  ): ReturnType<typeof createAdminOperations> {
    return withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [account], next_cursor: '' }),
      getAccount: () => Promise.resolve(account),
    })
  }

  it('names the account being deleted by its display name', async () => {
    const user = userEvent.setup()
    const operations = accountsWith(
      accountFixture({ id: DELETE_UUID, display_name: 'Ada Lovelace' }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await user.click(await openPanelWithDelete(user, 'Ada Lovelace'))
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    expect(
      within(dialog).getByText(
        fill(zhCN.accounts.deleteMessage, { name: 'Ada Lovelace' }),
      ),
    ).toBeInTheDocument()
  })

  it('names the account being deleted by its display name and first identifier', async () => {
    const user = userEvent.setup()
    const operations = accountsWith(
      accountFixture({
        id: DELETE_UUID,
        display_name: 'Ada Lovelace',
        identifiers: [
          { id: 'id-ada', kind: 'username', value: 'ada', proven: false, sign_in: true, contact: false, default_contact: false },
          { id: 'id-email', kind: 'email', value: 'ada@example.com', proven: false, sign_in: false, contact: false, default_contact: false },
        ],
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await user.click(await openPanelWithDelete(user, 'Ada Lovelace (ada)'))
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    expect(
      within(dialog).getByText(
        fill(zhCN.accounts.deleteMessageWithIdentifier, {
          name: 'Ada Lovelace',
          identifier: 'ada',
        }),
      ),
    ).toBeInTheDocument()
    expect(dialog).not.toHaveTextContent(DELETE_UUID)
  })

  it('names the account being deleted by its first identifier when the display name is empty', async () => {
    const user = userEvent.setup()
    const operations = accountsWith(
      accountFixture({
        id: DELETE_UUID,
        display_name: '',
        identifiers: [
          { id: 'id-ada', kind: 'username', value: 'ada', proven: false, sign_in: true, contact: false, default_contact: false },
          { id: 'id-email', kind: 'email', value: 'ada@example.com', proven: false, sign_in: false, contact: false, default_contact: false },
        ],
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await user.click(await openPanelWithDelete(user, 'ada'))
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    expect(
      within(dialog).getByText(
        fill(zhCN.accounts.deleteMessageByIdentifier, { identifier: 'ada' }),
      ),
    ).toBeInTheDocument()
    expect(dialog).not.toHaveTextContent(DELETE_UUID)
  })

  it('keeps the account UUID out of the delete confirmation', async () => {
    const user = userEvent.setup()
    const operations = accountsWith(
      accountFixture({ id: DELETE_UUID, display_name: 'Ada Lovelace' }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await user.click(await openPanelWithDelete(user, 'Ada Lovelace'))
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    expect(dialog).not.toHaveTextContent(DELETE_UUID)
  })

  it('keeps the account UUID out of the delete confirmation when the account has no display name', async () => {
    const user = userEvent.setup()
    const operations = accountsWith(
      accountFixture({ id: DELETE_UUID, display_name: '' }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await user.click(
      await openPanelWithDelete(user, zhCN.common.accountUnavailable),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    expect(
      within(dialog).getByText(zhCN.accounts.deleteMessageUnnamed),
    ).toBeInTheDocument()
    expect(dialog).not.toHaveTextContent(DELETE_UUID)
  })

  it('confirms before resetting MFA and revoking sessions', async () => {
    const user = userEvent.setup()
    const reset: string[] = []
    const revoked: string[] = []
    const operations = withAccounts({
      resetMFA: (input) => {
        reset.push(input.id)
        return Promise.resolve()
      },
      revokeAccountSessions: (input) => {
        revoked.push(input.id)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    await user.click(await screen.findByRole('button', { name: zhCN.accounts.resetMFA }))
    await confirmDialog(user, zhCN.accounts.resetMFAConfirm)
    await user.click(screen.getByRole('button', { name: zhCN.accounts.revokeSessions }))
    await confirmDialog(user, zhCN.accounts.revokeSessionsConfirm)
    await waitForCondition(() => {
      expect(reset).toEqual(['acc-1'])
      expect(revoked).toEqual(['acc-1'])
    })
  })

  it('marks the caller\'s own session and names the sign-out in both confirmations', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccountSessions: () =>
        Promise.resolve([
          { ...SESSION_ROW, id: 'sess-current', current: true },
          { ...SESSION_ROW, id: 'sess-other' },
        ]),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText('sess-cur')

    const marker = within(panel).getByText(zhCN.accounts.sessions.current)
    expect(
      marker.closest(`.${chipClasses.root}`)?.classList.contains(
        chipClasses.colorPrimary,
      ),
    ).toBe(true)
    const currentRow = marker.closest('tr') as HTMLElement
    expect(currentRow).toHaveTextContent('sess-cur')
    expect(currentRow).not.toHaveTextContent('sess-oth')
    const currentCells = currentRow.querySelectorAll('td')
    expect(currentCells[0]).not.toHaveTextContent(zhCN.accounts.sessions.current)
    expect(currentCells[1]).toHaveTextContent(zhCN.accounts.sessions.current)
    const otherRow = within(panel).getByText('sess-oth').closest('tr')
    expect(within(otherRow as HTMLElement).queryByText(zhCN.accounts.sessions.current)).toBeNull()

    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.revokeSessions }),
    )
    const bulk = await screen.findByRole('dialog', {
      name: zhCN.accounts.revokeSessionsTitle,
    })
    expect(
      within(bulk).getByText(zhCN.accounts.revokeSessionsMessageCurrent),
    ).toBeInTheDocument()
    await user.click(within(bulk).getByRole('button', { name: zhCN.common.cancel }))

    await user.click(
      await within(panel).findByRole('button', {
        name: fill(zhCN.accounts.sessions.revokeAria, {
          id: 'sess-current',
        }),
      }),
    )
    const own = await screen.findByRole('dialog', { name: zhCN.accounts.sessions.revokeTitle })
    expect(
      within(own).getByText(
        fill(zhCN.accounts.sessions.revokeMessageCurrent, {
          id: 'sess-current',
        }),
      ),
    ).toBeInTheDocument()
    await user.click(within(own).getByRole('button', { name: zhCN.common.cancel }))

    await user.click(
      await within(panel).findByRole('button', {
        name: fill(zhCN.accounts.sessions.revokeAria, { id: 'sess-other' }),
      }),
    )
    const other = await screen.findByRole('dialog', { name: zhCN.accounts.sessions.revokeTitle })
    expect(
      within(other).getByText(
        fill(zhCN.accounts.sessions.revokeMessage, { id: 'sess-other' }),
      ),
    ).toBeInTheDocument()
  })

  it('confirms before revoking a session', async () => {
    const user = userEvent.setup()
    const session: string[] = []
    const operations = withAccounts({
      listAccountSessions: () =>
        Promise.resolve([
          {
            id: 'sess-1',
            kind: 'refresh',
            client_ip: '203.0.113.7',
            user_agent:
              'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
            assurance: 1,
            auth_time: '2026-10-15T12:00:00Z',
            created_at: '2026-10-15T12:00:00Z',
            last_seen_at: '2026-10-15T12:00:00Z',
            expires_at: '2026-10-16T12:00:00Z',
            revoked: false,
            current: false,
          },
        ]),
      revokeSession: (input) => {
        session.push(input.sessionId)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    await user.click(screen.getByRole('button', { name: REVOKE_SESSION_SESS_1_NAME }))
    await confirmDialog(user, zhCN.accounts.sessions.revokeConfirm)
    await waitForCondition(() => {
      expect(session).toEqual(['sess-1'])
    })
  })

  it('marks only the activated session busy and holds its siblings without a reason', async () => {
    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const calls: string[] = []
    const operations = withAccounts({
      listAccountSessions: () =>
        Promise.resolve([sessionFixture('sess-1'), sessionFixture('sess-2')]),
      revokeSession: (input) => {
        calls.push(input.sessionId)
        return new Promise<void>((resolve) => {
          finish = resolve
        })
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const active = await screen.findByRole('button', {
      name: revokeSessionName('sess-1'),
    })
    const sibling = screen.getByRole('button', {
      name: revokeSessionName('sess-2'),
    })

    await user.click(active)
    await confirmDialog(user, zhCN.accounts.sessions.revokeConfirm)

    await waitFor(() => expect(active).toHaveAttribute('aria-busy', 'true'))
    expect(sibling).toHaveAttribute('aria-disabled', 'true')
    expect(sibling).not.toHaveAttribute('aria-busy')
    expect(sibling).not.toHaveAccessibleDescription()
    await user.click(sibling)
    sibling.focus()
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(calls).toEqual(['sess-1'])

    await act(async () => {
      finish?.()
    })
  })

  it('keeps focus on the panel delete control while the delete is in flight', async () => {
    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const ada = accountFixture({ display_name: 'Ada Lovelace' })
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [ada], next_cursor: '' }),
      getAccount: () => Promise.resolve(ada),
      deleteAccount: () =>
        new Promise<void>((resolve) => {
          finish = resolve
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    await screen.findByText('Ada Lovelace')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Ada Lovelace' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    const remove = await within(panel).findByRole('button', {
      name: DELETE_ACCOUNT_BUTTON_NAME,
    })

    await user.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)
    await waitFor(() => expect(remove).toHaveFocus())
    await waitFor(() => expect(remove).toHaveAttribute('aria-busy', 'true'))

    await act(async () => {
      finish?.()
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Ada Lovelace' }),
      ).toBeNull(),
    )
  })

  function listWithoutDeleted(
    rows: readonly AdminAccount[],
    deleted: readonly string[],
  ): () => Promise<{ accounts: AdminAccount[]; next_cursor: string }> {
    return () =>
      Promise.resolve({
        accounts: rows.filter((row) => !deleted.includes(row.id)),
        next_cursor: '',
      })
  }

  function rowsBackend(
    rows: readonly AdminAccount[],
    deleted: string[],
    deleteAccount?: (input: { readonly id: string }) => Promise<void>,
  ): ReturnType<typeof createAdminOperations> {
    return createAdminOperations(
      makeAdminBackend({
        listAccounts: listWithoutDeleted(rows, deleted),
        getAccount: ({ id }) => {
          const found = rows.find((row) => row.id === id)
          if (found === undefined) {
            throw new Error(`unknown account ${id}`)
          }
          return Promise.resolve(found)
        },
        deleteAccount:
          deleteAccount ??
          ((input) => {
            deleted.push(input.id)
            return Promise.resolve()
          }),
      }),
    )
  }

  async function deleteRowFromPanel(
    user: ReturnType<typeof userEvent.setup>,
    name: string,
  ): Promise<void> {
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name })
    const remove = await within(panel).findByRole('button', {
      name: DELETE_ACCOUNT_BUTTON_NAME,
    })
    await user.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name })).toBeNull(),
    )
  }

  it("moves focus to the next row's manage control when a middle row leaves", async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
      accountFixture({ id: 'acc-b', display_name: 'Grace Hopper' }),
      accountFixture({ id: 'acc-c', display_name: 'Cara Diaz' }),
    ]
    renderWithProviders(<AccountsPage />, {
      operations: rowsBackend(rows, deleted),
    })
    await screen.findByText('Grace Hopper')

    await deleteRowFromPanel(user, 'Grace Hopper')
    await waitFor(() =>
      expect(
        screen.getByRole('button', {
          name: fill(zhCN.accounts.manageAria, { name: 'Cara Diaz' }),
        }),
      ).toHaveFocus(),
    )
  })

  it("moves focus to the previous row's manage control when the last row leaves", async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
      accountFixture({ id: 'acc-b', display_name: 'Grace Hopper' }),
    ]
    renderWithProviders(<AccountsPage />, {
      operations: rowsBackend(rows, deleted),
    })
    await screen.findByText('Grace Hopper')

    await deleteRowFromPanel(user, 'Grace Hopper')
    await waitFor(() =>
      expect(
        screen.getByRole('button', {
          name: fill(zhCN.accounts.manageAria, { name: 'Ada Lovelace' }),
        }),
      ).toHaveFocus(),
    )
  })

  it('moves focus to the list container when the only row leaves', async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
    ]
    renderWithProviders(<AccountsPage />, {
      operations: rowsBackend(rows, deleted),
    })
    await screen.findByText('Ada Lovelace')

    await deleteRowFromPanel(user, 'Ada Lovelace')
    const container = screen.getByRole('group', {
      name: zhCN.accounts.listRegion,
    })
    await waitFor(() => expect(container).toHaveFocus())
  })

  it('marks the panel busy and ignores close while the delete is in flight', async () => {
    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const calls: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
      accountFixture({ id: 'acc-b', display_name: 'Grace Hopper' }),
    ]
    const operations = rowsBackend(rows, [], (input) => {
      calls.push(input.id)
      return new Promise<void>((resolve) => {
        finish = resolve
      })
    })
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Ada Lovelace' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    const remove = await within(panel).findByRole('button', {
      name: DELETE_ACCOUNT_BUTTON_NAME,
    })
    await user.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)

    await waitFor(() => expect(remove).toHaveAttribute('aria-busy', 'true'))
    const close = within(panel).getByRole('button', {
      name: PANEL_CLOSE_LABEL,
    })
    expect(close).toHaveAttribute('aria-disabled', 'true')
    fireEvent.keyDown(panel, { key: 'Escape' })
    expect(
      screen.getByRole('dialog', { name: 'Ada Lovelace' }),
    ).toBeInTheDocument()
    expect(calls).toEqual(['acc-a'])

    await act(async () => {
      finish?.()
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Ada Lovelace' }),
      ).toBeNull(),
    )
  })

  it('sends no delete when the confirmation is canceled and returns focus to the panel delete control', async () => {
    const user = userEvent.setup()
    const calls: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
    ]
    const operations = rowsBackend(rows, [], (input) => {
      calls.push(input.id)
      return Promise.resolve()
    })
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Ada Lovelace' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    const remove = await within(panel).findByRole('button', {
      name: DELETE_ACCOUNT_BUTTON_NAME,
    })
    await user.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await user.click(within(dialog).getByRole('button', { name: zhCN.common.cancel }))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: zhCN.accounts.deleteTitle }),
      ).toBeNull(),
    )
    expect(calls).toEqual([])
    await waitFor(() => expect(remove).toHaveFocus())
  })

  it("moves focus to the next session's revoke control when a middle session leaves", async () => {
    const user = userEvent.setup()
    const rows = [
      sessionFixture('sess-a'),
      sessionFixture('sess-b'),
      sessionFixture('sess-c'),
    ]
    const revoked: string[] = []
    const operations = withAccounts({
      listAccountSessions: sessionsWithoutRevoked(rows, revoked),
      revokeSession: (input) => {
        revoked.push(input.sessionId)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const next = await screen.findByRole('button', {
      name: revokeSessionName('sess-c'),
    })

    await user.click(
      screen.getByRole('button', { name: revokeSessionName('sess-b') }),
    )
    await confirmDialog(user, zhCN.accounts.sessions.revokeConfirm)

    await waitFor(() => expect(next).toHaveFocus())
  })

  it("moves focus to the previous session's revoke control when the last session leaves", async () => {
    const user = userEvent.setup()
    const rows = [sessionFixture('sess-a'), sessionFixture('sess-b')]
    const revoked: string[] = []
    const operations = withAccounts({
      listAccountSessions: sessionsWithoutRevoked(rows, revoked),
      revokeSession: (input) => {
        revoked.push(input.sessionId)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const previous = await screen.findByRole('button', {
      name: revokeSessionName('sess-a'),
    })

    await user.click(
      screen.getByRole('button', { name: revokeSessionName('sess-b') }),
    )
    await confirmDialog(user, zhCN.accounts.sessions.revokeConfirm)

    await waitFor(() => expect(previous).toHaveFocus())
  })

  it('moves focus to the sessions heading when the only session leaves', async () => {
    const user = userEvent.setup()
    const rows = [sessionFixture('sess-a')]
    const revoked: string[] = []
    const operations = withAccounts({
      listAccountSessions: sessionsWithoutRevoked(rows, revoked),
      revokeSession: (input) => {
        revoked.push(input.sessionId)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const heading = await screen.findByRole('heading', {
      name: zhCN.accounts.sessions.title,
    })

    await user.click(
      screen.getByRole('button', { name: revokeSessionName('sess-a') }),
    )
    await confirmDialog(user, zhCN.accounts.sessions.revokeConfirm)

    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
  })

  it('does not take focus back when the operator moved it while the session revoke was in flight', async () => {
    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const revoked: string[] = []
    const rows = [sessionFixture('sess-a'), sessionFixture('sess-b')]
    const operations = withAccounts({
      listAccountSessions: sessionsWithoutRevoked(rows, revoked),
      revokeSession: (input) => {
        revoked.push(input.sessionId)
        return new Promise<void>((resolve) => {
          finish = resolve
        })
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    await screen.findByRole('button', { name: revokeSessionName('sess-a') })

    await user.click(
      screen.getByRole('button', { name: revokeSessionName('sess-a') }),
    )
    await confirmDialog(user, zhCN.accounts.sessions.revokeConfirm)
    const elsewhere = screen.getByLabelText(
      zhCN.accounts.patch.displayNameLabel,
    )
    elsewhere.focus()
    expect(elsewhere).toHaveFocus()

    await act(async () => {
      finish?.()
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: revokeSessionName('sess-a') }),
      ).toBeNull(),
    )
    expect(elsewhere).toHaveFocus()
  })

  it.each(ALL_DETAIL_WRITES)(
    'renders a $label failure inside the open detail panel, never at page level',
    async ({ operations, drive }) => {
      const user = userEvent.setup()
      const backend = withAccounts(operations(true))
      renderWithProviders(<AccountsPage />, { operations: backend })
      await openDetail(user)
      const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })

      await drive(user, panel)

      const banner = await within(panel).findByRole('alert')
      expect(banner).toHaveTextContent(FORBIDDEN_TEXT)
      expect(outsideOf(panel, '[role="alert"]')).toEqual([])
    },
  )

  it.each(ALL_DETAIL_WRITES)(
    'renders a $label success inside the open detail panel',
    async ({ success, operations, drive }) => {
      const user = userEvent.setup()
      const backend = withAccounts(operations(false))
      renderWithProviders(<AccountsPage />, { operations: backend })
      await openDetail(user)
      const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })

      await drive(user, panel)

      const message = await within(panel).findByText(success)
      expect(message.closest('[role="status"]')).not.toBeNull()
      for (const region of outsideOf(panel, '[role="status"]')) {
        expect(region.textContent).not.toContain(success)
      }
    },
  )
})

describe('AccountsPage panel sections', () => {
  it('groups the account panel into five titled sections followed by the delete section', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccountFactors: () =>
        Promise.resolve([{ kind: 'totp', label: 'Authenticator', status: 'active' }]),
      listAccountSessions: () => Promise.resolve([sessionFixture('sess-1')]),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText(DISPLAY_NAME_OPERATOR)

    expect(
      within(panel)
        .getAllByRole('heading', { level: 3 })
        .map((heading) => heading.textContent),
    ).toEqual([
      zhCN.accounts.section.security,
      zhCN.accounts.section.profile,
      zhCN.accounts.section.identifiers,
      zhCN.accounts.factors.title,
      zhCN.accounts.sessions.title,
      zhCN.accounts.section.delete,
    ])
    const sectionNames = [
      zhCN.accounts.section.security,
      zhCN.accounts.section.profile,
      zhCN.accounts.section.identifiers,
      zhCN.accounts.factors.title,
      zhCN.accounts.sessions.title,
      zhCN.accounts.section.delete,
    ]
    const dividers = Array.from(panel.querySelectorAll('.MuiDivider-root'))
    expect(dividers).toHaveLength(sectionNames.length)
    sectionNames.forEach((name, index) => {
      const section = within(panel).getByRole('region', { name })
      expect(section.previousElementSibling).toBe(dividers[index])
    })

    const security = within(panel).getByRole('region', {
      name: zhCN.accounts.section.security,
    })
    const resetButtons = within(panel).getAllByRole('button', {
      name: zhCN.accounts.resetMFA,
    })
    expect(resetButtons).toHaveLength(1)
    expect(resetButtons[0]).toBeDefined()
    expect(security).toContainElement(resetButtons[0] ?? null)
    const sessions = within(panel).getByRole('region', {
      name: zhCN.accounts.sessions.title,
    })
    const revokeButtons = within(panel).getAllByRole('button', {
      name: zhCN.accounts.revokeSessions,
    })
    expect(revokeButtons).toHaveLength(1)
    expect(revokeButtons[0]).toBeDefined()
    expect(sessions).toContainElement(revokeButtons[0] ?? null)
  })

  it('lists the login identifiers with their markers and removes a non-username item', async () => {
    const user = userEvent.setup()
    const removed: string[] = []
    const view = accountFixture({
      id: 'acc-1',
      display_name: 'Operator',
      identifiers: [
        { id: 'id-ada', kind: 'username', value: 'ada', proven: false, sign_in: true, contact: false, default_contact: false },
        { id: 'ident-ada-email', kind: 'email', value: 'ada@example.com', proven: true, sign_in: true, contact: false, default_contact: false },
        { id: 'id-second-email', kind: 'email', value: 'second@example.com', proven: false, sign_in: false, contact: false, default_contact: false },
      ],
    })
    const operations = withAccounts({
      getAccount: () => Promise.resolve(view),
      removeIdentifier: (input) => {
        removed.push(input.identifier)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Operator (ada)' })
    await within(panel).findByText(zhCN.accounts.section.identifiers)
    const section = within(panel).getByRole('region', {
      name: zhCN.accounts.section.identifiers,
    })
    const rows = within(section).getAllByRole('listitem')
    expect(rows).toHaveLength(3)
    const [usernameRow, provedRow, unprovedRow] = rows as [
      HTMLElement,
      HTMLElement,
      HTMLElement,
    ]

    expect(within(usernameRow).getByText(zhCN.accounts.identifierKind.username)).toBeInTheDocument()
    expect(within(usernameRow).getByText('ada')).toBeInTheDocument()
    expect(within(usernameRow).getByText(zhCN.accounts.identifiers.signIn)).toBeInTheDocument()
    expect(
      within(usernameRow).queryByRole('button', {
        name: fill(zhCN.accounts.identifiers.removeAria, { identifier: 'ada' }),
      }),
    ).toBeNull()

    expect(within(provedRow).getByText('ada@example.com')).toBeInTheDocument()
    expect(within(provedRow).getByText(zhCN.accounts.identifiers.proven)).toBeInTheDocument()
    expect(within(provedRow).getByText(zhCN.accounts.identifiers.signIn)).toBeInTheDocument()
    expect(within(unprovedRow).getByText(zhCN.accounts.identifiers.unproven)).toBeInTheDocument()
    expect(within(unprovedRow).queryByText(zhCN.accounts.identifiers.signIn)).toBeNull()

    await user.click(
      within(provedRow).getByRole('button', {
        name: fill(zhCN.accounts.identifiers.removeAria, { identifier: 'ada@example.com' }),
      }),
    )
    await confirmDialog(user, zhCN.accounts.removeIdentifier.confirmLabel)
    await waitForCondition(() => {
      expect(removed).toEqual(['ident-ada-email'])
    })
    expect(
      await within(panel).findByText(
        fill(zhCN.accounts.identifierRemoved, {
          account: byNameAndIdentifier('Operator', 'ada'),
          loginIdentifier: 'ada@example.com',
        }),
      ),
    ).toBeInTheDocument()
  })

  it('moves focus to the next remaining identifier remove control after one is removed', async () => {
    const user = userEvent.setup()
    const removed: string[] = []
    let identifiers: AdminAccount['identifiers'] = [
      { id: 'ident-a', kind: 'email', value: 'a@example.com', proven: true, sign_in: false, contact: false, default_contact: false },
      { id: 'ident-b', kind: 'email', value: 'b@example.com', proven: true, sign_in: false, contact: false, default_contact: false },
      { id: 'ident-c', kind: 'email', value: 'c@example.com', proven: true, sign_in: false, contact: false, default_contact: false },
    ]
    const operations = withAccounts({
      getAccount: () =>
        Promise.resolve(accountFixture({ display_name: 'Operator', identifiers })),
      removeIdentifier: (input) => {
        removed.push(input.identifier)
        identifiers = identifiers.filter(
          (identifier) => identifier.id !== input.identifier,
        )
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText('b@example.com')
    await user.click(
      within(panel).getByRole('button', {
        name: fill(zhCN.accounts.identifiers.removeAria, {
          identifier: 'b@example.com',
        }),
      }),
    )
    await confirmDialog(user, zhCN.accounts.removeIdentifier.confirmLabel)
    await waitFor(() => {
      expect(
        within(panel).getByRole('button', {
          name: fill(zhCN.accounts.identifiers.removeAria, {
            identifier: 'c@example.com',
          }),
        }),
      ).toHaveFocus()
    })
    expect(removed).toEqual(['ident-b'])
  })

  it('keeps focus in the identifiers section after the last identifier is removed', async () => {
    const user = userEvent.setup()
    let identifiers: AdminAccount['identifiers'] = [
      { id: 'ident-only', kind: 'email', value: 'only@example.com', proven: true, sign_in: false, contact: false, default_contact: false },
    ]
    const operations = withAccounts({
      getAccount: () =>
        Promise.resolve(accountFixture({ display_name: 'Operator', identifiers })),
      removeIdentifier: (input) => {
        identifiers = identifiers.filter(
          (identifier) => identifier.id !== input.identifier,
        )
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText('only@example.com')
    await user.click(
      within(panel).getByRole('button', {
        name: fill(zhCN.accounts.identifiers.removeAria, {
          identifier: 'only@example.com',
        }),
      }),
    )
    await confirmDialog(user, zhCN.accounts.removeIdentifier.confirmLabel)
    await waitFor(() => {
      const section = within(panel).getByRole('region', {
        name: zhCN.accounts.section.identifiers,
      })
      expect(
        within(section).getByText(zhCN.accounts.identifiers.empty),
      ).toBeInTheDocument()
      expect(document.activeElement).not.toBeNull()
      expect(document.activeElement).not.toBe(document.body)
      expect(section).toContainElement(
        document.activeElement as HTMLElement,
      )
      expect(document.activeElement).toHaveAttribute('tabindex', '-1')
    })
  })

  it('lists session kinds and last use from the view under the created column', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccountSessions: () =>
        Promise.resolve([
          {
            ...SESSION_ROW,
            id: 'sess-browser',
            kind: 'browser',
            last_seen_at: '2026-10-15T12:30:00Z',
          },
          {
            ...SESSION_ROW,
            id: 'sess-token',
            kind: 'token',
            last_seen_at: '2026-10-15T13:00:00Z',
            current: true,
          },
        ]),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText('sess-bro')
    const sessions = within(panel).getByRole('region', {
      name: zhCN.accounts.sessions.title,
    })
    expect(
      within(sessions).getByRole('columnheader', {
        name: zhCN.accounts.sessions.column.kind,
      }),
    ).toBeInTheDocument()
    expect(
      within(sessions).getByRole('columnheader', {
        name: zhCN.accounts.sessions.column.lastSeen,
      }),
    ).toBeInTheDocument()
    const browserRow = within(sessions).getByText('sess-bro').closest('tr') as HTMLElement
    const tokenRow = within(sessions).getByText('sess-tok').closest('tr') as HTMLElement
    expect(within(browserRow).getByText(zhCN.sessions.kind.browser)).toBeInTheDocument()
    expect(within(tokenRow).getByText(zhCN.sessions.kind.token)).toBeInTheDocument()
    expect(within(tokenRow).getByText(zhCN.accounts.sessions.current)).toBeInTheDocument()
    expect(
      within(browserRow).getByText(
        formatInstant('2026-10-15T12:30:00Z', 'zh-CN', {
          timeZone: TEST_TIME_ZONE,
        }),
      ),
    ).toBeInTheDocument()
  })

  it('removes the row delete and deletes from the panel, then focuses the next row manage', async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
      accountFixture({ id: 'acc-b', display_name: 'Grace Hopper' }),
      accountFixture({ id: 'acc-c', display_name: 'Cara Diaz' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({
            accounts: rows.filter((row) => !deleted.includes(row.id)),
            next_cursor: '',
          }),
        getAccount: ({ id }) => {
          const found = rows.find((row) => row.id === id)
          if (found === undefined) {
            throw new Error(`unknown account ${id}`)
          }
          return Promise.resolve(found)
        },
        deleteAccount: (input) => {
          deleted.push(input.id)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Grace Hopper')
    const graceRow = screen.getByText('Grace Hopper').closest('tr') as HTMLElement
    expect(
      within(graceRow)
        .getAllByRole('button')
        .map((button) => button.getAttribute('aria-label') ?? button.textContent?.trim()),
    ).toEqual([fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' })])

    await user.click(
      within(graceRow).getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    await within(panel).findByText(
      fill(zhCN.accounts.detail.displayNameLine, { value: 'Grace Hopper' }),
    )
    const section = within(panel).getByRole('region', {
      name: zhCN.accounts.section.delete,
    })
    await user.click(
      within(section).getByRole('button', { name: zhCN.accounts.deleteTitle }),
    )
    const confirm = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, confirm)
    await waitForCondition(() => {
      expect(deleted).toEqual(['acc-b'])
    })
    await waitFor(() => {
      expect(screen.queryByRole('dialog', { name: 'Grace Hopper' })).toBeNull()
    })
    expect(
      await screen.findByText(fill(zhCN.accounts.deleted, { account: byName('Grace Hopper') })),
    ).toBeInTheDocument()
    await waitFor(() => {
      expect(
        screen.getByRole('button', {
          name: fill(zhCN.accounts.manageAria, { name: 'Cara Diaz' }),
        }),
      ).toHaveFocus()
    })
  })

  it('writes the delete success below the list only after the panel exits', async () => {
    const user = userEvent.setup()
    let finishDelete: (() => void) | undefined
    const ada = accountFixture({ id: 'acc-1', display_name: 'Ada Lovelace' })
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [ada], next_cursor: '' }),
      getAccount: () => Promise.resolve(ada),
      deleteAccount: () =>
        new Promise<void>((resolve) => {
          finishDelete = resolve
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    await screen.findByText('Ada Lovelace')
    await user.click(
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Ada Lovelace' }),
      }),
    )
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    await user.click(
      await within(panel).findByRole('button', {
        name: DELETE_ACCOUNT_BUTTON_NAME,
      }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)

    const expected = fill(zhCN.accounts.deleted, {
      account: byName('Ada Lovelace'),
    })
    const successAgainstOpenPanel: number[] = []
    let batches = 0
    const observer = new MutationObserver(() => {
      batches += 1
      const dialogMounted = document.querySelector('[role="dialog"]') !== null
      const successWritten = document.body.textContent?.includes(expected) ?? false
      if (dialogMounted && successWritten) {
        successAgainstOpenPanel.push(batches)
      }
    })
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      characterData: true,
    })

    await act(async () => {
      finishDelete?.()
    })

    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Ada Lovelace' }),
      ).not.toBeInTheDocument(),
    )
    const notice = await screen.findByText(expected)
    observer.disconnect()

    expect(successAgainstOpenPanel).toEqual([])
    expect(notice.closest('[role="dialog"]')).toBeNull()
    expect(notice.closest('[role="status"]')).not.toBeNull()
    const list = screen.getByRole('group', { name: zhCN.accounts.listRegion })
    const region = notice.closest('[role="status"]') as HTMLElement
    const relation = list.compareDocumentPosition(region)
    expect(region).not.toBe(list)
    expect(list.contains(region)).toBe(false)
    expect(relation & Node.DOCUMENT_POSITION_CONTAINED_BY).toBeFalsy()
    expect(relation & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('leaves the status controls and delete off the caller\'s own account', async () => {
    const user = userEvent.setup()
    const principal = AUTHENTICATED_SNAPSHOT.principal
    if (principal === null) {
      throw new Error('the authenticated snapshot carries a principal')
    }
    attachSession(
      createStepUpSession({
        ...AUTHENTICATED_SNAPSHOT,
        principal: { ...principal, account_id: 'acc-1' },
      }),
    )
    try {
      renderWithProviders(<AccountsPage />, { operations: withAccounts() })
      await openDetail(user)
      const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
      await within(panel).findByText(DISPLAY_NAME_OPERATOR)
      expect(within(panel).queryByLabelText(zhCN.accounts.status.label)).toBeNull()
      expect(
        within(panel).queryByRole('button', { name: zhCN.accounts.status.submit }),
      ).toBeNull()
      expect(
        within(panel).queryByRole('button', { name: zhCN.accounts.deleteTitle }),
      ).toBeNull()
      expect(within(panel).getByText(zhCN.accounts.selfNote)).toBeInTheDocument()
      expect(within(panel).getByLabelText(zhCN.accounts.mfa.label)).toBeInTheDocument()
      expect(
        within(panel).getByRole('button', { name: zhCN.accounts.resetMFA }),
      ).toBeInTheDocument()
    } finally {
      attachSession(createStepUpSession(ANONYMOUS_SNAPSHOT))
    }
  })

  it('keeps the status controls and delete on another account\'s panel', async () => {
    const user = userEvent.setup()
    renderWithProviders(<AccountsPage />, { operations: withAccounts() })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: DETAIL_PANEL_NAME })
    await within(panel).findByText(DISPLAY_NAME_OPERATOR)
    expect(within(panel).getByLabelText(zhCN.accounts.status.label)).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: zhCN.accounts.deleteTitle }),
    ).toBeInTheDocument()
    expect(within(panel).queryByText(zhCN.accounts.selfNote)).toBeNull()
  })
})

describe('AccountsPage service-account detail', () => {
  function serviceAccount(
    overrides: Partial<AdminAccount> = {},
  ): AdminAccount {
    return accountFixture({
      id: 'acc-1',
      kind: 'service',
      tenant: 'system',
      display_name: 'Ada Lovelace',
      identifiers: [],
      ...overrides,
    })
  }

  function renderService(
    account: AdminAccount,
    overrides: Record<string, unknown> = {},
  ) {
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [account], next_cursor: '' }),
      getAccount: () => Promise.resolve(account),
      ...overrides,
    })
    renderWithProviders(<AccountsPage />, { operations })
  }

  it('shows the owning organization and offers only disable for an active service account', async () => {
    const user = userEvent.setup()
    const calls: string[] = []
    const row = serviceAccount()
    renderService(row, {
      setAccountStatus: (input: { status: string }) => {
        calls.push(input.status)
        return Promise.resolve({ ...row, status: 'disabled' })
      },
    })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', {
      name: 'Ada Lovelace',
    })
    expect(
      await within(panel).findByText(
        fill(zhCN.accounts.detail.organizationLine, { value: 'system' }),
      ),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByLabelText(zhCN.accounts.status.label),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: zhCN.accounts.status.submit }),
    ).toBeNull()
    const disable = within(panel).getByRole('button', {
      name: zhCN.accounts.status.disableAction,
    })
    await user.click(disable)
    const title = fill(zhCN.accounts.disableServiceAccountConfirm.title, {
      account: fill(zhCN.common.accountReference.name, {
        name: 'Ada Lovelace',
      }),
    })
    expect(title).toContain('「Ada Lovelace」')
    expect(title).not.toContain('“「')
    expect(title).not.toContain('"「')
    const dialog = await screen.findByRole('dialog', { name: title })
    expect(
      within(dialog).getByText(zhCN.accounts.disableServiceAccountConfirm.message),
    ).toBeInTheDocument()
    expect(zhCN.accounts.disableServiceAccountConfirm.message).toContain(
      '只能在它所属组织的服务账户页重新启用',
    )
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.accounts.disableServiceAccountConfirm.confirmLabel,
    })
    expect(confirm).toHaveClass(buttonClasses.colorError)
    expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
    await user.click(within(dialog).getByRole('button', { name: zhCN.common.cancel }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: title })).not.toBeInTheDocument(),
    )
    expect(calls).toEqual([])
    await user.click(disable)
    const again = await screen.findByRole('dialog', { name: title })
    await user.click(
      within(again).getByRole('button', {
        name: zhCN.accounts.disableServiceAccountConfirm.confirmLabel,
      }),
    )
    await waitForCondition(() => expect(calls).toEqual(['disabled']))
  })

  it('names the service-account disable confirmation in en-US with one pair of quotes', async () => {
    const user = userEvent.setup()
    const row = serviceAccount()
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [row], next_cursor: '' }),
      getAccount: () => Promise.resolve(row),
    })
    renderWithProviders(<AccountsPage />, {
      operations,
      language: 'en-US',
    })
    await user.type(
      screen.getByLabelText(enUS.accounts.identifierLabel),
      'ada',
    )
    await user.click(screen.getByRole('button', { name: enUS.accounts.search }))
    await screen.findByText('Ada Lovelace')
    await user.click(
      screen.getByRole('button', {
        name: fill(enUS.accounts.manageAria, { name: 'Ada Lovelace' }),
      }),
    )
    const panel = await screen.findByRole('dialog', {
      name: 'Ada Lovelace',
    })
    await user.click(
      within(panel).getByRole('button', {
        name: enUS.accounts.status.disableAction,
      }),
    )
    const title = fill(enUS.accounts.disableServiceAccountConfirm.title, {
      account: fill(enUS.common.accountReference.name, {
        name: 'Ada Lovelace',
      }),
    })
    expect(title).toBe('Disable service account "Ada Lovelace"')
    const dialog = await screen.findByRole('dialog', { name: title })
    expect(
      within(dialog).getByRole('button', {
        name: enUS.accounts.disableServiceAccountConfirm.confirmLabel,
      }),
    ).toBeInTheDocument()
  })

  it('keeps the status control unavailable with the corrected note for a disabled service account', async () => {
    const user = userEvent.setup()
    renderService(serviceAccount({ status: 'disabled' }))
    await openDetail(user)
    const panel = await screen.findByRole('dialog', {
      name: 'Ada Lovelace',
    })
    const enable = await within(panel).findByRole('button', {
      name: zhCN.accounts.status.enableAction,
    })
    expect(enable).toHaveAttribute('aria-disabled', 'true')
    expect(enable).toHaveAccessibleDescription(
      zhCN.accounts.status.serviceAccountDisabledNote,
    )
    expect(zhCN.accounts.status.serviceAccountDisabledNote).toContain(
      '所属组织的服务账户页',
    )
    expect(
      within(panel).queryByLabelText(zhCN.accounts.status.label),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: zhCN.accounts.status.submit }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.accounts.status.disableAction,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByText(zhCN.accounts.status.active),
    ).toBeNull()
  })

  it('hides the identifier, password and multi-factor writes for a service account', async () => {
    const user = userEvent.setup()
    const factorsReads: string[] = []
    renderService(serviceAccount(), {
      listAccountFactors: (query: { readonly id?: string }) => {
        factorsReads.push(query.id ?? '')
        return Promise.resolve([])
      },
    })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', {
      name: 'Ada Lovelace',
    })
    await within(panel).findByText(
      fill(zhCN.accounts.detail.organizationLine, { value: 'system' }),
    )
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.accounts.factors.title,
      }),
    ).toBeNull()
    expect(factorsReads).toEqual([])
    expect(
      within(panel).queryByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeNull()
    expect(
      within(panel).queryByLabelText(zhCN.accounts.mfa.label),
    ).toBeNull()
    expect(
      within(panel).queryByLabelText(zhCN.accounts.password.label),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.accounts.addIdentifier.submit,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.accounts.section.identifiers,
      }),
    ).toBeNull()
    // Display name, sessions and delete stay.
    expect(
      within(panel).getByLabelText(zhCN.accounts.patch.displayNameLabel),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('heading', {
        name: zhCN.accounts.sessions.title,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', {
        name: DELETE_ACCOUNT_BUTTON_NAME,
      }),
    ).toBeInTheDocument()
  })

  it('keeps every write and both status options for a user account', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [accountFixture({ display_name: 'Ada Lovelace' })],
          next_cursor: '',
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', {
      name: DETAIL_PANEL_NAME,
    })
    await within(panel).findByText(
      fill(zhCN.accounts.detail.displayNameLine, { value: 'Operator' }),
    )
    expect(
      within(panel).getByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByLabelText(zhCN.accounts.mfa.label),
    ).toBeInTheDocument()
    expect(
      within(panel).getByLabelText(zhCN.accounts.password.label),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', {
        name: zhCN.accounts.addIdentifier.submit,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('region', {
        name: zhCN.accounts.section.identifiers,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText(zhCN.accounts.identifiers.empty),
    ).toBeInTheDocument()
    await user.click(within(panel).getByLabelText(zhCN.accounts.status.label))
    expect(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('option', { name: zhCN.accounts.status.disabled }),
    ).toBeInTheDocument()
  })
})

describe('AccountsPage fix-round blocking cases', () => {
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

  function serviceAccount(
    overrides: Partial<AdminAccount> = {},
  ): AdminAccount {
    return accountFixture({
      id: 'acc-1',
      kind: 'service',
      tenant: 'system',
      display_name: 'Ada Lovelace',
      identifiers: [],
      ...overrides,
    })
  }

  it('keeps focus on the service account disable control after the status becomes disabled', async () => {
    const user = userEvent.setup()
    let status: 'active' | 'disabled' = 'active'
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [serviceAccount({ status: 'active' })],
          next_cursor: '',
        }),
      getAccount: () =>
        Promise.resolve(serviceAccount({ status })),
      setAccountStatus: (input) => {
        status = input.status
        return Promise.resolve(serviceAccount({ status }))
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    const disable = await within(panel).findByRole('button', {
      name: zhCN.accounts.status.disableAction,
    })
    await user.click(disable)
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.accounts.disableServiceAccountConfirm.confirmLabel,
      }),
    )
    const after = await within(panel).findByRole('button', {
      name: zhCN.accounts.status.enableAction,
    })
    await waitFor(() => expect(after).toHaveFocus())
    expect(after).toHaveAttribute('aria-disabled', 'true')
    expect(after).toHaveAccessibleDescription(
      zhCN.accounts.status.serviceAccountDisabledNote,
    )
    expect(zhCN.accounts.status.serviceAccountDisabledNote).toContain(
      '所属组织的服务账户页',
    )
  })

  it('keeps the reset-MFA control and the detail loading placeholder for a user row while the detail read is loading', async () => {
    const user = userEvent.setup()
    const pending = deferred<AdminAccount>()
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [
            accountFixture({
              id: 'acc-1',
              kind: 'user',
              display_name: 'Ada Lovelace',
              identifiers: [],
            }),
          ],
          next_cursor: '',
        }),
      getAccount: () => pending.promise,
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    expect(
      within(panel).getByRole('heading', { name: zhCN.accounts.factors.title }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('heading', { name: zhCN.accounts.sessions.title }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: DELETE_ACCOUNT_BUTTON_NAME }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('status', { name: zhCN.accounts.detail.loading }),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.accounts.section.identifiers,
      }),
    ).toBeNull()
    pending.resolve(
      accountFixture({
        id: 'acc-1',
        kind: 'user',
        display_name: 'Ada Lovelace',
        identifiers: [],
      }),
    )
    expect(
      await within(panel).findByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeInTheDocument()
    expect(
      await within(panel).findByRole('heading', {
        name: zhCN.accounts.section.identifiers,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', {
        name: zhCN.accounts.addIdentifier.submit,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('heading', { name: zhCN.accounts.section.security }),
    ).toBeInTheDocument()
  })

  it('keeps the reset-MFA control and the detail error placeholder for a user row when the detail read fails', async () => {
    const user = userEvent.setup()
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [
            accountFixture({
              id: 'acc-1',
              kind: 'user',
              display_name: 'Ada Lovelace',
              identifiers: [],
            }),
          ],
          next_cursor: '',
        }),
      getAccount: () =>
        Promise.reject({ status: 500, code: 'client.http.500' }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    expect(
      await within(panel).findByText(zhCN.accounts.detail.error.title),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('heading', { name: zhCN.accounts.factors.title }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('heading', { name: zhCN.accounts.sessions.title }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: DELETE_ACCOUNT_BUTTON_NAME }),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByRole('heading', { name: zhCN.accounts.section.profile }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.accounts.section.identifiers,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.accounts.addIdentifier.submit,
      }),
    ).toBeNull()
  })

  it('keeps focus on the reset-MFA control when the detail read resolves during the write', async () => {
    const user = userEvent.setup()
    const detail = deferred<AdminAccount>()
    const reset = deferred<void>()
    const ada = accountFixture({
      id: 'acc-1',
      kind: 'user',
      display_name: 'Ada Lovelace',
      identifiers: [],
    })
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [ada], next_cursor: '' }),
      getAccount: () => detail.promise,
      resetMFA: () => reset.promise,
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    const resetButton = within(panel).getByRole('button', {
      name: zhCN.accounts.resetMFA,
    })
    await user.click(resetButton)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.resetMFATitle,
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.accounts.resetMFAConfirm,
      }),
    )
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    await waitFor(() => expect(resetButton).toHaveFocus())

    await act(async () => {
      detail.resolve(ada)
    })
    expect(
      await within(panel).findByRole('heading', {
        name: zhCN.accounts.section.identifiers,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBe(resetButton)
    expect(document.activeElement).toBe(resetButton)

    await act(async () => {
      reset.resolve()
    })
    expect(
      await within(panel).findByText(
        fill(zhCN.accounts.mfaReset, { account: byName('Ada Lovelace') }),
      ),
    ).toBeInTheDocument()
    expect(resetButton).toBeInTheDocument()
    expect(document.activeElement).toBe(resetButton)
  })

  it('keeps the reset-MFA control mounted when the detail read resolves while its confirmation is open', async () => {
    const user = userEvent.setup()
    const detail = deferred<AdminAccount>()
    const ada = accountFixture({
      id: 'acc-1',
      kind: 'user',
      display_name: 'Ada Lovelace',
      identifiers: [],
    })
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [ada], next_cursor: '' }),
      getAccount: () => detail.promise,
      resetMFA: () => Promise.resolve(),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    const resetButton = within(panel).getByRole('button', {
      name: zhCN.accounts.resetMFA,
    })
    await user.click(resetButton)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.resetMFATitle,
    })

    await act(async () => {
      detail.resolve(ada)
    })
    expect(
      await within(panel).findByRole('heading', {
        name: zhCN.accounts.section.identifiers,
        hidden: true,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', {
        name: zhCN.accounts.resetMFA,
        hidden: true,
      }),
    ).toBe(resetButton)
    expect(resetButton).toBeInTheDocument()

    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.accounts.resetMFAConfirm,
      }),
    )
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    await waitFor(() => expect(resetButton).toHaveFocus())
    expect(panel).toContainElement(resetButton)
    expect(
      await within(panel).findByText(
        fill(zhCN.accounts.mfaReset, { account: byName('Ada Lovelace') }),
      ),
    ).toBeInTheDocument()
    expect(document.activeElement).toBe(resetButton)
  })

  it('keeps the reset-MFA control mounted when the detail read resolves while the step-up dialog is open', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const detail = deferred<AdminAccount>()
    const ada = accountFixture({
      id: 'acc-1',
      kind: 'user',
      display_name: 'Ada Lovelace',
      identifiers: [],
    })
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({ accounts: [ada], next_cursor: '' }),
      getAccount: () => detail.promise,
      resetMFA: () => Promise.reject(stepUpRefusal()),
    })
    renderWithProviders(<AccountsPage />, { operations, session })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    const resetButton = within(panel).getByRole('button', {
      name: zhCN.accounts.resetMFA,
    })
    await user.click(resetButton)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.resetMFATitle,
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.accounts.resetMFAConfirm,
      }),
    )
    const challenge = await screen.findByRole('dialog', {
      name: zhCN.stepUp.title,
    })

    await act(async () => {
      detail.resolve(ada)
    })
    expect(
      await within(panel).findByRole('heading', {
        name: zhCN.accounts.section.identifiers,
        hidden: true,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', {
        name: zhCN.accounts.resetMFA,
        hidden: true,
      }),
    ).toBe(resetButton)
    expect(resetButton).toBeInTheDocument()

    await user.click(
      within(challenge).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() => expect(challenge).not.toBeInTheDocument())
    await waitFor(() => expect(resetButton).toHaveFocus())
    expect(panel).toContainElement(resetButton)
  })

  it('hides the user-only write sections for a service row while the detail read is loading', async () => {
    const user = userEvent.setup()
    const pending = deferred<AdminAccount>()
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [serviceAccount()],
          next_cursor: '',
        }),
      getAccount: () => pending.promise,
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    expect(
      within(panel).queryByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: DELETE_ACCOUNT_BUTTON_NAME }),
    ).not.toBeNull()
    pending.resolve(serviceAccount())
    expect(
      await within(panel).findByRole('button', {
        name: zhCN.accounts.status.disableAction,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('button', {
        name: DELETE_ACCOUNT_BUTTON_NAME,
      }),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByRole('heading', { name: zhCN.accounts.section.identifiers }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeNull()
  })

  it('does not mount the factors section or read factors while the account kind is unknown', async () => {
    const user = userEvent.setup()
    const pending = deferred<AdminAccount>()
    const factorsReads: string[] = []
    const rowWithoutKind: Record<string, unknown> = {
      ...accountFixture({
        id: 'acc-1',
        display_name: 'Ada Lovelace',
        identifiers: [],
      }),
    }
    delete rowWithoutKind.kind
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [rowWithoutKind as unknown as AdminAccount],
          next_cursor: '',
        }),
      getAccount: () => pending.promise,
      listAccountFactors: (query: { readonly id?: string }) => {
        factorsReads.push(query.id ?? '')
        return Promise.resolve([])
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.accounts.factors.title,
      }),
    ).toBeNull()
    expect(factorsReads).toEqual([])
    expect(
      within(panel).queryByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeNull()
    pending.resolve(
      accountFixture({
        id: 'acc-1',
        kind: 'user',
        display_name: 'Ada Lovelace',
        identifiers: [],
      }),
    )
    expect(
      await within(panel).findByRole('heading', {
        name: zhCN.accounts.factors.title,
      }),
    ).toBeInTheDocument()
    await waitForCondition(() => {
      expect(factorsReads).toEqual(['acc-1'])
    })
  })

  it('defers the write sections until the detail read gives the account kind', async () => {
    const user = userEvent.setup()
    const pending = deferred<AdminAccount>()
    const rowWithoutKind: Record<string, unknown> = {
      ...accountFixture({
        id: 'acc-1',
        display_name: 'Ada Lovelace',
        identifiers: [],
      }),
    }
    delete rowWithoutKind.kind
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: [rowWithoutKind as unknown as AdminAccount],
          next_cursor: '',
        }),
      getAccount: () => pending.promise,
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    expect(
      within(panel).queryByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('heading', { name: zhCN.accounts.section.security }),
    ).toBeNull()
    pending.resolve(
      accountFixture({
        id: 'acc-1',
        display_name: 'Ada Lovelace',
        identifiers: [],
      }),
    )
    expect(
      await within(panel).findByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByRole('heading', { name: zhCN.accounts.section.identifiers }),
    ).toBeInTheDocument()
  })

  it('keeps deletion unavailable while another detail write is in flight', async () => {
    const user = userEvent.setup()
    const statusWrite = deferred<AdminAccount>()
    const deleted: string[] = []
    const ada = accountFixture({
      id: 'acc-1',
      kind: 'user',
      display_name: 'Ada Lovelace',
      identifiers: [],
      status: 'active',
    })
    const operations = withAccounts({
      listAccounts: () =>
        Promise.resolve({
          accounts: deleted.includes(ada.id) ? [] : [ada],
          next_cursor: '',
        }),
      getAccount: () => Promise.resolve(ada),
      setAccountStatus: () => statusWrite.promise,
      deleteAccount: (input) => {
        deleted.push(input.id)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await openDetail(user)
    const panel = await screen.findByRole('dialog', { name: 'Ada Lovelace' })
    await user.click(
      await within(panel).findByLabelText(zhCN.accounts.status.label),
    )
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.disabled }),
    )
    const submit = within(panel).getByRole('button', {
      name: zhCN.accounts.status.submit,
    })
    await user.click(submit)
    await confirmDialog(user, zhCN.accounts.disableConfirm.confirmLabel)
    await waitFor(() => expect(submit).toHaveAttribute('aria-busy', 'true'))

    const remove = within(panel).getByRole('button', {
      name: DELETE_ACCOUNT_BUTTON_NAME,
    })
    expect(remove).toHaveAttribute('aria-disabled', 'true')
    expect(remove).not.toBeDisabled()
    remove.focus()
    expect(remove).toHaveFocus()
    await user.click(remove)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(
      screen.queryByRole('dialog', { name: zhCN.accounts.deleteTitle }),
    ).toBeNull()
    expect(deleted).toEqual([])

    await act(async () => {
      statusWrite.resolve({ ...ada, status: 'disabled' })
    })
    await waitFor(() =>
      expect(remove).not.toHaveAttribute('aria-disabled'),
    )
    await user.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Ada Lovelace' }),
      ).toBeNull(),
    )
    expect(deleted).toEqual(['acc-1'])
  })

  it('does not restore a deleted account when a status write settles after the deletion', async () => {
    const user = userEvent.setup()
    const ada = accountFixture({
      id: 'acc-ada',
      kind: 'user',
      display_name: 'Ada Lovelace',
      identifiers: [],
      status: 'active',
    })
    const grace = accountFixture({
      id: 'acc-grace',
      kind: 'user',
      display_name: 'Grace Hopper',
      identifiers: [],
      status: 'active',
    })
    let accounts: AdminAccount[] = [ada, grace]
    let activeResult: readonly AdminAccount[] = []
    const statusWrite = deferred<AdminAccount>()
    let statusCall = 0
    let finishDelete: (() => void) | undefined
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
        setAccountStatus: (input) => {
          statusCall += 1
          if (statusCall === 1) {
            accounts = accounts.map((row) =>
              row.id === input.id ? { ...row, status: input.status } : row,
            )
            return Promise.resolve(findAccount(input.id))
          }
          return statusWrite.promise
        },
        deleteAccount: ({ id }) =>
          new Promise<void>((resolve) => {
            finishDelete = () => {
              accounts = accounts.filter((row) => row.id !== id)
              resolve()
            }
          }),
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Grace Hopper')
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
    await user.click(
      await within(panel).findByLabelText(zhCN.accounts.status.label),
    )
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
      screen.getByRole('button', {
        name: fill(zhCN.accounts.manageAria, { name: 'Grace Hopper' }),
      }),
    )
    panel = await screen.findByRole('dialog', { name: 'Grace Hopper' })
    const remove = await within(panel).findByRole('button', {
      name: DELETE_ACCOUNT_BUTTON_NAME,
    })
    await user.click(remove)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.accounts.deleteTitle,
    })
    await confirmDeleteDialog(user, dialog)
    await waitFor(() => expect(remove).toHaveAttribute('aria-busy', 'true'))

    await user.click(
      await within(panel).findByLabelText(zhCN.accounts.status.label),
    )
    await user.click(
      await screen.findByRole('option', { name: zhCN.accounts.status.active }),
    )
    await user.click(
      within(panel).getByRole('button', { name: zhCN.accounts.status.submit }),
    )
    await waitFor(() =>
      expect(
        within(panel).getByRole('button', {
          name: zhCN.accounts.status.submit,
        }),
      ).toHaveAttribute('aria-busy', 'true'),
    )

    await act(async () => {
      finishDelete?.()
    })
    await waitFor(() => expect(remove).not.toHaveAttribute('aria-busy'))
    await act(async () => {
      statusWrite.resolve({ ...grace, status: 'active' })
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Grace Hopper' }),
      ).toBeNull(),
    )
    const listRegion = screen.getByRole('group', {
      name: zhCN.accounts.listRegion,
    })
    expect(within(listRegion).queryByText('Grace Hopper')).toBeNull()
    expect(within(listRegion).getByText('Ada Lovelace')).toBeInTheDocument()
  })
})
