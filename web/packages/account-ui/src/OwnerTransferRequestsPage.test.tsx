/**
 * OwnerTransferRequestsPage checks the account-level list and detail and the two decisions.
 */

import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactElement } from 'react'
import { describe, expect, it } from 'vitest'
import { buttonClasses } from '@mui/material/Button'
import { uiKitResources } from '@speed/ui-kit'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import {
  errorResponse,
  jsonResponse,
  makeRealClientRigWithoutSession,
  type RealCall,
  type RealResponder,
} from '../test-utils/real-client.js'
import { renderWithProviders } from '../test-utils/render.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { OwnerTransferRequestsPage } from './OwnerTransferRequestsPage.js'

const LIST_PATH = '/api/v1/auth/me/owner-transfer-requests'
const DETAIL_PATH = `${LIST_PATH}/transfer-1`
const CONFIRM_PATH = `${DETAIL_PATH}/confirm`
const DECLINE_PATH = `${DETAIL_PATH}/decline`
const PROFILE_PATH = '/api/v1/auth/me'

const BREADCRUMB_NAV_LABEL = (
  uiKitResources['zh-CN'] as unknown as {
    readonly pageHeader: { readonly breadcrumbNav: string }
  }
).pageHeader.breadcrumbNav

// Copy that must not appear: a second explanation in the list card, a back
// button in the detail card and a terminal sentence beside the decision.
const RETIRED_PENDING_DESCRIPTION =
  '确认后你会成为组织所有者；在此之前，组织仍由当前所有者持有。'
const RETIRED_BACK = '返回转移请求列表'
const RETIRED_TERMINAL = '这条请求已不在待确认状态。'

const STATES = [
  'pending',
  'confirmed',
  'declined',
  'cancelled',
  'expired',
] as const

function requestFixture(
  overrides: Record<string, unknown> = {},
): Record<string, unknown> {
  return {
    id: 'transfer-1',
    tenant: 'acme-inc',
    tenant_display_name: '',
    from_display_name: '',
    from_username: '',
    requested_at: '2026-11-01T00:00:00Z',
    expires_at: '2026-11-08T00:00:00Z',
    status: 'pending',
    ...overrides,
  }
}

function mountPage(respond: RealResponder, ui?: ReactElement) {
  const rig = makeRealClientRigWithoutSession(respond)
  rig.store.set('access-1')
  const element =
    ui ??
    (
      <OwnerTransferRequestsPage
        requestHref={(id) => `/transfer-requests/${id}`}
      />
    )
  const rendered = renderWithProviders(element)
  return { rig, ...rendered }
}

async function confirmOnce(
  user: ReturnType<typeof userEvent.setup>,
  confirmLabel: string,
): Promise<void> {
  const dialog = await screen.findByRole('dialog')
  await user.click(within(dialog).getByRole('button', { name: confirmLabel }))
}

function paths(calls: readonly RealCall[]): readonly string[] {
  return calls.map((call) => call.path)
}

