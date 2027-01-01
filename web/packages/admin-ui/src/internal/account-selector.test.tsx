import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AccountSelector } from './account-selector.js'
import type { AdminAccount } from '../operations.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { expectNoAxeViolations } from '../../test-utils/axe.js'
import {
  createAdminOperations,
  makeAdminBackend,
} from '../../test-utils/operations.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

const ACCOUNT_LABEL = 'Account'

function account(overrides: Partial<AdminAccount> = {}): AdminAccount {
  return {
    id: 'acc-2',
    kind: 'user',
    status: 'active',
    tenant: '',
    display_name: 'Ada',
    mfa_required: false,
    protected: false,
    password_set: true,
    identifiers: [
      { id: 'id-ada', kind: 'username', value: 'ada', proven: false, sign_in: true, contact: false, default_contact: false },
    ],
    created_at: '2026-10-15T12:00:00Z',
    ...overrides,
  }
}

function Harness({
  onChoose,
}: {
  readonly onChoose: (account: AdminAccount | null) => void
}) {
  const [value, setValue] = useState<AdminAccount | null>(null)
  return (
    <AccountSelector
      label={ACCOUNT_LABEL}
      value={value}
      onChange={(next) => {
        setValue(next)
        onChoose(next)
      }}
    />
  )
}

describe('AccountSelector', () => {
  it('reads nothing until the operator types', () => {
    const listAccounts = vi.fn(() =>
      Promise.resolve({ accounts: [account()], next_cursor: '' }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listAccounts }),
    )
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    expect(screen.getByLabelText(ACCOUNT_LABEL)).toBeInTheDocument()
    expect(listAccounts).not.toHaveBeenCalled()
  })

  it('searches the display name and the identifier kinds the text can name', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(() =>
      Promise.resolve({ accounts: [account()], next_cursor: '' }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listAccounts }),
    )
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await waitForCondition(() => {
      expect(listAccounts).toHaveBeenCalledWith({
        limit: 20,
        display_name_prefix: 'Ada',
      })
      for (const kind of ['username', 'email']) {
        expect(listAccounts).toHaveBeenCalledWith({
          limit: 20,
          identifier_prefix: 'Ada',
          identifier_kind: kind,
        })
      }
    })
    expect(listAccounts).not.toHaveBeenCalledWith(
      expect.objectContaining({ identifier_kind: 'phone' }),
    )
  })

  it('does not read an identifier kind the text is too short to name', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(() =>
      Promise.resolve({ accounts: [account()], next_cursor: '' }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listAccounts }),
    )
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ab')
    await waitForCondition(() => {
      expect(listAccounts).toHaveBeenCalledWith({
        limit: 20,
        display_name_prefix: 'Ab',
      })
    })
    expect(listAccounts).toHaveBeenCalledTimes(1)
  })

  it('states an empty answer as no matches', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: { readonly identifier_kind?: string }) =>
        params?.identifier_kind === undefined
          ? Promise.resolve({ accounts: [], next_cursor: '' })
          : Promise.reject({
              status: 400,
              code: 'authn.bad_request',
              message: 'refused',
              auth: false,
            }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listAccounts }),
    )
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada Lovelace')
    await waitForCondition(() => expect(listAccounts).toHaveBeenCalledTimes(1))
    // Wait for the display-name read to settle before reading the popup.
    await waitFor(() => {
      expect(screen.getByText(zhCN.accountSelector.empty)).toBeInTheDocument()
    })
    expect(screen.queryByText(zhCN.accountSelector.failed)).toBeNull()
    expect(
      screen.queryByText(zhCN.accountSelector.narrow),
    ).toBeNull()
  })

  it('reads a refused identifier kind as not applicable, not as a failure', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: { readonly identifier_kind?: string }) =>
        params?.identifier_kind === undefined
          ? Promise.resolve({ accounts: [], next_cursor: '' })
          : Promise.reject({
              status: 400,
              code: 'authn.bad_request',
              message: 'refused',
              auth: false,
            }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listAccounts }),
    )
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await waitForCondition(() => expect(listAccounts).toHaveBeenCalledTimes(3))
    await waitFor(() => {
      expect(screen.getByText(zhCN.accountSelector.empty)).toBeInTheDocument()
    })
    expect(screen.queryByText(zhCN.accountSelector.failed)).toBeNull()
  })

  it('reads a transport-synthesized 400 as not applicable, not as a failure', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: { readonly identifier_kind?: string }) =>
        params?.identifier_kind === undefined
          ? Promise.resolve({ accounts: [], next_cursor: '' })
          : Promise.reject({ code: 'client.http.400' }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listAccounts }),
    )
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await waitForCondition(() => expect(listAccounts).toHaveBeenCalledTimes(3))
    await waitFor(() => {
      expect(screen.getByText(zhCN.accountSelector.empty)).toBeInTheDocument()
    })
    expect(screen.queryByText(zhCN.accountSelector.failed)).toBeNull()
  })

  it('hands the chosen account over when picked with the keyboard', async () => {
    const user = userEvent.setup()
    const chosen: (AdminAccount | null)[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: [account()], next_cursor: '' }),
      }),
    )
    renderWithProviders(<Harness onChoose={(next) => chosen.push(next)} />, {
      operations,
    })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await screen.findByRole('option', { name: 'Ada (ada)' })
    await user.keyboard('{ArrowDown}{Enter}')
    expect(chosen.at(-1)?.id).toBe('acc-2')
  })

  it('states a failed search instead of claiming no matches', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () => Promise.reject(new Error('boom')),
      }),
    )
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    expect(await screen.findByText(zhCN.accountSelector.failed)).toBeInTheDocument()
  })

  it('asks the operator to narrow the search when a read leaves a next page', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () =>
          Promise.resolve({ accounts: [account()], next_cursor: 'page-2' }),
      }),
    )
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    expect(
      await screen.findByText(zhCN.accountSelector.narrow),
    ).toBeInTheDocument()
  })

  it('names the in-flight progress and scans clean while searching', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listAccounts: () => new Promise<never>(() => {}),
      }),
    )
    renderWithProviders(
      <>
        <h1>Permissions</h1>
        <Harness onChoose={() => {}} />
      </>,
      { operations },
    )
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    const progress = await screen.findByRole('progressbar', {
      name: zhCN.accountSelector.searching,
    })
    expect(progress).toBeInTheDocument()
    await expectNoAxeViolations()
  })
})

