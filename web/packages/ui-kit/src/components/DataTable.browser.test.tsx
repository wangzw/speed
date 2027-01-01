import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { page } from 'vitest/browser'
import Box from '@mui/material/Box'
import { tableContainerClasses } from '@mui/material/TableContainer'
import {
  DataTable,
  LONG_TEXT_COLUMN_MAX_WIDTH,
  PRIMARY_COLUMN_MAX_WIDTH,
} from './DataTable.js'
import type { DataTableColumn } from './DataTable.js'
import { ActionButton } from './ActionRow.js'
import { renderWithProviders } from '../../test-utils/render.js'
import { parseRgba, sampleColors } from '../../test-utils/color.js'
import type { Rgb } from '../../test-utils/color.js'
import { uiKitResources } from '../resources.js'

interface Row {
  readonly id: string
  readonly name: string
}

const LONG_ID = 'account-identifier-with-a-long-unbroken-value-0000000001'
const LONG_TEXT = 'an unbroken descriptive value that is much wider than its cap'

const COPY_LABEL = (
  uiKitResources['en-US'] as unknown as {
    readonly dataTable: { readonly copyValue: string }
  }
).dataTable.copyValue.replace('{{value}}', LONG_ID)

const ROW: Row = { id: LONG_ID, name: LONG_TEXT }

const PRIMARY_COLUMNS: readonly DataTableColumn<Row>[] = [
  {
    id: 'id',
    header: 'Identifier',
    cellWrap: 'nowrap',
    cellFullValue: (row) => row.id,
    contentMaxWidth: PRIMARY_COLUMN_MAX_WIDTH,
    cell: (row) => row.id,
  },
]

const FLAT_COLUMNS: readonly DataTableColumn<Row>[] = [
  {
    id: 'name',
    header: 'Name',
    cellWrap: 'nowrap',
    contentMaxWidth: LONG_TEXT_COLUMN_MAX_WIDTH,
    cell: (row) => row.name,
  },
]

function renderInWidth(width: number, columns: readonly DataTableColumn<Row>[]) {
  return renderWithProviders(
    <div style={{ width }}>
      <DataTable rows={[ROW]} columns={columns} rowKey={(row) => row.id} />
    </div>,
    { language: 'en-US' },
  )
}

/** Uncapped one-line columns wide enough to overflow either container tier. */
function fillerColumns(value: (row: Row) => string): DataTableColumn<Row>[] {
  return ['a', 'b', 'c'].map((key) => ({
    id: `filler-${key}`,
    header: `Filler ${key}`,
    cellWrap: 'nowrap' as const,
    cell: value,
  }))
}

