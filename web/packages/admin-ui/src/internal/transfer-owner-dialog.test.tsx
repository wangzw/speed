import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { useAdminOperations } from '../operations.js'
import type { AdminAccount, AdminMember } from '../operations.js'
import { renderWithProviders } from '../../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
} from '../../test-utils/operations.js'
import { chooseAccount } from '../../test-utils/account-selector.js'
import { fill } from '../../test-utils/accounts-page.js'
import { TransferOwnerDialog } from './transfer-owner-dialog.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

const OWNER = 'acc-1'

const ADA: AdminMember = {
  tenant: 'acme',
  account: OWNER,
  display_name: 'Ada Lovelace',
  username: 'ada',
  active: true,
  joined_at: '2026-01-01T00:00:00Z',
  roles: [],
  source: 'admin',
  sso_exempt: false,
}

const BOB: AdminMember = {
  tenant: 'acme',
  account: 'acc-2',
  display_name: 'Bob Stone',
  username: 'bob',
  active: true,
  joined_at: '2026-01-01T00:00:00Z',
  roles: [],
  source: 'admin',
  sso_exempt: false,
}

const DAN: AdminMember = {
  tenant: 'acme',
  account: 'acc-4',
  display_name: 'Dan Brown',
  username: 'dan',
  active: true,
  joined_at: '2026-01-01T00:00:00Z',
  roles: [],
  source: 'admin',
  sso_exempt: false,
}

const SUSPENDED: AdminMember = {
  tenant: 'acme',
  account: 'acc-3',
  display_name: 'Carol Suspended',
  username: 'carol',
  active: false,
  joined_at: '2026-01-01T00:00:00Z',
  roles: [],
  source: 'admin',
  sso_exempt: false,
}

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

function memberAccount(overrides: Partial<AdminAccount> = {}): AdminAccount {
  return accountFixture({
    identifiers: [
      {
        id: 'id-ada',
        kind: 'username',
        value: 'ada',
        proven: false,
        sign_in: true,
        contact: false,
        default_contact: false,
      },
    ],
    ...overrides,
  })
}

interface DialogProps {
  readonly open?: boolean
  readonly busy?: boolean
  readonly failure?: string | null
  readonly onSubmit?: (account: string, label: string) => void
  readonly onCancel?: () => void
  readonly onClearFailure?: () => void
}

function MemberDialog({
  open = true,
  busy = false,
  failure = null,
  onSubmit = vi.fn(),
  onCancel = vi.fn(),
  onClearFailure,
}: DialogProps) {
  const operations = useAdminOperations()
  return (
    <TransferOwnerDialog
      open={open}
      name="acme"
      displayName="Acme"
      ownerAccount={OWNER}
      source={{
        kind: 'member',
        tenant: 'acme',
        useMembers: operations.useMembers,
      }}
      busy={busy}
      failure={failure}
      onSubmit={onSubmit}
      onCancel={onCancel}
      onClearFailure={onClearFailure}
    />
  )
}

function AccountDialog({
  open = true,
  busy = false,
  failure = null,
  onSubmit = vi.fn(),
  onCancel = vi.fn(),
  onClearFailure,
}: DialogProps) {
  return (
    <TransferOwnerDialog
      open={open}
      name="acme"
      displayName="Acme"
      ownerAccount={OWNER}
      source={{ kind: 'account' }}
      busy={busy}
      failure={failure}
      onSubmit={onSubmit}
      onCancel={onCancel}
      onClearFailure={onClearFailure}
    />
  )
}

