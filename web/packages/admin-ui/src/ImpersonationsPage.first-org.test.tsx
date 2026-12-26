import { describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { bindRequestFn } from '@speed/api-sdk/runtime'
import { ImpersonationsPage } from './ImpersonationsPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
} from '../test-utils/operations.js'
import {
  idleCallerSession,
  pickTenant,
} from '../test-utils/impersonations-page.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }

vi.mock('./internal/account-selector.js', () => ({
  AccountSelector: ({
    label,
    value,
    onChange,
  }: {
    readonly label: string
    readonly value: { readonly display_name: string } | null
    readonly onChange: (account: {
      readonly id: string
      readonly kind: 'user'
      readonly status: 'active'
      readonly tenant: string
      readonly display_name: string
      readonly mfa_required: boolean
      readonly protected: boolean
      readonly password_set: boolean
      readonly identifiers: readonly {
        readonly kind: 'username'
        readonly value: string
        readonly proven: boolean
        readonly sign_in: boolean
        readonly contact: boolean
        readonly default_contact: boolean
      }[]
      readonly created_at: string
    }) => void
  }) => (
    <div>
      <span data-testid="mock-target">
        {value === null ? '' : value.display_name}
      </span>
      <button
        type="button"
        onClick={() =>
          onChange({
            id: 'acc-9',
            kind: 'user',
            status: 'active',
            tenant: '',
            display_name: 'Target Nine',
            mfa_required: false,
            protected: false,
            password_set: false,
            identifiers: [
              {
                kind: 'username',
                value: 'target-nine',
                proven: false,
                sign_in: true,
                contact: false,
                default_contact: false,
              },
            ],
            created_at: '2026-10-15T12:00:00Z',
          })
        }
      >
        {label}
      </button>
    </div>
  ),
}))

describe('ImpersonationsPage first organization choice', () => {
  it('clears a target chosen while no organization was selected', async () => {
    bindRequestFn(idleCallerSession)
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
          ]),
        getAccount: ({ id }) =>
          Promise.resolve(
            accountFixture({
              id: id ?? 'acc-9',
              display_name: 'Target Nine',
            }),
          ),
      }),
    )
    renderWithProviders(<ImpersonationsPage />, { operations })
    await screen.findByText(zhCN.impersonations.current.none)

    await user.click(
      screen.getByRole('button', {
        name: zhCN.impersonations.start.accountLabel,
      }),
    )
    expect(screen.getByTestId('mock-target')).toHaveTextContent('Target Nine')

    await pickTenant(user)
    expect(screen.getByTestId('mock-target')).toHaveTextContent('')
  })
})
