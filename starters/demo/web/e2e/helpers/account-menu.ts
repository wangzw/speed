import { expect, type Locator, type Page } from '@playwright/test'

import { copy } from './i18n'
import {
  accountMenu,
  closeAccountMenu,
  openAccountMenu,
} from './sidebar-destinations'
import { expectClippedAnnouncement } from './tenant-switch'

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/gu, '\\$&')
}

export async function expectAccountMenuName(
  trigger: Locator,
  identity: string,
): Promise<void> {
  // An unread badge's count joins the trigger text between glyph and identity; strip it before reading the glyph.
  const text = (await trigger.textContent())?.trim() ?? ''
  expect(text.endsWith(identity), 'the trigger renders the identity').toBe(
    true,
  )
  const glyph = text
    .slice(0, text.length - identity.length)
    .trim()
    .replace(/\s*\d+$/, '')
  expect(glyph, 'the trigger renders the initials glyph').not.toBe('')
  await expect(trigger).toHaveAccessibleName(
    new RegExp(
      `^${escapeRegExp(glyph)} ${escapeRegExp(identity)}(?:[,，] .+)?$`,
    ),
  )
}

export {
  accountMenu,
  adminEntry,
  backToApp,
  closeAccountMenu,
  openAccountMenu,
} from './sidebar-destinations'
export type { AccountMenuSurface } from './sidebar-destinations'

const SWITCHABLE_ROW = '[role="menuitem"][aria-haspopup="menu"]'

/**
 * The current organization's row, the first of the open account menu: a menu item that opens the
 * organization submenu while the account has others to choose, a plain group otherwise.
 */
export function currentOrganization(page: Page): Locator {
  return accountMenu(page).locator(`[role="group"], ${SWITCHABLE_ROW}`)
}

/** The current organization's row when it opens the submenu; absent when the account has no other organization. */
export function organizationTrigger(page: Page): Locator {
  return accountMenu(page).locator(SWITCHABLE_ROW)
}

/** The submenu to the right of the current organization's row. */
export function organizationMenu(page: Page): Locator {
  return page.getByRole('menu', {
    name: copy('demo', 'userMenu.organizations'),
    exact: true,
  })
}

/** Opens the account menu, then the organization submenu beside its first row. */
export async function openOrganizationMenu(page: Page): Promise<Locator> {
  await openAccountMenu(page)
  const trigger = organizationTrigger(page)
  await expect(trigger).toBeVisible()
  if ((await trigger.getAttribute('aria-expanded')) !== 'true') {
    await trigger.click()
  }
  const menu = organizationMenu(page)
  await expect(menu).toBeVisible()
  return menu
}

/** Closes the organization submenu and the account menu behind it. */
export async function closeOrganizationMenu(page: Page): Promise<void> {
  await closeAccountMenu(page)
}

export function organizationRow(page: Page, name: string): Locator {
  return organizationMenu(page).getByRole('menuitem', { name, exact: true })
}

/** Opens the account menu, asserts the current organization's row is named `name`, and closes the menu. */
export async function expectCurrentOrganization(
  page: Page,
  name: string | RegExp,
): Promise<void> {
  await openAccountMenu(page)
  await expect(currentOrganization(page)).toHaveAccessibleName(name)
  await closeAccountMenu(page)
}

/** Opens the account menu, asserts the current organization's row is a plain row named `name` that opens no submenu, and closes the menu. */
export async function expectSoleOrganization(
  page: Page,
  name: string,
): Promise<void> {
  await openAccountMenu(page)
  await expect(currentOrganization(page)).toHaveAccessibleName(name)
  await expect(organizationTrigger(page)).toHaveCount(0)
  await closeAccountMenu(page)
}

// The organization is the current one on a switchable row, and the submenu that row opens does not list it again.
export async function expectOrganizationOnlyAsCurrent(
  page: Page,
  name: string,
): Promise<void> {
  await openAccountMenu(page)
  const trigger = organizationTrigger(page)
  await expect(trigger).toBeVisible()
  await expect(trigger).toHaveAccessibleName(name)
  await openOrganizationMenu(page)
  await expect(organizationRow(page, name)).toHaveCount(0)
  await closeOrganizationMenu(page)
}

// The submenu lists only the organizations that are NOT current, so a target absent from it is the current one; that is decided from the current row's accessible name, never from a text scan.
export async function switchOrganization(
  page: Page,
  name: string,
): Promise<void> {
  const menu = await openAccountMenu(page)
  const isCurrent = menu
    .getByRole('group', { name, exact: true })
    .or(
      menu
        .getByRole('menuitem', { name, exact: true })
        .and(menu.locator(SWITCHABLE_ROW)),
    )
  let settled: 'current' | 'switchable' | null = null
  await expect
    .poll(
      async () => {
        settled = null
        if ((await isCurrent.count()) === 1) {
          settled = 'current'
        } else if ((await organizationTrigger(page).count()) === 1) {
          settled = 'switchable'
        }
        return settled
      },
      {
        message: `the organization list did not load or does not offer ${name}`,
      },
    )
    .toBeTruthy()
  if (settled === 'current') {
    await closeAccountMenu(page)
    return
  }
  await openOrganizationMenu(page)
  const row = organizationRow(page, name)
  if ((await row.count()) === 0) {
    await closeOrganizationMenu(page)
    await expectCurrentOrganization(page, name)
    return
  }
  await row.click()
  await expectClippedAnnouncement(
    page,
    copy('tenancyUi', 'tenantSwitcher.switchedTo', { tenant: name }),
  )
  await expect(page.getByRole('menu')).toHaveCount(0)
  await expectCurrentOrganization(page, name)
}
