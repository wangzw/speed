/**
 * The width invariants for the list pages' browser cases: no page or table
 * overflow, and each table fits every tier floor.
 */
import { expect } from 'vitest'
import { waitFor } from '@testing-library/react'

/** One pixel of tolerance for subpixel layout rounding. */
const TOLERANCE = 1

/**
 * The container widths each priority tier's visible columns must fit: `high`
 * at `sm`, `medium` at `md`, and `low` at its own 1152px threshold.
 */
export const TIER_FLOORS = [600, 900, 1152] as const

/** Pin the containment box to `width` for the duration of `check`. */
export function atContainerWidth(
  containment: HTMLElement,
  width: number,
  check: () => void,
): void {
  const originalWidth = containment.style.width
  containment.style.width = `${width}px`
  // Force the box to update before the queries resolve.
  void containment.offsetWidth
  try {
    check()
  } finally {
    containment.style.width = originalWidth
  }
}

/** The computed display of the table's column header named `header`. */
export function headerDisplay(container: HTMLElement, header: string): string {
  const cell = Array.from(container.querySelectorAll('thead th')).find(
    (candidate) => candidate.textContent?.trim() === header,
  )
  if (cell === undefined) {
    throw new Error(`the table has no "${header}" column header`)
  }
  return getComputedStyle(cell).display
}

async function tableContainers(): Promise<HTMLElement[]> {
  // An event wait, not a sleep: the container mounts when its read settles.
  await waitFor(() => {
    expect(
      document.querySelectorAll('.MuiTableContainer-root').length,
      'the page rendered no table container',
    ).toBeGreaterThan(0)
  })
  await document.fonts.ready
  return Array.from(
    document.querySelectorAll<HTMLElement>('.MuiTableContainer-root'),
  )
}

function containmentOf(container: HTMLElement): HTMLElement | null {
  const containment = container.parentElement
  expect(containment).not.toBeNull()
  if (containment === null) {
    return null
  }
  expect(
    getComputedStyle(containment).containerType,
    'the table root is not the container-query ancestor',
  ).toBe('inline-size')
  return containment
}

function expectWidthReached(container: HTMLElement, width: number): void {
  // A padding or border on the containment box would leave the scroll
  // container short of the width, describing a different tier.
  expect(
    Math.abs(container.clientWidth - width),
    `the table container did not reach the ${width}px width`,
  ).toBeLessThanOrEqual(TOLERANCE)
}

/** Assert the document and each table container keep their content inside their box. */
export async function expectNoHorizontalOverflow(): Promise<void> {
  const containers = await tableContainers()
  for (const container of containers) {
    expect(
      container.scrollWidth,
      'a table container overflows its own width',
    ).toBeLessThanOrEqual(container.clientWidth + TOLERANCE)
  }
  expect(
    document.documentElement.scrollWidth,
    'the page overflows the viewport horizontally',
  ).toBeLessThanOrEqual(document.documentElement.clientWidth + TOLERANCE)

  // The per-tier rule, measured on the table's own containment box: pinning its
  // width to a floor makes the container queries resolve that tier's columns.
  for (const container of containers) {
    const containment = containmentOf(container)
    if (containment === null) continue
    for (const floor of TIER_FLOORS) {
      atContainerWidth(containment, floor, () => {
        expectWidthReached(container, floor)
        expect(
          container.scrollWidth,
          `the table's columns overflow the ${floor}px tier floor: ${visibleHeaders(container).join(', ')}`,
        ).toBeLessThanOrEqual(container.clientWidth + TOLERANCE)
      })
    }
  }
}

/**
 * Assert every named column header shows at each container width and the
 * table fits inside its container at that width.
 */
