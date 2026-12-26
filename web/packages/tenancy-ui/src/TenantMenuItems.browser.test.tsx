/**
 * TenantMenuItems in a real browser: a name too long for the row wraps inside
 * it, so the whole name is painted and nothing is cut by an ellipsis.
 */

import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import Box from '@mui/material/Box'
import MenuList from '@mui/material/MenuList'
import { renderWithProviders } from '../test-utils/render.js'
import { TenantMenuItems } from './TenantMenuItems.js'

const SHORT_NAME = 'Sunshine Dental'
const LONG_NAME =
  'Demo Operator (Personal) of an Unusually Long Organization Name Group'
const UNBROKEN_NAME = 'Northern0123456789Regional0123456789Dental0123456789Care'
const CJK_NAME = '北方区域口腔护理联盟东部分院一二三四五六七八九十甲乙丙丁戊己庚'

/** The width of the sidebar organization menu's paper. */
const PAPER_WIDTH = 263

function renderRows(names: readonly string[], currentTenantId: string | null) {
  const tenants = names.map((name, index) => ({ id: `tenant-${index}`, name }))
  renderWithProviders(
    <Box sx={{ width: PAPER_WIDTH }}>
      <MenuList>
        <TenantMenuItems
          tenants={tenants}
          currentTenantId={currentTenantId}
          onSelect={() => undefined}
          leading={() => (
            <Box
              component="span"
              aria-hidden="true"
              data-testid="mark"
              sx={{ width: 24, height: 24, mr: 1, flex: '0 0 auto' }}
            />
          )}
        />
      </MenuList>
    </Box>,
  )
}

function rowOf(name: string): HTMLElement {
  return screen.getByRole('menuitem', { name })
}

function nameBlockOf(name: string): HTMLElement {
  return within(rowOf(name)).getByText(name)
}

function centreY(box: { top: number; height: number }): number {
  return box.top + box.height / 2
}

/** The first rendered line of the name text, as the browser laid it out. */
function firstLineRect(name: string): DOMRect {
  const range = document.createRange()
  range.selectNodeContents(nameBlockOf(name))
  return range.getClientRects()[0]!
}

function expectNotCut(name: string): void {
  const block = nameBlockOf(name)
  expect(getComputedStyle(block).textOverflow).not.toBe('ellipsis')
  expect(block.scrollWidth).toBeLessThanOrEqual(block.clientWidth)
  expect(block.scrollHeight).toBeLessThanOrEqual(block.clientHeight)
  const row = rowOf(name)
  expect(row.scrollWidth).toBeLessThanOrEqual(row.clientWidth)
}

describe('TenantMenuItems in Chromium', () => {
  it('wraps a name too long for the row and leaves a short row at one line', () => {
    renderRows([SHORT_NAME, LONG_NAME], null)
    expectNotCut(LONG_NAME)
    expect(rowOf(LONG_NAME).getBoundingClientRect().height).toBeGreaterThan(
      rowOf(SHORT_NAME).getBoundingClientRect().height,
    )
    expectNotCut(SHORT_NAME)
  })

  it('breaks a name that has no space instead of overflowing the row', () => {
    renderRows([UNBROKEN_NAME], null)
    expectNotCut(UNBROKEN_NAME)
  })

  it('wraps a long Chinese name', () => {
    renderRows([CJK_NAME], null)
    expectNotCut(CJK_NAME)
  })

  it('aligns the leading mark and the current check with the first line of a wrapped name', () => {
    renderRows([SHORT_NAME, LONG_NAME], 'tenant-1')
    expectNotCut(LONG_NAME)
    const row = rowOf(LONG_NAME)
    const firstLine = firstLineRect(LONG_NAME)
    expect(nameBlockOf(LONG_NAME).getBoundingClientRect().height).toBeGreaterThan(
      firstLine.height * 1.5,
    )
    const mark = within(row).getByTestId('mark').getBoundingClientRect()
    const check = row.querySelector('svg')!.getBoundingClientRect()
    expect(centreY(mark)).toBeGreaterThanOrEqual(firstLine.top)
    expect(centreY(mark)).toBeLessThanOrEqual(firstLine.bottom)
    expect(centreY(check)).toBeGreaterThanOrEqual(firstLine.top)
    expect(centreY(check)).toBeLessThanOrEqual(firstLine.bottom)
    expect(nameBlockOf(LONG_NAME).getBoundingClientRect().right).toBeLessThanOrEqual(
      check.left,
    )
    expect(row.getBoundingClientRect().right - check.right).toBeLessThan(24)
  })

  it('keeps the mark and the check centred on a single-line name', () => {
    renderRows([SHORT_NAME, LONG_NAME], 'tenant-0')
    const row = rowOf(SHORT_NAME)
    const firstLine = firstLineRect(SHORT_NAME)
    for (const box of [
      within(row).getByTestId('mark').getBoundingClientRect(),
      row.querySelector('svg')!.getBoundingClientRect(),
    ]) {
      expect(Math.abs(centreY(box) - centreY(firstLine))).toBeLessThanOrEqual(1)
    }
  })

  it('names the row by the tenant name alone, with no title or label added', () => {
    renderRows([LONG_NAME], null)
    const row = rowOf(LONG_NAME)
    expect(row).not.toHaveAttribute('title')
    expect(row).not.toHaveAttribute('aria-label')
    const block = nameBlockOf(LONG_NAME)
    expect(block).not.toHaveAttribute('title')
    expect(block).not.toHaveAttribute('aria-label')
  })
})
