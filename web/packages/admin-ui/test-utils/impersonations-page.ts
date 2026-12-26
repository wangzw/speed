/** Shared fixtures and helpers for the ImpersonationsPage unit suites. */

import { expect, vi } from 'vitest'
import { act, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { RequestFn, RequestOptions } from '@speed/api-client'
import type {
  AuthnImpersonationLimits,
  AuthnSessionView,
} from '@speed/api-sdk'
import { waitForCondition } from '@speed/test-utils/wait'
import type { AdminAccount } from '../src/operations.js'
import { accountFixture, tenantFixture } from './operations.js'
import zhCN from '../src/locales/zh-CN.json' with { type: 'json' }

export {
  byIdentifier,
  byName,
  byNameAndIdentifier,
  fill,
} from './accounts-page.js'

export const TENANT = tenantFixture({
  name: 'acme',
  display_name: 'Acme',
  status: 'active',
})

export const START_ACCOUNTS: AdminAccount[] = [
  accountFixture({
    id: 'acc-1',
    display_name: 'Target One',
    identifiers: [
      {
        id: 'id-target-one',
        kind: 'username',
        value: 'target-one',
        proven: false,
        sign_in: true,
        contact: false,
        default_contact: false,
      },
    ],
  }),
  accountFixture({
    id: 'acc-9',
    display_name: 'Target Nine',
    identifiers: [
      {
        id: 'id-target-nine',
        kind: 'username',
        value: 'target-nine',
        proven: false,
        sign_in: true,
        contact: false,
        default_contact: false,
      },
    ],
  }),
]

export const START_REASON = 'investigate ticket'

export const DEFAULT_LIMITS: AuthnImpersonationLimits = {
  max_auth_age_seconds: 300,
  max_ttl_seconds: 1800,
  max_reason_chars: 500,
}

export function freshCallerSession(
  overrides: Partial<AuthnSessionView> = {},
): AuthnSessionView {
  return {
    authenticated: true,
    assurance: 'multi',
    methods: ['pwd', 'otp'],
    auth_time: new Date().toISOString(),
    ...overrides,
  }
}

export const idleCallerSession: RequestFn = <T,>(
  _path: string,
  options?: RequestOptions,
) => {
  const method = options?.method ?? 'GET'
  if (_path === '/api/v1/auth/impersonation' && method === 'GET') {
    return Promise.resolve({ limits: DEFAULT_LIMITS } as T)
  }
  if (_path === '/api/v1/auth/session' && method === 'GET') {
    return Promise.resolve(freshCallerSession() as T)
  }
  return Promise.resolve(undefined as T)
}

/** Wraps a fake fetch so the caller-session read gets a fresh default answer. */
export function withCallerSession(fn: RequestFn): RequestFn {
  return <T,>(path: string, options?: RequestOptions) => {
    if (
      path === '/api/v1/auth/session' &&
      (options?.method ?? 'GET') === 'GET'
    ) {
      return Promise.resolve(freshCallerSession() as T)
    }
    return fn(path, options) as Promise<T>
  }
}

export async function pickTenant(
  user: ReturnType<typeof userEvent.setup>,
): Promise<void> {
  await user.click(screen.getByLabelText(zhCN.common.tenant))
  await user.click(await screen.findByRole('option', { name: 'Acme' }))
}

export async function pickStartAccount(
  user: ReturnType<typeof userEvent.setup>,
  id: string,
): Promise<void> {
  const account = START_ACCOUNTS.find((row) => row.id === id)
  if (account === undefined) {
    throw new Error(`no start account ${id}`)
  }
  const label = screen.getByRole('combobox', {
    name: zhCN.impersonations.start.accountLabel,
  })
  await user.click(label)
  await user.type(label, account.display_name)
  await user.click(
    await screen.findByRole('option', {
      name: `${account.display_name} (${
        account.identifiers.find((identifier) => identifier.kind === 'username')
          ?.value ?? ''
      })`,
    }),
  )
}

export async function fillStartReason(
  user: ReturnType<typeof userEvent.setup>,
  reason: string = START_REASON,
): Promise<void> {
  await user.type(
    screen.getByLabelText(zhCN.impersonations.start.reasonLabel),
    reason,
  )
}

export async function chooseStartTtl(
  user: ReturnType<typeof userEvent.setup>,
  option: 'm15' | 'm30' | 'deploymentDefault',
): Promise<void> {
  await user.click(
    screen.getByRole('combobox', {
      name: zhCN.impersonations.start.ttlLabel,
    }),
  )
  await user.click(
    await screen.findByRole('option', {
      name:
        option === 'deploymentDefault'
          ? zhCN.impersonations.start.ttlOption.deploymentDefault.replace(
              '{{maxTtl}}',
              '30分钟',
            )
          : zhCN.impersonations.start.ttlOption[option],
    }),
  )
}

export async function settleIdentity(
  getAccount: ReturnType<typeof vi.fn>,
  account: string,
): Promise<void> {
  await waitForCondition(() =>
    expect(getAccount).toHaveBeenCalledWith({ id: account }),
  )
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0))
  })
}