describe('DataTable content caps in Chromium', () => {
  for (const { width, cap } of [
    { width: 800, cap: PRIMARY_COLUMN_MAX_WIDTH.belowMd },
    { width: 1000, cap: PRIMARY_COLUMN_MAX_WIDTH.fromMd },
  ]) {
    it(`caps a primary-identity cell at ${cap}px in a tight table in a ${width}px container`, async () => {
      await page.viewport(1280, 900)
      renderInWidth(width, [
        ...PRIMARY_COLUMNS,
        ...fillerColumns((row) => row.name),
      ])

      const text = await screen.findByText(LONG_ID)
      await waitFor(() => {
        expect(text.getBoundingClientRect().width).toBeGreaterThan(0)
      })

      const wrapper = text.parentElement
      expect(wrapper).not.toBeNull()
      const wrapperWidth = wrapper?.getBoundingClientRect().width ?? Infinity
      expect(wrapperWidth).toBeLessThanOrEqual(cap + 0.5)

      const copy = screen.getByRole('button', { name: COPY_LABEL })
      const copyRect = copy.getBoundingClientRect()
      expect(copyRect.width).toBeGreaterThan(0)
      expect(copyRect.right).toBeLessThanOrEqual(
        (wrapper?.getBoundingClientRect().right ?? 0) + 0.5,
      )
    })
  }

  it('lets a capped cell fill a column the table widens past its cap', async () => {
    await page.viewport(1280, 900)
    renderInWidth(1000, PRIMARY_COLUMNS)

    const text = await screen.findByText(LONG_ID)
    await waitFor(() => {
      expect(text.getBoundingClientRect().width).toBeGreaterThan(0)
    })
    await document.fonts.ready
    const wrapper = text.parentElement
    expect(wrapper).not.toBeNull()
    expect(wrapper?.getBoundingClientRect().width ?? 0).toBeGreaterThan(
      PRIMARY_COLUMN_MAX_WIDTH.fromMd,
    )
    expect(text.scrollWidth).toBeLessThanOrEqual(text.clientWidth)
  })

  it('keeps a flat long-text cap the same at both container tiers in a tight table', async () => {
    await page.viewport(1280, 900)

    for (const width of [800, 1000]) {
      const { unmount } = renderInWidth(width, [
        ...FLAT_COLUMNS,
        ...fillerColumns((row) => row.id),
      ])
      const text = await screen.findByText(LONG_TEXT)
      await waitFor(() => {
        expect(text.getBoundingClientRect().width).toBeGreaterThan(0)
      })
      expect(text.getBoundingClientRect().width).toBeLessThanOrEqual(
        LONG_TEXT_COLUMN_MAX_WIDTH + 0.5,
      )
      unmount()
    }
  })

  it('keeps an uncapped cell at the table container edge rather than the page edge', async () => {
    await page.viewport(1280, 900)
    const columns: readonly DataTableColumn<Row>[] = [
      { id: 'name', header: 'Name', cell: (row) => row.name },
    ]
    renderInWidth(600, columns)

    const text = await screen.findByText(LONG_TEXT)
    const wrapper = text.closest<HTMLElement>(
      `.${tableContainerClasses.root}`,
    )
    expect(wrapper).not.toBeNull()
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(
      document.documentElement.clientWidth,
    )
  })
})

const PIN_TOLERANCE = 0.5

