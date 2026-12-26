import { describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { TenantStatusControl } from './tenant-status-control.js'
import type { AdminSetTenantStatusInput, AdminTenant } from '../operations.js'
import { renderWithProviders } from '../../test-utils/render.js'
import {
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
} from '../../test-utils/operations.js'
import { fill } from '../../test-utils/accounts-page.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

const FAILURE_ID = 'tenant-status-failure'
const ACTIVE = tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })
const DISABLED = tenantFixture({ name: 'acme', display_name: 'Acme', status: 'disabled' })

function switchName(name: string): string {
  return fill(zhCN.tenants.status.switchAria, { name })
}

function controlProps(tenant: AdminTenant) {
  return {
    tenant,
    onSuccess: vi.fn(),
    onFailure: vi.fn(),
    failureId: FAILURE_ID,
  }
}

describe('TenantStatusControl', () => {
  it('names the switch for the setting it controls in both states', () => {
    const operations = createAdminOperations(makeAdminBackend())
    const active = renderWithProviders(
      <TenantStatusControl {...controlProps(ACTIVE)} />,
      { operations },
    )
    expect(
      screen.getByRole('switch', { name: switchName('acme') }),
    ).toBeChecked()
    active.unmount()

    renderWithProviders(<TenantStatusControl {...controlProps(DISABLED)} />, {
      operations,
    })
    expect(
      screen.getByRole('switch', { name: switchName('acme') }),
    ).not.toBeChecked()
  })

  it('asks once before disabling, sends nothing on cancel, and writes once on confirm', async () => {
    const user = userEvent.setup()
    const writes: AdminSetTenantStatusInput[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        setTenantStatus: (input) => {
          writes.push(input)
          return Promise.resolve()
        },
      }),
    )
    const props = controlProps(ACTIVE)
    renderWithProviders(<TenantStatusControl {...props} />, { operations })

    await user.click(screen.getByRole('switch', { name: switchName('acme') }))
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByRole('heading', {
        name: fill(zhCN.tenants.status.disableTitle, { name: 'acme' }),
      }),
    ).toBeInTheDocument()
    expect(dialog).toHaveAccessibleDescription(
      fill(zhCN.tenants.status.disableMessage, { name: 'acme' }),
    )
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(writes).toEqual([])
    expect(props.onSuccess).not.toHaveBeenCalled()

    await user.click(screen.getByRole('switch', { name: switchName('acme') }))
    const again = await screen.findByRole('dialog')
    await user.click(
      within(again).getByRole('button', {
        name: zhCN.tenants.status.disableConfirm,
      }),
    )
    await waitFor(() => {
      expect(writes).toEqual([{ name: 'acme', status: 'disabled' }])
    })
    expect(props.onSuccess).toHaveBeenCalledWith(
      fill(zhCN.tenants.status.disabledSaved, { name: 'acme' }),
    )
    expect(props.onFailure).not.toHaveBeenCalled()
  })

  it('enables without confirmation and hands the named confirmation to the page', async () => {
    const user = userEvent.setup()
    const writes: AdminSetTenantStatusInput[] = []
    const operations = createAdminOperations(
      makeAdminBackend({
        setTenantStatus: (input) => {
          writes.push(input)
          return Promise.resolve()
        },
      }),
    )
    const props = controlProps(DISABLED)
    renderWithProviders(<TenantStatusControl {...props} />, { operations })

    await user.click(screen.getByRole('switch', { name: switchName('acme') }))
    expect(screen.queryByRole('dialog')).toBeNull()
    await waitFor(() => {
      expect(writes).toEqual([{ name: 'acme', status: 'active' }])
    })
    expect(props.onSuccess).toHaveBeenCalledWith(
      fill(zhCN.tenants.status.enabledSaved, { name: 'acme' }),
    )
    expect(props.onFailure).not.toHaveBeenCalled()
  })

  it('marks the switch invalid and points it at the page failure text when the write is refused', async () => {
    const user = userEvent.setup()
    const failure = { status: 403, code: 'tenant.protected' }
    const operations = createAdminOperations(
      makeAdminBackend({
        setTenantStatus: () => Promise.reject(failure),
      }),
    )
    const props = controlProps(DISABLED)
    renderWithProviders(
      <>
        <TenantStatusControl {...props} />
        <p id={FAILURE_ID}>failure text</p>
      </>,
      { operations },
    )
    const control = screen.getByRole('switch', { name: switchName('acme') })
    expect(control).not.toHaveAttribute('aria-invalid', 'true')
    await user.click(control)
    await waitFor(() => {
      expect(props.onFailure).toHaveBeenCalledWith(failure)
    })
    expect(props.onSuccess).not.toHaveBeenCalled()
    expect(control).toHaveAttribute('aria-invalid', 'true')
    expect(control).toHaveAttribute('aria-describedby', FAILURE_ID)
  })

  it.each([
    ['the platform organization', tenantFixture({ name: 'system', system: true })],
    ['a personal organization', tenantFixture({ name: 'alice', kind: 'personal' })],
    ['a tombstone', tenantFixture({ name: 'gone', status: 'deleted' })],
  ])('renders nothing for %s', (_label, tenant) => {
    const operations = createAdminOperations(makeAdminBackend())
    renderWithProviders(<TenantStatusControl {...controlProps(tenant)} />, {
      operations,
    })
    expect(screen.queryByRole('switch')).toBeNull()
  })
})

