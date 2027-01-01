/**
 * The filter-row geometry for the admin pages' browser cases: fields whose
 * input boxes share one line with their labels on the outline, and the narrow
 * layout where each field and the action group take a line of their own.
 */
import { expect } from 'vitest'
import { screen } from '@testing-library/react'

/** One pixel of tolerance for subpixel layout rounding. */
const TOLERANCE = 1

/** The form control that holds the field labelled `label`. */
export function fieldOf(label: string): HTMLElement {
  const field = screen
    .getByLabelText(label)
    .closest<HTMLElement>('.MuiFormControl-root')
  if (field === null) {
    throw new Error(`the "${label}" field has no form control`)
  }
  return field
}

function inputBoxOf(label: string): HTMLElement {
  const box = fieldOf(label).querySelector<HTMLElement>('.MuiInputBase-root')
  if (box === null) {
    throw new Error(`the "${label}" field has no input box`)
  }
  return box
}

/** Asserts that the labelled fields' input boxes start at one height. */
export function expectInputsOnOneLine(labels: readonly string[]): void {
  const tops = labels.map((label) =>
    Math.round(inputBoxOf(label).getBoundingClientRect().top),
  )
  expect(new Set(tops).size, `input box tops: ${tops.join(', ')}`).toBe(1)
}

/** Asserts that each labelled field's label sits on its outline. */
export function expectLabelsOnOutline(labels: readonly string[]): void {
  for (const label of labels) {
    expect(
      fieldOf(label)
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
): void {
  const fields = labels.map(fieldOf)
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