function heldResponse(): {
  readonly promise: Promise<Response>
  readonly resolve: (response: Response) => void
} {
  let resolve!: (response: Response) => void
  const promise = new Promise<Response>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function describeActive(): string {
  const active = document.activeElement
  if (active === null) {
    return 'document.activeElement is null'
  }
  return `document.activeElement is <${active.tagName.toLowerCase()}> ${
    active.textContent ?? ''
  }`
}

describe('OwnerTransferRequestsPage', () => {
  it('lists the pending requests and links each to its detail', async () => {
    const { rig } = mountPage((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return jsonResponse(200, { requests: [requestFixture()] })
      }
      return jsonResponse(404, null)
    })

    expect(await screen.findByText('acme-inc')).toBeInTheDocument()
    expect(
      screen.getByRole('link', { name: zhCN.transferRequests.open }),
    ).toHaveAttribute('href', '/transfer-requests/transfer-1')
    expect(screen.queryByText(/acc-/)).toBeNull()
    expect(rig.calls.every((call) => call.path.startsWith('/api/v1/auth/'))).toBe(
      true,
    )
    await expectNoAxeViolations()
  })

  it('lays the pending requests out as rows of one card', async () => {
    mountPage((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return jsonResponse(200, {
          requests: [
            requestFixture(),
            requestFixture({ id: 'transfer-2', tenant: 'beta-co' }),
          ],
        })
      }
      return jsonResponse(404, null)
    })

    const region = await screen.findByRole('region', {
      name: zhCN.transferRequests.pendingTitle,
    })
    await within(region).findByText('beta-co')
    expect(region).toHaveClass('MuiCard-root')
    expect(region.querySelectorAll('.MuiCard-root')).toHaveLength(0)

    const rows = within(region).getAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(within(region).getAllByRole('separator')).toHaveLength(1)
    expect(within(rows[0]!).queryByRole('separator')).toBeNull()
    expect(within(rows[1]!).getByRole('separator')).toBeInTheDocument()

    expect(
      within(region)
        .getAllByRole('heading', { level: 3 })
        .map((heading) => heading.textContent),
    ).toEqual(['acme-inc', 'beta-co'])
    expect(
      within(rows[0]!).getByRole('link', { name: zhCN.transferRequests.open }),
    ).toHaveAttribute('href', '/transfer-requests/transfer-1')
    expect(
      within(rows[1]!).getByRole('link', { name: zhCN.transferRequests.open }),
    ).toHaveAttribute('href', '/transfer-requests/transfer-2')
    await expectNoAxeViolations()
  })

  it('explains the list once, in the page subtitle', async () => {
    mountPage((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return jsonResponse(200, { requests: [requestFixture()] })
      }
      return jsonResponse(404, null)
    })

    await screen.findByText('acme-inc')
    expect(
      screen.getAllByText(zhCN.transferRequests.description),
    ).toHaveLength(1)
    expect(screen.queryByText(RETIRED_PENDING_DESCRIPTION)).toBeNull()
  })

  it('renders the empty list inside the card', async () => {
    mountPage((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return jsonResponse(200, { requests: [] })
      }
      return jsonResponse(404, null)
    })

    const region = await screen.findByRole('region', {
      name: zhCN.transferRequests.pendingTitle,
    })
    expect(
      await within(region).findByRole('heading', {
        level: 3,
        name: zhCN.transferRequests.emptyTitle,
      }),
    ).toBeInTheDocument()
    expect(within(region).queryByRole('listitem')).toBeNull()
    await expectNoAxeViolations()
  })

  it('renders a failed list read inside the card', async () => {
    mountPage((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return errorResponse(500, 'internal')
      }
      return jsonResponse(404, null)
    })

    const region = await screen.findByRole('region', {
      name: zhCN.transferRequests.pendingTitle,
    })
    expect(
      await within(region).findByRole('heading', {
        level: 3,
        name: zhCN.transferRequests.error.title,
      }),
    ).toBeInTheDocument()
  })

  it('shows the missing state without a retry when the detail read answers 404', async () => {
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        return errorResponse(404, 'transfer.not_found')
      },
      <OwnerTransferRequestsPage request="transfer-missing" />,
    )

    expect(
      await screen.findByRole('heading', {
        name: zhCN.transferRequests.error.notFoundTitle,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.transferRequests.error.notFound),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        name: zhCN.transferRequests.error.title,
      }),
    ).toBeNull()
    expect(
      screen.queryByRole('button', { name: zhCN.transferRequests.retry }),
    ).toBeNull()
  })

  it('keeps the retryable failure when the detail read fails otherwise', async () => {
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        return errorResponse(500, 'internal')
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    expect(
      await screen.findByRole('heading', {
        name: zhCN.transferRequests.error.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.transferRequests.retry }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('heading', {
        name: zhCN.transferRequests.error.notFoundTitle,
      }),
    ).toBeNull()
  })

  it('titles the detail with the organization under a breadcrumb back to the list', async () => {
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture() })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage
        request="transfer-1"
        listHref="/transfer-requests"
      />,
    )

    expect(
      await screen.findByRole('heading', { level: 1, name: 'acme-inc' }),
    ).toBeInTheDocument()
    const nav = screen.getByRole('navigation', { name: BREADCRUMB_NAV_LABEL })
    expect(
      within(nav).getByRole('link', { name: zhCN.transferRequests.title }),
    ).toHaveAttribute('href', '/transfer-requests')
    expect(within(nav).getByText('acme-inc')).toHaveAttribute(
      'aria-current',
      'page',
    )
    expect(within(nav).queryByRole('link', { name: 'acme-inc' })).toBeNull()
    expect(screen.queryByText(RETIRED_BACK)).toBeNull()
    expect(screen.queryByText(zhCN.transferRequests.description)).toBeNull()
    await expectNoAxeViolations()
  })

  it('labels the breadcrumb back to the list with the host-supplied listLabel', async () => {
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture() })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage
        request="transfer-1"
        listHref="/notifications"
        listLabel="Notifications"
      />,
    )

    await screen.findByRole('heading', { level: 1, name: 'acme-inc' })
    const nav = screen.getByRole('navigation', { name: BREADCRUMB_NAV_LABEL })
    expect(
      within(nav).getByRole('link', { name: 'Notifications' }),
    ).toHaveAttribute('href', '/notifications')
    expect(
      within(nav).queryByRole('link', {
        name: zhCN.transferRequests.title,
      }),
    ).toBeNull()
  })

  it.each(STATES)(
    'says what the %s state means under the status',
    async (status) => {
      mountPage(
        (call) => {
          if (call.path === PROFILE_PATH) {
            return jsonResponse(200, { time_zone: '' })
          }
          if (call.path === DETAIL_PATH) {
            return jsonResponse(200, { request: requestFixture({ status }) })
          }
          return jsonResponse(404, null)
        },
        <OwnerTransferRequestsPage request="transfer-1" />,
      )

      const group = await screen.findByRole('group', { name: 'acme-inc' })
      expect(
        within(group).getByText(zhCN.transferRequests.detailState[status]),
      ).toBeInTheDocument()
      for (const other of STATES) {
        if (other !== status) {
          expect(
            screen.queryByText(zhCN.transferRequests.detailState[other]),
          ).toBeNull()
        }
      }
      expect(screen.queryByText(RETIRED_TERMINAL)).toBeNull()
    },
  )

  it('renders no state sentence for a status it does not know', async () => {
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, {
            request: requestFixture({ status: 'archived' }),
          })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    await screen.findByRole('group', { name: 'acme-inc' })
    for (const status of STATES) {
      expect(
        screen.queryByText(zhCN.transferRequests.detailState[status]),
      ).toBeNull()
    }
  })

  it('puts the pending decisions in one action row with the confirmation last', async () => {
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture() })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    const group = await screen.findByRole('group', { name: 'acme-inc' })
    const decline = within(group).getByRole('button', {
      name: zhCN.transferRequests.decline,
    })
    const confirm = within(group).getByRole('button', {
      name: zhCN.transferRequests.confirm,
    })
    const row = decline.closest('[data-action-row]')
    expect(row).not.toBeNull()
    expect(row).toContainElement(confirm)
    expect(
      decline.compareDocumentPosition(confirm) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it('offers opening a confirmed organization from an action row', async () => {
    const opened: string[] = []
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, {
            request: requestFixture({ status: 'confirmed' }),
          })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage
        request="transfer-1"
        onOpenOrganization={(tenant) => {
          opened.push(tenant)
        }}
      />,
    )

    const group = await screen.findByRole('group', { name: 'acme-inc' })
    const open = within(group).getByRole('button', {
      name: zhCN.transferRequests.openOrganization,
    })
    expect(open.closest('[data-action-row]')).not.toBeNull()
    await userEvent.setup().click(open)
    expect(opened).toEqual(['acme-inc'])
  })

  it('confirms a pending request and re-reads the list, the detail and the profile', async () => {
    const user = userEvent.setup()
    let status = 'pending'
    const { rig } = mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, {
            request: requestFixture({ status }),
          })
        }
        if (call.method === 'POST' && call.path === CONFIRM_PATH) {
          status = 'confirmed'
          return new Response(null, { status: 204 })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    expect(
      await screen.findByRole('heading', { name: 'acme-inc' }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.transferRequests.status),
    ).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: zhCN.transferRequests.confirm }),
    )
    const dialog = await screen.findByRole('dialog')
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.transferRequests.confirm,
    })
    expect(confirm).toHaveClass(buttonClasses.colorPrimary)
    expect(confirm).not.toHaveClass(buttonClasses.colorError)
    await confirmOnce(user, zhCN.transferRequests.confirm)

    await waitFor(() =>
      expect(rig.calls).toContainEqual(
        expect.objectContaining({ method: 'POST', path: CONFIRM_PATH }),
      ),
    )
    expect(
      await screen.findByText(
        zhCN.transferRequests.confirmed.replace('{{tenant}}', 'acme-inc'),
      ),
    ).toBeInTheDocument()
    await waitFor(() =>
      expect(
        screen.getByText(zhCN.transferRequests.detailState.confirmed),
      ).toBeInTheDocument(),
    )
    expect(screen.getByText(zhCN.transferRequests.statusValues.confirmed)).toBeInTheDocument()
    for (const path of paths(rig.calls)) {
      expect(path.startsWith('/api/v1/auth/')).toBe(true)
    }
  })

  it('declines a pending request without changing ownership', async () => {
    const user = userEvent.setup()
    let status = 'pending'
    const { rig } = mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, {
            request: requestFixture({ status }),
          })
        }
        if (call.method === 'POST' && call.path === DECLINE_PATH) {
          status = 'declined'
          return new Response(null, { status: 204 })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    await screen.findByRole('heading', { name: 'acme-inc' })
    const group = screen.getByRole('group', { name: 'acme-inc' })
    expect(
      within(group).getByText(zhCN.transferRequests.detailState.pending),
    ).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: zhCN.transferRequests.decline }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.transferRequests.declineTitle.replace(
        '{{tenant}}',
        'acme-inc',
      ),
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.transferRequests.decline,
      }),
    )

    await waitFor(() =>
      expect(rig.calls).toContainEqual(
        expect.objectContaining({ method: 'POST', path: DECLINE_PATH }),
      ),
    )
    expect(
      await screen.findByText(zhCN.transferRequests.declined),
    ).toBeInTheDocument()
    await waitFor(() =>
      expect(screen.getByText(zhCN.transferRequests.statusValues.declined)).toBeInTheDocument(),
    )
    expect(
      within(group).getByText(zhCN.transferRequests.detailState.declined),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.transferRequests.detailState.pending),
    ).toBeNull()
    expect(screen.queryByText(RETIRED_TERMINAL)).toBeNull()
  })

  it('re-reads the detail after a conflict and names the expiry', async () => {
    const user = userEvent.setup()
    let status = 'pending'
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, {
            request: requestFixture({ status }),
          })
        }
        if (call.method === 'POST' && call.path === CONFIRM_PATH) {
          status = 'expired'
          return jsonResponse(409, {
            type: 'urn:speed:tenant:conflict',
            status: 409,
          })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    await screen.findByRole('heading', { name: 'acme-inc' })
    await user.click(
      screen.getByRole('button', { name: zhCN.transferRequests.confirm }),
    )
    await confirmOnce(user, zhCN.transferRequests.confirm)

    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.transferRequests.error.expired,
    )
  })

  it('marks only the confirming control busy and lands focus on the request card when its actions leave', async () => {
    const user = userEvent.setup()
    const held = heldResponse()
    let status = 'pending'
    const { rig } = mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture({ status }) })
        }
        if (call.method === 'POST' && call.path === CONFIRM_PATH) {
          return held.promise.then(() => {
            status = 'confirmed'
            return new Response(null, { status: 204 })
          })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    await screen.findByRole('heading', { name: 'acme-inc' })
    const confirmButton = screen.getByRole('button', {
      name: zhCN.transferRequests.confirm,
    })
    const declineButton = screen.getByRole('button', {
      name: zhCN.transferRequests.decline,
    })
    await user.click(confirmButton)
    await confirmOnce(user, zhCN.transferRequests.confirm)

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() =>
      expect(confirmButton).toHaveAttribute('aria-busy', 'true'),
    )
    expect(confirmButton).toHaveAttribute('aria-disabled', 'true')
    expect(confirmButton).toHaveFocus()

    expect(declineButton).toHaveAttribute('aria-disabled', 'true')
    expect(declineButton).not.toHaveAttribute('aria-busy')
    expect(declineButton).toHaveAccessibleDescription('')
    await user.click(declineButton)
    await user.keyboard('{Enter}')
    expect(
      rig.calls.filter(
        (call) => call.method === 'POST' && call.path === DECLINE_PATH,
      ),
    ).toHaveLength(0)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(declineButton).toHaveFocus()

    held.resolve(new Response(null, { status: 204 }))
    await screen.findByText(zhCN.transferRequests.detailState.confirmed)

    await waitFor(() => {
      expect(
        screen.getByRole('group', { name: 'acme-inc' }),
        describeActive(),
      ).toHaveFocus()
    })
  })

  it('marks only the declining control busy and lands focus on the request card when its actions leave', async () => {
    const user = userEvent.setup()
    const held = heldResponse()
    let status = 'pending'
    const { rig } = mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture({ status }) })
        }
        if (call.method === 'POST' && call.path === DECLINE_PATH) {
          return held.promise.then(() => {
            status = 'declined'
            return new Response(null, { status: 204 })
          })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    await screen.findByRole('heading', { name: 'acme-inc' })
    const confirmButton = screen.getByRole('button', {
      name: zhCN.transferRequests.confirm,
    })
    const declineButton = screen.getByRole('button', {
      name: zhCN.transferRequests.decline,
    })
    await user.click(declineButton)
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.transferRequests.declineTitle.replace(
        '{{tenant}}',
        'acme-inc',
      ),
    })
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.transferRequests.decline,
      }),
    )

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() =>
      expect(declineButton).toHaveAttribute('aria-busy', 'true'),
    )
    expect(declineButton).toHaveAttribute('aria-disabled', 'true')
    expect(declineButton).toHaveFocus()

    expect(confirmButton).toHaveAttribute('aria-disabled', 'true')
    expect(confirmButton).not.toHaveAttribute('aria-busy')
    expect(confirmButton).toHaveAccessibleDescription('')
    await user.click(confirmButton)
    expect(
      rig.calls.filter(
        (call) => call.method === 'POST' && call.path === CONFIRM_PATH,
      ),
    ).toHaveLength(0)
    expect(screen.queryByRole('dialog')).toBeNull()

    held.resolve(new Response(null, { status: 204 }))
    await screen.findByText(zhCN.transferRequests.detailState.declined)
    await waitFor(() => {
      expect(
        screen.getByRole('group', { name: 'acme-inc' }),
        describeActive(),
      ).toHaveFocus()
    })
  })

  it('leaves focus where the operator moved it while a decision is in flight', async () => {
    const user = userEvent.setup()
    const held = heldResponse()
    let status = 'pending'
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture({ status }) })
        }
        if (call.method === 'POST' && call.path === CONFIRM_PATH) {
          return held.promise.then(() => {
            status = 'confirmed'
            return new Response(null, { status: 204 })
          })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage
        request="transfer-1"
        listHref="/transfer-requests"
      />,
    )

    await screen.findByRole('heading', { name: 'acme-inc' })
    await user.click(
      screen.getByRole('button', { name: zhCN.transferRequests.confirm }),
    )
    await confirmOnce(user, zhCN.transferRequests.confirm)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const back = within(
      screen.getByRole('navigation', { name: BREADCRUMB_NAV_LABEL }),
    ).getByRole('link', { name: zhCN.transferRequests.title })
    back.focus()

    held.resolve(new Response(null, { status: 204 }))
    await screen.findByText(zhCN.transferRequests.detailState.confirmed)

    expect(back, describeActive()).toHaveFocus()
    expect(screen.getByRole('group', { name: 'acme-inc' })).not.toHaveFocus()
  })

  it('keeps the decision busy until the detail re-read that reports it settles', async () => {
    const user = userEvent.setup()
    const heldWrite = heldResponse()
    const heldReread = heldResponse()
    let rereadArmed = false
    const { rig } = mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          if (!rereadArmed) {
            return jsonResponse(200, { request: requestFixture() })
          }
          return heldReread.promise
        }
        if (call.method === 'POST' && call.path === CONFIRM_PATH) {
          return heldWrite.promise.then(() => {
            rereadArmed = true
            return new Response(null, { status: 204 })
          })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    await screen.findByRole('heading', { name: 'acme-inc' })
    const confirmButton = screen.getByRole('button', {
      name: zhCN.transferRequests.confirm,
    })
    const declineButton = screen.getByRole('button', {
      name: zhCN.transferRequests.decline,
    })
    await user.click(confirmButton)
    await confirmOnce(user, zhCN.transferRequests.confirm)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() =>
      expect(confirmButton).toHaveAttribute('aria-busy', 'true'),
    )

    await act(async () => {
      heldWrite.resolve(new Response(null, { status: 204 }))
    })
    await waitFor(() =>
      expect(
        rig.calls.filter(
          (call) => call.method === 'GET' && call.path === DETAIL_PATH,
        ),
      ).toHaveLength(2),
    )

    expect(confirmButton).toHaveAttribute('aria-busy', 'true')
    expect(confirmButton).toHaveAttribute('aria-disabled', 'true')
    expect(declineButton).toHaveAttribute('aria-disabled', 'true')
    await user.click(confirmButton)
    await user.click(declineButton)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(rig.calls.filter((call) => call.method === 'POST')).toHaveLength(1)

    await act(async () => {
      heldReread.resolve(
        jsonResponse(200, { request: requestFixture({ status: 'confirmed' }) }),
      )
    })
    await screen.findByText(zhCN.transferRequests.detailState.confirmed)
  })

  it('does not land focus from a decision that settled without removing the request', async () => {
    const user = userEvent.setup()
    let status = 'pending'
    const { queryClient } = mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture({ status }) })
        }
        if (call.method === 'POST' && call.path === CONFIRM_PATH) {
          return errorResponse(403, 'authn.forbidden')
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    await screen.findByRole('heading', { name: 'acme-inc' })
    await user.click(
      screen.getByRole('button', { name: zhCN.transferRequests.confirm }),
    )
    await confirmOnce(user, zhCN.transferRequests.confirm)

    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.transferRequests.error.unknown,
    )

    ;(document.activeElement as HTMLElement | null)?.blur()
    status = 'expired'
    await act(async () => {
      await queryClient.invalidateQueries()
    })
    await screen.findByText(zhCN.transferRequests.detailState.expired)

    expect(
      screen.getByRole('group', { name: 'acme-inc' }),
      describeActive(),
    ).not.toHaveFocus()
  })

  it('names the request in the list by its organization and owner names', async () => {
    mountPage((call) => {
      if (call.path === PROFILE_PATH) {
        return jsonResponse(200, { time_zone: '' })
      }
      if (call.path === LIST_PATH) {
        return jsonResponse(200, {
          requests: [
            requestFixture({
              tenant: 'g2-studio',
              tenant_display_name: 'G2 工作室',
              from_display_name: '林同事',
              from_username: 'g3colleague',
            }),
          ],
        })
      }
      return jsonResponse(404, null)
    })

    expect(await screen.findByRole('heading', { level: 3, name: 'G2 工作室' })).toBeInTheDocument()
    const from = screen.getByText(
      zhCN.transferRequests.from
        .replace('{{name}}', '林同事')
        .replace('{{username}}', 'g3colleague'),
    )
    const requested = screen.getByText(/^请求时间：/)
    expect(
      from.compareDocumentPosition(requested) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(screen.queryByText('g2-studio')).toBeNull()
  })

  it('names the organization by its display name on the detail and hands the host its name', async () => {
    const user = userEvent.setup()
    const opened: string[] = []
    let status = 'pending'
    const named = {
      tenant: 'g2-studio',
      tenant_display_name: 'G2 工作室',
      from_display_name: '林同事',
      from_username: 'g3colleague',
    }
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture({ ...named, status }) })
        }
        if (call.method === 'POST' && call.path === CONFIRM_PATH) {
          status = 'confirmed'
          return new Response(null, { status: 204 })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage
        request="transfer-1"
        listHref="/transfer-requests"
        onOpenOrganization={(tenant) => {
          opened.push(tenant)
        }}
      />,
    )

    expect(await screen.findByRole('heading', { level: 1, name: 'G2 工作室' })).toBeInTheDocument()
    const nav = screen.getByRole('navigation', { name: BREADCRUMB_NAV_LABEL })
    expect(within(nav).getByText('G2 工作室')).toHaveAttribute('aria-current', 'page')
    await screen.findByRole('group', { name: 'G2 工作室' })
    expect(screen.getByText(new RegExp('^来自：'))).toHaveTextContent(
      zhCN.transferRequests.from
        .replace('{{name}}', '林同事')
        .replace('{{username}}', 'g3colleague'),
    )
    expect(document.body.textContent).not.toContain('g2-studio')

    await user.click(screen.getByRole('button', { name: zhCN.transferRequests.confirm }))
    expect(
      await screen.findByRole('dialog', {
        name: zhCN.transferRequests.confirmTitle.replace('{{tenant}}', 'G2 工作室'),
      }),
    ).toBeInTheDocument()
    await confirmOnce(user, zhCN.transferRequests.confirm)

    expect(
      await screen.findByText(
        zhCN.transferRequests.confirmed.replace('{{tenant}}', 'G2 工作室'),
      ),
    ).toBeInTheDocument()
    const open = await screen.findByRole('button', {
      name: zhCN.transferRequests.openOrganization,
    })
    await user.click(open)
    expect(opened).toEqual(['g2-studio'])
  })

  it('falls back to the organization name when it has no display name', async () => {
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture({ tenant: 'g2-studio' }) })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" listHref="/transfer-requests" />,
    )

    expect(await screen.findByRole('heading', { level: 1, name: 'g2-studio' })).toBeInTheDocument()
    const nav = screen.getByRole('navigation', { name: BREADCRUMB_NAV_LABEL })
    expect(within(nav).getByText('g2-studio')).toHaveAttribute('aria-current', 'page')
    expect(await screen.findByRole('group', { name: 'g2-studio' })).toBeInTheDocument()
    expect(screen.queryByText(/^来自：/)).toBeNull()
  })

  it.each([
    {
      name: 'both names',
      from_display_name: '林同事',
      from_username: 'g3colleague',
      want: zhCN.transferRequests.from
        .replace('{{name}}', '林同事')
        .replace('{{username}}', 'g3colleague'),
    },
    {
      name: 'only the display name',
      from_display_name: '林同事',
      from_username: '',
      want: zhCN.transferRequests.fromName.replace('{{name}}', '林同事'),
    },
    {
      name: 'only the username',
      from_display_name: '',
      from_username: 'g3colleague',
      want: zhCN.transferRequests.fromName.replace('{{name}}', 'g3colleague'),
    },
    {
      name: 'the same display name and username',
      from_display_name: '林同事',
      from_username: '林同事',
      want: zhCN.transferRequests.fromName.replace('{{name}}', '林同事'),
    },
  ])('writes the from row with $name', async ({ name, want, ...overrides }) => {
    mountPage(
      (call) => {
        if (call.path === PROFILE_PATH) {
          return jsonResponse(200, { time_zone: '' })
        }
        if (call.path === DETAIL_PATH) {
          return jsonResponse(200, { request: requestFixture(overrides) })
        }
        return jsonResponse(404, null)
      },
      <OwnerTransferRequestsPage request="transfer-1" />,
    )

    expect(
      await screen.findByRole('group', { name: 'acme-inc' }),
      name,
    ).toBeInTheDocument()
    expect(screen.getByText(want), name).toBeInTheDocument()
  })
})
