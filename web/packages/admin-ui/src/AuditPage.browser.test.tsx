import { describe, expect, it, vi } from 'vitest'
import {
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import { enUS as muiEnUS } from '@mui/material/locale'
import type { AuditAdminVocabulary } from '@speed/api-sdk'
import { AuditPage } from './AuditPage.js'
import { AdminShell } from './AdminShell.js'
import { renderWithProviders } from '../test-utils/render.js'
import {
  accountFixture,
  createAdminOperations,
  makeAdminBackend,
  recordFixture,
} from '../test-utils/operations.js'
import type { AdminBackend } from '../test-utils/operations.js'
import {
  expectNoHorizontalOverflow,
  expectPagerInside,
} from '../test-utils/browser-overflow.js'
import { chipsIn } from '../test-utils/audit.js'
import {
  expectInputsOnOneLine,
  expectLabelsOnOutline,
} from '../test-utils/filter-row.js'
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

// Fixed settle instant: in Pacific/Chatham it renders as Oct 28, 2026,
// 12:45:00 PM GMT+13:45. The GMT+13:45 label is nine characters, the maximum
// length en-US short-offset zone names reach, and the day and hour both have
// two digits. Pinning the instant keeps the refresh status at a stable width
// whichever day the case runs.
const FIXED_UPDATE_TIME = new Date('2026-10-27T23:00:00Z').getTime()
const FIXED_REFRESH_STATUS = 'Updated Oct 28, 2026, 12:45:00 PM GMT+13:45'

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

  it('keeps the refresh status and button inside a 390px console shell', async () => {
    await page.viewport(390, 844)
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve({ entries: [...RECORDS], next: '' }),
        getAccount: () =>
          Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
      }),
    )
    const clock = vi.spyOn(Date, 'now').mockReturnValue(FIXED_UPDATE_TIME)
    try {
      renderWithProviders(
        <AdminShell
          routes={[
            {
              path: '/admin/audit',
              view: () => <AuditPage />,
              label: enUS.audit.title,
            },
          ]}
          hasFeature={() => true}
        >
          <AuditPage />
        </AdminShell>,
        { operations, language: 'en-US', timeZone: 'Pacific/Chatham' },
      )

      await screen.findAllByText('Ada Lovelace')
      expect(await screen.findByText(FIXED_REFRESH_STATUS)).toBeVisible()
      const refresh = screen.getByRole('button', {
        name: enUS.common.refresh,
      })
      expect(refresh).toBeVisible()
      expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
        document.documentElement.clientWidth,
      )
      const actionRow = refresh.closest<HTMLElement>('[data-action-row]')
      expect(actionRow).not.toBeNull()
      expect(actionRow!.getBoundingClientRect().right).toBeLessThanOrEqual(
        document.documentElement.clientWidth,
      )
    } finally {
      clock.mockRestore()
    }
  })
})