describe('AccountSelector account-kind filter', () => {
  it('leaves the account searches unfiltered when no kind is given', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: { readonly kind?: string }) => {
        void params
        return Promise.resolve({ accounts: [account()], next_cursor: '' })
      },
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await waitForCondition(() => expect(listAccounts).toHaveBeenCalled())
    for (const [params] of listAccounts.mock.calls) {
      expect(params).not.toHaveProperty('kind')
    }
  })

  it('carries the user kind on every read and offers no service account', async () => {
    const user = userEvent.setup()
    const userAccount = account({ id: 'acc-user', display_name: 'Ada' })
    const serviceAccount = account({
      id: 'acc-service',
      kind: 'service',
      display_name: 'Build agent',
      identifiers: [],
    })
    const listAccounts = vi.fn(
      (params?: { readonly kind?: string }) =>
        Promise.resolve({
          accounts:
            params?.kind === 'user'
              ? [userAccount]
              : [userAccount, serviceAccount],
          next_cursor: '',
        }),
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    function KindHarness() {
      const [value, setValue] = useState<AdminAccount | null>(null)
      return (
        <AccountSelector
          label={ACCOUNT_LABEL}
          value={value}
          onChange={setValue}
          accountKind="user"
        />
      )
    }
    renderWithProviders(<KindHarness />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    expect(
      await screen.findByRole('option', { name: 'Ada (ada)' }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('option', { name: 'Build agent' }),
    ).not.toBeInTheDocument()
    expect(listAccounts).toHaveBeenCalled()
    for (const [params] of listAccounts.mock.calls) {
      expect(params?.kind).toBe('user')
    }
  })
})


describe('AccountSelector account-status filter', () => {
  it('leaves the account searches unfiltered by status when none is given', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: { readonly status?: string }) => {
        void params
        return Promise.resolve({ accounts: [account()], next_cursor: '' })
      },
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await waitForCondition(() => expect(listAccounts).toHaveBeenCalled())
    for (const [params] of listAccounts.mock.calls) {
      expect(params).not.toHaveProperty('status')
    }
  })

  it('carries the status with the kind on every search read when given', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: {
        readonly kind?: string
        readonly status?: string
        readonly identifier_kind?: string
      }) => {
        void params
        return Promise.resolve({ accounts: [account()], next_cursor: '' })
      },
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    function StatusHarness() {
      const [value, setValue] = useState<AdminAccount | null>(null)
      return (
        <AccountSelector
          label={ACCOUNT_LABEL}
          value={value}
          onChange={setValue}
          accountKind="user"
          accountStatus="active"
        />
      )
    }
    renderWithProviders(<StatusHarness />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) => params?.identifier_kind === 'email',
        ),
      ).toBe(true),
    )
    for (const [params] of listAccounts.mock.calls) {
      expect(params?.kind).toBe('user')
      expect(params?.status).toBe('active')
    }
  })

  it('carries the status on the phone identifier read as well', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: {
        readonly kind?: string
        readonly status?: string
        readonly identifier_kind?: string
      }) => {
        void params
        return Promise.resolve({ accounts: [account()], next_cursor: '' })
      },
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    function StatusHarness() {
      const [value, setValue] = useState<AdminAccount | null>(null)
      return (
        <AccountSelector
          label={ACCOUNT_LABEL}
          value={value}
          onChange={setValue}
          accountKind="user"
          accountStatus="active"
        />
      )
    }
    renderWithProviders(<StatusHarness />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), '+15550100')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) => params?.identifier_kind === 'phone',
        ),
      ).toBe(true),
    )
    for (const [params] of listAccounts.mock.calls) {
      expect(params?.kind).toBe('user')
      expect(params?.status).toBe('active')
    }
  })
})