describe('DataTable row-actions pinning in Chromium', () => {
  interface PinRow {
    readonly name: string
    readonly email: string
  }

  const PIN_ROW: PinRow = { name: LONG_TEXT, email: LONG_ID }

  const PIN_COLUMNS: readonly DataTableColumn<PinRow>[] = [
    {
      id: 'name',
      header: 'Name',
      cellWrap: 'nowrap',
      cell: (row) => row.name,
    },
    {
      id: 'email',
      header: 'Email',
      cellWrap: 'nowrap',
      cell: (row) => row.email,
    },
    {
      id: 'actions',
      header: 'Actions',
      cellWrap: 'nowrap',
      cell: () => (
        <div style={{ display: 'flex', columnGap: 8 }}>
          <button type="button">Manage</button>
          <button type="button">Delete</button>
        </div>
      ),
    },
  ]

  it('pins the last column to the right edge while the main columns scroll', async () => {
    await page.viewport(1280, 900)
    renderWithProviders(
      <div style={{ width: 280 }}>
        <DataTable
          rows={[PIN_ROW]}
          columns={PIN_COLUMNS}
          rowKey={(row) => row.email}
          pinLastColumn
        />
      </div>,
      { language: 'en-US' },
    )

    const manage = await screen.findByRole('button', { name: 'Manage' })
    const remove = screen.getByRole('button', { name: 'Delete' })
    await waitFor(() => {
      expect(manage.getBoundingClientRect().width).toBeGreaterThan(0)
    })
    await document.fonts.ready

    const container = manage.closest<HTMLElement>(
      `.${tableContainerClasses.root}`,
    )
    expect(container).not.toBeNull()
    expect(container?.scrollWidth).toBeGreaterThan(container?.clientWidth ?? 0)

    const box = container?.getBoundingClientRect() as DOMRect
    for (const control of [manage, remove]) {
      const rect = control.getBoundingClientRect()
      expect(rect.left).toBeGreaterThanOrEqual(box.left - PIN_TOLERANCE)
      expect(rect.right).toBeLessThanOrEqual(box.right + PIN_TOLERANCE)
    }

    const before = manage.getBoundingClientRect().left
    if (container !== null) {
      container.scrollLeft = 40
    }
    await waitFor(() => {
      expect(container?.scrollLeft ?? 0).toBeGreaterThan(0)
    })

    await waitFor(() => {
      expect(
        Math.abs(manage.getBoundingClientRect().left - before),
      ).toBeLessThanOrEqual(PIN_TOLERANCE)
    })
    const after = manage.getBoundingClientRect()
    expect(after.left).toBeGreaterThanOrEqual(box.left - PIN_TOLERANCE)
    expect(after.right).toBeLessThanOrEqual(box.right + PIN_TOLERANCE)
  })

  it('leaves the pinned band clear over a blurring container role, blurred, with the header fill over its header cell', async () => {
    await page.viewport(1280, 900)
    renderWithProviders(
      <div style={{ width: 280 }}>
        <DataTable
          rows={[PIN_ROW]}
          columns={PIN_COLUMNS}
          rowKey={(row) => row.email}
          pinLastColumn
        />
      </div>,
      {
        language: 'en-US',
        projectTokens: {
          surface: {
            container: { opacity: 0.4, backdropFilter: 'blur(10px)' },
          },
        },
      },
    )

    const manage = await screen.findByRole('button', { name: 'Manage' })
    await waitFor(() => {
      expect(manage.getBoundingClientRect().width).toBeGreaterThan(0)
    })
    await document.fonts.ready

    const container = manage.closest<HTMLElement>(
      `.${tableContainerClasses.root}`,
    )
    expect(container).not.toBeNull()
    expect(container?.scrollWidth).toBeGreaterThan(container?.clientWidth ?? 0)

    const headers = Array.from(container?.querySelectorAll('thead th') ?? [])
    const bodyCells = Array.from(
      container?.querySelectorAll('tbody tr:first-child td') ?? [],
    )
    const pinnedHeader = headers[headers.length - 1] as HTMLElement
    const pinnedBody = bodyCells[bodyCells.length - 1] as HTMLElement

    await waitFor(() => {
      expect(getComputedStyle(pinnedHeader).position).toBe('sticky')
      expect(getComputedStyle(pinnedBody).position).toBe('sticky')
    })

    for (const cell of [pinnedHeader, pinnedBody]) {
      const computed = getComputedStyle(cell)
      expect(parseRgba(computed.backgroundColor).alpha).toBe(0)
      expect(computed.backdropFilter).toBe('blur(10px)')
    }
    const headerFill = getComputedStyle(headers[0] as HTMLElement).backgroundColor
    expect(getComputedStyle(pinnedHeader).backgroundImage).toContain(headerFill)
    expect(getComputedStyle(pinnedBody).backgroundImage).toBe('none')
  })

  it('leaves the last cells untouched when the table fits its container', async () => {
    await page.viewport(1280, 900)

    const FITS_ROW: PinRow = { name: 'Ada', email: 'ada@example.com' }
    const FITS_COLUMNS: readonly DataTableColumn<PinRow>[] = [
      { id: 'name', header: 'Name', cellWrap: 'nowrap', cell: (row) => row.name },
      {
        id: 'actions',
        header: 'Actions',
        cellWrap: 'nowrap',
        cell: () => <button type="button">Manage</button>,
      },
    ]

    renderWithProviders(
      <div style={{ width: 900 }}>
        <DataTable
          rows={[FITS_ROW]}
          columns={FITS_COLUMNS}
          rowKey={(row) => row.email}
          pinLastColumn
        />
      </div>,
      { language: 'en-US' },
    )

    const manage = await screen.findByRole('button', { name: 'Manage' })
    await waitFor(() => {
      expect(manage.getBoundingClientRect().width).toBeGreaterThan(0)
    })
    await document.fonts.ready

    const container = manage.closest<HTMLElement>(
      `.${tableContainerClasses.root}`,
    )
    expect(container).not.toBeNull()
    await waitFor(() => {
      expect(container?.scrollWidth ?? 0).toBeLessThanOrEqual(
        container?.clientWidth ?? 0,
      )
    })

    const headers = Array.from(container?.querySelectorAll('thead th') ?? [])
    const bodyCells = Array.from(
      container?.querySelectorAll('tbody tr:first-child td') ?? [],
    )
    const firstHeader = headers[0] as HTMLElement
    const lastHeader = headers[headers.length - 1] as HTMLElement
    const firstBody = bodyCells[0] as HTMLElement
    const lastBody = bodyCells[bodyCells.length - 1] as HTMLElement

    expect(getComputedStyle(lastHeader).position).toBe('static')
    expect(getComputedStyle(lastBody).position).toBe('static')
    expect(getComputedStyle(lastHeader).backgroundColor).toBe(
      getComputedStyle(firstHeader).backgroundColor,
    )
    expect(getComputedStyle(lastBody).backgroundColor).toBe(
      getComputedStyle(firstBody).backgroundColor,
    )
    expect(getComputedStyle(lastHeader).boxShadow).toBe('none')
    expect(getComputedStyle(lastBody).boxShadow).toBe('none')
  })

  it('carries the row hover highlight into the pinned cell', async () => {
    await page.viewport(1280, 900)

    const HOVER_ROW: PinRow = { name: 'Ada', email: LONG_ID }
    const HOVER_COLUMNS: readonly DataTableColumn<PinRow>[] = [
      { id: 'name', header: 'Name', cellWrap: 'nowrap', cell: (row) => row.name },
      { id: 'email', header: 'Email', cellWrap: 'nowrap', cell: (row) => row.email },
      {
        id: 'actions',
        header: 'Actions',
        cellWrap: 'nowrap',
        cell: () => <button type="button">Manage</button>,
      },
    ]

    renderWithProviders(
      <div style={{ width: 280 }}>
        <DataTable
          rows={[HOVER_ROW]}
          columns={HOVER_COLUMNS}
          rowKey={(row) => row.email}
          pinLastColumn
        />
      </div>,
      { language: 'en-US' },
    )

    const manage = await screen.findByRole('button', { name: 'Manage' })
    await waitFor(() => {
      expect(manage.getBoundingClientRect().width).toBeGreaterThan(0)
    })
    await document.fonts.ready

    const container = manage.closest<HTMLElement>(
      `.${tableContainerClasses.root}`,
    )
    expect(container).not.toBeNull()
    expect(container?.scrollWidth).toBeGreaterThan(container?.clientWidth ?? 0)

    const row = manage.closest('tr')
    expect(row).not.toBeNull()
    const cells = Array.from(row?.querySelectorAll('td') ?? [])
    const pinned = cells[cells.length - 1] as HTMLElement
    expect(getComputedStyle(pinned).position).toBe('sticky')

    expect(
      window.matchMedia('(hover: hover) and (pointer: fine)').matches,
    ).toBe(true)

    const restingImage = getComputedStyle(pinned).backgroundImage
    await page.getByText('Ada').hover()
    await waitFor(() => {
      expect(getComputedStyle(row as HTMLElement).backgroundColor).not.toBe(
        'rgba(0, 0, 0, 0)',
      )
    })

    const hovered = getComputedStyle(pinned)
    expect(hovered.backgroundImage).not.toBe(restingImage)
    expect(hovered.backgroundImage).toContain(
      getComputedStyle(row as HTMLElement).backgroundColor,
    )
    expect(parseRgba(hovered.backgroundColor).alpha).toBe(1)
  })
})