async function renderAuditAt(
  width: number,
  overrides: Partial<AdminBackend> = {},
) {
  await page.viewport(width, 900)
  const operations = createAdminOperations(
    makeAdminBackend({
      listRecords: () =>
        Promise.resolve({ entries: [...RECORDS], next: '' }),
      getAccount: () =>
        Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
      ...overrides,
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
      Math.round(
        screen
          .getByLabelText(label)
          .closest('.MuiFormControl-root')!
          .getBoundingClientRect().left,
      ),
    )
    expect(new Set(lefts).size).toBe(1)
    await expectNoHorizontalOverflow()
  })

  it('keeps the five fields on one line with their labels on the outline in a 1512×982 console shell', async () => {
    await page.viewport(1512, 982)
    const operations = createAdminOperations(
      makeAdminBackend({
        listRecords: () =>
          Promise.resolve({ entries: [...RECORDS], next: '' }),
        getAccount: () =>
          Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
      }),
    )
    renderWithProviders(
      <AdminShell
        routes={[
          {
            path: '/admin/audit',
            view: () => <AuditPage />,
            label: enUS.audit.title,
          },
        ]}
        hasFeature={() => true}
      >
        <AuditPage />
      </AdminShell>,
      { operations, language: 'en-US' },
    )
    await screen.findAllByText('Ada Lovelace')
    await document.fonts.ready
    expectInputsOnOneLine([
      enUS.audit.filters.since,
      enUS.audit.filters.until,
      enUS.audit.filters.action,
      enUS.audit.filters.outcome,
      enUS.audit.filters.actor,
    ])
    expectLabelsOnOutline([
      enUS.audit.filters.action,
      enUS.audit.filters.outcome,
      enUS.audit.filters.actor,
    ])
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

const LONG_ACTION = 'db.update.with.a.very.long.recorded.action.name'
const LONG_TITLE = 'Update database'
const VOCABULARY: AuditAdminVocabulary = {
  actions: [
    { name: LONG_ACTION, title: LONG_TITLE, aliases: ['update.long'] },
    { name: 'settings.set', title: 'Change settings', aliases: [] },
    { name: 'authn.login', title: '', aliases: [] },
  ],
  outcomes: [
    { name: 'denied', title: '', kind: 'failure', aliases: [] },
    { name: 'failed', title: '', kind: 'failure', aliases: ['failure'] },
    { name: 'success', title: '', kind: 'success', aliases: ['ok'] },
  ],
}

const LONG_RECORD = recordFixture({
  id: 'long-action-record',
  action: LONG_ACTION,
  object: 'account/account-identifier-with-a-long-value-0001',
})

describe('AuditPage vocabulary layout in Chromium', () => {
  // The action line asks for the primary cap; at 1184px the table hands its
  // column enough to show the recorded value whole.
  for (const { width, truncated } of [
    { width: 390, truncated: true },
    { width: 1184, truncated: false },
  ] as const) {
    const name = truncated
      ? `keeps the readable action title whole and truncates the recorded value first at ${width}px`
      : `shows the readable action title and the whole recorded value at ${width}px, where the table has room`
    it(name, async () => {
      await renderAuditAt(width, {
        listRecords: () =>
          Promise.resolve({ entries: [LONG_RECORD], next: '' }),
        getVocabulary: () => Promise.resolve(VOCABULARY),
      })
      await screen.findByText(LONG_TITLE)
      const raw = screen.getByText(LONG_ACTION)
      const line = raw.parentElement as HTMLElement
      const titleNode = Array.from(line.childNodes).find(
        (node) =>
          node.nodeType === Node.TEXT_NODE &&
          (node.textContent ?? '').includes(LONG_TITLE),
      )
      expect(titleNode).toBeDefined()
      const range = document.createRange()
      if (titleNode !== undefined) {
        range.selectNodeContents(titleNode)
      }
      const titleRect = range.getBoundingClientRect()
      const lineRect = line.getBoundingClientRect()
      expect(titleRect.width).toBeGreaterThan(0)
      expect(titleRect.right).toBeLessThanOrEqual(lineRect.right + 1)
      expect(line.scrollWidth > line.clientWidth).toBe(truncated)
      expect(raw).toBeVisible()
      await expectNoHorizontalOverflow()
    })
  }

  it('keeps the filter bar in one column at 390px and wraps three selected chips inside it', async () => {
    await renderAuditAt(390, {
      getVocabulary: () => Promise.resolve(VOCABULARY),
    })
    const user = userEvent.setup()
    const actionLabel = enUS.audit.filters.action
    const input = screen.getByLabelText(actionLabel)
    for (const name of [
      `${LONG_TITLE} ${LONG_ACTION}`,
      'Change settings settings.set',
      'authn.login',
    ]) {
      await user.click(input)
      await user.click(await screen.findByRole('option', { name }))
    }
    expect(chipsIn(actionLabel)).toEqual([
      LONG_TITLE,
      'Change settings',
      'authn.login',
    ])
    const lefts = [
      enUS.audit.filters.since,
      enUS.audit.filters.until,
      enUS.audit.filters.action,
      enUS.audit.filters.outcome,
      enUS.audit.filters.actor,
    ].map((label) =>
      Math.round(
        screen
          .getByLabelText(label)
          .closest('.MuiFormControl-root')!
          .getBoundingClientRect().left,
      ),
    )
    expect(new Set(lefts).size).toBe(1)
    const group = screen
      .getByRole('group', { name: enUS.audit.filters.label })
      .getBoundingClientRect()
    for (const chip of Array.from(
      document.querySelectorAll<HTMLElement>('.MuiChip-root'),
    )) {
      expect(chip.getBoundingClientRect().right).toBeLessThanOrEqual(
        group.right + 1,
      )
    }
    await expectNoHorizontalOverflow()
  })

  it('reaches the open dropdown options with the keyboard', async () => {
    await renderAuditAt(390, {
      getVocabulary: () => Promise.resolve(VOCABULARY),
    })
    const user = userEvent.setup()
    const input = screen.getByLabelText(enUS.audit.filters.action)
    await user.click(input)
    await user.keyboard('{ArrowDown}')
    expect(await screen.findAllByRole('option')).toHaveLength(3)
    await user.keyboard('{Enter}')
    expect(chipsIn(enUS.audit.filters.action)).toEqual([LONG_TITLE])
    await expectNoHorizontalOverflow()
  })

  it('aligns each dropdown option title and name to the option leading edge', async () => {
    await renderAuditAt(1184, {
      getVocabulary: () => Promise.resolve(VOCABULARY),
    })
    const user = userEvent.setup()
    await user.click(screen.getByLabelText(enUS.audit.filters.action))
    const options = await screen.findAllByRole('option')
    expect(options).toHaveLength(3)
    for (const option of options) {
      const style = getComputedStyle(option)
      expect(style.alignItems).toMatch(/^(?:flex|flow)-start$/)
      const optionLeft = option.getBoundingClientRect().left
      const contentLeft = optionLeft + Number.parseFloat(style.paddingLeft)
      const spans = Array.from(option.querySelectorAll('span'))
      expect(spans.length).toBeGreaterThan(0)
      for (const span of spans) {
        expect(span.getBoundingClientRect().left).toBeCloseTo(contentLeft, 1)
      }
    }
  })
})

describe('AuditPage pager containment in Chromium', () => {
  for (const language of ['en-US', 'zh-CN'] as const) {
    it(`keeps the pager inside its column at 390×844 in ${language}`, async () => {
      await page.viewport(390, 844)
      const operations = createAdminOperations(
        makeAdminBackend({
          listRecords: () =>
            Promise.resolve({ entries: [...RECORDS], next: '' }),
          getAccount: () =>
            Promise.resolve(accountFixture({ display_name: 'Ada Lovelace' })),
        }),
      )
      const { container } = renderWithProviders(<AuditPage />, {
        operations,
        language,
      })

      await screen.findAllByText('Ada Lovelace')
      await expectPagerInside((pager) => [
        pager.parentElement,
        container.firstElementChild as HTMLElement | null,
      ])
    })
  }
})
