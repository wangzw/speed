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

function visibleHeaders(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll('thead th'))
    .filter((cell) => getComputedStyle(cell).display !== 'none')
    .map((cell) => `"${cell.textContent ?? ''}"`)
}
