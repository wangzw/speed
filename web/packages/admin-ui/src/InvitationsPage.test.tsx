import { afterEach, describe, expect, it, vi } from 'vitest'
import { buttonClasses } from '@mui/material/Button'
import { restoreRealTimers } from '@speed/test-utils/timers'
import { waitForCondition } from '@speed/test-utils/wait'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { formatInstant } from '@speed/i18n'
import { attachSession } from '@speed/auth-core'
import { InvitationsPage } from './InvitationsPage.js'
import { adminOperations } from './operations.js'
import type {
  AdminAccount,
  AdminInvitationPage,
  AdminIssueInvitationInput,
  AdminMember,
  AdminMemberPage,
  AdminOperations,
  AdminSetMemberSSOExemptInput,
  AdminWriteMemberInput,
} from './operations.js'
import type { AdminTenantRole } from './organization-operations.js'
import type { AuthnInviteInvitation } from '@speed/api-sdk'
import { bindAdminRequest } from '../test-utils/request-rig.js'
import { renderWithProviders, createAdminUiI18n } from '../test-utils/render.js'
import { enableThemeExitDuration } from '../test-utils/motion.js'
import { TEST_TIME_ZONE } from '@speed/test-utils/render'
import { ADMIN_UI_NAMESPACE } from './resources.js'
import { chooseAccount } from '../test-utils/account-selector.js'
import { cellOf } from '../test-utils/table.js'
import { mockMatchMedia } from '@speed/test-utils/matchMedia'
import {
  accountFixture,
  createAdminOperations,
  issuedInvitationFixture,
  makeAdminBackend,
  tenantFixture,
  type AdminBackend,
} from '../test-utils/operations.js'
import { AdminInvitationLinkProvider } from './internal/invitation-link.js'
import { expectNoAxeViolations } from '../test-utils/axe.js'
import {
  confirmMemberRemoval,
  openMemberPanel,
  removeMemberThroughPanel,
} from '../test-utils/member-panel.js'
import {
  AUTHENTICATED_SNAPSHOT,
  createStepUpSession,
} from '../test-utils/session.js'
import zhCN from './locales/zh-CN.json' with { type: 'json' }
import enUS from './locales/en-US.json' with { type: 'json' }

const TENANT = tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })

const SOURCE_LABELS = {
  admin: 'member-source-admin',
  initial: 'member-source-initial',
  invite: 'member-source-invite',
  jit: 'member-source-jit:{{provider}}',
} as const

function fill(
  template: string,
  values: Readonly<Record<string, string>>,
): string {
  return Object.entries(values).reduce(
    (text, [name, value]) => text.replace(`{{${name}}}`, value),
    template,
  )
}

function byName(name: string): string {
  return fill(zhCN.common.accountReference.name, { name })
}

function byIdentifier(identifier: string): string {
  return fill(zhCN.common.accountReference.identifier, { identifier })
}

function byNameAndIdentifier(name: string, identifier: string): string {
  return fill(zhCN.common.accountReference.nameWithIdentifier, {
    name,
    identifier,
  })
}

function invitation(
  overrides: Partial<AuthnInviteInvitation> = {},
): AuthnInviteInvitation {
  return {
    id: 'inv-1',
    tenant: 'acme',
    email: 'ada@example.com',
    status: 'pending',
    state: 'pending',
    invited_by: 'staff-1',
    invited_by_name: 'Demo Operator',
    invited_by_username: 'operator',
    expires_at: '2099-01-01T00:00:00Z',
    accepted_at: null,
    revoked_at: null,
    last_sent_at: '2026-10-15T12:00:00Z',
    send_count: 1,
    created_at: '2026-10-15T12:00:00Z',
    ...overrides,
  }
}

function member(overrides: Partial<AdminMember> = {}): AdminMember {
  return {
    account: 'acc-1',
    tenant: 'acme',
    active: true,
    display_name: '',
    username: 'ada',
    sso_exempt: false,
    source: 'direct',
    roles: [],
    joined_at: '2026-10-15T12:00:00Z',
    ...overrides,
  }
}

function tenantRole(tenant: string, role: string): AdminTenantRole {
  return {
    builtin: false,
    can_manage: true,
    created_at: '2026-10-15T12:00:00Z',
    description: role,
    member_count: null,
    permission_count: 0,
    role,
    tenant,
  }
}

function account(overrides: Partial<AdminAccount> = {}): AdminAccount {
  return {
    id: 'acc-2',
    kind: 'user',
    status: 'active',
    tenant: '',
    display_name: 'Ada',
    mfa_required: false,
    protected: false,
    password_set: true,
    identifiers: [
      { id: 'id-ada', kind: 'username', value: 'ada', proven: false, sign_in: true, contact: false, default_contact: false },
    ],
    created_at: '2026-10-15T12:00:00Z',
    ...overrides,
  }
}

async function pickTenant(user: ReturnType<typeof userEvent.setup>): Promise<void> {
  await user.click(screen.getByLabelText(zhCN.common.tenant))
  await user.click(await screen.findByRole('option', { name: 'Acme' }))
}

async function chooseInvitationAction(
  user: ReturnType<typeof userEvent.setup>,
  email: string,
  action: string,
): Promise<HTMLElement> {
  const inviteSection = section(zhCN.invitations.section.title)
  const trigger = within(inviteSection).getByRole('button', {
    name: fill(zhCN.invitations.actionsAria, { email }),
  })
  await user.click(trigger)
  await user.click(await screen.findByRole('menuitem', { name: action }))
  return trigger
}

function section(name: string): HTMLElement {
  const element = screen.getByRole('heading', { name }).closest('section')
  if (element === null) {
    throw new Error(`no section headed ${name}`)
  }
  return element as HTMLElement
}

/** jsdom implements no layout; a scroll observer installs this stub. */
function stubScrollIntoView(): ReturnType<typeof vi.fn> {
  const spy = vi.fn()
  Object.defineProperty(Element.prototype, 'scrollIntoView', {
    configurable: true,
    writable: true,
    value: spy,
  })
  return spy
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((settle) => {
    resolve = settle
  })
  return { promise, resolve }
}

function withTenant(
  overrides: Partial<AdminBackend> = {},
): ReturnType<typeof createAdminOperations> {
  return createAdminOperations(
    makeAdminBackend({
      listTenants: () => Promise.resolve([TENANT]),
      listAccounts: () =>
        Promise.resolve({ accounts: [account()], next_cursor: '' }),
      ...overrides,
    }),
  )
}

async function expectRefreshInert(
  listInvitations: ReturnType<typeof vi.fn>,
  listMembers: ReturnType<typeof vi.fn>,
  invitationReads: number,
  memberReads: number,
): Promise<void> {
  const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
  await waitForCondition(() => {
    expect(refresh).toHaveAttribute('aria-disabled', 'true')
  })
  expect(refresh).not.toHaveAttribute('aria-describedby')
  fireEvent.click(refresh)
  await act(async () => {
    await Promise.resolve()
  })
  expect(listInvitations).toHaveBeenCalledTimes(invitationReads)
  expect(listMembers).toHaveBeenCalledTimes(memberReads)
}