describe('TransferOwnerDialog member source', () => {
  it('names the organization, focuses the combobox and starts with no target or query', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: () =>
          Promise.resolve({ members: [ADA, BOB], next_cursor: '' }),
      }),
    )
    renderWithProviders(<MemberDialog />, { operations })

    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByRole('heading', {
        name: fill(zhCN.ownershipTransfer.title, { name: 'Acme' }),
      }),
    ).toBeInTheDocument()
    expect(dialog).toHaveAccessibleDescription(
      zhCN.ownershipTransfer.description,
    )
    const combobox = within(dialog).getByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    await waitFor(() => expect(combobox).toHaveFocus())
    expect(combobox).toHaveValue('')
    expect(
      within(dialog).getByText(zhCN.ownershipTransfer.memberHint),
    ).toBeInTheDocument()
    expect(combobox).toHaveAccessibleDescription(
      zhCN.ownershipTransfer.memberHint,
    )
  })

  it('lists active members without the current owner, asks for 100 and submits once', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    const reads: Array<{ query?: string; limit?: number }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: (_tenant, params) => {
          reads.push({
            ...(params?.query === undefined ? {} : { query: params.query }),
            ...(params?.limit === undefined ? {} : { limit: params.limit }),
          })
          return Promise.resolve({
            members:
              params?.query === undefined
                ? [ADA, SUSPENDED]
                : [ADA, BOB, SUSPENDED],
            next_cursor: '',
          })
        },
      }),
    )
    renderWithProviders(<MemberDialog onSubmit={onSubmit} />, { operations })

    const dialog = await screen.findByRole('dialog')
    const combobox = within(dialog).getByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    await user.click(combobox)
    await user.type(combobox, 'Bob')
    expect(
      await screen.findByRole('option', { name: 'Bob Stone (bob)' }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('option', { name: /Ada Lovelace/ }),
    ).toBeNull()
    expect(
      screen.queryByRole('option', { name: /Carol Suspended/ }),
    ).toBeNull()
    await waitFor(() =>
      expect(reads.some((read) => read.query === 'Bob')).toBe(true),
    )
    for (const read of reads) {
      expect(read.limit).toBe(100)
    }
    await user.click(
      screen.getByRole('option', { name: 'Bob Stone (bob)' }),
    )
    expect(combobox).toHaveValue('Bob Stone (bob)')

    const submit = within(dialog).getByRole('button', {
      name: zhCN.ownershipTransfer.submit,
    })
    expect(submit).toHaveClass(buttonClasses.colorPrimary)
    expect(submit).not.toHaveClass(buttonClasses.colorError)
    await user.click(submit)
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(onSubmit).toHaveBeenCalledWith('acc-2', 'Bob Stone (bob)')
  })

  it('states noOtherMembers without a query and noMatches when a query matches nobody', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: (_tenant, params) =>
          Promise.resolve({
            members:
              params?.query === undefined ? [ADA] : [],
            next_cursor: '',
          }),
      }),
    )
    const rendered = renderWithProviders(<MemberDialog />, { operations })
    const dialog = await screen.findByRole('dialog')
    const combobox = within(dialog).getByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    await user.click(combobox)
    expect(
      await screen.findByText(zhCN.ownershipTransfer.noOtherMembers),
    ).toBeInTheDocument()
    rendered.unmount()

    const queryOperations = createAdminOperations(
      makeAdminBackend({
        listMembers: (_tenant, params) =>
          Promise.resolve({
            members:
              params?.query === undefined ? [BOB] : [],
            next_cursor: '',
          }),
      }),
    )
    renderWithProviders(<MemberDialog />, { operations: queryOperations })
    const queryDialog = await screen.findByRole('dialog')
    const queryCombobox = within(queryDialog).getByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    await user.click(queryCombobox)
    await user.type(queryCombobox, 'zzz')
    expect(
      await screen.findByText(zhCN.ownershipTransfer.noMatches),
    ).toBeInTheDocument()
  })

  it('states membersNarrow when the server reports more matches', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: () =>
          Promise.resolve({ members: [BOB], next_cursor: 'acc-2' }),
      }),
    )
    renderWithProviders(<MemberDialog />, { operations })
    expect(
      await screen.findByText(zhCN.ownershipTransfer.membersNarrow),
    ).toBeInTheDocument()
  })

  it('shows a member read failure and keeps focus on the retry while its re-read is in flight', async () => {
    const user = userEvent.setup()
    const retry = deferred<{
      members: AdminMember[]
      next_cursor: string
    }>()
    let reads = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: () => {
          reads += 1
          return reads === 1
            ? Promise.reject({ status: 500, code: 'client.http.500' })
            : retry.promise
        },
      }),
    )
    renderWithProviders(<MemberDialog />, { operations })

    const dialog = await screen.findByRole('dialog')
    const button = await within(dialog).findByRole('button', {
      name: zhCN.ownershipTransfer.membersRetry,
    })
    expect(
      within(dialog).getByText(zhCN.ownershipTransfer.membersFailed),
    ).toBeInTheDocument()
    await user.click(button)

    await waitFor(() => expect(button).toHaveAttribute('aria-busy', 'true'))
    expect(button).toHaveAttribute('aria-disabled', 'true')
    expect(document.activeElement).toBe(button)

    await act(async () => {
      retry.resolve({ members: [ADA, BOB], next_cursor: '' })
    })
    await waitFor(() =>
      expect(
        screen.queryByText(zhCN.ownershipTransfer.membersFailed),
      ).toBeNull(),
    )
  })

  it('locks the combobox and keeps the submit focused while the request is in flight', async () => {
    const user = userEvent.setup()
    function BusyHost() {
      const [busy, setBusy] = useState(false)
      return (
        <MemberDialog busy={busy} onSubmit={() => setBusy(true)} />
      )
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: () =>
          Promise.resolve({ members: [ADA, BOB], next_cursor: '' }),
      }),
    )
    renderWithProviders(<BusyHost />, { operations })

    const dialog = await screen.findByRole('dialog')
    const member = within(dialog).getByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    await chooseAccount(
      user,
      zhCN.ownershipTransfer.memberLabel,
      'Bob',
      'Bob Stone (bob)',
    )
    const submit = within(dialog).getByRole('button', {
      name: zhCN.ownershipTransfer.submit,
    })
    expect(submit).not.toHaveAttribute('aria-disabled', 'true')

    await user.click(submit)
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    await waitFor(() => expect(submit).toHaveAttribute('aria-busy', 'true'))
    expect(document.activeElement).toBe(submit)
    expect(member).toHaveAttribute('readonly')
    const cancel = within(dialog).getByRole('button', {
      name: zhCN.common.cancel,
    })
    expect(cancel).toHaveAttribute('aria-disabled', 'true')
    await user.click(cancel)
    expect(
      screen.getByRole('heading', {
        name: fill(zhCN.ownershipTransfer.title, { name: 'Acme' }),
      }),
    ).toBeInTheDocument()
  })
})

