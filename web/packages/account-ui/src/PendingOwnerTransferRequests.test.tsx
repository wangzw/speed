/**
 * PendingOwnerTransferRequests checks the notifications-page section: shown
 * only while a request is pending, silent while loading, one line on failure.
 */

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import {
  errorResponse,
  jsonResponse,
  makeRealClientRigWithoutSession,
  type RealResponder,
} from '../test-utils/real-client.js'
import { renderWithProviders } from '../test-utils/render.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { PendingOwnerTransferRequests } from './PendingOwnerTransferRequests.js'

const LIST_PATH = '/api/v1/auth/me/owner-transfer-requests'
const PROFILE_PATH = '/api/v1/auth/me'
const INBOX_PATH = '/api/v1/notifications'

function requestFixture(
  overrides: Record<string, unknown> = {},
): Record<string, unknown> {
  return {
    id: 'transfer-1',
    tenant: 'acme-inc',
    tenant_display_name: 'Acme',
    from_display_name: '林同事',
    from_username: 'g3colleague',
    requested_at: '2026-11-01T00:00:00Z',
    expires_at: '2026-11-08T00:00:00Z',
    status: 'pending',
    ...overrides,
  }
}

function mountSection(respond: RealResponder) {
  const rig = makeRealClientRigWithoutSession(respond)
  rig.store.set('access-1')
  const rendered = renderWithProviders(
    <PendingOwnerTransferRequests
      requestHref={(id) => `/transfer-requests/${id}`}
    />,
  )
  return { rig, ...rendered }
}

