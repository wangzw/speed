/**
 * Resolves the element that should take focus for a host control's root:
 * the root itself when it is focusable, otherwise its first focusable
 * descendant, looked up at call time.
 */

const FOCUSABLE_SELECTOR = 'input, textarea, select, button, a[href], [tabindex]'
const NATIVE_FOCUSABLE = new Set(['INPUT', 'TEXTAREA', 'SELECT', 'BUTTON'])

function tabIndexOf(element: HTMLElement): number | null {
  const raw = element.getAttribute('tabindex')
  if (raw === null) {
    return null
  }
  const parsed = Number.parseInt(raw, 10)
  return Number.isNaN(parsed) ? null : parsed
}

/** Whether the element takes focus by itself: a native control, a link with `href`, or `tabindex` >= 0. */
function isFocusable(element: HTMLElement): boolean {
  const tabIndex = tabIndexOf(element)
  if (tabIndex !== null) {
    return tabIndex >= 0
  }
  return (
    NATIVE_FOCUSABLE.has(element.tagName) ||
    (element.tagName === 'A' && element.hasAttribute('href'))
  )
}

function isFocusTarget(element: HTMLElement): boolean {
  if (!isFocusable(element)) {
    return false
  }
  if (element.hasAttribute('disabled')) {
    return false
  }
  if (element instanceof HTMLInputElement && element.type === 'hidden') {
    return false
  }
  return element.getAttribute('aria-hidden') !== 'true'
}

/** The element to focus for `root`, or null when it holds nothing focusable. */
export function resolveFocusTarget(root: HTMLElement): HTMLElement | null {
  if (isFocusable(root)) {
    return root
  }
  for (const candidate of root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)) {
    if (isFocusTarget(candidate)) {
      return candidate
    }
  }
  return null
}