describe('InvitationsPage', () => {
  afterEach(() => {
    Reflect.deleteProperty(navigator, 'clipboard')
    delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
  })

  it('prompts for a tenant before listing', () => {
    const operations = withTenant()
    renderWithProviders(<InvitationsPage />, { operations })
    expect(screen.getByText(zhCN.invitations.needTenant.title)).toBeInTheDocument()
    expect(screen.getByLabelText(zhCN.common.tenant)).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    ).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: zhCN.members.title })).toBeNull()
    expect(
      screen.queryByRole('heading', { name: zhCN.invitations.section.title }),
    ).toBeNull()
    expect(screen.queryByText(zhCN.members.add.title)).toBeNull()
  })

  it('sets the tenant prompt inside an outlined card that the refresh still points at', () => {
    const operations = withTenant()
    renderWithProviders(<InvitationsPage />, { operations })

    const title = screen.getByText(zhCN.invitations.needTenant.title)
    expect(
      title.closest('.MuiCard-root.MuiPaper-outlined'),
      'outlined card around the tenant prompt',
    ).not.toBeNull()
    const describedBy = screen
      .getByRole('button', { name: zhCN.common.refresh })
      .getAttribute('aria-describedby')
    expect(document.getElementById(describedBy as string)).toHaveTextContent(
      zhCN.invitations.needTenant.description,
    )
  })

  it('does not read an empty tenant scope on refresh', async () => {
    const listInvitations = vi.fn(() =>
      Promise.resolve({ invitations: [], next_cursor: '' }),
    )
    const listMembers = vi.fn(() => Promise.resolve([]))
    const operations = withTenant({ listInvitations, listMembers })
    renderWithProviders(<InvitationsPage />, { operations })

    const refresh = screen.getByRole('button', { name: zhCN.common.refresh })
    expect(refresh).toHaveAttribute('aria-disabled', 'true')
    const describedBy = refresh.getAttribute('aria-describedby')
    expect(describedBy).not.toBeNull()
    expect(document.getElementById(describedBy as string)).toHaveTextContent(
      zhCN.invitations.needTenant.description,
    )
    fireEvent.click(refresh)
    await act(async () => {
      await Promise.resolve()
    })
    expect(listInvitations).not.toHaveBeenCalled()
    expect(listMembers).not.toHaveBeenCalled()
  })

  it('disables the refresh while the invitation scope is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const listInvitations = vi.fn(() =>
      Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
    )
    const listMembers = vi.fn(() => Promise.resolve([member()]))
    const operations = withTenant({
      listInvitations,
      listMembers,
      issueInvitation: () =>
        pending.promise.then(() => issuedInvitationFixture()),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    const invitationReads = listInvitations.mock.calls.length
    const memberReads = listMembers.mock.calls.length

    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    await expectRefreshInert(
      listInvitations,
      listMembers,
      invitationReads,
      memberReads,
    )

    await act(async () => {
      pending.resolve()
    })
  })

  it('disables the refresh while the member scope is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const listInvitations = vi.fn(() =>
      Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
    )
    const listMembers = vi.fn(() =>
      Promise.resolve([
        member({ display_name: 'Member One', sso_exempt: false }),
      ]),
    )
    const operations = withTenant({
      listInvitations,
      listMembers,
      writeMember: () => pending.promise,
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findAllByText('Member One')
    const invitationReads = listInvitations.mock.calls.length
    const memberReads = listMembers.mock.calls.length

    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(
      screen.getByRole('button', { name: zhCN.members.add.submit }),
    )
    await expectRefreshInert(
      listInvitations,
      listMembers,
      invitationReads,
      memberReads,
    )

    await act(async () => {
      pending.resolve()
    })
  })

  it('opens on the tenant named by the query string', async () => {
    window.history.replaceState({}, '', '/admin/invitations?tenant=acme')
    try {
      const listInvitations = vi.fn(() =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      )
      const listMembers = vi.fn(() => Promise.resolve([member()]))
      const operations = withTenant({ listInvitations, listMembers })
      renderWithProviders(<InvitationsPage />, { operations })
      expect(await screen.findByText('ada@example.com')).toBeInTheDocument()
      expect(screen.queryByText(zhCN.invitations.needTenant.title)).toBeNull()
      expect(screen.getByLabelText(zhCN.common.tenant)).toHaveTextContent('Acme')
      expect(listInvitations).toHaveBeenCalledWith(
        'acme',
        expect.objectContaining({ limit: 50, status: 'pending' }),
      )
      expect(listMembers).toHaveBeenCalledWith('acme', { limit: 100 })
    } finally {
      window.history.replaceState({}, '', '/')
    }
  })

  it('seeds from the query string when only onTenantChange is given', async () => {
    window.history.replaceState({}, '', '/admin/invitations?tenant=acme')
    try {
      const onTenantChange = vi.fn()
      const listInvitations = vi.fn(() =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      )
      const listMembers = vi.fn(() => Promise.resolve([member()]))
      const operations = withTenant({ listInvitations, listMembers })
      renderWithProviders(
        <InvitationsPage onTenantChange={onTenantChange} />,
        { operations },
      )
      expect(await screen.findByText('ada@example.com')).toBeInTheDocument()
      expect(screen.getByLabelText(zhCN.common.tenant)).toHaveTextContent('Acme')
      expect(listInvitations).toHaveBeenCalledWith(
        'acme',
        expect.objectContaining({ limit: 50, status: 'pending' }),
      )
      expect(onTenantChange).not.toHaveBeenCalled()
    } finally {
      window.history.replaceState({}, '', '/')
    }
  })

  it('treats a query-string tenant the roster lists as deleted as no selection', async () => {
    window.history.replaceState({}, '', '/admin/invitations?tenant=gone')
    try {
      const user = userEvent.setup()
      const operations = withTenant({
        listTenants: () =>
          Promise.resolve([
            tenantFixture({ name: 'gone', display_name: 'Gone', status: 'deleted' }),
            TENANT,
          ]),
      })
      renderWithProviders(<InvitationsPage />, { operations })
      expect(
        await screen.findByText(zhCN.invitations.needTenant.title),
      ).toBeInTheDocument()
      const selector = screen.getByLabelText(zhCN.common.tenant)
      expect(selector).not.toHaveTextContent(/gone/i)
      await user.click(selector)
      expect(
        await screen.findByRole('option', { name: zhCN.common.tenantNone }),
      ).toHaveAttribute('aria-selected', 'true')
      expect(screen.queryByRole('option', { name: /gone/i })).toBeNull()
    } finally {
      window.history.replaceState({}, '', '/')
    }
  })

  it('keeps a defaultTenant the roster lists as deleted', async () => {
    const operations = withTenant({
      listTenants: () =>
        Promise.resolve([
          tenantFixture({ name: 'gone', display_name: 'Gone', status: 'deleted' }),
        ]),
    })
    renderWithProviders(<InvitationsPage defaultTenant="gone" />, { operations })
    await waitForCondition(() => {
      expect(screen.queryByText(zhCN.common.tenantLoading)).toBeNull()
    })
    expect(screen.queryByText(zhCN.invitations.needTenant.title)).toBeNull()
    const selector = screen.getByLabelText(zhCN.common.tenant)
    expect(selector).toHaveTextContent('gone')
    expect(selector).not.toHaveTextContent('Gone')
  })

  it('lists the tenant invitations and members', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Member One' })]),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    expect(await screen.findByText('ada@example.com')).toBeInTheDocument()
    const inviteTable = within(
      section(zhCN.invitations.section.title),
    ).getByRole('table')
    expect(
      within(inviteTable).getByText(zhCN.invitations.status.pending),
    ).toBeInTheDocument()
    const inviter = screen.getByText('Demo Operator')
    expect(inviter).toBeInTheDocument()
    expect(inviter).toHaveAttribute('title', 'Demo Operator (operator)')
    expect(screen.getByText('Member One')).toBeInTheDocument()
  })

  it('pins the invitation actions column when the table overflows', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      listMembers: () => Promise.resolve([]),
    })
    const scrollWidth = vi
      .spyOn(Element.prototype, 'scrollWidth', 'get')
      .mockReturnValue(600)
    const clientWidth = vi
      .spyOn(Element.prototype, 'clientWidth', 'get')
      .mockReturnValue(300)
    try {
      renderWithProviders(<InvitationsPage />, { operations })
      await pickTenant(user)
      const inviteTable = within(
        section(zhCN.invitations.section.title),
      ).getByRole('table')
      const headers = inviteTable.querySelectorAll('thead th')
      expect(headers[headers.length - 1]).toHaveStyle({
        position: 'sticky',
        right: '0px',
      })
    } finally {
      scrollWidth.mockRestore()
      clientWidth.mockRestore()
    }
  })

  it('clears the chosen role when the tenant changes', async () => {
    const user = userEvent.setup()
    const globex = tenantFixture({
      name: 'globex',
      display_name: 'Globex',
      status: 'active',
    })
    const issueInvitation = vi.fn((input: AdminIssueInvitationInput) => {
      const issued = issuedInvitationFixture()
      return Promise.resolve({
        ...issued,
        invitation: {
          ...issued.invitation,
          tenant: input.tenant,
          email: input.email,
        },
      })
    })
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve([TENANT, globex]),
        listTenantRoles: (tenant) =>
          Promise.resolve([
            tenantRole(tenant, tenant === 'acme' ? 'admin' : 'viewer'),
          ]),
        listInvitations: () =>
          Promise.resolve({ invitations: [], next_cursor: '' }),
        listMembers: () => Promise.resolve([]),
        issueInvitation,
      }),
    )
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    await user.click(
      await screen.findByLabelText(zhCN.invitations.issue.roleLabel),
    )
    await user.click(await screen.findByRole('option', { name: 'admin' }))

    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))

    await waitForCondition(() => {
      expect(
        screen.getByLabelText(zhCN.invitations.issue.roleLabel),
      ).not.toHaveTextContent('admin')
    })
    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )
    await waitForCondition(() => {
      expect(issueInvitation).toHaveBeenCalledTimes(1)
    })
    expect(issueInvitation.mock.calls[0]?.[0]).not.toHaveProperty('role')
  })

  it('drops a role chosen before the tenant stopped reporting role management', async () => {
    const user = userEvent.setup()
    let canManage = true
    const issueInvitation = vi.fn((input: AdminIssueInvitationInput) => {
      const issued = issuedInvitationFixture()
      return Promise.resolve({
        ...issued,
        invitation: {
          ...issued.invitation,
          tenant: input.tenant,
          email: input.email,
        },
      })
    })
    const operations = withTenant({
      listTenantRoles: (tenant) =>
        Promise.resolve([{ ...tenantRole(tenant, 'tenant-inviter'), can_manage: canManage }]),
      listInvitations: () => Promise.resolve({ invitations: [], next_cursor: '' }),
      issueInvitation,
    })
    const { queryClient } = renderWithProviders(<InvitationsPage />, {
      operations,
    })
    await pickTenant(user)
    await user.click(
      await screen.findByLabelText(zhCN.invitations.issue.roleLabel),
    )
    await user.click(
      await screen.findByRole('option', { name: 'tenant-inviter' }),
    )

    canManage = false
    await act(async () => {
      await queryClient.refetchQueries()
    })
    await waitForCondition(() => {
      expect(
        screen.queryByLabelText(zhCN.invitations.issue.roleLabel),
      ).toBeNull()
    })

    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )
    await waitForCondition(() => {
      expect(issueInvitation).toHaveBeenCalledTimes(1)
    })
    expect(issueInvitation.mock.calls[0]?.[0]).not.toHaveProperty('role')
  })

  it('offers no role control while the tenant roles are still being read', async () => {
    const user = userEvent.setup()
    const listTenantRoles = vi.fn(() => new Promise<readonly AdminTenantRole[]>(() => {}))
    const operations = withTenant({
      listTenantRoles,
      listInvitations: () => Promise.resolve({ invitations: [], next_cursor: '' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await waitForCondition(() => expect(listTenantRoles).toHaveBeenCalledWith('acme'))
    expect(
      screen.queryByLabelText(zhCN.invitations.issue.roleLabel),
    ).toBeNull()
  })

  it('offers no role control when the tenant roles cannot be read', async () => {
    const user = userEvent.setup()
    const listTenantRoles = vi.fn(() => Promise.reject(new Error('forbidden')))
    const operations = withTenant({
      listTenantRoles,
      listInvitations: () => Promise.resolve({ invitations: [], next_cursor: '' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await waitForCondition(() => expect(listTenantRoles).toHaveBeenCalledWith('acme'))
    await waitForCondition(() => {
      expect(
        screen.queryByLabelText(zhCN.invitations.issue.roleLabel),
      ).toBeNull()
    })
  })

  it('shows only the inviter display name and keeps the full identity on hover', async () => {
    const user = userEvent.setup()
    const getAccount = vi.fn(() => Promise.reject(new Error('forbidden')))
    const named = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            invitation({
              invited_by_name: 'Staff One',
              invited_by_username: 'staff',
            }),
          ],
          next_cursor: '',
        }),
      getAccount,
    })
    const first = renderWithProviders(<InvitationsPage />, {
      operations: named,
    })
    await pickTenant(user)
    const namedCell = (await screen.findByText('Staff One')).closest('td')
    expect(namedCell).not.toBeNull()
    expect(namedCell).not.toHaveTextContent('(staff)')
    expect(screen.getByText('Staff One')).toHaveAttribute(
      'title',
      'Staff One (staff)',
    )
    expect(within(namedCell as HTMLElement).queryAllByRole('button')).toHaveLength(
      0,
    )
    first.unmount()

    const unnamed = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            invitation({
              invited_by_name: undefined,
              invited_by_username: undefined,
            }),
          ],
          next_cursor: '',
        }),
      getAccount,
    })
    renderWithProviders(<InvitationsPage />, { operations: unnamed })
    await pickTenant(user)
    const inviteSection = section(zhCN.invitations.section.title)
    const row = (await within(inviteSection).findByText('ada@example.com')).closest(
      'tr',
    )
    expect(row).not.toBeNull()
    const invitedByHeader = within(inviteSection).getByRole('columnheader', {
      name: zhCN.invitations.column.invitedBy,
    })
    const invitedByCell =
      row!.children[(invitedByHeader as HTMLTableCellElement).cellIndex]!
    expect(invitedByCell.textContent?.trim()).toBe(zhCN.common.emptyValue)
    expect(invitedByCell).not.toHaveAttribute('title')
    expect(
      within(inviteSection).queryByText(zhCN.common.accountUnavailable),
    ).toBeNull()
    expect(invitedByCell).not.toHaveTextContent('staff-1')
    expect(getAccount).not.toHaveBeenCalled()
  })

  // Checks that an invitation without a role shows the shared empty-value placeholder.
  it('writes the empty-value placeholder when the invitation names no role', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [invitation({ role: undefined })],
          next_cursor: '',
        }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    const inviteSection = section(zhCN.invitations.section.title)
    const row = (await within(inviteSection).findByText('ada@example.com')).closest(
      'tr',
    )
    expect(row).not.toBeNull()
    const roleHeader = within(inviteSection).getByRole('columnheader', {
      name: zhCN.invitations.column.role,
    })
    const roleCell =
      row!.children[(roleHeader as HTMLTableCellElement).cellIndex]!
    expect(roleCell.textContent?.trim()).toBe(zhCN.common.emptyValue)
    expect(
      within(inviteSection).queryByText(zhCN.invitations.issue.roleNone),
    ).toBeNull()
  })

  it('names the platform member by the member read, never a lookup or the account id', async () => {
    const user = userEvent.setup()
    const getAccount = vi.fn(() => Promise.reject(new Error('forbidden')))
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Ada Lovelace' })]),
      getAccount,
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    const memberSection = section(zhCN.members.title)
    const nameCell = await within(memberSection).findByText('Ada Lovelace')
    const usernameHeader = within(memberSection).getByRole('columnheader', {
      name: zhCN.members.column.username,
    })
    const row = nameCell.closest('tr')
    expect(row).not.toBeNull()
    const usernameCell =
      row!.children[(usernameHeader as HTMLTableCellElement).cellIndex]
    expect(usernameCell).toHaveTextContent('ada')
    expect(usernameCell).not.toHaveTextContent('Ada Lovelace (ada)')
    expect(usernameCell).not.toHaveTextContent('acc-1')
    expect(getAccount).not.toHaveBeenCalled()
  })

  it('shows the neutral copy when the platform member has no username', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Ada Lovelace', username: '' })]),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    const memberSection = section(zhCN.members.title)
    expect(
      await within(memberSection).findByText(zhCN.common.accountUnavailable),
    ).toBeInTheDocument()
    expect(within(memberSection).queryByText('acc-1')).toBeNull()
  })

  it('shows the member read display name and username, never the account id', async () => {
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Ada Lovelace' })]),
      getAccount: () => Promise.reject(new Error('forbidden')),
    })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    expect(
      await within(memberSection).findByText('Ada Lovelace'),
    ).toBeInTheDocument()
    expect(
      within(memberSection).getByRole('columnheader', {
        name: zhCN.members.column.displayName,
      }),
    ).toBeInTheDocument()
    expect(
      await within(memberSection).findByText('ada', { exact: true }),
    ).toBeInTheDocument()
    expect(within(memberSection).queryByText('acc-1')).toBeNull()
  })

  it('tenant mode names the account column by display name and username', async () => {
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([
          member({ account: 'acc-1', display_name: 'Ada Lovelace' }),
        ]),
      getAccount: () => Promise.reject(new Error('forbidden')),
    })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    const nameCells = await within(memberSection).findAllByText('Ada Lovelace')
    const displayNameHeader = within(memberSection).getByRole('columnheader', {
      name: zhCN.members.column.displayName,
    })
    const accountHeader = within(memberSection).getByRole('columnheader', {
      name: zhCN.members.column.username,
    })
    const nameCell = nameCells.find(
      (cell) =>
        cell.closest('td')?.cellIndex ===
        (displayNameHeader as HTMLTableCellElement).cellIndex,
    )
    expect(nameCell).not.toBeUndefined()
    const row = nameCell!.closest('tr')
    expect(row).not.toBeNull()
    const accountCell = row!.children[
      (accountHeader as HTMLTableCellElement).cellIndex
    ]
    expect(accountCell).toHaveTextContent('ada')
    expect(accountCell).not.toHaveTextContent('acc-1')
  })

  it('pages the organization member table through every member', async () => {
    const user = userEvent.setup()
    const firstPage = Array.from({ length: 100 }, (_, index) =>
      member({
        account: `acc-${String(index).padStart(3, '0')}`,
        display_name: `Member ${index}`,
      }),
    )
    const listMembers = vi.fn(
      (
        _tenant: string,
        params?: Parameters<AdminOperations['useMembers']>[1],
      ) =>
        Promise.resolve(
          params?.after === undefined
            ? { members: firstPage, next_cursor: 'cursor-1' }
            : {
                members: [
                  member({ account: 'acc-100', display_name: 'Last Member' }),
                ],
                next_cursor: '',
              },
        ),
    )
    const operations = withTenant({ listMembers })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    expect(
      (await within(memberSection).findAllByText('Member 0')).length,
    ).toBeGreaterThan(0)
    expect(within(memberSection).queryByText('Last Member')).toBeNull()
    await user.click(
      within(memberSection).getByRole('button', {
        name: zhCN.common.pager.next,
      }),
    )
    expect(
      await within(memberSection).findByText('Last Member'),
    ).toBeInTheDocument()
    expect(listMembers).toHaveBeenLastCalledWith('acme', {
      limit: 100,
      after: 'cursor-1',
    })
  })

  it('blocks a second member page change while the kept previous page is loading', async () => {
    const user = userEvent.setup()
    let resolveNext: (page: AdminMemberPage) => void = () => undefined
    const listMembers = vi.fn(
      (
        _tenant: string,
        params?: Parameters<AdminOperations['useMembers']>[1],
      ) =>
        params?.after === 'cursor-1'
          ? new Promise<AdminMemberPage>((resolve) => {
              resolveNext = resolve
            })
          : Promise.resolve({
              members: [member({ account: 'acc-0', display_name: 'Member 0' })],
              next_cursor: 'cursor-1',
            }),
    )
    const operations = withTenant({ listMembers })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    expect(
      await within(memberSection).findByText('Member 0'),
    ).toBeInTheDocument()
    const next = within(memberSection).getByRole('button', {
      name: zhCN.common.pager.next,
    })
    await user.click(next)
    // While the next page loads, `keepPreviousData` still holds the first
    // page's envelope, whose next_cursor names the same page. The activated
    // direction is busy for the read and refuses a second advance.
    await waitForCondition(() => {
      expect(next).toHaveAttribute('aria-busy', 'true')
      expect(next).toHaveAttribute('aria-disabled', 'true')
    })
    expect(listMembers).toHaveBeenCalledTimes(2)
    await user.click(next)
    expect(listMembers).toHaveBeenCalledTimes(2)

    await act(async () => {
      resolveNext({
        members: [member({ account: 'acc-1', display_name: 'Last Member' })],
        next_cursor: '',
      })
    })
    expect(
      await within(memberSection).findByText('Last Member'),
    ).toBeInTheDocument()
    expect(listMembers).toHaveBeenCalledTimes(2)
    expect(
      within(memberSection).getByText(
        zhCN.common.pager.page.replace('{{page}}', '2'),
      ),
    ).toBeInTheDocument()
  })

  it('treats an exact page as the last page without an empty next page', async () => {
    const page = Array.from({ length: 100 }, (_, index) =>
      member({
        account: `acc-${String(index).padStart(3, '0')}`,
        display_name: `Member ${index}`,
      }),
    )
    const listMembers = vi.fn(() =>
      Promise.resolve({ members: page, next_cursor: '' }),
    )
    const operations = withTenant({ listMembers })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    expect(
      await within(memberSection).findByText('Member 0'),
    ).toBeInTheDocument()
    expect(
      within(memberSection).queryByRole('button', {
        name: zhCN.common.pager.next,
      }),
    ).toBeNull()
    expect(
      within(memberSection).queryByText(zhCN.members.empty.title),
    ).toBeNull()
    expect(listMembers).toHaveBeenCalledTimes(1)
  })

  it('returns to the first page with an empty cursor on the previous action', async () => {
    const user = userEvent.setup()
    const firstPage = Array.from({ length: 100 }, (_, index) =>
      member({
        account: `acc-${String(index).padStart(3, '0')}`,
        display_name: `Member ${index}`,
      }),
    )
    const listMembers = vi.fn(
      (
        _tenant: string,
        params?: Parameters<AdminOperations['useMembers']>[1],
      ) =>
        Promise.resolve(
          params?.after === undefined
            ? { members: firstPage, next_cursor: 'cursor-1' }
            : {
                members: [
                  member({ account: 'acc-100', display_name: 'Member 100' }),
                ],
                next_cursor: '',
              },
        ),
    )
    const operations = withTenant({ listMembers })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    await within(memberSection).findByText('Member 0')
    await user.click(
      within(memberSection).getByRole('button', {
        name: zhCN.common.pager.next,
      }),
    )
    expect(
      await within(memberSection).findByText('Member 100'),
    ).toBeInTheDocument()

    await user.click(
      within(memberSection).getByRole('button', {
        name: zhCN.common.pager.previous,
      }),
    )
    expect(
      await within(memberSection).findByText('Member 0'),
    ).toBeInTheDocument()
    await waitForCondition(() =>
      expect(listMembers).toHaveBeenLastCalledWith('acme', { limit: 100 }),
    )
  })

  it('starts a switched tenant with no member cursor', async () => {
    const user = userEvent.setup()
    const globex = tenantFixture({ name: 'globex', display_name: 'Globex', status: 'active' })
    const firstPage = Array.from({ length: 101 }, (_, index) =>
      member({
        account: `acc-${String(index).padStart(3, '0')}`,
        display_name: `Member ${index}`,
      }),
    )
    const listMembers = vi.fn(
      (
        tenant: string,
        params?: Parameters<AdminOperations['useMembers']>[1],
      ) =>
        Promise.resolve(
          tenant === 'globex'
            ? { members: [], next_cursor: '' }
            : params?.after === undefined
              ? { members: firstPage, next_cursor: 'cursor-1' }
              : {
                  members: [
                    member({ account: 'acc-100', display_name: 'Member 100' }),
                  ],
                  next_cursor: '',
                },
        ),
    )
    const operations = withTenant({
      listTenants: () => Promise.resolve([TENANT, globex]),
      listMembers,
    })
    renderWithProviders(<InvitationsPage defaultTenant="acme" />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    await within(memberSection).findByText('Member 0')
    await user.click(
      within(memberSection).getByRole('button', {
        name: zhCN.common.pager.next,
      }),
    )
    expect(
      await within(memberSection).findByText('Member 100'),
    ).toBeInTheDocument()

    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))

    await waitForCondition(() => {
      expect(
        listMembers.mock.calls.some(([tenant]) => tenant === 'globex'),
      ).toBe(true)
    })
    for (const [tenant, params] of listMembers.mock.calls) {
      if (tenant === 'globex') {
        expect(params).toEqual({ limit: 100 })
      }
    }
  })

  it('drops the previous tenant rows while the switched tenant reads', async () => {
    const user = userEvent.setup()
    const globex = tenantFixture({ name: 'globex', display_name: 'Globex', status: 'active' })
    const globexInvitations = deferred<AdminInvitationPage>()
    const globexMembers = deferred<AdminMemberPage>()
    const listInvitations = vi.fn((tenant: string) =>
      tenant === 'globex'
        ? globexInvitations.promise
        : Promise.resolve({
            invitations: [invitation({ email: 'ada@acme.example' })],
            next_cursor: '',
          }),
    )
    const listMembers = vi.fn((tenant: string) =>
      tenant === 'globex'
        ? globexMembers.promise
        : Promise.resolve([
            member({ account: 'acc-acme', display_name: 'Acme Member' }),
          ]),
    )
    const operations = withTenant({
      listTenants: () => Promise.resolve([TENANT, globex]),
      listInvitations,
      listMembers,
    })
    renderWithProviders(<InvitationsPage defaultTenant="acme" />, {
      operations,
    })

    const inviteSection = section(zhCN.invitations.section.title)
    const memberSection = section(zhCN.members.title)
    await within(inviteSection).findByText('ada@acme.example')
    await within(memberSection).findByText('Acme Member')

    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))

    await waitForCondition(() => {
      expect(
        listInvitations.mock.calls.some(([tenant]) => tenant === 'globex'),
      ).toBe(true)
      expect(
        listMembers.mock.calls.some(([tenant]) => tenant === 'globex'),
      ).toBe(true)
    })
    expect(within(inviteSection).queryByText('ada@acme.example')).toBeNull()
    expect(within(memberSection).queryByText('Acme Member')).toBeNull()

    await act(async () => {
      globexInvitations.resolve({ invitations: [], next_cursor: '' })
      globexMembers.resolve({ members: [], next_cursor: '' })
    })
  })

  it('pages the invitation list through every invitation', async () => {
    const user = userEvent.setup()
    const listInvitations = vi.fn(
      (
        _tenant: string,
        params?: Parameters<AdminOperations['useInvitations']>[1],
      ) =>
        Promise.resolve(
          params?.after === 'invitations-cursor-2'
            ? {
                invitations: [
                  invitation({
                    id: 'inv-2',
                    email: 'grace@example.com',
                  }),
                ],
                next_cursor: '',
              }
            : {
                invitations: [invitation()],
                next_cursor: 'invitations-cursor-2',
              },
        ),
    )
    const operations = withTenant({ listInvitations })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    const inviteSection = section(zhCN.invitations.section.title)
    await within(inviteSection).findByText('ada@example.com')
    await user.click(
      within(inviteSection).getByRole('button', {
        name: zhCN.common.pager.next,
      }),
    )
    expect(
      await within(inviteSection).findByText('grace@example.com'),
    ).toBeInTheDocument()
    expect(listInvitations).toHaveBeenLastCalledWith(
      'acme',
      expect.objectContaining({ after: 'invitations-cursor-2' }),
    )
  })

  it('marks the invitation pager busy while its page read is in flight', async () => {
    const user = userEvent.setup()
    const nextRead = deferred<AdminInvitationPage>()
    const listInvitations = vi.fn(
      (
        _tenant: string,
        params?: Parameters<AdminOperations['useInvitations']>[1],
      ) =>
        params?.after === 'invitations-cursor-2'
          ? nextRead.promise
          : Promise.resolve({
              invitations: [invitation()],
              next_cursor: 'invitations-cursor-2',
            }),
    )
    const operations = withTenant({ listInvitations })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    const inviteSection = section(zhCN.invitations.section.title)
    await within(inviteSection).findByText('ada@example.com')
    const next = within(inviteSection).getByRole('button', {
      name: zhCN.common.pager.next,
    })
    const previous = within(inviteSection).getByRole('button', {
      name: zhCN.common.pager.previous,
    })
    await user.click(next)
    await waitForCondition(() => {
      expect(next).toHaveAttribute('aria-busy', 'true')
    })
    expect(previous).toHaveAttribute('aria-disabled', 'true')

    await act(async () => {
      nextRead.resolve({
        invitations: [invitation({ id: 'inv-2', email: 'grace@example.com' })],
        next_cursor: '',
      })
    })
    expect(
      await within(inviteSection).findByText('grace@example.com'),
    ).toBeInTheDocument()
  })

  it('returns the invitation list to the first page with an empty cursor', async () => {
    const user = userEvent.setup()
    const listInvitations = vi.fn(
      (
        _tenant: string,
        params?: Parameters<AdminOperations['useInvitations']>[1],
      ) =>
        Promise.resolve(
          params?.after === 'invitations-cursor-2'
            ? {
                invitations: [
                  invitation({ id: 'inv-2', email: 'grace@example.com' }),
                ],
                next_cursor: '',
              }
            : {
                invitations: [invitation()],
                next_cursor: 'invitations-cursor-2',
              },
        ),
    )
    const operations = withTenant({ listInvitations })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    const inviteSection = section(zhCN.invitations.section.title)
    await within(inviteSection).findByText('ada@example.com')
    await user.click(
      within(inviteSection).getByRole('button', {
        name: zhCN.common.pager.next,
      }),
    )
    expect(
      await within(inviteSection).findByText('grace@example.com'),
    ).toBeInTheDocument()

    await user.click(
      within(inviteSection).getByRole('button', {
        name: zhCN.common.pager.previous,
      }),
    )
    expect(
      await within(inviteSection).findByText('ada@example.com'),
    ).toBeInTheDocument()
    await waitForCondition(() =>
      expect(listInvitations).toHaveBeenLastCalledWith('acme', {
        limit: 50,
        status: 'pending',
      }),
    )
  })

  it('starts a switched tenant with no invitation cursor', async () => {
    const user = userEvent.setup()
    const globex = tenantFixture({ name: 'globex', display_name: 'Globex', status: 'active' })
    const listInvitations = vi.fn(
      (
        tenant: string,
        params?: Parameters<AdminOperations['useInvitations']>[1],
      ) =>
        Promise.resolve(
          tenant === 'globex'
            ? { invitations: [], next_cursor: '' }
            : params?.after === 'invitations-cursor-2'
              ? {
                  invitations: [
                    invitation({ id: 'inv-2', email: 'grace@example.com' }),
                  ],
                  next_cursor: '',
                }
              : {
                  invitations: [invitation()],
                  next_cursor: 'invitations-cursor-2',
                },
        ),
    )
    const operations = withTenant({
      listTenants: () => Promise.resolve([TENANT, globex]),
      listInvitations,
    })
    renderWithProviders(<InvitationsPage defaultTenant="acme" />, {
      operations,
    })

    const inviteSection = section(zhCN.invitations.section.title)
    await within(inviteSection).findByText('ada@example.com')
    await user.click(
      within(inviteSection).getByRole('button', {
        name: zhCN.common.pager.next,
      }),
    )
    expect(
      await within(inviteSection).findByText('grace@example.com'),
    ).toBeInTheDocument()

    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))

    await waitForCondition(() => {
      expect(
        listInvitations.mock.calls.some(([tenant]) => tenant === 'globex'),
      ).toBe(true)
    })
    const firstPage = listInvitations.mock.calls.find(
      ([tenant, params]) => tenant === 'globex' && params?.limit === 50,
    )
    expect(firstPage?.[1]).toEqual({ limit: 50, status: 'pending' })
  })

  it('drops the previous mark when a tenant switch resets the invitation pager', async () => {
    const user = userEvent.setup()
    const globex = tenantFixture({
      name: 'globex',
      display_name: 'Globex',
      status: 'active',
    })
    const acmePageZero = deferred<AdminInvitationPage>()
    const globexPageZero = deferred<AdminInvitationPage>()
    let hangAcmePageZero = false
    let hangGlobexPageZero = false
    const listInvitations = vi.fn(
      (
        tenant: string,
        params?: Parameters<AdminOperations['useInvitations']>[1],
      ) => {
        if (tenant === 'globex') {
          return hangGlobexPageZero
            ? globexPageZero.promise
            : Promise.resolve({
                invitations: [
                  invitation({ id: 'inv-globex', email: 'gina@globex.example' }),
                ],
                next_cursor: 'globex-next',
              })
        }
        return params?.after === 'acme-next'
          ? Promise.resolve({
              invitations: [
                invitation({ id: 'inv-2', email: 'grace@example.com' }),
              ],
              next_cursor: '',
            })
          : hangAcmePageZero
            ? acmePageZero.promise
            : Promise.resolve({
                invitations: [invitation()],
                next_cursor: 'acme-next',
              })
      },
    )
    const operations = withTenant({
      listTenants: () => Promise.resolve([TENANT, globex]),
      listInvitations,
      listMembers: () => Promise.resolve([]),
    })
    renderWithProviders(<InvitationsPage defaultTenant="acme" />, {
      operations,
    })

    const inviteSection = section(zhCN.invitations.section.title)
    const pagerButton = (name: string): HTMLElement =>
      within(inviteSection).getByRole('button', { name })
    await within(inviteSection).findByText('ada@example.com')

    // Read Globex's first page once, so its cached page keeps the pager
    // mounted while a later read of that page hangs.
    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))
    await within(inviteSection).findByText('gina@globex.example')
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.next)).not.toHaveAttribute(
        'aria-disabled',
      ),
    )
    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Acme' }))
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.next)).not.toHaveAttribute(
        'aria-disabled',
      ),
    )

    await user.click(pagerButton(zhCN.common.pager.next))
    await within(inviteSection).findByText('grace@example.com')
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.previous)).not.toHaveAttribute(
        'aria-disabled',
      ),
    )
    hangAcmePageZero = true
    await user.click(pagerButton(zhCN.common.pager.previous))
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.previous)).toHaveAttribute(
        'aria-busy',
        'true',
      ),
    )
    expect(pagerButton(zhCN.common.pager.previous)).toHaveFocus()

    // The tenant switch resets the page to 0 while that read still hangs; the
    // new read belongs to the tenant, not to the previous move.
    hangGlobexPageZero = true
    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.next)).toHaveAttribute(
        'aria-disabled',
        'true',
      ),
    )
    expect(pagerButton(zhCN.common.pager.previous)).not.toHaveAttribute(
      'aria-busy',
      'true',
    )
    expect(pagerButton(zhCN.common.pager.previous)).toHaveAttribute(
      'aria-disabled',
      'true',
    )
    expect(pagerButton(zhCN.common.pager.next)).not.toHaveAttribute(
      'aria-busy',
      'true',
    )

    await act(async () => {
      globexPageZero.resolve({ invitations: [], next_cursor: '' })
      acmePageZero.resolve({ invitations: [], next_cursor: '' })
    })
  })

  it('drops the previous mark when a status filter resets the invitation pager', async () => {
    const user = userEvent.setup()
    const pageZero = deferred<AdminInvitationPage>()
    const acceptedPageZero = deferred<AdminInvitationPage>()
    let hangPageZero = false
    const listInvitations = vi.fn(
      (
        _tenant: string,
        params?: Parameters<AdminOperations['useInvitations']>[1],
      ) => {
        if (params?.status === 'accepted') {
          return acceptedPageZero.promise
        }
        return params?.after === 'acme-next'
          ? Promise.resolve({
              invitations: [
                invitation({ id: 'inv-2', email: 'grace@example.com' }),
              ],
              next_cursor: '',
            })
          : hangPageZero
            ? pageZero.promise
            : Promise.resolve({
                invitations: [invitation()],
                next_cursor: 'acme-next',
              })
      },
    )
    const operations = withTenant({
      listInvitations,
      listMembers: () => Promise.resolve([]),
    })
    renderWithProviders(<InvitationsPage defaultTenant="acme" />, {
      operations,
    })

    const inviteSection = section(zhCN.invitations.section.title)
    const pagerButton = (name: string): HTMLElement =>
      within(inviteSection).getByRole('button', { name })
    await within(inviteSection).findByText('ada@example.com')

    await user.click(pagerButton(zhCN.common.pager.next))
    await within(inviteSection).findByText('grace@example.com')
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.previous)).not.toHaveAttribute(
        'aria-disabled',
      ),
    )
    hangPageZero = true
    await user.click(pagerButton(zhCN.common.pager.previous))
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.previous)).toHaveAttribute(
        'aria-busy',
        'true',
      ),
    )
    expect(pagerButton(zhCN.common.pager.previous)).toHaveFocus()

    // The filter change resets the page to 0 while that read still hangs; the
    // new read belongs to the filter, not to the previous move.
    await user.click(screen.getByLabelText(zhCN.invitations.filter.label))
    await user.click(
      await screen.findByRole('option', {
        name: zhCN.invitations.status.accepted,
      }),
    )
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.next)).toHaveAttribute(
        'aria-disabled',
        'true',
      ),
    )
    expect(pagerButton(zhCN.common.pager.previous)).not.toHaveAttribute(
      'aria-busy',
      'true',
    )
    expect(pagerButton(zhCN.common.pager.previous)).toHaveAttribute(
      'aria-disabled',
      'true',
    )
    expect(pagerButton(zhCN.common.pager.next)).not.toHaveAttribute(
      'aria-busy',
      'true',
    )

    await act(async () => {
      acceptedPageZero.resolve({ invitations: [], next_cursor: '' })
      pageZero.resolve({ invitations: [], next_cursor: '' })
    })
  })

  it('drops the previous mark when a tenant switch resets the member pager', async () => {
    const user = userEvent.setup()
    const globex = tenantFixture({
      name: 'globex',
      display_name: 'Globex',
      status: 'active',
    })
    const acmePageZero = deferred<AdminMemberPage>()
    const globexPageZero = deferred<AdminMemberPage>()
    let hangAcmePageZero = false
    let hangGlobexPageZero = false
    const listMembers = vi.fn(
      (tenant: string, params?: Parameters<AdminOperations['useMembers']>[1]) => {
        if (tenant === 'globex') {
          return hangGlobexPageZero
            ? globexPageZero.promise
            : Promise.resolve({
                members: [
                  member({ account: 'acc-g', display_name: 'Globex Member' }),
                ],
                next_cursor: 'globex-mem-next',
              })
        }
        return params?.after === 'acme-mem-next'
          ? Promise.resolve({
              members: [
                member({ account: 'acc-2', display_name: 'Grace Member' }),
              ],
              next_cursor: '',
            })
          : hangAcmePageZero
            ? acmePageZero.promise
            : Promise.resolve({
                members: [
                  member({ account: 'acc-1', display_name: 'Acme Member' }),
                ],
                next_cursor: 'acme-mem-next',
              })
      },
    )
    const operations = withTenant({
      listTenants: () => Promise.resolve([TENANT, globex]),
      listInvitations: () =>
        Promise.resolve({ invitations: [], next_cursor: '' }),
      listMembers,
    })
    renderWithProviders(<InvitationsPage defaultTenant="acme" />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    const pagerButton = (name: string): HTMLElement =>
      within(memberSection).getByRole('button', { name })
    await within(memberSection).findByText('Acme Member')

    // Read Globex's first page once, so its cached page keeps the pager
    // mounted while a later read of that page hangs.
    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))
    await within(memberSection).findByText('Globex Member')
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.next)).not.toHaveAttribute(
        'aria-disabled',
      ),
    )
    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Acme' }))
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.next)).not.toHaveAttribute(
        'aria-disabled',
      ),
    )

    await user.click(pagerButton(zhCN.common.pager.next))
    await within(memberSection).findByText('Grace Member')
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.previous)).not.toHaveAttribute(
        'aria-disabled',
      ),
    )
    hangAcmePageZero = true
    await user.click(pagerButton(zhCN.common.pager.previous))
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.previous)).toHaveAttribute(
        'aria-busy',
        'true',
      ),
    )
    expect(pagerButton(zhCN.common.pager.previous)).toHaveFocus()

    hangGlobexPageZero = true
    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))
    await waitForCondition(() =>
      expect(pagerButton(zhCN.common.pager.next)).toHaveAttribute(
        'aria-disabled',
        'true',
      ),
    )
    expect(pagerButton(zhCN.common.pager.previous)).not.toHaveAttribute(
      'aria-busy',
      'true',
    )
    expect(pagerButton(zhCN.common.pager.previous)).toHaveAttribute(
      'aria-disabled',
      'true',
    )
    expect(pagerButton(zhCN.common.pager.next)).not.toHaveAttribute(
      'aria-busy',
      'true',
    )

    await act(async () => {
      globexPageZero.resolve({ members: [], next_cursor: '' })
      acmePageZero.resolve({ members: [], next_cursor: '' })
    })
  })

  it('filters the invitation list by status and returns to the first page', async () => {
    const user = userEvent.setup()
    const listInvitations = vi.fn(
      (
        _tenant: string,
        params?: Parameters<AdminOperations['useInvitations']>[1],
      ) => {
        if (params?.status === 'accepted') {
          return Promise.resolve({
            invitations: [
              invitation({
                id: 'inv-accepted',
                email: 'grace@example.com',
                status: 'accepted',
                state: 'accepted',
                accepted_at: '2026-11-01T12:00:00Z',
              }),
            ],
            next_cursor: '',
          })
        }
        return Promise.resolve(
          params?.after === 'cursor-2'
            ? {
                invitations: [
                  invitation({ id: 'inv-2', email: 'second@example.com' }),
                ],
                next_cursor: '',
              }
            : {
                invitations: [invitation()],
                next_cursor: 'cursor-2',
              },
        )
      },
    )
    const operations = withTenant({ listInvitations })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    await screen.findByText('ada@example.com')
    expect(listInvitations).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({ limit: 50, status: 'pending' }),
    )

    await user.click(
      within(section(zhCN.invitations.section.title)).getByRole('button', {
        name: zhCN.common.pager.next,
      }),
    )
    await screen.findByText('second@example.com')

    await user.click(screen.getByLabelText(zhCN.invitations.filter.label))
    await user.click(
      await screen.findByRole('option', {
        name: zhCN.invitations.status.accepted,
      }),
    )
    expect(
      await screen.findByText('grace@example.com'),
    ).toBeInTheDocument()
    const filtered = listInvitations.mock.lastCall?.[1]
    expect(filtered).toMatchObject({ status: 'accepted' })
    expect(filtered).not.toHaveProperty('after')
  })

  it('leaves the name cell empty and names the username when the member has no display name', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([member({ display_name: '', username: 'ada' })]),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    const memberSection = section(zhCN.members.title)
    const nameHeader = within(memberSection).getByRole('columnheader', {
      name: zhCN.members.column.displayName,
    })
    const usernameHeader = within(memberSection).getByRole('columnheader', {
      name: zhCN.members.column.username,
    })
    const row = memberSection.querySelector('tbody tr')
    expect(row).not.toBeNull()
    const nameCell = row!.children[
      (nameHeader as HTMLTableCellElement).cellIndex
    ]
    expect(nameCell!.textContent).toBe('')
    const usernameCell =
      row!.children[(usernameHeader as HTMLTableCellElement).cellIndex]
    expect(usernameCell).toHaveTextContent('ada')
    expect(usernameCell).not.toHaveTextContent('acc-1')
  })

  it('tenant mode drops the platform account picker and renders the invitation inviter names', async () => {
    const getAccount = vi.fn(() => Promise.reject(new Error('forbidden')))
    const listAccounts = vi.fn(() =>
      Promise.resolve({ accounts: [account()], next_cursor: '' }),
    )
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            invitation({
              invited_by_name: 'Ada Lovelace',
              invited_by_username: 'ada',
            }),
          ],
          next_cursor: '',
        }),
      listMembers: () =>
        Promise.resolve([
          member({ account: 'acc-1', display_name: 'Ada Lovelace' }),
        ]),
      getAccount,
      listAccounts,
    })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })

    const memberSection = section(zhCN.members.title)
    expect(
      (await within(memberSection).findAllByText('Ada Lovelace')).length,
    ).toBeGreaterThan(0)
    const invitationSection = section(zhCN.invitations.section.title)
    const inviter = await within(invitationSection).findByText('Ada Lovelace')
    expect(inviter).toHaveAttribute('title', 'Ada Lovelace (ada)')
    expect(screen.queryByLabelText(zhCN.members.add.accountLabel)).toBeNull()
    expect(screen.queryByText(zhCN.members.add.title)).toBeNull()
    expect(getAccount).not.toHaveBeenCalled()
    expect(listAccounts).not.toHaveBeenCalled()
  })

  // Checks that tenant mode renders the empty-value placeholder for an invitation with no resolved inviter.
  it('tenant mode writes the empty-value placeholder when the invitation names no inviter', async () => {
    const getAccount = vi.fn(() => Promise.reject(new Error('forbidden')))
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            invitation({
              invited_by: 'ghost-1',
              invited_by_name: undefined,
              invited_by_username: undefined,
            }),
          ],
          next_cursor: '',
        }),
      listMembers: () =>
        Promise.resolve([member({ account: 'acc-1', display_name: 'Ada' })]),
      getAccount,
    })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })

    const invitationSection = section(zhCN.invitations.section.title)
    const row = (await within(invitationSection).findByText('ada@example.com')).closest(
      'tr',
    )
    expect(row).not.toBeNull()
    const invitedByHeader = within(invitationSection).getByRole(
      'columnheader',
      { name: zhCN.invitations.column.invitedBy },
    )
    const invitedByCell =
      row!.children[(invitedByHeader as HTMLTableCellElement).cellIndex]!
    expect(invitedByCell.textContent?.trim()).toBe(zhCN.common.emptyValue)
    expect(
      within(invitationSection).queryByText(zhCN.common.accountUnavailable),
    ).toBeNull()
    expect(within(invitationSection).queryByText('ghost-1')).toBeNull()
    expect(getAccount).not.toHaveBeenCalled()
  })

  it("renders each row's inviter from its own invitation record", async () => {
    const user = userEvent.setup()
    const getAccount = vi.fn(() => Promise.reject(new Error('forbidden')))
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            invitation({
              id: 'inv-1',
              invited_by_name: 'Staff One',
              invited_by_username: 'staff-one',
            }),
            invitation({
              id: 'inv-2',
              email: 'grace@example.com',
              invited_by_name: 'Staff Two',
              invited_by_username: 'staff-two',
            }),
          ],
          next_cursor: '',
        }),
      getAccount,
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    const first = await screen.findByText('Staff One')
    const second = screen.getByText('Staff Two')
    expect(first).toHaveAttribute('title', 'Staff One (staff-one)')
    expect(second).toHaveAttribute('title', 'Staff Two (staff-two)')
    expect(getAccount).not.toHaveBeenCalled()
  })

  it('shows an inviter that has a display name but no username', async () => {
    const user = userEvent.setup()
    const getAccount = vi.fn(() => Promise.reject(new Error('forbidden')))
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            invitation({
              invited_by_name: 'Staff One',
              invited_by_username: undefined,
            }),
          ],
          next_cursor: '',
        }),
      getAccount,
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    const inviter = await screen.findByText('Staff One')
    expect(inviter).toHaveAttribute('title', 'Staff One')
    expect(getAccount).not.toHaveBeenCalled()
  })

  // Checks that the platform page orders the member card before the invitation card with the shared column sets.
  it('puts the member card before the invitation card and uses the shared columns', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Member One' })]),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await screen.findByText('Member One')

    const memberSection = section(zhCN.members.title)
    const invitationSection = section(zhCN.invitations.section.title)
    expect(
      memberSection.compareDocumentPosition(invitationSection) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()

    const memberTable = within(memberSection).getByRole('table')
    expect(
      Array.from(memberTable.querySelectorAll('thead th')).map((cell) =>
        cell.textContent?.trim(),
      ),
    ).toEqual([
      zhCN.members.column.displayName,
      zhCN.members.column.username,
      zhCN.members.column.roles,
      zhCN.members.column.status,
      zhCN.members.column.source,
      zhCN.members.column.joinedAt,
      zhCN.members.column.actions,
    ])
    expect(
      within(memberTable).queryByRole('button', { name: zhCN.members.remove }),
    ).toBeNull()
    expect(
      within(memberTable).queryByRole('button', {
        name: zhCN.members.ssoExemptSet,
      }),
    ).toBeNull()

    const invitationTable = within(invitationSection).getByRole('table')
    expect(
      Array.from(invitationTable.querySelectorAll('thead th')).map((cell) =>
        cell.textContent?.trim(),
      ),
    ).toEqual([
      zhCN.invitations.column.email,
      zhCN.invitations.column.status,
      zhCN.invitations.column.role,
      zhCN.invitations.column.invitedBy,
      zhCN.invitations.column.expires,
      zhCN.invitations.column.created,
      zhCN.invitations.column.actions,
    ])
  })

  it('issues an invitation through the bundle', async () => {
    const user = userEvent.setup()
    const issued: string[] = []
    const operations = withTenant({
      issueInvitation: (input) => {
        issued.push(input.email)
        return Promise.resolve(issuedInvitationFixture())
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    await waitForCondition(() => {
      expect(issued).toEqual(['new@example.com'])
    })
  })

  it('marks the page behind an open invitation menu inert', async () => {
    const user = userEvent.setup()
    const operations = withTenant()
    const { container } = renderWithProviders(<InvitationsPage />, {
      operations,
    })
    await pickTenant(user)
    await user.click(screen.getByLabelText(zhCN.invitations.issue.quickLabel))
    await screen.findByRole('option', {
      name: zhCN.invitations.issue.oneDay,
    })
    expect(container).toHaveAttribute('inert')
  })

  it('offers fixed invitation lifetimes and sends the chosen one', async () => {
    const user = userEvent.setup()
    const expiresSent: (string | undefined)[] = []
    const operations = withTenant({
      issueInvitation: (input) => {
        expiresSent.push(input.expiresAt)
        return Promise.resolve(issuedInvitationFixture())
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    const inviteSection = section(zhCN.invitations.section.title)
    expect(
      inviteSection.querySelector('input[type="datetime-local"]'),
    ).toBeNull()
    const lifetime = screen.getByLabelText(zhCN.invitations.issue.quickLabel)
    await user.click(lifetime)
    await user.click(
      await screen.findByRole('option', {
        name: zhCN.invitations.issue.oneDay,
      }),
    )
    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    const before = Date.now()
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )
    await waitForCondition(() => {
      expect(expiresSent).toHaveLength(1)
    })
    const sent = expiresSent[0]
    expect(sent).toBeDefined()
    const left = Date.parse(sent as string) - before
    expect(left).toBeGreaterThan(23 * 60 * 60 * 1000)
    expect(left).toBeLessThan(25 * 60 * 60 * 1000)
  })

  it('sends the thirty-day lifetime when it is chosen', async () => {
    const frozen = new Date('2026-03-01T00:00:00Z').getTime()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })
      const expiresSent: (string | undefined)[] = []
      const operations = withTenant({
        issueInvitation: (input) => {
          expiresSent.push(input.expiresAt)
          return Promise.resolve(issuedInvitationFixture())
        },
      })
      renderWithProviders(<InvitationsPage />, { operations })
      await pickTenant(user)
      await user.click(
        screen.getByLabelText(zhCN.invitations.issue.quickLabel),
      )
      await user.click(
        await screen.findByRole('option', {
          name: zhCN.invitations.issue.thirtyDays,
        }),
      )
      await user.type(
        screen.getByLabelText(zhCN.invitations.issue.emailLabel),
        'new@example.com',
      )
      vi.setSystemTime(frozen)
      fireEvent.click(
        screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
      )
      await waitForCondition(() => {
        expect(expiresSent).toHaveLength(1)
      })
      expect(expiresSent[0]).toBe(
        new Date(frozen + 30 * 24 * 60 * 60 * 1000).toISOString(),
      )
    } finally {
      await restoreRealTimers()
    }
  })

  it('issues an invitation with the default lifetime when none is chosen', async () => {
    const frozen = new Date('2026-03-01T00:00:00Z').getTime()
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const user = userEvent.setup({
        advanceTimers: vi.advanceTimersByTimeAsync,
      })
      const expiresSent: (string | undefined)[] = []
      const operations = withTenant({
        issueInvitation: (input) => {
          expiresSent.push(input.expiresAt)
          return Promise.resolve(issuedInvitationFixture())
        },
      })
      renderWithProviders(<InvitationsPage />, { operations })
      await pickTenant(user)
      await user.type(
        screen.getByLabelText(zhCN.invitations.issue.emailLabel),
        'new@example.com',
      )
      vi.setSystemTime(frozen)
      fireEvent.click(
        screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
      )
      await waitForCondition(() => {
        expect(expiresSent).toHaveLength(1)
      })
      expect(expiresSent[0]).toBe(
        new Date(frozen + 7 * 24 * 60 * 60 * 1000).toISOString(),
      )
    } finally {
      await restoreRealTimers()
    }
  })

  it('issues an invitation with the role chosen for the target tenant', async () => {
    const user = userEvent.setup()
    const issued: { email: string; role?: string }[] = []
    const operations = withTenant({
      listTenantRoles: () =>
        Promise.resolve([
          {
            role: 'tenant-inviter',
            tenant: 'acme',
            description: '',
            builtin: false,
            can_manage: true,
            member_count: null,
            permission_count: 0,
            created_at: '2026-10-15T12:00:00Z',
          },
        ]),
      issueInvitation: (input) => {
        issued.push({ email: input.email, ...(input.role === undefined ? {} : { role: input.role }) })
        return Promise.resolve(issuedInvitationFixture())
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    await user.click(
      await screen.findByLabelText(zhCN.invitations.issue.roleLabel),
    )
    await user.click(
      await screen.findByRole('option', { name: 'tenant-inviter' }),
    )
    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )
    await waitForCondition(() => {
      expect(issued).toEqual([
        { email: 'new@example.com', role: 'tenant-inviter' },
      ])
    })
  })

  it('offers no role control when the target tenant reports no role management', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InvitationsPage />, {
      operations: withTenant({
        listInvitations: () =>
          Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
        listTenantRoles: () =>
          Promise.resolve([
            {
              role: 'tenant-inviter',
              tenant: 'acme',
              description: '',
              builtin: false,
              can_manage: false,
              member_count: null,
              permission_count: 0,
              created_at: '2026-10-15T12:00:00Z',
            },
          ]),
      }),
    })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    expect(
      screen.queryByLabelText(zhCN.invitations.issue.roleLabel),
    ).toBeNull()
  })

  it('shows the acceptance link for the invitation just issued', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      issueInvitation: () =>
        Promise.resolve(
          issuedInvitationFixture({
            invitation: {
              ...issuedInvitationFixture().invitation,
              email: 'new@example.com',
            },
          }),
        ),
    })
    renderWithProviders(
      <AdminInvitationLinkProvider
        invitationLink={(token) => `/invitations/${token}`}
      >
        <InvitationsPage />
      </AdminInvitationLinkProvider>,
      { operations },
    )
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    expect(
      await screen.findByText(
        fill(zhCN.invitations.issued.link, { email: 'new@example.com' }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        `${window.location.origin}/invitations/spd_inv_test_token`,
      ),
    ).toBeInTheDocument()
  })

  it('copies the complete acceptance link through an accessible control', async () => {
    const user = userEvent.setup()
    // user-event installs its own clipboard stub at setup, so the spy
    // replaces it afterwards.
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    const operations = withTenant({
      issueInvitation: () =>
        Promise.resolve(
          issuedInvitationFixture({
            invitation: {
              ...issuedInvitationFixture().invitation,
              email: 'new@example.com',
            },
          }),
        ),
    })
    renderWithProviders(
      <AdminInvitationLinkProvider
        invitationLink={(token) => `/invitations/${token}`}
      >
        <InvitationsPage />
      </AdminInvitationLinkProvider>,
      { operations },
    )
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    const link = `${window.location.origin}/invitations/spd_inv_test_token`
    await screen.findByText(link)
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issued.copyLink }))
    await waitForCondition(() => {
      expect(writeText).toHaveBeenCalledWith(link)
    })
  })

  it('shows the bare token when the host supplies no link builder', async () => {    const user = userEvent.setup()
    const operations = withTenant()
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    expect(
      await screen.findByText(fill(zhCN.invitations.issued.token, { email: 'ada@example.com' })),
    ).toBeInTheDocument()
    expect(screen.getByText('spd_inv_test_token')).toBeInTheDocument()
  })

  it.each([
    ['failed', zhCN.invitations.issued.delivery.failed],
    ['not_configured', zhCN.invitations.issued.delivery.not_configured],
  ] as const)(
    'keeps the copy control for the %s delivery outcome',
    async (delivery, expected) => {
      const user = userEvent.setup()
      const operations = withTenant({
        issueInvitation: () =>
          Promise.resolve(issuedInvitationFixture({ email_delivery: delivery })),
      })
      renderWithProviders(<InvitationsPage />, { operations })
      await pickTenant(user)
      await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
      await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
      expect(await screen.findByText(expected)).toBeInTheDocument()
      expect(screen.getByText('spd_inv_test_token')).toBeInTheDocument()
      expect(
        screen.getByRole('button', {
          name: zhCN.invitations.issued.copyToken,
        }),
      ).toBeInTheDocument()
    },
  )

  it('says the invitation was emailed and offers no copy when the answer carries no token', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      issueInvitation: () =>
        Promise.resolve(issuedInvitationFixture({ email_delivery: 'sent' })),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    const emailed = await screen.findByText(
      fill(zhCN.invitations.issued.emailed, { email: 'ada@example.com' }),
    )
    const panel = emailed.closest('[role="status"]') as HTMLElement
    expect(within(panel).queryByText('spd_inv_test_token')).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.invitations.issued.copyLink,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.invitations.issued.copyToken,
      }),
    ).toBeNull()
  })

  it('keeps the copy control for a sent answer that still carries a token', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      issueInvitation: () =>
        Promise.resolve(
          issuedInvitationFixture({
            email_delivery: 'sent',
            token: 'spd_inv_override_token',
          }),
        ),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    expect(await screen.findByText('spd_inv_override_token')).toBeInTheDocument()
    expect(
      screen.getByRole('button', {
        name: zhCN.invitations.issued.copyToken,
      }),
    ).toBeInTheDocument()
  })

  it('shows the acceptance value in a named live region and asks before dropping it', async () => {
    const user = userEvent.setup()
    const operations = withTenant()
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))

    const display = await screen.findByText(
      fill(zhCN.invitations.issued.token, { email: 'ada@example.com' }),
    )
    expect(display.closest('[role="status"]')).not.toBeNull()
    const close = screen.getByRole('button', {
      name: fill(zhCN.invitations.issued.closeAria, {
        tenant: 'acme',
        email: 'ada@example.com',
      }),
    })
    await user.click(close)
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.invitations.issued.keepOpen,
      }),
    )
    expect(screen.getByText('spd_inv_test_token')).toBeInTheDocument()

    await user.click(close)
    const confirming = await screen.findByRole('dialog')
    await user.click(
      within(confirming).getByRole('button', {
        name: zhCN.invitations.issued.close,
      }),
    )
    expect(screen.queryByText('spd_inv_test_token')).toBeNull()
    expect(screen.getByText(fill(zhCN.invitations.issued.confirm, { email: 'ada@example.com' }))).toBeInTheDocument()
  })

  it('closes a delivered panel directly, since it holds no link', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      issueInvitation: () =>
        Promise.resolve(issuedInvitationFixture({ email_delivery: 'sent' })),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )

    const emailed = await screen.findByText(
      fill(zhCN.invitations.issued.emailed, { email: 'ada@example.com' }),
    )
    const panel = emailed.closest('[role="status"]') as HTMLElement
    const close = within(panel).getByRole('button', {
      name: fill(zhCN.invitations.issued.closeAria, {
        tenant: 'acme',
        email: 'ada@example.com',
      }),
    })
    await user.click(close)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(
      screen.queryByText(
        fill(zhCN.invitations.issued.emailed, { email: 'ada@example.com' }),
      ),
    ).toBeNull()
  })

  it('keeps the acceptance value through a reset of the creating scope', async () => {
    const user = userEvent.setup()
    let attempts = 0
    const operations = withTenant({
      issueInvitation: () => {
        attempts += 1
        return attempts === 1
          ? Promise.resolve(issuedInvitationFixture())
          : Promise.reject({ status: 403, code: 'authn.forbidden' })
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    await screen.findByText('spd_inv_test_token')

    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.forbidden,
    )
    expect(screen.getByText('spd_inv_test_token')).toBeInTheDocument()
    expect(screen.queryByText(fill(zhCN.invitations.issued.confirm, { email: 'ada@example.com' }))).toBeNull()
  })

  it('revokes a pending invitation through the bundle', async () => {
    const user = userEvent.setup()
    const revoked: string[] = []
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      revokeInvitation: (input) => {
        revoked.push(input.id)
        return Promise.resolve()
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.revoke,
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.invitations.revokeConfirm,
      }),
    )
    await waitForCondition(() => {
      expect(revoked).toEqual(['inv-1'])
    })
    await waitForCondition(() => expect(screen.queryByRole('dialog')).toBeNull())
    const invitationSection = section(zhCN.invitations.section.title)
    const heading = within(invitationSection).getByRole('heading', {
      name: zhCN.invitations.section.title,
    })
    await waitForCondition(() => expect(document.activeElement).toBe(heading))
    expect(heading).toHaveAttribute('tabindex', '-1')
    expect(
      within(invitationSection)
        .getByText(fill(zhCN.invitations.revoked, { email: 'ada@example.com' }))
        .closest('[role="status"]'),
    ).not.toBeNull()
  })

  it('names the resend confirmation for the action and tones it as default', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.resend,
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.invitations.resendTitle,
    })
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.invitations.resendConfirm,
    })
    expect(confirm).toHaveClass(buttonClasses.colorPrimary)
    expect(confirm).not.toHaveClass(buttonClasses.colorError)
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitForCondition(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('names the revoke confirmation for the action and tones it as danger', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.revoke,
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.invitations.revokeTitle,
    })
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.invitations.revokeConfirm,
    })
    expect(confirm).toHaveClass(buttonClasses.colorError)
    expect(confirm).not.toHaveClass(buttonClasses.colorPrimary)
    await user.click(
      within(dialog).getByRole('button', { name: zhCN.common.cancel }),
    )
    await waitForCondition(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('re-reads the list when a revoke answers invitation-terminal', async () => {
    const user = userEvent.setup()
    let terminal = false
    bindAdminRequest((call) => {
      if (call.method === 'GET' && call.path === '/api/v1/system/tenants') {
        return { tenants: [TENANT] }
      }
      if (
        call.method === 'GET' &&
        call.path === '/api/v1/tenants/acme/invitations'
      ) {
        return {
          invitations: [
            terminal
              ? invitation({
                  state: 'expired',
                  expires_at: '2026-02-01T00:00:00Z',
                })
              : invitation(),
          ],
          next_cursor: '',
        }
      }
      if (call.method === 'GET' && call.path === '/api/v1/tenants/acme/members') {
        return { members: [], next_cursor: '' }
      }
      if (call.method === 'GET' && call.path === '/api/v1/tenants/acme/roles') {
        return { roles: [] }
      }
      if (
        call.method === 'DELETE' &&
        call.path === '/api/v1/tenants/acme/invitations/inv-1'
      ) {
        terminal = true
        throw { status: 409, code: 'authn.invitation_terminal' }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    renderWithProviders(<InvitationsPage />, { operations: adminOperations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await user.click(screen.getByLabelText(zhCN.invitations.filter.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.invitations.filter.all }),
    )
    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.revoke,
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.invitations.revokeConfirm,
      }),
    )
    await waitForCondition(() =>
      expect(
        within(section(zhCN.invitations.section.title)).getByText(
          zhCN.invitations.status.expired,
        ),
      ).toBeInTheDocument(),
    )
  })

  it('moves focus to the invitation heading when a terminal revoke empties the filter', async () => {
    const user = userEvent.setup()
    let terminal = false
    bindAdminRequest((call) => {
      if (call.method === 'GET' && call.path === '/api/v1/system/tenants') {
        return { tenants: [TENANT] }
      }
      if (
        call.method === 'GET' &&
        call.path === '/api/v1/tenants/acme/invitations'
      ) {
        if (terminal && call.query?.status === 'pending') {
          return { invitations: [], next_cursor: '' }
        }
        return {
          invitations: [
            terminal
              ? invitation({
                  state: 'expired',
                  expires_at: '2026-02-01T00:00:00Z',
                })
              : invitation(),
          ],
          next_cursor: '',
        }
      }
      if (call.method === 'GET' && call.path === '/api/v1/tenants/acme/members') {
        return { members: [], next_cursor: '' }
      }
      if (call.method === 'GET' && call.path === '/api/v1/tenants/acme/roles') {
        return { roles: [] }
      }
      if (
        call.method === 'DELETE' &&
        call.path === '/api/v1/tenants/acme/invitations/inv-1'
      ) {
        terminal = true
        throw { status: 409, code: 'authn.invitation_terminal' }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    renderWithProviders(<InvitationsPage />, { operations: adminOperations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.revoke,
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.invitations.revokeConfirm,
      }),
    )
    await waitForCondition(() => expect(screen.queryByRole('dialog')).toBeNull())
    const heading = within(section(zhCN.invitations.section.title)).getByRole(
      'heading',
      { name: zhCN.invitations.section.title },
    )
    await waitForCondition(() => expect(screen.queryByText('ada@example.com')).toBeNull())
    await waitForCondition(() => expect(document.activeElement).toBe(heading))
    expect(heading).toHaveAttribute('tabindex', '-1')
  })

  it('resends a pending invitation on the same row and hands out the new link', async () => {
    const user = userEvent.setup()
    const resent: string[] = []
    const sentAt = '2026-11-10T09:00:00Z'
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            resent.length === 0
              ? invitation()
              : invitation({ send_count: 2, last_sent_at: sentAt }),
          ],
          next_cursor: '',
        }),
      resendInvitation: (input) => {
        resent.push(`${input.tenant}:${input.id}`)
        return Promise.resolve(
          issuedInvitationFixture({
            invitation: {
              ...issuedInvitationFixture().invitation,
              send_count: 2,
              last_sent_at: sentAt,
            },
          }),
        )
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')

    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.resend,
    )
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent(
      fill(zhCN.invitations.resendMessage, {
        email: 'ada@example.com',
        time: formatInstant('2099-01-01T00:00:00Z', 'zh-CN', {
          timeZone: TEST_TIME_ZONE,
        }),
      }),
    )
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.invitations.resendConfirm,
      }),
    )
    await waitForCondition(() => {
      expect(resent).toEqual(['acme:inv-1'])
    })
    expect(
      await screen.findByText('spd_inv_test_token'),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.invitations.resent, { email: 'ada@example.com' }),
      ),
    ).toBeInTheDocument()
    expect(
      await screen.findByText(
        fill(zhCN.invitations.created.resentOnce, {
          time: formatInstant(sentAt, 'zh-CN', { timeZone: TEST_TIME_ZONE }),
        }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        formatInstant('2026-10-15T12:00:00Z', 'zh-CN', {
          timeZone: TEST_TIME_ZONE,
        }),
      ),
    ).toBeInTheDocument()
  })

  it('re-reads the list when a resend answers invitation-terminal', async () => {
    const user = userEvent.setup()
    let terminal = false
    bindAdminRequest((call) => {
      if (call.method === 'GET' && call.path === '/api/v1/system/tenants') {
        return { tenants: [TENANT] }
      }
      if (
        call.method === 'GET' &&
        call.path === '/api/v1/tenants/acme/invitations'
      ) {
        return {
          invitations: [
            terminal
              ? invitation({
                  state: 'expired',
                  expires_at: '2026-02-01T00:00:00Z',
                })
              : invitation(),
          ],
          next_cursor: '',
        }
      }
      if (call.method === 'GET' && call.path === '/api/v1/tenants/acme/members') {
        return { members: [], next_cursor: '' }
      }
      if (call.method === 'GET' && call.path === '/api/v1/tenants/acme/roles') {
        return { roles: [] }
      }
      if (
        call.method === 'POST' &&
        call.path === '/api/v1/tenants/acme/invitations/inv-1/resend'
      ) {
        terminal = true
        throw { status: 409, code: 'authn.invitation_terminal' }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    renderWithProviders(<InvitationsPage />, { operations: adminOperations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await user.click(screen.getByLabelText(zhCN.invitations.filter.label))
    await user.click(
      await screen.findByRole('option', { name: zhCN.invitations.filter.all }),
    )
    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.resend,
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.invitations.resendConfirm,
      }),
    )
    await waitForCondition(() =>
      expect(
        within(section(zhCN.invitations.section.title)).getByText(
          zhCN.invitations.status.expired,
        ),
      ).toBeInTheDocument(),
    )
  })

  it('shows the role, the sent count and the near-expiry remainder', async () => {
    const user = userEvent.setup()
    const lastSentAt = '2026-11-10T09:00:00Z'
    const expiresAt = new Date(Date.now() + 2 * 60 * 60 * 1000).toISOString()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            invitation({
              role: 'tenant-inviter',
              send_count: 3,
              last_sent_at: lastSentAt,
              expires_at: expiresAt,
            }),
          ],
          next_cursor: '',
        }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')

    expect(screen.getByText('tenant-inviter')).toBeInTheDocument()
    expect(
      screen.getByText(
        formatInstant('2026-10-15T12:00:00Z', 'zh-CN', {
          timeZone: TEST_TIME_ZONE,
        }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.invitations.created.resent, {
          count: '2',
          time: formatInstant(lastSentAt, 'zh-CN', { timeZone: TEST_TIME_ZONE }),
        }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.invitations.expires.remainingHours, { hours: '1' }),
      ),
    ).toBeInTheDocument()
  })

  it('shows terminal moments under the status and offers no actions', async () => {
    const user = userEvent.setup()
    const acceptedAt = '2026-11-05T10:00:00Z'
    const revokedAt = '2026-11-06T10:00:00Z'
    const expiredAt = '2026-01-01T00:00:00Z'
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [
            invitation({
              id: 'inv-accepted',
              email: 'accepted@example.com',
              status: 'accepted',
              state: 'accepted',
              expires_at: '2026-11-09T10:00:00Z',
              accepted_at: acceptedAt,
            }),
            invitation({
              id: 'inv-revoked',
              email: 'revoked@example.com',
              status: 'revoked',
              state: 'revoked',
              expires_at: '2026-11-09T10:00:00Z',
              revoked_at: revokedAt,
            }),
            invitation({
              id: 'inv-expired',
              email: 'expired@example.com',
              status: 'pending',
              state: 'expired',
              expires_at: expiredAt,
            }),
          ],
          next_cursor: '',
        }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('accepted@example.com')

    expect(
      screen.getByText(
        fill(zhCN.invitations.statusSince.accepted, {
          time: formatInstant(acceptedAt, 'zh-CN', { timeZone: TEST_TIME_ZONE }),
        }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.invitations.statusSince.revoked, {
          time: formatInstant(revokedAt, 'zh-CN', { timeZone: TEST_TIME_ZONE }),
        }),
      ),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        fill(zhCN.invitations.statusSince.expired, {
          time: formatInstant(expiredAt, 'zh-CN', { timeZone: TEST_TIME_ZONE }),
        }),
      ),
    ).toBeInTheDocument()
    const inviteSection = section(zhCN.invitations.section.title)
    for (const email of [
      'accepted@example.com',
      'revoked@example.com',
      'expired@example.com',
    ]) {
      expect(
        within(inviteSection).queryByRole('button', {
          name: fill(zhCN.invitations.actionsAria, { email }),
        }),
      ).toBeNull()
      const row = within(inviteSection)
        .getByText(email)
        .closest('tr') as HTMLElement
      expect(
        cellOf(row, zhCN.invitations.column.expires).textContent?.trim(),
      ).toBe(zhCN.common.emptyValue)
    }
  })

  // Checks that direct-add writes an active membership without a source and names the account in the saved notice.
  it('adds a member directly without a source and names the account on success', async () => {
    const user = userEvent.setup()
    const written: AdminWriteMemberInput[] = []
    const operations = withTenant({
      writeMember: (input) => {
        written.push(input)
        return Promise.resolve()
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    const submit = screen.getByRole('button', { name: zhCN.members.add.submit })
    expect(submit).toHaveAttribute('aria-disabled', 'true')
    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(submit)
    await waitForCondition(() => {
      expect(written).toEqual([
        { tenant: 'acme', account: 'acc-2', active: true, sso_exempt: false },
      ])
    })
    expect(written[0]).not.toHaveProperty('source')
    expect(
      await screen.findByText('已把「Ada」（ada）添加为成员'),
    ).toBeInTheDocument()
    expect(screen.getByLabelText(zhCN.members.add.accountLabel)).toHaveValue('')
  })

  // Checks that the English saved notice places quotes on the account reference only, with no outer pair.
  it('writes the English saved notice without outer quotes around the account', async () => {
    const user = userEvent.setup()
    const operations = withTenant()
    renderWithProviders(<InvitationsPage tenant="acme" />, {
      operations,
      language: 'en-US',
    })
    await chooseAccount(
      user,
      enUS.members.add.accountLabel,
      'Ada',
      'Ada (ada)',
    )
    await user.click(
      screen.getByRole('button', { name: enUS.members.add.submit }),
    )
    expect(
      await screen.findByText('"Ada" (ada) added as a member'),
    ).toBeInTheDocument()
  })

  // Checks that a directly added account with no display name is named by its login identifier in the saved notice.
  it('names the directly added member by its login identifier when the display name is empty', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listAccounts: () =>
        Promise.resolve({
          accounts: [
            account({
              display_name: '',
              identifiers: [
                {
                  id: 'id-ada',
                  kind: 'username',
                  value: 'ada',
                  proven: false,
                  sign_in: true,
                  contact: false,
                  default_contact: false,
                },
              ],
            }),
          ],
          next_cursor: '',
        }),
      writeMember: () => Promise.resolve(),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await chooseAccount(
      user,
      zhCN.members.add.accountLabel,
      'Ada',
      'ada',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.members.add.submit }),
    )
    expect(
      await screen.findByText(
        fill(zhCN.members.add.saved, { account: byIdentifier('ada') }),
      ),
    ).toBeInTheDocument()
  })

  // Checks that a directly added account resolving no identity uses the unnamed saved sentence.
  it('uses the unnamed sentence when the directly added account resolves no identity', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listAccounts: () =>
        Promise.resolve({
          accounts: [account({ display_name: '', identifiers: [] })],
          next_cursor: '',
        }),
      writeMember: () => Promise.resolve(),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await chooseAccount(
      user,
      zhCN.members.add.accountLabel,
      'Ada',
      zhCN.common.accountUnavailable,
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.members.add.submit }),
    )
    expect(
      await screen.findByText(zhCN.members.add.savedUnnamed),
    ).toBeInTheDocument()
  })

  it('removes a platform member only after the acknowledgement is ticked', async () => {
    const user = userEvent.setup()
    const removed: string[] = []
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([
          member({
            account: 'acc-remove',
            display_name: 'Member One',
            username: 'ada',
          }),
        ]),
      removeMember: (input) => {
        removed.push(input.account)
        return Promise.resolve()
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('Member One')

    const panel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.remove }),
    )
    const dialog = await screen.findByRole('dialog', {
      name: zhCN.members.removeTitle,
    })
    const confirm = within(dialog).getByRole('button', {
      name: zhCN.members.removeConfirm,
    })
    expect(confirm).toHaveAttribute('aria-disabled', 'true')
    await user.click(confirm)
    expect(removed).toEqual([])

    await user.click(
      within(dialog).getByRole('checkbox', {
        name: zhCN.common.acknowledgeIrreversible,
      }),
    )
    expect(confirm).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(confirm)
    await waitForCondition(() => expect(removed).toEqual(['acc-remove']))
  })

  // Checks that the platform member panel drives remove, suspend and SSO exemption writes through the platform operations.
  it('removes, suspends and toggles the SSO exemption through the member panel platform bundle', async () => {
    const user = userEvent.setup()
    const removed: string[] = []
    const written: AdminWriteMemberInput[] = []
    const toggled: AdminSetMemberSSOExemptInput[] = []
    let rows = [
      member({ account: 'acc-remove', display_name: 'Member One', username: 'ada' }),
      member({ account: 'acc-act', display_name: 'Member Two', username: 'bob' }),
    ]
    const operations = withTenant({
      listMembers: () => Promise.resolve([...rows]),
      removeMember: (input) => {
        removed.push(input.account)
        rows = rows.filter((row) => row.account !== input.account)
        return Promise.resolve()
      },
      writeMember: (input) => {
        written.push(input)
        return Promise.resolve()
      },
      setMemberSsoExempt: (input) => {
        toggled.push(input)
        return Promise.resolve()
      },
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('Member One')

    await removeMemberThroughPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    await waitForCondition(() => {
      expect(removed).toEqual(['acc-remove'])
    })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const activePanel = await openMemberPanel(user, {
      display_name: 'Member Two',
      username: 'bob',
    })
    await user.click(
      within(activePanel).getByRole('button', {
        name: zhCN.members.panel.suspend,
      }),
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.members.suspendConfirm,
      }),
    )
    await waitForCondition(() => {
      expect(written).toEqual([
        { tenant: 'acme', account: 'acc-act', active: false },
      ])
    })
    await user.click(
      within(activePanel).getByRole('button', {
        name: zhCN.members.ssoExemptSet,
      }),
    )
    await waitForCondition(() => {
      expect(toggled).toEqual([
        { tenant: 'acme', account: 'acc-act', sso_exempt: true },
      ])
    })
  })

  it('re-reads the member list after a landed write and leaves it alone after a refusal', async () => {
    const user = userEvent.setup()
    let memberRows = 0
    let writeFails = false
    const calls = bindAdminRequest((call) => {
      if (call.method === 'GET' && call.path === '/api/v1/system/tenants') {
        return { tenants: [TENANT] }
      }
      if (
        call.method === 'GET' &&
        call.path === '/api/v1/tenants/acme/invitations'
      ) {
        return { invitations: [], next_cursor: '' }
      }
      if (
        call.method === 'GET' &&
        call.path === '/api/v1/tenants/acme/members'
      ) {
        memberRows += 1
        return {
          members:
            memberRows > 1
              ? [member({ account: 'acc-2', display_name: 'Ada', username: 'ada' })]
              : [],
          next_cursor: '',
        }
      }
      if (call.method === 'GET' && call.path === '/api/v1/system/auth/accounts') {
        return { accounts: [account()], next_cursor: '' }
      }
      if (
        call.method === 'GET' &&
        call.path === '/api/v1/system/auth/accounts/acc-2'
      ) {
        return { account: account() }
      }
      if (
        call.method === 'PUT' &&
        call.path === '/api/v1/tenants/acme/members/acc-2'
      ) {
        if (writeFails) {
          throw { status: 403, code: 'client.http.403' }
        }
        return undefined
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    renderWithProviders(<InvitationsPage />, { operations: adminOperations })
    await pickTenant(user)
    expect(await screen.findByText(zhCN.members.empty.title)).toBeInTheDocument()
    const listReads = (): number =>
      calls.filter(
        (entry) =>
          entry.method === 'GET' &&
          entry.path === '/api/v1/tenants/acme/members',
      ).length

    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(screen.getByRole('button', { name: zhCN.members.add.submit }))
    expect(
      await screen.findByText(
        fill(zhCN.members.add.saved, {
          account: byNameAndIdentifier('Ada', 'ada'),
        }),
      ),
    ).toBeInTheDocument()
    const memberSection = section(zhCN.members.title)
    expect(await within(memberSection).findByText('Ada')).toBeInTheDocument()
    expect(within(memberSection).getByText('ada')).toBeInTheDocument()
    expect(listReads()).toBe(2)

    writeFails = true
    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(screen.getByRole('button', { name: zhCN.members.add.submit }))
    expect(await within(section(zhCN.members.title)).findByRole('alert')).toBeInTheDocument()
    expect(listReads()).toBe(2)
  })

  it('renders the retryable error placeholder when a read fails', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () => Promise.reject(new Error('boom')),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    expect(await screen.findByText(zhCN.invitations.error.title)).toBeInTheDocument()
    expect(screen.getByText(zhCN.invitations.error.description)).toBeInTheDocument()
  })

  it('renders the permission placeholder with no retry when a read is refused with 403', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.reject({ status: 403, code: 'client.http.403' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    expect(await screen.findByText(zhCN.forbidden.title)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: zhCN.invitations.retry })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it("reports the invitation and member failures in their own sections", async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Operator' })]),
      issueInvitation: () => Promise.reject({ code: 'authn.conflict' }),
      writeMember: () => Promise.reject({ code: 'authn.forbidden' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    expect(await within(section(zhCN.invitations.section.title)).findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.conflict,
    )

    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(screen.getByRole('button', { name: zhCN.members.add.submit }))
    expect(await within(section(zhCN.members.title)).findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.forbidden,
    )

    expect(
      within(section(zhCN.invitations.section.title)).queryByText(zhCN.errors.authn.forbidden),
    ).toBeNull()
    expect(
      within(section(zhCN.members.title)).queryByText(zhCN.errors.authn.conflict),
    ).toBeNull()
    expect(screen.getAllByRole('alert')).toHaveLength(2)
  })

  it('offers the enterprise re-login exit for an SSO refusal on an invitation write', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const logout = vi.spyOn(session, 'logout').mockResolvedValue(undefined)
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      issueInvitation: () =>
        Promise.reject({ status: 401, code: 'authn.sso_required' }),
    })
    renderWithProviders(<InvitationsPage />, { operations, session })
    await pickTenant(user)

    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(zhCN.errors.authn.sso_required)
    expect(screen.getAllByRole('alert')).toHaveLength(1)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(
      screen.queryByRole('button', { name: zhCN.stepUp.submit }),
    ).toBeNull()
    const relogin = screen.getByRole('button', { name: zhCN.stepUp.relogin })
    await expectNoAxeViolations()

    await user.click(relogin)
    expect(logout).toHaveBeenCalledTimes(1)
    expect(logout).toHaveBeenCalledWith({ signInAgain: true })
  })

  it("keeps a plain invitation refusal's own text and offers no SSO exit", async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      issueInvitation: () =>
        Promise.reject({ status: 409, code: 'authn.conflict' }),
    })
    renderWithProviders(<InvitationsPage />, { operations, session })
    await pickTenant(user)

    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )

    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.conflict,
    )
    expect(screen.getAllByRole('alert')).toHaveLength(1)
    expect(
      screen.queryByRole('button', { name: zhCN.stepUp.relogin }),
    ).toBeNull()
  })

  it('offers the enterprise re-login exit for an SSO refusal on the invitation list read', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const logout = vi.spyOn(session, 'logout').mockResolvedValue(undefined)
    const operations = withTenant({
      listInvitations: () =>
        Promise.reject({ status: 401, code: 'authn.sso_required' }),
    })
    renderWithProviders(<InvitationsPage />, { operations, session })
    await pickTenant(user)

    expect(
      await screen.findByText(zhCN.errors.authn.sso_required),
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: zhCN.invitations.retry }),
    ).toBeNull()
    const relogin = screen.getByRole('button', { name: zhCN.stepUp.relogin })

    await user.click(relogin)
    expect(logout).toHaveBeenCalledTimes(1)
    expect(logout).toHaveBeenCalledWith({ signInAgain: true })
  })

  it('shows one banner with the re-login exit for an SSO refusal on a member write', async () => {
    const user = userEvent.setup()
    const session = createStepUpSession()
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Operator' })]),
      writeMember: () =>
        Promise.reject({ status: 401, code: 'authn.sso_required' }),
    })
    renderWithProviders(<InvitationsPage />, { operations, session })
    await pickTenant(user)
    await screen.findAllByText('Operator')
    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(screen.getByRole('button', { name: zhCN.members.add.submit }))

    const memberSection = section(zhCN.members.title)
    const alert = await within(memberSection).findByRole('alert')
    expect(alert).toHaveTextContent(zhCN.errors.authn.sso_required)
    expect(screen.getAllByRole('alert')).toHaveLength(1)
    expect(
      within(memberSection).getByRole('button', { name: zhCN.stepUp.relogin }),
    ).toBeInTheDocument()
  })

  it('marks the refused invitation row inline and brings its region into view', async () => {
    mockMatchMedia(false)
    const scrollIntoView = stubScrollIntoView()
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      revokeInvitation: () => Promise.reject({ code: 'authn.forbidden' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    const trigger = await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.revoke,
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.invitations.revokeConfirm,
      }),
    )

    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.forbidden,
    )
    expect(trigger).toHaveAttribute('aria-invalid', 'true')
    const hintId = trigger.getAttribute('aria-describedby')
    expect(hintId).not.toBeNull()
    expect(document.getElementById(hintId as string)?.textContent).toBe(
      screen.getByRole('alert').textContent,
    )
    expect(scrollIntoView).toHaveBeenCalledWith({
      behavior: 'smooth',
      block: 'center',
    })
    await expectNoAxeViolations()
  })

  it('drops the refused row marker when the next issue starts', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      revokeInvitation: () => Promise.reject({ code: 'authn.forbidden' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    const trigger = await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.revoke,
    )
    const dialog = await screen.findByRole('dialog')
    await user.click(
      within(dialog).getByRole('button', {
        name: zhCN.invitations.revokeConfirm,
      }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      zhCN.errors.authn.forbidden,
    )
    expect(trigger).toHaveAttribute('aria-invalid', 'true')

    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )
    expect(
      await screen.findByText(
        fill(zhCN.invitations.issued.confirm, { email: 'ada@example.com' }),
      ),
    ).toBeInTheDocument()
    expect(trigger).toHaveAttribute('aria-invalid', 'false')
  })

  it('names the changed object on each landed write', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Operator', username: '' })]),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)

    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))
    expect(
      await screen.findByText(fill(zhCN.invitations.issued.confirm, { email: 'ada@example.com' })),
    ).toBeInTheDocument()

    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(screen.getByRole('button', { name: zhCN.members.add.submit }))
    expect(
      await screen.findByText(
        fill(zhCN.members.add.saved, {
          account: byNameAndIdentifier('Ada', 'ada'),
        }),
      ),
    ).toBeInTheDocument()

    await screen.findAllByText('Operator')
    const panel = await openMemberPanel(user, {
      display_name: 'Operator',
      username: '',
    })
    await user.click(
      within(panel).getByRole('button', { name: zhCN.members.ssoExemptSet }),
    )
    expect(
      await within(panel).findByText(
        fill(zhCN.members.ssoExemptSaved, { account: byName('Operator') }),
      ),
    ).toBeInTheDocument()

    await confirmMemberRemoval(user, panel)
    expect(
      await screen.findByText(
        fill(zhCN.members.removed, { account: 'Operator' }),
      ),
    ).toBeInTheDocument()
  })

  it('disables the tenant selector while a write is in flight and clears both scopes when the tenant changes', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const operations = withTenant({
      listTenants: () =>
        Promise.resolve([
          TENANT,
          tenantFixture({ name: 'globex', display_name: 'Globex', status: 'active' }),
        ]),
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Operator', username: '' })]),
      issueInvitation: () =>
        pending.promise.then(() => issuedInvitationFixture()),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(screen.getByLabelText(zhCN.invitations.issue.emailLabel), 'new@example.com')
    await user.click(screen.getByRole('button', { name: zhCN.invitations.issue.submit }))

    expect(screen.getByLabelText(zhCN.common.tenant)).toHaveAttribute(
      'aria-disabled',
      'true',
    )

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
    expect(
      await screen.findByText(fill(zhCN.invitations.issued.confirm, { email: 'ada@example.com' })),
    ).toBeInTheDocument()

    await screen.findAllByText('Operator')
    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(screen.getByRole('button', { name: zhCN.members.add.submit }))
    expect(
      await screen.findByText(
        fill(zhCN.members.add.saved, {
          account: byNameAndIdentifier('Ada', 'ada'),
        }),
      ),
    ).toBeInTheDocument()

    await user.click(screen.getByLabelText(zhCN.common.tenant))
    await user.click(await screen.findByRole('option', { name: 'Globex' }))
    expect(screen.queryByText(fill(zhCN.invitations.issued.confirm, { email: 'ada@example.com' }))).toBeNull()
    expect(
      screen.queryByText(
        fill(zhCN.members.add.saved, {
          account: byNameAndIdentifier('Ada', 'ada'),
        }),
      ),
    ).toBeNull()
  })

  // Checks that a resend in flight disables the tenant selector and the refresh action.
  it('disables the tenant selector and refresh while a resend is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const listInvitations = vi.fn(() =>
      Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
    )
    const listMembers = vi.fn(() => Promise.resolve([member()]))
    const operations = withTenant({
      listInvitations,
      listMembers,
      resendInvitation: () =>
        pending.promise.then(() => issuedInvitationFixture()),
    })
    enableThemeExitDuration()
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    const invitationReads = listInvitations.mock.calls.length
    const memberReads = listMembers.mock.calls.length

    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.resend,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.invitations.resendConfirm,
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.getByLabelText(zhCN.common.tenant)).toHaveAttribute(
      'aria-disabled',
      'true',
    )
    await expectRefreshInert(
      listInvitations,
      listMembers,
      invitationReads,
      memberReads,
    )

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
  })

  // Checks that a revoke in flight disables the tenant selector and the refresh action.
  it('disables the tenant selector and refresh while a revoke is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const listInvitations = vi.fn(() =>
      Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
    )
    const listMembers = vi.fn(() => Promise.resolve([member()]))
    const operations = withTenant({
      listInvitations,
      listMembers,
      revokeInvitation: () => pending.promise,
    })
    enableThemeExitDuration()
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    const invitationReads = listInvitations.mock.calls.length
    const memberReads = listMembers.mock.calls.length

    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.revoke,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.invitations.revokeConfirm,
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.getByLabelText(zhCN.common.tenant)).toHaveAttribute(
      'aria-disabled',
      'true',
    )
    await expectRefreshInert(
      listInvitations,
      listMembers,
      invitationReads,
      memberReads,
    )

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
  })

  // Checks that a direct-add member write in flight disables the tenant selector and the refresh action.
  it('disables the tenant selector and refresh while the direct-add member write is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const listInvitations = vi.fn(() =>
      Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
    )
    const listMembers = vi.fn(() => Promise.resolve([member()]))
    const operations = withTenant({
      listInvitations,
      listMembers,
      writeMember: () => pending.promise,
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    const invitationReads = listInvitations.mock.calls.length
    const memberReads = listMembers.mock.calls.length

    await chooseAccount(
      user,
      zhCN.members.add.accountLabel,
      'Ada',
      'Ada (ada)',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.members.add.submit }),
    )
    await waitForCondition(() =>
      expect(screen.getByLabelText(zhCN.common.tenant)).toHaveAttribute(
        'aria-disabled',
        'true',
      ),
    )
    await expectRefreshInert(
      listInvitations,
      listMembers,
      invitationReads,
      memberReads,
    )

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
  })

  it('re-reads the invitation and member lists on refresh', async () => {
    const user = userEvent.setup()
    const listInvitations = vi.fn(() =>
      Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
    )
    const listMembers = vi.fn(() => Promise.resolve([member()]))
    const operations = withTenant({ listInvitations, listMembers })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')

    const invitationBefore = listInvitations.mock.calls.length
    const memberBefore = listMembers.mock.calls.length
    await user.click(
      screen.getByRole('button', { name: zhCN.common.refresh }),
    )
    await waitForCondition(() =>
      expect(listInvitations.mock.calls.length).toBe(invitationBefore + 1),
    )
    await waitForCondition(() =>
      expect(listMembers.mock.calls.length).toBe(memberBefore + 1),
    )
  })

  it('locks the scope to a controlled tenant and hides the selector', async () => {
    window.history.replaceState({}, '', '/admin/invitations?tenant=globex')
    try {
      const listInvitations = vi.fn(() =>
        Promise.resolve({ invitations: [], next_cursor: '' }),
      )
      const listMembers = vi.fn(() => Promise.resolve([]))
      const operations = withTenant({ listInvitations, listMembers })
      renderWithProviders(<InvitationsPage tenant="acme" />, { operations })

      await waitForCondition(() => {
        expect(listInvitations).toHaveBeenCalledWith(
          'acme',
          expect.objectContaining({ limit: 50, status: 'pending' }),
        )
      })
      expect(listMembers).toHaveBeenCalledWith('acme', { limit: 100 })
      expect(screen.queryByLabelText(zhCN.common.tenant)).toBeNull()
    } finally {
      window.history.replaceState({}, '', '/')
    }
  })

  it('seeds from defaultTenant ahead of the URL and reports a re-selection', async () => {
    window.history.replaceState({}, '', '/admin/invitations?tenant=globex')
    try {
      const user = userEvent.setup()
      const listInvitations = vi.fn(() =>
        Promise.resolve({ invitations: [], next_cursor: '' }),
      )
      const listMembers = vi.fn(() => Promise.resolve([]))
      const onTenantChange = vi.fn()
      const operations = withTenant({
        listTenants: () =>
          Promise.resolve([
            TENANT,
            tenantFixture({ name: 'globex', display_name: 'Globex', status: 'active' }),
          ]),
        listInvitations,
        listMembers,
      })
      renderWithProviders(
        <InvitationsPage defaultTenant="acme" onTenantChange={onTenantChange} />,
        { operations },
      )

      await waitForCondition(() => {
        expect(listInvitations).toHaveBeenCalledWith(
          'acme',
          expect.objectContaining({ status: 'pending' }),
        )
      })
      await waitForCondition(() => {
        expect(screen.getByLabelText(zhCN.common.tenant)).toHaveTextContent(
          'Acme',
        )
      })

      await user.click(screen.getByLabelText(zhCN.common.tenant))
      await user.click(await screen.findByRole('option', { name: 'Globex' }))
      expect(onTenantChange).toHaveBeenCalledWith('globex')
      await waitForCondition(() => {
        expect(listInvitations).toHaveBeenCalledWith(
          'globex',
          expect.objectContaining({ status: 'pending' }),
        )
      })
    } finally {
      window.history.replaceState({}, '', '/')
    }
  })

  it('keeps the SSO exemption out of the member surface when its feature is absent', async () => {
    const user = userEvent.setup()
    const written: AdminWriteMemberInput[] = []
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [], next_cursor: '' }),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Member One' })]),
      writeMember: (input) => {
        written.push(input)
        return Promise.resolve()
      },
    })
    renderWithProviders(<InvitationsPage />, {
      operations,
      hasFeature: (name) => name !== 'authn.admin.sso',
    })
    await pickTenant(user)
    await screen.findByText('Member One')

    expect(
      screen.queryByLabelText(zhCN.members.add.ssoExemptLabel),
    ).toBeNull()

    await chooseAccount(user, zhCN.members.add.accountLabel, 'Ada', 'Ada (ada)')
    await user.click(screen.getByRole('button', { name: zhCN.members.add.submit }))
    await waitForCondition(() => {
      expect(written).toEqual([
        { tenant: 'acme', account: 'acc-2', active: true },
      ])
    })

    const panel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    expect(
      within(panel).queryByRole('heading', {
        name: zhCN.members.panel.ssoExempt,
      }),
    ).toBeNull()
    expect(
      within(panel).queryByRole('button', { name: zhCN.members.ssoExemptSet }),
    ).toBeNull()
  })

  it('translates the member sources it knows and leaves an unknown one as recorded', async () => {
    const user = userEvent.setup()
    const i18n = createAdminUiI18n()
    i18n.addResourceBundle(
      'zh-CN',
      ADMIN_UI_NAMESPACE,
      { members: { source: SOURCE_LABELS } },
      true,
      true,
    )
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [], next_cursor: '' }),
      listMembers: () =>
        Promise.resolve([
          member({ account: 'acc-admin', source: 'admin' }),
          member({ account: 'acc-initial', source: 'initial' }),
          member({ account: 'acc-invite', source: 'invite' }),
          member({ account: 'acc-jit', source: 'jit:acme-idp' }),
          member({ account: 'acc-import', source: 'import' }),
        ]),
      getAccount: ({ id }) =>
        Promise.resolve(accountFixture({ id, display_name: id })),
    })
    renderWithProviders(<InvitationsPage />, { operations, i18n })
    await pickTenant(user)

    expect(await screen.findByText(SOURCE_LABELS.admin)).toBeInTheDocument()
    expect(screen.getByText(SOURCE_LABELS.initial)).toBeInTheDocument()
    expect(screen.getByText(SOURCE_LABELS.invite)).toBeInTheDocument()
    expect(
      screen.getByText(fill(SOURCE_LABELS.jit, { provider: 'acme-idp' })),
    ).toBeInTheDocument()
    expect(screen.getByText('import')).toBeInTheDocument()
  })

  // Checks that the issued invitation panel renders its shown-once heading, hand-off line, expiry, separate risk line and delivery.
  it('shows the five-line one-time panel with the risk on its own line', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      listMembers: () => Promise.resolve([]),
    })
    renderWithProviders(
      <AdminInvitationLinkProvider
        invitationLink={(token) => `/invitations/${token}`}
      >
        <InvitationsPage />
      </AdminInvitationLinkProvider>,
      { operations },
    )
    await pickTenant(user)
    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'ada@example.com',
    )
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )
    const title = await screen.findByText(zhCN.invitations.issued.title)
    const panel = title.closest('[role="status"]') as HTMLElement
    expect(panel).not.toBeNull()
    expect(
      within(panel).getByText(
        fill(zhCN.invitations.issued.link, { email: 'ada@example.com' }),
      ),
    ).toBeInTheDocument()
    const expiresAtPrefix = zhCN.invitations.issued.expiresAt.slice(
      0,
      zhCN.invitations.issued.expiresAt.indexOf('{{time}}'),
    )
    expect(
      within(panel).getByText((content) =>
        content.startsWith(expiresAtPrefix),
      ),
    ).toBeInTheDocument()
    const risk = within(panel).getByText(zhCN.invitations.issued.risk)
    expect(risk.parentElement?.querySelector('svg')).not.toBeNull()
    expect(risk.parentElement).toHaveStyle({ display: 'flex' })
    expect(
      within(panel).getByText(zhCN.invitations.issued.delivery.not_configured),
    ).toBeInTheDocument()
  })

  // Checks that an address conflict marks the email field and returns focus to it instead of raising a banner.
  it('marks the email field and returns focus when an address conflict refuses the issue', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      issueInvitation: () =>
        Promise.reject({ status: 409, code: 'authn.invitation_pending' }),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    const emailInput = screen.getByLabelText(
      zhCN.invitations.issue.emailLabel,
    )
    await user.type(emailInput, 'ada@example.com')
    await user.click(
      screen.getByRole('button', { name: zhCN.invitations.issue.submit }),
    )
    expect(
      await screen.findByText(zhCN.errors.authn.invitation_pending),
    ).toBeInTheDocument()
    expect(emailInput).toHaveAttribute('aria-invalid', 'true')
    expect(emailInput).toHaveFocus()
  })

  // Checks that the platform member panel selects the manage, read or no-read role tier from can_manage and a 403 role read.
  it('derives the member panel role tier from the selected tenant role read', async () => {
    const user = userEvent.setup()
    const listMembers = () =>
      Promise.resolve([member({ display_name: 'Member One' })])

    const manageOperations = withTenant({
      listMembers,
      listTenantRoles: (tenant) =>
        Promise.resolve([{ ...tenantRole(tenant, 'admin'), can_manage: true }]),
    })
    const manageView = renderWithProviders(<InvitationsPage />, {
      operations: manageOperations,
    })
    await pickTenant(user)
    await screen.findByText('Member One')
    const managePanel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    await waitFor(() =>
      expect(
        within(managePanel).getByRole('combobox', {
          name: zhCN.members.panel.roleLabel,
        }),
      ).toBeEnabled(),
    )
    expect(
      within(managePanel).getByRole('button', {
        name: zhCN.members.panel.bind,
      }),
    ).toBeInTheDocument()
    manageView.unmount()

    const readOperations = withTenant({
      listMembers,
      listTenantRoles: (tenant) =>
        Promise.resolve([
          { ...tenantRole(tenant, 'admin'), can_manage: false },
        ]),
    })
    const readView = renderWithProviders(<InvitationsPage />, {
      operations: readOperations,
    })
    await pickTenant(user)
    await screen.findByText('Member One')
    const readPanel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    expect(
      await within(readPanel).findByText(zhCN.members.panel.rolesReadOnly),
    ).toBeInTheDocument()
    expect(
      within(readPanel).queryByRole('combobox', {
        name: zhCN.members.panel.roleLabel,
      }),
    ).toBeNull()
    readView.unmount()

    const rejectedOperations = withTenant({
      listMembers,
      listTenantRoles: () =>
        Promise.reject({ status: 403, code: 'authz.forbidden' }),
    })
    const rejectedView = renderWithProviders(<InvitationsPage />, {
      operations: rejectedOperations,
    })
    await pickTenant(user)
    await screen.findByText('Member One')
    const rejectedPanel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    expect(
      await within(rejectedPanel).findByText(zhCN.members.panel.rolesNoRead),
    ).toBeInTheDocument()
    expect(
      within(rejectedPanel).getByRole('heading', {
        name: zhCN.members.panel.rolesLabel,
      }),
    ).toBeInTheDocument()
    expect(
      within(rejectedPanel).queryByRole('button', {
        name: zhCN.members.panel.bind,
      }),
    ).toBeNull()
    rejectedView.unmount()
  })

  // Checks that a 403 role read keeps the platform member panel from reading account bindings.
  it('does not read account bindings when the role read is rejected', async () => {
    const user = userEvent.setup()
    const listAccountBindings = vi.fn(() => Promise.resolve([]))
    const operations = withTenant({
      listTenantRoles: () =>
        Promise.reject({ status: 403, code: 'authz.forbidden' }),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Member One' })]),
      listAccountBindings,
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('Member One')
    const panel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    expect(
      await within(panel).findByText(zhCN.members.panel.rolesNoRead),
    ).toBeInTheDocument()
    expect(listAccountBindings).not.toHaveBeenCalled()
  })

  // Checks that tenant mode fixes the member panel at the no-read role tier without reading or writing platform bindings.
  it('keeps the tenant mode member panel out of the platform bindings and roles', async () => {
    const user = userEvent.setup()
    const listAccountBindings = vi.fn(() => Promise.resolve([]))
    const bindRole = vi.fn(() => Promise.resolve())
    const unbindRole = vi.fn(() => Promise.resolve())
    const operations = withTenant({
      listTenantRoles: (tenant) =>
        Promise.resolve([{ ...tenantRole(tenant, 'admin'), can_manage: true }]),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Member One' })]),
      listAccountBindings,
      bindRole,
      unbindRole,
    })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations,
    })
    await screen.findByText('Member One')
    const panel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    expect(
      await within(panel).findByText(zhCN.members.panel.rolesNoRead),
    ).toBeInTheDocument()
    expect(
      within(panel).queryByRole('button', {
        name: zhCN.members.panel.bind,
      }),
    ).toBeNull()
    expect(listAccountBindings).not.toHaveBeenCalled()
    expect(bindRole).not.toHaveBeenCalled()
    expect(unbindRole).not.toHaveBeenCalled()
  })

  // Checks that the member panel shows the role loading placeholder while the tenant role read is pending.
  it('shows the member panel role loading while the tenant roles read is pending', async () => {
    const user = userEvent.setup()
    const roles = deferred<AdminTenantRole[]>()
    const listTenantRoles = vi.fn(() => roles.promise)
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Member One' })]),
      listTenantRoles,
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('Member One')
    const panel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    expect(
      within(panel).getByRole('status', {
        name: zhCN.members.panel.rolesLoading,
      }),
    ).toBeInTheDocument()
    expect(listTenantRoles).toHaveBeenCalledTimes(1)

    await act(async () => {
      roles.resolve([
        { ...tenantRole('acme', 'admin'), can_manage: true },
      ])
      await roles.promise
    })
    expect(
      await within(panel).findByText(zhCN.members.panel.rolesEmpty),
    ).toBeInTheDocument()
  })

  // Checks that a non-403 role read failure shows the error and retry in the member panel and re-reads the tenant roles on retry.
  it('shows the member panel role read failure and re-reads the tenant roles on retry', async () => {
    const user = userEvent.setup()
    let attempts = 0
    const listTenantRoles = vi.fn(() => {
      attempts += 1
      return attempts === 1
        ? Promise.reject({ status: 500, code: 'client.http.500' })
        : Promise.resolve([
            { ...tenantRole('acme', 'admin'), can_manage: true },
          ])
    })
    const operations = withTenant({
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Member One' })]),
      listTenantRoles,
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('Member One')
    const panel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    expect(
      await within(panel).findByText(zhCN.members.panel.rolesErrorTitle),
    ).toBeInTheDocument()
    expect(
      within(panel).getByText(zhCN.members.panel.rolesErrorDescription),
    ).toBeInTheDocument()
    expect(listTenantRoles).toHaveBeenCalledTimes(1)

    await user.click(
      within(panel).getByRole('button', {
        name: zhCN.members.panel.rolesRetry,
      }),
    )
    await waitForCondition(() =>
      expect(listTenantRoles.mock.calls.length).toBeGreaterThanOrEqual(2),
    )
    await waitFor(() =>
      expect(
        within(panel).getByRole('combobox', {
          name: zhCN.members.panel.roleLabel,
        }),
      ).toBeEnabled(),
    )
  })

  // Checks that the caller's own tenant-admin binding is pre-disabled with its reason in the platform member panel.
  it("disables unbinding the caller's own tenant-admin binding in the member panel", async () => {
    const user = userEvent.setup()
    const session = createStepUpSession({
      ...AUTHENTICATED_SNAPSHOT,
      principal:
        AUTHENTICATED_SNAPSHOT.principal === null
          ? null
          : { ...AUTHENTICATED_SNAPSHOT.principal, account_id: 'acc-1' },
    })
    attachSession(session)
    const operations = withTenant({
      listTenantRoles: (tenant) =>
        Promise.resolve([
          { ...tenantRole(tenant, 'tenant-admin'), can_manage: true },
        ]),
      listMembers: () =>
        Promise.resolve([member({ display_name: 'Operator' })]),
      listAccountBindings: () =>
        Promise.resolve([
          {
            tenant: 'acme',
            account: 'acc-1',
            role: 'tenant-admin',
            granted_at: '2026-10-15T12:00:00Z',
          },
        ]),
    })
    renderWithProviders(<InvitationsPage />, { operations, session })
    await pickTenant(user)
    await screen.findByText('Operator')
    const panel = await openMemberPanel(user, {
      display_name: 'Operator',
      username: 'ada',
    })
    const unbind = await within(panel).findByRole('button', {
      name: zhCN.members.panel.unbind,
    })
    expect(unbind).toHaveAttribute('aria-disabled', 'true')
    expect(unbind).toHaveAccessibleDescription(
      zhCN.members.panel.cannotUnbindOwnAdmin,
    )
  })

  // Checks that tenant mode with the member panel open issues no /api/v1/system request.
  it('issues no platform system request in tenant mode with the member panel open', async () => {
    const user = userEvent.setup()
    const calls = bindAdminRequest((call) => {
      if (
        call.method === 'GET' &&
        call.path === '/api/v1/tenants/acme/invitations'
      ) {
        return { invitations: [], next_cursor: '' }
      }
      if (
        call.method === 'GET' &&
        call.path === '/api/v1/tenants/acme/members'
      ) {
        return {
          members: [member({ display_name: 'Member One' })],
          next_cursor: '',
        }
      }
      if (call.method === 'GET' && call.path === '/api/v1/tenants/acme/roles') {
        return { roles: [] }
      }
      throw new Error(`unexpected request: ${call.method} ${call.path}`)
    })
    renderWithProviders(<InvitationsPage tenant="acme" tenantMode />, {
      operations: adminOperations,
    })
    await screen.findByText('Member One')
    const panel = await openMemberPanel(user, {
      display_name: 'Member One',
      username: 'ada',
    })
    expect(
      await within(panel).findByText(zhCN.members.panel.rolesNoRead),
    ).toBeInTheDocument()
    expect(
      calls
        .filter((call) => call.path.startsWith('/api/v1/system'))
        .map((call) => call.path),
    ).toEqual([])
  })

  // Checks that the platform members and invitations page has no axe violations.
  it('has no axe violations', async () => {
    const user = userEvent.setup()
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({ invitations: [invitation()], next_cursor: '' }),
      listMembers: () => Promise.resolve([member()]),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await expectNoAxeViolations()
  })
})

