import { describe, expect, it, vi } from 'vitest'
import { useLayoutEffect } from 'react'
import { act, configure, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { buttonClasses } from '@mui/material/Button'
import { ownDeclarationsOf } from '@speed/test-utils/emitted-css'
import { AcceptInvitationScreen } from './AcceptInvitationScreen.js'
import type { InvitationOperations } from './AcceptInvitationScreen.js'
import { renderWithProviders } from '../test-utils/render.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import { DisplayTimeZoneProvider } from '@speed/ui-kit'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }

const INVITATION = {
  tenant: 'Acme',
  tenantDisplayName: 'Acme',
  email: 'invitee@example.com',
  status: 'pending',
  expiresAt: new Date(Date.now() + 7 * 24 * 60 * 60 * 1000).toISOString(),
}

const UNPROVED = {
  status: 403,
  code: 'authn.invitation_email_unproved',
}

const UNAUTHORIZED = {
  status: 401,
  code: 'client.http.401',
}

function operations(
  overrides: Partial<InvitationOperations> = {},
): InvitationOperations {
  return {
    readInvitation: () => Promise.resolve(INVITATION),
    acceptInvitation: () => Promise.resolve(),
    ...overrides,
  }
}

const anonymousActions = {
  onSignIn: vi.fn(),
  onRegister: vi.fn(),
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((settle, fail) => {
    resolve = settle
    reject = fail
  })
  return { promise, resolve, reject }
}

/** Clicks accept in a layout effect once the token prop changes, before the
 * screen's read effect has committed the new invitation. */
function AcceptOnTokenChange({ token }: { readonly token: string }): null {
  useLayoutEffect(() => {
    if (token === 'tok-2') {
      screen
        .getByRole('button', { name: zhCN.acceptInvitation.accept })
        .click()
    }
  }, [token])
  return null
}

describe('AcceptInvitationScreen', () => {
  it('renders the invitation and the host actions to an anonymous viewer', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations()}
        {...anonymousActions}
      />,
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.acceptInvitation.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText('Acme'),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.acceptInvitation.email.replace('{{email}}', 'invitee@example.com'),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.acceptInvitation.signIn }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.acceptInvitation.createAccount }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('reports the two host actions', async () => {
    const onSignIn = vi.fn()
    const onRegister = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations()}
        onSignIn={onSignIn}
        onRegister={onRegister}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.signIn }),
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.acceptInvitation.createAccount }),
    )
    expect(onSignIn).toHaveBeenCalledTimes(1)
    expect(onRegister).toHaveBeenCalledTimes(1)
  })

  it('names the inviter and the invited role when the invitation carries them', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              invitedByName: 'Ada Lovelace',
              role: 'tenant-admin',
            }),
        })}
      />,
    )
    expect(
      await screen.findByText(
        zhCN.acceptInvitation.invitedBy.replace('{{inviter}}', 'Ada Lovelace'),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.acceptInvitation.role.replace('{{role}}', 'tenant-admin'),
      ),
    ).toBeInTheDocument()
  })

  it('omits the role when the invitation carries none', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({ ...INVITATION, invitedByName: 'Ada Lovelace' }),
        })}
      />,
    )
    expect(
      await screen.findByText(
        zhCN.acceptInvitation.invitedBy.replace('{{inviter}}', 'Ada Lovelace'),
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.role.replace('{{role}}', ''), {
        exact: false,
      }),
    ).not.toBeInTheDocument()
  })

  it('lays the landing out as sentence, organization, role, address and expiry', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              invitedByName: 'Ada Lovelace',
              role: 'tenant-admin',
            }),
        })}
        {...anonymousActions}
      />,
    )
    const sentence = await screen.findByText(
      zhCN.acceptInvitation.invitedBy.replace('{{inviter}}', 'Ada Lovelace'),
    )
    const organization = screen.getByText('Acme')
    const role = screen.getByText(
      zhCN.acceptInvitation.role.replace('{{role}}', 'tenant-admin'),
    )
    const address = screen.getByText(
      zhCN.acceptInvitation.email.replace('{{email}}', INVITATION.email),
    )
    const expiry = screen.getByText(
      zhCN.acceptInvitation.expires.replace('{{expires}}', ''),
      { exact: false },
    )
    const order = [sentence, organization, role, address, expiry]
    for (let index = 1; index < order.length; index += 1) {
      expect(
        order[index - 1]?.compareDocumentPosition(order[index] as Node),
      ).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
    }
    expect(organization.tagName).toBe('P')
    expect(
      screen.queryByRole('heading', { name: 'Acme' }),
    ).not.toBeInTheDocument()
  })

  it('says the viewer was invited when the invitation names no inviter', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations()}
        {...anonymousActions}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.invited),
    ).toBeInTheDocument()
    expect(screen.getByText('Acme')).toBeInTheDocument()
  })

  it('shows the proof step on arrival when the signed-in caller has not proved the address', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readEligibility: () =>
            Promise.resolve({ state: 'pending', emailProved: false }),
        })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.unproved.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText('Acme'),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.acceptInvitation.email.replace('{{email}}', INVITATION.email),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.acceptInvitation.unproved.description.replace(
          '{{email}}',
          INVITATION.email,
        ),
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('offers the accept action when the signed-in caller proved the address', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readEligibility: () =>
            Promise.resolve({ state: 'pending', emailProved: true }),
        })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.unproved.title),
    ).not.toBeInTheDocument()
  })

  it('treats a 401 from the eligibility read as an anonymous visitor', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readEligibility: () => Promise.reject(UNAUTHORIZED),
        })}
        signedIn={true}
        {...anonymousActions}
      />,
    )
    expect(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.signIn }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('renders the terminal state the eligibility read judges for a pending link', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readEligibility: () =>
            Promise.resolve({ state: 'revoked', emailProved: true }),
        })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.revoked.title),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('renders the expired state with the inviter remedy', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({ ...INVITATION, status: 'expired' }),
        })}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.expired.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.acceptInvitation.expired.description),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('renders the revoked state', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({ ...INVITATION, status: 'revoked' }),
        })}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.revoked.title),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('renders the disabled-organization terminal state with its display name', async () => {
    const onHome = vi.fn()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              tenant: 'g2',
              tenantDisplayName: 'G2 工作室',
              status: 'tenant_disabled',
              invitedByName: 'Demo Operator',
              email: 'i***@demo.test',
              role: 'editor',
            }),
        })}
        signedIn={true}
        onHome={onHome}
      />,
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.acceptInvitation.tenantDisabled.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.acceptInvitation.tenantDisabled.description.replace(
          '{{tenant}}',
          'G2 工作室',
        ),
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.unproved.title),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText(
        zhCN.acceptInvitation.invitedBy.replace('{{inviter}}', 'Demo Operator'),
      ),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText(
        zhCN.acceptInvitation.email.replace('{{email}}', 'i***@demo.test'),
      ),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.role.replace('{{role}}', 'editor')),
    ).not.toBeInTheDocument()
    expect(
      screen.getAllByRole('button').map((button) => button.textContent),
    ).toEqual([zhCN.acceptInvitation.home])
  })

  it('renders the disabled-organization terminal state when the eligibility read judges it', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              tenant: 'g2',
              tenantDisplayName: 'G2 工作室',
            }),
          readEligibility: () =>
            Promise.resolve({ state: 'tenant_disabled', emailProved: false }),
        })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.acceptInvitation.tenantDisabled.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.acceptInvitation.tenantDisabled.description.replace(
          '{{tenant}}',
          'G2 工作室',
        ),
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.unproved.title),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('renders the deleted-organization terminal state when the eligibility read judges it', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              tenant: 'g2',
              tenantDisplayName: 'G2 工作室',
            }),
          readEligibility: () =>
            Promise.resolve({ state: 'tenant_deleted', emailProved: false }),
        })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.acceptInvitation.tenantDeleted.title,
      }),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.acceptInvitation.tenantDeleted.description),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.unproved.title),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('renders the deleted-organization terminal state without pointing to an inviter', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              tenant: '',
              tenantDisplayName: '',
              email: '',
              expiresAt: '',
              status: 'tenant_deleted',
            }),
        })}
        signedIn={true}
        onHome={vi.fn()}
      />,
    )
    expect(
      await screen.findByRole('heading', {
        name: zhCN.acceptInvitation.tenantDeleted.title,
      }),
    ).toBeInTheDocument()
    const description = screen.getByText(
      zhCN.acceptInvitation.tenantDeleted.description,
    )
    expect(description).not.toHaveTextContent('邀请人')
    expect(
      screen.queryByRole('heading', {
        name: zhCN.acceptInvitation.revoked.title,
      }),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.unproved.title),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
    expect(
      screen.getAllByRole('button').map((button) => button.textContent),
    ).toEqual([zhCN.acceptInvitation.home])
  })

  it('names the organization name when a disabled organization set no display name', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              tenant: 'g576-paused',
              tenantDisplayName: '',
              status: 'tenant_disabled',
            }),
        })}
      />,
    )
    expect(
      await screen.findByText(
        zhCN.acceptInvitation.tenantDisabled.description.replace(
          '{{tenant}}',
          'g576-paused',
        ),
      ),
    ).toBeInTheDocument()
  })

  it('trusts the server state instead of judging expiry from the local clock', async () => {
    const past = new Date(Date.now() - 60 * 1000).toISOString()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({ ...INVITATION, expiresAt: past }),
        })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.expired.title),
    ).not.toBeInTheDocument()
  })

  it('offers the organization to a member who opens an accepted link', async () => {
    const onOpenTenant = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({ ...INVITATION, status: 'accepted' }),
        })}
        signedIn={true}
        isMemberOf={(tenant) => tenant === INVITATION.tenant}
        onOpenTenant={onOpenTenant}
      />,
    )
    expect(
      await screen.findByText(
        zhCN.acceptInvitation.member.title.replace('{{tenant}}', 'Acme'),
      ),
    ).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: zhCN.acceptInvitation.member.open }),
    )
    expect(onOpenTenant).toHaveBeenCalledWith(INVITATION.tenant)
  })

  it('falls back to the organization name when it set no display name', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              tenant: 'acme',
              tenantDisplayName: '',
              status: 'accepted',
            }),
        })}
        signedIn={true}
        isMemberOf={() => true}
        onOpenTenant={() => undefined}
      />,
    )
    expect(
      await screen.findByText(
        zhCN.acceptInvitation.member.title.replace('{{tenant}}', 'acme'),
      ),
    ).toBeInTheDocument()
  })

  it('waits for the membership fact instead of saying an accepted link was used', async () => {
    let resolveRead: ((value: typeof INVITATION) => void) | undefined
    const readInvitation = vi.fn(
      () =>
        new Promise<typeof INVITATION>((resolve) => {
          resolveRead = resolve
        }),
    )
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
        signedIn={true}
        isMemberOf={() => undefined}
        onOpenTenant={() => undefined}
      />,
    )
    await waitFor(() => expect(resolveRead).toBeDefined())
    await act(() => {
      resolveRead?.({ ...INVITATION, status: 'accepted' })
    })
    expect(
      await screen.findByText(zhCN.acceptInvitation.loading),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.used.title),
    ).not.toBeInTheDocument()
  })

  it('says an accepted link was used to an anonymous viewer without waiting', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({ ...INVITATION, status: 'accepted' }),
        })}
        isMemberOf={() => undefined}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.used.title),
    ).toBeInTheDocument()
  })

  it('says the invitation was used when the accepted link is not this session’s organization', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({ ...INVITATION, status: 'accepted' }),
        })}
        signedIn={true}
        isMemberOf={() => false}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.used.title),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.member.open }),
    ).not.toBeInTheDocument()
  })

  it('accepts the invitation and fires onAccepted once', async () => {
    const acceptInvitation = vi.fn(() => Promise.resolve())
    const onAccepted = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(acceptInvitation).toHaveBeenCalledWith('tok-1')
    expect(
      await screen.findByText(zhCN.acceptInvitation.accepted.title),
    ).toBeInTheDocument()
    expect(onAccepted).toHaveBeenCalledTimes(1)
  })

  it('keeps an acceptance in flight when the host hands over new operations', async () => {
    const pending = deferred<void>()
    const acceptInvitation = vi.fn(() => pending.promise)
    const onAccepted = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    const accept = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.accept,
    })
    await user.click(accept)
    const secondRead = vi.fn(() => Promise.resolve(INVITATION))
    view.rerender(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation: secondRead, acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    expect(secondRead).not.toHaveBeenCalled()
    expect(acceptInvitation).toHaveBeenCalledTimes(1)
    expect(accept).toHaveFocus()
    expect(accept).toHaveAttribute('aria-disabled', 'true')
    expect(accept).toHaveAttribute('aria-busy', 'true')
    await act(async () => {
      pending.resolve()
    })
    expect(
      await screen.findByText(zhCN.acceptInvitation.accepted.title),
    ).toBeInTheDocument()
    expect(onAccepted).toHaveBeenCalledTimes(1)
  })

  it('does not reopen a settled acceptance when the host hands over new operations', async () => {
    const onAccepted = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations()}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    await screen.findByText(zhCN.acceptInvitation.accepted.title)
    const secondRead = vi.fn(() => Promise.resolve(INVITATION))
    view.rerender(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation: secondRead })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    expect(secondRead).not.toHaveBeenCalled()
    expect(
      screen.getByText(zhCN.acceptInvitation.accepted.title),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
    expect(onAccepted).toHaveBeenCalledTimes(1)
  })

  it('delivers a late acceptance to the latest onAccepted', async () => {
    const pending = deferred<void>()
    const acceptInvitation = vi.fn(() => pending.promise)
    const first = vi.fn()
    const second = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        onAccepted={first}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    view.rerender(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        onAccepted={second}
      />,
    )
    await act(async () => {
      pending.resolve()
    })
    expect(
      await screen.findByText(zhCN.acceptInvitation.accepted.title),
    ).toBeInTheDocument()
    expect(second).toHaveBeenCalledTimes(1)
    expect(first).not.toHaveBeenCalled()
  })

  it('discards an acceptance outcome that lands after the token changed', async () => {
    const firstRead = deferred<typeof INVITATION>()
    const secondRead = deferred<typeof INVITATION>()
    const acceptance = deferred<void>()
    const readInvitation = vi.fn((token: string) =>
      token === 'tok-1' ? firstRead.promise : secondRead.promise,
    )
    const acceptInvitation = vi.fn(() => acceptance.promise)
    const onAccepted = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    await act(async () => {
      firstRead.resolve(INVITATION)
    })
    await user.click(
      screen.getByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    expect(acceptInvitation).toHaveBeenCalledWith('tok-1')
    view.rerender(
      <AcceptInvitationScreen
        token="tok-2"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    await act(async () => {
      secondRead.resolve({
        ...INVITATION,
        tenant: 'Other',
        tenantDisplayName: 'Other',
      })
    })
    await act(async () => {
      acceptance.resolve()
    })
    expect(onAccepted).not.toHaveBeenCalled()
    expect(
      screen.queryByText(zhCN.acceptInvitation.accepted.title),
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByText('Other'),
    ).toBeInTheDocument()
  })

  it('discards a refusal that lands after the token changed', async () => {
    const acceptance = deferred<void>()
    const readInvitation = vi.fn((token: string) =>
      Promise.resolve(
        token === 'tok-1'
          ? INVITATION
          : { ...INVITATION, tenant: 'Other', tenantDisplayName: 'Other' },
      ),
    )
    const acceptInvitation = vi.fn(() => acceptance.promise)
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    view.rerender(
      <AcceptInvitationScreen
        token="tok-2"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByText('Other'),
    ).toBeInTheDocument()
    await act(async () => {
      acceptance.reject({ status: 503, code: 'authn.unavailable' })
    })
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('sends the shown invitation’s token when the token prop just changed', async () => {
    const acceptInvitation = vi.fn(() => new Promise<void>(() => {}))
    const view = renderWithProviders(
      <>
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({ acceptInvitation })}
          signedIn={true}
        />
        <AcceptOnTokenChange token="tok-1" />
      </>,
    )
    await screen.findByRole('button', { name: zhCN.acceptInvitation.accept })
    view.rerender(
      <>
        <AcceptInvitationScreen
          token="tok-2"
          invitations={operations({ acceptInvitation })}
          signedIn={true}
        />
        <AcceptOnTokenChange token="tok-2" />
      </>,
    )
    expect(acceptInvitation).toHaveBeenCalledWith('tok-1')
  })

  it('discards an acceptance that lands after the token was replaced and restored', async () => {
    const reads: Array<ReturnType<typeof deferred<typeof INVITATION>>> = []
    const readInvitation = vi.fn(() => {
      const read = deferred<typeof INVITATION>()
      reads.push(read)
      return read.promise
    })
    const acceptance = deferred<void>()
    const acceptInvitation = vi.fn(() => acceptance.promise)
    const onAccepted = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    await act(async () => {
      reads[0]?.resolve(INVITATION)
    })
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    expect(acceptInvitation).toHaveBeenCalledTimes(1)
    for (const token of ['tok-2', 'tok-1']) {
      view.rerender(
        <AcceptInvitationScreen
          token={token}
          invitations={operations({ readInvitation, acceptInvitation })}
          signedIn={true}
          onAccepted={onAccepted}
        />,
      )
      await act(async () => {
        reads[reads.length - 1]?.resolve(INVITATION)
      })
    }
    expect(acceptInvitation).toHaveBeenCalledTimes(1)
    await act(async () => {
      acceptance.resolve()
    })
    expect(onAccepted).not.toHaveBeenCalled()
    expect(
      screen.queryByText(zhCN.acceptInvitation.accepted.title),
    ).not.toBeInTheDocument()
  })

  it('discards an acceptance that lands after the session state changed', async () => {
    const reads: Array<ReturnType<typeof deferred<typeof INVITATION>>> = []
    const readInvitation = vi.fn(() => {
      const read = deferred<typeof INVITATION>()
      reads.push(read)
      return read.promise
    })
    const acceptance = deferred<void>()
    const acceptInvitation = vi.fn(() => acceptance.promise)
    const onAccepted = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    await act(async () => {
      reads[0]?.resolve(INVITATION)
    })
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    expect(acceptInvitation).toHaveBeenCalledTimes(1)
    view.rerender(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={false}
        onAccepted={onAccepted}
      />,
    )
    await act(async () => {
      reads[reads.length - 1]?.resolve(INVITATION)
    })
    await act(async () => {
      acceptance.resolve()
    })
    expect(onAccepted).not.toHaveBeenCalled()
    expect(
      screen.queryByText(zhCN.acceptInvitation.accepted.title),
    ).not.toBeInTheDocument()
  })

  it('discards an acceptance that lands after the screen unmounted', async () => {
    const pending = deferred<void>()
    const acceptInvitation = vi.fn(() => pending.promise)
    const onAccepted = vi.fn()
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    view.unmount()
    await act(async () => {
      pending.resolve()
    })
    expect(onAccepted).not.toHaveBeenCalled()
  })

  it('keeps an acceptance after the StrictMode double mount', async () => {
    configure({ reactStrictMode: true })
    try {
      const acceptInvitation = vi.fn(() => Promise.resolve())
      const onAccepted = vi.fn()
      const user = userEvent.setup()
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({ acceptInvitation })}
          signedIn={true}
          onAccepted={onAccepted}
        />,
      )
      await user.click(
        await screen.findByRole('button', {
          name: zhCN.acceptInvitation.accept,
        }),
      )
      expect(
        await screen.findByText(zhCN.acceptInvitation.accepted.title),
      ).toBeInTheDocument()
      expect(onAccepted).toHaveBeenCalledTimes(1)
    } finally {
      configure({ reactStrictMode: false })
    }
  })

  it('does not carry a refusal into the next token’s screen', async () => {
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 503, code: 'authn.unavailable' }),
    )
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.unavailable,
    )
    view.rerender(
      <AcceptInvitationScreen
        token="tok-2"
        invitations={operations({
          readInvitation: () =>
            Promise.resolve({
              ...INVITATION,
              tenant: 'Other',
              tenantDisplayName: 'Other',
            }),
          acceptInvitation,
        })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByText('Other'),
    ).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('closes the proof step when the token changes', async () => {
    const acceptInvitation = vi.fn(() => Promise.reject(UNPROVED))
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.unproved.title),
    ).toBeInTheDocument()
    view.rerender(
      <AcceptInvitationScreen
        token="tok-2"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.unproved.title),
    ).not.toBeInTheDocument()
  })

  it('closes the tenant note when the token changes', async () => {
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 409, code: 'authn.invitation_tenant_inactive' }),
    )
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.tenantInactive.title),
    ).toBeInTheDocument()
    view.rerender(
      <AcceptInvitationScreen
        token="tok-2"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.acceptInvitation.tenantInactive.title),
    ).not.toBeInTheDocument()
  })

  it('clears a stale refusal when the session state changes', async () => {
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 503, code: 'authn.unavailable' }),
    )
    const user = userEvent.setup()
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.unavailable,
    )
    for (const nextSignedIn of [false, true]) {
      view.rerender(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({ acceptInvitation })}
          signedIn={nextSignedIn}
        />,
      )
    }
    expect(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('keeps the accept control focused and marked busy while the acceptance runs', async () => {
    const pending = deferred<void>()
    const acceptInvitation = vi.fn(() => pending.promise)
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    const accept = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.accept,
    })
    await user.click(accept)
    expect(accept).toHaveFocus()
    expect(accept).toHaveAttribute('aria-disabled', 'true')
    expect(accept).toHaveAttribute('aria-busy', 'true')
    expect(acceptInvitation).toHaveBeenCalledTimes(1)
    await user.click(accept)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(acceptInvitation).toHaveBeenCalledTimes(1)
    await act(async () => {
      pending.resolve()
    })
    expect(
      await screen.findByText(zhCN.acceptInvitation.accepted.title),
    ).toBeInTheDocument()
  })

  it('fills a status region that stood empty with the acceptance confirmation', async () => {
    const acceptInvitation = vi.fn(() => Promise.resolve())
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await screen.findByRole('button', { name: zhCN.acceptInvitation.accept })
    const region = screen.getByRole('status')
    expect(region).toBeEmptyDOMElement()
    await user.click(
      screen.getByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    await waitFor(() =>
      expect(region).toHaveTextContent(zhCN.acceptInvitation.accepted.title),
    )
    expect(region).toHaveTextContent(
      zhCN.acceptInvitation.accepted.description,
    )
    expect(screen.getByRole('status')).toBe(region)
  })

  it('moves focus to the completion heading when the acceptance lands', async () => {
    const pending = deferred<void>()
    const acceptInvitation = vi.fn(() => pending.promise)
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    await act(async () => {
      pending.resolve()
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.accepted.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
  })

  it('leaves focus where the operator moved it when the acceptance lands', async () => {
    const pending = deferred<void>()
    const acceptInvitation = vi.fn(() => pending.promise)
    const user = userEvent.setup()
    renderWithProviders(
      <>
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({ acceptInvitation })}
          signedIn={true}
        />
        <button type="button">Elsewhere</button>
      </>,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    const elsewhere = screen.getByRole('button', { name: 'Elsewhere' })
    elsewhere.focus()
    expect(elsewhere).toHaveFocus()
    await act(async () => {
      pending.resolve()
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.accepted.title,
    })
    expect(elsewhere).toHaveFocus()
    expect(heading).not.toHaveFocus()
  })

  it('re-reads a 409 refusal and renders the terminal state instead of the refusal sentence', async () => {
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return Promise.resolve(
        reads === 1
          ? INVITATION
          : { ...INVITATION, status: 'accepted' as const },
      )
    })
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 409, code: 'authn.invitation_terminal' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
        isMemberOf={() => false}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.used.title),
    ).toBeInTheDocument()
    expect(readInvitation).toHaveBeenCalledTimes(2)
    expect(
      screen.queryByText(zhCN.errors.authn.invitation_terminal),
    ).not.toBeInTheDocument()
  })

  it('explains a disabled organization instead of silently re-reading the link', async () => {
    const readInvitation = vi.fn(() => Promise.resolve(INVITATION))
    const acceptInvitation = vi.fn(() =>
      Promise.reject({
        status: 409,
        code: 'authn.invitation_tenant_inactive',
      }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.tenantInactive.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.acceptInvitation.tenantInactive.description),
    ).toBeInTheDocument()
    expect(readInvitation).toHaveBeenCalledTimes(1)
    expect(
      screen.getByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.queryByText(zhCN.errors.authn.invitation_terminal),
    ).not.toBeInTheDocument()
  })

  it('keeps the suspended-membership text instead of re-reading into a revoked link', async () => {
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return Promise.resolve(
        reads === 1
          ? INVITATION
          : { ...INVITATION, status: 'revoked' as const },
      )
    })
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 409, code: 'authn.membership_inactive' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.membership_inactive,
    )
    expect(
      screen.queryByText(zhCN.acceptInvitation.revoked.title),
    ).not.toBeInTheDocument()
    expect(readInvitation).toHaveBeenCalledTimes(1)
  })

  it('keeps the refusal visible when a 409 re-read still answers pending', async () => {
    const reread = deferred<typeof INVITATION>()
    const readInvitation = vi
      .fn()
      .mockImplementationOnce(() => Promise.resolve(INVITATION))
      .mockImplementationOnce(() => reread.promise)
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 409, code: 'authn.invitation_terminal' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.invitation_terminal,
    )
    await waitFor(() => expect(readInvitation).toHaveBeenCalledTimes(2))
    await act(async () => {
      reread.resolve(INVITATION)
    })
    expect(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    ).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.invitation_terminal,
    )
  })

  it('keeps the loaded screen and the refusal while the 409 re-read is in flight', async () => {
    const reread = deferred<typeof INVITATION>()
    const readInvitation = vi
      .fn()
      .mockImplementationOnce(() => Promise.resolve(INVITATION))
      .mockImplementationOnce(() => reread.promise)
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 409, code: 'authn.invitation_terminal' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    await waitFor(() => expect(readInvitation).toHaveBeenCalledTimes(2))
    expect(screen.getByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.invitation_terminal,
    )
    expect(
      screen.queryByText(zhCN.acceptInvitation.loading),
    ).not.toBeInTheDocument()
    const accept = screen.getByRole('button', {
      name: zhCN.acceptInvitation.accept,
    })
    expect(accept).toHaveAttribute('aria-busy', 'true')
    await user.click(accept)
    expect(acceptInvitation).toHaveBeenCalledTimes(1)
    await act(async () => {
      reread.resolve(INVITATION)
    })
    const restored = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.accept,
    })
    expect(restored).not.toHaveAttribute('aria-busy', 'true')
    expect(screen.getByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.invitation_terminal,
    )
  })

  it('keeps the refusal when the 409 re-read answers pending at once', async () => {
    const readInvitation = vi
      .fn()
      .mockImplementationOnce(() => Promise.resolve(INVITATION))
      .mockImplementationOnce(() => Promise.resolve(INVITATION))
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 409, code: 'authn.invitation_terminal' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation, acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).toBeInTheDocument()
    expect(readInvitation).toHaveBeenCalledTimes(2)
    expect(screen.getByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.invitation_terminal,
    )
    expect(
      screen.queryByText(zhCN.acceptInvitation.loading),
    ).not.toBeInTheDocument()
  })

  it('starts over when the token changes while the new read is deferred', async () => {
    const secondRead = deferred<typeof INVITATION>()
    const readInvitation = vi.fn((token: string) =>
      token === 'tok-1' ? Promise.resolve(INVITATION) : secondRead.promise,
    )
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByText('Acme'),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).toBeInTheDocument()
    view.rerender(
      <AcceptInvitationScreen
        token="tok-2"
        invitations={operations({ readInvitation })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.loading),
    ).toBeInTheDocument()
    expect(
      screen.queryByText('Acme'),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('starts over when the session ends while the re-read is deferred', async () => {
    const secondRead = deferred<typeof INVITATION>()
    const readInvitation = vi
      .fn()
      .mockImplementationOnce(() => Promise.resolve(INVITATION))
      .mockImplementationOnce(() => secondRead.promise)
    const view = renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
        signedIn={true}
      />,
    )
    expect(
      await screen.findByText('Acme'),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).toBeInTheDocument()
    view.rerender(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
        signedIn={false}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.loading),
    ).toBeInTheDocument()
    expect(
      screen.queryByText('Acme'),
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
  })

  it('renders the dedicated text when a non-user account is refused', async () => {
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 403, code: 'authn.invitation_target_invalid' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent(
      zhCN.errors.authn.invitation_target_invalid,
    )
    expect(banner).not.toHaveTextContent(zhCN.errors.unknown)
  })

  it('reports a refused acceptance with the answer code and stays retryable', async () => {
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 503, code: 'authn.unavailable' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(
      await screen.findByText(zhCN.errors.authn.unavailable),
    ).toBeInTheDocument()
    const accept = screen.getByRole('button', {
      name: zhCN.acceptInvitation.accept,
    })
    expect(accept).toHaveFocus()
    expect(accept).not.toHaveAttribute('aria-disabled', 'true')
  })

  it('shows the proof step when the caller has not proved the invited email', async () => {
    const acceptInvitation = vi.fn(() => Promise.reject(UNPROVED))
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.unproved.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        zhCN.acceptInvitation.unproved.description.replace(
          '{{email}}',
          INVITATION.email,
        ),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: zhCN.acceptInvitation.unproved.retry,
      }),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.accept }),
    ).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('moves focus to the proof step’s first control when it replaces the accept action', async () => {
    const acceptInvitation = vi.fn(() => Promise.reject(UNPROVED))
    const onProveEmail = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        account={{ displayName: '', username: 'grace', provedEmails: [] }}
        onSwitchAccount={vi.fn()}
        onProveEmail={onProveEmail}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    const prove = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.unproved.proveEmail,
    })
    await waitFor(() => expect(prove).toHaveFocus())
  })

  it('points at the host account surface from the proof step', async () => {
    const acceptInvitation = vi.fn(() => Promise.reject(UNPROVED))
    const onProveEmail = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        onProveEmail={onProveEmail}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.unproved.proveEmail,
      }),
    )
    expect(onProveEmail).toHaveBeenCalledTimes(1)
  })

  it('accepts again after the address is proved', async () => {
    const acceptInvitation = vi
      .fn()
      .mockRejectedValueOnce(UNPROVED)
      .mockResolvedValueOnce(undefined)
    const onAccepted = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        onAccepted={onAccepted}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.unproved.retry,
      }),
    )
    expect(acceptInvitation).toHaveBeenCalledTimes(2)
    expect(
      await screen.findByText(zhCN.acceptInvitation.accepted.title),
    ).toBeInTheDocument()
    expect(onAccepted).toHaveBeenCalledTimes(1)
  })

  it('holds the prove-email action back without a reason while an acceptance runs', async () => {
    const pending = deferred<void>()
    const acceptInvitation = vi.fn(() => pending.promise)
    const onProveEmail = vi.fn()
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readEligibility: () =>
            Promise.resolve({ state: 'pending', emailProved: false }),
          acceptInvitation,
        })}
        signedIn={true}
        onProveEmail={onProveEmail}
      />,
    )
    const retry = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.unproved.retry,
    })
    const prove = screen.getByRole('button', {
      name: zhCN.acceptInvitation.unproved.proveEmail,
    })
    await user.click(retry)
    expect(retry).toHaveFocus()
    expect(retry).toHaveAttribute('aria-disabled', 'true')
    expect(retry).toHaveAttribute('aria-busy', 'true')

    expect(prove).toHaveAttribute('aria-disabled', 'true')
    expect(prove).not.toHaveAttribute('aria-busy', 'true')
    expect(prove).not.toHaveAccessibleDescription()

    prove.focus()
    expect(prove).toHaveFocus()
    await user.click(prove)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(onProveEmail).not.toHaveBeenCalled()

    await act(async () => {
      pending.resolve()
    })
    expect(
      await screen.findByText(zhCN.acceptInvitation.accepted.title),
    ).toBeInTheDocument()
  })

  it('reports a failed retry from the proof step instead of staying silent', async () => {
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 429, code: 'authn.throttled' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readEligibility: () =>
            Promise.resolve({ state: 'pending', emailProved: false }),
          acceptInvitation,
        })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.unproved.retry,
      }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.throttled,
    )
    expect(
      screen.getByText(zhCN.acceptInvitation.unproved.title),
    ).toBeInTheDocument()
  })

  it('reports a 503 and a network failure from the proof step', async () => {
    const acceptInvitation = vi
      .fn()
      .mockRejectedValueOnce({ status: 503, code: 'authn.unavailable' })
      .mockRejectedValueOnce({ code: 'client.network' })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readEligibility: () =>
            Promise.resolve({ state: 'pending', emailProved: false }),
          acceptInvitation,
        })}
        signedIn={true}
      />,
    )
    const retry = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.unproved.retry,
    })
    await user.click(retry)
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.unavailable,
    )
    expect(
      screen.getByText(zhCN.acceptInvitation.unproved.title),
    ).toBeInTheDocument()

    await user.click(retry)
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.client.network,
    )
    expect(
      screen.getByText(zhCN.acceptInvitation.unproved.title),
    ).toBeInTheDocument()
  })

  it('explains a disabled organization from the proof step', async () => {
    const acceptInvitation = vi.fn(() =>
      Promise.reject({
        status: 409,
        code: 'authn.invitation_tenant_inactive',
      }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readEligibility: () =>
            Promise.resolve({ state: 'pending', emailProved: false }),
          acceptInvitation,
        })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.unproved.retry,
      }),
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.tenantInactive.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.acceptInvitation.tenantInactive.description),
    ).toBeInTheDocument()
  })

  it('leaves a refusal that is not the unproved email to the banner', async () => {
    const acceptInvitation = vi.fn(() =>
      Promise.reject({ status: 500, code: 'authn.unavailable' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.unavailable,
    )
    expect(
      screen.queryByText(zhCN.acceptInvitation.unproved.title),
    ).not.toBeInTheDocument()
  })

  it('renders the invalid-link text and the most-recent-link hint for a bare 404', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.reject({ status: 404, code: 'client.http.404' }),
        })}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.missing.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.acceptInvitation.missing.description),
    ).toBeInTheDocument()
    const hint = screen.getByText(zhCN.acceptInvitation.missing.hint)
    expect(hint).toHaveTextContent('邀请链接')
    expect(hint).not.toHaveTextContent('邮件')
  })

  it('offers the sign-in from a missing invitation as a full-width contained button', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.reject({ status: 404, code: 'client.http.404' }),
        })}
        onSignIn={() => undefined}
      />,
    )
    const signIn = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.signIn,
    })
    expect(signIn).toHaveClass(buttonClasses.contained)
    expect(ownDeclarationsOf(signIn)).toContain('width:100%')
  })

  it('renders the unavailable text for a 409 read answer', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({
          readInvitation: () =>
            Promise.reject({ status: 409, code: 'authn.invitation_terminal' }),
        })}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.unavailable.title),
    ).toBeInTheDocument()
  })

  it('renders the code banner and a retry for any other read failure', async () => {
    const readInvitation = vi.fn(() =>
      Promise.reject({ status: 503, code: 'authn.unavailable' }),
    )
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
      />,
    )
    expect(
      await screen.findByText(zhCN.acceptInvitation.error.title),
    ).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.errors.authn.unavailable),
    ).toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: zhCN.acceptInvitation.retry }),
    )
    expect(readInvitation).toHaveBeenCalledTimes(2)
  })

  it('keeps the retry control focused and busy through a retried read that fails again', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
      />,
    )
    const retry = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.retry,
    })
    await user.click(retry)
    expect(readInvitation).toHaveBeenCalledTimes(2)
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveFocus()
    expect(retry).toHaveAttribute('aria-busy', 'true')
    expect(retry).toHaveAttribute('aria-disabled', 'true')
    await user.click(retry)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(readInvitation).toHaveBeenCalledTimes(2)
    await act(async () => {
      second.reject({ status: 503, code: 'authn.unavailable' })
    })
    expect(
      await screen.findByText(zhCN.errors.authn.unavailable),
    ).toBeInTheDocument()
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveFocus()
  })

  it('moves focus to the screen heading when a retried read succeeds', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
      />,
    )
    const retry = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.retry,
    })
    await user.click(retry)
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveAttribute('aria-busy', 'true')
    await act(async () => {
      second.resolve(INVITATION)
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.retry }),
    ).not.toBeInTheDocument()
  })

  it('keeps the retry control busy and unavailable while the retried read never resolves', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
      />,
    )
    const retry = await screen.findByRole('button', {
      name: zhCN.acceptInvitation.retry,
    })
    await user.click(retry)
    expect(readInvitation).toHaveBeenCalledTimes(2)
    expect(retry).toBeInTheDocument()
    expect(retry).toHaveFocus()
    expect(retry).toHaveAttribute('aria-busy', 'true')
    expect(retry).toHaveAttribute('aria-disabled', 'true')
    await user.click(retry)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(readInvitation).toHaveBeenCalledTimes(2)
  })

  it('moves focus to the terminal heading when a retried read lands in the accepted state', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
        signedIn={true}
        isMemberOf={() => false}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.retry }),
    )
    await act(async () => {
      second.resolve({ ...INVITATION, status: 'accepted' })
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.used.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
    expect(
      screen.queryByRole('button', { name: zhCN.acceptInvitation.retry }),
    ).not.toBeInTheDocument()
  })

  it('moves focus to the title when a retried read lands in the membership-waiting state', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
        signedIn={true}
        isMemberOf={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.retry }),
    )
    await act(async () => {
      second.resolve({ ...INVITATION, status: 'accepted' })
    })
    expect(
      await screen.findByText(zhCN.acceptInvitation.loading),
    ).toBeInTheDocument()
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(document.activeElement).toBe(heading)
    expect(heading).toHaveAttribute('tabindex', '-1')
  })

  it('lands on the not-found heading when a retried read answers 404', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.retry }),
    )
    await act(async () => {
      second.reject({ status: 404, code: 'client.http.404' })
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.missing.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
  })

  it('lands on the unavailable heading when a retried read answers 409', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.retry }),
    )
    await act(async () => {
      second.reject({ status: 409, code: 'authn.invitation_terminal' })
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.unavailable.title,
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
  })

  it('leaves focus where the viewer moved it through a retried read', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <>
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({ readInvitation })}
        />
        <button type="button">Elsewhere</button>
      </>,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.retry }),
    )
    const elsewhere = screen.getByRole('button', { name: 'Elsewhere' })
    await user.click(elsewhere)
    expect(elsewhere).toHaveFocus()
    await act(async () => {
      second.resolve(INVITATION)
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.title,
    })
    expect(elsewhere).toHaveFocus()
    expect(heading).not.toHaveFocus()
  })

  it('lands on the member heading when a retried read finds the session already a member', async () => {
    const second = deferred<typeof INVITATION>()
    let reads = 0
    const readInvitation = vi.fn(() => {
      reads += 1
      return reads === 1
        ? Promise.reject({ status: 503, code: 'authn.unavailable' })
        : second.promise
    })
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ readInvitation })}
        signedIn={true}
        isMemberOf={() => true}
      />,
    )
    await user.click(
      await screen.findByRole('button', { name: zhCN.acceptInvitation.retry }),
    )
    await act(async () => {
      second.resolve({ ...INVITATION, status: 'accepted' })
    })
    const heading = await screen.findByRole('heading', {
      name: zhCN.acceptInvitation.member.title.replace('{{tenant}}', 'Acme'),
    })
    await waitFor(() => expect(heading).toHaveFocus())
    expect(heading).toHaveAttribute('tabindex', '-1')
  })

  it('renders in the en-US bundle on an English-starting instance', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations()}
        {...anonymousActions}
      />,
      { language: 'en-US' },
    )
    expect(
      await screen.findByText(enUS.acceptInvitation.invited),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: enUS.acceptInvitation.signIn }),
    ).toBeInTheDocument()
  })

  it('has no axe violations on the anonymous landing', async () => {
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations()}
        {...anonymousActions}
      />,
    )
    await screen.findByRole('button', {
      name: zhCN.acceptInvitation.signIn,
    })
    await expectNoAxeViolations()
  })

  it('has no axe violations in the proof step', async () => {
    const acceptInvitation = vi.fn(() => Promise.reject(UNPROVED))
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        onProveEmail={() => undefined}
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    await screen.findByText(zhCN.acceptInvitation.unproved.title)
    await expectNoAxeViolations()
  })

  it('renders the titles at the host’s heading level, the confirmation one below', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations()}
        signedIn={true}
        headingLevel="h2"
      />,
    )
    expect(
      await screen.findByRole('heading', {
        level: 2,
        name: zhCN.acceptInvitation.title,
      }),
    ).toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: zhCN.acceptInvitation.accept }),
    )
    expect(
      await screen.findByRole('heading', {
        level: 3,
        name: zhCN.acceptInvitation.accepted.title,
      }),
    ).toBeInTheDocument()
  })

  it('renders the proof step one heading level below the screen title', async () => {
    const acceptInvitation = vi.fn(() => Promise.reject(UNPROVED))
    const user = userEvent.setup()
    renderWithProviders(
      <AcceptInvitationScreen
        token="tok-1"
        invitations={operations({ acceptInvitation })}
        signedIn={true}
        headingLevel="h2"
      />,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      }),
    )
    expect(
      await screen.findByRole('heading', {
        level: 3,
        name: zhCN.acceptInvitation.unproved.title,
      }),
    ).toBeInTheDocument()
  })

  it('renders the expiry in the host’s display time zone', async () => {
    renderWithProviders(
      <DisplayTimeZoneProvider timeZone="Asia/Shanghai">
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations()}
          signedIn={true}
        />
      </DisplayTimeZoneProvider>,
    )
    const formatter = (timeZone: string): string =>
      new Intl.DateTimeFormat('zh-CN', {
        dateStyle: 'medium',
        timeStyle: 'short',
        timeZone,
      }).format(new Date(INVITATION.expiresAt))
    const shanghai = formatter('Asia/Shanghai')
    const utc = formatter('UTC')
    expect(shanghai).not.toBe(utc)
    expect(
      await screen.findByText(
        zhCN.acceptInvitation.expires.replace('{{expires}}', shanghai),
      ),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(
        zhCN.acceptInvitation.expires.replace('{{expires}}', utc),
      ),
    ).not.toBeInTheDocument()
  })

  it('omits the expiry line when the host’s display time zone is invalid', async () => {
    renderWithProviders(
      <DisplayTimeZoneProvider timeZone="Asia/Shangai">
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations()}
          signedIn={true}
        />
      </DisplayTimeZoneProvider>,
    )
    expect(
      await screen.findByText('Acme'),
    ).toBeInTheDocument()
    const emptyExpiry = zhCN.acceptInvitation.expires.replace('{{expires}}', '')
    expect(screen.queryByText(emptyExpiry)).not.toBeInTheDocument()
  })

  describe('ways on from a link that can no longer be accepted', () => {
    const TERMINAL_CASES = [
      {
        kind: 'missing',
        title: zhCN.acceptInvitation.missing.title,
        read: () => Promise.reject({ status: 404, code: 'client.http.404' }),
      },
      {
        kind: 'unavailable',
        title: zhCN.acceptInvitation.unavailable.title,
        read: () =>
          Promise.reject({ status: 409, code: 'authn.invitation_terminal' }),
      },
      {
        kind: 'expired',
        title: zhCN.acceptInvitation.expired.title,
        read: () => Promise.resolve({ ...INVITATION, status: 'expired' }),
      },
      {
        kind: 'revoked',
        title: zhCN.acceptInvitation.revoked.title,
        read: () => Promise.resolve({ ...INVITATION, status: 'revoked' }),
      },
      {
        kind: 'used',
        title: zhCN.acceptInvitation.used.title,
        read: () => Promise.resolve({ ...INVITATION, status: 'accepted' }),
      },
      {
        kind: 'tenant disabled',
        title: zhCN.acceptInvitation.tenantDisabled.title,
        read: () =>
          Promise.resolve({ ...INVITATION, status: 'tenant_disabled' }),
      },
      {
        kind: 'tenant deleted',
        title: zhCN.acceptInvitation.tenantDeleted.title,
        read: () =>
          Promise.resolve({ ...INVITATION, status: 'tenant_deleted' }),
      },
    ] as const

    it.each(TERMINAL_CASES)(
      'takes a signed-in viewer home from the $kind link',
      async ({ title, read }) => {
        const onHome = vi.fn()
        const user = userEvent.setup()
        renderWithProviders(
          <AcceptInvitationScreen
            token="tok-1"
            invitations={operations({ readInvitation: read })}
            signedIn={true}
            isMemberOf={() => false}
            onHome={onHome}
            onSignIn={vi.fn()}
          />,
        )
        expect(
          await screen.findByRole('heading', { name: title }),
        ).toBeInTheDocument()
        expect(
          screen.queryByRole('button', { name: zhCN.acceptInvitation.signIn }),
        ).not.toBeInTheDocument()
        await user.click(
          screen.getByRole('button', { name: zhCN.acceptInvitation.home }),
        )
        expect(onHome).toHaveBeenCalledTimes(1)
      },
    )

    it.each(TERMINAL_CASES)(
      'offers an anonymous viewer the sign-in on the $kind link',
      async ({ title, read }) => {
        const onSignIn = vi.fn()
        const user = userEvent.setup()
        renderWithProviders(
          <AcceptInvitationScreen
            token="tok-1"
            invitations={operations({ readInvitation: read })}
            isMemberOf={() => false}
            onHome={vi.fn()}
            onSignIn={onSignIn}
          />,
        )
        expect(
          await screen.findByRole('heading', { name: title }),
        ).toBeInTheDocument()
        expect(
          screen.queryByRole('button', { name: zhCN.acceptInvitation.home }),
        ).not.toBeInTheDocument()
        await user.click(
          screen.getByRole('button', { name: zhCN.acceptInvitation.signIn }),
        )
        expect(onSignIn).toHaveBeenCalledTimes(1)
      },
    )

    it.each(TERMINAL_CASES)(
      'renders no way on from the $kind link when the host gives none',
      async ({ title, read }) => {
        const view = renderWithProviders(
          <AcceptInvitationScreen
            token="tok-1"
            invitations={operations({ readInvitation: read })}
            signedIn={true}
            isMemberOf={() => false}
            onSignIn={vi.fn()}
          />,
        )
        expect(
          await screen.findByRole('heading', { name: title }),
        ).toBeInTheDocument()
        expect(screen.queryAllByRole('button')).toHaveLength(0)
        view.unmount()

        renderWithProviders(
          <AcceptInvitationScreen
            token="tok-1"
            invitations={operations({ readInvitation: read })}
            isMemberOf={() => false}
            onHome={vi.fn()}
          />,
        )
        expect(
          await screen.findByRole('heading', { name: title }),
        ).toBeInTheDocument()
        expect(screen.queryAllByRole('button')).toHaveLength(0)
      },
    )

    it('names the signed-in account on a used link and offers another one after the way home', async () => {
      const onHome = vi.fn()
      const onSwitchAccount = vi.fn()
      const user = userEvent.setup()
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({
            readInvitation: () =>
              Promise.resolve({ ...INVITATION, status: 'accepted' }),
          })}
          signedIn={true}
          isMemberOf={() => false}
          account={{
            displayName: 'Grace Hopper',
            username: 'grace',
            provedEmails: [],
          }}
          onHome={onHome}
          onSwitchAccount={onSwitchAccount}
        />,
      )
      expect(
        await screen.findByRole('heading', {
          name: zhCN.acceptInvitation.used.title,
        }),
      ).toBeInTheDocument()
      const description = screen.getByText(
        zhCN.acceptInvitation.used.description,
      )
      expect(description).toHaveTextContent('接受时的账户')
      expect(description).not.toHaveTextContent('接受过了')
      const account = screen.getByText(
        zhCN.acceptInvitation.account
          .replace('{{name}}', 'Grace Hopper')
          .replace('{{username}}', 'grace'),
      )
      expect(description.compareDocumentPosition(account)).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      )
      expect(
        screen.getAllByRole('button').map((button) => button.textContent),
      ).toEqual([
        zhCN.acceptInvitation.home,
        zhCN.acceptInvitation.switchAccount,
      ])
      await user.click(
        screen.getByRole('button', {
          name: zhCN.acceptInvitation.switchAccount,
        }),
      )
      expect(onSwitchAccount).toHaveBeenCalledTimes(1)
      expect(onHome).not.toHaveBeenCalled()
    })

    it('names no account and offers no switch on a used link to an anonymous viewer', async () => {
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({
            readInvitation: () =>
              Promise.resolve({ ...INVITATION, status: 'accepted' }),
          })}
          account={{
            displayName: 'Grace Hopper',
            username: 'grace',
            provedEmails: [],
          }}
          onSignIn={vi.fn()}
          onSwitchAccount={vi.fn()}
        />,
      )
      expect(
        await screen.findByRole('heading', {
          name: zhCN.acceptInvitation.used.title,
        }),
      ).toBeInTheDocument()
      expect(screen.queryByText('Grace Hopper', { exact: false })).toBeNull()
      expect(
        screen.getAllByRole('button').map((button) => button.textContent),
      ).toEqual([zhCN.acceptInvitation.signIn])
    })

    it('keeps the screen when a host way-on callback throws', async () => {
      const user = userEvent.setup()
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({
            readInvitation: () =>
              Promise.resolve({ ...INVITATION, status: 'accepted' }),
          })}
          signedIn={true}
          isMemberOf={() => false}
          onHome={() => {
            throw new Error('host failure')
          }}
          onSwitchAccount={() => {
            throw new Error('host failure')
          }}
        />,
      )
      await user.click(
        await screen.findByRole('button', { name: zhCN.acceptInvitation.home }),
      )
      await user.click(
        screen.getByRole('button', {
          name: zhCN.acceptInvitation.switchAccount,
        }),
      )
      expect(
        screen.getByRole('heading', { name: zhCN.acceptInvitation.used.title }),
      ).toBeInTheDocument()
    })

    it('has no axe violations on a used link with the account and both ways on', async () => {
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({
            readInvitation: () =>
              Promise.resolve({ ...INVITATION, status: 'accepted' }),
          })}
          signedIn={true}
          isMemberOf={() => false}
          account={{
            displayName: 'Grace Hopper',
            username: 'grace',
            provedEmails: [],
          }}
          onHome={() => undefined}
          onSwitchAccount={() => undefined}
        />,
      )
      await screen.findByRole('heading', {
        name: zhCN.acceptInvitation.used.title,
      })
      await expectNoAxeViolations()
    })
  })

  describe('the signed-in account', () => {
    it.each([
      {
        form: 'display name and username',
        account: { displayName: 'Grace Hopper', username: 'grace' },
        text: zhCN.acceptInvitation.account
          .replace('{{name}}', 'Grace Hopper')
          .replace('{{username}}', 'grace'),
      },
      {
        form: 'username alone',
        account: { displayName: '', username: 'grace' },
        text: zhCN.acceptInvitation.accountName.replace('{{name}}', 'grace'),
      },
      {
        form: 'display name alone',
        account: { displayName: 'Grace Hopper', username: '' },
        text: zhCN.acceptInvitation.accountName.replace(
          '{{name}}',
          'Grace Hopper',
        ),
      },
      {
        form: 'display name equal to the username',
        account: { displayName: 'grace', username: 'grace' },
        text: zhCN.acceptInvitation.accountName.replace('{{name}}', 'grace'),
      },
    ])(
      'names the account above the accept action by its $form',
      async ({ account, text }) => {
        renderWithProviders(
          <AcceptInvitationScreen
            token="tok-1"
            invitations={operations({
              readEligibility: () =>
                Promise.resolve({ state: 'pending', emailProved: true }),
            })}
            signedIn={true}
            account={{ ...account, provedEmails: [] }}
          />,
        )
        const accept = await screen.findByRole('button', {
          name: zhCN.acceptInvitation.accept,
        })
        const line = screen.getByText(text)
        expect(line.compareDocumentPosition(accept)).toBe(
          Node.DOCUMENT_POSITION_FOLLOWING,
        )
        expect(
          screen.queryByRole('button', {
            name: zhCN.acceptInvitation.switchAccount,
          }),
        ).not.toBeInTheDocument()
      },
    )

    it('writes no account text when the account has neither name', async () => {
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({
            readEligibility: () =>
              Promise.resolve({ state: 'pending', emailProved: true }),
          })}
          signedIn={true}
          account={{ displayName: '', username: '', provedEmails: [] }}
        />,
      )
      expect(
        await screen.findByRole('button', {
          name: zhCN.acceptInvitation.accept,
        }),
      ).toBeInTheDocument()
      expect(
        screen.queryByText(
          zhCN.acceptInvitation.accountName.replace('{{name}}', ''),
          { exact: false },
        ),
      ).not.toBeInTheDocument()
    })

    it('ends the line with the switch action and reports it', async () => {
      const onSwitchAccount = vi.fn()
      const user = userEvent.setup()
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({
            readEligibility: () =>
              Promise.resolve({ state: 'pending', emailProved: true }),
          })}
          signedIn={true}
          account={{ displayName: '', username: 'grace', provedEmails: [] }}
          onSwitchAccount={onSwitchAccount}
        />,
      )
      const accept = await screen.findByRole('button', {
        name: zhCN.acceptInvitation.accept,
      })
      const line = screen.getByText(
        zhCN.acceptInvitation.accountName.replace('{{name}}', 'grace'),
      )
      const switchAccount = screen.getByRole('button', {
        name: zhCN.acceptInvitation.switchAccount,
      })
      expect(line.compareDocumentPosition(switchAccount)).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      )
      expect(switchAccount.compareDocumentPosition(accept)).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      )
      await user.click(switchAccount)
      expect(onSwitchAccount).toHaveBeenCalledTimes(1)
    })

    it('names no account to an anonymous viewer', async () => {
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations()}
          account={{
            displayName: 'Grace Hopper',
            username: 'grace',
            provedEmails: [],
          }}
          onSwitchAccount={vi.fn()}
          {...anonymousActions}
        />,
      )
      expect(
        await screen.findByRole('button', {
          name: zhCN.acceptInvitation.signIn,
        }),
      ).toBeInTheDocument()
      expect(screen.queryByText('Grace Hopper', { exact: false })).toBeNull()
      expect(
        screen.queryByRole('button', {
          name: zhCN.acceptInvitation.switchAccount,
        }),
      ).not.toBeInTheDocument()
    })

    it('names the account above the proof step title', async () => {
      renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({
            readEligibility: () =>
              Promise.resolve({ state: 'pending', emailProved: false }),
          })}
          signedIn={true}
          account={{ displayName: '', username: 'grace', provedEmails: [] }}
          onSwitchAccount={vi.fn()}
        />,
      )
      const proofTitle = await screen.findByText(
        zhCN.acceptInvitation.unproved.title,
      )
      const line = screen.getByText(
        zhCN.acceptInvitation.accountName.replace('{{name}}', 'grace'),
      )
      expect(line.compareDocumentPosition(proofTitle)).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      )
    })
  })

  describe('the proof step', () => {
    const otherAddressPrefix =
      zhCN.acceptInvitation.unproved.otherAddress.split('{{email}}')[0] ?? ''

    function renderProofStep(masked: string, provedEmails: readonly string[]) {
      return renderWithProviders(
        <AcceptInvitationScreen
          token="tok-1"
          invitations={operations({
            readInvitation: () =>
              Promise.resolve({ ...INVITATION, email: masked }),
            readEligibility: () =>
              Promise.resolve({ state: 'pending', emailProved: false }),
          })}
          signedIn={true}
          account={{ displayName: '', username: 'grace', provedEmails }}
          onProveEmail={() => undefined}
        />,
      )
    }

    it.each([
      {
        case: 'the first character and the domain match',
        masked: 'g***@demo.test',
        proved: ['g3colleague@demo.test'],
        named: 'g3colleague@demo.test',
      },
      {
        case: 'they match in another letter case',
        masked: 'g***@Demo.Test',
        proved: ['G3colleague@demo.TEST'],
        named: 'G3colleague@demo.TEST',
      },
      {
        case: 'the mask keeps no first character and the domain matches',
        masked: '***@demo.test',
        proved: ['h3colleague@demo.test'],
        named: 'h3colleague@demo.test',
      },
      {
        case: 'several addresses match',
        masked: 'g***@demo.test',
        proved: ['g1@other.test', 'g1@demo.test', 'g2@demo.test'],
        named: 'g1@demo.test',
      },
    ])(
      'says the invitation went to another address when $case',
      async ({ masked, proved, named }) => {
        renderProofStep(masked, proved)
        expect(
          await screen.findByText(
            zhCN.acceptInvitation.unproved.otherAddress.replace(
              '{{email}}',
              named,
            ),
          ),
        ).toBeInTheDocument()
      },
    )

    it.each([
      {
        case: 'the domain differs',
        masked: 'g***@demo.test',
        proved: ['g3colleague@other.test'],
      },
      {
        case: 'the first character differs',
        masked: 'g***@demo.test',
        proved: ['h3colleague@demo.test'],
      },
      {
        case: 'the address is not masked',
        masked: 'g3colleague@demo.test',
        proved: ['g3colleague@demo.test'],
      },
      {
        case: 'the mask has no domain',
        masked: 'g***',
        proved: ['g3colleague@demo.test'],
      },
    ])(
      'says nothing about another address when $case',
      async ({ masked, proved }) => {
        renderProofStep(masked, proved)
        expect(
          await screen.findByText(zhCN.acceptInvitation.unproved.title),
        ).toBeInTheDocument()
        expect(
          screen.queryByText(otherAddressPrefix, { exact: false }),
        ).not.toBeInTheDocument()
      },
    )

    it('leads with the prove-email action and follows it with the lighter accept-again action', async () => {
      renderProofStep('g***@demo.test', [])
      const prove = await screen.findByRole('button', {
        name: zhCN.acceptInvitation.unproved.proveEmail,
      })
      const retry = screen.getByRole('button', {
        name: zhCN.acceptInvitation.unproved.retry,
      })
      expect(prove.compareDocumentPosition(retry)).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      )
      expect(prove).toHaveClass('MuiButton-contained')
      expect(retry).not.toHaveClass('MuiButton-contained')
    })
  })
})
