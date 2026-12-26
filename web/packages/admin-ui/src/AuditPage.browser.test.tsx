import { describe, expect, it } from 'vitest'
import {
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { enUS as muiEnUS } from '@mui/material/locale'
import { AuditPage } from './AuditPage.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  recordFixture,
} from '../test-utils/operations.js'
import { expectNoHorizontalOverflow } from '../test-utils/browser-overflow.js'
import { adminUiResources } from './resources.js'
import type { AdminAuditRecord } from './operations.js'
import enUS from './locales/en-US.json' with { type: 'json' }

const PAGER = muiEnUS.components?.MuiTablePagination?.defaultProps
// MUI's en-US localization sets no label of its own, so the stock English one applies.
const PREVIOUS_PAGE_LABEL =
  PAGER?.getItemAriaLabel?.('previous') ?? 'Go to previous page'
const NEXT_PAGE_LABEL = PAGER?.getItemAriaLabel?.('next') ?? 'Go to next page'

const FLOOR_WIDTHS = [600, 900, 1200] as const

const AUDIT = (
  adminUiResources['en-US'] as unknown as {
    readonly audit: {
      readonly column: {
        readonly actor: string
        readonly outcome: string
      }
    }
  }
).audit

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

describe('AuditPage horizontal overflow in Chromium', () => {
  for (const width of FLOOR_WIDTHS) {
    it(`keeps the audit table inside a ${width}px viewport`, async () => {
      await page.viewport(width, 900)
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () =>
            Promise.resolve({ entries: [...RECORDS], next: '' }),
          getAccount: () =>
            Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
        }),
      )
      renderWithProviders(<AuditPage />, { operations, language: 'en-US' })

      await screen.findAllByText('Ada Lovelace')
      await expectNoHorizontalOverflow()
    })
  }
})

async function renderAuditAt(width: number) {
  await page.viewport(width, 900)
  const operations = createAdminOperations(
    makeAdminBackend({
      listRecords: () =>
        Promise.resolve({ entries: [...RECORDS], next: '' }),
      getAccount: () =>
        Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
    }),
  )
  renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
  await screen.findAllByText('Ada Lovelace')
}

function failedTagIn(actionText: string): HTMLElement | null {
  const cell = screen.getByText(actionText).closest('td') as HTMLElement
  return within(cell).queryByText('denied')
}

describe('AuditPage column priorities in Chromium', () => {
  for (const width of [1184, 390] as const) {
    it(`keeps the object line under the action visible at ${width}px`, async () => {
      await renderAuditAt(width)

      const object = screen.getByText(RECORDS[0]!.object)
      expect(object).toBeVisible()
      const actionCell = screen
        .getByText('authn.account.identity.add')
        .closest('td') as HTMLElement
      expect(actionCell.contains(object)).toBe(true)
      expect(
        screen.queryByRole('columnheader', { name: /object/i }),
      ).toBeNull()
    })
  }

  it('keeps the actor and the outcome columns at 1184px and writes no repeated tag in the action cell', async () => {
    await renderAuditAt(1184)

    const table = document.querySelector('.MuiTableContainer-root')
    expect(table).not.toBeNull()
    const containment = table!.parentElement as HTMLElement
    expect(containment.clientWidth).toBeGreaterThanOrEqual(900)
    expect(containment.clientWidth).toBeLessThan(1200)

    const outcomeHeader = screen.getByText(AUDIT.column.outcome)
    const actorHeader = screen.getByText(AUDIT.column.actor)
    expect(outcomeHeader).toBeVisible()
    expect(actorHeader).toBeVisible()

    const repeated = failedTagIn('tenant.membership.remove')
    expect(repeated).not.toBeNull()
    expect(repeated!.checkVisibility()).toBe(false)
    const visibleTags = screen
      .getAllByText('denied')
      .filter((node) => node.checkVisibility())
    expect(visibleTags).toHaveLength(1)
    expect(visibleTags[0]!.closest('td')).not.toBe(
      repeated!.closest('td'),
    )
  })

  it('writes the failed outcome tag into the action cell when the container is narrower than 600px', async () => {
    await renderAuditAt(390)

    const outcomeHeader = screen.getByText(AUDIT.column.outcome)
    expect(outcomeHeader).not.toBeVisible()
    const repeated = failedTagIn('tenant.membership.remove')
    expect(repeated).not.toBeNull()
    expect(repeated).toBeVisible()
    const okCell = screen
      .getByText('authn.account.identity.add')
      .closest('td') as HTMLElement
    expect(within(okCell).queryByText('allowed')).toBeNull()
    await expectNoHorizontalOverflow()
  })
})