describe('TransferOwnerDialog account source', () => {
  it('focuses the combobox, lists user accounts and leaves out the current owner', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    const calls: Array<{ readonly kind?: string }> = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: (params) => {
          calls.push(params ?? {})
          const accounts = [
            memberAccount({ id: OWNER, display_name: 'Ada Lovelace' }),
            accountFixture({ id: 'acc-9', display_name: 'Bob' }),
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
    renderWithProviders(<AccountDialog onSubmit={onSubmit} />, { operations })

    const dialog = await screen.findByRole('dialog')
    const combobox = within(dialog).getByRole('combobox', {
      name: zhCN.ownershipTransfer.accountLabel,
    })
    await waitFor(() => expect(combobox).toHaveFocus())
    expect(
      within(dialog).getByText(zhCN.ownershipTransfer.accountHint),
    ).toBeInTheDocument()
    expect(combobox).toHaveAccessibleDescription(
      zhCN.ownershipTransfer.accountHint,
    )

    await user.click(combobox)
    await user.type(combobox, 'B')
    const option = await screen.findByRole('option', { name: 'Bob' })
    expect(screen.queryByRole('option', { name: /Ada Lovelace/ })).toBeNull()
    expect(screen.queryByRole('option', { name: /Build agent/ })).toBeNull()
    expect(calls.length).toBeGreaterThan(0)
    for (const params of calls) {
      expect(params.kind).toBe('user')
    }
    await user.click(option)
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.ownershipTransfer.submit,
      }),
    )
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(onSubmit).toHaveBeenCalledWith('acc-9', 'Bob')
  })
})

describe('TransferOwnerDialog dialog', () => {
  it('keeps the submit unavailable with a reason until a target is chosen', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: () =>
          Promise.resolve({ members: [BOB], next_cursor: '' }),
      }),
    )
    renderWithProviders(<MemberDialog onSubmit={onSubmit} />, { operations })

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
    expect(onSubmit).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(submit)
  })

  it('keeps a failure inside the open dialog and clears it when the target changes', async () => {
    const user = userEvent.setup()
    const FAILURE = '请求被拒绝：目标必须已是这个组织的活跃成员。'
    function FailureHost() {
      const [failure, setFailure] = useState<string | null>(FAILURE)
      return (
        <MemberDialog
          failure={failure}
          onClearFailure={() => setFailure(null)}
        />
      )
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: () =>
          Promise.resolve({ members: [ADA, BOB, DAN], next_cursor: '' }),
      }),
    )
    renderWithProviders(<FailureHost />, { operations })

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByRole('alert')).toHaveTextContent(FAILURE)
    await chooseAccount(
      user,
      zhCN.ownershipTransfer.memberLabel,
      'Bob',
      'Bob Stone (bob)',
    )
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    await waitFor(() =>
      expect(within(dialog).queryByRole('alert')).toBeNull(),
    )
  })

  it('starts with empty target and query every time it opens', async () => {
    const user = userEvent.setup()
    function ReopenHost() {
      const [open, setOpen] = useState(false)
      return (
        <>
          <button type="button" onClick={() => setOpen(true)}>
            open transfer
          </button>
          <MemberDialog open={open} onCancel={() => setOpen(false)} />
        </>
      )
    }
    const operations = createAdminOperations(
      makeAdminBackend({
        listMembers: () =>
          Promise.resolve({ members: [ADA, BOB], next_cursor: '' }),
      }),
    )
    renderWithProviders(<ReopenHost />, { operations })
    await user.click(screen.getByRole('button', { name: 'open transfer' }))
    await chooseAccount(
      user,
      zhCN.ownershipTransfer.memberLabel,
      'Bob',
      'Bob Stone (bob)',
    )
    const combobox = screen.getByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    expect(combobox).toHaveValue('Bob Stone (bob)')
    await user.click(
      screen.getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await user.click(screen.getByRole('button', { name: 'open transfer' }))
    const reopened = await screen.findByRole('combobox', {
      name: zhCN.ownershipTransfer.memberLabel,
    })
    expect(reopened).toHaveValue('')
    expect(
      screen.getByRole('button', { name: zhCN.ownershipTransfer.submit }),
    ).toHaveAttribute('aria-disabled', 'true')
  })
})
