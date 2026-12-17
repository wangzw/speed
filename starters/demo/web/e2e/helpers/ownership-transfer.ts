/**
 * The organization profile's ownership-transfer controls and request flow.
 */

import { expect, type Locator, type Page } from '@playwright/test'

import { copy } from './i18n'
import { chooseSelectOption } from './select-option'

/** The ownership section of the organization profile. */
export function ownershipSection(page: Page): Locator {
  return page.getByRole('region', {
    name: copy('adminUi', 'tenantProfile.ownership.title'),
    exact: true,
  })
}

/** The button that opens the ownership transfer request dialog. */
export function transferOwnerButton(page: Page): Locator {
  return page.getByRole('button', {
    name: copy('adminUi', 'tenantProfile.ownership.transfer.button'),
    exact: true,
  })
}

/**
 * Requests transfer of the organization to the member whose option label is
 * `targetLabel`, and waits for the pending request to show on the profile.
 */
export async function requestOwnerTransfer(
  page: Page,
  organizationDisplayName: string,
  targetLabel: string,
): Promise<void> {
  await transferOwnerButton(page).click()
  const dialog = page.getByRole('dialog', {
    name: copy('adminUi', 'tenantProfile.ownership.transfer.title', {
      name: organizationDisplayName,
    }),
    exact: true,
  })
  await expect(dialog).toBeVisible()
  await chooseSelectOption(
    dialog.getByRole('combobox', {
      name: copy('adminUi', 'tenantProfile.ownership.transfer.targetLabel'),
      exact: true,
    }),
    page.getByRole('option', { name: targetLabel, exact: true }),
  )

  await dialog
    .getByRole('button', {
      name: copy('adminUi', 'tenantProfile.ownership.transfer.confirmLabel'),
      exact: true,
    })
    .click()
  const again = dialog.getByRole('button', {
    name: copy('uiKit', 'confirmDialog.confirmAgainLabel'),
    exact: true,
  })
  await expect(again).toBeEnabled()
  await again.click()

  await expect(
    ownershipSection(page).getByText(
      copy('adminUi', 'tenantProfile.ownership.transfer.requested', {
        account: targetLabel,
      }),
      { exact: true },
    ),
  ).toBeVisible()
  await expect(
    ownershipSection(page).getByRole('region', {
      name: copy('adminUi', 'tenantProfile.ownership.pending.title'),
      exact: true,
    }),
  ).toBeVisible()
}
