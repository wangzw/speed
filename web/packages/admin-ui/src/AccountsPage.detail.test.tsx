import { describe, expect, it } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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
import {
  fill,
  DETAIL_PANEL_NAME,
  DELETE_ACCOUNT_NAME,
  REVOKE_SESSION_SESS_1_NAME,
  withAccounts,
  sessionFixture,
  revokeSessionName,
  sessionsWithoutRevoked,
  search,
  openDetail,
  deleteRowThroughConfirm,
  confirmDeleteDialog,
  DELETE_CONFIRM_LABEL,
  confirmDialog,
  FORBIDDEN_TEXT,
  SESSION_ROW,
  outsideOf,
  ALL_DETAIL_WRITES,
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

  it('confirms before deleting an account, then deletes it through the bundle', async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const operations = withAccounts({
      deleteAccount: (input) => {
        deleted.push(input.id)
        return Promise.resolve()
      },
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    await screen.findByText('Ada Lovelace')
    await user.click(screen.getByRole('button', { name: DELETE_ACCOUNT_NAME }))
    expect(deleted).toEqual([])
    const dialog = await screen.findByRole('dialog')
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
    })
  }

  it('names the account being deleted by its display name', async () => {
    const user = userEvent.setup()
    const operations = accountsWith(
      accountFixture({ id: DELETE_UUID, display_name: 'Ada Lovelace' }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    await user.click(
      await screen.findByRole('button', {
        name: fill(zhCN.accounts.deleteAria, { name: 'Ada Lovelace' }),
      }),
    )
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
    await search(user)
    await user.click(
      await screen.findByRole('button', {
        name: fill(zhCN.accounts.deleteAria, { name: 'Ada Lovelace (ada)' }),
      }),
    )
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
    await search(user)
    await user.click(
      await screen.findByRole('button', {
        name: fill(zhCN.accounts.deleteAria, { name: 'ada' }),
      }),
    )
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
    await search(user)
    await user.click(
      await screen.findByRole('button', {
        name: fill(zhCN.accounts.deleteAria, { name: 'Ada Lovelace' }),
      }),
    )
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
    await search(user)
    await user.click(
      await screen.findByRole('button', {
        name: fill(zhCN.accounts.deleteAria, { name: '账户不可用' }),
      }),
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

  it('keeps focus on the row delete control while the delete is in flight', async () => {
    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const operations = withAccounts({
      deleteAccount: () =>
        new Promise<void>((resolve) => {
          finish = resolve
        }),
    })
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    await screen.findByText('Ada Lovelace')
    const remove = screen.getByRole('button', { name: DELETE_ACCOUNT_NAME })

    await deleteRowThroughConfirm(user, 'Ada Lovelace')
    await waitFor(() => expect(remove).toHaveFocus())
    await waitFor(() => expect(remove).toHaveAttribute('aria-busy', 'true'))

    await act(async () => {
      finish?.()
    })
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

  it("moves focus to the next row's delete control when a middle row leaves", async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
      accountFixture({ id: 'acc-b', display_name: 'Grace Hopper' }),
      accountFixture({ id: 'acc-c', display_name: 'Cara Diaz' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: listWithoutDeleted(rows, deleted),
        deleteAccount: (input) => {
          deleted.push(input.id)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Grace Hopper')
    const nextRemove = screen.getByRole('button', {
      name: fill(zhCN.accounts.deleteAria, { name: 'Cara Diaz' }),
    })

    await deleteRowThroughConfirm(user, 'Grace Hopper')
    await waitFor(() => expect(nextRemove).toHaveFocus())
  })

  it("moves focus to the previous row's delete control when the last row leaves", async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
      accountFixture({ id: 'acc-b', display_name: 'Grace Hopper' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: listWithoutDeleted(rows, deleted),
        deleteAccount: (input) => {
          deleted.push(input.id)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Grace Hopper')
    const previousRemove = screen.getByRole('button', {
      name: fill(zhCN.accounts.deleteAria, { name: 'Ada Lovelace' }),
    })

    await deleteRowThroughConfirm(user, 'Grace Hopper')
    await waitFor(() => expect(previousRemove).toHaveFocus())
  })

  it('moves focus to the list container when the only row leaves', async () => {
    const user = userEvent.setup()
    const deleted: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: listWithoutDeleted(rows, deleted),
        deleteAccount: (input) => {
          deleted.push(input.id)
          return Promise.resolve()
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Ada Lovelace')

    await deleteRowThroughConfirm(user, 'Ada Lovelace')
    const container = screen.getByRole('group', {
      name: zhCN.accounts.listRegion,
    })
    await waitFor(() => expect(container).toHaveFocus())
  })

  it('marks only the activated account busy and holds its siblings without a reason', async () => {
    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const calls: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
      accountFixture({ id: 'acc-b', display_name: 'Grace Hopper' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: rows, next_cursor: '' }),
        deleteAccount: (input) => {
          calls.push(input.id)
          return new Promise<void>((resolve) => {
            finish = resolve
          })
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await screen.findByText('Grace Hopper')
    const active = screen.getByRole('button', { name: DELETE_ACCOUNT_NAME })
    const sibling = screen.getByRole('button', {
      name: fill(zhCN.accounts.deleteAria, { name: 'Grace Hopper' }),
    })

    await deleteRowThroughConfirm(user, 'Ada Lovelace')

    await waitFor(() => expect(active).toHaveAttribute('aria-busy', 'true'))
    expect(sibling).toHaveAttribute('aria-disabled', 'true')
    expect(sibling).not.toHaveAttribute('aria-busy')
    expect(sibling).not.toHaveAccessibleDescription()
    await user.click(sibling)
    sibling.focus()
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(calls).toEqual(['acc-a'])

    await act(async () => {
      finish?.()
    })
  })

  it('does not take focus back when the operator moved it while the delete was in flight', async () => {
    const user = userEvent.setup()
    let finish: (() => void) | undefined
    const deleted: string[] = []
    const rows = [
      accountFixture({ id: 'acc-a', display_name: 'Ada Lovelace' }),
      accountFixture({ id: 'acc-b', display_name: 'Grace Hopper' }),
    ]
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: listWithoutDeleted(rows, deleted),
        deleteAccount: (input) => {
          deleted.push(input.id)
          return new Promise<void>((resolve) => {
            finish = resolve
          })
        },
      }),
    )
    renderWithProviders(<AccountsPage />, { operations })
    await search(user)
    await screen.findByText('Ada Lovelace')

    await deleteRowThroughConfirm(user, 'Ada Lovelace')
    const elsewhere = screen.getByLabelText(zhCN.accounts.identifierLabel)
    elsewhere.focus()
    expect(elsewhere).toHaveFocus()

    await act(async () => {
      finish?.()
    })
    await waitFor(() => expect(screen.queryByText('Ada Lovelace')).toBeNull())
    expect(elsewhere).toHaveFocus()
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
    renderService(serviceAccount())
    await openDetail(user)
    const panel = await screen.findByRole('dialog', {
      name: 'Ada Lovelace',
    })
    await within(panel).findByText(
      fill(zhCN.accounts.detail.organizationLine, { value: 'system' }),
    )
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
      within(panel).queryByLabelText(zhCN.accounts.removeIdentifier.label),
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
      screen.getByRole('button', {
        name: DELETE_ACCOUNT_NAME,
        hidden: true,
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
      within(panel).getByLabelText(zhCN.accounts.removeIdentifier.label),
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

  it('keeps the reset-MFA and remove-identifier controls for a user row while the detail read is loading', async () => {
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
      within(panel).getByRole('button', { name: zhCN.accounts.resetMFA }),
    ).toBeInTheDocument()
    expect(
      within(panel).getByLabelText(zhCN.accounts.removeIdentifier.label),
    ).toBeInTheDocument()
    pending.resolve(accountFixture({ display_name: 'Ada Lovelace' }))
  })

  it('keeps the reset-MFA and remove-identifier controls for a user row when the detail read fails', async () => {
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
      within(panel).getByLabelText(zhCN.accounts.removeIdentifier.label),
    ).toBeInTheDocument()
  })

  it('hides the reset-MFA and remove-identifier controls for a service row while the detail read is loading', async () => {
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
      within(panel).queryByLabelText(zhCN.accounts.removeIdentifier.label),
    ).toBeNull()
    pending.resolve(serviceAccount())
  })

  it('hides the user-only writes when neither the detail nor the list row gives the kind', async () => {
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
      within(panel).queryByLabelText(zhCN.accounts.removeIdentifier.label),
    ).toBeNull()
    pending.resolve(
      accountFixture({
        id: 'acc-1',
        display_name: 'Ada Lovelace',
        identifiers: [],
      }),
    )
  })
})
