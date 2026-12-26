import type { Page } from '@playwright/test'

import { switchOrganization } from './account-menu'

export async function switchToTenant(
  page: Page,
  tenant: string,
): Promise<void> {
  await switchOrganization(page, tenant)
}