describe('InvitationsPage write controls stay focusable', () => {
  // Checks that the issue control stays focused and busy while the invitation is sent.
  it('keeps the issue control focused and busy while the invitation is sent', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const operations = withTenant({
      issueInvitation: () =>
        pending.promise.then(() => issuedInvitationFixture()),
    })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )
    const submit = screen.getByRole('button', {
      name: zhCN.invitations.issue.submit,
    })
    await user.click(submit)

    expect(submit).toHaveFocus()
    expect(submit).toHaveAttribute('aria-busy', 'true')
    expect(submit).toHaveAttribute('aria-disabled', 'true')

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
    await waitForCondition(() =>
      expect(submit).not.toHaveAttribute('aria-busy', 'true'),
    )
    expect(submit).toHaveFocus()
  })

  // Checks that an issue control without an address stays focusable and describes the missing address.
  it('keeps the issue control focusable and names the missing address', async () => {
    const user = userEvent.setup()
    const issueInvitation = vi.fn(() =>
      Promise.resolve(issuedInvitationFixture()),
    )
    renderWithProviders(<InvitationsPage />, {
      operations: withTenant({ issueInvitation }),
    })
    await pickTenant(user)
    const submit = screen.getByRole('button', {
      name: zhCN.invitations.issue.submit,
    })

    expect(submit).toHaveAttribute('aria-disabled', 'true')
    expect(submit).toHaveAccessibleDescription(
      zhCN.invitations.issue.emailRequired,
    )

    submit.focus()
    fireEvent.click(submit)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(submit).toHaveFocus()
    expect(issueInvitation).not.toHaveBeenCalled()
  })

  // Checks that the direct-add control stays focused and busy while the membership is saved.
  it('keeps the member write control focused and busy while the membership is saved', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const operations = withTenant({ writeMember: () => pending.promise })
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await chooseAccount(
      user,
      zhCN.members.add.accountLabel,
      'Ada',
      'Ada (ada)',
    )
    const submit = screen.getByRole('button', {
      name: zhCN.members.add.submit,
    })
    await user.click(submit)

    expect(submit).toHaveFocus()
    expect(submit).toHaveAttribute('aria-busy', 'true')

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
    await waitForCondition(() =>
      expect(submit).not.toHaveAttribute('aria-busy', 'true'),
    )
    expect(submit).toHaveFocus()
  })

  // Checks that the direct-add control without an account stays focusable and describes choosing an account.
  it('keeps the member write control focusable while no account is chosen', async () => {
    const user = userEvent.setup()
    const writeMember = vi.fn(() => Promise.resolve())
    renderWithProviders(<InvitationsPage />, {
      operations: withTenant({ writeMember }),
    })
    await pickTenant(user)
    const submit = screen.getByRole('button', {
      name: zhCN.members.add.submit,
    })

    expect(submit).toHaveAttribute('aria-disabled', 'true')
    expect(submit).toHaveAccessibleDescription(
      zhCN.members.add.accountRequired,
    )

    submit.focus()
    fireEvent.click(submit)
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    expect(submit).toHaveFocus()
    expect(writeMember).not.toHaveBeenCalled()
  })

})

