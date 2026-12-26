/** Queries for the settings page's key cells. */

/**
 * A Testing Library text matcher for the key line of `key`. The key's text
 * spans several nodes, which the default matcher (an element's own text
 * nodes) does not join.
 */
export function settingKeyText(
  key: string,
): (content: string, element: Element | null) => boolean {
  return (_content, element) =>
    element !== null &&
    element.hasAttribute('data-setting-key-text') &&
    element.textContent === key
}