describe('PendingOwnerTransferRequests', () => {
  it('shows a titled card with one linked row per pending request', async () => {
    const { rig } = mountSection((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return jsonResponse(200, {
          requests: [
            requestFixture(),
            requestFixture({ id: 'transfer-2', tenant_display_name: 'Beta' }),
          ],
        })
      }
      return jsonResponse(404, null)
    })

    const region = await screen.findByRole('region', {
      name: zhCN.transferRequests.sectionTitle,
    })
    expect(await within(region).findByText('Acme')).toBeInTheDocument()
    expect(within(region).getByText('Beta')).toBeInTheDocument()
    expect(
      within(region).getAllByText(
        zhCN.transferRequests.from
          .replace('{{name}}', '林同事')
          .replace('{{username}}', 'g3colleague'),
      ),
    ).toHaveLength(2)
    expect(within(region).getAllByText(/^到期时间：/)).toHaveLength(2)
    const links = within(region).getAllByRole('link', {
      name: zhCN.transferRequests.open,
    })
    expect(links.map((link) => link.getAttribute('href'))).toEqual([
      '/transfer-requests/transfer-1',
      '/transfer-requests/transfer-2',
    ])
    expect(rig.calls.some((call) => call.path === INBOX_PATH)).toBe(false)
    await expectNoAxeViolations()
  })

  it('reads the account-level list without the current tenant', async () => {
    const { rig } = mountSection((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return jsonResponse(200, { requests: [requestFixture()] })
      }
      return jsonResponse(404, null)
    })

    await screen.findByRole('region', {
      name: zhCN.transferRequests.sectionTitle,
    })
    const reads = rig.calls.filter((call) => call.path === LIST_PATH)
    expect(reads).toHaveLength(1)
    expect(reads[0]?.method).toBe('GET')
    expect(reads[0]?.query).toBe('')
    expect(
      rig.calls.some(
        (call) =>
          call.path.includes('/tenants/') || /tenant/i.test(call.query),
      ),
    ).toBe(false)
  })

  it('lists only the requests that are still pending', async () => {
    mountSection((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return jsonResponse(200, {
          requests: [
            requestFixture({ status: 'confirmed', tenant_display_name: 'Done' }),
            requestFixture({ id: 'transfer-2', tenant_display_name: 'Beta' }),
          ],
        })
      }
      return jsonResponse(404, null)
    })

    const region = await screen.findByRole('region', {
      name: zhCN.transferRequests.sectionTitle,
    })
    expect(within(region).getByText('Beta')).toBeInTheDocument()
    expect(within(region).queryByText('Done')).toBeNull()
  })

  it('renders nothing when no request is pending', async () => {
    const { rig, container } = mountSection((call) => {
      if (call.path === LIST_PATH) {
        return jsonResponse(200, {
          requests: [requestFixture({ status: 'declined' })],
        })
      }
      return jsonResponse(404, null)
    })

    await waitFor(() =>
      expect(rig.calls.some((call) => call.path === LIST_PATH)).toBe(true),
    )
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(screen.queryByRole('region')).toBeNull()
    expect(screen.queryByText(zhCN.transferRequests.emptyTitle)).toBeNull()
    expect(container.querySelector('section, ul, [role="alert"]')).toBeNull()
  })

  it('renders nothing while the read is in flight', async () => {
    let release!: (response: Response) => void
    const held = new Promise<Response>((resolve) => {
      release = resolve
    })
    const { container } = mountSection((call) =>
      call.path === LIST_PATH ? held : jsonResponse(404, null),
    )

    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(container.querySelector('section, ul, [role="alert"]')).toBeNull()
    expect(screen.queryByRole('status')).toBeNull()

    release(jsonResponse(200, { requests: [requestFixture()] }))
    expect(
      await screen.findByRole('region', {
        name: zhCN.transferRequests.sectionTitle,
      }),
    ).toBeInTheDocument()
  })

  it('shows one error line with a retry and recovers on retry', async () => {
    const user = userEvent.setup()
    let failing = true
    mountSection((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return failing
          ? errorResponse(500, 'internal')
          : jsonResponse(200, { requests: [requestFixture()] })
      }
      return jsonResponse(404, null)
    })

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(zhCN.transferRequests.sectionError)
    expect(screen.queryByRole('region')).toBeNull()

    failing = false
    await user.click(
      within(alert).getByRole('button', { name: zhCN.transferRequests.retry }),
    )
    expect(
      await screen.findByRole('region', {
        name: zhCN.transferRequests.sectionTitle,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps the error line mounted and focused, marked busy, while a retry is in flight', async () => {
    const user = userEvent.setup()
    let attempt = 0
    let release!: (response: Response) => void
    const held = new Promise<Response>((resolve) => {
      release = resolve
    })
    mountSection((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        attempt += 1
        return attempt === 1 ? errorResponse(500, 'internal') : held
      }
      return jsonResponse(404, null)
    })

    const alert = await screen.findByRole('alert')
    const retry = within(alert).getByRole('button', {
      name: zhCN.transferRequests.retry,
    })
    await user.click(retry)

    await waitFor(() => expect(attempt).toBe(2))
    const pendingAlert = screen.getByRole('alert')
    expect(pendingAlert).toHaveAttribute('aria-busy', 'true')
    expect(pendingAlert).toHaveTextContent(zhCN.transferRequests.sectionError)
    expect(
      within(pendingAlert).getByRole('button', {
        name: zhCN.transferRequests.retry,
      }),
    ).toHaveFocus()

    release(jsonResponse(200, { requests: [requestFixture()] }))
    expect(
      await screen.findByRole('region', {
        name: zhCN.transferRequests.sectionTitle,
      }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('renders nothing once a retry succeeds with no pending request', async () => {
    const user = userEvent.setup()
    let failing = true
    mountSection((call) => {
      if (call.path === LIST_PATH) {
        return failing
          ? errorResponse(500, 'internal')
          : jsonResponse(200, { requests: [] })
      }
      return jsonResponse(404, null)
    })

    const alert = await screen.findByRole('alert')
    failing = false
    await user.click(
      within(alert).getByRole('button', { name: zhCN.transferRequests.retry }),
    )
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(screen.queryByRole('region')).toBeNull()
  })

  it('keeps the listed requests, marks them possibly out of date and offers a retry when a refresh fails', async () => {
    const user = userEvent.setup()
    let failing = false
    const { queryClient } = mountSection((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return failing
          ? errorResponse(500, 'internal')
          : jsonResponse(200, { requests: [requestFixture()] })
      }
      return jsonResponse(404, null)
    })

    const region = await screen.findByRole('region', {
      name: zhCN.transferRequests.sectionTitle,
    })
    await within(region).findByText('Acme')

    failing = true
    await queryClient.invalidateQueries()
    const stale = await within(region).findByText(
      zhCN.transferRequests.sectionStale,
    )
    expect(stale).toBeInTheDocument()
    expect(within(region).getByText('Acme')).toBeInTheDocument()

    failing = false
    await user.click(
      within(region).getByRole('button', {
        name: zhCN.transferRequests.retry,
      }),
    )
    await waitFor(() =>
      expect(
        within(region).queryByText(zhCN.transferRequests.sectionStale),
      ).toBeNull(),
    )
    expect(within(region).getByText('Acme')).toBeInTheDocument()
    await expectNoAxeViolations()
  })
})