describe('InvitationsPage write attribution', () => {
  it('marks the issue control unavailable, not busy, while a resend is in flight', async () => {
    const user = userEvent.setup()
    const pending = deferred<void>()
    const issueInvitation = vi.fn(() =>
      Promise.resolve(issuedInvitationFixture()),
    )
    const operations = withTenant({
      listInvitations: () =>
        Promise.resolve({
          invitations: [invitation()],
          next_cursor: '',
        }),
      resendInvitation: () =>
        pending.promise.then(() => issuedInvitationFixture()),
      issueInvitation,
    })
    enableThemeExitDuration()
    renderWithProviders(<InvitationsPage />, { operations })
    await pickTenant(user)
    await screen.findByText('ada@example.com')
    await user.type(
      screen.getByLabelText(zhCN.invitations.issue.emailLabel),
      'new@example.com',
    )

    await chooseInvitationAction(
      user,
      'ada@example.com',
      zhCN.invitations.resend,
    )
    await user.click(
      await screen.findByRole('button', {
        name: zhCN.invitations.resendConfirm,
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const issue = screen.getByRole('button', {
      name: zhCN.invitations.issue.submit,
    })
    expect(issue).toHaveAttribute('aria-disabled', 'true')
    expect(issue).not.toHaveAttribute('aria-busy')
    fireEvent.click(issue)
    issue.focus()
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    await act(async () => {
      await Promise.resolve()
    })
    expect(issueInvitation).not.toHaveBeenCalled()

    await act(async () => {
      pending.resolve()
      await pending.promise
    })
  })

})
