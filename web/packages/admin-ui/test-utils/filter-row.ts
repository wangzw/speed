/**
 * The filter-row geometry for the admin pages' browser cases: fields whose
 * input boxes share one line with their labels on the outline, actions centred
 * on the inputs beside them, and the narrow layout where each field and the
 * action group take a line of their own. Every function takes an optional
 * `scope` that the labels are looked up in, for pages where two forms share a
 * label.
 */
import { expect } from 'vitest'
import { screen, within } from '@testing-library/react'

/** One pixel of tolerance for subpixel layout rounding. */
const TOLERANCE = 1

/** The form control that holds the field labelled `label`. */
export function fieldOf(label: string, scope?: HTMLElement): HTMLElement {
  const field = (scope === undefined ? screen : within(scope))
    .getByLabelText(label)
    .closest<HTMLElement>('.MuiFormControl-root')
  if (field === null) {
    throw new Error(`the "${label}" field has no form control`)
  }
  return field
}

function inputBoxOf(label: string, scope?: HTMLElement): HTMLElement {
  const box = fieldOf(label, scope).querySelector<HTMLElement>(
    '.MuiInputBase-root',
  )
  if (box === null) {
    throw new Error(`the "${label}" field has no input box`)
  }
  return box
}

/** Asserts that the labelled fields' input boxes start at one height. */
export function expectInputsOnOneLine(
  labels: readonly string[],
  scope?: HTMLElement,
): void {
  const tops = labels.map((label) =>
    Math.round(inputBoxOf(label, scope).getBoundingClientRect().top),
  )
  expect(new Set(tops).size, `input box tops: ${tops.join(', ')}`).toBe(1)
}

/** Asserts that each labelled field's label sits on its outline. */
export function expectLabelsOnOutline(
  labels: readonly string[],
  scope?: HTMLElement,
): void {
  for (const label of labels) {
    expect(
      fieldOf(label, scope)
        .querySelector('.MuiInputLabel-root')
        ?.classList.contains('MuiInputLabel-shrink'),
      `the "${label}" label rests inside the box`,
    ).toBe(true)
  }
}

function commonAncestorOf(elements: readonly HTMLElement[]): HTMLElement {
  for (
    let ancestor = elements[0]?.parentElement ?? null;
    ancestor !== null;
    ancestor = ancestor.parentElement
  ) {
    const candidate = ancestor
    if (elements.every((element) => candidate.contains(element))) {
      return candidate
    }
  }
  throw new Error('the fields share no ancestor')
}

/**
 * Asserts the narrow filter row: every labelled field spans the content width
 * of the row the fields share, and `action`, when given, starts below the last
 * field.
 */
export function expectStackedFilterRow(
  labels: readonly string[],
  action?: HTMLElement,
  scope?: HTMLElement,
): void {
  const fields = labels.map((label) => fieldOf(label, scope))
  const row = commonAncestorOf(action === undefined ? fields : [...fields, action])
  const style = getComputedStyle(row)
  const contentWidth =
    row.clientWidth -
    Number.parseFloat(style.paddingLeft) -
    Number.parseFloat(style.paddingRight)
  const widths = fields.map((field) => field.getBoundingClientRect().width)
  for (const [index, width] of widths.entries()) {
    expect(
      Math.abs(width - contentWidth),
      `the "${labels[index]}" field is ${width}px wide in a ${contentWidth}px row`,
    ).toBeLessThanOrEqual(TOLERANCE)
  }
  if (action !== undefined) {
    const last = fields.at(-1)!.getBoundingClientRect()
    expect(
      action.getBoundingClientRect().top,
      'the action does not start below the last field',
    ).toBeGreaterThanOrEqual(last.bottom - TOLERANCE)
  }
}

function overlapsVertically(first: DOMRect, second: DOMRect): boolean {
  return first.top < second.bottom && second.top < first.bottom
}

/**
 * Asserts that fields on one line start their input boxes at one height; two
 * fields share a line when their form controls overlap vertically.
 */
export function expectInputsTopAlignedPerLine(
  labels: readonly string[],
  scope?: HTMLElement,
): void {
  const fields = labels.map((label) => ({
    label,
    control: fieldOf(label, scope).getBoundingClientRect(),
    top: inputBoxOf(label, scope).getBoundingClientRect().top,
  }))
  for (const [index, first] of fields.entries()) {
    for (const second of fields.slice(index + 1)) {
      if (overlapsVertically(first.control, second.control)) {
        expect(
          Math.abs(first.top - second.top),
          `the "${first.label}" and "${second.label}" input boxes start at ${first.top} and ${second.top}`,
        ).toBeLessThanOrEqual(TOLERANCE)
      }
    }
  }
}

/**
 * Asserts the wide filter row's actions: `action` is vertically centred on the
 * input box of every labelled field on its line, and at least one field is.
 */
export function expectActionCenteredOnInputs(
  labels: readonly string[],
  action: HTMLElement,
  scope?: HTMLElement,
): void {
  const box = action.getBoundingClientRect()
  const centre = (box.top + box.bottom) / 2
  const beside = labels.filter((label) =>
    overlapsVertically(fieldOf(label, scope).getBoundingClientRect(), box),
  )
  expect(beside, 'no field shares a line with the action').not.toHaveLength(0)
  for (const label of beside) {
    const input = inputBoxOf(label, scope).getBoundingClientRect()
    expect(
      Math.abs((input.top + input.bottom) / 2 - centre),
      `the action is not centred on the "${label}" input box`,
    ).toBeLessThanOrEqual(TOLERANCE)
  }
}

/**
 * Asserts that `action` ends at the right content edge of the row it shares
 * with the labelled fields.
 */
export function expectActionAtRowEnd(
  labels: readonly string[],
  action: HTMLElement,
  scope?: HTMLElement,
): void {
  const row = commonAncestorOf([
    ...labels.map((label) => fieldOf(label, scope)),
    action,
  ])
  const contentRight =
    row.getBoundingClientRect().left +
    row.clientLeft +
    row.clientWidth -
    Number.parseFloat(getComputedStyle(row).paddingRight)
  expect(
    Math.abs(action.getBoundingClientRect().right - contentRight),
    `the action ends at ${action.getBoundingClientRect().right}, the row content at ${contentRight}`,
  ).toBeLessThanOrEqual(TOLERANCE)
}