describe('AuditPage filter bar layout in Chromium', () => {
  it('lays the five fields out in a grid and keeps reset and apply together at the right at 1512px', async () => {
    await renderAuditAt(1512)
    const fields = [
      enUS.audit.filters.since,
      enUS.audit.filters.until,
      enUS.audit.filters.action,
      enUS.audit.filters.outcome,
      enUS.audit.filters.actor,
    ].map((label) => screen.getByLabelText(label).getBoundingClientRect())
    const tops = new Set(fields.map((rect) => Math.round(rect.top)))
    expect(tops.size).toBeLessThan(fields.length)
    const apply = screen
      .getByRole('button', { name: enUS.audit.filters.apply })
      .getBoundingClientRect()
    const reset = screen
      .getByRole('button', { name: enUS.audit.filters.reset })
      .getBoundingClientRect()
    expect(reset.right).toBeLessThanOrEqual(apply.left)
    expect(reset.top).toBe(apply.top)
    const group = screen
      .getByRole('group', { name: enUS.audit.filters.label })
      .getBoundingClientRect()
    expect(group.right - apply.right).toBeLessThan(32)
    await expectNoHorizontalOverflow()
  })

  it('collapses the filter bar to one column at 390px without widening the page', async () => {
    await renderAuditAt(390)
    const lefts = [
      enUS.audit.filters.since,
      enUS.audit.filters.until,
      enUS.audit.filters.action,
      enUS.audit.filters.outcome,
      enUS.audit.filters.actor,
    ].map((label) =>
      Math.round(screen.getByLabelText(label).getBoundingClientRect().left),
    )
    expect(new Set(lefts).size).toBe(1)
    await expectNoHorizontalOverflow()
  })
})

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => resolve())
  })
}

describe('AuditPage focus in Chromium', () => {
  it('keeps focus on the export control while an export runs and after it settles', async () => {
    await page.viewport(1200, 900)
    let resolveExport!: (blob: Blob) => void
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve({ entries: [...RECORDS], next: '' }),
        getAccount: () =>
          Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
        exportRecords: () =>
          new Promise<Blob>((resolve) => {
            resolveExport = resolve
          }),
      }),
    )
    renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
    await screen.findAllByText('Ada Lovelace')

    const control = screen.getByRole('button', {
      name: enUS.audit.export.label,
    })
    const user = userEvent.setup()
    await user.click(control)
    await waitFor(() => {
      expect(within(control).getByRole('progressbar')).toBeInTheDocument()
    })
    expect(control).toHaveAttribute('aria-disabled', 'true')
    await nextFrame()
    expect(control).toHaveFocus()

    resolveExport(new Blob(['{"id":"1"}\n{"id":"2"}\n']))
    await waitFor(() => {
      expect(control).not.toHaveAttribute('aria-busy')
    })
    expect(control).toHaveFocus()
    expect(await screen.findByText(/^Exported 2 records to /)).toBeVisible()
    expect(control).toHaveFocus()
  })

  it('keeps the export control reachable and unavailable while drafts are unapplied', async () => {
    await page.viewport(1200, 900)
    let calls = 0
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve({ entries: [...RECORDS], next: '' }),
        getAccount: () =>
          Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
        exportRecords: () => {
          calls += 1
          return Promise.resolve(new Blob([]))
        },
      }),
    )
    renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
    await screen.findAllByText('Ada Lovelace')

    const control = screen.getByRole('button', {
      name: enUS.audit.export.label,
    })
    fireEvent.change(screen.getByLabelText(enUS.audit.filters.since), {
      target: { value: '2026-10-15T09:30' },
    })
    await waitFor(() => {
      expect(control).toHaveAttribute('aria-disabled', 'true')
    })
    control.focus()
    expect(control).toHaveFocus()

    const user = userEvent.setup()
    await user.keyboard('{Enter}')
    await user.keyboard(' ')
    await user.click(control)
    await nextFrame()
    expect(calls).toBe(0)
    expect(control).toHaveFocus()
  })

  it('moves focus to the filter field group when Clear filters unmounts with the empty state', async () => {
    await page.viewport(1200, 900)
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) =>
          Promise.resolve(
            params?.outcome === undefined
              ? { entries: [...RECORDS], next: '' }
              : { entries: [], next: '' },
          ),
        getAccount: () =>
          Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
      }),
    )
    renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
    await screen.findAllByText('Ada Lovelace')

    const user = userEvent.setup()
    await user.type(screen.getByLabelText(enUS.audit.filters.outcome), 'failed')
    await user.click(
      screen.getByRole('button', { name: enUS.audit.filters.apply }),
    )
    const clear = await screen.findByRole('button', {
      name: enUS.audit.emptyFiltered.clear,
    })
    clear.focus()
    expect(clear).toHaveFocus()

    await user.keyboard('{Enter}')
    await screen.findAllByText('Ada Lovelace')
    await nextFrame()
    expect(clear).not.toBeInTheDocument()
    expect(document.activeElement).toBe(
      screen.getByRole('group', { name: enUS.audit.filters.label }),
    )
  })

  it('keeps the previous control reachable on the first page and focus on the next control at the last', async () => {
    await page.viewport(1200, 900)
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: (params) =>
          Promise.resolve(
            params?.cursor === 'c1'
              ? { entries: [RECORDS[1]!], next: '' }
              : { entries: [RECORDS[0]!], next: 'c1' },
          ),
        getAccount: () =>
          Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
      }),
    )
    renderWithProviders(<AuditPage />, { operations, language: 'en-US' })
    await screen.findAllByText('Ada Lovelace')

    const prev = screen.getByRole('button', {
      name: PREVIOUS_PAGE_LABEL,
    })
    const next = screen.getByRole('button', {
      name: NEXT_PAGE_LABEL,
    })
    expect(prev).toHaveAttribute('aria-disabled', 'true')
    expect(prev).not.toHaveAttribute('aria-describedby')
    prev.focus()
    expect(prev).toHaveFocus()

    const user = userEvent.setup()
    await user.click(next)
    await waitFor(() => {
      expect(next).toHaveAttribute('aria-disabled', 'true')
    })
    await nextFrame()
    expect(next).toHaveFocus()
    expect(prev).not.toHaveAttribute('aria-disabled', 'true')
  })
})
