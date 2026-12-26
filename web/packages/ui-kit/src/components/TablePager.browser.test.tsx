/**
 * TablePager in Chromium: the direction an operator activates keeps the
 * focus the activation gave it, through a running read, a settled read at
 * the list boundary, and a write that makes it unavailable.
 *
 * jsdom cannot tell a natively disabled button from an `aria-disabled` one,
 * so the Tab-order assertions are only meaningful here.
 */

import { useState } from 'react'
import { afterEach, describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { cdp, page } from 'vitest/browser'
import { zhCN as muiZhCN } from '@mui/material/locale'
import { renderWithProviders } from '../../test-utils/render.js'
import enUS from '../locales/en-US.json' with { type: 'json' }
import zhCN from '../locales/zh-CN.json' with { type: 'json' }
import { TablePager } from './TablePager.js'

const MUI_DEFAULTS = muiZhCN.components?.MuiTablePagination?.defaultProps
const NEXT_LABEL = MUI_DEFAULTS?.getItemAriaLabel?.('next') ?? ''
const PREVIOUS_LABEL = MUI_DEFAULTS?.getItemAriaLabel?.('previous') ?? ''
const EN_NEXT_LABEL = 'Go to next page'
const EN_PREVIOUS_LABEL = 'Go to previous page'
const AFTER_LABEL = 'After the pager'

describe('TablePager focus in Chromium', () => {
  it('keeps focus on the direction that started the page read, and Tab order still leaves it', async () => {
    await page.viewport(900, 700)
    const user = userEvent.setup()

    function Harness() {
      const [current, setCurrent] = useState({ page: 0, reading: false })
      return (
        <>
          <TablePager
            page={current.page}
            rowsPerPage={2}
            count={5}
            rowsPerPageOptions={[2, 5]}
            reading={current.reading}
            onPageChange={(next) => setCurrent({ page: next, reading: true })}
            onRowsPerPageChange={() => undefined}
          />
          <button type="button">{AFTER_LABEL}</button>
        </>
      )
    }

    renderWithProviders(<Harness />)
    const previous = screen.getByRole('button', { name: PREVIOUS_LABEL })
    const next = screen.getByRole('button', { name: NEXT_LABEL })

    await user.click(next)

    expect(document.activeElement).toBe(next)
    expect(next).toHaveAttribute('aria-busy', 'true')
    expect(next).toHaveAttribute('aria-disabled', 'true')
    expect(previous).toHaveAttribute('aria-disabled', 'true')
    expect(next).not.toBeDisabled()

    await user.tab()
    expect(document.activeElement).toBe(
      screen.getByRole('button', { name: AFTER_LABEL }),
    )

    await user.tab({ shift: true })
    expect(document.activeElement).toBe(next)

    await user.tab({ shift: true })
    expect(document.activeElement).toBe(previous)
  })

  it('keeps focus on the direction when the read settles at the last page', async () => {
    await page.viewport(900, 700)
    const user = userEvent.setup()

    function Harness() {
      const [current, setCurrent] = useState({ page: 0, reading: false })
      return (
        <>
          <TablePager
            page={current.page}
            rowsPerPage={2}
            count={4}
            rowsPerPageOptions={[2, 5]}
            reading={current.reading}
            onPageChange={(next) => setCurrent({ page: next, reading: true })}
            onRowsPerPageChange={() => undefined}
          />
          <button
            type="button"
            onClick={() =>
              setCurrent((previous) => ({ ...previous, reading: false }))
            }
          >
            Settle the read
          </button>
        </>
      )
    }

    renderWithProviders(<Harness />)
    const next = screen.getByRole('button', { name: NEXT_LABEL })

    await user.click(next)
    expect(document.activeElement).toBe(next)
    expect(next).toHaveAttribute('aria-busy', 'true')

    fireEvent.click(screen.getByRole('button', { name: 'Settle the read' }))

    await waitFor(() =>
      expect(next).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(next).not.toHaveAttribute('aria-busy')
    expect(document.activeElement).toBe(next)
    expect(next).not.toBeDisabled()
  })

  it('keeps focus on the direction that alone turns unavailable, where MUI would move it', async () => {
    await page.viewport(900, 700)

    function Harness() {
      const [count, setCount] = useState(5)
      return (
        <>
          <TablePager
            page={1}
            rowsPerPage={2}
            count={count}
            rowsPerPageOptions={[2, 5]}
            onPageChange={() => undefined}
            onRowsPerPageChange={() => undefined}
          />
          <button type="button" onClick={() => setCount(4)}>
            Shrink the list
          </button>
        </>
      )
    }

    renderWithProviders(<Harness />)
    const next = screen.getByRole('button', { name: NEXT_LABEL })
    const previous = screen.getByRole('button', { name: PREVIOUS_LABEL })

    next.focus()
    expect(document.activeElement).toBe(next)
    expect(next).not.toHaveAttribute('aria-disabled')
    expect(previous).not.toHaveAttribute('aria-disabled')

    fireEvent.click(screen.getByRole('button', { name: 'Shrink the list' }))

    await waitFor(() =>
      expect(next).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(previous).not.toHaveAttribute('aria-disabled')
    expect(next).not.toBeDisabled()
    expect(document.activeElement).toBe(next)
  })

  it('keeps focus on the focused direction when it turns unavailable and available again', async () => {
    await page.viewport(900, 700)

    function Harness() {
      const [unavailable, setUnavailable] = useState(false)
      return (
        <>
          <TablePager
            page={1}
            rowsPerPage={2}
            count={5}
            rowsPerPageOptions={[2, 5]}
            unavailable={unavailable}
            onPageChange={() => undefined}
            onRowsPerPageChange={() => undefined}
          />
          <button
            type="button"
            onClick={() => setUnavailable((value) => !value)}
          >
            Toggle the write
          </button>
        </>
      )
    }

    renderWithProviders(<Harness />)
    const next = screen.getByRole('button', { name: NEXT_LABEL })
    const toggle = screen.getByRole('button', { name: 'Toggle the write' })

    next.focus()
    expect(document.activeElement).toBe(next)

    fireEvent.click(toggle)
    await waitFor(() =>
      expect(next).toHaveAttribute('aria-disabled', 'true'),
    )
    expect(document.activeElement).toBe(next)

    fireEvent.click(toggle)
    await waitFor(() =>
      expect(next).not.toHaveAttribute('aria-disabled'),
    )
    expect(document.activeElement).toBe(next)
  })
})

function renderTemplate(
  template: string,
  vars: Readonly<Record<string, string | number>>,
): string {
  return Object.entries(vars).reduce(
    (out, [key, value]) => out.replaceAll(`{{${key}}}`, String(value)),
    template,
  )
}

function displayedRange(language: 'zh-CN' | 'en-US'): string {
  const bundle = language === 'zh-CN' ? zhCN : enUS
  return renderTemplate(bundle.dataTable.displayedRows, {
    from: 1,
    to: 3,
    count: 3,
  })
}

const PAGER_LOCALES = [
  {
    language: 'zh-CN',
    range: displayedRange('zh-CN'),
    previousLabel: PREVIOUS_LABEL,
    nextLabel: NEXT_LABEL,
  },
  {
    language: 'en-US',
    range: displayedRange('en-US'),
    previousLabel: EN_PREVIOUS_LABEL,
    nextLabel: EN_NEXT_LABEL,
  },
] as const

describe('TablePager in a 340 px box at 390×844', () => {
  for (const locale of PAGER_LOCALES) {
    it(`keeps the pager and both directions inside the box in ${locale.language}`, async () => {
      await page.viewport(390, 844)
      const { container } = renderWithProviders(
        <div data-testid="pager-box" style={{ width: 340 }}>
          <TablePager
            page={0}
            rowsPerPage={10}
            count={3}
            onPageChange={() => undefined}
            onRowsPerPageChange={() => undefined}
          />
        </div>,
        { language: locale.language },
      )
      const box = screen.getByTestId('pager-box')
      const pager = container.querySelector('.MuiTablePagination-root')
      expect(pager).not.toBeNull()
      if (pager === null) throw new Error('the pager root is missing')
      expect(screen.getByText(locale.range)).toBeTruthy()

      const previous = screen.getByRole('button', {
        name: locale.previousLabel,
      })
      const next = screen.getByRole('button', { name: locale.nextLabel })

      expect(box.scrollWidth).toBeLessThanOrEqual(box.clientWidth)
      expect(pager.scrollWidth).toBeLessThanOrEqual(pager.clientWidth)

      const boxRect = box.getBoundingClientRect()
      const previousRect = previous.getBoundingClientRect()
      const nextRect = next.getBoundingClientRect()
      for (const rect of [previousRect, nextRect]) {
        expect(rect.left).toBeGreaterThanOrEqual(boxRect.left)
        expect(rect.right).toBeLessThanOrEqual(boxRect.right)
        expect(rect.top).toBeGreaterThanOrEqual(boxRect.top)
        expect(rect.bottom).toBeLessThanOrEqual(boxRect.bottom)
      }
      expect(previousRect.right).toBeLessThanOrEqual(nextRect.left)
      expect(Math.abs(previousRect.top - nextRect.top)).toBeLessThanOrEqual(1)
    })
  }
})

afterEach(async () => {
  const session = cdp() as unknown as {
    send(method: string, params?: Record<string, unknown>): Promise<unknown>
  }
  await session.send('Emulation.setTouchEmulationEnabled', { enabled: false })
  await waitFor(() => {
    expect(
      window.matchMedia('(hover: hover) and (pointer: fine)').matches,
      'turning touch emulation off did not restore the hovering, fine pointer',
    ).toBe(true)
  })
})

describe('TablePager touch targets in Chromium', () => {
  it('keeps both directions and the rows-per-page selector at the 44px floor inside a 340 px box', async () => {
    await page.viewport(390, 844)
    const session = cdp() as unknown as {
      send(method: string, params?: Record<string, unknown>): Promise<unknown>
    }
    await session.send('Emulation.setTouchEmulationEnabled', {
      enabled: true,
      maxTouchPoints: 1,
    })
    await waitFor(() =>
      expect(window.matchMedia('(pointer: coarse)').matches).toBe(true),
    )

    const { container } = renderWithProviders(
      <div data-testid="pager-box" style={{ width: 340 }}>
        <TablePager
          page={0}
          rowsPerPage={10}
          count={3}
          onPageChange={() => undefined}
          onRowsPerPageChange={() => undefined}
        />
      </div>,
      { language: 'zh-CN' },
    )
    const box = screen.getByTestId('pager-box')
    const pager = container.querySelector('.MuiTablePagination-root')
    expect(pager).not.toBeNull()
    if (pager === null) throw new Error('the pager root is missing')
    expect(box.scrollWidth).toBeLessThanOrEqual(box.clientWidth)
    expect(pager.scrollWidth).toBeLessThanOrEqual(pager.clientWidth)

    const select = pager.querySelector<HTMLElement>('[role="combobox"]')
    expect(select).not.toBeNull()
    const controls = [
      screen.getByRole('button', { name: PREVIOUS_LABEL }),
      screen.getByRole('button', { name: NEXT_LABEL }),
      select as HTMLElement,
    ]
    const boxRect = box.getBoundingClientRect()
    for (const control of controls) {
      const rect = control.getBoundingClientRect()
      expect(rect.width).toBeGreaterThanOrEqual(43.5)
      expect(rect.height).toBeGreaterThanOrEqual(43.5)
      expect(rect.left).toBeGreaterThanOrEqual(boxRect.left)
      expect(rect.right).toBeLessThanOrEqual(boxRect.right)
      expect(rect.top).toBeGreaterThanOrEqual(boxRect.top)
      expect(rect.bottom).toBeLessThanOrEqual(boxRect.bottom)
    }
  })
})

describe('TablePager in wide viewports', () => {
  const WIDE_VIEWPORTS = [
    { width: 1512, height: 982 },
    { width: 2560, height: 1440 },
  ] as const

  for (const { width, height } of WIDE_VIEWPORTS) {
    for (const locale of PAGER_LOCALES) {
      it(`keeps the toolbar on one row at ${width}×${height} in ${locale.language}`, async () => {
        await page.viewport(width, height)
        const { container, unmount } = renderWithProviders(
          <div data-testid="pager-box" style={{ width: width - 120 }}>
            <TablePager
              page={0}
              rowsPerPage={10}
              count={3}
              onPageChange={() => undefined}
              onRowsPerPageChange={() => undefined}
            />
          </div>,
          { language: locale.language },
        )
        const box = screen.getByTestId('pager-box')
        const pager = container.querySelector('.MuiTablePagination-root')
        expect(pager).not.toBeNull()
        if (pager === null) throw new Error('the pager root is missing')
        expect(screen.getByText(locale.range)).toBeTruthy()
        expect(box.scrollWidth).toBeLessThanOrEqual(box.clientWidth)
        expect(pager.scrollWidth).toBeLessThanOrEqual(pager.clientWidth)
        expect(pager.getBoundingClientRect().height).toBeLessThanOrEqual(53)

        const toolbar = pager.querySelector<HTMLElement>(
          '.MuiTablePagination-toolbar',
        )
        expect(toolbar).not.toBeNull()
        const rows = Array.from(
          (toolbar as HTMLElement).children,
        ).filter((child) => (child as HTMLElement).offsetWidth > 0)
        expect(rows.length).toBeGreaterThanOrEqual(4)
        const centres = rows.map((child) => {
          const rect = child.getBoundingClientRect()
          return (rect.top + rect.bottom) / 2
        })
        for (const centre of centres) {
          expect(Math.abs(centre - centres[0]!)).toBeLessThanOrEqual(1)
        }
        unmount()
      })
    }
  }
})