/** A PNG of one element, for `sampleColors`. */
const screenshot = (element: HTMLElement): Promise<string> =>
  page.screenshot({ element, save: false })

function expectSameColor(actual: Rgb, expected: Rgb): void {
  for (const [index, channel] of actual.entries()) {
    expect(Math.abs(channel - (expected[index] ?? -1))).toBeLessThanOrEqual(1)
  }
}

describe('DataTable current row in Chromium', () => {
  interface CurrentRow {
    readonly key: string
    readonly name: string
  }

  const CURRENT_ROWS: readonly CurrentRow[] = [
    { key: 'ada', name: 'Ada' },
    { key: 'grace', name: 'Grace' },
    { key: 'katherine', name: 'Katherine' },
  ]

  const CURRENT_COLUMNS: readonly DataTableColumn<CurrentRow>[] = [
    { id: 'name', header: 'Name', cellWrap: 'nowrap', cell: (row) => row.name },
    {
      id: 'note',
      header: 'Note',
      cellWrap: 'nowrap',
      cell: () => LONG_TEXT,
    },
    {
      id: 'actions',
      header: 'Actions',
      cellWrap: 'nowrap',
      cell: (row) => <button type="button">{`Open ${row.name}`}</button>,
    },
  ]

  const rowOf = (name: string): HTMLElement =>
    screen.getByText(name).closest('tr') as HTMLElement

  // The pointer stays where the previous case left it, possibly over a body row.
  const restPointerOnHeader = (): Promise<void> =>
    page.getByText('Name').hover()

  for (const mode of ['light', 'dark'] as const) {
    it(`fills the current row with a background its neighbours lack in ${mode} mode`, async () => {
      await page.viewport(1280, 900)
      renderWithProviders(
        <DataTable
          rows={CURRENT_ROWS}
          columns={CURRENT_COLUMNS}
          rowKey={(row) => row.key}
          currentRowKey="grace"
        />,
        { language: 'en-US', defaultMode: mode },
      )

      await screen.findByText('Grace')
      await restPointerOnHeader()
      const current = getComputedStyle(rowOf('Grace')).backgroundColor
      expect(parseRgba(current).alpha).toBeGreaterThan(0)
      expect(current).not.toBe(getComputedStyle(rowOf('Ada')).backgroundColor)
      expect(current).not.toBe(
        getComputedStyle(rowOf('Katherine')).backgroundColor,
      )
    })

    it(`keeps the current row distinct from an ordinary row under the pointer in ${mode} mode`, async () => {
      await page.viewport(1280, 900)
      renderWithProviders(
        <DataTable
          rows={CURRENT_ROWS}
          columns={CURRENT_COLUMNS}
          rowKey={(row) => row.key}
          currentRowKey="grace"
        />,
        { language: 'en-US', defaultMode: mode },
      )

      await screen.findByText('Grace')
      await restPointerOnHeader()
      expect(
        window.matchMedia('(hover: hover) and (pointer: fine)').matches,
      ).toBe(true)

      const resting = getComputedStyle(rowOf('Ada')).backgroundColor
      await page.getByText('Ada').hover()
      await waitFor(() => {
        expect(getComputedStyle(rowOf('Ada')).backgroundColor).not.toBe(
          resting,
        )
      })
      const ordinaryHovered = getComputedStyle(rowOf('Ada')).backgroundColor

      const currentResting = getComputedStyle(rowOf('Grace')).backgroundColor
      await page.getByText('Grace').hover()
      await waitFor(() => {
        expect(getComputedStyle(rowOf('Grace')).backgroundColor).not.toBe(
          currentResting,
        )
      })
      const currentHovered = getComputedStyle(rowOf('Grace')).backgroundColor
      expect(currentHovered).not.toBe(ordinaryHovered)
      expect(getComputedStyle(rowOf('Ada')).backgroundColor).toBe(resting)
    })

    it(`carries the current row's background into the pinned last cell in ${mode} mode`, async () => {
      await page.viewport(1280, 900)
      renderWithProviders(
        <Box sx={{ width: 280, bgcolor: 'background.paper' }}>
          <DataTable
            rows={CURRENT_ROWS}
            columns={CURRENT_COLUMNS}
            rowKey={(row) => row.key}
            currentRowKey="grace"
            pinLastColumn
          />
        </Box>,
        { language: 'en-US', defaultMode: mode },
      )

      const open = await screen.findByRole('button', { name: 'Open Grace' })
      await waitFor(() => {
        expect(open.getBoundingClientRect().width).toBeGreaterThan(0)
      })
      await document.fonts.ready
      await restPointerOnHeader()

      const container = open.closest<HTMLElement>(
        `.${tableContainerClasses.root}`,
      )
      if (container === null) {
        throw new Error('the table rendered no scroll container')
      }
      expect(container.scrollWidth).toBeGreaterThan(container.clientWidth)

      const cellsOf = (name: string): HTMLElement[] =>
        Array.from(rowOf(name).querySelectorAll<HTMLElement>('td'))
      const currentCells = cellsOf('Grace')
      const ordinaryCells = cellsOf('Ada')
      const currentPinned = currentCells[currentCells.length - 1] as HTMLElement
      const ordinaryPinned = ordinaryCells[
        ordinaryCells.length - 1
      ] as HTMLElement
      await waitFor(() => {
        expect(getComputedStyle(currentPinned).position).toBe('sticky')
      })

      // Points in the cells' top padding, clear of text and of the pinned rule.
      const box = container.getBoundingClientRect()
      const pointIn = (cell: HTMLElement, fromRight: boolean) => {
        const rect = cell.getBoundingClientRect()
        const x = fromRight ? rect.right - box.left - 8 : rect.left - box.left + 8
        return [x, rect.top - box.top + 4] as const
      }
      const [first, pinned, ordinary] = await sampleColors(
        container,
        [
          pointIn(currentCells[0] as HTMLElement, false),
          pointIn(currentPinned, true),
          pointIn(ordinaryPinned, true),
        ],
        screenshot,
      )
      if (first === undefined || pinned === undefined || ordinary === undefined) {
        throw new Error('the screenshot yielded fewer samples than requested')
      }
      expectSameColor(pinned, first)
      expect(pinned).not.toEqual(ordinary)
    })
  }
})

