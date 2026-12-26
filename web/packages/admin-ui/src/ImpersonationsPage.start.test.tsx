import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { formatInstant } from '@speed/i18n'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import type {
  AuthnImpersonationLimits,
  AuthnSessionView,
} from '@speed/api-sdk'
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
  DEFAULT_LIMITS,
  START_ACCOUNTS,
  TENANT,
  byName,
  chooseStartTtl,
  fill,
  freshCallerSession,
  idleCallerSession,
  pickStartAccount,
  pickTenant,
  settleIdentity,
} from '../test-utils/impersonations-page.js'
import { createStepUpSession } from '../test-utils/session.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }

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
  options: {
    readonly limits?: AuthnImpersonationLimits
    readonly session?: AuthnSessionView
    readonly sessionFailure?: unknown
    readonly sessionFor?: (count: number) => AuthnSessionView
  } = {},
) {
  const posts: unknown[] = []
  let sessionReads = 0
  const limits = options.limits ?? DEFAULT_LIMITS
  const fn: RequestFn = <T,>(path: string, requestOptions?: RequestOptions) => {
    const method = requestOptions?.method ?? 'GET'
    if (path === '/api/v1/auth/impersonation' && method === 'GET') {
      return Promise.resolve({ limits } as T)
    }
    if (path === '/api/v1/auth/impersonation' && method === 'POST') {
      posts.push(requestOptions?.body)
      return answer(requestOptions?.body) as Promise<T>
    }
    if (path === '/api/v1/auth/session' && method === 'GET') {
      sessionReads += 1
      if (options.sessionFailure !== undefined) {
        return Promise.reject(options.sessionFailure)
      }
      if (options.sessionFor !== undefined) {
        return Promise.resolve(options.sessionFor(sessionReads) as T)
      }
      return Promise.resolve((options.session ?? freshCallerSession()) as T)
    }
    return Promise.resolve(undefined as T)
  }
  return { fn, posts, sessionReads: () => sessionReads }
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

async function flush(): Promise<void> {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0))
  })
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
      fill(zhCN.impersonations.start.ttlOption.deploymentDefault, {
        maxTtl: '30分钟',
      }),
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

  it('searches enabled user accounts of the chosen organization on every target read', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(
      (
        params: {
          readonly kind?: string
          readonly status?: string
          readonly member_of?: string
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
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    const target = screen.getByRole('combobox', {
      name: zhCN.impersonations.start.accountLabel,
    })
    await user.click(target)
    await user.type(target, 'Target')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) =>
            params?.kind === 'user' &&
            params?.status === 'active' &&
            params?.member_of === 'acme',
        ),
      ).toBe(true),
    )
    await user.clear(target)
    await user.type(target, '+15550100')
    await waitForCondition(() =>
      expect(
        listAccounts.mock.calls.some(
          ([params]) =>
            params?.identifier_kind === 'phone' &&
            params?.status === 'active' &&
            params?.member_of === 'acme',
        ),
      ).toBe(true),
    )
    expect(listAccounts).toHaveBeenCalled()
    for (const [params] of listAccounts.mock.calls) {
      expect(params?.kind).toBe('user')
      expect(params?.status).toBe('active')
      expect(params?.member_of).toBe('acme')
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
    expect(
      screen.getByRole('combobox', {
        name: zhCN.impersonations.start.accountLabel,
      }),
    ).toBeDisabled()
    await user.type(reasonField(), 'investigate ticket')
    const form = reasonField().closest('form')
    expect(form).not.toBeNull()
    fireEvent.submit(form as HTMLFormElement)
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
    expect(backend.posts).toEqual([])
  })

  it('does not search or read accounts while no organization is chosen', async () => {
    const user = userEvent.setup()
    const listAccounts = vi.fn(() => Promise.resolve({ accounts: START_ACCOUNTS, next_cursor: '' }))
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations({ listAccounts }),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    const target = screen.getByRole('combobox', {
      name: zhCN.impersonations.start.accountLabel,
    })
    expect(target).toBeDisabled()
    await user.click(target)
    await flush()
    expect(listAccounts).not.toHaveBeenCalled()
    await pickTenant(user)
    expect(
      screen.getByRole('combobox', {
        name: zhCN.impersonations.start.accountLabel,
      }),
    ).not.toBeDisabled()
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

  it('states the verification window and the deployment maximum duration', async () => {
    const chinese = renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    expect(
      screen.getByText(
        fill(zhCN.impersonations.start.authAge, { authAge: '5分钟' }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.impersonations.start.ttlHelper, { maxTtl: '30分钟' }),
      ),
    ).toBeInTheDocument()
    chinese.unmount()

    renderWithProviders(<ImpersonationsPage />, {
      language: 'en-US',
      operations: pageOperations(),
    })
    expect(
      await screen.findByText(
        fill(enUS.impersonations.start.authAge, { authAge: '5 minutes' }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(enUS.impersonations.start.ttlHelper, {
          maxTtl: '30 minutes',
        }),
      ),
    ).toBeInTheDocument()
  })

  it('offers only the presets within the deployment maximum and writes the maximum in the default and helper', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend(undefined, {
      limits: { ...DEFAULT_LIMITS, max_auth_age_seconds: 60, max_ttl_seconds: 1200 },
    })
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    expect(
      screen.getByText(
        fill(zhCN.impersonations.start.authAge, { authAge: '1分钟' }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.impersonations.start.ttlHelper, { maxTtl: '20分钟' }),
      ),
    ).toBeInTheDocument()
    expect(
      ttlField(),
    ).toHaveTextContent(
      fill(zhCN.impersonations.start.ttlOption.deploymentDefault, {
        maxTtl: '20分钟',
      }),
    )
    await user.click(ttlField())
    expect(
      await screen.findByRole('option', {
        name: zhCN.impersonations.start.ttlOption.m15,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('option', {
        name: fill(zhCN.impersonations.start.ttlOption.deploymentDefault, {
          maxTtl: '20分钟',
        }),
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('option', {
        name: zhCN.impersonations.start.ttlOption.m30,
      }),
    ).toBeNull()
  })

  it('limits the reason to the stated code points and counts against that maximum', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend(undefined, {
      limits: { ...DEFAULT_LIMITS, max_reason_chars: 10 },
    })
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    fireEvent.change(reasonField(), { target: { value: 'abcdefghijk' } })
    submit()

    expect(
      await screen.findByText(
        fill(zhCN.impersonations.start.reasonTooLong, {
          max: '10',
          count: '11',
        }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.impersonations.start.reasonCount, {
          count: '11',
          max: '10',
        }),
      ),
    ).toBeInTheDocument()
    await flush()
    expect(backend.posts).toEqual([])
  })

  it('warns before a start when the session authenticated before the window', async () => {
    const user = userEvent.setup()
    const backend = makeStartBackend(undefined, {
      session: freshCallerSession({
        auth_time: new Date(Date.now() - 6 * 60_000).toISOString(),
      }),
    })
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    const warning = await screen.findByText(
      zhCN.impersonations.start.reverifyNeeded,
    )
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    const button = screen.getByRole('button', {
      name: zhCN.impersonations.start.submit,
    })
    expect(button).not.toHaveAttribute('aria-disabled', 'true')
    expect(button.getAttribute('aria-describedby')?.split(' ')).toContain(
      warning.id,
    )
  })

  it('does not warn when the session authenticated within the window', async () => {
    const backend = makeStartBackend(undefined, {
      session: freshCallerSession({
        auth_time: new Date(Date.now() - 60_000).toISOString(),
      }),
    })
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await waitForCondition(() => expect(backend.sessionReads()).toBe(1))
    await flush()
    expect(
      screen.queryByText(zhCN.impersonations.start.reverifyNeeded),
    ).toBeNull()
  })

  it('warns once the window passes while the page stays open', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const backend = makeStartBackend(undefined, {
        session: freshCallerSession({
          auth_time: new Date(Date.now() - 290_000).toISOString(),
        }),
      })
      bindRequestFn(backend.fn)
      renderWithProviders(<ImpersonationsPage />, {
        operations: pageOperations(),
      })
      await screen.findByText(zhCN.impersonations.current.none)
      await waitForCondition(() => expect(backend.sessionReads()).toBe(1))
      await flush()
      expect(
        screen.queryByText(zhCN.impersonations.start.reverifyNeeded),
      ).toBeNull()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(11_000)
      })
      expect(
        await screen.findByText(zhCN.impersonations.start.reverifyNeeded),
      ).toBeInTheDocument()
    } finally {
      await restoreRealTimers()
    }
  })

  it('warns for a session without multi-factor assurance', async () => {
    const backend = makeStartBackend(undefined, {
      session: freshCallerSession({ assurance: 'single' }),
    })
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    expect(
      await screen.findByText(zhCN.impersonations.start.reverifyNeeded),
    ).toBeInTheDocument()
  })

  it('shows no warning and no failure when the session read fails', async () => {
    const backend = makeStartBackend(undefined, {
      sessionFailure: { status: 503, code: 'authn.unavailable' },
    })
    bindRequestFn(backend.fn)
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await waitForCondition(() => expect(backend.sessionReads()).toBe(1))
    await flush()
    expect(
      screen.queryByText(zhCN.impersonations.start.reverifyNeeded),
    ).toBeNull()
    expect(
      screen.queryByText(zhCN.impersonations.current.error.title),
    ).toBeNull()
  })

  it('withdraws the warning after a successful step-up', async () => {
    let sessionReads = 0
    let posts = 0
    const fn: RequestFn = <T,>(
      path: string,
      requestOptions?: RequestOptions,
    ) => {
      const method = requestOptions?.method ?? 'GET'
      if (path === '/api/v1/auth/impersonation' && method === 'GET') {
        return Promise.resolve({ limits: DEFAULT_LIMITS } as T)
      }
      if (path === '/api/v1/auth/session' && method === 'GET') {
        sessionReads += 1
        return Promise.resolve(
          (sessionReads === 1
            ? freshCallerSession({ assurance: 'single' })
            : freshCallerSession()) as T,
        )
      }
      if (path === '/api/v1/auth/factors') {
        return Promise.resolve({
          factors: [
            {
              id: 'factor-1',
              kind: 'totp',
              label: 'Authenticator app',
              status: 'active',
              created_at: '2026-01-01T00:00:00Z',
            },
          ],
        } as T)
      }
      if (path === '/api/v1/auth/impersonation' && method === 'POST') {
        posts += 1
        return posts === 1
          ? Promise.reject({
              status: 401,
              code: 'authn.insufficient_user_authentication',
              message: 'step up',
              auth: true,
            })
          : Promise.reject({
              status: 403,
              code: 'authn.forbidden',
              message: 'denied',
              auth: true,
            })
      }
      return Promise.resolve(undefined as T)
    }
    bindRequestFn(fn)
    const user = userEvent.setup()
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations(),
      session: createStepUpSession(),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    expect(
      await screen.findByText(zhCN.impersonations.start.reverifyNeeded),
    ).toBeInTheDocument()
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    await user.type(reasonField(), 'investigate ticket')
    submit()

    await waitForCondition(() =>
      expect(
        screen.queryByText(zhCN.impersonations.start.reverifyNeeded),
      ).toBeNull(),
    )
    expect(sessionReads).toBeGreaterThanOrEqual(2)
    expect(posts).toBe(2)
  })

  it('clears the chosen target when the organization changes', async () => {
    const user = userEvent.setup()
    const beta = {
      ...TENANT,
      name: 'beta',
      display_name: 'Beta',
    }
    renderWithProviders(<ImpersonationsPage />, {
      operations: pageOperations({
        listTenants: () => Promise.resolve([TENANT, beta]),
      }),
    })
    await screen.findByText(zhCN.impersonations.current.none)
    await pickTenant(user)
    await pickStartAccount(user, 'acc-9')
    expect(
      screen.getByRole('combobox', {
        name: zhCN.impersonations.start.accountLabel,
        hidden: true,
      }),
    ).toHaveDisplayValue(/Target Nine/)
    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Beta' }))
    expect(
      screen.getByRole('combobox', {
        name: zhCN.impersonations.start.accountLabel,
        hidden: true,
      }),
    ).toHaveValue('')
  })
})
