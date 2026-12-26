import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { formatInstant } from '@speed/i18n'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { waitForCondition } from '@speed/test-utils/wait'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import { restoreRealTimers } from '@speed/test-utils/timers'
import { ImpersonationsPage } from './ImpersonationsPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  type AdminBackend,
} from '../test-utils/operations.js'
import {
  START_ACCOUNTS,
  TENANT,
  byName,
  chooseStartTtl,
  fill,
  idleCallerSession,
  pickStartAccount,
  pickTenant,
  settleIdentity,
} from '../test-utils/impersonations-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

function makeStartBackend(
  answer: (body: unknown) => Promise<unknown> = () =>
    Promise.resolve({
      grant: {
        id: 'imp-1',
        target: 'acc-9',
        tenant: 'acme',
        starts_at: '2026-10-15T12:00:00Z',
        ends_at: '2026-10-15T13:00:00Z',
      },
    }),
) {
  const posts: unknown[] = []
  const fn: RequestFn = <T,>(path: string, options?: RequestOptions) => {
    const method = options?.method ?? 'GET'
    if (path === '/api/v1/auth/impersonation' && method === 'GET') {
      return Promise.reject({ status: 404, code: 'client.http.404' })
    }
    if (path === '/api/v1/auth/impersonation' && method === 'POST') {
      posts.push(options?.body)
      return answer(options?.body) as Promise<T>
    }
    return Promise.resolve(undefined as T)
  }
  return { fn, posts }
}

function pageOperations(overrides: Partial<AdminBackend> = {}) {
  const getAccount =
    overrides.getAccount ??
    (({ id }: { id?: string }) =>
      Promise.resolve(
        accountFixture({
          id: id ?? '',
          display_name: id === 'acc-9' ? 'Target Nine' : 'Target One',
        }),
      ))
  return createAdminOperations(
    makeAdminBackend({
      listTenants: () => Promise.resolve([TENANT]),
      listAccounts: () =>
        Promise.resolve({ accounts: START_ACCOUNTS, next_cursor: '' }),
      getAccount,
      ...overrides,
    }),
  )
}

function reasonField(): HTMLElement {
  return screen.getByLabelText(zhCN.impersonations.start.reasonLabel)
}

function ttlField(): HTMLElement {
  return screen.getByRole('combobox', {
    name: zhCN.impersonations.start.ttlLabel,
  })
}

function submit(): void {
  fireEvent.click(
    screen.getByRole('button', { name: zhCN.impersonations.start.submit }),
  )
}

beforeEach(() => {
  bindRequestFn(idleCallerSession)
})