describe('AccountSelector member-of filter', () => {
  it('leaves the account searches unfiltered by member when none is given', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: { readonly member_of?: string }) => {
        void params
        return Promise.resolve({ accounts: [account()], next_cursor: '' })
      },
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    renderWithProviders(<Harness onChoose={() => {}} />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await waitForCondition(() => expect(listAccounts).toHaveBeenCalled())
    for (const [params] of listAccounts.mock.calls) {
      expect(params).not.toHaveProperty('member_of')
    }
  })

  it('carries member_of with the status on every search read when given', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: {
        readonly kind?: string
        readonly status?: string
        readonly member_of?: string
        readonly identifier_kind?: string
      }) => {
        void params
        return Promise.resolve({ accounts: [account()], next_cursor: '' })
      },
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    function MemberHarness() {
      const [value, setValue] = useState<AdminAccount | null>(null)
      return (
        <AccountSelector
          label={ACCOUNT_LABEL}
          value={value}
          onChange={setValue}
          accountKind="user"
          accountStatus="active"
          memberOf="acme"
        />
      )
    }
    renderWithProviders(<MemberHarness />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), 'Ada')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) => params?.identifier_kind === 'email',
        ),
      ).toBe(true),
    )
    for (const [params] of listAccounts.mock.calls) {
      expect(params?.kind).toBe('user')
      expect(params?.status).toBe('active')
      expect(params?.member_of).toBe('acme')
    }
  })

  it('carries member_of on the phone identifier read as well', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: {
        readonly member_of?: string
        readonly identifier_kind?: string
      }) => {
        void params
        return Promise.resolve({ accounts: [account()], next_cursor: '' })
      },
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    function MemberHarness() {
      const [value, setValue] = useState<AdminAccount | null>(null)
      return (
        <AccountSelector
          label={ACCOUNT_LABEL}
          value={value}
          onChange={setValue}
          memberOf="acme"
        />
      )
    }
    renderWithProviders(<MemberHarness />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), '+15550100')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) => params?.identifier_kind === 'phone',
        ),
      ).toBe(true),
    )
    for (const [params] of listAccounts.mock.calls) {
      expect(params?.member_of).toBe('acme')
    }
  })
})

describe('AccountSelector account-kind filter on a phone-shaped search', () => {
  it('carries the user kind on the phone identifier read as well', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (params?: { readonly kind?: string; readonly identifier_kind?: string }) =>
        Promise.resolve({
          accounts:
            params === undefined
              ? []
              : [account({ id: 'acc-user', display_name: 'Ada' })],
          next_cursor: '',
        }),
    )
    const operations = createAdminOperations(makeAdminBackend({ listAccounts }))
    function KindHarness() {
      const [value, setValue] = useState<AdminAccount | null>(null)
      return (
        <AccountSelector
          label={ACCOUNT_LABEL}
          value={value}
          onChange={setValue}
          accountKind="user"
        />
      )
    }
    renderWithProviders(<KindHarness />, { operations })
    await user.type(screen.getByLabelText(ACCOUNT_LABEL), '+15550100')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) => params?.identifier_kind === 'phone',
        ),
      ).toBe(true),
    )
    for (const [params] of listAccounts.mock.calls) {
      expect(params?.kind).toBe('user')
    }
  })
})

describe('AccountSelector label position', () => {
  function labelOf(): Element | null {
    return (
      screen
        .getByLabelText(ACCOUNT_LABEL)
        .closest('.MuiFormControl-root')
        ?.querySelector('.MuiInputLabel-root') ?? null
    )
  }

  it('rests the label inside the empty box by default', () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(
      <AccountSelector label={ACCOUNT_LABEL} value={null} onChange={() => {}} />,
      { operations },
    )
    expect(labelOf()).not.toHaveClass('MuiInputLabel-shrink')
  })

  it('keeps the label on the outline of the empty box when asked to', () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(
      <AccountSelector
        label={ACCOUNT_LABEL}
        value={null}
        onChange={() => {}}
        labelOnOutline
      />,
      { operations },
    )
    expect(labelOf()).toHaveClass('MuiInputLabel-shrink')
  })
})