describe('DataTable pager focus in Chromium', () => {
  const PAGED_ROWS: readonly Row[] = [
    { id: 'a', name: 'Ada' },
    { id: 'b', name: 'Grace' },
    { id: 'c', name: 'Katherine' },
    { id: 'd', name: 'Dorothy' },
  ]

  function PagedTable() {
    const [page, setPage] = useState(0)
    return (
      <DataTable
        rows={PAGED_ROWS.slice(page * 2, page * 2 + 2)}
        columns={FLAT_COLUMNS}
        rowKey={(row) => row.id}
        pagination={{
          page,
          rowsPerPage: 2,
          count: PAGED_ROWS.length,
          rowsPerPageOptions: [2, 5],
          onPageChange: setPage,
          onRowsPerPageChange: () => undefined,
        }}
      />
    )
  }

  it('keeps focus on the next direction when the last page is reached', async () => {
    await page.viewport(1280, 900)
    const user = userEvent.setup()
    renderWithProviders(<PagedTable />, { language: 'en-US' })

    const next = screen.getByRole('button', { name: 'Go to next page' })
    expect(next).not.toBeDisabled()

    await user.click(next)

    await waitFor(() =>
      expect(next).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(next).not.toBeDisabled()
    expect(document.activeElement).toBe(next)
  })
})

describe('DataTable empty-phase announcement in Chromium', () => {
  it('inserts the region empty beside a tooltip-wrapped action and fills it a frame later', async () => {
    const noData = (
      uiKitResources['en-US'] as unknown as {
        readonly dataTable: { readonly noData: string }
      }
    ).dataTable.noData
    const snapshots: string[] = []
    const observer = new MutationObserver(() => {
      const region = document.querySelector('[role="status"]')
      if (region !== null) {
        snapshots.push(region.textContent ?? '')
      }
    })
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      characterData: true,
    })
    try {
      function Host() {
        const [rows, setRows] = useState<readonly Row[]>([ROW])
        return (
          <>
            <button type="button" onClick={() => setRows([])}>
              clear
            </button>
            <DataTable
              rows={rows}
              columns={FLAT_COLUMNS}
              rowKey={(row) => row.id}
              emptyAction={
                <ActionButton type="button" onClick={() => undefined}>
                  Clear filters
                </ActionButton>
              }
            />
          </>
        )
      }
      renderWithProviders(<Host />, { language: 'en-US' })

      await page.getByRole('button', { name: 'clear' }).click()
      await waitFor(() => expect(snapshots.length).toBeGreaterThan(0))
      expect(snapshots[0]).toBe('')

      await waitFor(() =>
        expect(screen.getByRole('status').textContent).toBe(noData),
      )
      expect(snapshots).toContain(noData)
    } finally {
      observer.disconnect()
    }
  })
})
