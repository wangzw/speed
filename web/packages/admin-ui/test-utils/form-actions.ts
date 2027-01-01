import { expect } from 'vitest'

/** Asserts a form's submit sits below its visible fields and ends on the form content's right edge. */
export function expectSubmitAtContentEdge(form: HTMLFormElement): void {
  const submit = form.querySelector<HTMLElement>('button[type="submit"]')
  expect(submit, 'the form has no submit control').not.toBeNull()
  const fields = Array.from(
    form.querySelectorAll<HTMLElement>('input, textarea, select'),
  ).filter((field) => {
    const box = field.getBoundingClientRect()
    return box.width > 0 && box.height > 0
  })
  expect(fields.length, 'the form has no visible field').toBeGreaterThan(0)

  const submitBox = submit!.getBoundingClientRect()
  const fieldsBottom = Math.max(
    ...fields.map((field) => field.getBoundingClientRect().bottom),
  )
  expect(
    submitBox.top,
    'the submit starts above the fields instead of below them',
  ).toBeGreaterThanOrEqual(fieldsBottom - 0.5)
  const padding = Number.parseFloat(getComputedStyle(form).paddingRight)
  const contentRight =
    form.getBoundingClientRect().right - (Number.isNaN(padding) ? 0 : padding)
  expect(
    Math.abs(submitBox.right - contentRight),
    'the submit does not end on the form content right edge',
  ).toBeLessThanOrEqual(1)
}
