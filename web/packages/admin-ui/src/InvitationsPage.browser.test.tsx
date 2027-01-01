import { afterEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { InvitationsPage } from './InvitationsPage.js'
import { OrganizationAdminProvider } from './OrganizationAdminProvider.js'
import { OrganizationMembersPage } from './OrganizationMembersPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  createAdminOperations,
  makeAdminBackend,
  tenantFixture,
} from '../test-utils/operations.js'
import { expectNoHorizontalOverflow } from '../test-utils/browser-overflow.js'
import {
  expectLabelsOnOutline,
  expectStackedFilterRow,
} from '../test-utils/filter-row.js'
import { clearTenant, seedTenant } from '../test-utils/tenant-url.js'
import type { AdminInvitation, AdminMember } from './operations.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const FLOOR_WIDTHS = [600, 900, 1200] as const

const TENANTS = [tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' })]

const INVITATIONS: readonly AdminInvitation[] = [
  {
    id: 'inv-1',
    tenant: 'acme',
    email: 'ada.lovelace@example.com',
    status: 'pending',
    state: 'pending',
    invited_by: 'staff-1',
    expires_at: '2099-01-01T00:00:00Z',
    accepted_at: null,
    revoked_at: null,
    last_sent_at: '2026-10-15T12:00:00Z',
    send_count: 1,
    created_at: '2026-10-15T12:00:00Z',
  },
]

const MEMBERS: readonly AdminMember[] = [
  {
    account: 'account-identifier-with-a-long-value-0001',
    tenant: 'acme',
    active: true,
    display_name: 'Member With A Long Display Name',
    username: 'ada',
    sso_exempt: false,
    source: 'direct',
    roles: [],
    joined_at: '2026-10-15T12:00:00Z',
  },
]

afterEach(clearTenant)

describe('InvitationsPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the invitation and member tables inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      seedTenant('acme')

      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
          listInvitations: () =>
            Promise.resolve({
              invitations: [...INVITATIONS],
              next_cursor: '',
            }),
          listMembers: () => Promise.resolve(MEMBERS),
        }),
      )
      renderWithProviders(<InvitationsPage />, { operations, language: 'en-US' })

      await screen.findByText('ada.lovelace@example.com')
      await expectNoHorizontalOverflow()
    })
  }
})

function memberTableOf(): HTMLElement {
  const card = screen
    .getByRole('heading', { name: enUS.members.title })
    .closest('section')
  if (card === null) {
    throw new Error('the member card was not rendered')
  }
  return within(card).getByRole('table')
}

function memberHeadersOf(table: HTMLElement): readonly string[] {
  return Array.from(table.querySelectorAll('thead th')).map(
    (cell) => cell.textContent?.trim() ?? '',
  )
}

