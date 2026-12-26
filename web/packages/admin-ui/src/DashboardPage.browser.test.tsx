import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { page } from 'vitest/browser'
import type { AuditAdminVocabulary } from '@speed/api-sdk'
import { DashboardPage } from './DashboardPage.js'
import { AdminFeatureProvider } from './internal/features.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  recordFixture,
  tenantFixture,
} from '../test-utils/operations.js'
import { expectNoHorizontalOverflow } from '../test-utils/browser-overflow.js'
import { adminUiResources } from './resources.js'
import type { AdminAuditRecord } from './operations.js'

const FLOOR_WIDTHS = [600, 900, 1200] as const

const TENANTS = [
  tenantFixture({ name: 'acme', display_name: 'Acme', status: 'active' }),
  tenantFixture({ name: 'Beta', display_name: '', status: 'active' }),
  tenantFixture({ name: 'Old', display_name: '', status: 'disabled' }),
]

const DASHBOARD = (
  adminUiResources['en-US'] as unknown as {
    readonly dashboard: {
      readonly kpi: {
        readonly tenants: string
        readonly active: string
        readonly disabled: string
        readonly deleted: string
      }
      readonly recent: {
        readonly column: { readonly outcome: string }
      }
    }
  }
).dashboard

const RECORDS: readonly AdminAuditRecord[] = [
  recordFixture({
    id: 'record-identifier-with-a-long-value-0001',
    action: 'authn.account.identity.add',
    object: 'account/account-identifier-with-a-long-value-0001',
  }),
  recordFixture({
    id: 'record-identifier-with-a-long-value-0002',
    action: 'tenant.membership.remove',
    outcome: 'denied',
  }),
]

const VOCABULARY: AuditAdminVocabulary = {
  actions: [
    {
      name: 'authn.account.identity.add',
      title: 'Add an account sign-in identifier',
      aliases: [],
    },
    {
      name: 'tenant.membership.remove',
      title: 'Remove an organization member',
      aliases: [],
    },
  ],
  outcomes: [
    { name: 'denied', title: '', kind: 'failure', aliases: [] },
    { name: 'failed', title: '', kind: 'failure', aliases: ['failure'] },
    { name: 'success', title: '', kind: 'success', aliases: ['ok'] },
  ],
}

describe('DashboardPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the recent-activity table inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)

      const operations = createAdminOperations(
        makeAdminBackend({
          listTenants: () => Promise.resolve(TENANTS),
          listRecords: () =>
            Promise.resolve({ entries: [...RECORDS], next: '' }),
          getVocabulary: () => Promise.resolve(VOCABULARY),
          getAccount: () =>
            Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
        }),
      )
      renderWithProviders(
        <AdminFeatureProvider hasFeature={() => true}>
          <DashboardPage />
        </AdminFeatureProvider>,
        { operations, language: 'en-US' },
      )

      await screen.findAllByText('Ada Lovelace')
      await expectNoHorizontalOverflow()
    })
  }
})

const OVERVIEW_WIDTH = 768

const TRACK_TOLERANCE = 2

function distinctPositions(values: readonly number[]): number[] {
  const positions: number[] = []
  for (const value of values) {
    if (!positions.some((seen) => Math.abs(seen - value) <= TRACK_TOLERANCE)) {
      positions.push(value)
    }
  }
  return positions
}

function countOnTrack(
  values: readonly number[],
  track: number,
): number {
  return values.filter((value) => Math.abs(value - track) <= TRACK_TOLERANCE)
    .length
}

describe('DashboardPage overview at 768px in Chromium', () => {
  async function renderOverview() {
    await page.viewport(OVERVIEW_WIDTH, 900)
    const operations = createAdminOperations(
      makeAdminBackend({
        listTenants: () => Promise.resolve(TENANTS),
        listRecords: () =>
          Promise.resolve({ entries: [...RECORDS], next: '' }),
        getVocabulary: () => Promise.resolve(VOCABULARY),
        getAccount: () =>
          Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
      }),
    )
    renderWithProviders(
      <AdminFeatureProvider hasFeature={() => true}>
        <DashboardPage />
      </AdminFeatureProvider>,
      { operations, language: 'en-US' },
    )
    await screen.findAllByText('denied')
    await screen.findByText(DASHBOARD.kpi.tenants)
  }

  it('lays the four KPI cards out as 2x2', async () => {
    await renderOverview()

    const cards = (
      [
        DASHBOARD.kpi.tenants,
        DASHBOARD.kpi.active,
        DASHBOARD.kpi.disabled,
        DASHBOARD.kpi.deleted,
      ] as const
    ).map((label) => {
      const card = screen.getByText(label).closest('li')
      expect(card).not.toBeNull()
      return card as HTMLElement
    })

    const boxes = cards.map((card) => card.getBoundingClientRect())
    for (const box of boxes) {
      expect(box.width).toBeGreaterThan(0)
      expect(box.height).toBeGreaterThan(0)
    }

    const lefts = distinctPositions(boxes.map((box) => box.left))
    const tops = distinctPositions(boxes.map((box) => box.top))

    expect(lefts).toHaveLength(2)
    expect(tops).toHaveLength(2)
    for (const left of lefts) {
      expect(countOnTrack(boxes.map((box) => box.left), left)).toBe(2)
    }
    for (const top of tops) {
      expect(countOnTrack(boxes.map((box) => box.top), top)).toBe(2)
    }
  })

  it('keeps the recent activity outcome column and the object line under the action', async () => {
    await renderOverview()

    const outcomeHeader = screen.getByText(DASHBOARD.recent.column.outcome)

    expect(outcomeHeader).toBeVisible()
    expect(
      getComputedStyle(outcomeHeader.closest('th') as HTMLElement).display,
    ).toBe('table-cell')
    expect(
      screen.queryByRole('columnheader', { name: /object/i }),
    ).toBeNull()

    const object = screen.getByText(RECORDS[0]!.object)
    expect(object).toBeVisible()
    expect(
      screen
        .getByText(RECORDS[0]!.action)
        .closest('td')
        ?.contains(object),
    ).toBe(true)

    const visibleTags = screen
      .getAllByText('denied')
      .filter((node) => node.checkVisibility())
    expect(visibleTags).toHaveLength(1)
    expect(visibleTags[0]!.closest('td')).not.toBe(
      screen.getByText('tenant.membership.remove').closest('td'),
    )
    expect(screen.getByText('Remove an organization member')).toBeVisible()
    expect(screen.getByText('tenant.membership.remove')).toBeVisible()
    expect(
      screen.getByTitle(
        'Remove an organization member tenant.membership.remove',
      ),
    ).toBeInTheDocument()
    await expectNoHorizontalOverflow()
  })
})