export async function expectColumnsVisibleAtContainerWidths({
  widths,
  columns,
}: {
  readonly widths: readonly number[]
  readonly columns: readonly string[]
}): Promise<void> {
  const containers = await tableContainers()
  for (const container of containers) {
    const containment = containmentOf(container)
    if (containment === null) continue
    for (const width of widths) {
      atContainerWidth(containment, width, () => {
        expectWidthReached(container, width)
        for (const column of columns) {
          const display = headerDisplay(container, column)
          expect(
            display,
            `the "${column}" column is display: ${display} at a ${width}px container`,
          ).toBe('table-cell')
        }
        expect(
          container.scrollWidth,
          `the table overflows a ${width}px container: ${visibleHeaders(container).join(', ')}`,
        ).toBeLessThanOrEqual(container.clientWidth + TOLERANCE)
      })
    }
  }
}

async function pagerRoots(): Promise<HTMLElement[]> {
  await waitFor(() => {
    expect(
      document.querySelectorAll('.MuiTablePagination-root').length,
      'the page rendered no table pager',
    ).toBeGreaterThan(0)
  })
  await document.fonts.ready
  return Array.from(
    document.querySelectorAll<HTMLElement>('.MuiTablePagination-root'),
  )
}

/**
 * Assert the table pager and each container named by `containersOf` keep
 * their content inside their own width, and that both direction buttons lie
 * wholly inside every container and the viewport, previous before next on
 * one row of the actions group.
 */
export async function expectPagerInside(
  containersOf: (pager: HTMLElement) => readonly (HTMLElement | null)[],
): Promise<void> {
  const pagers = await pagerRoots()
  for (const pager of pagers) {
    const containers = containersOf(pager)
    for (const container of containers) {
      expect(
        container,
        'a container around the table pager is missing',
      ).not.toBeNull()
    }
    const boxes: HTMLElement[] = [pager]
    for (const container of containers) {
      if (container !== null) boxes.push(container)
    }
    for (const box of boxes) {
      expect(
        box.scrollWidth,
        'the table pager overflows its box horizontally',
      ).toBeLessThanOrEqual(box.clientWidth + TOLERANCE)
    }

    // The page may scroll vertically; bring the pager into view so the
    // viewport check sees its horizontal edges rather than the scroll offset.
    pager.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    const buttons = Array.from(
      pager.querySelectorAll<HTMLElement>(
        '.MuiTablePagination-actions button',
      ),
    )
    expect(
      buttons,
      'the pager does not render exactly two direction buttons',
    ).toHaveLength(2)
    const rects = buttons.map((button) => button.getBoundingClientRect())
    expect(
      rects[0]!.left,
      'the previous direction should sit before the next direction',
    ).toBeLessThanOrEqual(rects[1]!.left)
    expect(
      Math.abs(rects[0]!.top - rects[1]!.top),
      'the two directions should share one row',
    ).toBeLessThanOrEqual(TOLERANCE)

    for (const rect of rects) {
      for (const container of containers) {
        if (container === null) continue
        const bounds = container.getBoundingClientRect()
        expect(
          rect.left,
          'a direction button crosses its container left edge',
        ).toBeGreaterThanOrEqual(bounds.left - TOLERANCE)
        expect(
          rect.right,
          'a direction button crosses its container right edge',
        ).toBeLessThanOrEqual(bounds.right + TOLERANCE)
        expect(
          rect.top,
          'a direction button crosses its container top edge',
        ).toBeGreaterThanOrEqual(bounds.top - TOLERANCE)
        expect(
          rect.bottom,
          'a direction button crosses its container bottom edge',
        ).toBeLessThanOrEqual(bounds.bottom + TOLERANCE)
      }
      expect(
        rect.left,
        'a direction button crosses the viewport left edge',
      ).toBeGreaterThanOrEqual(-TOLERANCE)
      expect(
        rect.right,
        'a direction button crosses the viewport right edge',
      ).toBeLessThanOrEqual(window.innerWidth + TOLERANCE)
      expect(
        rect.top,
        'a direction button crosses the viewport top edge',
      ).toBeGreaterThanOrEqual(-TOLERANCE)
      expect(
        rect.bottom,
        'a direction button crosses the viewport bottom edge',
      ).toBeLessThanOrEqual(window.innerHeight + TOLERANCE)
    }
  }
}

function visibleHeaders(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll('thead th'))
    .filter((cell) => getComputedStyle(cell).display !== 'none')
    .map((cell) => `"${cell.textContent ?? ''}"`)
}