describe('InvitationsPage member table parity in Chromium', () => {
  // Checks that the platform and organization pages render the member table with the same columns and width at 1512x982.
  it('renders the same member table width and columns as the organization page at 1512x982', async () => {
    await page.viewport(1512, 982)
    seedTenant('acme')
    const backend = makeAdminBackend({
      listTenants: () => Promise.resolve(TENANTS),
      listInvitations: () =>
        Promise.resolve({ invitations: [...INVITATIONS], next_cursor: '' }),
      listMembers: () =>
        Promise.resolve({ members: [...MEMBERS], next_cursor: '' }),
    })

    const platform = renderWithProviders(<InvitationsPage />, {
      operations: createAdminOperations(backend),
      language: 'en-US',
    })
    await screen.findByText('ada.lovelace@example.com')
    const platformTable = memberTableOf()
    const platformHeaders = memberHeadersOf(platformTable)
    const platformWidth = platformTable.getBoundingClientRect().width
    const memberCard = screen
      .getByRole('heading', { name: enUS.members.title })
      .closest('section') as HTMLElement
    const addTitle = within(memberCard).getByRole('heading', {
      name: enUS.members.add.title,
    })
    expect(
      platformTable.compareDocumentPosition(addTitle) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    const tableRect = platformTable.getBoundingClientRect()
    const addRect = addTitle.getBoundingClientRect()
    const searchRect = within(memberCard)
      .getByRole('textbox', { name: enUS.members.search.label })
      .getBoundingClientRect()
    expect(addRect.top).toBeGreaterThanOrEqual(tableRect.bottom)
    expect(searchRect.bottom).toBeLessThanOrEqual(tableRect.top)
    platform.unmount()

    renderWithProviders(
      <OrganizationAdminProvider
        tenant="acme"
        operations={createAdminOperations(backend)}
        hasFeature={() => true}
      >
        <OrganizationMembersPage tenant="acme" />
      </OrganizationAdminProvider>,
      { language: 'en-US' },
    )
    await screen.findAllByText('Member With A Long Display Name')
    const organizationTable = memberTableOf()
    expect(platformHeaders).toEqual(memberHeadersOf(organizationTable))
    expect(
      Math.abs(platformWidth - organizationTable.getBoundingClientRect().width),
    ).toBeLessThanOrEqual(1)
  })

  // Checks that the platform members and invitations page stays inside a 390x844 viewport without horizontal overflow.
  it('keeps the page inside a 390x844 viewport', async () => {
    await page.viewport(390, 844)
    seedTenant('acme')

    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
        listInvitations: () =>
          Promise.resolve({ invitations: [...INVITATIONS], next_cursor: '' }),
        listMembers: () =>
          Promise.resolve({ members: [...MEMBERS], next_cursor: '' }),
      }),
    )
    renderWithProviders(<InvitationsPage />, { operations, language: 'en-US' })

    await screen.findByText('ada.lovelace@example.com')
    await expectNoHorizontalOverflow()
  })
})

describe('InvitationsPage filter rows in Chromium', () => {
  // Checks that the member filter, the direct-add form, the issue form and the record filter each give every field a full line, with the action below, at 390x844.
  it('stacks the member filter, the inline forms and the record filter at 390x844', async () => {
    await page.viewport(390, 844)
    seedTenant('acme')

    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
        listInvitations: () =>
          Promise.resolve({ invitations: [...INVITATIONS], next_cursor: '' }),
        listMembers: () =>
          Promise.resolve({ members: [...MEMBERS], next_cursor: '' }),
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
      }),
    )
    renderWithProviders(<InvitationsPage />, { operations, language: 'en-US' })

    await screen.findByText('ada.lovelace@example.com')
    await screen.findByLabelText(enUS.invitations.issue.roleLabel)
    await document.fonts.ready
    const memberFilter = [
      enUS.members.search.label,
      enUS.members.filter.roleLabel,
    ]
    const issueForm = [
      enUS.invitations.issue.emailLabel,
      enUS.invitations.issue.quickLabel,
      enUS.invitations.issue.roleLabel,
    ]
    expectStackedFilterRow(memberFilter)
    expectStackedFilterRow(
      [enUS.members.add.accountLabel],
      screen.getByRole('button', { name: enUS.members.add.submit }),
    )
    expectStackedFilterRow(
      issueForm,
      screen.getByRole('button', { name: enUS.invitations.issue.submit }),
    )
    expectStackedFilterRow([enUS.invitations.filter.label])
    expectLabelsOnOutline([...memberFilter, ...issueForm])
  })
})

describe('InvitationsPage select focus in Chromium', () => {
  it('returns focus to the lifetime select after an option is chosen', async () => {
    await page.viewport(1200, 900)
    seedTenant('acme')

    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
        listInvitations: () =>
          Promise.resolve({
            invitations: [...INVITATIONS],
            next_cursor: '',
          }),
        listMembers: () => Promise.resolve(MEMBERS),
      }),
    )
    renderWithProviders(<InvitationsPage />, { operations, language: 'en-US' })

    await screen.findByText('ada.lovelace@example.com')
    const lifetime = screen.getByLabelText(enUS.invitations.issue.quickLabel)
    lifetime.focus()
    await userEvent.keyboard('{Enter}')
    await screen.findByRole('option', { name: enUS.invitations.issue.oneDay })
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(lifetime).toHaveFocus())
  })
})
