import { expect, type Locator, type Page } from '@playwright/test'

import { copy } from './i18n'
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

export { closeAccountMenu, openAccountMenu } from './organization-admin.js'
export type { AccountMenuSurface } from './organization-admin.js'

export function adminEntry(page: Page): Locator {
  return page
    .getByRole('menu')
    .getByRole('menuitem', { name: copy('demo', 'nav.admin'), exact: true })
}

export function backToApp(page: Page): Locator {
  return page
    .getByRole('menu')
    .getByRole('menuitem', {
      name: copy('demo', 'admin.backToApp'),
      exact: true,
    })
}

export function currentOrganization(page: Page): Locator {
  const switcher = page.getByTestId('organization-switcher')
  return switcher
    .getByTestId('organization-switcher-trigger')
    .or(switcher.getByRole('group'))
}

export function organizationMenu(page: Page): Locator {
  return page.getByRole('menu', {
    name: copy('demo', 'organization.switch'),
    exact: true,
  })
}

export function organizationTrigger(page: Page): Locator {
  return page
    .getByTestId('organization-switcher')
    .getByTestId('organization-switcher-trigger')
}

export async function openOrganizationMenu(page: Page): Promise<Locator> {
  const trigger = organizationTrigger(page)
  await expect(trigger).toBeVisible()
  if ((await trigger.getAttribute('aria-expanded')) !== 'true') {
    await trigger.click()
  }
  const menu = organizationMenu(page)
  await expect(menu).toBeVisible()
  return menu
}

// MUI's Grow keeps role=menu in the DOM after aria-expanded=false; wait for it to leave so the next open matches exactly one menu.
export async function closeOrganizationMenu(page: Page): Promise<void> {
  const trigger = organizationTrigger(page)
  if ((await trigger.getAttribute('aria-expanded')) === 'true') {
    await page.keyboard.press('Escape')
    await expect(trigger).toHaveAttribute('aria-expanded', 'false')
  }
  await expect(page.getByRole('menu')).toHaveCount(0)
}

export function organizationRow(page: Page, name: string): Locator {
  return organizationMenu(page).getByRole('menuitem', { name, exact: true })
}

// The organization is the current one on a switchable trigger, and the menu that trigger opens does not list it again.
export async function expectOrganizationOnlyAsCurrent(
  page: Page,
  name: string,
): Promise<void> {
  const trigger = organizationTrigger(page)
  await expect(trigger).toBeVisible()
  await expect(trigger).toHaveAccessibleName(name)
  await openOrganizationMenu(page)
  await expect(organizationRow(page, name)).toHaveCount(0)
  await closeOrganizationMenu(page)
}

// The menu lists only the organizations that are NOT current, so a target absent from it is the current one; that is decided from the current organization's accessible name, never from a text scan.
export async function switchOrganization(
  page: Page,
  name: string,
): Promise<void> {
  const current = currentOrganization(page)
  await expect(current).toBeVisible()
  let settled: 'current' | 'switchable' | null = null
  await expect
    .poll(
      async () => {
        settled = null
        if ((await current.getAttribute('aria-label')) === name) {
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
    return
  }
  await openOrganizationMenu(page)
  const row = organizationRow(page, name)
  if ((await row.count()) === 0) {
    await closeOrganizationMenu(page)
    await expect(current).toHaveAccessibleName(name)
    return
  }
  await row.click()
  await expectClippedAnnouncement(
    page,
    copy('tenancyUi', 'tenantSwitcher.switchedTo', { tenant: name }),
  )
  await expect(page.getByRole('menu')).toHaveCount(0)
  await expect(current).toHaveAccessibleName(name)
}
