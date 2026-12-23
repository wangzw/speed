/** Answers the reduced-motion query false (other queries unchanged) so MUI dialogs exit at the theme's duration. */
export function enableThemeExitDuration(): void {
  const setup = window.matchMedia
  const noop = (): void => {}

  window.matchMedia = (query: string): MediaQueryList =>
    query === '(prefers-reduced-motion: reduce)'
      ? ({
          matches: false,
          media: query,
          onchange: null,
          addListener: noop,
          removeListener: noop,
          addEventListener: noop,
          removeEventListener: noop,
          dispatchEvent: () => true,
        } as unknown as MediaQueryList)
      : setup(query)
}
