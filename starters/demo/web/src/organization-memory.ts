const ORGANIZATION_MEMORY_KEY_PREFIX = 'demo-web.current-organization:'

function organizationMemoryKey(accountId: string): string {
  return `${ORGANIZATION_MEMORY_KEY_PREFIX}${accountId}`
}

/** Reads the organization this device remembers for the account, or null when none is stored or storage is unavailable. */
export function readRememberedOrganization(accountId: string): string | null {
  if (accountId === '') {
    return null
  }
  try {
    const stored = window.localStorage.getItem(organizationMemoryKey(accountId))
    return stored === null || stored === '' ? null : stored
  } catch {
    return null
  }
}

/** Remembers the account's selected organization on this device; a missing account, an empty name or unavailable storage writes nothing. */
export function rememberOrganization(
  accountId: string,
  tenantName: string,
): void {
  if (accountId === '' || tenantName === '') {
    return
  }
  try {
    window.localStorage.setItem(organizationMemoryKey(accountId), tenantName)
  } catch {
  }
}
