import { describe, expect, it, vi } from 'vitest'
import type { FeatureName } from '@speed/api-sdk/features'
import { screen } from '@testing-library/react'
import { AccountIdentity, AuditActorIdentity } from './account-identity.js'
import { renderWithProviders } from '../../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
} from '../../test-utils/operations.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

const ACCOUNT = 'acc-9'
const MISSING_TITLE = zhCN.common.accountMissing
const UNRESOLVED_TITLE = zhCN.common.accountUnresolved

describe('AccountIdentity', () => {
  it('shows the resolved display name when the account read answers', async () => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<AccountIdentity account="acc-1" />, { operations })
    expect(await screen.findByText('Operator')).toBeInTheDocument()
  })

  it('marks a 404 as not-an-account, not as a permission problem', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getAccount: () =>
          Promise.reject({ status: 404, code: 'client.http.404' }),
      }),
    )
    renderWithProviders(<AccountIdentity account={ACCOUNT} />, { operations })
    expect(await screen.findByTitle(MISSING_TITLE)).toBeInTheDocument()
    expect(screen.queryByTitle(UNRESOLVED_TITLE)).toBeNull()
  })

  it('marks a refused read as unresolved, not as a missing account', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getAccount: () =>
          Promise.reject({ status: 403, code: 'authn.forbidden' }),
      }),
    )
    renderWithProviders(<AccountIdentity account={ACCOUNT} />, { operations })
    expect(await screen.findByTitle(UNRESOLVED_TITLE)).toBeInTheDocument()
    expect(screen.queryByTitle(MISSING_TITLE)).toBeNull()
  })

  it('issues no account read when authn.admin is absent and marks the identity unresolved', async () => {
    const getAccount = vi.fn(() => Promise.resolve(accountFixture()))
    const operations = createAdminOperations(makeAdminBackend({ getAccount }))
    renderWithProviders(<AccountIdentity account={ACCOUNT} />, {
      operations,
      hasFeature: (name) => name !== 'authn.admin',
    })
    expect(await screen.findByTitle(UNRESOLVED_TITLE)).toBeInTheDocument()
    expect(screen.queryByTitle(MISSING_TITLE)).toBeNull()
    expect(getAccount).not.toHaveBeenCalled()
  })

  it('uses two distinct markers for the two failures', async () => {
    const missing = createAdminOperations(
      makeAdminBackend({
        getAccount: () =>
          Promise.reject({ status: 404, code: 'client.http.404' }),
      }),
    )
    const refused = createAdminOperations(
      makeAdminBackend({
        getAccount: () =>
          Promise.reject({ status: 403, code: 'client.http.403' }),
      }),
    )
    const first = renderWithProviders(<AccountIdentity account={ACCOUNT} />, {
      operations: missing,
    })
    const missingMarker = await screen.findByTitle(MISSING_TITLE)
    first.unmount()
    renderWithProviders(<AccountIdentity account={ACCOUNT} />, {
      operations: refused,
    })
    const refusedMarker = await screen.findByTitle(UNRESOLVED_TITLE)
    expect(missingMarker.getAttribute('title')).not.toBe(
      refusedMarker.getAttribute('title'),
    )
  })
})


describe('AccountIdentity service-account marker', () => {
  it('marks a resolved service account and not a user account', async () => {
    const service = createAdminOperations(
      makeAdminBackend({
        getAccount: () =>
          Promise.resolve(
            accountFixture({
              id: 'acc-service',
              kind: 'service',
              tenant: 'system',
              display_name: 'Build agent',
            }),
          ),
      }),
    )
    const first = renderWithProviders(
      <AccountIdentity account="acc-service" />,
      { operations: service },
    )
    expect(await screen.findByText('Build agent')).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.serviceAccounts.marker),
    ).toBeInTheDocument()
    first.unmount()

    const user = createAdminOperations(makeAdminBackend())
    renderWithProviders(<AccountIdentity account="acc-1" />, {
      operations: user,
    })
    expect(await screen.findByText('Operator')).toBeInTheDocument()
    expect(screen.queryByText(zhCN.serviceAccounts.marker)).toBeNull()
  })
})

describe('AuditActorIdentity', () => {
  it('marks by actor_kind even when the account read resolves, is refused, answers 404 or is not issued', async () => {
    const serviceAccount = accountFixture({
      id: 'acc-service',
      kind: 'service',
      tenant: 'system',
      display_name: 'Build agent',
      identifiers: [],
    })
    const cases: Array<{
      readonly label: string
      readonly operations: ReturnType<typeof createAdminOperations>
      readonly hasFeature?: (name: FeatureName) => boolean
      readonly title?: string
    }> = [
      {
        label: 'resolved',
        operations: createAdminOperations(
          makeAdminBackend({
            getAccount: () => Promise.resolve(serviceAccount),
          }),
        ),
      },
      {
        label: 'refused',
        operations: createAdminOperations(
          makeAdminBackend({
            getAccount: () =>
              Promise.reject({ status: 403, code: 'authn.forbidden' }),
          }),
        ),
        title: UNRESOLVED_TITLE,
      },
      {
        label: 'missing',
        operations: createAdminOperations(
          makeAdminBackend({
            getAccount: () =>
              Promise.reject({ status: 404, code: 'client.http.404' }),
          }),
        ),
        title: MISSING_TITLE,
      },
      {
        label: 'gated',
        operations: createAdminOperations(makeAdminBackend()),
        hasFeature: (name) => name !== 'authn.admin',
        title: UNRESOLVED_TITLE,
      },
    ]
    for (const entry of cases) {
      const rendered = renderWithProviders(
        <AuditActorIdentity account="acc-service" actorKind="service" />,
        {
          operations: entry.operations,
          ...(entry.hasFeature === undefined
            ? {}
            : { hasFeature: entry.hasFeature }),
        },
      )
      expect(
        await screen.findByText(zhCN.serviceAccounts.marker),
        entry.label,
      ).toBeInTheDocument()
      if (entry.title !== undefined) {
        expect(await screen.findByTitle(entry.title)).toBeInTheDocument()
      } else {
        expect(await screen.findByText('Build agent')).toBeInTheDocument()
      }
      rendered.unmount()
    }
  })

  it('does not mark a user or empty actor_kind even when the account is a service account', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        getAccount: () =>
          Promise.resolve(
            accountFixture({
              id: 'acc-service',
              kind: 'service',
              tenant: 'system',
              display_name: 'Build agent',
            }),
          ),
      }),
    )
    for (const actorKind of ['user', '']) {
      const rendered = renderWithProviders(
        <AuditActorIdentity account="acc-service" actorKind={actorKind} />,
        { operations },
      )
      expect(await screen.findByText('Build agent')).toBeInTheDocument()
      expect(
        screen.queryByText(zhCN.serviceAccounts.marker),
        actorKind,
      ).toBeNull()
      rendered.unmount()
    }
  })
})
