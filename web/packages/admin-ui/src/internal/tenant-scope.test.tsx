import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { waitForCondition } from '@speed/test-utils/wait'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { TenantScope } from './tenant-scope.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { useAdminOperations } from '../operations.js'
import {
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
} from '../../test-utils/operations.js'
import type { AdminTenant } from '../operations.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

const TENANT: AdminTenant = tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })
const TENANT_LABEL = zhCN.common.tenant

function Scope({ initial = '' }: { readonly initial?: string }) {
  const [tenant, setTenant] = useState(initial)
  return <TenantScope value={tenant} onSelect={setTenant} />
}

function SeededScope({ seed }: { readonly seed: string }) {
  const [tenant, setTenant] = useState(seed)
  return (
    <TenantScope
      value={tenant}
      onSelect={setTenant}
      seed={seed}
      onSeedCleared={() => setTenant('')}
    />
  )
}

function RosterReload() {
  const operations = useAdminOperations()
  const tenants = operations.useTenants()
  return (
    <button type="button" onClick={() => void tenants.refetch()}>
      reload roster
    </button>
  )
}

describe('TenantScope', () => {
  it('is disabled and says it is loading while the roster read runs', () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => new Promise<readonly AdminTenant[]>(() => undefined),
      }),
    )
    renderWithProviders(<Scope />, { operations })
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByText(zhCN.common.tenantLoading)).toBeInTheDocument()
  })

  it('lists the roster once it settles', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve([TENANT]) }),
    )
    renderWithProviders(<Scope />, { operations })
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    expect(screen.getByLabelText(TENANT_LABEL)).not.toHaveAttribute(
      'aria-disabled',
      'true',
    )
    await user.click(screen.getByLabelText(TENANT_LABEL))
    expect(await screen.findByRole('option', { name: 'Acme' })).toBeInTheDocument()
  })

  it('marks the page behind the open tenant menu inert', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve([TENANT]) }),
    )
    const { container } = renderWithProviders(<Scope />, { operations })
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    await user.click(screen.getByLabelText(TENANT_LABEL))
    expect(await screen.findByRole('option', { name: 'Acme' })).toBeInTheDocument()
    expect(container).toHaveAttribute('inert')
  })

  it('leaves a deleted tenant out of the options', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
            tenantFixture({ name: 'halted', display_name: 'Halted', status: 'disabled' }),
            tenantFixture({ name: 'gone', display_name: 'Gone', status: 'deleted' }),
          ]),
      }),
    )
    renderWithProviders(<Scope />, { operations })
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    await user.click(screen.getByLabelText(TENANT_LABEL))
    expect(await screen.findByRole('option', { name: 'Acme' })).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'Halted' })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: 'Gone' })).toBeNull()
  })

  it('lists business organizations before personal ones, keeping the roster order within each group', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'personal-a', display_name: '个人甲', kind: 'personal' }),
            tenantFixture({ name: 'acme', display_name: 'acme', kind: 'business' }),
            tenantFixture({ name: 'personal-b', display_name: '个人乙', kind: 'personal' }),
            tenantFixture({ name: 'system', display_name: 'system', kind: 'business' }),
          ]),
      }),
    )
    renderWithProviders(<Scope />, { operations })
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    await user.click(screen.getByLabelText(TENANT_LABEL))
    await screen.findByRole('option', { name: 'acme' })
    expect(
      screen.getAllByRole('option').map((option) => option.textContent),
    ).toEqual([
      zhCN.common.tenantNone,
      'acme',
      'system',
      `个人甲 ${zhCN.common.tenantKind.personal}`,
      `个人乙 ${zhCN.common.tenantKind.personal}`,
    ])
  })

  it('marks personal and platform organizations in the options and not in the selected value', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
            tenantFixture({ name: 'alice', display_name: 'Alice', kind: 'personal', status: 'active' }),
            tenantFixture({ name: 'system', display_name: 'System', system: true, status: 'active' }),
          ]),
      }),
    )
    renderWithProviders(<Scope />, { operations })
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    await user.click(screen.getByLabelText(TENANT_LABEL))
    const business = await screen.findByRole('option', { name: 'Acme' })
    expect(
      within(business).queryByText(zhCN.common.tenantKind.personal),
    ).toBeNull()
    expect(
      within(business).queryByText(zhCN.common.tenantKind.platform),
    ).toBeNull()
    const personal = screen.getByRole('option', { name: /Alice/ })
    expect(
      within(personal).getByText(zhCN.common.tenantKind.personal),
    ).toBeInTheDocument()
    const platform = screen.getByRole('option', { name: /System/ })
    expect(
      within(platform).getByText(zhCN.common.tenantKind.platform),
    ).toBeInTheDocument()

    await user.click(personal)
    const selected = screen.getByLabelText(TENANT_LABEL)
    expect(selected).toHaveTextContent('Alice')
    expect(selected).not.toHaveTextContent(zhCN.common.tenantKind.personal)
  })

  it('clears a tenant seeded from the URL once the roster lists it as deleted', async () => {
    const user = userEvent.setup()
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
            tenantFixture({ name: 'gone', display_name: 'Gone', status: 'deleted' }),
          ]),
      }),
    )
    renderWithProviders(<SeededScope seed="gone" />, { operations })
    await waitForCondition(() => {
      expect(screen.getByLabelText(TENANT_LABEL)).not.toHaveTextContent('gone')
    })
    const selector = screen.getByLabelText(TENANT_LABEL)
    expect(selector).not.toHaveTextContent('Gone')
    await user.click(selector)
    expect(
      await screen.findByRole('option', { name: zhCN.common.tenantNone }),
    ).toHaveAttribute('aria-selected', 'true')
    expect(screen.queryByRole('option', { name: /gone/i })).toBeNull()
  })

  it('keeps a seed the roster does not list shown', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve([TENANT]) }),
    )
    renderWithProviders(<SeededScope seed="ghost" />, { operations })
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('ghost')
  })

  it('keeps a seed while the roster read is pending', () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => new Promise<readonly AdminTenant[]>(() => undefined),
      }),
    )
    renderWithProviders(<SeededScope seed="gone" />, { operations })
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('gone')
  })

  it('keeps a seed the roster answers 403 for', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.reject({ status: 403, code: 'client.http.403' }),
      }),
    )
    renderWithProviders(<SeededScope seed="gone" />, { operations })
    expect(
      await screen.findByText(zhCN.common.tenantForbidden),
    ).toBeInTheDocument()
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('gone')
  })

  it('keeps a seed when the roster read fails', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.reject(new Error('boom')) }),
    )
    renderWithProviders(<SeededScope seed="gone" />, { operations })
    expect(
      await screen.findByText(zhCN.common.tenantLoadFailed),
    ).toBeInTheDocument()
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('gone')
  })

  it('keeps a seed when the roster is empty', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve([]) }),
    )
    renderWithProviders(<SeededScope seed="gone" />, { operations })
    expect(await screen.findByText(zhCN.common.tenantEmpty)).toBeInTheDocument()
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('gone')
  })

  it('keeps a seed the roster lists as disabled', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'gone', display_name: 'Gone', status: 'disabled' }),
          ]),
      }),
    )
    renderWithProviders(<SeededScope seed="gone" />, { operations })
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('Gone')
  })

  it('does not clear a seed again when a later roster read lists it as deleted', async () => {
    const user = userEvent.setup()
    const listTenants = vi
      .fn()
      .mockResolvedValueOnce([TENANT])
      .mockResolvedValue([
        tenantFixture({ name: 'acme', display_name: 'Acme', status: 'deleted' }),
      ])
    const operations = createAdminOperations(makeAdminBackend({ listTenants }))
    renderWithProviders(
      <>
        <SeededScope seed="acme" />
        <RosterReload />
      </>,
      { operations },
    )
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    await user.click(screen.getByRole('button', { name: 'reload roster' }))
    await waitForCondition(() => {
      expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('acme')
    })
  })

  it('does not clear a re-selected seed when a later roster read lists it as deleted', async () => {
    const user = userEvent.setup()
    const listTenants = vi
      .fn()
      .mockResolvedValueOnce([
        TENANT,
        tenantFixture({ name: 'beta', display_name: 'Beta', status: 'active' }),
      ])
      .mockResolvedValue([
        tenantFixture({ name: 'acme', display_name: 'Acme', status: 'deleted' }),
        tenantFixture({ name: 'beta', display_name: 'Beta', status: 'active' }),
      ])
    const operations = createAdminOperations(makeAdminBackend({ listTenants }))
    renderWithProviders(
      <>
        <SeededScope seed="acme" />
        <RosterReload />
      </>,
      { operations },
    )
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    await user.click(screen.getByLabelText(TENANT_LABEL))
    await user.click(await screen.findByRole('option', { name: 'Beta' }))
    await user.click(screen.getByLabelText(TENANT_LABEL))
    await user.click(await screen.findByRole('option', { name: 'Acme' }))
    await user.click(screen.getByRole('button', { name: 'reload roster' }))
    await waitForCondition(() => {
      expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('acme')
    })
  })

  it('says a 403 refused the roster and offers no retry', async () => {
    const listTenants = vi.fn(() =>
      Promise.reject({ status: 403, code: 'client.http.403' }),
    )
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants }),
    )
    renderWithProviders(<Scope />, { operations })
    expect(
      await screen.findByText(zhCN.common.tenantForbidden),
    ).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: zhCN.common.tenantRetry })).toBeNull()
    expect(listTenants).toHaveBeenCalledTimes(1)
  })

  it('says the roster failed and retries with a re-read', async () => {
    const user = userEvent.setup()
    let calls = 0
    const listTenants = vi.fn(() => {
      calls += 1
      return calls === 1
        ? Promise.reject(new Error('boom'))
        : Promise.resolve([TENANT])
    })
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants }),
    )
    renderWithProviders(<Scope />, { operations })
    expect(await screen.findByText(zhCN.common.tenantLoadFailed)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: zhCN.common.tenantRetry }))
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoadFailed)).toBeNull()
    })
    await user.click(screen.getByLabelText(TENANT_LABEL))
    expect(await screen.findByRole('option', { name: 'Acme' })).toBeInTheDocument()
    expect(listTenants).toHaveBeenCalledTimes(2)
  })

  it('explains an empty roster', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({ listTenants: () => Promise.resolve([]) }),
    )
    renderWithProviders(<Scope />, { operations })
    expect(await screen.findByText(zhCN.common.tenantEmpty)).toBeInTheDocument()
  })

  it('keeps a tenant seeded from the URL shown, even when the roster fails', async () => {
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.reject(new Error('boom')),
      }),
    )
    renderWithProviders(<Scope initial="acme" />, { operations })
    expect(await screen.findByText(zhCN.common.tenantLoadFailed)).toBeInTheDocument()
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('acme')
  })

  it('keeps a seeded tenant shown before the roster settles and when it is empty', async () => {
    let finish!: (tenants: readonly AdminTenant[]) => void
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () =>
          new Promise<readonly AdminTenant[]>((resolve) => {
            finish = resolve
          }),
      }),
    )
    renderWithProviders(<Scope initial="acme" />, { operations })
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('acme')
    finish([])
    expect(await screen.findByText(zhCN.common.tenantEmpty)).toBeInTheDocument()
    expect(screen.getByLabelText(TENANT_LABEL)).toHaveTextContent('acme')
  })
})