describe('ImpersonationsPage start form', () => {
  it('shows the audit note and offers the duration presets with the deployment default selected', async () => {
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    expect(
      screen.getByText(zhCN.impersonations.start.auditNote),
    ).toBeInTheDocument()
    expect(ttlField()).toHaveTextContent(
      zhCN.impersonations.start.ttlOption.deploymentDefault,
    )
  })

  it('rejects a blank reason in place and keeps focus on the reason field', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend()
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    await user.type(reasonField(), '   ')
    fireEvent.click(
      screen.getByRole('button', { name: zhCN.impersonations.start.submit }),
    )

    expect(
      await screen.findByText(zhCN.impersonations.start.reasonRequired),
    ).toBeInTheDocument()
    await waitForCondition(() => expect(reasonField()).toHaveFocus())
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(backend.posts).toEqual([])
  })

  it('rejects a 501-code-point reason in place without sending a request', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend()
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    fireEvent.change(reasonField(), { target: { value: 'x'.repeat(501) } })
    submit()

    expect(
      await screen.findByText(
        fill(zhCN.impersonations.start.reasonTooLong, {
          max: '500',
          count: '501',
        }),
      ),
    ).toBeInTheDocument()
    await waitForCondition(() => expect(reasonField()).toHaveFocus())
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(backend.posts).toEqual([])
  })

  it('accepts 500 astral code points and sends the reason unchanged', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend()
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    const reason = '😀'.repeat(500)
    fireEvent.change(reasonField(), { target: { value: reason } })
    submit()

    await waitForCondition(() => expect(backend.posts).toHaveLength(1))
    expect(backend.posts[0]).toEqual({
      account: 'acc-9',
      tenant: 'acme',
      reason,
    })
  })

  it('rejects a pasted control character in place without sending a request', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend()
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    await user.click(reasonField())
    await user.paste('a\u0007b')
    submit()

    expect(
      await screen.findByText(zhCN.impersonations.start.reasonControl),
    ).toBeInTheDocument()
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(backend.posts).toEqual([])
  })

  it('turns a typed newline into a space in the reason value', async () => {
    const user = userEvent.setup()
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await user.click(reasonField())
    await user.type(reasonField(), 'a{Enter}b')
    expect(reasonField()).toHaveValue('a b')
  })

  it('counts the trimmed reason in code points below the field', async () => {
    const user = userEvent.setup()
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await user.type(reasonField(), '  abc  ')
    expect(
      screen.getByText(
        fill(zhCN.impersonations.start.reasonCount, { count: '3', max: '500' }),
      ),
    ).toBeInTheDocument()
  })

  it('sends no ttl_seconds when the deployment default is chosen', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend()
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    await user.type(reasonField(), 'investigate ticket')
    submit()

    await waitForCondition(() => expect(backend.posts).toHaveLength(1))
    expect(backend.posts[0]).toEqual({
      account: 'acc-9',
      tenant: 'acme',
      reason: 'investigate ticket',
    })
  })

  it.each([
    { option: 'm15' as const, seconds: 900 },
    { option: 'm30' as const, seconds: 1800 },
  ])(
    'sends ttl_seconds $seconds for the $option preset',
    async ({ option, seconds }) => {
      const user = userEvent.setup()
      const backend = makeStartBackend()
      bindRequestFn(backend.fn)
      renderWithProviders(<ImpersonationsPage />, {
        operations: pageOperations(),
      })
      await screen.findByText(zhCN.impersonations.current.none)
      await pickTenant(user)
      await pickStartAccount(user, 'acc-9')
      await chooseStartTtl(user, option)
      await user.type(reasonField(), 'investigate ticket')
      submit()

      await waitForCondition(() => expect(backend.posts).toHaveLength(1))
      expect(backend.posts[0]).toEqual({
        account: 'acc-9',
        tenant: 'acme',
        reason: 'investigate ticket',
        ttl_seconds: seconds,
      })
    },
  )

  it('names the shortened duration when the granted end is earlier than the chosen preset', async () => {
    const frozen = new Date('2026-03-01T00:00:00Z').getTime()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })
      const endsAt = new Date(frozen + 10 * 60 * 1000).toISOString()
      const backend = makeStartBackend(() =>
        Promise.resolve({
          grant: {
            id: 'imp-1',
            target: 'acc-9',
            tenant: 'acme',
            starts_at: new Date(frozen).toISOString(),
            ends_at: endsAt,
          },
        }),
      )
      bindRequestFn(backend.fn)
      const getAccount = vi.fn(({ id }: { id?: string }) =>
        Promise.resolve(
          accountFixture({
            id: id ?? '',
            display_name: id === 'acc-9' ? 'Target Nine' : 'Target One',
          }),
        ),
      )
      renderWithProviders(<ImpersonationsPage />, {
        operations: pageOperations({ getAccount }),
      })
      await screen.findByText(zhCN.impersonations.current.none)
      await pickTenant(user)
      await pickStartAccount(user, 'acc-9')
      await settleIdentity(getAccount, 'acc-9')
      await chooseStartTtl(user, 'm30')
      await user.type(reasonField(), 'investigate ticket')
      vi.setSystemTime(frozen)
      submit()

      const ends = formatInstant(endsAt, 'zh-CN', {
        timeZone: TEST_TIME_ZONE,
      })
      expect(
        await screen.findByText(
          fill(zhCN.impersonations.current.startedShortened, {
            account: byName('Target Nine'),
            ends,
          }),
        ),
      ).toBeInTheDocument()
    } finally {
      await restoreRealTimers()
    }
  })

  it('keeps the plain confirmation when the granted end matches the chosen preset', async () => {
    const frozen = new Date('2026-03-01T00:00:00Z').getTime()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })
      const endsAt = new Date(frozen + 30 * 60 * 1000).toISOString()
      const backend = makeStartBackend(() =>
        Promise.resolve({
          grant: {
            id: 'imp-1',
            target: 'acc-9',
            tenant: 'acme',
            starts_at: new Date(frozen).toISOString(),
            ends_at: endsAt,
          },
        }),
      )
      bindRequestFn(backend.fn)
      const getAccount = vi.fn(({ id }: { id?: string }) =>
        Promise.resolve(
          accountFixture({
            id: id ?? '',
            display_name: id === 'acc-9' ? 'Target Nine' : 'Target One',
          }),
        ),
      )
      renderWithProviders(<ImpersonationsPage />, {
        operations: pageOperations({ getAccount }),
      })
      await screen.findByText(zhCN.impersonations.current.none)
      await pickTenant(user)
      await pickStartAccount(user, 'acc-9')
      await settleIdentity(getAccount, 'acc-9')
      await chooseStartTtl(user, 'm30')
      await user.type(reasonField(), 'investigate ticket')
      vi.setSystemTime(frozen)
      submit()

      expect(
        await screen.findByText(
          fill(zhCN.impersonations.current.started, {
            account: byName('Target Nine'),
          }),
        ),
      ).toBeInTheDocument()
    } finally {
      await restoreRealTimers()
    }
  })

  it('does not flag a shortening when the deployment default is chosen', async () => {
    const frozen = new Date('2026-03-01T00:00:00Z').getTime()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })
      const endsAt = new Date(frozen + 10 * 60 * 1000).toISOString()
      const backend = makeStartBackend(() =>
        Promise.resolve({
          grant: {
            id: 'imp-1',
            target: 'acc-9',
            tenant: 'acme',
            starts_at: new Date(frozen).toISOString(),
            ends_at: endsAt,
          },
        }),
      )
      bindRequestFn(backend.fn)
      const getAccount = vi.fn(({ id }: { id?: string }) =>
        Promise.resolve(
          accountFixture({
            id: id ?? '',
            display_name: id === 'acc-9' ? 'Target Nine' : 'Target One',
          }),
        ),
      )
      renderWithProviders(<ImpersonationsPage />, {
        operations: pageOperations({ getAccount }),
      })
      await screen.findByText(zhCN.impersonations.current.none)
      await pickTenant(user)
      await pickStartAccount(user, 'acc-9')
      await settleIdentity(getAccount, 'acc-9')
      await user.type(reasonField(), 'investigate ticket')
      vi.setSystemTime(frozen)
      submit()

      expect(
        await screen.findByText(
          fill(zhCN.impersonations.current.started, {
            account: byName('Target Nine'),
          }),
        ),
      ).toBeInTheDocument()
    } finally {
      await restoreRealTimers()
    }
  })

  it('searches enabled user accounts on every target read', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (
        params: {
          readonly kind?: string
          readonly status?: string
          readonly identifier_kind?: string
        } = {},
      ) => {
        void params
        return Promise.resolve({ accounts: START_ACCOUNTS, next_cursor: '' })
      },
    )
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations({ listAccounts }),
    })
    const target = await screen.findByRole('combobox', {
      name: zhCN.impersonations.start.accountLabel,
    })
    await user.click(target)
    await user.type(target, 'Target')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) => params?.kind === 'user' && params?.status === 'active',
        ),
      ).toBe(true),
    )
    await user.clear(target)
    await user.type(target, '+15550100')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) =>
            params?.identifier_kind === 'phone' && params?.status === 'active',
        ),
      ).toBe(true),
    )
    expect(listAccounts).toHaveBeenCalled()
    for (const [params] of listAccounts.mock.calls) {
      expect(params?.kind).toBe('user')
      expect(params?.status).toBe('active')
    }
  })

  it('keeps the caret after a typed newline is turned into a space', async () => {
    const user = userEvent.setup()
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await user.type(reasonField(), 'abcd')
    const input = reasonField() as HTMLTextAreaElement
    input.setSelectionRange(2, 2)
    await user.keyboard('{Enter}')
    expect(input).toHaveValue('ab cd')
    expect(input.selectionStart).toBe(3)
  })

  it('clears the previous refusal when a client-side validation rejects the next submit', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend(() =>
      Promise.reject({
        status: 403,
        code: 'authn.impersonation_restricted',
        message: 'restricted',
        auth: true,
      }),
    )
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    await user.type(reasonField(), 'investigate ticket')
    submit()

    expect(
      await screen.findByText(zhCN.errors.authn.impersonation_restricted),
    ).toBeInTheDocument()
    await waitForCondition(() => expect(backend.posts).toHaveLength(1))
    await user.clear(reasonField())
    submit()

    expect(
      await screen.findByText(zhCN.impersonations.start.reasonRequired),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.errors.authn.impersonation_restricted),
    ).toBeNull()
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(backend.posts).toHaveLength(1)
  })

  it('does not submit the form while the organization is unchosen', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend()
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickStartAccount(user, 'acc-9')
    await user.type(reasonField(), 'investigate ticket')
    const form = reasonField().closest('form')
    expect(form).not.toBeNull()
    fireEvent.submit(form as HTMLFormElement)
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(backend.posts).toEqual([])
  })

  it('makes the reason input read-only while the start write is in flight', async () => {
    const user = userEvent.setup()
    let release!: (value: unknown) => void
    const backend = makeStartBackend(
      () =>
        new Promise<unknown>((resolve) => {
          release = resolve
        }),
    )
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    await user.type(reasonField(), 'investigate ticket')
    submit()
    await waitForCondition(() => expect(backend.posts).toHaveLength(1))
    expect(reasonField()).toHaveAttribute('readonly')
    await act(async () => {
      release({
        grant: {
          id: 'imp-1',
          target: 'acc-9',
          tenant: 'acme',
          starts_at: '2026-10-15T12:00:00Z',
          ends_at: '2026-10-15T13:00:00Z',
        },
      })
    })
  })
})
