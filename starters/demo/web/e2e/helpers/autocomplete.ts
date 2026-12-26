import type { Locator } from '@playwright/test'

/** The MUI Autocomplete root wrapping `field`. */
export function autocompleteRoot(field: Locator): Locator {
  return field.locator(
    'xpath=ancestor::div[contains(@class, "MuiAutocomplete-root")][1]',
  )
}
